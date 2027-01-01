// Package scheduler 是调度中心的调度循环，仅主实例运行。
//
// 每一拍执行四项工作：为到点的任务创建执行记录、向执行器下发排队中的执行、由看门狗检查正在执行的执行（续租或终止）、
// 定期清理过期记录。主实例通过数据库锁选出：持有锁的实例执行调度，并须在锁过期前续期。
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/store"
)

// LockLeader 是主实例锁的名称。
const LockLeader = "leader"

const (
	leaderTTL      = 30 * time.Second // 主实例锁超过该时长未续期即视为易主
	leasePoll      = 30 * time.Second // 向执行器查询正在执行的执行的间隔
	defaultLease   = 5 * time.Minute  // 租约的上限：设置了长超时的执行，执行器失联后也能在 5 分钟内被发现
	timeoutGrace   = 30 * time.Second // 超时后留给执行器上报结果的宽限时长，超过后终止
	deliverTimeout = 10 * time.Second
	writeTimeout   = 5 * time.Second
	checkWorkers   = 32              // 看门狗并发查询执行器的上限
	statusTimeout  = 3 * time.Second // 单次查询执行器的超时时长

	// batch 是每拍每类记录的处理上限：到点的任务、待下发的执行、租约到期的执行。剩余部分在下一拍处理。
	batch = 500
	// scanLimit 是每拍查看待下发执行的上限：等待前一次执行结束的执行不占名额，要往后翻才凑得满一批，但不能无限制地翻。
	scanLimit = 5000
	// triggerWorkers 是每拍并发创建执行记录的上限，claimWorkers 是并发认领、下发的上限。
	// 每项操作都需提交事务，并发执行可避免受提交耗时限制；超出上限的排队等待。
	triggerWorkers = 8
	claimWorkers   = 16
)

// Scheduler 是调度循环。
type Scheduler struct {
	jobs     *jobs.Service
	runs     *runs.Service
	settings *apps.Service
	db       *gorm.DB
	log      *slog.Logger
	client   *executor.Client
	instance string
	interval time.Duration // 每拍间隔
	now      func() time.Time

	leading  atomic.Bool
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	// OnTick 在每拍结束后调用；ok 为假表示本拍发生 panic（进程仍会退出）。供指标使用，未设置时不调用。
	OnTick    func(ok bool)
	wg        sync.WaitGroup // 尚未完成的下发请求
	lastClean time.Time

	mu sync.Mutex
	rr map[string]int // 每个应用的轮询下发计数
}

// New 创建调度循环。instance 是本中心的实例标识；interval 是每拍间隔（生产环境 1 秒，测试可调小）。
func New(db *gorm.DB, log *slog.Logger, client *executor.Client, jobsSvc *jobs.Service, runsSvc *runs.Service, settings *apps.Service, instance string, interval time.Duration) *Scheduler {
	if interval <= 0 {
		interval = time.Second
	}
	return &Scheduler{
		jobs: jobsSvc, runs: runsSvc, settings: settings, db: db, log: log, client: client, instance: instance,
		interval: interval, now: time.Now,
		stop: make(chan struct{}), done: make(chan struct{}), rr: map[string]int{},
	}
}

// Leading 表示本实例当前是否为主实例（是否在调度）。
func (s *Scheduler) Leading() bool { return s.leading.Load() }

// Run 运行调度循环，直到 ctx 结束或 Stop 被调用。返回前释放主实例锁。
func (s *Scheduler) Run(ctx context.Context) {
	defer close(s.done)
	t := time.NewTicker(s.interval)
	defer t.Stop()
	s.tick(ctx) // 启动后立即执行一拍，不等待第一个节拍
	for {
		select {
		case <-ctx.Done():
			s.stepDown()
			return
		case <-s.stop:
			s.stepDown()
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

// Stop 停止调度循环，并等待进行中的下发请求完成（最多等待 10 秒）。循环未运行时不起作用。
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() { close(s.stop) })
	select {
	case <-s.done:
	case <-time.After(deliverTimeout):
	}
	s.wg.Wait()
}

// tick 执行一拍：先续期主实例锁，持有锁时才执行调度。
func (s *Scheduler) tick(ctx context.Context) {
	if s.OnTick != nil {
		defer func() {
			if r := recover(); r != nil {
				s.OnTick(false)
				panic(r)
			}
			s.OnTick(true)
		}()
	}
	held, err := store.TryLock(ctx, s.db, LockLeader, s.instance, leaderTTL)
	if err != nil {
		s.log.Warn("获取主实例锁失败", "err", err)
		s.leading.Store(false) // 状态无法确定时不按主实例处理
		return
	}
	was := s.leading.Swap(held)
	switch {
	case !held:
		return
	case !was:
		s.log.Info("成为主实例，开始调度")
		s.lastClean = time.Time{} // 主实例变更后，首拍即清理一次过期记录
	}
	now := s.now()
	s.triggerDue(ctx, now)
	s.skipStaleQueued(ctx, now)
	s.dependencies(ctx, now)
	if !s.holdLock(ctx) {
		return
	}
	s.dispatch(ctx, now)
	if !s.holdLock(ctx) {
		return
	}
	s.watchdog(ctx, now)
	s.sweep(ctx, now)
}

// holdLock 在一拍中途续期主实例锁：一拍可能比锁的有效期长，不续期的话做到一半锁就过期了，另一个中心会同时成为主实例。
// 锁续不上或已经在别人手里时，这一拍剩下的不再做。
func (s *Scheduler) holdLock(ctx context.Context) bool {
	held, err := store.TryLock(ctx, s.db, LockLeader, s.instance, leaderTTL)
	if err != nil {
		s.log.Warn("续期主实例锁失败，这一拍剩下的不再做", "err", err)
		s.leading.Store(false)
		return false
	}
	if !held {
		s.log.Warn("主实例锁已在别的中心手里，这一拍剩下的不再做")
		s.leading.Store(false)
	}
	return held
}

func (s *Scheduler) stepDown() {
	s.leading.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := store.ReleaseLock(ctx, s.db, LockLeader, s.instance); err != nil {
		s.log.Warn("释放主实例锁失败", "err", err)
	}
}

// triggerDue 为到点的任务创建执行记录。
//
// 每次创建都需提交事务，串行执行受提交耗时限制（每秒仅能创建几十个），到点任务较多时触发会逐渐延迟。
// 因此并发创建：同一批中同一任务只出现一次，不同任务修改各自的行，互不影响。
func (s *Scheduler) triggerDue(ctx context.Context, now time.Time) {
	var due []model.Job
	err := s.db.WithContext(ctx).
		Where("enabled = ? AND missing = ? AND next_trigger > 0 AND next_trigger <= ?", true, false, model.FromTime(now)).
		Order("next_trigger").Limit(batch).Find(&due).Error
	if err != nil {
		s.log.Warn("查询到点任务失败", "err", err)
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, triggerWorkers)
	for i := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(job model.Job) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := s.jobs.TriggerCron(ctx, job.ID, job.NextTrigger.Time); err != nil {
				s.log.Warn("创建定时执行记录失败", "app", job.App, "name", job.Name, "err", err)
			}
		}(due[i])
	}
	wg.Wait()
}

// planned 是本拍对一条排队中执行的处理计划：下发到某个实例，或不下发而直接结束。
type planned struct {
	run     *model.JobRun
	address string // 下发目标地址；空串表示不下发，按 skip、why 结束
	skip    string // 不下发时结束的状态（跳过、失败）
	why     string // 不下发的原因
	lease   time.Time
	// exclusive 为真时（「排队」的任务），认领时再次确认该任务没有正在执行的执行
	exclusive bool
}

// dispatch 将到达下发时刻的排队中执行下发到在线实例。
// 阻塞策略为「排队」或「合并」的任务须等待前一次执行结束；分片广播的任务按上报该任务的在线实例数展开分片，每片下发到一个实例。
//
// 先逐条确定每次执行的下发目标（只读数据库），再并发认领、下发：认领需提交事务，
// 串行执行受提交耗时限制，每拍下发的数量有限。
//
// 等待前一次执行结束的执行不下发，也不占名额：这一页没凑够一批时就接着往后翻，
// 一个任务积压的排队执行不会挡住其它任务。每拍最多看 scanLimit 条，剩下的下一拍接着看。
func (s *Scheduler) dispatch(ctx context.Context, now time.Time) {
	live := map[string][]model.Instance{}     // 每个应用的在线实例，首次使用时查询
	carriers := map[string][]model.Instance{} // 每个应用中上报了某任务的在线实例，首次使用时计算
	byID := map[uint64]*model.Job{}           // 待下发执行对应的任务：没读到的不在表里，读到了但库里没有的记为 nil
	running := map[uint64]bool{}              // 本拍已确认有正在执行的执行的任务
	started := map[uint64]bool{}              // 本拍已安排下发、须等待前一次执行结束的任务
	var plan []planned
	scanned := 0           // 本拍已查看的待下发执行数
	var after model.JobRun // 上一页的最后一条，从它往后翻
	for len(plan) < batch && scanned < scanLimit {
		due, err := s.runs.Due(ctx, now, batch, after)
		if err != nil {
			s.log.Warn("查询待下发的执行失败", "err", err)
			break
		}
		if len(due) == 0 {
			break
		}
		scanned += len(due)
		after = due[len(due)-1]
		s.loadJobs(ctx, due, byID)
		for i := range due {
			run := &due[i]
			job, known := byID[run.JobID]
			switch {
			case !known:
				continue // 任务没读到（查询出错），下一拍重新判断
			case job == nil:
				plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "任务已删除"})
				continue
			case !job.Enabled:
				plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "任务已停用"})
				continue
			case job.Missing:
				plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "代码中已删除该任务"})
				continue
			}
			// 阻塞策略为「排队」或「合并」时须等待前一次执行结束；分片广播的单个分片（重试）是一次执行的组成部分，无需等待。
			if !run.Sharded() && waits(job) && (started[run.JobID] || s.isRunning(ctx, run.JobID, running)) {
				continue // 等待前一次执行结束，下一拍重新判断
			}
			instances, ok := live[run.App]
			if !ok {
				if instances, err = s.jobs.Live(ctx, run.App, now); err != nil {
					s.log.Warn("查询在线实例失败", "app", run.App, "err", err)
					continue
				}
				live[run.App] = instances
			}
			key := run.App + "\x00" + run.JobName
			fit, ok := carriers[key]
			if !ok {
				fit = reporting(instances, run.JobName)
				carriers[key] = fit
			}
			if len(fit) == 0 {
				why := "应用没有在线的执行器"
				if len(instances) > 0 {
					why = "应用没有在线的执行器上报该任务"
				}
				plan = append(plan, planned{run: run, skip: model.RunFailed, why: why})
				continue
			}
			// 租约不超过 defaultLease：设置了长超时的执行，执行器失联后也能在 5 分钟内被发现，无需等待超时。
			// 租约到期后看门狗向执行器查询：仍在执行就续租，超过超时了就终止。
			lease := now.Add(defaultLease)
			if d := time.Duration(run.TimeoutSec)*time.Second + timeoutGrace; run.TimeoutSec > 0 && d < defaultLease {
				lease = now.Add(d)
			}
			switch {
			case run.Sharded():
				// 分片广播的单个分片（重试）：分片号不变，选择一个实例重新执行
				plan = append(plan, planned{run: run, address: fit[run.ShardIndex%len(fit)].Address, lease: lease})
			case job.RouteStrategy == model.RouteShard:
				// 展开的分片合计为一次执行：该任务本拍不再下发其它执行
				started[run.JobID] = true
				shards, err := s.runs.Split(ctx, run, len(fit))
				if err != nil {
					s.log.Warn("展开分片失败", "runId", run.ID, "shards", len(fit), "err", err)
					continue
				}
				for j := range shards {
					plan = append(plan, planned{run: &shards[j], address: fit[j].Address, lease: lease})
				}
				s.log.Info("已展开分片广播", "app", run.App, "name", run.JobName, "shards", len(shards))
			default:
				plan = append(plan, planned{run: run, address: s.route(ctx, job, run.App, fit), lease: lease, exclusive: oneAtATime(job)})
			}
		}
		if len(due) < batch {
			break
		}
	}
	if len(plan) == 0 {
		return
	}
	if scanned >= scanLimit && len(plan) < batch {
		s.log.Warn("等待前一次执行结束的排队执行过多，本拍只处理了前一部分待下发的执行", "scanned", scanned, "planned", len(plan))
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, claimWorkers)
	for i := range plan {
		wg.Add(1)
		sem <- struct{}{}
		go func(p planned) {
			defer wg.Done()
			defer func() { <-sem }()
			if p.address == "" {
				s.finish(ctx, p.run.ID, p.skip, "", p.why)
				return
			}
			s.start(ctx, p.run, p.address, now, p.lease, p.exclusive)
		}(plan[i])
	}
	wg.Wait()
}

// start 将一条排队中的执行标记为正在执行并下发到 address。未认领成功（其它路径已结束该执行，或数据库操作失败）时不再处理，下一拍重新判断。
//
// exclusive 为真时，「排队」的任务存在正在执行的执行则不下发：认领时在数据库中再次确认；
// 两个中心实例同时为主实例时，此前各自的判断均不生效，仅以该次确认为准。
func (s *Scheduler) start(ctx context.Context, run *model.JobRun, address string, now, lease time.Time, exclusive bool) {
	ok, err := s.runs.Claim(ctx, run.JobID, run.ID, address, now, lease, exclusive)
	if err != nil {
		s.log.Warn("认领执行失败", "runId", run.ID, "err", err)
		return
	}
	if !ok {
		return
	}
	s.wg.Add(1)
	go s.deliver(run, address)
}

// oneAtATime 判断任务的阻塞策略是否为「排队」：前一次执行结束前不下发下一次。「合并」不属于此类：允许一条正在执行、一条排队中。
func oneAtATime(job *model.Job) bool {
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	return block == model.BlockSerial
}

// waits 判断任务下发前是否须等待前一次执行结束：「排队」和「合并」均须等待。
func waits(job *model.Job) bool {
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	return block == model.BlockSerial || block == model.BlockMerge
}

// route 按任务的路由策略从上报该任务的在线实例中选择一个。无可选实例时返回空字符串。
func (s *Scheduler) route(ctx context.Context, job *model.Job, app string, live []model.Instance) string {
	if len(live) == 0 {
		return ""
	}
	switch job.RouteStrategy {
	case model.RouteRound:
		key := app + "\x00" + job.Name
		s.mu.Lock()
		n := s.rr[key]
		s.rr[key] = n + 1
		s.mu.Unlock()
		return live[n%len(live)].Address
	case model.RouteFailover:
		return s.sticky(ctx, job.ID, live)
	}
	return live[0].Address
}

// sticky 是「故障转移」路由策略的选择方式：上次在该任务上执行成功的实例仍在线时继续下发到该实例；
// 最近一次成功之后有实例失败过时，改选其它在线实例，优先选择曾成功的实例。
func (s *Scheduler) sticky(ctx context.Context, jobID uint64, live []model.Instance) string {
	var history []model.JobRun // 该任务已下发的执行记录，最近结束的在前
	err := s.db.WithContext(ctx).
		Where("job_id = ? AND address <> '' AND status IN ?", jobID, model.FinalStatuses()).
		Order("finished DESC, triggered DESC").Limit(50).Find(&history).Error
	if err != nil {
		s.log.Warn("查询任务的执行历史失败，按第一个在线实例下发", "jobId", jobID, "err", err)
		return live[0].Address
	}
	var succeeded []string   // 执行成功过的实例地址，最近成功的在前
	bad := map[string]bool{} // 最近一次成功之后失败过（或失联）的实例
	for _, r := range history {
		if !addressIn(live, r.Address) {
			continue
		}
		if r.Status == model.RunSuccess {
			succeeded = append(succeeded, r.Address)
		} else if len(succeeded) == 0 {
			bad[r.Address] = true
		}
	}
	candidates := make([]model.Instance, 0, len(live))
	for _, inst := range live {
		if !bad[inst.Address] {
			candidates = append(candidates, inst)
		}
	}
	if len(candidates) == 0 {
		candidates = live // 在线实例均失败过，无其它实例可替换
	}
	for _, addr := range succeeded {
		if addressIn(candidates, addr) {
			return addr
		}
	}
	return candidates[0].Address
}

// reporting 从在线实例中筛选出上报了该任务的实例。未上报的实例不包含该任务的代码，无法执行。
func reporting(live []model.Instance, jobName string) []model.Instance {
	out := make([]model.Instance, 0, len(live))
	for _, inst := range live {
		var specs []model.JobSpec
		if json.Unmarshal([]byte(inst.Jobs), &specs) != nil {
			continue
		}
		for _, spec := range specs {
			if spec.Name == jobName {
				out = append(out, inst)
				break
			}
		}
	}
	return out
}

// deliver 将一次执行下发到执行器。下发失败时结束该执行：确定未送达的记为失败（按重试设置重试），已送达但未收到应答的记为失联。
func (s *Scheduler) deliver(run *model.JobRun, address string) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), deliverTimeout)
	defer cancel()
	req := executor.RunRequest{
		RunID: run.ID, App: run.App, JobName: run.JobName, Param: run.Param, TimeoutSec: run.TimeoutSec,
		Attempt: run.Attempt, Triggered: run.Triggered.Time.UTC().Format(time.RFC3339Nano),
		ShardIndex: run.ShardIndex, ShardTotal: run.ShardTotal,
	}
	err := s.client.Run(ctx, address, req)
	if err == nil {
		return
	}
	s.log.Warn("下发执行失败", "runId", run.ID, "address", address, "err", err)
	status, msg := model.RunFailed, "下发失败："+err.Error()
	if errors.Is(err, executor.ErrUncertain) {
		status, msg = model.RunLost, "执行器失联，结果未知（已下发但未收到应答）："+err.Error()
	}
	s.finish(context.Background(), run.ID, status, "", msg)
}

// watchdog 检查租约到期的执行：向执行器查询状态，按应答续租、记录结果或终止。
// 查询并发执行：执行器不可达时每次查询都须等待至超时，串行查询会显著延长本拍耗时，导致到点任务延迟触发。
func (s *Scheduler) watchdog(ctx context.Context, now time.Time) {
	expired, err := s.runs.Expired(ctx, now, batch)
	if err != nil {
		s.log.Warn("查询租约到期的执行失败", "err", err)
		return
	}
	free := make(chan struct{}, checkWorkers)
	var wg sync.WaitGroup
	for i := range expired {
		free <- struct{}{}
		wg.Add(1)
		go func(run *model.JobRun) {
			defer wg.Done()
			defer func() { <-free }()
			s.check(ctx, run, now)
		}(&expired[i])
	}
	wg.Wait()
}

// check 向执行器查询一次执行的状态。
func (s *Scheduler) check(ctx context.Context, run *model.JobRun, now time.Time) {
	ask, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	status, err := s.client.Status(ask, run.Address, run.ID)
	switch {
	case errors.Is(err, executor.ErrUnknown):
		s.finish(ctx, run.ID, model.RunLost, "", "执行器失联，结果未知：执行器中不存在该执行记录")
		return
	case err != nil:
		live, lerr := s.jobs.Live(ctx, run.App, now)
		if lerr != nil {
			s.log.Warn("查询在线实例失败，下一轮重新查询", "runId", run.ID, "app", run.App, "err", lerr)
		} else if !addressIn(live, run.Address) {
			s.finish(ctx, run.ID, model.RunLost, "", "执行器失联，结果未知：执行该执行的实例已离线")
			return
		}
		s.renew(ctx, run.ID, now) // 实例仍在线，仅本次查询失败：下一轮重新查询
		return
	}
	switch status.Status {
	case model.RunSuccess, model.RunFailed:
		if _, _, err := s.runs.Report(ctx, run.ID, runs.ReportRequest{
			Status: status.Status, Result: status.Result, Error: status.Error,
			StartedAt: status.Started, FinishedAt: status.Finished,
		}); err != nil && !errors.Is(err, runs.ErrNotFound) {
			s.log.Warn("记录执行器返回的结果失败，下一轮重新查询", "runId", run.ID, "err", err)
		}
		return
	}
	if run.TimeoutSec > 0 && now.Sub(run.Started.Time) > time.Duration(run.TimeoutSec)*time.Second+timeoutGrace {
		if s.finish(ctx, run.ID, model.RunKilled, "", "执行超时，已终止") == nil {
			_ = s.runs.KillRemote(ctx, run, "超时")
		}
		return
	}
	s.renew(ctx, run.ID, now) // 仍在执行，稍后重新查询
}

func (s *Scheduler) renew(ctx context.Context, runID string, now time.Time) {
	if err := s.runs.Extend(ctx, runID, now.Add(leasePoll)); err != nil && ctx.Err() == nil {
		s.log.Warn("为执行续租失败，下一轮重新查询", "runId", runID, "err", err)
	}
}

// finish 使用独立的上下文结束一次执行：看门狗的上下文可能已因查询执行器而超时。
func (s *Scheduler) finish(ctx context.Context, runID, status, result, msg string) error {
	if ctx.Err() != nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	_, err := s.runs.Finish(ctx, runID, status, result, msg)
	if err != nil && !errors.Is(err, runs.ErrNotFound) {
		s.log.Warn("结束执行失败", "runId", runID, "status", status, "err", err)
	}
	return err
}

// isRunning 判断任务是否有正在执行的执行，每拍每个任务只查一次。查询出错按「没有」算：「排队」的任务认领时会在数据库里再确认一次。
func (s *Scheduler) isRunning(ctx context.Context, jobID uint64, seen map[uint64]bool) bool {
	if ok, hit := seen[jobID]; hit {
		return ok
	}
	ok, err := s.runs.HasRunning(ctx, jobID)
	if err != nil {
		s.log.Warn("查询任务是否有正在执行的执行失败", "jobId", jobID, "err", err)
	}
	seen[jobID] = ok
	return ok
}

// loadJobs 把这一页待下发执行对应的任务读进 byID：已读过的不再读，库里没有的记为 nil。查询出错时返回 false，没读到的任务不在表里。
func (s *Scheduler) loadJobs(ctx context.Context, page []model.JobRun, byID map[uint64]*model.Job) bool {
	var wanted []uint64
	for i := range page {
		if _, ok := byID[page[i].JobID]; !ok {
			wanted = append(wanted, page[i].JobID)
		}
	}
	if len(wanted) == 0 {
		return true
	}
	var rows []model.Job
	if err := s.db.WithContext(ctx).Where("id IN ?", wanted).Find(&rows).Error; err != nil {
		s.log.Warn("查询待下发执行对应的任务失败", "err", err)
		return false
	}
	for _, id := range wanted {
		byID[id] = nil // 任务已删除
	}
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
	}
	return true
}

// skipStaleQueued 把「排队」的任务里排队过久的执行记为已跳过，由调度主实例每拍调用。
func (s *Scheduler) skipStaleQueued(ctx context.Context, now time.Time) {
	stale, err := s.jobs.StaleQueued(ctx, now, batch)
	if err != nil {
		s.log.Warn("查询排队过久的执行失败", "err", err)
		return
	}
	skipped := 0
	for _, id := range stale {
		ok, err := s.runs.SkipQueued(ctx, id, jobs.StaleQueuedReason)
		if err != nil {
			s.log.Warn("跳过排队过久的执行失败", "runId", id, "err", err)
			continue
		}
		if ok {
			skipped++
		}
	}
	if skipped > 0 {
		s.log.Info("排队超过 10 分钟的执行已跳过", "skipped", skipped)
	}
}

func addressIn(live []model.Instance, address string) bool {
	for _, inst := range live {
		if inst.Address == address {
			return true
		}
	}
	return false
}

// sweep 每小时清理一次各应用保留期之外已结束的执行记录及其日志（保留天数由各应用的执行器配置决定，
// -1 表示永久保留），以及超过 24 小时未上报心跳的实例。
func (s *Scheduler) sweep(ctx context.Context, now time.Time) {
	if !s.lastClean.IsZero() && now.Sub(s.lastClean) < time.Hour {
		return
	}
	s.lastClean = now
	var apps []string
	if err := s.db.WithContext(ctx).Model(&model.JobRun{}).Distinct().Pluck("app", &apps).Error; err != nil {
		s.log.Warn("清理旧的执行记录失败", "err", err)
		return
	}
	if len(apps) > 0 {
		settings, err := s.settings.All(ctx)
		if err != nil {
			s.log.Warn("清理旧的执行记录失败", "err", err)
			return
		}
		type plan struct {
			app   string
			until time.Time
		}
		var plans []plan
		for _, app := range apps {
			if until, ok := settings[app].KeepUntil(now); ok {
				plans = append(plans, plan{app, until})
			}
		}
		for i := 0; i < 50; i++ { // 每轮每个应用删除 1000 条，最多 50 轮：剩余部分在下个小时删除
			n := 0
			for _, p := range plans {
				removed, err := s.runs.Clean(ctx, p.app, p.until, 1000)
				if err != nil {
					s.log.Warn("清理旧的执行记录失败", "app", p.app, "err", err)
					i = 50
					break
				}
				n += int(removed)
			}
			if n == 0 {
				break
			}
		}
	}
	if err := s.db.WithContext(ctx).Where("last_beat < ?", model.FromTime(now.Add(-24*time.Hour))).
		Delete(&model.Instance{}).Error; err != nil {
		s.log.Warn("清理离线的实例失败", "err", err)
	}
}

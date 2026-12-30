// Package scheduler 是中心的心脏：只有主实例在跑的一个循环。
//
// 每一拍做四件事：把到点的任务登记成执行、把排队的执行发给执行器、到看门狗那儿过一遍正在执行的（该续的续、该终止的终止）、
// 隔一阵清一次旧记录。主实例靠库里的一把锁选出：谁拿着锁谁调度，拿着的要赶在过期之前续期。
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

// LockLeader 是「主实例」这把锁的名字。
const LockLeader = "leader"

const (
	leaderTTL      = 30 * time.Second // 主实例的锁多久不过期就算易主
	leasePoll      = 30 * time.Second // 正在执行的执行隔多久去问一次执行器
	defaultLease   = 5 * time.Minute  // 不限超时的执行，发出去多久后开始问
	timeoutGrace   = 30 * time.Second // 超时之后再留多久给执行器报结果，过了才去终止
	deliverTimeout = 10 * time.Second
	writeTimeout   = 5 * time.Second
	checkWorkers   = 32              // 看门狗同时问几个执行器
	statusTimeout  = 3 * time.Second // 问一次执行器的下落最多等多久

	// batch 是一拍里每一类最多处理多少条：到点的任务、等着下发的执行、租约到期要问的执行。多出来的下一拍接着处理。
	batch = 500
	// triggerWorkers 是一拍里同时登记到点任务的上限，claimWorkers 是同时认领、下发的上限。
	// 每一个都是要提交的事务，几个一起做才不被提交的耗时卡住；再多的排在这两个上限后面等。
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
	interval time.Duration // 多久一拍
	now      func() time.Time

	leading  atomic.Bool
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}

	// OnTick 每跑完一拍调用一次；ok 为假是这一拍出了 panic（进程照旧崩）。给指标用，没设就不调用。
	OnTick    func(ok bool)
	wg        sync.WaitGroup // 没发完的下发请求
	lastClean time.Time

	mu sync.Mutex
	rr map[string]int // 每个应用轮流下发数到谁了
}

// New 建调度循环。instance 是这个中心自己的名字；interval 是多久一拍（线上 1 秒，测试可以调小）。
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

// Leading 说明这个实例此刻是不是主实例（在不在调度）。
func (s *Scheduler) Leading() bool { return s.leading.Load() }

// Run 跑调度循环，直到 ctx 结束或者 Stop 被调用。返回前把主实例的锁放掉。
func (s *Scheduler) Run(ctx context.Context) {
	defer close(s.done)
	t := time.NewTicker(s.interval)
	defer t.Stop()
	s.tick(ctx) // 启动后先跑一拍，不等第一个节拍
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

// Stop 让循环停下来，等在途的下发请求发完（最多等 10 秒）。没在跑的 Stop 不起作用。
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() { close(s.stop) })
	select {
	case <-s.done:
	case <-time.After(deliverTimeout):
	}
	s.wg.Wait()
}

// tick 是一拍：先续主实例的锁，拿到才干活。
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
		s.log.Warn("取主实例的锁失败", "err", err)
		return
	}
	was := s.leading.Swap(held)
	switch {
	case !held:
		return
	case !was:
		s.log.Info("成为主实例，开始调度")
		s.lastClean = time.Time{} // 换了主实例，头一拍就清一次旧记录
	}
	now := s.now()
	s.triggerDue(ctx, now)
	s.dispatch(ctx, now)
	s.watchdog(ctx, now)
	s.sweep(ctx, now)
}

func (s *Scheduler) stepDown() {
	s.leading.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if err := store.ReleaseLock(ctx, s.db, LockLeader, s.instance); err != nil {
		s.log.Warn("放掉主实例的锁失败", "err", err)
	}
}

// triggerDue 把到点的任务登记成执行。
//
// 每个登记都是一个要提交的事务，一个一个来会被提交的耗时卡住（一秒只能登记几十个），到点的任务多了会越积越晚。
// 所以几个一起登记：这一批里同一个任务只出现一次，不同任务各改各的行，互不影响。
func (s *Scheduler) triggerDue(ctx context.Context, now time.Time) {
	var due []model.Job
	err := s.db.WithContext(ctx).
		Where("enabled = ? AND missing = ? AND next_trigger > 0 AND next_trigger <= ?", true, false, model.FromTime(now)).
		Order("next_trigger").Limit(batch).Find(&due).Error
	if err != nil {
		s.log.Warn("查到点的任务失败", "err", err)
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
				s.log.Warn("登记定时执行失败", "app", job.App, "name", job.Name, "err", err)
			}
		}(due[i])
	}
	wg.Wait()
}

// planned 是这一拍里要对一次排队的执行做的事：发给某个实例；或者不发了，直接把它结束掉。
type planned struct {
	run     *model.JobRun
	address string // 发给谁。空串是不发，按 skip、why 结束它
	skip    string // 不发时结束成什么状态（跳过、失败）
	why     string // 不发的原因
	lease   time.Time
	// exclusive：「排队」的任务，认领的时候再确认一次这个任务上没有在执行的
	exclusive bool
}

// dispatch 把排着队、到该发的时候的执行发给在线的实例。
// 串行、合并的任务要等前一次跑完；分片广播的任务按上报了它的在线实例数分成几片，一片发一个。
//
// 先把这一批挨个看一遍、定下来每次执行发给谁（只读库），再几个一起认领、下发：认领是要提交的事务，
// 一个一个来会被提交的耗时卡住，一拍发不了几个。
func (s *Scheduler) dispatch(ctx context.Context, now time.Time) {
	due, err := s.runs.Due(ctx, now, batch)
	if err != nil || len(due) == 0 {
		if err != nil {
			s.log.Warn("查排队的执行失败", "err", err)
		}
		return
	}
	ids := make([]uint64, 0, len(due))
	for _, run := range due {
		ids = append(ids, run.JobID)
	}
	var rows []model.Job
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		s.log.Warn("查排队的执行对应的任务失败", "err", err)
		return
	}
	byID := map[uint64]*model.Job{}
	for i := range rows {
		byID[rows[i].ID] = &rows[i]
	}
	live := map[string][]model.Instance{}     // 每个应用在线的实例，用到才查
	carriers := map[string][]model.Instance{} // 每个应用里上报了某个任务的在线实例，用到才算
	started := map[uint64]bool{}              // 这一拍已经安排发出去的、要等前一次跑完的任务
	var plan []planned
	for i := range due {
		run := &due[i]
		job := byID[run.JobID]
		switch {
		case job == nil:
			plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "任务已删除"})
			continue
		case !job.Enabled:
			plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "任务已停用"})
			continue
		case job.Missing:
			plan = append(plan, planned{run: run, skip: model.RunSkipped, why: "代码里已经没有这个任务"})
			continue
		}
		// 串行、合并：等前一次跑完再发。分片广播里的某一片（重试）是一次执行里的一份，不用等
		if !run.Sharded() && waits(job) && (started[run.JobID] || s.hasRunning(ctx, run.JobID)) {
			continue // 等前一次跑完，下一拍再看
		}
		instances, ok := live[run.App]
		if !ok {
			if instances, err = s.jobs.Live(ctx, run.App, now); err != nil {
				s.log.Warn("查在线的实例失败", "app", run.App, "err", err)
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
				why = "没有在线的实例承载这个任务（执行器没有上报它）"
			}
			plan = append(plan, planned{run: run, skip: model.RunFailed, why: why})
			continue
		}
		lease := now.Add(defaultLease)
		if run.TimeoutSec > 0 {
			lease = now.Add(time.Duration(run.TimeoutSec)*time.Second + timeoutGrace)
		}
		switch {
		case run.Sharded():
			// 分片广播里的某一片（重试）：分片号不变，挑一个实例重跑
			plan = append(plan, planned{run: run, address: fit[run.ShardIndex%len(fit)].Address, lease: lease})
		case job.RouteStrategy == model.RouteShard:
			// 展开出来的几片算一次执行：这个任务这一拍不再发别的
			started[run.JobID] = true
			shards, err := s.runs.Split(ctx, run, len(fit))
			if err != nil {
				s.log.Warn("展开分片失败", "runId", run.ID, "shards", len(fit), "err", err)
				continue
			}
			for j := range shards {
				plan = append(plan, planned{run: &shards[j], address: fit[j].Address, lease: lease})
			}
			s.log.Info("分片广播", "app", run.App, "name", run.JobName, "shards", len(shards))
		default:
			plan = append(plan, planned{run: run, address: s.route(ctx, job, run.App, fit), lease: lease, exclusive: oneAtATime(job)})
		}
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

// start 把一次排队的执行标成正在执行、发给 address。没抢到（别的路径已经结束了它，或者库里出错了）就算了，下一拍还会看到它。
//
// exclusive 为真时，「排队」的任务上还有在执行的就不发：认领的时候在库里再确认一次，
// 两份中心同时当主实例时各自前面看到的那一眼都不算数，只认这一次。
func (s *Scheduler) start(ctx context.Context, run *model.JobRun, address string, now, lease time.Time, exclusive bool) {
	ok, err := s.runs.Claim(ctx, run.JobID, run.ID, address, now, lease, exclusive)
	if err != nil || !ok {
		return
	}
	s.wg.Add(1)
	go s.deliver(run, address)
}

// oneAtATime 说明任务是不是「排队」：前一次跑完之前不发下一次。合并不是：它允许一条在跑、一条在等。
func oneAtATime(job *model.Job) bool {
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	return block == model.BlockSerial
}

// waits 说明任务发一次之前要不要等前一次跑完：串行和合并都是。
func waits(job *model.Job) bool {
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	return block == model.BlockSerial || block == model.BlockMerge
}

// route 按任务的路由策略，从上报了这个任务的在线实例里挑一个。没有可选的返回空。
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

// sticky 是「故障转移」的选法：上一次在这个任务上执行成功的实例还在线，就继续发给它；
// 最近一次成功之后有实例失败过，就换一个在线的实例，优先换以前成功过的。
func (s *Scheduler) sticky(ctx context.Context, jobID uint64, live []model.Instance) string {
	var history []model.JobRun // 这个任务发出去过的执行，最近结束的在前
	err := s.db.WithContext(ctx).
		Where("job_id = ? AND address <> '' AND status IN ?", jobID, model.FinalStatuses()).
		Order("finished DESC, triggered DESC").Limit(50).Find(&history).Error
	if err != nil {
		return live[0].Address
	}
	var succeeded []string   // 成功过的实例，最近成功的在前
	bad := map[string]bool{} // 最近一次成功之后失败过（或结果不明）的实例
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
		candidates = live // 在线的都失败过，没有别的可换
	}
	for _, addr := range succeeded {
		if addressIn(candidates, addr) {
			return addr
		}
	}
	return candidates[0].Address
}

// reporting 从在线的实例里挑出上报了这个任务的。没上报的实例里没有这段代码，发给它也跑不了。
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

// deliver 把一次执行发给执行器。发不出去就结束它：确定没送到的算失败（按重试设置重试），送到了却没拿到应答的算结果不明。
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
	status, msg := model.RunFailed, "下发失败: "+err.Error()
	if errors.Is(err, executor.ErrUncertain) {
		status, msg = model.RunLost, "发给了执行器却没拿到应答，结果不明: "+err.Error()
	}
	s.finish(context.Background(), run.ID, status, "", msg)
}

// watchdog 过一遍租约到期的执行：去执行器那儿问一句，按回答续租、落结果或者终止。
// 问是并行的：执行器连不上时每一次都要等到超时，一个一个问会把这一拍拖得很长，到点的任务跟着晚触发。
func (s *Scheduler) watchdog(ctx context.Context, now time.Time) {
	expired, err := s.runs.Expired(ctx, now, batch)
	if err != nil {
		s.log.Warn("查租约到期的执行失败", "err", err)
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

// check 问一次执行的下落。
func (s *Scheduler) check(ctx context.Context, run *model.JobRun, now time.Time) {
	ask, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	status, err := s.client.Status(ask, run.Address, run.ID)
	switch {
	case errors.Is(err, executor.ErrUnknown):
		s.finish(ctx, run.ID, model.RunLost, "", "执行器不认识这次执行（多半是重启过），结果不明")
		return
	case err != nil:
		if live, lerr := s.jobs.Live(ctx, run.App, now); lerr == nil && !addressIn(live, run.Address) {
			s.finish(ctx, run.ID, model.RunLost, "", "执行它的实例失联了，结果不明")
			return
		}
		s.renew(ctx, run.ID, now) // 实例还在线，只是这一下没问出来：下一轮再问
		return
	}
	switch status.Status {
	case model.RunSuccess, model.RunFailed:
		_, _, _ = s.runs.Report(ctx, run.ID, runs.ReportRequest{
			Status: status.Status, Result: status.Result, Error: status.Error,
			StartedAt: status.Started, FinishedAt: status.Finished,
		})
		return
	}
	if run.TimeoutSec > 0 && now.Sub(run.Started.Time) > time.Duration(run.TimeoutSec)*time.Second+timeoutGrace {
		if s.finish(ctx, run.ID, model.RunKilled, "", "执行超时，已终止") == nil {
			_ = s.runs.KillRemote(ctx, run, "超时")
		}
		return
	}
	s.renew(ctx, run.ID, now) // 还在跑，隔一阵再问
}

func (s *Scheduler) renew(ctx context.Context, runID string, now time.Time) {
	_ = s.runs.Extend(ctx, runID, now.Add(leasePoll))
}

// finish 用独立的上下文结束一次执行：看门狗的上下文可能已经被问执行器那一步拖过期了。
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

func (s *Scheduler) hasRunning(ctx context.Context, jobID uint64) bool {
	ok, err := s.runs.HasRunning(ctx, jobID)
	return err == nil && ok
}

func addressIn(live []model.Instance, address string) bool {
	for _, inst := range live {
		if inst.Address == address {
			return true
		}
	}
	return false
}

// sweep 每小时清一次各个应用保留期之外、已经结束的执行记录和它们的日志（保留天数写在各应用自己的执行器配置里，
// -1 的永久保留），以及一天没报心跳的实例。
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
		for i := 0; i < 50; i++ { // 每轮每个应用删 1000 条，最多 50 轮：剩下的下个小时再删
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

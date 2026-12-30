package alert

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
)

// 告警的种类。
const (
	KindFail    = "fail"    // 任务失败
	KindRecover = "recover" // 任务恢复
	KindOffline = "offline" // 应用的执行器全部离线
	KindOnline  = "online"  // 应用的执行器恢复在线
)

// 一条告警的状态。
const (
	StatusPending = "pending" // 待发送
	StatusSent    = "sent"    // 已发送
	StatusFailed  = "failed"  // 重试之后仍发送失败
)

const (
	queueSize      = 256              // 等着判断的执行结果最多排这么多
	maxPerHour     = 50               // 一个钟头里最多记这么多条：再多就是出大事了或者规则不对，不刷屏
	keepDays       = 30               // 告警记录留多少天
	offlineWindow  = 10 * time.Minute // 「刚才还在线」：这段时间里有过心跳
	recoverSilence = 5 * time.Minute  // 恢复的通知多久之内不重复
	offlineEvery   = 15 * time.Second
	sendEvery      = 3 * time.Second
	batch          = 50
)

// 发不出去时隔多久再试；都试过了就是发不出去。
var backoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}

// Service 管告警：判断哪些事要报、记下来、发出去。
type Service struct {
	db        *gorm.DB
	log       *slog.Logger
	apps      *apps.Service
	liveAfter time.Duration
	now       func() time.Time
	client    *http.Client
	cache     atomic.Pointer[Settings]
	queue     chan *model.JobRun
	Leader    func() bool // 这个中心现在是不是主实例；nil 时按「是」算

	// OnEvent 在一条告警记下来、和每一次发完之后被调用（类型和它当时的状态）。给指标用，没设就不调用。
	OnEvent func(kind, status string)
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

// New 建告警服务。liveAfter 是多久没心跳算离线（和执行器页用的一样）。
func New(db *gorm.DB, log *slog.Logger, settings *apps.Service, liveAfter time.Duration) *Service {
	return &Service{
		db: db, log: log, apps: settings, liveAfter: liveAfter, now: time.Now, client: httpClient,
		queue: make(chan *model.JobRun, queueSize),
	}
}

// SetClock 换掉取当前时间的函数（测试用）。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// SetHTTPClient 换掉发 HTTP 的客户端（测试用）。
func (s *Service) SetHTTPClient(c *http.Client) { s.client = c }

// RunFinished 是 runs.Service 的 OnFinished 钩子，在一次执行刚结束、库也改完之后被调用。
// 这里只把这件事排进队列，费时间的查询在另一个协程里做。
func (s *Service) RunFinished(run *model.JobRun, retried bool) {
	if !s.Settings().Enabled {
		return
	}
	switch run.Status {
	case model.RunFailed, model.RunLost:
		if retried {
			return // 还会重试：等最后一次失败再说
		}
	case model.RunSuccess:
	default:
		return
	}
	select {
	case s.queue <- run:
	default:
		s.log.Warn("告警队列满了，这一次执行的结果没有拿去判断", "runId", run.ID)
	}
}

// Run 启动后台的几件事，ctx 结束时一起停。
func (s *Service) Run(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.reload(ctx)
	s.wg.Add(3)
	go s.consume(ctx)
	go s.watch(ctx)
	go s.keepFresh(ctx)
}

// Stop 等后台的几件事停下来。
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *Service) leading() bool { return s.Leader == nil || s.Leader() }

func (s *Service) reload(ctx context.Context) {
	st, err := s.load(ctx)
	if err != nil {
		s.log.Warn("告警设置读不出来，先按上一次的", "err", err)
		return
	}
	s.cache.Store(&st)
}

func (s *Service) keepFresh(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reload(ctx)
		}
	}
}

func (s *Service) consume(ctx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case run := <-s.queue:
			s.judge(ctx, run)
		}
	}
}

// judge 看一次刚结束的执行要不要报：失败了看连续失败了几次，成功了看这件事是不是可以报「恢复了」。
func (s *Service) judge(ctx context.Context, run *model.JobRun) {
	st := s.Settings()
	if !st.Enabled {
		return
	}
	var err error
	switch run.Status {
	case model.RunSuccess:
		err = s.jobRecovered(ctx, st, run)
	case model.RunFailed, model.RunLost:
		err = s.failed(ctx, st, run)
	}
	if err != nil {
		s.log.Warn("判断告警时出错", "runId", run.ID, "err", err)
	}
}

func jobSubject(id uint64) string { return fmt.Sprintf("job:%d", id) }

// jobRecovered 处理一个任务跑成功了：它之前报过失败的话，记一条「恢复了」。
func (s *Service) jobRecovered(ctx context.Context, st Settings, run *model.JobRun) error {
	subject := jobSubject(run.JobID)
	var open int64
	// 先看有没有还没恢复的失败告警，没有就不用再查任务了
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).
		Where("subject = ? AND kind = ? AND recovered = ?", subject, KindFail, false).Count(&open).Error; err != nil || open == 0 {
		return err
	}
	var job model.Job
	if err := s.db.WithContext(ctx).Select("app", "name").Where("id = ?", run.JobID).First(&job).Error; err != nil {
		if isMissing(err) {
			return nil // 任务已经删了
		}
		return err
	}
	detail := func(first *model.AlertEvent) string {
		return fmt.Sprintf("应用：%s\n任务：%s\n失败时间：%s\n恢复时间：%s",
			job.App, job.Name, stamp(first.Created, time.Local), stamp(run.Finished, time.Local))
	}
	return s.recovered(ctx, st, subject, KindFail, KindRecover, "任务恢复："+job.Name, detail, "")
}

func appSubject(app string) string { return "app:" + app }

// failed 处理一次不再重试的失败：连续失败的次数够了、也不在静默期内，就记一条。
func (s *Service) failed(ctx context.Context, st Settings, run *model.JobRun) error {
	if st.FailStreak <= 0 {
		return nil
	}
	subject := jobSubject(run.JobID)
	if s.quiet(ctx, subject, KindFail, st.Silence(), true) {
		return nil
	}
	streak, err := s.failureStreak(ctx, run.JobID)
	if err != nil || streak < st.FailStreak {
		return err
	}
	var job model.Job
	if err := s.db.WithContext(ctx).Select("app", "name", "title").Where("id = ?", run.JobID).First(&job).Error; err != nil {
		if isMissing(err) {
			return nil // 任务已经删了
		}
		return err
	}
	what := "任务失败"
	if run.Status == model.RunLost {
		what = "任务失联"
	}
	text, loc := s.failureText(ctx, &job, run, streak)
	return s.add(ctx, &model.AlertEvent{Kind: KindFail, Subject: subject, Title: what + "：" + job.Name, Text: text, TZ: loc.String()})
}

// failureStreak 数一个任务到现在连续失败了多少次：最近一次成功之后的失败，并且没有再登记重试的那些。
// 最多数到 500。
func (s *Service) failureStreak(ctx context.Context, jobID uint64) (int, error) {
	var last int64
	err := s.db.WithContext(ctx).Raw("SELECT COALESCE(MAX(finished), 0) FROM job_runs WHERE job_id = ? AND status = ?", jobID, model.RunSuccess).Scan(&last).Error
	if err != nil {
		return 0, err
	}
	var rows []model.JobRun
	err = s.db.WithContext(ctx).Select("id").Where("job_id = ? AND status IN ? AND finished >= ?", jobID,
		[]string{model.RunFailed, model.RunLost}, last).Order("finished DESC").Limit(500).Find(&rows).Error
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	var retried []string
	if len(ids) > 0 {
		if err := s.db.WithContext(ctx).Model(&model.JobRun{}).Where("retry_of IN ?", ids).Pluck("retry_of", &retried).Error; err != nil {
			return 0, err
		}
	}
	dropped := make(map[string]bool, len(retried))
	for _, id := range retried {
		dropped[id] = true
	}
	n := 0
	for _, id := range ids {
		if !dropped[id] {
			n++
		}
	}
	return n, nil
}

// failureText 是「任务失败」那条告警的正文。时刻按这个应用自己的时区写。
func (s *Service) failureText(ctx context.Context, job *model.Job, run *model.JobRun, streak int) (string, *time.Location) {
	loc := s.location(ctx, job.App)
	lines := []string{"应用：" + job.App, "任务：" + job.Name, fmt.Sprintf("连续失败：%d 次", streak)}
	if run.ShardTotal > 1 {
		lines = append(lines, fmt.Sprintf("分片：第 %d/%d 片", run.ShardIndex+1, run.ShardTotal))
	}
	lines = append(lines, "执行编号："+run.ID, "触发方式："+triggerName(run.Trigger), "结束时间："+stamp(run.Finished, loc))
	if run.Error != "" {
		lines = append(lines, "错误："+clip(oneLine(run.Error), 300))
	}
	return strings.Join(lines, "\n"), loc
}

func triggerName(trigger string) string {
	switch trigger {
	case model.TriggerCron:
		return "定时触发"
	case model.TriggerManual:
		return "手动执行"
	case model.TriggerRetry:
		return "失败重试"
	}
	return trigger
}

func stamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(loc).Format("2006-01-02 15:04:05")
}

// oneLine 把多行的文字写成一行。
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " ")
}

// clip 把文字截到 n 个字符以内。
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// recovered 处理一件事恢复了：把它还没恢复的告警都标成恢复过，原来发出去了的就记一条「已恢复」。
func (s *Service) recovered(ctx context.Context, st Settings, subject, alertKind, okKind, title string, detail func(first *model.AlertEvent) string, tz string) error {
	var evs []model.AlertEvent
	err := s.db.WithContext(ctx).Where("subject = ? AND kind = ? AND recovered = ?", subject, alertKind, false).
		Order("id").Limit(200).Find(&evs).Error
	if err != nil {
		return err
	}
	if len(evs) == 0 {
		return nil
	}
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("subject = ? AND kind = ? AND recovered = ?", subject, alertKind, false).
		Update("recovered", true).Error; err != nil {
		return err
	}
	// 还没发出去的不用发了：事情已经好了
	if err := s.db.WithContext(ctx).Where("subject = ? AND kind = ? AND status = ?", subject, alertKind, StatusPending).
		Delete(&model.AlertEvent{}).Error; err != nil {
		return err
	}
	sent := false
	for i := range evs {
		if evs[i].Status == StatusSent {
			sent = true
			break
		}
	}
	if !sent || s.quiet(ctx, subject, okKind, recoverSilence, false) {
		return nil // 原来那些一条都没发出去的，就不用再报恢复了
	}
	return s.add(ctx, &model.AlertEvent{Kind: okKind, Subject: subject, Title: title, Text: detail(&evs[0]), TZ: tz})
}

// quiet 说明 subject 这件事在 window 这段时间里记没记过 kind 这种告警（记过就不再重复记）。
// openOnly 为真时只算还没恢复过的：出了事、通知过、后来又好了，再出一次事要重新通知，不算重复。
func (s *Service) quiet(ctx context.Context, subject, kind string, window time.Duration, openOnly bool) bool {
	q := s.db.WithContext(ctx).Model(&model.AlertEvent{}).
		Where("subject = ? AND kind = ? AND created >= ?", subject, kind, model.FromTime(s.now().Add(-window)))
	if openOnly {
		q = q.Where("recovered = ?", false)
	}
	var n int64
	err := q.Count(&n).Error
	return err != nil || n > 0
}

// add 记下一条待发送的告警。
func (s *Service) add(ctx context.Context, ev *model.AlertEvent) error {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("created >= ?", model.FromTime(s.now().Add(-time.Hour))).Count(&n).Error
	if err != nil {
		return err
	}
	if n >= maxPerHour {
		s.log.Warn("这一个钟头里的告警太多了，这一条没有记", "title", ev.Title)
		return nil
	}
	now := model.FromTime(s.now())
	ev.Status, ev.NextAt, ev.Created = StatusPending, now, now
	if err := s.db.WithContext(ctx).Create(ev).Error; err != nil {
		return err
	}
	s.log.Warn("告警", "title", ev.Title, "text", ev.Text)
	if s.OnEvent != nil {
		s.OnEvent(ev.Kind, ev.Status)
	}
	return nil
}

// watch 是主实例每过几秒做的事：看执行器掉没掉线，把到点的告警发出去，顺手清过期的记录。
func (s *Service) watch(ctx context.Context) {
	defer s.wg.Done()
	offline := time.NewTicker(offlineEvery)
	send := time.NewTicker(sendEvery)
	defer offline.Stop()
	defer send.Stop()
	lastClean := s.now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-offline.C:
			if s.leading() {
				s.checkOffline(ctx)
			}
		case <-send.C:
			if s.leading() {
				s.flush(ctx)
			}
		}
		if s.now().Sub(lastClean) >= time.Hour {
			lastClean = s.now()
			if s.leading() {
				if err := s.db.WithContext(ctx).Where("created < ?", model.FromTime(s.now().Add(-keepDays*24*time.Hour))).
					Delete(&model.AlertEvent{}).Error; err != nil {
					s.log.Warn("清理过期的告警记录出错", "err", err)
				}
			}
		}
	}
}

// checkOffline 看每个应用的执行器：刚才还有在线的，现在一个都不在线了，记一条告警；重新有在线的，记一条恢复。
func (s *Service) checkOffline(ctx context.Context) {
	st := s.Settings()
	if !st.Enabled {
		return
	}
	now := s.now()
	var rows []struct {
		App      string
		Total    int64
		Live     int64
		LastBeat int64
	}
	err := s.db.WithContext(ctx).Raw(`SELECT app, COUNT(*) AS total, MAX(last_beat) AS last_beat,
		SUM(CASE WHEN last_beat >= ? THEN 1 ELSE 0 END) AS live FROM instances GROUP BY app`,
		model.FromTime(now.Add(-s.liveAfter)).Millis()).Scan(&rows).Error
	if err != nil {
		s.log.Warn("查执行器离线情况出错", "err", err)
		return
	}
	for _, row := range rows {
		subject := appSubject(row.App)
		switch {
		case row.Live > 0:
			app, last := row.App, row.LastBeat
			loc := s.location(ctx, app)
			title := "执行器恢复在线：" + app
			err := s.recovered(ctx, st, subject, KindOffline, KindOnline, title, func(first *model.AlertEvent) string {
				return fmt.Sprintf("应用：%s\n掉线时间：%s\n最近一次心跳：%s\n恢复时间：%s", app,
					stamp(first.Created, loc), stamp(model.FromTime(time.UnixMilli(last)), loc), stamp(model.FromTime(now), loc))
			}, loc.String())
			if err != nil {
				s.log.Warn("记「执行器恢复在线」出错", "app", app, "err", err)
			}
		case row.Total == 0 || !st.ExecutorOffline:
			// 没有实例报过心跳，或者关掉了这一项
		default:
			if err := s.wentOffline(ctx, st, subject, row.App, row.Total, row.LastBeat, now); err != nil {
				s.log.Warn("记「执行器全部离线」出错", "app", row.App, "err", err)
			}
		}
	}
}

// location 返回应用 app 的时区，通知里的时刻按它写：应用随心跳报上来的那个；它从没报过心跳（库里没有它的设置）时
// 用中心自己的时区，免得通知里写一个没人认的时刻。
func (s *Service) location(ctx context.Context, app string) *time.Location {
	var known int64
	if err := s.db.WithContext(ctx).Model(&model.AppSetting{}).Where("app = ?", app).Count(&known).Error; err != nil || known == 0 {
		return time.Local
	}
	if st, err := s.apps.Get(ctx, app); err == nil {
		if loc, err := st.Location(); err == nil {
			return loc
		}
	}
	return time.Local
}

// wentOffline 处理一个应用一个执行器都不在线：只报「刚掉线」的和「报过一次还没回来」的，只管有启用的任务的应用。
func (s *Service) wentOffline(ctx context.Context, st Settings, subject, app string, total, lastBeat int64, now time.Time) error {
	var open int64
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("subject = ? AND kind = ? AND recovered = ?", subject, KindOffline, false).
		Count(&open).Error; err != nil {
		return err
	}
	if open == 0 && lastBeat < model.FromTime(now.Add(-offlineWindow)).Millis() {
		return nil // 早就掉线了（中心刚启动，或者是很久以前的事），不算新出的事
	}
	var jobs int64
	if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("app = ? AND enabled = ? AND missing = ?", app, true, false).
		Count(&jobs).Error; err != nil {
		return err
	}
	if jobs == 0 || s.quiet(ctx, subject, KindOffline, st.Silence(), true) {
		return nil
	}
	loc := s.location(ctx, app)
	last := model.FromTime(time.UnixMilli(lastBeat))
	ago := now.Sub(lastBeatTime(lastBeat)).Round(time.Second)
	return s.add(ctx, &model.AlertEvent{
		Kind: KindOffline, Subject: subject, Title: "执行器全部离线：" + app, TZ: loc.String(),
		Text: fmt.Sprintf("应用：%s\n实例：%d 个，最近一次心跳：%s（%s 前）\n这个应用有 %d 个启用的任务，执行器回来之前都不会跑",
			app, total, stamp(last, loc), ago, jobs),
	})
}

func lastBeatTime(millis int64) time.Time { return time.UnixMilli(millis).In(time.Local) }

// flush 把到点该发的告警发出去。只有主实例做，所以同一条不会被两份中心各发一遍。
func (s *Service) flush(ctx context.Context) {
	st := s.Settings()
	if !st.Enabled {
		return
	}
	var list []model.AlertEvent
	err := s.db.WithContext(ctx).Where("status = ? AND next_at <= ?", StatusPending, model.FromTime(s.now())).
		Order("id").Limit(batch).Find(&list).Error
	if err != nil {
		s.log.Warn("取待发送的告警出错", "err", err)
		return
	}
	var wg sync.WaitGroup
	for i := range list {
		wg.Add(1)
		go func(ev *model.AlertEvent) {
			defer wg.Done()
			if err := s.deliver(ctx, st, ev); err != nil {
				s.log.Warn("发告警出错", "id", ev.ID, "err", err)
			}
		}(&list[i])
	}
	wg.Wait()
}

// deliver 把一条告警发到每个启用的渠道，再按结果改这条的状态。
func (s *Service) deliver(ctx context.Context, st Settings, ev *model.AlertEvent) error {
	channels := st.Channels()
	fails := make([]string, 0, len(channels))
	now := s.now()
	msg := Message{Title: ev.Title, Text: ev.Text, At: now, OK: ev.Kind == KindRecover || ev.Kind == KindOnline}
	if ev.TZ != "" {
		if loc, err := time.LoadLocation(ev.TZ); err == nil {
			msg.Loc = loc
		}
	}
	for _, ch := range channels {
		if err := st.Send(ctx, s.client, ch, msg); err != nil {
			s.log.Warn("告警没有发出去", "id", ev.ID, "channel", ch, "err", err)
			fails = append(fails, botName(ch)+"："+err.Error())
		}
	}
	at := model.FromTime(now)
	cols := map[string]any{"attempts": ev.Attempts + 1, "error": strings.Join(fails, "；")}
	switch {
	case len(channels) == 0:
		cols["status"], cols["error"] = StatusFailed, "没有启用的通知渠道"
	case len(fails) == 0:
		cols["status"], cols["sent"], cols["error"] = StatusSent, at, ""
	case len(fails) < len(channels):
		cols["status"], cols["sent"] = StatusSent, at // 有的渠道发出去了就算发出去了，没发出去的记在原因里
	case ev.Attempts+1 >= len(backoff):
		cols["status"] = StatusFailed
		s.log.Error("告警发送失败，不再重试", "id", ev.ID, "title", ev.Title, "err", cols["error"])
	default:
		cols["next_at"] = at.Add(backoff[ev.Attempts])
	}
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("id = ?", ev.ID).Updates(cols).Error; err != nil {
		return err
	}
	if s.OnEvent != nil {
		s.OnEvent(ev.Kind, cols["status"].(string))
	}
	return nil
}

// EventView 是「告警记录」表里的一行。
type EventView struct {
	ID       int64      `json:"id"`
	Kind     string     `json:"kind"`
	Title    string     `json:"title"`
	Text     string     `json:"text"`
	Status   string     `json:"status"`
	Error    string     `json:"error"`
	Attempts int        `json:"attempts"`
	Created  model.Time `json:"created"`
	Sent     model.Time `json:"sent"`
}

// EventFilter 是列告警时的筛选条件。零值是不限。
type EventFilter struct {
	Status string     // pending、sent、failed
	Kind   string     // fail、recover、offline、online
	From   model.Time // 出事时刻不早于它
	To     model.Time // 出事时刻早于它
}

// Events 列出告警，新的在前。
func (s *Service) Events(ctx context.Context, f EventFilter, page, size int) ([]EventView, int64, error) {
	q := s.db.WithContext(ctx).Model(&model.AlertEvent{})
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Kind != "" {
		q = q.Where("kind = ?", f.Kind)
	}
	if !f.From.IsZero() {
		q = q.Where("created >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created < ?", f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.AlertEvent
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]EventView, 0, len(rows))
	for _, r := range rows {
		out = append(out, EventView{ID: r.ID, Kind: r.Kind, Title: r.Title, Text: r.Text, Status: r.Status, Error: r.Error,
			Attempts: r.Attempts, Created: r.Created, Sent: r.Sent})
	}
	return out, total, nil
}

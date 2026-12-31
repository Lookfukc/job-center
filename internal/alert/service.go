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

// 告警的状态。
const (
	StatusPending = "pending" // 待发送
	StatusSent    = "sent"    // 已发送
	StatusFailed  = "failed"  // 重试之后仍发送失败
)

const (
	queueSize      = 256              // 等待判断的执行结果的最大排队数
	maxPerHour     = 50               // 一小时内最多记录的告警条数：超过通常表示异常规模过大或规则不当，用于避免告警数量过多
	keepDays       = 30               // 告警记录的保留天数
	offlineWindow  = 10 * time.Minute // 「近期在线」窗口：该时间段内有过心跳
	recoverSilence = 5 * time.Minute  // 恢复通知的去重窗口
	offlineEvery   = 15 * time.Second
	sendEvery      = 3 * time.Second
	batch          = 50
)

// backoff 是发送失败后的重试间隔；全部尝试后仍失败即视为发送失败。
var backoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute}

// Service 管理告警：判断是否需要告警、记录、发送。
type Service struct {
	db        *gorm.DB
	log       *slog.Logger
	apps      *apps.Service
	liveAfter time.Duration
	now       func() time.Time
	client    *http.Client
	cache     atomic.Pointer[Settings]
	queue     chan *model.JobRun
	Leader    func() bool // 当前中心实例是否为主实例；nil 时视为主实例

	// OnEvent 在写入一条告警后及每次发送完成后被调用（参数为类型和当时的状态）。供指标统计使用，未设置时不调用。
	OnEvent func(kind, status string)
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

// New 创建告警服务。liveAfter 是判定离线的心跳超时时长（与控制台「执行器」页使用的值相同）。
func New(db *gorm.DB, log *slog.Logger, settings *apps.Service, liveAfter time.Duration) *Service {
	return &Service{
		db: db, log: log, apps: settings, liveAfter: liveAfter, now: time.Now, client: httpClient,
		queue: make(chan *model.JobRun, queueSize),
	}
}

// SetClock 替换获取当前时间的函数（测试用）。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// SetHTTPClient 替换发送 HTTP 请求的客户端（测试用）。
func (s *Service) SetHTTPClient(c *http.Client) { s.client = c }

// RunFinished 是 runs.Service 的 OnFinished 钩子，在一次执行结束且数据库更新完成后被调用。
// 此处只将执行结果排入队列，耗时的查询由独立协程执行。
func (s *Service) RunFinished(run *model.JobRun, retried bool) {
	if !s.Settings().Enabled {
		return
	}
	switch run.Status {
	case model.RunFailed, model.RunLost:
		if retried {
			return // 仍会重试：待最后一次失败后再处理
		}
	case model.RunSuccess:
	default:
		return
	}
	select {
	case s.queue <- run:
	default:
		s.log.Warn("告警队列已满，执行结果未入队", "runId", run.ID)
	}
}

// Run 启动后台协程，ctx 结束时随之停止。
func (s *Service) Run(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.reload(ctx)
	s.wg.Add(3)
	go s.consume(ctx)
	go s.watch(ctx)
	go s.keepFresh(ctx)
}

// Stop 等待后台协程退出。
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
		s.log.Warn("告警设置读取失败，沿用上次的设置", "err", err)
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

// judge 判断一次刚结束的执行是否需要告警：失败时检查连续失败次数，成功时检查是否需要记录「任务恢复」。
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
		s.log.Warn("判断告警失败", "runId", run.ID, "err", err)
	}
}

func jobSubject(id uint64) string { return fmt.Sprintf("job:%d", id) }

// jobRecovered 处理任务执行成功：若此前已记录失败告警，则记录一条「任务恢复」。
func (s *Service) jobRecovered(ctx context.Context, st Settings, run *model.JobRun) error {
	subject := jobSubject(run.JobID)
	var open int64
	// 先检查是否存在未恢复的失败告警，不存在时无需查询任务
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).
		Where("subject = ? AND kind = ? AND recovered = ?", subject, KindFail, false).Count(&open).Error; err != nil || open == 0 {
		return err
	}
	var job model.Job
	if err := s.db.WithContext(ctx).Select("app", "name").Where("id = ?", run.JobID).First(&job).Error; err != nil {
		if isMissing(err) {
			return nil // 任务已删除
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

// failed 处理一次不再重试的失败：连续失败次数达到阈值且不在静默期内时，记录一条告警。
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
			return nil // 任务已删除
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

// failureStreak 统计任务截至当前的连续失败次数：最近一次成功之后的失败，且未创建重试的执行。
// 最多统计 500 条。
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

// failureText 生成「任务失败」告警的正文，时刻按应用自身的时区显示。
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
	case model.TriggerDep:
		return "依赖触发"
	}
	return trigger
}

func stamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(loc).Format("2006-01-02 15:04:05")
}

// oneLine 将多行文本合并为一行。
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " ")
}

// clip 将文本截断至 n 个字符以内。
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// recovered 处理对象恢复：将该对象未恢复的告警标记为已恢复，若其中有已发送的告警，则记录一条恢复通知。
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
	// 待发送的告警不再发送：异常已恢复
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
		return nil // 此前的告警均未发送时，不记录恢复通知
	}
	return s.add(ctx, &model.AlertEvent{Kind: okKind, Subject: subject, Title: title, Text: detail(&evs[0]), TZ: tz})
}

// quiet 判断对象 subject 在 window 时长内是否已记录过 kind 类型的告警（已记录则不重复记录）。
// openOnly 为真时仅统计未恢复的告警：异常发生、通知、恢复后再次发生时须重新通知，不视为重复。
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

// add 记录一条待发送的告警。
func (s *Service) add(ctx context.Context, ev *model.AlertEvent) error {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("created >= ?", model.FromTime(s.now().Add(-time.Hour))).Count(&n).Error
	if err != nil {
		return err
	}
	if n >= maxPerHour {
		s.log.Warn("一小时内的告警数量超过上限，本条未记录", "title", ev.Title)
		return nil
	}
	now := model.FromTime(s.now())
	ev.Status, ev.NextAt, ev.Created = StatusPending, now, now
	if err := s.db.WithContext(ctx).Create(ev).Error; err != nil {
		return err
	}
	s.log.Warn("产生告警", "title", ev.Title, "text", ev.Text)
	if s.OnEvent != nil {
		s.OnEvent(ev.Kind, ev.Status)
	}
	return nil
}

// watch 是主实例定期执行的任务：检查执行器是否离线，发送到期的告警，并清理过期的记录。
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
					s.log.Warn("清理过期告警记录失败", "err", err)
				}
			}
		}
	}
}

// checkOffline 检查各应用的执行器：此前有在线实例而现在全部离线时记录一条告警；重新有在线实例时记录一条恢复通知。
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
		s.log.Warn("查询执行器离线状态失败", "err", err)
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
				return fmt.Sprintf("应用：%s\n离线时间：%s\n最近一次心跳：%s\n恢复时间：%s", app,
					stamp(first.Created, loc), stamp(model.FromTime(time.UnixMilli(last)), loc), stamp(model.FromTime(now), loc))
			}, loc.String())
			if err != nil {
				s.log.Warn("记录「执行器恢复在线」告警失败", "app", app, "err", err)
			}
		case row.Total == 0 || !st.ExecutorOffline:
			// 无实例上报过心跳，或该项已关闭
		default:
			if err := s.wentOffline(ctx, st, subject, row.App, row.Total, row.LastBeat, now); err != nil {
				s.log.Warn("记录「执行器全部离线」告警失败", "app", row.App, "err", err)
			}
		}
	}
}

// location 返回应用 app 的时区，通知中的时刻按该时区显示：取应用随心跳上报的时区；应用从未上报心跳（数据库中无其设置）时
// 使用中心自身的时区，避免通知中显示无法识别的时刻。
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

// wentOffline 处理应用全部执行器离线：仅记录「刚离线」和「已记录过且尚未恢复」两种情况，且仅处理有启用任务的应用。
func (s *Service) wentOffline(ctx context.Context, st Settings, subject, app string, total, lastBeat int64, now time.Time) error {
	var open int64
	if err := s.db.WithContext(ctx).Model(&model.AlertEvent{}).Where("subject = ? AND kind = ? AND recovered = ?", subject, KindOffline, false).
		Count(&open).Error; err != nil {
		return err
	}
	if open == 0 && lastBeat < model.FromTime(now.Add(-offlineWindow)).Millis() {
		return nil // 早已离线（中心刚启动，或离线时间久远），不视为新事件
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
		Text: fmt.Sprintf("应用：%s\n实例：%d 个，最近一次心跳：%s（%s 前）\n该应用有 %d 个启用的任务，执行器恢复在线前不会执行",
			app, total, stamp(last, loc), ago, jobs),
	})
}

func lastBeatTime(millis int64) time.Time { return time.UnixMilli(millis).In(time.Local) }

// flush 发送到期的待发送告警。仅主实例执行，避免同一告警被多个中心实例重复发送。
func (s *Service) flush(ctx context.Context) {
	st := s.Settings()
	if !st.Enabled {
		return
	}
	var list []model.AlertEvent
	err := s.db.WithContext(ctx).Where("status = ? AND next_at <= ?", StatusPending, model.FromTime(s.now())).
		Order("id").Limit(batch).Find(&list).Error
	if err != nil {
		s.log.Warn("查询待发送告警失败", "err", err)
		return
	}
	var wg sync.WaitGroup
	for i := range list {
		wg.Add(1)
		go func(ev *model.AlertEvent) {
			defer wg.Done()
			if err := s.deliver(ctx, st, ev); err != nil {
				s.log.Warn("发送告警失败", "id", ev.ID, "err", err)
			}
		}(&list[i])
	}
	wg.Wait()
}

// deliver 将一条告警发送至每个启用的渠道，再按结果更新该告警的状态。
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
			s.log.Warn("告警发送失败", "id", ev.ID, "channel", ch, "err", err)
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
		cols["status"], cols["sent"] = StatusSent, at // 任一渠道发送成功即视为已发送，未发送成功的渠道记录在原因中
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

// EventView 是「告警记录」表格中的一行。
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

// EventFilter 是查询告警列表的筛选条件。零值表示不限。
type EventFilter struct {
	Status string     // pending、sent、failed
	Kind   string     // fail、recover、offline、online
	From   model.Time // 告警发生时刻不早于该值
	To     model.Time // 告警发生时刻早于该值
}

// Events 按创建时间倒序列出告警。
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

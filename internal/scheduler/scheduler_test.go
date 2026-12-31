package scheduler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/store"
)

// fakeExecutor 是测试用的模拟执行器：接收中心的下发、终止和查询请求，并按测试设置回应。
type fakeExecutor struct {
	addr  string
	srv   *httptest.Server
	token string

	mu       sync.Mutex
	runs     []executor.RunRequest // 收到的下发请求，按先后顺序
	kills    []string              // 收到的终止请求
	runMode  string                // ok：接收；error：返回 500；hang：不应答，等待中心超时
	statuses map[string]string     // runId → running、success、failed；不存在的返回 404
	// statusGate 不为 nil 时，状态查询等待其关闭后才应答（用于验证看门狗是否并发查询）；statusPeak 记录同时处理中的状态查询数的峰值
	statusGate chan struct{}
	statusLive atomic.Int32
	statusPeak atomic.Int32
}

func newFakeExecutor(t *testing.T, token string) *fakeExecutor {
	f := &fakeExecutor{token: token, runMode: "ok", statuses: map[string]string{}}
	mux := http.NewServeMux()
	guard := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get(executor.TokenHeader) != token {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("POST /run", func(w http.ResponseWriter, r *http.Request) {
		if !guard(w, r) {
			return
		}
		var req executor.RunRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		mode := f.runMode
		f.runs = append(f.runs, req)
		f.statuses[req.RunID] = model.RunRunning
		f.mu.Unlock()
		switch mode {
		case "error":
			w.WriteHeader(http.StatusInternalServerError)
		case "hang":
			<-r.Context().Done() // 不应答，直到中心放弃请求
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
	mux.HandleFunc("GET /run/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		if !guard(w, r) {
			return
		}
		live := f.statusLive.Add(1)
		for peak := f.statusPeak.Load(); live > peak && !f.statusPeak.CompareAndSwap(peak, live); peak = f.statusPeak.Load() {
		}
		defer f.statusLive.Add(-1)
		f.mu.Lock()
		gate := f.statusGate
		st, ok := f.statuses[r.PathValue("id")]
		f.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
			}
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(executor.RunStatus{Status: st, Result: "done", Started: "2026-12-01T00:00:00Z", Finished: "2026-12-01T00:00:01Z"})
	})
	mux.HandleFunc("POST /kill", func(w http.ResponseWriter, r *http.Request) {
		if !guard(w, r) {
			return
		}
		var body struct {
			RunID string `json:"runId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.kills = append(f.kills, body.RunID)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	f.addr = strings.TrimPrefix(f.srv.URL, "http://")
	return f
}

func (f *fakeExecutor) setStatus(runID, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[runID] = status
}

func (f *fakeExecutor) forget(runID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.statuses, runID)
}

func (f *fakeExecutor) setRunMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runMode = mode
}

// gateStatus 设置 gate：此后的状态查询等待 gate 关闭后才应答。
func (f *fakeExecutor) gateStatus(gate chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusGate = gate
}

func (f *fakeExecutor) delivered() []executor.RunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]executor.RunRequest(nil), f.runs...)
}

func (f *fakeExecutor) killed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.kills...)
}

// clock 是测试中可调整的时钟。
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

type env struct {
	t       *testing.T
	ctx     context.Context
	db      *gorm.DB
	clock   *clock
	jobs    *jobs.Service
	runs    *runs.Service
	sched   *Scheduler
	exec    *fakeExecutor
	setting apps.Settings // 模拟执行器在心跳中上报的应用设置
}

func newEnv(t *testing.T, autoCreate bool) *env {
	t.Helper()
	cfg := &config.Config{Database: testDatabase(t)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.Open(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	empty(t, db)
	ctx := context.Background()
	if err := store.Migrate(ctx, db, "test"); err != nil {
		t.Fatal(err)
	}
	// 建表清单由 store 维护；此处保证依赖表存在，清单补上之后为空操作
	if err := db.AutoMigrate(&model.JobDependency{}); err != nil {
		t.Fatal(err)
	}
	c := &clock{at: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	exec := newFakeExecutor(t, "executor-token")
	client := executor.NewClient("executor-token")
	settings := apps.New(db)
	jobsSvc := jobs.New(db, log, settings, "test")
	runsSvc := runs.New(db, log, client)
	jobsSvc.SetClock(c.Now)
	runsSvc.SetClock(c.Now)
	sched := New(db, log, client, jobsSvc, runsSvc, settings, "test", time.Second)
	sched.now = c.Now
	jobsSvc.Killer = runsSvc.KillRemote
	return &env{t: t, ctx: ctx, db: db, clock: c, jobs: jobsSvc, runs: runsSvc, sched: sched, exec: exec, setting: apps.Settings{AutoCreate: autoCreate}}
}

// testDatabase 返回测试使用的数据库。设置 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）时连接该库，
// 并在每个用例开始前删除并重建库中的全部表，因此须指向专用于测试的库。未设置时使用临时目录中的 SQLite。
func testDatabase(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// empty 删除数据库中的全部表。仅用于 JOB_CENTER_TEST_DATABASE 指向的测试库。
func empty(t *testing.T, db *gorm.DB) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")) == "" {
		return
	}
	if err := db.Exec("DROP TABLE IF EXISTS run_logs, job_runs, jobs, job_dependencies, instances, app_settings, sessions, admins, locks").Error; err != nil {
		t.Fatal(err)
	}
}

// settings 返回模拟执行器在心跳中上报的应用设置。
func (e *env) settings() *apps.Settings { return &e.setting }

// tick 执行一拍调度，并等待进行中的下发全部完成。
func (e *env) tick() {
	e.t.Helper()
	e.sched.tick(e.ctx)
	e.sched.wg.Wait()
}

// heartbeat 使模拟执行器上报一次心跳。
func (e *env) heartbeat(specs ...model.JobSpec) {
	e.t.Helper()
	err := e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{
		Settings: e.settings(), App: "demo", Address: e.exec.addr, Name: "demo-1", Version: "1.0.0", Jobs: specs,
	})
	if err != nil {
		e.t.Fatalf("心跳失败: %v", err)
	}
}

func (e *env) jobID(name string) uint64 {
	e.t.Helper()
	list, _, err := e.jobs.List(e.ctx, jobs.Filter{App: "demo", Keyword: name})
	if err != nil || len(list) != 1 {
		e.t.Fatalf("未找到任务 %s：%v（共 %d 个）", name, err, len(list))
	}
	id, _ := strconv.ParseUint(list[0].ID, 10, 64)
	return id
}

// trigger 手动触发一次，返回创建的执行记录。
func (e *env) trigger(id uint64) model.JobRun {
	e.t.Helper()
	run, err := e.jobs.TriggerNow(e.ctx, id, "admin", nil, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

// run 读取一条执行记录的当前状态。
func (e *env) run(runID string) model.JobRun {
	e.t.Helper()
	var row model.JobRun
	if err := e.db.Where("id = ?", runID).First(&row).Error; err != nil {
		e.t.Fatal(err)
	}
	return row
}

// runCount 统计一个任务在指定状态下的执行数量。
func (e *env) runCount(id uint64, status string) int64 {
	e.t.Helper()
	rows := e.runsIn(id, status)
	return int64(len(rows))
}

// runsIn 读取一个任务在指定状态下的全部执行记录。
func (e *env) runsIn(id uint64, status string) []model.JobRun {
	e.t.Helper()
	var rows []model.JobRun
	if err := e.db.Where("job_id = ? AND status = ?", id, status).Find(&rows).Error; err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *env) reportFailed(runID string) {
	e.t.Helper()
	if _, applied, err := e.runs.Report(e.ctx, runID, runs.ReportRequest{Status: model.RunFailed}); !applied || err != nil {
		e.t.Fatalf("失败上报未被采纳: applied=%v err=%v", applied, err)
	}
}

func strp(s string) *string { return &s }
func intp(n int) *int       { return &n }

func TestHeartbeatAutoCreateCronDispatchAndReport(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "sync-orders", JobDecl: model.JobDecl{Cron: "@every 1m", TimeoutSec: 30, Param: "x=1"}}
	e.heartbeat(spec)
	id := e.jobID("sync-orders")

	// 未到点：不下发任何执行。
	e.tick()
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("未到点时不应下发，实际下发 %d 次", n)
	}

	// 到点：创建执行记录并下发到模拟执行器。
	e.clock.Advance(61 * time.Second)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 1 {
		t.Fatalf("应下发 1 次，实际 %d 次", len(got))
	}
	if got[0].App != "demo" || got[0].JobName != "sync-orders" || got[0].Param != "x=1" || got[0].TimeoutSec != 30 || got[0].Attempt != 0 {
		t.Errorf("下发内容不正确: %+v", got[0])
	}
	if e.runCount(id, model.RunRunning) != 1 {
		t.Fatalf("应有 1 条执行中的执行记录")
	}
	first := e.run(got[0].RunID)
	if first.Address != e.exec.addr || first.Trigger != model.TriggerCron {
		t.Errorf("执行记录不正确: %+v", first)
	}
	view, err := e.jobs.Get(e.ctx, id)
	if err != nil || !view.NextTrigger.Time.After(e.clock.Now()) {
		t.Errorf("到点后应推进下一次触发时刻: %+v %v", view.NextTrigger, err)
	}

	// 阻塞策略为「排队」的任务：前一次尚未结束，第二次到点仅创建排队中的执行记录，不下发。
	var queuedID string
	e.clock.Advance(time.Minute)
	e.heartbeat(spec) // 上次心跳已超过 90 秒，先续报心跳使实例保持在线
	e.tick()
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("前一次尚未结束，不应再次下发: %d", n)
	}
	if queued := e.runsIn(id, model.RunQueued); len(queued) != 1 {
		t.Fatalf("第二次到点应创建排队中的执行记录: %+v", queued)
	} else {
		queuedID = queued[0].ID
	}

	// 执行器上报结果：第一次成功后，排队中的第二次随即下发。
	run, applied, err := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{
		Status: model.RunSuccess, Result: "ok 3", StartedAt: "2026-12-01T08:01:00Z", FinishedAt: "2026-12-01T08:01:05Z",
		Logs: []runs.LogLine{{Message: "开始"}, {Level: "WARN", Message: "慢了一拍", At: "2026-12-01T08:01:03Z"}},
	})
	if err != nil || !applied || run.Status != model.RunSuccess || run.Result != "ok 3" || !run.Started.Time.Equal(time.Date(2026, 12, 1, 8, 1, 0, 0, time.UTC)) {
		t.Fatalf("结果上报应被采纳: applied=%v %+v err=%v", applied, run, err)
	}
	// 执行成功不重试：排队中的仍是定时触发的那一次。
	if queued := e.runsIn(id, model.RunQueued); len(queued) != 1 || queued[0].ID != queuedID {
		t.Fatalf("成功的执行不应重试: %+v", queued)
	}
	view, _ = e.jobs.Get(e.ctx, id)
	if view.LastStatus != model.RunQueued {
		t.Errorf("最近一次创建的执行记录为排队中的那一次，应为 queued: %s", view.LastStatus)
	}
	logs, err := e.runs.Logs(e.ctx, first.ID, runs.LogFilter{})
	if err != nil || len(logs) != 2 || logs[0].Message != "开始" || logs[1].Level != "warn" {
		t.Errorf("日志不正确: %+v %v", logs, err)
	}
	e.tick()
	got = e.exec.delivered()
	if len(got) != 2 || got[1].RunID != queuedID {
		t.Fatalf("前一次结束后排队中的执行应下发: %+v", got)
	}
	// 最近一次执行更新为刚下发的这一次。
	view, _ = e.jobs.Get(e.ctx, id)
	if view.LastStatus != model.RunRunning {
		t.Errorf("最近一次执行应为刚下发的那一次，状态应为 running: %s", view.LastStatus)
	}

	// 已结束的执行再次上报结果时不采纳。
	if _, applied, _ := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{Status: model.RunFailed}); applied {
		t.Error("已结束的执行再次上报结果不应采纳")
	}
}

func TestTriggerNowDispatch(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "cleanup"})
	run := e.trigger(e.jobID("cleanup"))
	if run.Status != model.RunQueued || run.Trigger != model.TriggerManual || run.Operator != "admin" {
		t.Fatalf("手动触发的执行记录不正确: %+v", run)
	}
	e.tick()
	if got := e.exec.delivered(); len(got) != 1 || got[0].RunID != run.ID || got[0].JobName != "cleanup" {
		t.Fatalf("手动触发的执行应已下发: %+v", got)
	}
	if e.run(run.ID).Status != model.RunRunning {
		t.Fatalf("下发后应为执行中: %+v", e.run(run.ID))
	}
	view, err := e.jobs.Get(e.ctx, e.jobID("cleanup"))
	if err != nil || view.LastStatus != model.RunRunning {
		t.Errorf("任务的最近一次执行应为刚下发的那一次: %+v %v", view.LastStatus, err)
	}
	e.runs.Report(e.ctx, run.ID, runs.ReportRequest{Status: model.RunSuccess})
	if view, err = e.jobs.Get(e.ctx, e.jobID("cleanup")); err != nil || view.LastStatus != model.RunSuccess {
		t.Errorf("上报成功后任务的最近一次执行应为 success: %+v %v", view.LastStatus, err)
	}
}

func TestDispatchFailureAndRetry(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "flaky", JobDecl: model.JobDecl{RetryCount: 2, RetryIntervalSec: 5}})
	id := e.jobID("flaky")

	// 执行器返回 500：视为未收到明确应答，记为失联，不重试。
	e.exec.setRunMode("error")
	lost := e.trigger(id)
	e.tick()
	if row := e.run(lost.ID); row.Status != model.RunLost || !strings.Contains(row.Error, "失联") {
		t.Fatalf("5xx 应记为失联且不重试: %+v", row)
	}
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("应仅下发 1 次: %d", n)
	}

	// 正常应答后失败：按设置重试两次，间隔 5 秒。
	e.exec.setRunMode("ok")
	first := e.trigger(id)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("应已下发并标记为 running: %+v", row)
	}
	e.reportFailed(first.ID)
	retry1 := e.retryOf(first.ID)
	if retry1.Status != model.RunQueued || retry1.Attempt != 1 || retry1.Trigger != model.TriggerRetry || retry1.RetryOf != first.ID {
		t.Fatalf("失败后应创建一次重试执行记录: %+v", retry1)
	}
	if e.run(first.ID).Status != model.RunFailed {
		t.Errorf("上报失败后第一次执行应为 failed: %+v", e.run(first.ID))
	}
	// 重试时刻未到：不下发。
	e.tick()
	if n := len(e.exec.delivered()); n != 2 {
		t.Fatalf("未到重试间隔不应下发: %d", n)
	}
	e.clock.Advance(6 * time.Second)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 3 || got[2].Attempt != 1 || got[2].RunID != retry1.ID {
		t.Fatalf("到达重试间隔后应下发重试: %+v", got)
	}
	e.reportFailed(retry1.ID)
	retry2 := e.retryOf(retry1.ID)
	if retry2.Attempt != 2 || retry2.RetryOf != retry1.ID {
		t.Fatalf("第一次重试失败后应创建第二次重试执行记录: %+v", retry2)
	}
	e.clock.Advance(6 * time.Second)
	e.tick()
	if n := len(e.exec.delivered()); n != 4 {
		t.Fatalf("第二次重试应已下发: %d", n)
	}
	e.reportFailed(retry2.ID)
	if n := e.runCount(id, model.RunQueued); n != 0 {
		t.Fatalf("重试次数用尽后不应再创建执行记录: 排队 %d 条", n)
	}
	if total := e.runCount(id, model.RunFailed); total != 3 {
		t.Errorf("应共失败三次（首次 + 两次重试）: %d", total)
	}
}

// retryOf 返回某次执行创建的重试执行记录。
func (e *env) retryOf(runID string) model.JobRun {
	e.t.Helper()
	var row model.JobRun
	err := e.db.Where("retry_of = ?", runID).First(&row).Error
	if err != nil {
		e.t.Fatalf("未找到 %s 的重试执行记录: %v", runID, err)
	}
	return row
}

func TestNoLiveInstanceIsFailed(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "alone"})
	id := e.jobID("alone")
	// 心跳超过 90 秒即视为离线。
	e.clock.Advance(2 * time.Minute)
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || !strings.Contains(row.Error, "没有在线的执行器") {
		t.Fatalf("无在线实例应记为失败: %+v", row)
	}
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("无在线实例不应下发: %d", n)
	}
}

func TestWatchdogLostThenLateReport(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "w"})
	run := e.trigger(e.jobID("w"))
	e.tick()

	// 模拟执行器「重启」：状态查询返回 404。未设置超时的执行在 5 分钟后开始查询。
	e.exec.forget(run.ID)
	e.clock.Advance(5*time.Minute + time.Second)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunLost || !strings.Contains(row.Error, "不存在该执行记录") {
		t.Fatalf("执行器中不存在该执行记录时应记为失联: %+v", row)
	}

	// 迟到的结果即为最终结果。
	if _, applied, err := e.runs.Report(e.ctx, run.ID, runs.ReportRequest{Status: model.RunSuccess, Result: "late"}); err != nil || !applied {
		t.Fatalf("失联执行的迟到结果应被采纳: %v %v", applied, err)
	}
	if row := e.run(run.ID); row.Status != model.RunSuccess || row.Result != "late" {
		t.Fatalf("应更新为迟到的结果: %+v", row)
	}
}

func TestWatchdogCollectsAndTimesOut(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "slow", JobDecl: model.JobDecl{TimeoutSec: 60}}
	e.heartbeat(spec)
	id := e.jobID("slow")

	// 第一次：执行器未能上报结果，看门狗查询到结果。
	first := e.trigger(id)
	e.tick()
	e.exec.setStatus(first.ID, model.RunSuccess)
	e.clock.Advance(90*time.Second + time.Second) // 超时 60 秒 + 30 秒宽限
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunSuccess || row.Result != "done" {
		t.Fatalf("看门狗查询到的结果应写入数据库: %+v", row)
	}

	// 第二次：持续执行中，超过超时时间：终止并通知执行器。
	e.heartbeat(spec) // 时钟已推进 90 秒，先续报心跳使实例保持在线
	second := e.trigger(id)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunRunning {
		t.Fatalf("第二次执行应已下发: %+v", row)
	}
	e.clock.Advance(89 * time.Second)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunRunning {
		t.Fatalf("宽限期未结束不应终止: %+v", row)
	}
	e.clock.Advance(2 * time.Second)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunKilled || !strings.Contains(row.Error, "超时") {
		t.Fatalf("超过超时时间应终止: %+v", row)
	}
	if k := e.exec.killed(); len(k) != 1 || k[0] != second.ID {
		t.Errorf("应通知执行器终止: %v", k)
	}
}

func TestManualKill(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "k"})
	id := e.jobID("k")
	queued := e.trigger(id)
	if _, err := e.runs.Kill(e.ctx, queued.ID, ""); err != nil {
		t.Fatal(err)
	}
	if row := e.run(queued.ID); row.Status != model.RunKilled || row.Error != "人工终止" {
		t.Fatalf("排队中的执行应直接作废: %+v", row)
	}
	e.tick()
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("作废的执行不应下发: %d", n)
	}

	running := e.trigger(id)
	e.tick()
	if _, err := e.runs.Kill(e.ctx, running.ID, "误操作"); err != nil {
		t.Fatal(err)
	}
	if row := e.run(running.ID); row.Status != model.RunKilled || row.Error != "误操作" {
		t.Fatalf("执行中的执行应标记为终止: %+v", row)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(e.exec.killed()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if k := e.exec.killed(); len(k) != 1 || k[0] != running.ID {
		t.Errorf("应通知执行器终止: %v", k)
	}
}

func TestBlockStrategiesOnTrigger(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(
		model.JobSpec{Name: "drop", JobDecl: model.JobDecl{BlockStrategy: model.BlockDiscard}},
		model.JobSpec{Name: "cover", JobDecl: model.JobDecl{BlockStrategy: model.BlockCover}},
	)
	drop, cover := e.jobID("drop"), e.jobID("cover")
	// 两个任务各手动触发一次，使其均处于执行中。
	e.trigger(drop)
	e.trigger(cover)
	e.tick()
	if n := len(e.exec.delivered()); n != 2 {
		t.Fatalf("两个任务应各下发 1 次: %d", n)
	}
	if r := e.trigger(drop); r.Status != model.RunSkipped {
		t.Errorf("丢弃：第二次应直接作废: %+v", r)
	}
	second := e.trigger(cover)
	if second.Status != model.RunQueued {
		t.Fatalf("覆盖：第二次应排队中: %+v", second)
	}
	var first model.JobRun
	e.db.Where("job_id = ? AND id <> ?", cover, second.ID).First(&first)
	if row := e.run(first.ID); row.Status != model.RunKilled || !strings.Contains(row.Error, "覆盖") {
		t.Errorf("覆盖：前一次执行应被终止: %+v", row)
	}
	e.tick()
	if got := e.exec.delivered(); len(got) != 3 || got[2].RunID != second.ID {
		t.Errorf("覆盖后这一次应立即下发: %+v", got)
	}
}

// triggerAndCollect 手动触发一次、等待下发完成、上报成功，返回该次执行记录。
// 每次先将时钟推进 1 秒：使各次执行的结束时刻不同，「最近一次成功的实例」才有确定的结果。
func (e *env) triggerAndCollect(id uint64) model.JobRun {
	e.t.Helper()
	e.clock.Advance(time.Second)
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunRunning {
		e.t.Fatalf("执行应已下发: %+v", row)
	}
	e.runs.Report(e.ctx, run.ID, runs.ReportRequest{Status: model.RunSuccess})
	return e.run(run.ID)
}

func TestRoundRobinRoutes(t *testing.T) {
	e := newEnv(t, true)
	other := newFakeExecutor(t, "executor-token")
	spec := model.JobSpec{Name: "rr", JobDecl: model.JobDecl{RouteStrategy: model.RouteRound}}
	e.heartbeat(spec)
	id := e.jobID("rr")
	// 同一任务由两个实例上报的设置须一致；不一致时以地址靠后的实例为准，否则路由策略会被改变。
	beatOther := func() {
		e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: other.addr, Name: "demo-2", Jobs: []model.JobSpec{spec}})
	}
	beatOther()
	if live, err := e.jobs.Live(e.ctx, "demo", e.clock.Now()); err != nil || len(live) != 2 {
		t.Fatalf("应有 2 个在线实例: %v %v", live, err)
	}

	// 轮询：两次执行下发到两个不同的实例。
	first := e.triggerAndCollect(id)
	if first.Address != e.exec.addr && first.Address != other.addr {
		t.Fatalf("第一次应下发到一个在线实例: %q", first.Address)
	}
	second := e.triggerAndCollect(id)
	if second.Address == first.Address {
		t.Fatalf("轮询应切换到另一个实例: %q / %q", first.Address, second.Address)
	}

	// 故障转移：优先下发到最近一次成功的实例。
	e.jobs.Update(e.ctx, id, jobs.UpdateRequest{JobOverrides: model.JobOverrides{RouteStrategy: strp(model.RouteFailover)}})
	third := e.triggerAndCollect(id)
	if third.Address != second.Address {
		t.Fatalf("故障转移应下发到最近一次成功的实例: %q（应为 %q）", third.Address, second.Address)
	}
	// 该实例上一次执行失败：改选另一个在线实例。
	e.triggerAndFail(id)
	if fifth := e.triggerAndCollect(id); fifth.Address == third.Address {
		t.Fatalf("最近一次成功的实例失败后应改选其它实例: %q", fifth.Address)
	}
	// 另一个实例也失败，在线实例均失败过：下发到最近一次成功的实例。
	e.triggerAndFail(id)
	if sixth := e.triggerAndCollect(id); sixth.Address != third.Address {
		t.Fatalf("在线实例均失败过时应下发到最近一次成功的实例: %q（应为 %q）", sixth.Address, third.Address)
	}
	// 该实例离线后，改选另一个实例。
	e.clock.Advance(2 * time.Minute)
	beatOther()
	if seventh := e.triggerAndCollect(id); seventh.Address != other.addr {
		t.Fatalf("上次的实例离线后应改选其它在线实例: %q（应为 %q）", seventh.Address, other.addr)
	}
}

// triggerAndFail 手动触发一次、等待下发完成、上报失败。
func (e *env) triggerAndFail(id uint64) {
	e.t.Helper()
	e.clock.Advance(time.Second)
	run := e.trigger(id)
	e.tick()
	e.reportFailed(run.ID)
}

func TestOnlyInstancesReportingTheJobAreUsed(t *testing.T) {
	e := newEnv(t, true)
	other := newFakeExecutor(t, "executor-token")
	otherSpec := model.JobSpec{Name: "other-only"}
	// 应用有两个在线实例，各自上报不同的任务。
	e.heartbeat(model.JobSpec{Name: "mine"})
	e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: other.addr, Name: "demo-2", Jobs: []model.JobSpec{otherSpec}})

	if run := e.triggerAndCollect(e.jobID("mine")); run.Address != e.exec.addr {
		t.Errorf("任务仅在第一个实例中上报，应下发到该实例: %q", run.Address)
	}
	if run := e.triggerAndCollect(e.jobID("other-only")); run.Address != other.addr {
		t.Errorf("任务仅在第二个实例中上报，应下发到该实例: %q", run.Address)
	}
	if n := e.exec.countDelivered("other-only"); n != 0 {
		t.Errorf("第一个实例未上报该任务，不应下发到该实例: %d 次", n)
	}
	if n := other.countDelivered("mine"); n != 0 {
		t.Errorf("第二个实例未上报该任务，不应下发到该实例: %d 次", n)
	}

	// 在控制台创建的任务没有执行器上报：无法下发，失败原因须明确。
	view, err := e.jobs.Create(e.ctx, jobs.CreateRequest{App: "demo", Name: "ghost"})
	if err != nil {
		t.Fatal(err)
	}
	ghost, _ := strconv.ParseUint(view.ID, 10, 64)
	run := e.trigger(ghost)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || !strings.Contains(row.Error, "上报该任务") {
		t.Errorf("无实例上报的任务应记为失败并说明原因: %+v", row)
	}
}

// countDelivered 统计模拟执行器收到某任务的下发次数。
func (f *fakeExecutor) countDelivered(jobName string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.runs {
		if r.JobName == jobName {
			n++
		}
	}
	return n
}

func TestCodeChangeKeepsOverridesAndFlagsMissing(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "a", JobDecl: model.JobDecl{Cron: "@every 1m", TimeoutSec: 10}})
	id := e.jobID("a")
	if _, err := e.jobs.Update(e.ctx, id, jobs.UpdateRequest{JobOverrides: model.JobOverrides{TimeoutSec: intp(99)}}); err != nil {
		t.Fatal(err)
	}
	// 代码中修改了定时表达式和超时：定时随之更新，控制台中修改的超时保持不变。
	e.heartbeat(model.JobSpec{Name: "a", JobDecl: model.JobDecl{Cron: "@every 5m", TimeoutSec: 20}})
	view, _ := e.jobs.Get(e.ctx, id)
	if view.Cron != "@every 5m" || view.TimeoutSec != 99 {
		t.Errorf("代码变更应生效、控制台中修改的设置应保留: cron=%s timeout=%d", view.Cron, view.TimeoutSec)
	}
	if !view.FromCode {
		t.Error("应为代码中声明的任务")
	}
	// 代码中删除该任务：在线实例不再上报，标记为 Missing 并停止定时触发。
	// 全部实例上报空清单不视为删除：可能仅为任务尚未加载。
	e.heartbeat(model.JobSpec{Name: "b"})
	view, _ = e.jobs.Get(e.ctx, id)
	if !view.Missing || !view.NextTrigger.Time.IsZero() {
		t.Errorf("代码中删除后应标记为 Missing 并停止定时触发: %+v", view)
	}
	// Missing 状态的任务不可手动触发。
	if _, err := e.jobs.TriggerNow(e.ctx, id, "admin", nil, false); err == nil {
		t.Error("代码中已删除的任务不应可触发")
	}
	// 重新加回：清除 Missing 标记，恢复定时触发。
	e.heartbeat(model.JobSpec{Name: "a", JobDecl: model.JobDecl{Cron: "@every 5m", TimeoutSec: 20}})
	view, _ = e.jobs.Get(e.ctx, id)
	if view.Missing || view.TimeoutSec != 99 || view.NextTrigger.Time.IsZero() {
		t.Errorf("重新加回后应恢复: %+v", view)
	}
}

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

// fakeExecutor 是一个假的执行器：收中心的下发、终止和查询，按测试设的方式回应。
type fakeExecutor struct {
	addr  string
	srv   *httptest.Server
	token string

	mu       sync.Mutex
	runs     []executor.RunRequest // 收到的下发，按先后
	kills    []string              // 收到的终止
	runMode  string                // ok：收下；error：回 500；hang：不回，等中心超时
	statuses map[string]string     // runId → running、success、failed；没有的回 404
	// statusGate 不是 nil 时，状态查询都等到它关掉再回（测看门狗是不是同时问的）；statusPeak 是同时在处理的状态查询最多到过几个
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
			<-r.Context().Done() // 一直不回，直到中心放弃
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

// gateStatus 让之后的状态查询都等到 gate 关掉再回。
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

// clock 是测试里可以拨的钟。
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
	setting apps.Settings // 假执行器在心跳里报的应用设置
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

// testDatabase 是这套测试要连的数据库。设了 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）就连那一个库，
// 并且每个用例开始前把库里的表全部删掉重建，所以要指向一个专门用来跑测试的库。没设就用临时目录里的 SQLite。
func testDatabase(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// empty 清空库里的全部表。只对 JOB_CENTER_TEST_DATABASE 指过去的测试库用。
func empty(t *testing.T, db *gorm.DB) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")) == "" {
		return
	}
	if err := db.Exec("DROP TABLE IF EXISTS run_logs, job_runs, jobs, instances, app_settings, sessions, admins, locks").Error; err != nil {
		t.Fatal(err)
	}
}

// settings 是假执行器在心跳里报的应用设置。
func (e *env) settings() *apps.Settings { return &e.setting }

// tick 拨一下调度，并等在途的下发都发完。
func (e *env) tick() {
	e.t.Helper()
	e.sched.tick(e.ctx)
	e.sched.wg.Wait()
}

// heartbeat 让假执行器报一次心跳。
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
		e.t.Fatalf("找不到任务 %s: %v (%d 个)", name, err, len(list))
	}
	id, _ := strconv.ParseUint(list[0].ID, 10, 64)
	return id
}

// trigger 手动触发一次，返回登记下来的那次执行。
func (e *env) trigger(id uint64) model.JobRun {
	e.t.Helper()
	run, err := e.jobs.TriggerNow(e.ctx, id, "admin", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

// run 取某一次执行现在的样子。
func (e *env) run(runID string) model.JobRun {
	e.t.Helper()
	var row model.JobRun
	if err := e.db.Where("id = ?", runID).First(&row).Error; err != nil {
		e.t.Fatal(err)
	}
	return row
}

// runCount 数一项任务某种状态下有几次执行。
func (e *env) runCount(id uint64, status string) int64 {
	e.t.Helper()
	rows := e.runsIn(id, status)
	return int64(len(rows))
}

// runsIn 取一项任务某种状态下的全部执行。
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
		e.t.Fatalf("上报失败没被采纳: applied=%v err=%v", applied, err)
	}
}

func strp(s string) *string { return &s }
func intp(n int) *int       { return &n }

func TestHeartbeatAutoCreateCronDispatchAndReport(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "sync-orders", JobDecl: model.JobDecl{Cron: "@every 1m", TimeoutSec: 30, Param: "x=1"}}
	e.heartbeat(spec)
	id := e.jobID("sync-orders")

	// 还没到点：什么也不发。
	e.tick()
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("没到点就发了 %d 次", n)
	}

	// 到点了：登记成执行并发给假执行器。
	e.clock.Advance(61 * time.Second)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 1 {
		t.Fatalf("应下发 1 次，实际 %d 次", len(got))
	}
	if got[0].App != "demo" || got[0].JobName != "sync-orders" || got[0].Param != "x=1" || got[0].TimeoutSec != 30 || got[0].Attempt != 0 {
		t.Errorf("下发的内容不对: %+v", got[0])
	}
	if e.runCount(id, model.RunRunning) != 1 {
		t.Fatalf("应有一次执行中的执行")
	}
	first := e.run(got[0].RunID)
	if first.Address != e.exec.addr || first.Trigger != model.TriggerCron {
		t.Errorf("执行记录不对: %+v", first)
	}
	view, err := e.jobs.Get(e.ctx, id)
	if err != nil || !view.NextTrigger.Time.After(e.clock.Now()) {
		t.Errorf("到点之后应推好下一次触发的时刻: %+v %v", view.NextTrigger, err)
	}

	// 串行的任务：上一次还没跑完，第二次到点只排队，不发。
	var queuedID string
	e.clock.Advance(time.Minute)
	e.heartbeat(spec) // 上一次心跳已经过了 90 秒，先让实例续上
	e.tick()
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("上一次还在跑，不应再发: %d", n)
	}
	if queued := e.runsIn(id, model.RunQueued); len(queued) != 1 {
		t.Fatalf("第二次到点应排队等着: %+v", queued)
	} else {
		queuedID = queued[0].ID
	}

	// 执行器报结果：第一次成功，排着的第二次随即发出。
	run, applied, err := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{
		Status: model.RunSuccess, Result: "ok 3", StartedAt: "2026-12-01T08:01:00Z", FinishedAt: "2026-12-01T08:01:05Z",
		Logs: []runs.LogLine{{Message: "开始"}, {Level: "WARN", Message: "慢了一拍", At: "2026-12-01T08:01:03Z"}},
	})
	if err != nil || !applied || run.Status != model.RunSuccess || run.Result != "ok 3" || !run.Started.Time.Equal(time.Date(2026, 12, 1, 8, 1, 0, 0, time.UTC)) {
		t.Fatalf("报结果应被采纳: applied=%v %+v err=%v", applied, run, err)
	}
	// 成功的执行不重试：排着的还是定时到点的那一次。
	if queued := e.runsIn(id, model.RunQueued); len(queued) != 1 || queued[0].ID != queuedID {
		t.Fatalf("成功的执行不应重试: %+v", queued)
	}
	view, _ = e.jobs.Get(e.ctx, id)
	if view.LastStatus != model.RunQueued {
		t.Errorf("最近一次登记的执行是排着的那一次，应是 queued: %s", view.LastStatus)
	}
	logs, err := e.runs.Logs(e.ctx, first.ID, runs.LogFilter{})
	if err != nil || len(logs) != 2 || logs[0].Message != "开始" || logs[1].Level != "warn" {
		t.Errorf("日志不对: %+v %v", logs, err)
	}
	e.tick()
	got = e.exec.delivered()
	if len(got) != 2 || got[1].RunID != queuedID {
		t.Fatalf("前一次跑完后排着的应发出: %+v", got)
	}
	// 最近一次执行换成了刚发出去的这一次。
	view, _ = e.jobs.Get(e.ctx, id)
	if view.LastStatus != model.RunRunning {
		t.Errorf("最近一次执行是刚发出去的那一次，应是 running: %s", view.LastStatus)
	}

	// 已经结束的执行再报结果不采纳。
	if _, applied, _ := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{Status: model.RunFailed}); applied {
		t.Error("已结束的执行再报结果不应采纳")
	}
}

func TestTriggerNowDispatch(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "cleanup"})
	run := e.trigger(e.jobID("cleanup"))
	if run.Status != model.RunQueued || run.Trigger != model.TriggerManual || run.Operator != "admin" {
		t.Fatalf("手动触发的执行不对: %+v", run)
	}
	e.tick()
	if got := e.exec.delivered(); len(got) != 1 || got[0].RunID != run.ID || got[0].JobName != "cleanup" {
		t.Fatalf("手动触发的执行应发出去: %+v", got)
	}
	if e.run(run.ID).Status != model.RunRunning {
		t.Fatalf("发出后应是执行中: %+v", e.run(run.ID))
	}
	view, err := e.jobs.Get(e.ctx, e.jobID("cleanup"))
	if err != nil || view.LastStatus != model.RunRunning {
		t.Errorf("任务上最近一次执行应是刚发出去的那一次: %+v %v", view.LastStatus, err)
	}
	e.runs.Report(e.ctx, run.ID, runs.ReportRequest{Status: model.RunSuccess})
	if view, err = e.jobs.Get(e.ctx, e.jobID("cleanup")); err != nil || view.LastStatus != model.RunSuccess {
		t.Errorf("报成功后任务上最近一次执行应是 success: %+v %v", view.LastStatus, err)
	}
}

func TestDispatchFailureAndRetry(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "flaky", JobDecl: model.JobDecl{RetryCount: 2, RetryIntervalSec: 5}})
	id := e.jobID("flaky")

	// 执行器回 500：算没拿到明确应答，结果不明，不重试。
	e.exec.setRunMode("error")
	lost := e.trigger(id)
	e.tick()
	if row := e.run(lost.ID); row.Status != model.RunLost || !strings.Contains(row.Error, "结果不明") {
		t.Fatalf("5xx 应记成结果不明且不重试: %+v", row)
	}
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("应只发过 1 次: %d", n)
	}

	// 正常应答后失败：按设置重试两次，间隔 5 秒。
	e.exec.setRunMode("ok")
	first := e.trigger(id)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("应下发并标成 running: %+v", row)
	}
	e.reportFailed(first.ID)
	retry1 := e.retryOf(first.ID)
	if retry1.Status != model.RunQueued || retry1.Attempt != 1 || retry1.Trigger != model.TriggerRetry || retry1.RetryOf != first.ID {
		t.Fatalf("失败后应登记一次重试: %+v", retry1)
	}
	if e.run(first.ID).Status != model.RunFailed {
		t.Errorf("报失败后第一次应是 failed: %+v", e.run(first.ID))
	}
	// 重试的时候还没到：不发。
	e.tick()
	if n := len(e.exec.delivered()); n != 2 {
		t.Fatalf("重试还没到间隔不应发: %d", n)
	}
	e.clock.Advance(6 * time.Second)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 3 || got[2].Attempt != 1 || got[2].RunID != retry1.ID {
		t.Fatalf("到间隔后应发重试: %+v", got)
	}
	e.reportFailed(retry1.ID)
	retry2 := e.retryOf(retry1.ID)
	if retry2.Attempt != 2 || retry2.RetryOf != retry1.ID {
		t.Fatalf("第一次重试失败后应登记第二次重试: %+v", retry2)
	}
	e.clock.Advance(6 * time.Second)
	e.tick()
	if n := len(e.exec.delivered()); n != 4 {
		t.Fatalf("第二次重试应发出: %d", n)
	}
	e.reportFailed(retry2.ID)
	if n := e.runCount(id, model.RunQueued); n != 0 {
		t.Fatalf("重试次数用完，不应再登记: 排队 %d 次", n)
	}
	if total := e.runCount(id, model.RunFailed); total != 3 {
		t.Errorf("应一共失败三次（首次 + 两次重试）: %d", total)
	}
}

// retryOf 找出某次执行登记下来的那一次重试。
func (e *env) retryOf(runID string) model.JobRun {
	e.t.Helper()
	var row model.JobRun
	err := e.db.Where("retry_of = ?", runID).First(&row).Error
	if err != nil {
		e.t.Fatalf("找不到 %s 的重试: %v", runID, err)
	}
	return row
}

func TestNoLiveInstanceIsFailed(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "alone"})
	id := e.jobID("alone")
	// 心跳过了 90 秒算离线。
	e.clock.Advance(2 * time.Minute)
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || !strings.Contains(row.Error, "没有在线的执行器") {
		t.Fatalf("没有在线实例应记失败: %+v", row)
	}
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("没有在线实例不应发: %d", n)
	}
}

func TestWatchdogLostThenLateReport(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "w"})
	run := e.trigger(e.jobID("w"))
	e.tick()

	// 假执行器「重启过」：查状态回 404。不限超时的执行 5 分钟后开始问。
	e.exec.forget(run.ID)
	e.clock.Advance(5*time.Minute + time.Second)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunLost || !strings.Contains(row.Error, "不认识") {
		t.Fatalf("执行器不认识应记成结果不明: %+v", row)
	}

	// 迟到的结果就是答案。
	if _, applied, err := e.runs.Report(e.ctx, run.ID, runs.ReportRequest{Status: model.RunSuccess, Result: "late"}); err != nil || !applied {
		t.Fatalf("结果不明的执行迟到的结果应采纳: %v %v", applied, err)
	}
	if row := e.run(run.ID); row.Status != model.RunSuccess || row.Result != "late" {
		t.Fatalf("应改成迟到的结果: %+v", row)
	}
}

func TestWatchdogCollectsAndTimesOut(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "slow", JobDecl: model.JobDecl{TimeoutSec: 60}}
	e.heartbeat(spec)
	id := e.jobID("slow")

	// 第一次：执行器自己报不上来，看门狗问到了结果。
	first := e.trigger(id)
	e.tick()
	e.exec.setStatus(first.ID, model.RunSuccess)
	e.clock.Advance(90*time.Second + time.Second) // 超时 60 秒 + 30 秒宽限
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunSuccess || row.Result != "done" {
		t.Fatalf("看门狗问到的结果应落库: %+v", row)
	}

	// 第二次：一直在跑，过了超时：终止，并通知执行器。
	e.heartbeat(spec) // 时间拨过了 90 秒，先让实例续上心跳
	second := e.trigger(id)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunRunning {
		t.Fatalf("第二次应发出去: %+v", row)
	}
	e.clock.Advance(89 * time.Second)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunRunning {
		t.Fatalf("还没过宽限不应终止: %+v", row)
	}
	e.clock.Advance(2 * time.Second)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunKilled || !strings.Contains(row.Error, "超时") {
		t.Fatalf("过了超时应终止: %+v", row)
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
		t.Fatalf("排队的执行应直接作废: %+v", row)
	}
	e.tick()
	if n := len(e.exec.delivered()); n != 0 {
		t.Fatalf("作废的执行不应发: %d", n)
	}

	running := e.trigger(id)
	e.tick()
	if _, err := e.runs.Kill(e.ctx, running.ID, "手滑了"); err != nil {
		t.Fatal(err)
	}
	if row := e.run(running.ID); row.Status != model.RunKilled || row.Error != "手滑了" {
		t.Fatalf("正在执行的应标成终止: %+v", row)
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
	// 两个任务各手动触发一次，先让它们都占着。
	e.trigger(drop)
	e.trigger(cover)
	e.tick()
	if n := len(e.exec.delivered()); n != 2 {
		t.Fatalf("两个任务应各发一次: %d", n)
	}
	if r := e.trigger(drop); r.Status != model.RunSkipped {
		t.Errorf("丢弃：第二次应直接作废: %+v", r)
	}
	second := e.trigger(cover)
	if second.Status != model.RunQueued {
		t.Fatalf("顶掉：第二次应排队: %+v", second)
	}
	var first model.JobRun
	e.db.Where("job_id = ? AND id <> ?", cover, second.ID).First(&first)
	if row := e.run(first.ID); row.Status != model.RunKilled || !strings.Contains(row.Error, "顶掉") {
		t.Errorf("顶掉：上一次应被终止: %+v", row)
	}
	e.tick()
	if got := e.exec.delivered(); len(got) != 3 || got[2].RunID != second.ID {
		t.Errorf("顶掉之后这一次应马上发出: %+v", got)
	}
}

// triggerAndCollect 手动触发一次、等它发出去、按成功上报，返回这次执行。
// 每次先把时钟拨一秒：几次执行的结束时刻不一样，「最近一次成功的实例」才有确定的答案。
func (e *env) triggerAndCollect(id uint64) model.JobRun {
	e.t.Helper()
	e.clock.Advance(time.Second)
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunRunning {
		e.t.Fatalf("应发出去: %+v", row)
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
	// 同一个任务，两个实例报的设置要一样；不一样时按地址靠后的那份算，路由策略就变了。
	beatOther := func() {
		e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: other.addr, Name: "demo-2", Jobs: []model.JobSpec{spec}})
	}
	beatOther()
	if live, err := e.jobs.Live(e.ctx, "demo", e.clock.Now()); err != nil || len(live) != 2 {
		t.Fatalf("应有两个在线的实例: %v %v", live, err)
	}

	// 轮流：两次执行落在两个不同的实例上。
	first := e.triggerAndCollect(id)
	if first.Address != e.exec.addr && first.Address != other.addr {
		t.Fatalf("第一次应发给一个在线的实例: %q", first.Address)
	}
	second := e.triggerAndCollect(id)
	if second.Address == first.Address {
		t.Fatalf("轮流应换一个实例: %q / %q", first.Address, second.Address)
	}

	// 故障转移：优先发给最近一次成功的实例。
	e.jobs.Update(e.ctx, id, model.JobOverrides{RouteStrategy: strp(model.RouteFailover)})
	third := e.triggerAndCollect(id)
	if third.Address != second.Address {
		t.Fatalf("故障转移应发给最近一次成功的实例: %q（应为 %q）", third.Address, second.Address)
	}
	// 它上一次失败了：换另一个在线的实例。
	e.triggerAndFail(id)
	if fifth := e.triggerAndCollect(id); fifth.Address == third.Address {
		t.Fatalf("最近一次成功的实例失败后应换一个: %q", fifth.Address)
	}
	// 另一个也失败了，在线的都失败过：发回最近一次成功的那个。
	e.triggerAndFail(id)
	if sixth := e.triggerAndCollect(id); sixth.Address != third.Address {
		t.Fatalf("在线的都失败过应发回最近一次成功的实例: %q（应为 %q）", sixth.Address, third.Address)
	}
	// 那个实例下线后，换另一个。
	e.clock.Advance(2 * time.Minute)
	beatOther()
	if seventh := e.triggerAndCollect(id); seventh.Address != other.addr {
		t.Fatalf("上次的实例下线后应换一个在线的: %q（应为 %q）", seventh.Address, other.addr)
	}
}

// triggerAndFail 手动触发一次、等它发出去、按失败上报。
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
	// 应用里有两个在线的实例，各报各的任务。
	e.heartbeat(model.JobSpec{Name: "mine"})
	e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: other.addr, Name: "demo-2", Jobs: []model.JobSpec{otherSpec}})

	if run := e.triggerAndCollect(e.jobID("mine")); run.Address != e.exec.addr {
		t.Errorf("任务只在第一个实例里，应发给它: %q", run.Address)
	}
	if run := e.triggerAndCollect(e.jobID("other-only")); run.Address != other.addr {
		t.Errorf("任务只在第二个实例里，应发给它: %q", run.Address)
	}
	if n := e.exec.countDelivered("other-only"); n != 0 {
		t.Errorf("第一个实例没有这个任务，不应发给它: %d 次", n)
	}
	if n := other.countDelivered("mine"); n != 0 {
		t.Errorf("第二个实例没有这个任务，不应发给它: %d 次", n)
	}

	// 在页面上登记的任务，没有执行器上报它：发不出去，原因写明白。
	view, err := e.jobs.Create(e.ctx, jobs.CreateRequest{App: "demo", Name: "ghost"})
	if err != nil {
		t.Fatal(err)
	}
	ghost, _ := strconv.ParseUint(view.ID, 10, 64)
	run := e.trigger(ghost)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || !strings.Contains(row.Error, "没有上报") {
		t.Errorf("没有实例上报的任务应记失败并说明原因: %+v", row)
	}
}

// countDelivered 数假执行器收到了几次某个任务的下发。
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
	if _, err := e.jobs.Update(e.ctx, id, model.JobOverrides{TimeoutSec: intp(99)}); err != nil {
		t.Fatal(err)
	}
	// 代码里改了定时表达式和超时：定时跟着变，页面上改过的超时留着。
	e.heartbeat(model.JobSpec{Name: "a", JobDecl: model.JobDecl{Cron: "@every 5m", TimeoutSec: 20}})
	view, _ := e.jobs.Get(e.ctx, id)
	if view.Cron != "@every 5m" || view.TimeoutSec != 99 {
		t.Errorf("代码变了应跟着变、页面上改的应留着: cron=%s timeout=%d", view.Cron, view.TimeoutSec)
	}
	if !view.FromCode {
		t.Error("应是代码声明的任务")
	}
	// 代码里删掉了：在线的实例不再上报它，标成 Missing，停止定时触发。
	// （全部实例都报空清单不算数：那可能只是还没加载到任务，不据此判删除。）
	e.heartbeat(model.JobSpec{Name: "b"})
	view, _ = e.jobs.Get(e.ctx, id)
	if !view.Missing || !view.NextTrigger.Time.IsZero() {
		t.Errorf("代码里删掉后应标成 Missing 并停止定时: %+v", view)
	}
	// Missing 的任务不能再手动触发。
	if _, err := e.jobs.TriggerNow(e.ctx, id, "admin", nil); err == nil {
		t.Error("代码里删掉的任务不应还能触发")
	}
	// 又加回来：Missing 清掉，继续定时。
	e.heartbeat(model.JobSpec{Name: "a", JobDecl: model.JobDecl{Cron: "@every 5m", TimeoutSec: 20}})
	view, _ = e.jobs.Get(e.ctx, id)
	if view.Missing || view.TimeoutSec != 99 || view.NextTrigger.Time.IsZero() {
		t.Errorf("加回来后应恢复: %+v", view)
	}
}

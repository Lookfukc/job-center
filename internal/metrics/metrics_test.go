package metrics

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

func at(sec int64) model.Time { return model.FromTime(time.Unix(1_700_000_000+sec, 0)) }

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	res := httptest.NewRecorder()
	m.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("/metrics: %d %s", res.Code, res.Body)
	}
	if got := res.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
		t.Errorf("Content-Type 为 %q", got)
	}
	body := res.Body.String()
	checkFamilies(t, body)
	return body
}

func has(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("输出中缺少该行：%s\n%s", want, body)
		}
	}
}

func TestCountersAndOutput(t *testing.T) {
	m := New("0.0.0-test")
	m.started, m.now = time.Unix(1_700_000_000, 0), func() time.Time { return time.Unix(1_700_000_100, 0) }
	m.RunFinished(&model.JobRun{App: "demo", Status: model.RunSuccess, Trigger: model.TriggerCron, Started: at(0), Finished: at(3)}, false)
	m.RunFinished(&model.JobRun{App: "demo", Status: model.RunSuccess, Trigger: model.TriggerCron, Started: at(0), Finished: at(7)}, false)
	m.RunFinished(&model.JobRun{App: "demo", Status: model.RunSuccess, Trigger: model.TriggerCron, Started: at(0), Finished: at(4000)}, false)
	m.RunFinished(&model.JobRun{App: `de"mo`, Status: model.RunFailed, Trigger: model.TriggerRetry}, true) // 无起止时间：仅计数
	m.RunFinished(nil, false)
	m.AlertEvent("fail", "pending")
	m.AlertEvent("fail", "sent")
	m.Request("/api/v1/runs/:runId", "2xx", 3*time.Millisecond)
	m.Request("/api/v1/auth/login", "5xx", 0)
	m.Tick(true)

	body := scrape(t, m) // 未关联数据库：仅输出内存中记录的指标
	has(t, body,
		`job_center_build_info{version="0.0.0-test",go="`+runtime.Version()+`",os="`+runtime.GOOS+`",arch="`+runtime.GOARCH+`"} 1`,
		"job_center_uptime_seconds 100",
		`job_center_runs_total{app="de\"mo",status="failed",trigger="retry"} 1`,
		`job_center_runs_total{app="demo",status="success",trigger="cron"} 3`,
		`job_center_run_duration_seconds_bucket{app="demo",le="1"} 0`,
		`job_center_run_duration_seconds_bucket{app="demo",le="5"} 1`,
		`job_center_run_duration_seconds_bucket{app="demo",le="10"} 2`,
		`job_center_run_duration_seconds_bucket{app="demo",le="+Inf"} 3`,
		"job_center_run_duration_seconds_sum{app=\"demo\"} 4010",
		`job_center_run_duration_seconds_count{app="demo"} 3`,
		`job_center_alerts_total{kind="fail",status="pending"} 1`,
		`job_center_alerts_total{kind="fail",status="sent"} 1`,
		`job_center_http_requests_total{route="/api/v1/auth/login",status="5xx"} 1`,
		`job_center_http_requests_total{route="/api/v1/runs/:runId",status="2xx"} 1`,
		`job_center_http_request_duration_seconds_bucket{route="/api/v1/runs/:runId",le="0.005"} 1`,
		`job_center_http_request_duration_seconds_count{route="/api/v1/runs/:runId"} 1`,
		"job_center_scheduler_leader 0", // 未关联主实例判断函数：按非主实例计
		"job_center_scheduler_last_tick_seconds 0",
		`job_center_scheduler_ticks_total{result="ok"} 1`,
	)
	// 无起止时间的执行不记录耗时
	if strings.Contains(body, `job_center_run_duration_seconds_count{app="de\"mo"}`) {
		t.Errorf("无起止时间的执行不应记录耗时\n%s", body)
	}
}

// 非主实例：主实例指标为 0，最近一拍指标为 0。
func TestStandby(t *testing.T) {
	m := New("t")
	m.Tick(true)
	m.Attach(nil, func() bool { return false }, jobs.LiveAfter)
	has(t, scrape(t, m), "job_center_scheduler_leader 0", "job_center_scheduler_last_tick_seconds 0")
}

// 数据库不可访问时仅 job_center_db_up 为 0，其余指标照常输出。
func TestDatabaseDown(t *testing.T) {
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "m.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	m := New("t")
	m.Attach(db, func() bool { return true }, jobs.LiveAfter)
	has(t, scrape(t, m), "job_center_db_up 1")
	if err := store.Close(db); err != nil {
		t.Fatal(err)
	}
	body := scrape(t, m)
	has(t, body, "job_center_db_up 0")
	if strings.Contains(body, "job_center_jobs") {
		t.Errorf("数据库不可访问时不应输出任务数\n%s", body)
	}
	if !strings.Contains(body, "job_center_build_info") {
		t.Errorf("数据库不可访问时内存中记录的指标仍应输出\n%s", body)
	}
}

// 数据库中的指标：任务、未结束的执行、执行器、告警。
func TestDatabaseGauges(t *testing.T) {
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "m.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.Job{App: "demo", Name: "a", Enabled: true},
		&model.Job{App: "demo", Name: "b", Enabled: false},
		&model.Job{App: "demo", Name: "c", Enabled: true, Missing: true},
		&model.Job{App: "shop", Name: "x", Enabled: true},
		&model.JobRun{ID: "r1", App: "demo", JobName: "a", Status: model.RunQueued, Triggered: at(-120)}, // 积压未执行
		&model.JobRun{ID: "r2", App: "demo", JobName: "a", Status: model.RunQueued, Triggered: at(-5)},
		&model.JobRun{ID: "r3", App: "demo", JobName: "a", Status: model.RunRunning, Triggered: at(-600)},
		&model.JobRun{ID: "r4", App: "demo", JobName: "a", Status: model.RunSuccess, Triggered: at(-600)},
		&model.Instance{App: "demo", Address: "h:1", LastBeat: at(-10)},
		&model.Instance{App: "demo", Address: "h:2", LastBeat: at(-600)},
		&model.Instance{App: "shop", Address: "h:9", LastBeat: at(-1)},
		&model.AlertEvent{Kind: "fail", Subject: "job:1", Title: "t", Status: "pending", Created: at(-60)},
		&model.AlertEvent{Kind: "fail", Subject: "job:2", Title: "t", Status: "failed", Created: at(-7200)},
		&model.AlertEvent{Kind: "fail", Subject: "job:3", Title: "t", Status: "failed", Created: at(-90000)}, // 一天以前：不计数
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("%T %+v: %v", row, row, err)
		}
	}
	m := New("t")
	m.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	m.Attach(db, func() bool { return true }, jobs.LiveAfter)

	has(t, scrape(t, m),
		`job_center_jobs{app="demo",state="enabled"} 1`,
		`job_center_jobs{app="demo",state="disabled"} 1`,
		`job_center_jobs{app="demo",state="missing"} 1`,
		`job_center_jobs{app="shop",state="enabled"} 1`,
		`job_center_runs_active{app="demo",status="queued"} 2`,
		`job_center_runs_active{app="demo",status="running"} 1`,
		`job_center_runs_overdue{app="demo"} 1`,
		`job_center_executors{app="demo",state="live"} 1`,
		`job_center_executors{app="demo",state="offline"} 1`,
		`job_center_executors{app="shop",state="live"} 1`,
		"job_center_alerts_pending 1",
		"job_center_alerts_failed_last_day 1",
	)
}

// checkFamilies 检查同一指标的取值是否连续。Prometheus 将 x_total 与 x 视为同一指标名，此处采用相同规则。
func checkFamilies(t *testing.T, body string) {
	t.Helper()
	seen := map[string]bool{}
	last := ""
	for _, line := range strings.Split(body, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := line
		if i := strings.IndexAny(line, "{ "); i >= 0 {
			name = line[:i]
		}
		for _, suffix := range []string{"_bucket", "_sum", "_count", "_total"} {
			if strings.HasSuffix(name, suffix) {
				name = strings.TrimSuffix(name, suffix)
				break
			}
		}
		if name != last && seen[name] {
			t.Errorf("指标 %s 的取值被其它指标隔开，Prometheus 将报告重复：\n%s", name, body)
			return
		}
		seen[name], last = true, name
	}
}

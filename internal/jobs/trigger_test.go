package jobs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

// newService 创建一个中心实例（一个任务服务），时钟固定为 2026-12-01 08:00:00（UTC）。
func newService(t *testing.T) *Service {
	t.Helper()
	database := databaseForTest(t)
	wipeTestDB(t, database)
	return newServiceOn(t, database, "test")
}

// wipeTestDB 清空 JOB_CENTER_TEST_DATABASE 指向的测试库。未设置时使用临时目录中的 SQLite，该库为空。
func wipeTestDB(t *testing.T, database string) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")) == "" {
		return
	}
	g, err := store.Open(&config.Config{Database: database}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(g)
	if err := g.Exec("DROP TABLE IF EXISTS run_logs, job_runs, jobs, job_dependencies, instances, app_settings, sessions, admins, locks").Error; err != nil {
		t.Fatal(err)
	}
}

// newServiceOn 创建实例标识为 instance 的中心实例，连接数据库 database，不改动数据库中已有的数据。
// 在同一个库上模拟两个中心实例时，二者的实例标识须不同。
func newServiceOn(t *testing.T, database, instance string) *Service {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.Open(&config.Config{Database: database}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, instance); err != nil {
		t.Fatal(err)
	}
	s := New(db, log, apps.New(db), instance)
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	return s
}

// databaseForTest 返回测试使用的数据库：设置了 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）时使用该测试库，
// 未设置时使用临时目录中的 SQLite。
func databaseForTest(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// countRuns 返回任务 jobID 的执行记录总数。
func countRuns(s *Service, jobID uint64) int64 {
	var n int64
	_ = s.db.Model(&model.JobRun{}).Where("job_id = ?", jobID).Count(&n).Error
	return n
}

// 同一次到点只创建一次执行记录：两个中心实例同时为主实例时，持有的任务快照相同，后创建执行记录的一方无法推进 next_trigger，因此不再创建。
func TestCronOnceRegistersOnce(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	err := s.Heartbeat(ctx, HeartbeatRequest{
		Settings: &apps.Settings{AutoCreate: true}, App: "demo", Address: "127.0.0.1:9700", Name: "demo-1",
		Jobs: []model.JobSpec{{Name: "tick", JobDecl: model.JobDecl{Cron: "@every 1m"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var job model.Job
	if err := s.db.Where("app = ? AND name = ?", "demo", "tick").First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.NextTrigger.IsZero() {
		t.Fatal("自动注册时应计算下一次触发时刻")
	}

	// 第一个中心实例：到点时刻为任务记录的 next_trigger。推进该时刻并创建一次执行记录。
	run, err := s.cronOnce(ctx, &job, job.NextTrigger.Time)
	if err != nil || run == nil {
		t.Fatalf("到点应创建一次执行记录: %v, %v", run, err)
	}
	var fresh model.Job
	if err := s.db.First(&fresh, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !fresh.NextTrigger.After(job.NextTrigger) {
		t.Fatalf("创建执行记录后应推进下一次触发时刻: 原值 %v，现值 %v", job.NextTrigger, fresh.NextTrigger)
	}

	// 第二个中心实例：仍持有先前的快照，同一次到点不再创建执行记录，也不修改 next_trigger
	again, err := s.cronOnce(ctx, &job, s.now())
	if err != nil || again != nil {
		t.Fatalf("同一次到点不应创建两次执行记录: %v, %v", again, err)
	}
	var kept model.Job
	if err := s.db.First(&kept, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if kept.NextTrigger.Millis() != fresh.NextTrigger.Millis() || countRuns(s, job.ID) != 1 {
		t.Fatalf("第二个中心实例不应产生任何变更: next_trigger %v，执行 %d 次", kept.NextTrigger, countRuns(s, job.ID))
	}

	// 下一次到点，使用新的快照照常创建执行记录
	third, err := s.cronOnce(ctx, &kept, kept.NextTrigger.Time)
	if err != nil || third == nil {
		t.Fatalf("下一次到点应创建执行记录: %v, %v", third, err)
	}
	if n := countRuns(s, job.ID); n != 2 {
		t.Fatalf("两次到点应创建两次执行记录，实际 %d 次", n)
	}
}

// 「覆盖」取出全部正在执行的执行：上千片正在执行时全部终止。
func TestCoverKillsAllActiveRuns(t *testing.T) {
	s := newService(t)
	const n = 1200
	at := model.FromTime(s.now())
	rows := make([]model.JobRun, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, model.JobRun{
			ID: NewRunID(), JobID: 7, App: "demo", JobName: "calc", Trigger: model.TriggerManual,
			Status: model.RunRunning, Address: "127.0.0.1:9700", Triggered: at, Started: at, Lease: at,
			ShardIndex: i, ShardTotal: n,
		})
	}
	for start := 0; start < n; start += 200 {
		if err := s.db.Create(rows[start:min(start+200, n)]).Error; err != nil {
			t.Fatal(err)
		}
	}
	job := &model.Job{ID: 7, App: "demo", Name: "calc", BlockStrategy: model.BlockCover, Enabled: true}
	var run *model.JobRun
	var killed []*model.JobRun
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if run, killed, err = s.trigger(tx, job, model.TriggerManual, "admin", "", s.now(), triggerOptions{}); err != nil {
			return err
		}
		return nil
	})
	if err != nil || run == nil {
		t.Fatalf("终止后应创建新的执行记录: %v, %v", run, err)
	}
	if len(killed) != n {
		t.Errorf("正在执行的 %d 片均应通知终止，实际 %d 片", n, len(killed))
	}
	var still int64
	_ = s.db.Model(&model.JobRun{}).Where("job_id = ? AND status = ?", 7, model.RunRunning).Count(&still).Error
	if still != 0 {
		t.Errorf("不应仍有正在执行的: %d 片", still)
	}
	queued := 0
	for _, r := range []model.JobRun{*run} {
		if r.Status == model.RunQueued {
			queued++
		}
	}
	if queued != 1 || countRuns(s, 7) != int64(n+1) {
		t.Errorf("应新建一条排队中的执行记录: 共 %d 次执行", countRuns(s, 7))
	}
}

// 「合并」只并入普通触发创建的那一条：重试是上一次执行的收尾，分片广播展开的分片各自独立执行，均不参与合并。
func TestWaitingSkipsRetriesAndShards(t *testing.T) {
	active := []model.JobRun{
		{ID: "shard", Status: model.RunQueued, Trigger: model.TriggerManual, ShardTotal: 3},
		{ID: "retry", Status: model.RunQueued, Trigger: model.TriggerRetry},
		{ID: "busy", Status: model.RunRunning, Trigger: model.TriggerManual},
		{ID: "wait", Status: model.RunQueued, Trigger: model.TriggerManual},
	}
	if i := waiting(active); i != 3 {
		t.Errorf("应并入排在最前面的一条普通排队执行，下标 3，实际 %d", i)
	}
	if i := waiting(active[:3]); i != -1 {
		t.Errorf("重试和分片不视为排队中的执行，应返回 -1，实际 %d", i)
	}
}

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

// newService 建一份中心（一个任务服务），时钟定在 2026-12-01 08:00:00（UTC）。
func newService(t *testing.T) *Service {
	t.Helper()
	database := databaseForTest(t)
	wipeTestDB(t, database)
	return newServiceOn(t, database, "test")
}

// wipeTestDB 清空 JOB_CENTER_TEST_DATABASE 指过去的那个测试库。没指时用的是临时目录里的 SQLite，本来就是空的。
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
	if err := g.Exec("DROP TABLE IF EXISTS run_logs, job_runs, jobs, instances, app_settings, sessions, admins, locks").Error; err != nil {
		t.Fatal(err)
	}
}

// newServiceOn 建一份名字是 instance 的中心，连着 database 这个库；不碰库里原有的东西。
// 在同一个库上模拟两份中心时，两份的名字要不一样。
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

// databaseForTest 是测试要连的数据库：设了 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）就连那一个专门的测试库，
// 没设就用临时目录里的 SQLite。
func databaseForTest(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// countRuns 数任务 jobID 一共有几次执行。
func countRuns(s *Service, jobID uint64) int64 {
	var n int64
	_ = s.db.Model(&model.JobRun{}).Where("job_id = ?", jobID).Count(&n).Error
	return n
}

// 同一次到点只登记一遍：两份中心同时当主实例时，手上的任务快照是同一份，后登记的那一份推不动 next_trigger，就不再登记。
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
		t.Fatal("自动建档时应算出下一次触发的时刻")
	}

	// 第一份中心：到点的时刻是任务上记的 next_trigger。它把这个时刻推过去，登记了一次
	run, err := s.cronOnce(ctx, &job, job.NextTrigger.Time)
	if err != nil || run == nil {
		t.Fatalf("到点应登记一次: %v, %v", run, err)
	}
	var fresh model.Job
	if err := s.db.First(&fresh, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !fresh.NextTrigger.After(job.NextTrigger) {
		t.Fatalf("登记之后应把下一次触发的时刻推过去: 原来 %v，现在 %v", job.NextTrigger, fresh.NextTrigger)
	}

	// 第二份中心：手上还是刚才那份快照，同一次到点不再登记，也不动 next_trigger
	again, err := s.cronOnce(ctx, &job, s.now())
	if err != nil || again != nil {
		t.Fatalf("同一次到点不应登记两遍: %v, %v", again, err)
	}
	var kept model.Job
	if err := s.db.First(&kept, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if kept.NextTrigger.Millis() != fresh.NextTrigger.Millis() || countRuns(s, job.ID) != 1 {
		t.Fatalf("第二份中心不应留下任何痕迹: next_trigger %v，执行 %d 次", kept.NextTrigger, countRuns(s, job.ID))
	}

	// 下一次到点，拿着新的快照照常登记
	third, err := s.cronOnce(ctx, &kept, kept.NextTrigger.Time)
	if err != nil || third == nil {
		t.Fatalf("下一次到点应登记: %v, %v", third, err)
	}
	if n := countRuns(s, job.ID); n != 2 {
		t.Fatalf("两次到点应登记两次，实际 %d 次", n)
	}
}

// 「覆盖」把在跑的执行全取出来：上千片在跑也全部顶掉。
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
		if run, killed, err = s.trigger(tx, job, model.TriggerManual, "admin", "", s.now()); err != nil {
			return err
		}
		return nil
	})
	if err != nil || run == nil {
		t.Fatalf("顶掉之后应登记新的这一次: %v, %v", run, err)
	}
	if len(killed) != n {
		t.Errorf("在跑的 %d 片都应通知终止，实际 %d 片", n, len(killed))
	}
	var still int64
	_ = s.db.Model(&model.JobRun{}).Where("job_id = ? AND status = ?", 7, model.RunRunning).Count(&still).Error
	if still != 0 {
		t.Errorf("不应还有在跑的: %d 片", still)
	}
	queued := 0
	for _, r := range []model.JobRun{*run} {
		if r.Status == model.RunQueued {
			queued++
		}
	}
	if queued != 1 || countRuns(s, 7) != int64(n+1) {
		t.Errorf("应新排一条: 一共 %d 次执行", countRuns(s, 7))
	}
}

// 「合并」只并进普通触发留下来的那一条：重试是上一次的收尾，分片广播展开出来的几片各跑各的，都不参与合并。
func TestWaitingSkipsRetriesAndShards(t *testing.T) {
	active := []model.JobRun{
		{ID: "shard", Status: model.RunQueued, Trigger: model.TriggerManual, ShardTotal: 3},
		{ID: "retry", Status: model.RunQueued, Trigger: model.TriggerRetry},
		{ID: "busy", Status: model.RunRunning, Trigger: model.TriggerManual},
		{ID: "wait", Status: model.RunQueued, Trigger: model.TriggerManual},
	}
	if i := waiting(active); i != 3 {
		t.Errorf("应并进排在最前面的那一条普通的等待执行，下标 3，实际 %d", i)
	}
	if i := waiting(active[:3]); i != -1 {
		t.Errorf("重试和分片不算在等的那一条，应返回 -1，实际 %d", i)
	}
}

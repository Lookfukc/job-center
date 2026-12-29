package runs

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

// newService 建一个连着临时库的执行服务，时钟定在 2026-12-01 08:00:00（UTC）。
func newService(t *testing.T) *Service {
	t.Helper()
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := store.Open(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	s := New(db, log, executor.NewClient("0123456789abcdef"))
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return at })
	return s
}

func queued(id string) *model.JobRun {
	return &model.JobRun{
		ID: id, JobID: 7, App: "demo", JobName: "calc", Trigger: model.TriggerManual,
		Status: model.RunQueued, Triggered: model.FromTime(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)),
	}
}

// 执行器的结果到了，而中心手里的是一张旧快照：这一行的状态以事务里锁住之后读到的为准。
// 看门狗刚好在结果到之前把这次执行记成了「结果不明」时，迟到的结果照样收下，不会被丢掉。
func TestFinishUsesLockedStateNotSnapshot(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	stale := queued("r1")
	stale.Status = model.RunRunning
	row := *stale
	row.Status = model.RunLost // 库里已经是「结果不明」，快照还显示在跑
	if err := s.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}

	got, err := s.finish(ctx, stale, model.RunSuccess, "done", "", model.Time{}, model.Time{})
	if err != nil || got.Status != model.RunSuccess || got.Result != "done" {
		t.Fatalf("迟到的结果应被收下: %+v, %v", got, err)
	}

	// 已经结束了：再来的结果不采纳
	again := queued("r1")
	again.Status = model.RunRunning
	got, err = s.finish(ctx, again, model.RunFailed, "", "late failure", model.Time{}, model.Time{})
	if err != nil || got.Status != model.RunSuccess || got.Error != "" {
		t.Fatalf("已经结束的执行不应被改掉: %+v, %v", got, err)
	}

	// 记录已经不在了：原样返回没找到，不报别的错
	missing := queued("nope")
	if _, err := s.finish(ctx, missing, model.RunSuccess, "x", "", model.Time{}, model.Time{}); err == nil {
		t.Fatal("记录不在了应返回没找到")
	}
}

// 失败的执行按任务的重试设置登记重试；结果不明之后迟到的失败不再重试。
func TestFailedSchedulesRetryUnlessLate(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	job := &model.Job{App: "demo", Name: "calc", Enabled: true, RetryCount: 2, RetryIntervalSec: 5}
	if err := s.db.Create(job).Error; err != nil {
		t.Fatal(err)
	}
	run := queued("r2")
	run.JobID = job.ID
	if err := s.db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	run.Status = model.RunRunning
	got, err := s.finish(ctx, run, model.RunFailed, "", "boom", model.Time{}, model.Time{})
	if err != nil || got.Status != model.RunFailed {
		t.Fatalf("应记成失败: %+v, %v", got, err)
	}
	var retries []model.JobRun
	if err := s.db.Where("retry_of = ?", "r2").Find(&retries).Error; err != nil || len(retries) != 1 {
		t.Fatalf("应登记一次重试: %d, %v", len(retries), err)
	}
	r := retries[0]
	at := time.Date(2026, 12, 1, 8, 0, 5, 0, time.UTC)
	if r.Trigger != model.TriggerRetry || r.Attempt != 1 || r.Triggered.Millis() != model.FromTime(at).Millis() {
		t.Errorf("重试应在 5 秒之后、第 1 次尝试: %+v", r)
	}

	// 结果不明之后迟到的失败：不重试
	late := queued("r3")
	late.JobID = job.ID
	late.Status = model.RunLost
	if err := s.db.Create(late).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.finish(ctx, late, model.RunFailed, "", "late", model.Time{}, model.Time{}); err != nil {
		t.Fatal(err)
	}
	var n int64
	_ = s.db.Model(&model.JobRun{}).Where("retry_of = ?", "r3").Count(&n).Error
	if n != 0 {
		t.Errorf("迟到的失败不应再登记重试: %d 次", n)
	}
}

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

// newService 创建连接临时数据库的执行服务，时钟固定为 2026-12-01 08:00:00（UTC）。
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

// 执行器上报结果时中心持有的是旧快照：执行记录的状态以事务中加锁后读取的为准。
// 看门狗恰在结果到达之前将该执行标记为「失联」时，迟到的结果仍被采纳，不会被丢弃。
func TestFinishUsesLockedStateNotSnapshot(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	stale := queued("r1")
	stale.Status = model.RunRunning
	row := *stale
	row.Status = model.RunLost // 数据库中已为「失联」，快照仍显示正在执行
	if err := s.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}

	got, err := s.finish(ctx, stale, model.RunSuccess, "done", "", model.Time{}, model.Time{})
	if err != nil || got.Status != model.RunSuccess || got.Result != "done" {
		t.Fatalf("迟到的结果应被采纳: %+v, %v", got, err)
	}

	// 已结束：再次上报的结果不采纳
	again := queued("r1")
	again.Status = model.RunRunning
	got, err = s.finish(ctx, again, model.RunFailed, "", "late failure", model.Time{}, model.Time{})
	if err != nil || got.Status != model.RunSuccess || got.Error != "" {
		t.Fatalf("已结束的执行不应被修改: %+v, %v", got, err)
	}

	// 记录已不存在：返回未找到，不返回其它错误
	missing := queued("nope")
	if _, err := s.finish(ctx, missing, model.RunSuccess, "x", "", model.Time{}, model.Time{}); err == nil {
		t.Fatal("记录不存在时应返回未找到")
	}
}

// 失败的执行按任务的重试设置创建重试；失联之后迟到的失败不再重试。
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
		t.Fatalf("应标记为失败: %+v, %v", got, err)
	}
	var retries []model.JobRun
	if err := s.db.Where("retry_of = ?", "r2").Find(&retries).Error; err != nil || len(retries) != 1 {
		t.Fatalf("应创建一次重试: %d, %v", len(retries), err)
	}
	r := retries[0]
	at := time.Date(2026, 12, 1, 8, 0, 5, 0, time.UTC)
	if r.Trigger != model.TriggerRetry || r.Attempt != 1 || r.Triggered.Millis() != model.FromTime(at).Millis() {
		t.Errorf("重试应在 5 秒后、为第 1 次尝试: %+v", r)
	}

	// 失联之后迟到的失败：不重试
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
		t.Errorf("迟到的失败不应再创建重试: %d 次", n)
	}
}

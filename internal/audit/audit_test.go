package audit

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

func newTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "audit.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	return New(db, slog.New(slog.NewTextHandler(io.Discard, nil))), db
}

func list(t *testing.T, svc *Service, f Filter) ([]model.AuditLog, int64) {
	t.Helper()
	rows, total, err := svc.List(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return rows, total
}

func TestRecordListAndClean(t *testing.T) {
	svc, db := newTestService(t)
	ctx := context.Background()
	records := []struct {
		id   uint64
		user string
		what string
	}{
		{1, "admin", "执行了任务"},
		{2, "ops", "改了任务的设置"},
		{1, "admin", "登录了控制台"},
		{2, "ops", "执行了任务"},
	}
	for i, r := range records {
		svc.Record(ctx, r.id, r.user, r.what, "应用：demo，任务：cleanup", "10.0.0."+string(rune('1'+i)))
	}

	rows, total := list(t, svc, Filter{Page: 1, PageSize: 10})
	if total != 4 || len(rows) != 4 {
		t.Fatalf("全部: %d 条 %d", len(rows), total)
	}
	if rows[0].UserName != "ops" || rows[0].Action != "执行了任务" || rows[0].Detail != "应用：demo，任务：cleanup" || rows[0].IP != "10.0.0.4" || rows[0].AdminID != 2 {
		t.Fatalf("新的在前，各栏都要有: %+v", rows[0])
	}

	if rows, total = list(t, svc, Filter{UserName: "admin", Page: 1, PageSize: 10}); total != 2 || len(rows) != 2 || rows[0].Action != "登录了控制台" {
		t.Fatalf("按用户名: %d 条 %d", len(rows), total)
	}
	if rows, total = list(t, svc, Filter{Action: "登录", Page: 1, PageSize: 10}); total != 1 || len(rows) != 1 {
		t.Fatalf("按操作里的字: %d 条 %d", len(rows), total)
	}
	if rows, total = list(t, svc, Filter{Action: "CLEANUP", Page: 1, PageSize: 10}); total != 4 {
		t.Fatalf("说明里的字也算，不分大小写: %d 条 %d", len(rows), total)
	}
	if rows, total = list(t, svc, Filter{Page: 2, PageSize: 3}); total != 4 || len(rows) != 1 {
		t.Fatalf("第二页每页 3 条应只剩 1 条: %d 条 %d", len(rows), total)
	}

	// 把最早那条挪到 2025 年，按时间查、按时间清
	old := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := db.Model(&model.AuditLog{}).Where("id = 1").Update("created", model.FromTime(old)).Error; err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if rows, total = list(t, svc, Filter{From: model.FromTime(since), Page: 1, PageSize: 10}); total != 3 {
		t.Fatalf("只看今年的: %d 条 %d", len(rows), total)
	}
	if rows, total = list(t, svc, Filter{To: model.FromTime(since), Page: 1, PageSize: 10}); total != 1 || rows[0].ID != 1 {
		t.Fatalf("只看今年以前的: %d 条 %d", len(rows), total)
	}

	n, err := svc.Clean(ctx, old.Add(KeepDays*24*time.Hour+time.Hour), 100)
	if err != nil || n != 1 {
		t.Fatalf("过了保留期的只有最早那一条: %d, %v", n, err)
	}
	if _, total = list(t, svc, Filter{Page: 1, PageSize: 10}); total != 3 {
		t.Fatalf("别的还在: %d", total)
	}
	far := time.Now().Add(KeepDays * 24 * time.Hour)
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 2 {
		t.Fatalf("一次最多删 limit 条: %d, %v", n, err)
	}
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 1 {
		t.Fatalf("剩下的下一年再删: %d, %v", n, err)
	}
	if n, err = svc.Clean(ctx, far, 2); err != nil || n != 0 {
		t.Fatalf("没有过期的就不删: %d, %v", n, err)
	}
}

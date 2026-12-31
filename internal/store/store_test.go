package store

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))}
	db, err := Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	return db
}

func TestSQLiteDSN(t *testing.T) {
	dsn := SQLiteDSN(filepath.Join("data", "job center.db"))
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "file" {
		t.Fatalf("连接串应以 file: 开头: %s, %v", dsn, err)
	}
	// file: 后不带 //，转义后的路径存放于 Opaque。
	path, err := url.PathUnescape(u.Opaque)
	if err != nil || path != "data/job center.db" {
		t.Fatalf("路径部分错误: %q, %v", path, err)
	}
	for _, want := range []string{"busy_timeout(5000)", "journal_mode(WAL)", "foreign_keys(1)", "_txlock=immediate"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("连接串应包含 %s: %s", want, dsn)
		}
	}
}

func TestMigrateCreatesTables(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"admins", "sessions", "instances", "jobs", "job_runs", "run_logs", "locks"} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("迁移后应有表 %s", table)
		}
	}
	// 重复执行不报错；执行结束后迁移锁已释放。
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("重复迁移应无副作用: %v", err)
	}
	var n int64
	if err := db.Model(&model.Lock{}).Where("name = ?", LockMigrate).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("迁移结束后锁应被释放: n=%d, %v", n, err)
	}
}

func TestTryLockRenewAndRelease(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&model.Lock{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	ok, err := TryLock(ctx, db, "scheduler", "a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("首个持有者应获取锁: %v, %v", ok, err)
	}
	if ok, err := TryLock(ctx, db, "scheduler", "b", time.Minute); err != nil || ok {
		t.Fatalf("其它持有者不应获取未过期的锁: %v, %v", ok, err)
	}
	if ok, err := TryLock(ctx, db, "scheduler", "a", 2*time.Minute); err != nil || !ok {
		t.Fatalf("持有者应能续期: %v, %v", ok, err)
	}
	if err := ReleaseLock(ctx, db, "scheduler", "b"); err != nil {
		t.Fatalf("释放非自身持有的锁不应报错: %v", err)
	}
	var lock model.Lock
	if err := db.First(&lock, "name = ?", "scheduler").Error; err != nil || lock.Holder != "a" {
		t.Fatalf("其它持有者释放后锁仍应由 a 持有: %+v, %v", lock, err)
	}
	if err := ReleaseLock(ctx, db, "scheduler", "a"); err != nil {
		t.Fatal(err)
	}
	if ok, err := TryLock(ctx, db, "scheduler", "b", time.Minute); err != nil || !ok {
		t.Fatalf("释放后其它持有者应能获取: %v, %v", ok, err)
	}

	// 过期的锁可被任何持有者获取。
	if err := db.Model(&model.Lock{}).Where("name = ?", "scheduler").Update("expires", model.FromMillis(1)).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := TryLock(ctx, db, "scheduler", "c", time.Minute); err != nil || !ok {
		t.Fatalf("过期的锁应可被获取: %v, %v", ok, err)
	}
}

func TestAcquireLockWaitsForRelease(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&model.Lock{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	release, err := AcquireLock(ctx, db, "scheduler", "a", time.Minute, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	bctx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	if free, err := AcquireLock(bctx, db, "scheduler", "b", time.Minute, 10*time.Millisecond); err == nil {
		free()
		t.Fatal("锁被其它持有者占用时不应获取成功")
	}
	release()
	free, err := AcquireLock(ctx, db, "scheduler", "b", time.Minute, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("锁释放后应能获取: %v", err)
	}
	free()
}

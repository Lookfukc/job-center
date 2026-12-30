package store

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
)

// legacyAdmin 是 0.5.0 及更早版本的账号表：没有角色、权限、启停这几栏。
type legacyAdmin struct {
	ID           uint64     `gorm:"primaryKey"`
	Username     string     `gorm:"size:63;uniqueIndex;not null"`
	PasswordHash string     `gorm:"size:100;not null"`
	Created      model.Time `gorm:"type:bigint;not null"`
	Updated      model.Time `gorm:"type:bigint;not null"`
}

func (legacyAdmin) TableName() string { return "admins" }

// migrationTestDatabase：设了 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）就用那个专门的测试库，
// 没设用临时目录里的 SQLite。建表的语句每种数据库都不一样，发版前要用前两种各跑一遍。
func migrationTestDatabase(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// emptyDatabase 给出一个空库。指了测试库时把里面的表全删掉——只会删 JOB_CENTER_TEST_DATABASE 指过去的那个库。
func emptyDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(&config.Config{Database: migrationTestDatabase(t)}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	if os.Getenv("JOB_CENTER_TEST_DATABASE") != "" {
		err := db.Exec("DROP TABLE IF EXISTS alert_events, alert_settings, audit_logs, run_logs, job_runs, jobs, instances, app_settings, sessions, admins, locks").Error
		if err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// 空库上从零建表，再跑一遍也不出错。全部的表都在。
func TestMigrateOnEmptyDatabase(t *testing.T) {
	db := emptyDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatalf("空库建表失败: %v", err)
	}
	for _, table := range []any{
		&model.Admin{}, &model.Session{}, &model.Instance{}, &model.AppSetting{}, &model.Job{}, &model.JobRun{}, &model.RunLog{},
		&model.Lock{}, &model.AlertSetting{}, &model.AlertEvent{}, &model.AuditLog{},
	} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("建表后应有表 %T", table)
		}
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("重复执行应无害: %v", err)
	}
}

// 老版本建的库升级上来：账号表里已经有一行，要往里补角色、启停、菜单权限、应用权限四栏。
// 权限两栏是 text：MySQL 不允许 text 列带默认值，写法不对的话这一步在 MySQL 上直接失败（0.6.0 就是这样起不来的）。
func TestMigrateUpgradesAccountTable(t *testing.T) {
	db := emptyDatabase(t)
	ctx := context.Background()
	if err := db.Migrator().CreateTable(&legacyAdmin{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&legacyAdmin{Username: "root", PasswordHash: "hash", Created: model.Now(), Updated: model.Now()}).Error; err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatalf("老库升级失败: %v", err)
	}
	for _, column := range []string{"Role", "Enabled", "Permissions", "Apps"} {
		if !db.Migrator().HasColumn(&model.Admin{}, column) {
			t.Errorf("账号表没有补上 %s 这一栏", column)
		}
	}
	var admin model.Admin
	if err := db.Where("username = ?", "root").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	// 老账号原样留着：没有角色（启动时会补成管理员）、启用着，两栏权限读出来是空的而不是出错
	if admin.PasswordHash != "hash" || !admin.Enabled || admin.Role != "" || admin.Permissions != "" || admin.Apps != "" {
		t.Fatalf("补栏之后老账号不对: %+v", admin)
	}
	// 新账号能存能读：菜单权限存的是 JSON 数组
	fresh := &model.Admin{Username: "ops", PasswordHash: "hash2", Role: model.RoleUser, Permissions: `["jobs:view"]`, Apps: `["demo"]`, Enabled: true, Created: model.Now(), Updated: model.Now()}
	if err := db.Create(fresh).Error; err != nil {
		t.Fatal(err)
	}
	var got model.Admin
	if err := db.Where("username = ?", "ops").First(&got).Error; err != nil || got.Permissions != `["jobs:view"]` || got.Apps != `["demo"]` {
		t.Fatalf("新账号存取不对: %+v, %v", got, err)
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("升级之后再执行一次应无害: %v", err)
	}
}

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

// legacyAdmin 是 0.5.0 及更早版本的账号表：不含角色、权限、启停列。
type legacyAdmin struct {
	ID           uint64     `gorm:"primaryKey"`
	Username     string     `gorm:"size:63;uniqueIndex;not null"`
	PasswordHash string     `gorm:"size:100;not null"`
	Created      model.Time `gorm:"type:bigint;not null"`
	Updated      model.Time `gorm:"type:bigint;not null"`
}

func (legacyAdmin) TableName() string { return "admins" }

// migrationTestDatabase 返回测试库地址：设置了 JOB_CENTER_TEST_DATABASE（mysql://… 或 postgres://…）时使用该测试库，
// 未设置时使用临时目录中的 SQLite。各类数据库的建表语句不同，发版前须分别用前两种数据库各运行一遍。
func migrationTestDatabase(t *testing.T) string {
	if v := strings.TrimSpace(os.Getenv("JOB_CENTER_TEST_DATABASE")); v != "" {
		return v
	}
	return config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db"))
}

// emptyDatabase 返回一个空库。指定测试库时删除其中的全部表：仅删除 JOB_CENTER_TEST_DATABASE 指向的数据库中的表。
func emptyDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(&config.Config{Database: migrationTestDatabase(t)}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	if os.Getenv("JOB_CENTER_TEST_DATABASE") != "" {
		err := db.Exec("DROP TABLE IF EXISTS job_dependencies, report_schedules, operation_logs, alert_events, alert_settings, audit_logs, run_logs, job_runs, jobs, instances, app_settings, sessions, admins, locks").Error
		if err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// 在空库上从零建表，再次执行不报错，全部表均存在。
func TestMigrateOnEmptyDatabase(t *testing.T) {
	db := emptyDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatalf("空库建表失败: %v", err)
	}
	for _, table := range []any{
		&model.Admin{}, &model.Session{}, &model.Instance{}, &model.AppSetting{}, &model.Job{}, &model.JobRun{}, &model.RunLog{},
		&model.Lock{}, &model.AlertSetting{}, &model.AlertEvent{}, &model.OperationLog{},
	} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("建表后应有表 %T", table)
		}
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("重复执行应无副作用: %v", err)
	}
}

// 旧版本创建的库升级：账号表中已有一行，需补充角色、启停、菜单权限、应用权限四列。
// 权限两列为 text 类型：MySQL 不允许 text 列带默认值，定义有误时该步骤在 MySQL 上失败（0.6.0 即因此启动失败）。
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
		t.Fatalf("旧库升级失败: %v", err)
	}
	for _, column := range []string{"Role", "Enabled", "Permissions", "Apps"} {
		if !db.Migrator().HasColumn(&model.Admin{}, column) {
			t.Errorf("账号表未补充列 %s", column)
		}
	}
	var admin model.Admin
	if err := db.Where("username = ?", "root").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	// 旧账号保持不变：无角色（启动时补充为管理员）、处于启用状态，两个权限列读取结果为空值，不报错
	if admin.PasswordHash != "hash" || !admin.Enabled || admin.Role != "" || admin.Permissions != "" || admin.Apps != "" {
		t.Fatalf("补充列后旧账号状态错误: %+v", admin)
	}
	// 新账号可写入并读取：菜单权限存储为 JSON 数组
	fresh := &model.Admin{Username: "ops", PasswordHash: "hash2", Role: model.RoleUser, Permissions: `["jobs:view"]`, Apps: `["demo"]`, Enabled: true, Created: model.Now(), Updated: model.Now()}
	if err := db.Create(fresh).Error; err != nil {
		t.Fatal(err)
	}
	var got model.Admin
	if err := db.Where("username = ?", "ops").First(&got).Error; err != nil || got.Permissions != `["jobs:view"]` || got.Apps != `["demo"]` {
		t.Fatalf("新账号存取结果错误: %+v, %v", got, err)
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("升级后再次执行应无副作用: %v", err)
	}
}

// legacyAuditRow 是 0.6.x 操作日志表中的一行。
type legacyAuditRow struct {
	ID      uint64     `gorm:"primaryKey"`
	AdminID uint64     `gorm:"not null"`
	Detail  string     `gorm:"type:text"`
	Created model.Time `gorm:"type:bigint;not null"`
}

func (legacyAuditRow) TableName() string { return "audit_logs" }

// 从 0.6.x 升级：旧的操作日志表删除，替换为 operation_logs。
func TestMigrateDropsLegacyAuditLog(t *testing.T) {
	db := emptyDatabase(t)
	ctx := context.Background()
	if err := db.Migrator().CreateTable(&legacyAuditRow{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&legacyAuditRow{AdminID: 1, Detail: "执行了任务", Created: model.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatalf("升级失败: %v", err)
	}
	if db.Migrator().HasTable(&legacyAuditRow{}) {
		t.Error("旧的操作日志表应已删除")
	}
	if !db.Migrator().HasTable(&model.OperationLog{}) {
		t.Error("应有 operation_logs 表")
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("重复执行应无副作用: %v", err)
	}
}

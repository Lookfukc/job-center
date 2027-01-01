package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// LockMigrate 是表结构变更锁的名称：两个中心实例同时启动时，获得锁的一方先变更表结构，另一方等待其完成。
const LockMigrate = "migrate"

// TryLock 尝试获取名称为 name 的锁：无人持有、持有者为自身或已过期时，获取成功并返回 true；
// 其它实例持有时返回 false。
//
// ttl 为获取后锁的保持时间。持有者须在过期前续期，否则锁会被其它实例获取。
func TryLock(ctx context.Context, db *gorm.DB, name, holder string, ttl time.Duration) (bool, error) {
	now := model.Now()
	expires := now.Add(ttl)
	// 先更新已有行：条件包含「无人持有或已过期」，与其它实例同时更新时仅先到的一方更新成功。
	res := db.WithContext(ctx).Model(&model.Lock{}).
		Where("name = ? AND (holder = ? OR expires <= ?)", name, holder, now).
		Updates(map[string]any{"holder": holder, "expires": expires})
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 1 {
		return true, nil
	}
	// 该行不存在时插入新行。主键冲突表示其它实例已插入并持有该锁。
	// 三个以上中心实例同时竞争时，MySQL 可能判定其中一个死锁并要求重试：重试时遇主键冲突，同样按获取失败处理。
	err := RetryContention(ctx, func() error {
		return db.WithContext(ctx).Create(&model.Lock{Name: name, Holder: holder, Expires: expires}).Error
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ReleaseLock 释放自身持有的锁；非自身持有或锁不存在时不执行任何操作。
func ReleaseLock(ctx context.Context, db *gorm.DB, name, holder string) error {
	return db.WithContext(ctx).Where("name = ? AND holder = ?", name, holder).Delete(&model.Lock{}).Error
}

// AcquireLock 获取名称为 name 的锁：未获取到时每隔 poll 重试一次，直至获取成功或 ctx 结束。
// 返回的函数用于释放锁。
func AcquireLock(ctx context.Context, db *gorm.DB, name, holder string, ttl, poll time.Duration) (func(), error) {
	for {
		got, err := TryLock(ctx, db, name, holder, ttl)
		if err != nil {
			return nil, err
		}
		if got {
			return func() { _ = ReleaseLock(context.Background(), db, name, holder) }, nil
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Migrate 创建全部表，并补充旧库中缺失的列和索引。可重复执行。
//
// 后续的建表变更通过锁表中的一把锁排队，两个中心实例同时启动时不会同时变更同一张表。
func Migrate(ctx context.Context, db *gorm.DB, holder string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// 锁表本身无法通过锁排队：两个中心实例在空库上同时启动时可能同时创建该表，后到的一方会遇到「表已存在」。
	// 此时表已存在（由先到的一方创建），继续执行。
	if err := db.WithContext(ctx).AutoMigrate(&model.Lock{}); err != nil && !db.WithContext(ctx).Migrator().HasTable(&model.Lock{}) {
		return fmt.Errorf("建表失败: %w", err)
	}
	// 锁的有效期不短于本次表结构变更的时间上限（上面的 2 分钟）：变更没做完锁先过期，别的实例就会同时改表
	release, err := AcquireLock(ctx, db, LockMigrate, holder, 2*time.Minute, 500*time.Millisecond)
	if err != nil {
		return fmt.Errorf("等待其它中心实例完成表结构变更超时: %w", err)
	}
	defer release()
	for _, table := range []any{&model.Admin{}, &model.Session{}, &model.Instance{}, &model.AppSetting{}, &model.Job{}, &model.JobDependency{}, &model.JobRun{}, &model.RunLog{}, &model.AlertSetting{}, &model.AlertEvent{}, &model.ReportSchedule{}, &model.OperationLog{}} {
		if err := db.WithContext(ctx).AutoMigrate(table); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}
	// 0.6.x 的操作日志表：0.7.0 起改为 operation_logs，旧表直接删除，其中的记录不迁移。
	if err := db.WithContext(ctx).Migrator().DropTable(model.LegacyAuditLog{}); err != nil {
		return fmt.Errorf("删除旧表失败: %w", err)
	}
	// 0.7.0 及以前的告警记录没有记所属的应用：按告警对象补上，升级后普通用户才能按应用权限看到它们
	if err := backfillEventApps(ctx, db); err != nil {
		return fmt.Errorf("补全告警记录所属的应用失败: %w", err)
	}
	return nil
}

// backfillEventApps 给还没有所属应用的告警记录补上应用：对象是 app:<应用名> 的直接取应用名，
// 是 job:<编号> 的查任务所属的应用（任务已删除的补不上，保持为空）。
func backfillEventApps(ctx context.Context, db *gorm.DB) error {
	var rows []model.AlertEvent
	if err := db.WithContext(ctx).Select("id", "subject").Where("app = ''").Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	apps := map[uint64]string{} // 任务编号 → 所属的应用
	var want []uint64
	for _, r := range rows {
		if id, ok := subjectID(r.Subject); ok {
			want = append(want, id)
		}
	}
	if len(want) > 0 {
		var jobs []model.Job
		if err := db.WithContext(ctx).Select("id", "app").Where("id IN ?", want).Find(&jobs).Error; err != nil {
			return err
		}
		for _, j := range jobs {
			apps[j.ID] = j.App
		}
	}
	for _, r := range rows {
		var app string
		switch {
		case strings.HasPrefix(r.Subject, "app:"):
			app = strings.TrimPrefix(r.Subject, "app:")
		default:
			if id, ok := subjectID(r.Subject); ok {
				app = apps[id]
			}
		}
		if app == "" {
			continue
		}
		if err := db.WithContext(ctx).Model(&model.AlertEvent{}).Where("id = ?", r.ID).Update("app", app).Error; err != nil {
			return err
		}
	}
	return nil
}

// subjectID 取 job:<编号> 形式的告警对象里的任务编号。
func subjectID(subject string) (uint64, bool) {
	id, ok := strings.CutPrefix(subject, "job:")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	return n, err == nil
}

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// LockMigrate 是「改表结构」这把锁的名字：两个中心同时启动时，拿到的那个先改表，另一个等它改完。
const LockMigrate = "migrate"

// TryLock 试着拿名字为 name 的锁：没人持有、持有者就是自己、或者已经过期，就拿到并返回 true；
// 别人正持有返回 false。
//
// ttl 是拿到之后锁的保持时间。持有者要赶在过期之前续期，不然锁会被别人拿走。
func TryLock(ctx context.Context, db *gorm.DB, name, holder string, ttl time.Duration) (bool, error) {
	now := model.Now()
	expires := now.Add(ttl)
	// 先改已有的那一行：条件里带着「没人持有或已过期」，和别的实例同时改时只有先到的那个能改到。
	res := db.WithContext(ctx).Model(&model.Lock{}).
		Where("name = ? AND (holder = ? OR expires <= ?)", name, holder, now).
		Updates(map[string]any{"holder": holder, "expires": expires})
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 1 {
		return true, nil
	}
	// 没有这一行：插一行。主键冲突说明别的实例刚好插进去并持有着。
	// 三份以上中心同时来抢时，MySQL 可能判其中一份死锁让它重来：重来时撞上主键冲突，一样按没抢到算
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

// ReleaseLock 释放自己持有的锁；不是自己持有的或者锁不存在，什么都不做。
func ReleaseLock(ctx context.Context, db *gorm.DB, name, holder string) error {
	return db.WithContext(ctx).Where("name = ? AND holder = ?", name, holder).Delete(&model.Lock{}).Error
}

// AcquireLock 拿名字为 name 的锁：拿不到就每隔 poll 重试一次，直到拿到或者 ctx 结束。
// 返回的函数用来释放锁。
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

// Migrate 建出全部表，并补上旧库里缺的列和索引。可以反复执行。
//
// 后面的建表改动靠锁表里的一把锁排队，两个中心同时启动时不会同时改同一张表。
func Migrate(ctx context.Context, db *gorm.DB, holder string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// 锁表自己没法靠锁排队：两个中心在空库上同时启动时可能都去建它，后到的那个会撞上「表已经存在」。
	// 这时表其实已经在了（先到的那个建好的），照常往下走。
	if err := db.WithContext(ctx).AutoMigrate(&model.Lock{}); err != nil && !db.WithContext(ctx).Migrator().HasTable(&model.Lock{}) {
		return fmt.Errorf("建表失败: %w", err)
	}
	release, err := AcquireLock(ctx, db, LockMigrate, holder, time.Minute, 500*time.Millisecond)
	if err != nil {
		return fmt.Errorf("等另一个中心改完表结构超时: %w", err)
	}
	defer release()
	for _, table := range []any{&model.Admin{}, &model.Session{}, &model.Instance{}, &model.AppSetting{}, &model.Job{}, &model.JobRun{}, &model.RunLog{}, &model.AlertSetting{}, &model.AlertEvent{}, &model.AuditLog{}} {
		if err := db.WithContext(ctx).AutoMigrate(table); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}
	return nil
}

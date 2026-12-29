// Package apps 管各个应用的设置。
//
// 设置由业务程序的执行器随心跳报上来，写在业务程序自己的配置里：执行器上报了库里没有的任务要不要自动建档、
// 定时表达式按哪个时区算、执行记录和日志保留多少天。没有执行器报过心跳的应用（只在页面上登记了任务）用默认值。
package apps

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/model"
)

// Settings 是一个应用的设置。
type Settings struct {
	AutoCreate    bool   `json:"autoCreate"`    // 执行器上报了库里没有的任务时，自动给它建档
	Timezone      string `json:"timezone"`      // 定时表达式按哪个时区算（如 Asia/Shanghai）；空是 UTC
	RetentionDays int    `json:"retentionDays"` // 执行记录和日志保留几天；-1 是永久保留，0 当作没写
}

const (
	// DefaultRetentionDays 是没写保留天数时用的值。
	DefaultRetentionDays = 30
	// KeepForever 表示永久保留。
	KeepForever = -1
	// MaxRetentionDays 是保留天数的上限。
	MaxRetentionDays = 3650
)

// Default 返回没设置过的应用的设置。
func Default() Settings { return Settings{RetentionDays: DefaultRetentionDays} }

// WithDefaults 把没写的项补成默认值。
func (s Settings) WithDefaults() Settings {
	if s.RetentionDays == 0 {
		s.RetentionDays = DefaultRetentionDays
	}
	return s
}

// Validate 检查设置合不合法。
func (s Settings) Validate() error {
	if _, err := s.Location(); err != nil {
		return err
	}
	if s.RetentionDays != KeepForever && (s.RetentionDays < 1 || s.RetentionDays > MaxRetentionDays) {
		return fmt.Errorf("retentionDays 取值非法: %d（1–%d 的整数，或者 %d 表示永久保留）", s.RetentionDays, MaxRetentionDays, KeepForever)
	}
	return nil
}

// Location 返回定时表达式按哪个时区算：没写时区是 UTC。
func (s Settings) Location() (*time.Location, error) {
	if s.Timezone == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return nil, fmt.Errorf("timezone 取值非法: %q（写成 Asia/Shanghai 这样的时区名；不写按 UTC 算）", s.Timezone)
	}
	return loc, nil
}

// KeepUntil 返回这个应用的执行记录保留到哪个时刻（在它之前结束的会被清掉）和要不要清理：永久保留时返回 false。
func (s Settings) KeepUntil(now time.Time) (time.Time, bool) {
	days := s.WithDefaults().RetentionDays
	if days == KeepForever {
		return time.Time{}, false
	}
	return now.Add(-time.Duration(days) * 24 * time.Hour), true
}

// Service 读写应用的设置。
type Service struct {
	db *gorm.DB
}

// New 建管应用设置的服务。
func New(db *gorm.DB) *Service { return &Service{db: db} }

// Get 返回应用 app 的设置；没有记录时返回默认值。
func (s *Service) Get(ctx context.Context, app string) (Settings, error) {
	var row model.AppSetting
	err := s.db.WithContext(ctx).First(&row, "app = ?", app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Default(), nil
	}
	if err != nil {
		return Default(), err
	}
	return Settings{AutoCreate: row.AutoCreate, Timezone: row.Timezone, RetentionDays: row.RetentionDays}, nil
}

// Save 记下应用 app 的设置，返回改动之前的值和这次有没有真的改了库（和库里一样时什么都不写）。
func (s *Service) Save(ctx context.Context, app string, v Settings, now model.Time) (before Settings, changed bool, err error) {
	v = v.WithDefaults()
	if err := v.Validate(); err != nil {
		return Settings{}, false, err
	}
	var row model.AppSetting
	err = s.db.WithContext(ctx).First(&row, "app = ?", app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 还没有这个应用：建一行。几份中心同时收到它的第一次心跳时可能都在建，
		// 后到的那份撞上了就接着按「已经有了」往下走
		res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&model.AppSetting{
			App: app, AutoCreate: v.AutoCreate, Timezone: v.Timezone, RetentionDays: v.RetentionDays, Updated: now,
		})
		if res.Error != nil {
			return Settings{}, false, res.Error
		}
		if res.RowsAffected > 0 {
			return Default(), true, nil
		}
		err = s.db.WithContext(ctx).First(&row, "app = ?", app).Error
	}
	if err != nil {
		return Settings{}, false, err
	}
	before = Settings{AutoCreate: row.AutoCreate, Timezone: row.Timezone, RetentionDays: row.RetentionDays}
	if before == v {
		return before, false, nil
	}
	err = s.db.WithContext(ctx).Model(&model.AppSetting{}).Where("app = ?", app).Updates(map[string]any{
		"auto_create": v.AutoCreate, "timezone": v.Timezone, "retention_days": v.RetentionDays, "updated": now,
	}).Error
	return before, err == nil, err
}

// All 返回所有有记录的应用的设置。
func (s *Service) All(ctx context.Context) (map[string]Settings, error) {
	var rows []model.AppSetting
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]Settings, len(rows))
	for _, r := range rows {
		out[r.App] = Settings{AutoCreate: r.AutoCreate, Timezone: r.Timezone, RetentionDays: r.RetentionDays}
	}
	return out, nil
}

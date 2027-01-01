// Package apps 管理各应用的设置。
//
// 设置由应用的执行器随心跳上报，来源于执行器自身的配置：执行器上报未注册的任务时是否自动注册、
// 定时表达式使用的时区、执行记录和日志的保留天数。从未有执行器上报心跳的应用（仅在控制台手动注册任务）使用默认值。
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
	AutoCreate    bool   `json:"autoCreate"`    // 执行器上报未注册的任务时自动注册
	Timezone      string `json:"timezone"`      // 定时表达式使用的时区（如 Asia/Shanghai）；空为 UTC
	RetentionDays int    `json:"retentionDays"` // 执行记录和日志的保留天数；-1 为永久保留，0 视为未设置
}

const (
	// DefaultRetentionDays 是未设置保留天数时使用的默认值。
	DefaultRetentionDays = 30
	// KeepForever 表示永久保留。
	KeepForever = -1
	// MaxRetentionDays 是保留天数的上限。
	MaxRetentionDays = 3650
)

// Default 返回尚无设置记录的应用的默认设置。
func Default() Settings { return Settings{RetentionDays: DefaultRetentionDays} }

// WithDefaults 将未设置的项填充为默认值。
func (s Settings) WithDefaults() Settings {
	if s.RetentionDays == 0 {
		s.RetentionDays = DefaultRetentionDays
	}
	return s
}

// Validate 检查设置是否合法。
func (s Settings) Validate() error {
	if _, err := s.Location(); err != nil {
		return err
	}
	if s.RetentionDays != KeepForever && (s.RetentionDays < 1 || s.RetentionDays > MaxRetentionDays) {
		return fmt.Errorf("retentionDays 取值非法：%d（须为 1–%d 的整数，或 %d 表示永久保留）", s.RetentionDays, MaxRetentionDays, KeepForever)
	}
	return nil
}

// Location 返回定时表达式使用的时区：未设置时区时为 UTC。
func (s Settings) Location() (*time.Location, error) {
	if s.Timezone == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return nil, fmt.Errorf("timezone 取值非法：%q（须为 IANA 时区名，如 Asia/Shanghai；未设置时按 UTC 处理）", s.Timezone)
	}
	return loc, nil
}

// KeepUntil 返回应用的执行记录保留截止时刻（在此之前结束的记录会被清理）以及是否需要清理；永久保留时返回 false。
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

// New 创建应用设置服务。
func New(db *gorm.DB) *Service { return &Service{db: db} }

// Get 返回应用 app 的设置；无记录时返回默认值。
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

// Save 保存应用 app 的设置，返回修改前的值以及本次是否实际写入数据库（与库中值相同时不写入）。
func (s *Service) Save(ctx context.Context, app string, v Settings, now model.Time) (before Settings, changed bool, err error) {
	v = v.WithDefaults()
	if err := v.Validate(); err != nil {
		return Settings{}, false, err
	}
	var row model.AppSetting
	err = s.db.WithContext(ctx).First(&row, "app = ?", app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 应用尚无设置记录时创建一行。多个中心实例同时收到该应用的首次心跳时可能同时创建，
		// 插入冲突时按「记录已存在」继续处理。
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

// All 返回所有已保存设置的应用的设置。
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

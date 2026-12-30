// Package audit 负责操作记录：谁在控制台上做了什么，落进库，页面上「操作记录」能查到。
package audit

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// KeepDays 是操作记录留多少天。
const KeepDays = 90

// Service 把操作写进库、按条件查出来。
type Service struct {
	db  *gorm.DB
	log *slog.Logger
}

// New 建操作记录服务。
func New(db *gorm.DB, log *slog.Logger) *Service {
	return &Service{db: db, log: log}
}

// Record 记下一条操作。写不进去只记日志，操作本身不受影响。
func (s *Service) Record(ctx context.Context, adminID uint64, userName, action, detail, ip string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	row := &model.AuditLog{AdminID: adminID, UserName: userName, Action: action, Detail: detail, IP: ip, Created: model.Now()}
	if err := s.db.WithContext(ctx).Create(row).Error; err != nil {
		s.log.Warn("操作记录没有写进去", "user", userName, "action", action, "err", err)
	}
}

// Filter 是页面上查操作记录的条件。零值表示不限。
type Filter struct {
	UserName string
	Action   string // 包含的字
	From     model.Time
	To       model.Time // 不含
	Page     int
	PageSize int
}

func (f *Filter) normalize() {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 {
		f.PageSize = 20
	}
	if f.PageSize > 200 {
		f.PageSize = 200
	}
}

// List 按条件分页列出操作记录，新的在前。
func (s *Service) List(ctx context.Context, f Filter) ([]model.AuditLog, int64, error) {
	f.normalize()
	q := s.db.WithContext(ctx).Model(&model.AuditLog{})
	if f.UserName != "" {
		q = q.Where("user_name = ?", f.UserName)
	}
	if kw := strings.TrimSpace(f.Action); kw != "" {
		pat := "%" + strings.ToLower(kw) + "%"
		q = q.Where("LOWER(action) LIKE ? OR LOWER(detail) LIKE ?", pat, pat)
	}
	if !f.From.IsZero() {
		q = q.Where("created >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created < ?", f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.AuditLog
	if err := q.Order("created DESC, id DESC").Limit(f.PageSize).Offset((f.Page - 1) * f.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Clean 删掉 KeepDays 之前的记录，一次最多删 limit 条，返回删了多少条。
func (s *Service) Clean(ctx context.Context, now time.Time, limit int) (int64, error) {
	before := model.FromTime(now.Add(-KeepDays * 24 * time.Hour))
	var ids []int64
	if err := s.db.WithContext(ctx).Model(&model.AuditLog{}).Where("created < ?", before).
		Order("id").Limit(limit).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return 0, err
	}
	res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&model.AuditLog{})
	return res.RowsAffected, res.Error
}

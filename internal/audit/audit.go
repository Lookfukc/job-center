// Package audit 负责操作日志：记录控制台上的操作并写入数据库，供控制台「操作日志」查询。
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// KeepDays 是操作日志的保留天数。
const KeepDays = 90

// Service 将操作日志写入数据库，并按条件查询。
type Service struct {
	db  *gorm.DB
	log *slog.Logger
}

// New 创建操作日志服务。
func New(db *gorm.DB, log *slog.Logger) *Service {
	return &Service{db: db, log: log}
}

// Save 将一条操作日志写入数据库。写入失败时只记录日志，不影响操作本身。
func (s *Service) Save(ctx context.Context, row *model.OperationLog) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.db.WithContext(ctx).Create(row).Error; err != nil {
		s.log.Warn("操作日志写入失败", "user", row.UserName, "module", row.Module, "operation", row.Operation, "err", err)
	}
}

// View 是接口返回给控制台的一条操作日志；params 为解析后的请求参数，无法解析时按原值返回。
type View struct {
	ID          uint64     `json:"id"`
	UserID      uint64     `json:"userId"`
	UserName    string     `json:"userName"`
	Module      string     `json:"module"`
	Operation   string     `json:"operation"`
	Description string     `json:"description"`
	Method      string     `json:"method"`
	Path        string     `json:"path"`
	Params      any        `json:"params"`
	Status      int        `json:"status"`
	ErrorMsg    string     `json:"errorMsg"`
	IP          string     `json:"ip"`
	CostMs      int64      `json:"costMs"`
	Created     model.Time `json:"createdAt"`
	App         string     `json:"app"` // 操作涉及的应用；不涉及具体应用时为空
}

// Filter 是操作日志的查询条件。零值表示不限。
type Filter struct {
	UserName  string
	Module    string
	Operation string
	Status    int    // 响应码
	Keyword   string // 匹配说明和请求路径
	IP        string
	From      model.Time
	To        model.Time // 不含
	Apps      []string   // 只看这些应用上的操作；nil 表示不限（管理员），空表示看不到任何记录
	Page      int
	PageSize  int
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

// List 按条件分页列出操作日志，最新的在前。
func (s *Service) List(ctx context.Context, f Filter) ([]View, int64, error) {
	f.normalize()
	q := s.db.WithContext(ctx).Model(&model.OperationLog{})
	if f.UserName != "" {
		q = q.Where("user_name = ?", f.UserName)
	}
	if f.Module != "" {
		q = q.Where("module = ?", f.Module)
	}
	if f.Operation != "" {
		q = q.Where("operation = ?", f.Operation)
	}
	if f.Status != 0 {
		q = q.Where("status = ?", f.Status)
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		pat := "%" + strings.ToLower(kw) + "%"
		q = q.Where("LOWER(description) LIKE ? OR LOWER(path) LIKE ?", pat, pat)
	}
	if f.IP != "" {
		q = q.Where("ip = ?", f.IP)
	}
	if !f.From.IsZero() {
		q = q.Where("created >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("created < ?", f.To)
	}
	if f.Apps != nil {
		q = q.Where("app IN ?", f.Apps) // 空列表不匹配任何记录（IN (NULL)）
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.OperationLog
	if err := q.Order("created DESC, id DESC").Limit(f.PageSize).Offset((f.Page - 1) * f.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]View, 0, len(rows))
	for i := range rows {
		r := rows[i]
		v := View{
			ID: r.ID, UserID: r.UserID, UserName: r.UserName, Module: r.Module, Operation: r.Operation, Description: r.Description,
			Method: r.Method, Path: r.Path, Params: r.Params, Status: r.Status, ErrorMsg: r.Error, IP: r.IP, CostMs: r.CostMs, Created: r.Created, App: r.App,
		}
		var parsed any
		if r.Params != "" && json.Unmarshal([]byte(r.Params), &parsed) == nil {
			v.Params = parsed
		}
		out = append(out, v)
	}
	return out, total, nil
}

// Clean 删除 KeepDays 之前的记录，单次最多删除 limit 条，返回删除的条数。
func (s *Service) Clean(ctx context.Context, now time.Time, limit int) (int64, error) {
	before := model.FromTime(now.Add(-KeepDays * 24 * time.Hour))
	var ids []uint64
	if err := s.db.WithContext(ctx).Model(&model.OperationLog{}).Where("created < ?", before).
		Order("id").Limit(limit).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return 0, err
	}
	res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&model.OperationLog{})
	return res.RowsAffected, res.Error
}

package alert

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// deleteBatch 是删除告警记录时每批处理的编号数上限，避免单条语句过长。
const deleteBatch = 500

// EventFilterParams 是查询和清空告警记录的接口共用的筛选条件，各字段为请求中的原始文本；空串表示不限。
type EventFilterParams struct {
	Status string `json:"status"` // pending、sent、failed
	Kind   string `json:"kind"`   // fail、recover、offline、online
	From   string `json:"from"`   // 告警发生时刻不早于该值（含），RFC 3339
	To     string `json:"to"`     // 告警发生时刻早于该值（不含），RFC 3339
}

// Filter 解析筛选条件；status、kind、from、to 不合法时返回 400 错误。
func (p EventFilterParams) Filter() (EventFilter, error) {
	f := EventFilter{Status: strings.TrimSpace(p.Status), Kind: strings.TrimSpace(p.Kind)}
	switch f.Status {
	case "", StatusPending, StatusSent, StatusFailed:
	default:
		return f, apperr.BadRequest("status 只能是 %s、%s 或 %s", StatusPending, StatusSent, StatusFailed)
	}
	switch f.Kind {
	case "", KindFail, KindRecover, KindOffline, KindOnline:
	default:
		return f, apperr.BadRequest("kind 只能是 %s、%s、%s 或 %s", KindFail, KindRecover, KindOffline, KindOnline)
	}
	for _, bound := range []struct {
		key, val string
		dst      *model.Time
	}{{"from", p.From, &f.From}, {"to", p.To, &f.To}} {
		v := strings.TrimSpace(bound.val)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, apperr.BadRequest("%s 必须是 RFC 3339 格式的时间（如 2026-12-01T00:00:00Z）", bound.key)
		}
		*bound.dst = model.FromTime(t)
	}
	return f, nil
}

// DeleteEvents 删除编号为 ids 的告警记录，返回删除的条数；不存在的编号忽略。
// apps 为 nil 时不限应用（管理员）；为空时不删除任何记录（普通用户没有分配应用）；不为空时只删这些应用的记录。
// 待发送的记录删除后不再发送：发送协程更新已删除的记录时不产生任何影响。
func (s *Service) DeleteEvents(ctx context.Context, ids []int64, apps []string) (int64, error) {
	var deleted int64
	for start := 0; start < len(ids); start += deleteBatch {
		q := s.db.WithContext(ctx).Where("id IN ?", ids[start:min(start+deleteBatch, len(ids))])
		if apps != nil {
			q = q.Where("app IN ?", apps) // 空列表不匹配任何记录（IN (NULL)）
		}
		res := q.Delete(&model.AlertEvent{})
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
	}
	return deleted, nil
}

// ClearEvents 删除符合筛选条件 f 的全部告警记录，返回删除的条数。筛选范围与 Events 相同。
// 待发送的记录删除后不再发送。
func (s *Service) ClearEvents(ctx context.Context, f EventFilter) (int64, error) {
	var deleted int64
	for {
		var ids []int64
		if err := eventFiltered(s.db.WithContext(ctx).Model(&model.AlertEvent{}), f).
			Order("id").Limit(deleteBatch).Pluck("id", &ids).Error; err != nil {
			return deleted, err
		}
		if len(ids) == 0 {
			return deleted, nil
		}
		n, err := s.DeleteEvents(ctx, ids, f.Apps)
		if err != nil {
			return deleted, err
		}
		deleted += n
	}
}

// eventFiltered 为查询 q 附加按条件筛选告警记录的 where 子句，范围与 Events 相同。
func eventFiltered(q *gorm.DB, f EventFilter) *gorm.DB {
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Kind != "" {
		q = q.Where("kind = ?", f.Kind)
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
	return q
}

package runs

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// deleteBatch 是删除执行记录时每批处理的编号数上限，避免单条语句过长、事务持有时间过久。
const deleteBatch = 500

// FilterParams 是查询和清空执行记录的接口共用的筛选条件，各字段为请求中的原始文本；空串表示不限。
type FilterParams struct {
	JobID   string `json:"jobId"`
	App     string `json:"app"`
	JobName string `json:"jobName"`
	Status  string `json:"status"`
	Trigger string `json:"trigger"`
	From    string `json:"from"` // 仅处理该时刻起（含）触发的执行，RFC 3339
	To      string `json:"to"`   // 仅处理该时刻之前（不含）触发的执行，RFC 3339
}

// Filter 解析筛选条件；jobId、from、to 不合法时返回 400 错误。
func (p FilterParams) Filter() (Filter, error) {
	f := Filter{
		App:     strings.TrimSpace(p.App),
		JobName: strings.TrimSpace(p.JobName),
		Status:  strings.TrimSpace(p.Status),
		Trigger: strings.TrimSpace(p.Trigger),
	}
	if v := strings.TrimSpace(p.JobID); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil || id == 0 {
			return f, apperr.BadRequest("jobId 不合法")
		}
		f.JobID = id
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

// Delete 删除编号为 ids 的执行及其日志，返回删除的执行次数；不存在的编号忽略。
// 任一执行尚未结束时整批不删除。apps 不为 nil 时只允许删除这些应用的执行，
// 包含其他应用的执行时整批不删除。
func (s *Service) Delete(ctx context.Context, ids []string, apps []string) (int64, error) {
	ids = uniqueIDs(ids)
	if len(ids) == 0 {
		return 0, nil
	}
	db := s.db.WithContext(ctx)
	// 先校验全部编号再删除：前面的批次删除后，后面的批次再被拒绝时无法恢复。
	var rows []model.JobRun
	for start := 0; start < len(ids); start += deleteBatch {
		var part []model.JobRun
		if err := db.Select("id", "app", "status").Where("id IN ?", ids[start:min(start+deleteBatch, len(ids))]).Find(&part).Error; err != nil {
			return 0, err
		}
		rows = append(rows, part...)
	}
	for _, r := range rows {
		if apps != nil && !slices.Contains(apps, r.App) {
			return 0, apperr.Forbidden("没有权限：应用 %s", r.App)
		}
	}
	for _, r := range rows {
		if !model.RunFinal(r.Status) {
			return 0, apperr.BadRequest("执行 #%s 进行中，请先终止", r.ID)
		}
	}
	var deleted int64
	for start := 0; start < len(ids); start += deleteBatch {
		n, err := s.deleteFinal(ctx, ids[start:min(start+deleteBatch, len(ids))])
		if err != nil {
			return deleted, err
		}
		deleted += n
	}
	return deleted, nil
}

// Clear 删除符合筛选条件 f 的、已结束的执行及其日志，返回删除的执行次数和因尚未结束而保留的执行次数。
// 待执行、执行中的执行不删除。f.Apps 不为 nil 时仅处理这些应用的执行。
func (s *Service) Clear(ctx context.Context, f Filter) (deleted, skipped int64, err error) {
	db := s.db.WithContext(ctx)
	if err = filtered(db.Model(&model.JobRun{}), f).Where("status IN ?", []string{model.RunQueued, model.RunRunning}).Count(&skipped).Error; err != nil {
		return 0, 0, err
	}
	for {
		var ids []string
		if err = filtered(db.Model(&model.JobRun{}), f).Where("status IN ?", model.FinalStatuses()).
			Order("id").Limit(deleteBatch).Pluck("id", &ids).Error; err != nil {
			return deleted, skipped, err
		}
		if len(ids) == 0 {
			return deleted, skipped, nil
		}
		n, err := s.deleteFinal(ctx, ids)
		if err != nil {
			return deleted, skipped, err
		}
		deleted += n
	}
}

// deleteFinal 在一个事务内删除 ids 中已结束的执行及其日志，返回删除的执行次数。
// 先锁定执行记录再删除日志：迟到的执行结果在锁定释放后查不到记录，不会留下孤立的日志行。
func (s *Service) deleteFinal(ctx context.Context, ids []string) (int64, error) {
	var deleted int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked []string
		if err := tx.Model(&model.JobRun{}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id IN ? AND status IN ?", ids, model.FinalStatuses()).Pluck("id", &locked).Error; err != nil {
			return err
		}
		if len(locked) == 0 {
			return nil
		}
		if err := tx.Where("run_id IN ?", locked).Delete(&model.RunLog{}).Error; err != nil {
			return err
		}
		res := tx.Where("id IN ?", locked).Delete(&model.JobRun{})
		deleted = res.RowsAffected
		return res.Error
	})
	return deleted, err
}

// uniqueIDs 去除空编号和重复编号，保持原有顺序。
func uniqueIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

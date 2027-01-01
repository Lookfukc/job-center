// Package runs 管理每一次执行：下发之后的状态流转、执行器上报的结果和日志、控制台中的查询与人工终止。
package runs

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
)

// ErrNotFound 表示执行记录不存在。
var ErrNotFound = apperr.NotFound("执行记录不存在")

const (
	// MaxLogLines 是一次执行最多保存的日志行数，超出的部分不再保存。
	MaxLogLines = 20000

	maxResult  = 64 << 10 // 结果摘要的最大保存字节数
	maxError   = 4 << 10  // 失败原因的最大保存字节数
	maxLogLine = 8 << 10  // 单行日志的最大保存字节数
	logBatch   = 200      // 每批写入的日志行数
)

// LogLine 是执行器上报的一行日志。
type LogLine struct {
	At      string `json:"at,omitempty"`    // 执行器写入该行的时刻，RFC 3339；缺省时由中心补记
	Level   string `json:"level,omitempty"` // debug、info、warn、error；缺省为 info
	Message string `json:"message"`         // 日志内容
}

// ReportRequest 是执行器上报的执行结果。
type ReportRequest struct {
	Status     string    `json:"status" binding:"required"` // success 或 failed
	Result     string    `json:"result,omitempty"`          // 结果摘要
	Error      string    `json:"error,omitempty"`           // 失败原因
	StartedAt  string    `json:"startedAt,omitempty"`       // 开始执行的时刻，RFC 3339
	FinishedAt string    `json:"finishedAt,omitempty"`      // 结束的时刻，RFC 3339
	Logs       []LogLine `json:"logs,omitempty"`            // 最后一批日志，与结果一并上报
}

// Service 管理执行记录。
type Service struct {
	db     *gorm.DB
	log    *slog.Logger
	client *executor.Client
	now    func() time.Time

	// OnFinished 在一次执行结束且数据库更新完成后调用，用于告警等后续处理；retried 表示本次执行失败且将重试。未设置时不调用。
	OnFinished func(run *model.JobRun, retried bool)
}

// New 创建执行记录服务。client 用于下发执行和通知终止；未设置（测试）时下发直接失败。
func New(db *gorm.DB, log *slog.Logger, client *executor.Client) *Service {
	return &Service{db: db, log: log, client: client, now: time.Now}
}

// SetClock 替换时钟来源，供测试使用。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Report 接收执行器上报的执行结果。第二个返回值表示本次上报是否被采纳：
// 已结束的执行不再采纳上报的结果（先到者生效）；仅失联状态的执行例外，迟到的结果即为最终结果。
func (s *Service) Report(ctx context.Context, runID string, req ReportRequest) (*model.JobRun, bool, error) {
	if req.Status != model.RunSuccess && req.Status != model.RunFailed {
		return nil, false, apperr.BadRequest("status 只能是 %s 或 %s", model.RunSuccess, model.RunFailed)
	}
	run, err := s.Get(ctx, runID)
	if err != nil {
		return nil, false, err
	}
	if model.RunFinal(run.Status) && run.Status != model.RunLost {
		return run, false, nil
	}
	if len(req.Logs) > 0 {
		if _, _, err := s.appendLogs(ctx, run.ID, req.Logs); err != nil {
			return nil, false, err
		}
	}
	result := truncate(strings.TrimSpace(req.Result), maxResult)
	errMsg := truncate(strings.TrimSpace(req.Error), maxError)
	if req.Status == model.RunFailed && errMsg == "" {
		errMsg = "执行失败（执行器未说明原因）"
	}
	run, err = s.finish(ctx, run, req.Status, result, errMsg, parseTime(req.StartedAt), parseTime(req.FinishedAt))
	return run, err == nil, err
}

// Finish 由中心结束尚未结束的执行：下发失败、失联、超时。已结束的执行不再修改，直接返回。
func (s *Service) Finish(ctx context.Context, runID, status, result, errMsg string) (*model.JobRun, error) {
	run, err := s.Get(ctx, runID)
	if err != nil {
		return nil, err
	}
	if model.RunFinal(run.Status) {
		return run, nil
	}
	return s.finish(ctx, run, status, result, errMsg, model.Time{}, model.Time{})
}

// finish 将 run 的状态改为 status，只更新尚未结束的执行记录；未更新到记录表示其它路径已将其结束。
// 失联（lost）的执行记录同样更新：迟到的结果即为最终结果，但不再重试，此时已超过重试时机。
//
// run 可能是先前读取的旧数据：执行记录的当前状态以事务中加锁后读取的为准（看门狗可能恰在此之前将其标记为失联）。
// 失败的执行按任务的重试设置创建下一次重试。
func (s *Service) finish(ctx context.Context, run *model.JobRun, status, result, errMsg string, started, finished model.Time) (*model.JobRun, error) {
	now := model.FromTime(s.now())
	if finished.IsZero() {
		finished = now
	}
	late := false
	applied, retried := false, false // applied 表示本次调用更新了该记录；retried 表示本次失败后将重试
	var retryErr error
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cur model.JobRun
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("status").Where("id = ?", run.ID).First(&cur).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		switch cur.Status {
		case model.RunQueued, model.RunRunning:
			applied = true
		case model.RunLost:
			late, applied = true, true
		default:
			return nil // 已结束：先到者生效
		}
		cols := map[string]any{"status": status, "result": result, "error": errMsg, "finished": finished, "lease": 0}
		if !started.IsZero() {
			cols["started"] = started
		}
		if late && status == model.RunSuccess && run.Propagate {
			// 失联时已按失败处理过它的下游依赖；迟到的结果为成功时重新处理，下游得以被触发
			cols["dep_done"] = false
		}
		if err := tx.Model(&model.JobRun{}).Where("id = ?", run.ID).Updates(cols).Error; err != nil {
			return err
		}
		if status != model.RunFailed || late {
			return nil
		}
		retried, retryErr = s.scheduleRetry(tx, run, now)
		return retryErr
	})
	if err != nil {
		return nil, err
	}
	if late && (status == model.RunSuccess || status == model.RunFailed) {
		s.log.Info("失联执行收到迟到的结果", "runId", run.ID, "status", status)
	}
	fresh, err := s.Get(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	// 其它路径已结束的执行不回调：其结束时已通知过
	if s.OnFinished != nil && applied {
		s.OnFinished(fresh, retried)
	}
	return fresh, nil
}

// scheduleRetry 按任务当前的重试设置为失败的执行创建下一次重试，返回是否已创建。任务已删除、已停用、代码中不存在或重试次数用尽时不重试。
func (s *Service) scheduleRetry(tx *gorm.DB, run *model.JobRun, now model.Time) (bool, error) {
	var job model.Job
	err := tx.Select("enabled", "missing", "retry_count", "retry_interval_sec").Where("id = ?", run.JobID).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !job.Enabled || job.Missing || job.RetryCount <= run.Attempt {
		return false, nil
	}
	retry := &model.JobRun{
		ID: jobs.NewRunID(), JobID: run.JobID, App: run.App, JobName: run.JobName, Trigger: model.TriggerRetry,
		Attempt: run.Attempt + 1, RetryOf: run.ID, Status: model.RunQueued, Param: run.Param, TimeoutSec: run.TimeoutSec,
		Operator: run.Operator, Triggered: now.Add(time.Duration(job.RetryIntervalSec) * time.Second),
		ShardIndex: run.ShardIndex, ShardTotal: run.ShardTotal, ShardGroup: run.ShardGroup, // 分片广播的分片重试时分片号不变，仍属于同一次执行
		DepRunID: run.DepRunID, Propagate: run.Propagate, // 重试沿用原执行的依赖来源，成功后同样触发下游
	}
	if err := tx.Create(retry).Error; err != nil {
		return false, err
	}
	s.log.Info("已创建重试执行记录", "app", run.App, "name", run.JobName, "runId", retry.ID, "attempt", retry.Attempt, "retryOf", run.ID)
	return true, nil
}

// AppendLogs 为一次执行追加日志，返回接收的行数以及是否有因超过上限而丢弃的行。
func (s *Service) AppendLogs(ctx context.Context, runID string, lines []LogLine) (int, bool, error) {
	if _, err := s.Get(ctx, runID); err != nil {
		return 0, false, err
	}
	return s.appendLogs(ctx, runID, lines)
}

// appendLogs 不检查执行记录是否存在，由调用方检查。
func (s *Service) appendLogs(ctx context.Context, runID string, lines []LogLine) (accepted int, dropped bool, err error) {
	var n int64
	db := s.db.WithContext(ctx)
	if err := db.Model(&model.RunLog{}).Where("run_id = ?", runID).Count(&n).Error; err != nil {
		return 0, false, err
	}
	now := model.FromTime(s.now())
	room := MaxLogLines - int(n)
	rows := make([]model.RunLog, 0, len(lines))
	for _, line := range lines {
		if len(rows) >= room {
			dropped = true
			break
		}
		at, level := parseTime(line.At), strings.ToLower(strings.TrimSpace(line.Level))
		if at.IsZero() {
			at = now
		}
		if level == "" {
			level = "info"
		}
		rows = append(rows, model.RunLog{RunID: runID, At: at, Level: truncate(level, 8), Message: truncate(line.Message, maxLogLine)})
	}
	for start := 0; start < len(rows); start += logBatch {
		end := min(start+logBatch, len(rows))
		if err := db.Create(rows[start:end]).Error; err != nil {
			return accepted, dropped, err
		}
		accepted = end
	}
	return accepted, dropped, nil
}

// Kill 人工终止一次执行。排队中尚未下发的执行直接作废；正在执行的执行先修改状态，再通知执行器终止。
// 已结束的执行不再修改，直接返回。是否通知执行器按更新后的记录判断：没更新到记录说明执行已结束或已被
// 别处终止，不再通知；读取时还在排队、更新前恰好被下发的执行，地址已写入，同样要通知。
func (s *Service) Kill(ctx context.Context, runID, reason string) (*model.JobRun, error) {
	if strings.TrimSpace(reason) == "" {
		reason = "人工终止"
	}
	run, err := s.Get(ctx, runID)
	if err != nil {
		return nil, err
	}
	if model.RunFinal(run.Status) {
		return run, nil
	}
	now := model.FromTime(s.now())
	res := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("id = ? AND status IN ?", runID, []string{model.RunQueued, model.RunRunning}).
		Updates(map[string]any{"status": model.RunKilled, "error": reason, "finished": now, "lease": 0})
	if res.Error != nil {
		return nil, res.Error
	}
	fresh, err := s.Get(ctx, runID)
	if err != nil {
		return nil, err
	}
	if res.RowsAffected == 0 {
		// 读取之后执行已结束或已被别处终止
		return fresh, nil
	}
	if fresh.Address != "" {
		go s.killRemote(fresh, reason)
	}
	s.log.Info("已终止执行", "runId", runID, "reason", reason)
	return fresh, nil
}

// KillRemote 通知执行器终止一次执行。调用方已修改状态，通知失败时仅记录日志。
func (s *Service) KillRemote(ctx context.Context, run *model.JobRun, reason string) error {
	if run.Address == "" {
		return nil
	}
	err := s.client.Kill(ctx, run.Address, run.ID)
	if err != nil {
		s.log.Warn("通知执行器终止执行失败", "runId", run.ID, "address", run.Address, "reason", reason, "err", err)
	}
	return err
}

func (s *Service) killRemote(run *model.JobRun, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.KillRemote(ctx, run, reason)
}

// Filter 是控制台查询执行记录的条件。零值表示不限。
type Filter struct {
	JobID    uint64
	App      string
	Apps     []string // 仅查询这些应用；nil 表示不限
	JobName  string
	Status   string
	Trigger  string
	From     model.Time // 仅查询该时刻起（含）触发的执行
	To       model.Time // 仅查询该时刻之前（不含）触发的执行
	Page     int        // 从 1 开始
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

// filtered 为查询 q 附加按条件筛选执行记录的 where 子句；分页、计数、导出共用。
func filtered(q *gorm.DB, f Filter) *gorm.DB {
	if f.JobID != 0 {
		q = q.Where("job_id = ?", f.JobID)
	}
	if f.App != "" {
		q = q.Where("app = ?", f.App)
	}
	if f.Apps != nil {
		q = q.Where("app IN ?", f.Apps) // 空列表不匹配任何记录（IN (NULL)）
	}
	if f.JobName != "" {
		q = q.Where("job_name = ?", f.JobName)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Trigger != "" {
		q = q.Where(map[string]any{"trigger": f.Trigger}) // trigger 是 MySQL 的保留字，映射里的列名会被加上引号
	}
	if !f.From.IsZero() {
		q = q.Where("triggered >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("triggered < ?", f.To)
	}
	return q
}

// LogFilter 是读取日志的条件：起始行位置与最大行数。
type LogFilter struct {
	After uint64 // 仅读取编号大于该值的行；0 表示从头读取
	Limit int    // 默认 500，最多 5000
}

func (f *LogFilter) normalize() {
	if f.Limit < 1 {
		f.Limit = 500
	}
	if f.Limit > 5000 {
		f.Limit = 5000
	}
}

// List 按条件分页列出执行记录，按触发时刻倒序。
func (s *Service) List(ctx context.Context, f Filter) ([]View, int64, error) {
	f.normalize()
	base := func() *gorm.DB { return s.db.WithContext(ctx).Model(&model.JobRun{}) }
	var total int64
	if err := filtered(base(), f).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []View
	q := filtered(base(), f).Select(
		"job_runs.*, (SELECT COUNT(*) FROM run_logs WHERE run_logs.run_id = job_runs.id) AS log_lines")
	if err := q.Order("triggered DESC, shard_index, id").Limit(f.PageSize).Offset((f.Page - 1) * f.PageSize).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ExportSize 返回按条件 f 选出的执行次数及其日志总行数，用于导出前估算范围。
func (s *Service) ExportSize(ctx context.Context, f Filter) (runs, lines int64, err error) {
	base := func() *gorm.DB { return s.db.WithContext(ctx).Model(&model.JobRun{}) }
	if err = filtered(base(), f).Count(&runs).Error; err != nil {
		return 0, 0, err
	}
	err = s.db.WithContext(ctx).Model(&model.RunLog{}).Where("run_id IN (?)", filtered(base(), f).Select("id")).Count(&lines).Error
	return runs, lines, err
}

// Each 按条件从旧到新遍历执行记录，每条记录及其全部日志传给 fn；fn 返回错误时停止遍历。
func (s *Service) Each(ctx context.Context, f Filter, fn func(run *model.JobRun, logs []model.RunLog) error) error {
	var last model.Time
	var lastID string
	for page := 0; ; page++ {
		q := filtered(s.db.WithContext(ctx).Model(&model.JobRun{}), f)
		if page > 0 {
			q = q.Where("(triggered > ? OR (triggered = ? AND id > ?))", last, last, lastID)
		}
		var rows []model.JobRun
		if err := q.Order("triggered, id").Limit(500).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			logs, err := s.AllLogs(ctx, rows[i].ID)
			if err != nil {
				return err
			}
			if err := fn(&rows[i], logs); err != nil {
				return err
			}
		}
		if len(rows) < 500 {
			return nil
		}
		last, lastID = rows[len(rows)-1].Triggered, rows[len(rows)-1].ID
	}
}

// AllLogs 返回一次执行的全部日志，按写入顺序。一次执行最多保存 MaxLogLines 行。
func (s *Service) AllLogs(ctx context.Context, runID string) ([]model.RunLog, error) {
	var rows []model.RunLog
	err := s.db.WithContext(ctx).Where("run_id = ?", runID).Order("seq").Find(&rows).Error
	return rows, err
}

// Get 返回一次执行记录。
func (s *Service) Get(ctx context.Context, runID string) (*model.JobRun, error) {
	var run model.JobRun
	if err := s.db.WithContext(ctx).First(&run, "id = ?", runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &run, nil
}

// GetView 返回控制台显示的一次执行（含日志行数）。
func (s *Service) GetView(ctx context.Context, runID string) (View, error) {
	var v View
	res := s.db.WithContext(ctx).Model(&model.JobRun{}).Select(
		"job_runs.*, (SELECT COUNT(*) FROM run_logs WHERE run_logs.run_id = job_runs.id) AS log_lines").
		Where("job_runs.id = ?", runID).Limit(1).Scan(&v)
	if res.Error != nil {
		return View{}, res.Error
	}
	if res.RowsAffected == 0 {
		return View{}, ErrNotFound
	}
	return v, nil
}

// Logs 返回一次执行的日志，按写入顺序。执行记录不存在时返回 ErrNotFound。
func (s *Service) Logs(ctx context.Context, runID string, f LogFilter) ([]model.RunLog, error) {
	f.normalize()
	var exists int64
	db := s.db.WithContext(ctx)
	if err := db.Model(&model.JobRun{}).Where("id = ?", runID).Count(&exists).Error; err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrNotFound
	}
	var rows []model.RunLog
	err := db.Where("run_id = ? AND seq > ?", runID, f.After).Order("seq").Limit(f.Limit).Find(&rows).Error
	return rows, err
}

// Due 返回已到达下发时刻的执行记录，按触发时刻先后排序。after 不为零时只取排在它之后的记录（接着上一页的末尾往后取）。
func (s *Service) Due(ctx context.Context, now time.Time, limit int, after model.JobRun) ([]model.JobRun, error) {
	q := s.db.WithContext(ctx).Where("status = ? AND triggered <= ?", model.RunQueued, model.FromTime(now))
	if after.ID != "" {
		q = q.Where("(triggered > ? OR (triggered = ? AND id > ?))", after.Triggered, after.Triggered, after.ID)
	}
	var rows []model.JobRun
	err := q.Order("triggered, id").Limit(limit).Find(&rows).Error
	return rows, err
}

// Expired 返回租约到期的执行记录：已到达向执行器查询结果的时刻但仍无结果。
func (s *Service) Expired(ctx context.Context, now time.Time, limit int) ([]model.JobRun, error) {
	var rows []model.JobRun
	err := s.db.WithContext(ctx).
		Where("status = ? AND lease <= ?", model.RunRunning, model.FromTime(now)).
		Order("lease, id").Limit(limit).Find(&rows).Error
	return rows, err
}

// Claim 将一条排队中的执行记录标记为正在执行，记录接收下发的实例，并设置看门狗的租约到期时刻。返回是否认领成功（其它实例可能已下发）。
//
// exclusive 为真时（「排队」阻塞策略的任务），同一任务存在正在执行的执行时不认领。判断与认领在同一事务中完成，并先锁定任务行：
// 两个中心实例同时为主实例、各自判断该任务没有正在执行的执行时，仅一方认领成功，该任务不会因两次触发而并行执行。
func (s *Service) Claim(ctx context.Context, jobID uint64, runID, address string, now, lease time.Time, exclusive bool) (bool, error) {
	claimed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if exclusive {
			// 锁定任务行：另一个中心实例认领同一任务的执行时，须等待本事务结束再判断
			var lock model.Job
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", jobID).Limit(1).Find(&lock).Error; err != nil {
				return err
			}
			var n int64
			if err := tx.Model(&model.JobRun{}).Where("job_id = ? AND status = ?", jobID, model.RunRunning).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return nil
			}
		}
		res := tx.Model(&model.JobRun{}).
			Where("id = ? AND status = ?", runID, model.RunQueued).
			Updates(map[string]any{
				"status": model.RunRunning, "address": address,
				"started": model.FromTime(now), "lease": model.FromTime(lease),
			})
		claimed = res.RowsAffected == 1
		return res.Error
	})
	return claimed, err
}

// SkipQueued 把一条仍在排队中的执行记为已跳过并写明原因，返回是否生效。已经开始执行或已经结束的执行不动。
func (s *Service) SkipQueued(ctx context.Context, runID, why string) (bool, error) {
	res := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("id = ? AND status = ?", runID, model.RunQueued).
		Updates(map[string]any{"status": model.RunSkipped, "error": why, "finished": model.FromTime(s.now()), "lease": 0})
	if res.Error != nil || res.RowsAffected == 0 {
		return false, res.Error
	}
	if s.OnFinished != nil {
		if fresh, err := s.Get(ctx, runID); err == nil {
			s.OnFinished(fresh, false)
		}
	}
	return true, nil
}

// Extend 为一次执行续租。
func (s *Service) Extend(ctx context.Context, runID string, lease time.Time) error {
	return s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("id = ? AND status = ?", runID, model.RunRunning).
		Update("lease", model.FromTime(lease)).Error
}

// HasRunning 判断任务当前是否存在正在执行的执行。
func (s *Service) HasRunning(ctx context.Context, jobID uint64) (bool, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("job_id = ? AND status = ?", jobID, model.RunRunning).Count(&n).Error
	return n > 0, err
}

// Split 将一条排队中的执行按「分片广播」展开为 n 片：自身改为第 0 片，其余 n-1 片由其复制生成，每片一条执行记录。
// 返回全部分片（下标即分片号），仅对尚未展开且仍在排队的执行生效：未更新到记录（已被其它路径结束，
// 或两个中心实例同时为主实例且另一方刚完成展开）时返回 nil。
func (s *Service) Split(ctx context.Context, run *model.JobRun, n int) ([]model.JobRun, error) {
	if n < 1 {
		return nil, nil
	}
	var out []model.JobRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.JobRun{}).Where("id = ? AND status = ? AND shard_total = 0", run.ID, model.RunQueued).
			Updates(map[string]any{"shard_index": 0, "shard_total": n, "shard_group": run.ID})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		shards := make([]model.JobRun, 0, n)
		for i := 1; i < n; i++ {
			shards = append(shards, model.JobRun{
				ID: jobs.NewRunID(), JobID: run.JobID, App: run.App, JobName: run.JobName, Trigger: run.Trigger,
				Attempt: run.Attempt, RetryOf: run.RetryOf, Status: model.RunQueued, Param: run.Param, TimeoutSec: run.TimeoutSec,
				Operator: run.Operator, Triggered: run.Triggered, ShardIndex: i, ShardTotal: n,
				DepRunID: run.DepRunID, Propagate: run.Propagate, // 各分片沿用原执行的依赖来源
				ShardGroup: run.ID, // 各分片同属这一次执行，处理下游依赖时等各片都结束
			})
		}
		if len(shards) > 0 {
			if err := tx.Create(&shards).Error; err != nil {
				return err
			}
		}
		first := *run
		first.ShardIndex, first.ShardTotal = 0, n
		out = append([]model.JobRun{first}, shards...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Clean 删除应用 app 中在 before 之前结束的执行记录及其日志，返回删除的执行次数。
func (s *Service) Clean(ctx context.Context, app string, before time.Time, limit int) (int64, error) {
	db := s.db.WithContext(ctx)
	var ids []string
	if err := db.Model(&model.JobRun{}).Where("app = ? AND finished > 0 AND finished < ? AND status IN ?", app, model.FromTime(before), model.FinalStatuses()).
		Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("run_id IN ?", ids).Delete(&model.RunLog{}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", ids).Delete(&model.JobRun{}).Error
	})
	return int64(len(ids)), err
}

// View 是控制台显示的一次执行。
type View struct {
	ID         string     `json:"id"`
	JobID      string     `json:"jobId"`
	App        string     `json:"app"`
	JobName    string     `json:"jobName"`
	Trigger    string     `json:"trigger"`
	Attempt    int        `json:"attempt"`
	RetryOf    string     `json:"retryOf,omitempty"`
	DepRunID   string     `json:"depRunId,omitempty"` // 依赖触发时，触发本次执行的上游执行编号；非依赖触发时省略
	Status     string     `json:"status"`
	Address    string     `json:"address,omitempty"`
	Param      string     `json:"param"`
	TimeoutSec int        `json:"timeoutSec"`
	Operator   string     `json:"operator,omitempty"`
	Triggered  model.Time `json:"triggered"`
	Started    model.Time `json:"started"`
	Finished   model.Time `json:"finished"`
	Result     string     `json:"result,omitempty"`
	Error      string     `json:"error,omitempty"`
	LogLines   int64      `json:"logLines"`
	// 分片广播时：ShardIndex 为分片编号（从 0 开始），ShardTotal 为分片总数。不分片的执行两项均为 0。
	ShardIndex int `json:"shardIndex"`
	ShardTotal int `json:"shardTotal,omitempty"`
	// Merged 表示本次触发并入已有的排队中的执行（阻塞策略为「合并」），未新建执行记录。
	Merged bool `json:"merged,omitempty"`
}

// ViewOf 将执行记录转换为控制台显示的视图。
func ViewOf(run *model.JobRun) View {
	v := View{
		ID: run.ID, App: run.App, JobName: run.JobName, Trigger: run.Trigger, Attempt: run.Attempt, RetryOf: run.RetryOf, DepRunID: run.DepRunID,
		Status: run.Status, Address: run.Address, Param: run.Param, TimeoutSec: run.TimeoutSec, Operator: run.Operator,
		Triggered: run.Triggered, Started: run.Started, Finished: run.Finished, Result: run.Result, Error: run.Error,
		ShardIndex: run.ShardIndex, ShardTotal: run.ShardTotal, Merged: run.Merged,
	}
	if run.JobID != 0 {
		v.JobID = jobs.JobID(run.JobID)
	}
	return v
}

// parseTime 解析执行器上报的 RFC 3339 时刻；缺省或无法解析时返回零值，由中心使用自身时钟。
func parseTime(s string) model.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return model.Time{}
	}
	return model.FromTime(t)
}

// truncate 将超过 n 字节的字符串截短，不切断字符，截断后末尾追加省略号。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if b.Len()+utf8.RuneLen(r) > n {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "…"
}

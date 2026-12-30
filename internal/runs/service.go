// Package runs 管每一次执行：下发之后的状态流转、执行器报上来的结果和日志、页面上的查询与人工终止。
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

// ErrNotFound：要找的执行记录不在库里。
var ErrNotFound = apperr.NotFound("执行记录不存在")

const (
	// MaxLogLines 是一次执行最多保存的日志行数，超出的部分不再保存。
	MaxLogLines = 20000

	maxResult  = 64 << 10 // 结果摘要最多存这么多字节
	maxError   = 4 << 10  // 失败原因最多存这么多字节
	maxLogLine = 8 << 10  // 一行日志最多存这么多字节
	logBatch   = 200      // 日志每批写这么多行
)

// LogLine 是执行器推上来的一行日志。
type LogLine struct {
	At      string `json:"at,omitempty"`    // 执行器写下这一行的时刻，RFC 3339；没有就由中心补
	Level   string `json:"level,omitempty"` // debug、info、warn、error；空是 info
	Message string `json:"message"`         // 日志内容
}

// ReportRequest 是执行器报上来的执行结果。
type ReportRequest struct {
	Status     string    `json:"status" binding:"required"` // success 或 failed
	Result     string    `json:"result,omitempty"`          // 结果摘要
	Error      string    `json:"error,omitempty"`           // 失败原因
	StartedAt  string    `json:"startedAt,omitempty"`       // 开始执行的时刻，RFC 3339
	FinishedAt string    `json:"finishedAt,omitempty"`      // 结束的时刻，RFC 3339
	Logs       []LogLine `json:"logs,omitempty"`            // 最后一批日志，和结果一起报上来
}

// Service 管执行记录。
type Service struct {
	db     *gorm.DB
	log    *slog.Logger
	client *executor.Client
	now    func() time.Time

	// OnFinished 在一次执行刚结束、库也改完之后被调用；retried 说明这次失败了、还会重试。用来做告警这类事后的事。没设就不调用。
	OnFinished func(run *model.JobRun, retried bool)
}

// New 建管执行记录的服务。client 用来下发执行、通知终止；没有（测试）时下发会直接失败。
func New(db *gorm.DB, log *slog.Logger, client *executor.Client) *Service {
	return &Service{db: db, log: log, client: client, now: time.Now}
}

// SetClock 换掉看时间的地方。测试用。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Report 收下执行器报上来的执行结果。第二个返回值说明这次上报有没有被采纳：
// 已经结束的执行再报结果不采纳（谁先到算谁）；只有「结果不明」的那一次例外——迟到的结果就是答案。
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
		errMsg = "执行失败（执行器没有说明原因）"
	}
	run, err = s.finish(ctx, run, req.Status, result, errMsg, parseTime(req.StartedAt), parseTime(req.FinishedAt))
	return run, err == nil, err
}

// Finish 由中心结束一次还没结束的执行：下发失败、失联、超时。已经结束的原样返回。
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

// finish 把 run 标成 status。只改还没结束的那一行，改不到说明别处已经结束了它。
// 结果不明（lost）的那一行也改：迟到的结果就是答案，但不再重试——早就错过了重试的时候。
//
// run 可能是刚才读到的旧样子：这一行现在的状态以事务里锁住之后读到的为准（看门狗可能刚好在这一下之前把它记成了结果不明）。
// 失败的执行按任务的重试设置登记下一次重试。
func (s *Service) finish(ctx context.Context, run *model.JobRun, status, result, errMsg string, started, finished model.Time) (*model.JobRun, error) {
	now := model.FromTime(s.now())
	if finished.IsZero() {
		finished = now
	}
	late := false
	applied, retried := false, false // applied：这一行是这次改掉的；retried：这次失败之后还会重试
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
			return nil // 已经结束了：谁先到算谁
		}
		cols := map[string]any{"status": status, "result": result, "error": errMsg, "finished": finished, "lease": 0}
		if !started.IsZero() {
			cols["started"] = started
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
		s.log.Info("结果不明的那一次执行迟到的结果到了", "runId", run.ID, "status", status)
	}
	fresh, err := s.Get(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	// 别处已经结束了的那一次不算：它结束的时候那边已经通知过
	if s.OnFinished != nil && applied {
		s.OnFinished(fresh, retried)
	}
	return fresh, nil
}

// scheduleRetry 按任务现在的重试设置，给失败的执行登记下一次重试，返回有没有登记。任务删了、停用了、代码里没了，或者次数用完了就不重试。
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
		ShardIndex: run.ShardIndex, ShardTotal: run.ShardTotal, // 分片广播的那一片重试，分片号不变
	}
	if err := tx.Create(retry).Error; err != nil {
		return false, err
	}
	s.log.Info("登记了重试", "app", run.App, "name", run.JobName, "runId", retry.ID, "attempt", retry.Attempt, "retryOf", run.ID)
	return true, nil
}

// AppendLogs 给一次执行追加日志，返回收下的行数和有没有因为超过上限丢掉的行。
func (s *Service) AppendLogs(ctx context.Context, runID string, lines []LogLine) (int, bool, error) {
	if _, err := s.Get(ctx, runID); err != nil {
		return 0, false, err
	}
	return s.appendLogs(ctx, runID, lines)
}

// appendLogs 不查执行记录在不在，调用方查过了。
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

// Kill 人工终止一次执行。排着队还没下发的直接作废；正在执行的先把状态改掉，再通知执行器停手。
// 已经结束的原样返回。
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
	if res.RowsAffected == 0 {
		return s.Get(ctx, runID)
	}
	if run.Status == model.RunRunning && run.Address != "" {
		go s.killRemote(run, reason)
	}
	s.log.Info("终止了执行", "runId", runID, "reason", reason)
	return s.Get(ctx, runID)
}

// KillRemote 通知执行器终止一次执行。调用方已经把状态改掉了，通知不成也只记日志。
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

// Filter 是页面上查执行记录的条件。零值表示不限。
type Filter struct {
	JobID    uint64
	App      string
	Apps     []string // 只看这几个应用里的；nil 是不限
	JobName  string
	Status   string
	Trigger  string
	From     model.Time // 只要这个时刻起（含）触发的
	To       model.Time // 只要这个时刻之前（不含）触发的
	Page     int        // 从 1 数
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

// filtered 给查询 q 加上按条件挑执行记录的 where：分页、计数、导出都用它。
func filtered(q *gorm.DB, f Filter) *gorm.DB {
	if f.JobID != 0 {
		q = q.Where("job_id = ?", f.JobID)
	}
	if f.App != "" {
		q = q.Where("app = ?", f.App)
	}
	if f.Apps != nil {
		q = q.Where("app IN ?", f.Apps) // 空清单一条都查不到（IN (NULL)）
	}
	if f.JobName != "" {
		q = q.Where("job_name = ?", f.JobName)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Trigger != "" {
		q = q.Where("trigger = ?", f.Trigger)
	}
	if !f.From.IsZero() {
		q = q.Where("triggered >= ?", f.From)
	}
	if !f.To.IsZero() {
		q = q.Where("triggered < ?", f.To)
	}
	return q
}

// LogFilter 是取日志的条件：从哪一行之后取、最多取几行。
type LogFilter struct {
	After uint64 // 只取编号比它大的行；0 从头取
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

// List 按条件分页列出执行记录，新的在前。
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

// ExportSize 数出按条件 f 能选出多少次执行、它们一共有多少行日志。导出前先看范围有多大。
func (s *Service) ExportSize(ctx context.Context, f Filter) (runs, lines int64, err error) {
	base := func() *gorm.DB { return s.db.WithContext(ctx).Model(&model.JobRun{}) }
	if err = filtered(base(), f).Count(&runs).Error; err != nil {
		return 0, 0, err
	}
	err = s.db.WithContext(ctx).Model(&model.RunLog{}).Where("run_id IN (?)", filtered(base(), f).Select("id")).Count(&lines).Error
	return runs, lines, err
}

// Each 按条件从旧到新遍历执行记录，每条连同它的全部日志交给 fn；fn 返回错误就停下来。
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

// AllLogs 取一次执行的全部日志，按写入顺序。一次执行最多保存 MaxLogLines 行。
func (s *Service) AllLogs(ctx context.Context, runID string) ([]model.RunLog, error) {
	var rows []model.RunLog
	err := s.db.WithContext(ctx).Where("run_id = ?", runID).Order("seq").Find(&rows).Error
	return rows, err
}

// Get 取一次执行。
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

// GetView 取页面上的一次执行（带日志行数）。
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

// Logs 取一次执行的日志，按写入顺序。执行记录不存在时返回 ErrNotFound。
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

// Due 取到该下发的时候的执行，先到点的先发。
func (s *Service) Due(ctx context.Context, now time.Time, limit int) ([]model.JobRun, error) {
	var rows []model.JobRun
	err := s.db.WithContext(ctx).
		Where("status = ? AND triggered <= ?", model.RunQueued, model.FromTime(now)).
		Order("triggered, id").Limit(limit).Find(&rows).Error
	return rows, err
}

// Expired 取租约到期的执行：到了该问执行器的时候还没结果。
func (s *Service) Expired(ctx context.Context, now time.Time, limit int) ([]model.JobRun, error) {
	var rows []model.JobRun
	err := s.db.WithContext(ctx).
		Where("status = ? AND lease <= ?", model.RunRunning, model.FromTime(now)).
		Order("lease, id").Limit(limit).Find(&rows).Error
	return rows, err
}

// Claim 把一次排队的执行标成正在执行、记下发给哪个实例，并给出看门狗的租约到期时刻。返回有没有抢到（别的实例可能已经发过了）。
//
// exclusive 为真时（「排队」的任务），同一个任务上还有在执行的就不抢。判断和认领在同一个事务里，并且先锁住任务那一行：
// 两份中心同时当主实例、各自看到这个任务还没有在跑时，也只能有一份认领成功，排队的任务不会被两次触发叠着跑。
func (s *Service) Claim(ctx context.Context, jobID uint64, runID, address string, now, lease time.Time, exclusive bool) (bool, error) {
	claimed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if exclusive {
			// 锁住任务这一行：别的一份中心要认领同一个任务的执行时，会等到这个事务结束再判断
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

// Extend 给一次执行续租约。
func (s *Service) Extend(ctx context.Context, runID string, lease time.Time) error {
	return s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("id = ? AND status = ?", runID, model.RunRunning).
		Update("lease", model.FromTime(lease)).Error
}

// HasRunning 看一个任务此刻有没有正在执行的执行。
func (s *Service) HasRunning(ctx context.Context, jobID uint64) (bool, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("job_id = ? AND status = ?", jobID, model.RunRunning).Count(&n).Error
	return n > 0, err
}

// Split 把一次排队中的执行按「分片广播」展开成 n 片：它自己改成第 0 片，再照它复制出其余 n-1 片，一片一条执行记录。
// 返回这几片（下标就是片号）。只对还没展开过、还在排队的执行起作用：改不到（已经被别的路径结束了，
// 或者两份中心同时当主实例、另一份刚刚展开过）返回空。
func (s *Service) Split(ctx context.Context, run *model.JobRun, n int) ([]model.JobRun, error) {
	if n < 1 {
		return nil, nil
	}
	var out []model.JobRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.JobRun{}).Where("id = ? AND status = ? AND shard_total = 0", run.ID, model.RunQueued).
			Updates(map[string]any{"shard_index": 0, "shard_total": n})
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

// Clean 删掉应用 app 里在 before 之前结束的执行记录和它们的日志。返回删掉的执行数。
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

// View 是页面上的一次执行。
type View struct {
	ID         string     `json:"id"`
	JobID      string     `json:"jobId"`
	App        string     `json:"app"`
	JobName    string     `json:"jobName"`
	Trigger    string     `json:"trigger"`
	Attempt    int        `json:"attempt"`
	RetryOf    string     `json:"retryOf,omitempty"`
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
	// 分片广播时：ShardIndex 是这一片的编号（从 0 数），ShardTotal 是一共几片。不分片的执行两项都是 0。
	ShardIndex int `json:"shardIndex"`
	ShardTotal int `json:"shardTotal,omitempty"`
	// Merged：这次触发并进了已经在等的那一次执行（阻塞策略是「合并」），没有新建。
	Merged bool `json:"merged,omitempty"`
}

// ViewOf 把一条执行记录转成页面上的样子。
func ViewOf(run *model.JobRun) View {
	v := View{
		ID: run.ID, App: run.App, JobName: run.JobName, Trigger: run.Trigger, Attempt: run.Attempt, RetryOf: run.RetryOf,
		Status: run.Status, Address: run.Address, Param: run.Param, TimeoutSec: run.TimeoutSec, Operator: run.Operator,
		Triggered: run.Triggered, Started: run.Started, Finished: run.Finished, Result: run.Result, Error: run.Error,
		ShardIndex: run.ShardIndex, ShardTotal: run.ShardTotal, Merged: run.Merged,
	}
	if run.JobID != 0 {
		v.JobID = jobs.JobID(run.JobID)
	}
	return v
}

// parseTime 读执行器报上来的 RFC 3339 时刻；没有或者读不出来时返回零值，由中心用自己的时钟。
func parseTime(s string) model.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return model.Time{}
	}
	return model.FromTime(t)
}

// truncate 把超过 n 字节的字符串截短，不切断字符，截过的末尾带省略号。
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

// Package jobs 管任务档案：执行器上报的任务清单和库里档案的对账、页面上对任务的增删改、触发一次执行。
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/schedule"
)

// ErrNotFound：要找的任务不在库里。
var ErrNotFound = apperr.NotFound("任务不存在")

// LiveAfter 是执行器多久没报心跳算离线。SDK 每 30 秒报一次心跳，这里留了三倍余量。
const LiveAfter = 90 * time.Second

// Service 管任务档案。
type Service struct {
	db       *gorm.DB
	log      *slog.Logger
	settings *apps.Service // 各应用的设置：自动建档、时区
	instance string
	now      func() time.Time

	// Killer 用来通知执行器终止一次正在执行的执行（「顶掉上一次」的阻塞策略用）。可以不设。
	Killer func(ctx context.Context, run *model.JobRun, reason string) error

	// kills 收着要通知执行器终止的执行（事务里登记，提交后由 flushKills 发出去）。
	kills chan *model.JobRun
}

// New 建管任务档案的服务。instance 是这个中心自己的名字，用在任务清单对账的锁上。
func New(db *gorm.DB, log *slog.Logger, settings *apps.Service, instance string) *Service {
	return &Service{db: db, log: log, settings: settings, instance: instance, now: time.Now, kills: make(chan *model.JobRun, 256)}
}

// SetClock 换掉看时间的地方。测试用。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// View 是页面上的一行任务：档案本身，加上最近一次执行的结果。
type View struct {
	ID               string     `json:"id"`
	App              string     `json:"app"`
	Name             string     `json:"name"`
	Title            string     `json:"title"`
	Description      string     `json:"description"`
	Cron             string     `json:"cron"`
	Param            string     `json:"param"`
	TimeoutSec       int        `json:"timeoutSec"`
	BlockStrategy    string     `json:"blockStrategy"`
	RouteStrategy    string     `json:"routeStrategy"`
	RetryCount       int        `json:"retryCount"`
	RetryIntervalSec int        `json:"retryIntervalSec"`
	Enabled          bool       `json:"enabled"`
	Missing          bool       `json:"missing"`
	FromCode         bool       `json:"fromCode"`
	Changed          []string   `json:"changed"` // 页面上改过的项
	NextTrigger      model.Time `json:"nextTrigger"`
	LastTrigger      model.Time `json:"lastTrigger"`
	LastStatus       string     `json:"lastStatus"` // 最近一次执行的状态；没执行过是空
	LastFinished     model.Time `json:"lastFinished"`
	Created          model.Time `json:"created"`
	Updated          model.Time `json:"updated"`
}

// Filter 是页面上查任务的条件。零值表示不限。
type Filter struct {
	App      string
	Keyword  string // 名称或标题里包含的字
	Enabled  *bool
	Page     int // 从 1 数
	PageSize int
}

// CreateRequest 是在页面上登记一个任务：应用、任务名，加上可选的初始设置。
type CreateRequest struct {
	App  string `json:"app" binding:"required"`
	Name string `json:"name" binding:"required"`
	model.JobOverrides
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

func page(f Filter) int { return (f.Page - 1) * f.PageSize }

// List 按条件分页列出任务。
func (s *Service) List(ctx context.Context, f Filter) ([]View, int64, error) {
	f.normalize()
	q := s.db.WithContext(ctx).Model(&model.Job{})
	if f.App != "" {
		q = q.Where("app = ?", f.App)
	}
	if f.Enabled != nil {
		q = q.Where("enabled = ?", *f.Enabled)
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		pat := "%" + escapeLike(kw) + "%"
		q = q.Where("(name LIKE ? ESCAPE ? OR title LIKE ? ESCAPE ?)", pat, likeEscape, pat, likeEscape)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var jobs []model.Job
	if err := q.Order("app, name").Limit(f.PageSize).Offset(page(f)).Find(&jobs).Error; err != nil {
		return nil, 0, err
	}
	views, err := s.views(ctx, jobs)
	return views, total, err
}

// Get 取一个任务。
func (s *Service) Get(ctx context.Context, id uint64) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	views, err := s.views(ctx, []model.Job{*job})
	if err != nil {
		return View{}, err
	}
	return views[0], nil
}

func (s *Service) get(ctx context.Context, id uint64) (*model.Job, error) {
	var job model.Job
	if err := s.db.WithContext(ctx).First(&job, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &job, nil
}

// views 给任务补上页面上要显示的项：改过的项、最近一次执行的结果。
func (s *Service) views(ctx context.Context, jobs []model.Job) ([]View, error) {
	if len(jobs) == 0 {
		return []View{}, nil
	}
	ids := make([]uint64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	// 每个任务最近登记的那一次执行。
	var latest []model.JobRun
	err := s.db.WithContext(ctx).
		Table("job_runs AS r").
		Select("r.job_id, r.status, r.finished").
		Joins("JOIN (SELECT job_id, MAX(triggered) AS t FROM job_runs WHERE job_id IN ? GROUP BY job_id) AS m ON m.job_id = r.job_id AND m.t = r.triggered", ids).
		Find(&latest).Error
	if err != nil {
		return nil, err
	}
	last := map[uint64]model.JobRun{}
	for _, r := range latest {
		if _, ok := last[r.JobID]; !ok {
			last[r.JobID] = r
		}
	}
	views := make([]View, 0, len(jobs))
	for _, j := range jobs {
		v := View{
			ID: JobID(j.ID), App: j.App, Name: j.Name, Title: j.Title, Description: j.Description,
			Cron: j.Cron, Param: j.Param, TimeoutSec: j.TimeoutSec, BlockStrategy: j.BlockStrategy,
			RouteStrategy: j.RouteStrategy, RetryCount: j.RetryCount, RetryIntervalSec: j.RetryIntervalSec,
			Enabled: j.Enabled, Missing: j.Missing, FromCode: j.FromCode,
			NextTrigger: j.NextTrigger, LastTrigger: j.LastTrigger, Created: j.Created, Updated: j.Updated,
			Changed: []string{},
		}
		if _, overrides, err := j.ParseSettings(); err == nil {
			if changed := overrides.Changed(); len(changed) > 0 {
				v.Changed = changed
			}
		}
		if r, ok := last[j.ID]; ok {
			v.LastStatus, v.LastFinished = r.Status, r.Finished
		}
		views = append(views, v)
	}
	return views, nil
}

// Update 改任务的设置。req 里给了的项被改成给定的值，没给的项不动。
//
// 给的值是任务实际生效的值：和代码里声明的相同的项不算「页面上改过的」，之后代码里的值变了会跟着变。
func (s *Service) Update(ctx context.Context, id uint64, req model.JobOverrides) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	decl, overrides, err := job.ParseSettings()
	if err != nil {
		return View{}, err
	}
	wanted := model.Effective(decl, overrides) // 现在生效的
	wanted = model.Effective(wanted, req)      // 叠上这次改的
	changed, stored, err := settle(decl, wanted)
	if err != nil {
		return View{}, err
	}
	now := model.FromTime(s.now())
	cols := columnMap(stored)
	cols["overrides"] = changed.JSON()
	cols["updated"] = now
	if stored.Cron != job.Cron {
		cols["next_trigger"] = s.nextTrigger(ctx, job.App, stored, job.Enabled && !job.Missing, now)
	}
	if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error; err != nil {
		return View{}, err
	}
	return s.Get(ctx, id)
}

// Revert 把页面上改过的设置全部撤掉，任务回到代码里声明的设置（代码没有声明的项用默认值）。
// 只对代码里声明的任务有意义：页面上登记的任务没有代码里的设置可回。
func (s *Service) Revert(ctx context.Context, id uint64) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if !job.FromCode {
		return View{}, apperr.BadRequest("页面上登记的任务没有代码里的设置可以恢复；要改设置直接改")
	}
	decl, err := model.ParseDecl(job.Decl)
	if err != nil {
		return View{}, err
	}
	stored := decl.WithDefaults()
	now := model.FromTime(s.now())
	cols := columnMap(stored)
	cols["overrides"], cols["updated"] = model.JobOverrides{}.JSON(), now
	if stored.Cron != job.Cron {
		cols["next_trigger"] = s.nextTrigger(ctx, job.App, stored, job.Enabled && !job.Missing, now)
	}
	if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error; err != nil {
		return View{}, err
	}
	s.log.Info("任务恢复了代码里的设置", "app", job.App, "name", job.Name)
	return s.Get(ctx, id)
}

// settle 检查设置合不合法，算出要存进库里的两项：页面上改过的项，和填好默认值的实际设置。
func settle(decl, wanted model.JobDecl) (model.JobOverrides, model.JobDecl, error) {
	// 页面上选了默认值的策略，按「没有指定」存：这样代码以后改成别的策略时它跟着变。
	if wanted.BlockStrategy == model.DefaultBlockStrategy && decl.BlockStrategy == "" {
		wanted.BlockStrategy = ""
	}
	if wanted.RouteStrategy == model.DefaultRouteStrategy && decl.RouteStrategy == "" {
		wanted.RouteStrategy = ""
	}
	wanted.Cron = strings.TrimSpace(wanted.Cron)
	stored := wanted.WithDefaults()
	if err := stored.Validate(); err != nil {
		return model.JobOverrides{}, model.JobDecl{}, apperr.BadRequest("设置不合法：%s", err)
	}
	if !schedule.Valid(stored.Cron) {
		if _, err := schedule.Parse(stored.Cron); err != nil {
			return model.JobOverrides{}, model.JobDecl{}, apperr.BadRequest("定时表达式不合法：%s", err)
		}
	}
	return model.Diff(decl, wanted), stored, nil
}

// columnMap 把设置写成库里 jobs 表的各列。
func columnMap(d model.JobDecl) map[string]any {
	return map[string]any{
		"title": d.Title, "description": d.Description, "cron": d.Cron, "param": d.Param,
		"timeout_sec": d.TimeoutSec, "block_strategy": d.BlockStrategy, "route_strategy": d.RouteStrategy,
		"retry_count": d.RetryCount, "retry_interval_sec": d.RetryIntervalSec,
	}
}

// nextTrigger 算出下一次定时触发的时刻，按应用 app 的时区算。scheduling 为假（停用、代码里已删掉）或者不定时执行时是零值。
func (s *Service) nextTrigger(ctx context.Context, app string, d model.JobDecl, scheduling bool, now model.Time) model.Time {
	if !scheduling || d.Cron == "" {
		return model.Time{}
	}
	next, err := schedule.Next(d.Cron, now.Time, s.location(ctx, app))
	if err != nil {
		return model.Time{}
	}
	return model.FromTime(next)
}

// location 返回应用 app 的定时表达式按哪个时区算（执行器配置里的 timezone，没写是 UTC）。查不出来按 UTC。
func (s *Service) location(ctx context.Context, app string) *time.Location {
	st, err := s.settings.Get(ctx, app)
	if err != nil {
		s.log.Warn("读应用的设置失败，定时按 UTC 算", "app", app, "err", err)
		return time.UTC
	}
	loc, err := st.Location()
	if err != nil {
		return time.UTC
	}
	return loc
}

// refreshTriggers 按应用现在的时区重算它各个任务下一次触发的时刻。应用的时区变了之后调用。
func (s *Service) refreshTriggers(ctx context.Context, app string, now model.Time) error {
	var list []model.Job
	if err := s.db.WithContext(ctx).Where("app = ? AND enabled = ? AND missing = ? AND cron <> ''", app, true, false).Find(&list).Error; err != nil {
		return err
	}
	for i := range list {
		job := &list[i]
		decl, err := job.Effective()
		if err != nil {
			continue // 这一行档案的设置读不出来，调度和页面也用不了它，留给人工处理
		}
		next := s.nextTrigger(ctx, app, decl, true, now)
		if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", job.ID).Update("next_trigger", next).Error; err != nil {
			return err
		}
	}
	return nil
}

// SetEnabled 启用或停用任务。停用时，排着队还没执行的执行作废。
func (s *Service) SetEnabled(ctx context.Context, id uint64, enabled bool) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	now := model.FromTime(s.now())
	cols := map[string]any{"enabled": enabled, "updated": now}
	cols["next_trigger"] = s.nextTrigger(ctx, job.App, model.JobDecl{Cron: job.Cron}, enabled && !job.Missing, now)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error; err != nil {
			return err
		}
		if enabled {
			return nil
		}
		return tx.Model(&model.JobRun{}).
			Where("job_id = ? AND status = ?", id, model.RunQueued).
			Updates(map[string]any{"status": model.RunSkipped, "error": "任务已停用", "finished": now, "lease": 0}).Error
	})
	if err != nil {
		return View{}, err
	}
	return s.Get(ctx, id)
}

// Create 在页面上登记一个任务。应用在线的执行器已经上报了同名任务时，沿用它代码里的设置。
func (s *Service) Create(ctx context.Context, req CreateRequest) (View, error) {
	app, name := strings.TrimSpace(req.App), strings.TrimSpace(req.Name)
	if !model.ValidJobName(app) {
		return View{}, apperr.BadRequest("应用名不合法：" + model.NameRule)
	}
	if !model.ValidJobName(name) {
		return View{}, apperr.BadRequest("任务名不合法：" + model.NameRule)
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("app = ? AND name = ?", app, name).Count(&n).Error; err != nil {
		return View{}, err
	}
	if n > 0 {
		return View{}, apperr.New(409, "这个应用下已经有同名的任务")
	}
	var decl model.JobDecl
	fromCode := false
	if reported, err := s.Reported(ctx, app); err == nil {
		for _, r := range reported {
			if r.Name == name {
				decl, fromCode = r.JobDecl, true
			}
		}
	}
	wanted := model.Effective(decl, req.JobOverrides)
	changed, stored, err := settle(decl, wanted)
	if err != nil {
		return View{}, err
	}
	now := model.FromTime(s.now())
	job := model.Job{
		App: app, Name: name, FromCode: fromCode, Decl: decl.JSON(), Overrides: changed.JSON(),
		Enabled: true, NextTrigger: s.nextTrigger(ctx, app, stored, true, now), Created: now, Updated: now,
	}
	apply(&job, stored)
	if err := s.db.WithContext(ctx).Create(&job).Error; err != nil {
		return View{}, err
	}
	s.log.Info("登记了任务", "app", app, "name", name, "fromCode", fromCode)
	return s.Get(ctx, job.ID)
}

// apply 把填好默认值的设置写进任务的各列。
func apply(job *model.Job, d model.JobDecl) {
	job.Title, job.Description, job.Cron, job.Param = d.Title, d.Description, d.Cron, d.Param
	job.TimeoutSec, job.BlockStrategy, job.RouteStrategy = d.TimeoutSec, d.BlockStrategy, d.RouteStrategy
	job.RetryCount, job.RetryIntervalSec = d.RetryCount, d.RetryIntervalSec
	if job.Title == "" {
		job.Title = job.Name
	}
}

// Delete 删除任务。排着队还没执行的执行作废；正在执行的那一次不打断，跑完照常记下结果。
func (s *Service) Delete(ctx context.Context, id uint64) error {
	job, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	now := model.FromTime(s.now())
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.JobRun{}).
			Where("job_id = ? AND status = ?", id, model.RunQueued).
			Updates(map[string]any{"status": model.RunSkipped, "error": "任务已删除", "finished": now, "lease": 0}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Job{}, id).Error
	})
	if err != nil {
		return err
	}
	s.log.Info("删除了任务", "app", job.App, "name", job.Name)
	return nil
}

// TriggerNow 现在执行一次。param 给了就用它代替任务自己的参数。返回登记下来的那次执行。
func (s *Service) TriggerNow(ctx context.Context, id uint64, operator string, param *string) (*model.JobRun, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !job.Enabled {
		return nil, apperr.BadRequest("任务已停用，不能执行；要执行先启用它")
	}
	if job.Missing {
		return nil, apperr.BadRequest("代码里已经没有这个任务，不能执行；要执行先把代码加回去")
	}
	p := job.Param
	if param != nil {
		p = *param
	}
	var run *model.JobRun
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var killed []*model.JobRun
		var err error
		if run, killed, err = s.trigger(tx, job, model.TriggerManual, operator, p, s.now()); err != nil {
			return err
		}
		s.queueKills(killed) // 事务提交后再通知执行器
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.flushKills(ctx)
	return run, nil
}

// TriggerCron 给到点的任务登记一次定时执行，并把下一次触发的时刻推到 triggerAt 之后。
// 中心停机期间错过的触发不补。返回这次登记下来的执行；任务已经停用、删掉了或者不再定时执行时返回 nil。
func (s *Service) TriggerCron(ctx context.Context, id uint64, triggerAt time.Time) (*model.JobRun, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !job.Enabled || job.Missing || job.Cron == "" {
		return nil, nil
	}
	now := s.now()
	next, err := nextAfter(job.Cron, triggerAt, now, s.location(ctx, job.App))
	if err != nil {
		s.log.Warn("定时表达式解析不了，停止这个任务的定时触发", "app", job.App, "name", job.Name, "cron", job.Cron, "err", err)
	}
	var run *model.JobRun
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var killed []*model.JobRun
		var err error
		if run, killed, err = s.trigger(tx, job, model.TriggerCron, "", job.Param, now); err != nil {
			return err
		}
		s.queueKills(killed) // 事务提交后再通知执行器
		return tx.Model(&model.Job{}).Where("id = ?", id).
			Updates(map[string]any{"next_trigger": model.FromTime(next), "updated": model.FromTime(now)}).Error
	})
	if err != nil {
		return nil, err
	}
	s.flushKills(ctx)
	return run, nil
}

// nextAfter 算 triggerAt 之后的那一次，按应用 app 的时区算。那一次也已经过去了（这一拍晚了，或者中间停过机）就继续往后找，找到 now 之后的第一个。
func nextAfter(cron string, triggerAt, now time.Time, loc *time.Location) (time.Time, error) {
	next, err := schedule.Next(cron, triggerAt, loc)
	if err != nil {
		return time.Time{}, err
	}
	for i := 0; !next.After(now) && i < 10000; i++ {
		if next, err = schedule.Next(cron, next, loc); err != nil {
			return time.Time{}, err
		}
	}
	if !next.After(now) {
		return schedule.Next(cron, now, loc)
	}
	return next, nil
}

// trigger 按阻塞策略登记一次执行，并记下任务的最近触发时刻。
// 第二个返回值是被「顶掉」的、需要通知执行器终止的执行；调用方在事务提交后交给 flushKills。
func (s *Service) trigger(tx *gorm.DB, job *model.Job, trigger, operator, param string, now time.Time) (*model.JobRun, []*model.JobRun, error) {
	at := model.FromTime(now)
	run := &model.JobRun{
		ID: NewRunID(), JobID: job.ID, App: job.App, JobName: job.Name, Trigger: trigger,
		Param: param, TimeoutSec: job.TimeoutSec, Operator: operator, Triggered: at, Status: model.RunQueued,
	}
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	var active []model.JobRun
	err := tx.Where("job_id = ? AND status IN ?", job.ID, []string{model.RunQueued, model.RunRunning}).
		Order("triggered").Limit(50).Find(&active).Error
	if err != nil {
		return nil, nil, err
	}
	var killed []*model.JobRun
	switch {
	case len(active) == 0, block == model.BlockSerial: // 串行：排在后面，等前面的跑完
	case block == model.BlockDiscard:
		run.Status, run.Error, run.Finished = model.RunSkipped, "上一次还没执行完，这一次被丢掉了", at
	case block == model.BlockCover:
		for i := range active {
			if err := tx.Model(&model.JobRun{}).
				Where("id = ? AND status IN ?", active[i].ID, []string{model.RunQueued, model.RunRunning}).
				Updates(map[string]any{"status": model.RunKilled, "error": "被后一次执行顶掉了", "finished": at, "lease": 0}).Error; err != nil {
				return nil, nil, err
			}
			if active[i].Status == model.RunRunning {
				killed = append(killed, &active[i])
			}
		}
	}
	if err := tx.Create(run).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&model.Job{}).Where("id = ?", job.ID).Update("last_trigger", at).Error; err != nil {
		return nil, nil, err
	}
	return run, killed, nil
}

// queueKills 记下要通知执行器终止的执行。
func (s *Service) queueKills(runs []*model.JobRun) {
	for _, run := range runs {
		select {
		case s.kills <- run:
		default:
			s.log.Warn("待通知的终止太多，丢了一个", "runId", run.ID)
		}
	}
}

// flushKills 把被顶掉的执行通知给执行器（终止正在跑的那一次）。通知失败不影响结果，只记日志。
func (s *Service) flushKills(ctx context.Context) {
	for {
		var run *model.JobRun
		select {
		case run = <-s.kills:
		default:
			return
		}
		if s.Killer == nil {
			continue
		}
		if err := s.Killer(ctx, run, "被后一次执行顶掉了"); err != nil {
			s.log.Warn("通知执行器终止执行失败", "runId", run.ID, "address", run.Address, "err", err)
		}
	}
}

// NewRunID 生成一次执行的编号：16 字节随机数，写成 32 位十六进制。
func NewRunID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand 读失败说明系统已经不正常了
	}
	return hex.EncodeToString(b[:])
}

// JobID 把任务编号写成页面上用的十进制字符串（编号太大，JavaScript 的数字存不下）。
func JobID(id uint64) string { return strconv.FormatUint(id, 10) }

// likeEscape 是 LIKE 里用的转义符，写在 escapeLike 转义出来的 % 和 _ 前面。
// 它通过参数传给数据库，不拼进 SQL 文本：反斜杠写进 SQL 文本时 MySQL 把它当成字符串里的转义符，同一条 SQL 在 MySQL 上会报语法错。
const likeEscape = `\`

// escapeLike 让字符串里的 % 和 _ 在 LIKE 里按字面匹配：前面加上 likeEscape，likeEscape 本身写成两个。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, likeEscape, likeEscape+likeEscape)
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", likeEscape+"%"), "_", likeEscape+"_")
}

// sortNames 把名字排好序，返回的结果只和内容有关、和心跳先后无关。
func sortNames(m map[string]model.JobDecl) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

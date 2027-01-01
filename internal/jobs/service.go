// Package jobs 管理任务：执行器上报的任务清单与数据库中任务的对账、控制台对任务的增删改、触发执行。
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
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/schedule"
	"github.com/Lookfukc/job-center/internal/store"
)

// ErrNotFound 表示任务不存在。
var ErrNotFound = apperr.NotFound("任务不存在")

// LiveAfter 是执行器未上报心跳的离线判定时长。SDK 每 30 秒上报一次心跳，此处保留三倍余量。
const LiveAfter = 90 * time.Second

// Service 管理任务。
type Service struct {
	db       *gorm.DB
	log      *slog.Logger
	settings *apps.Service // 各应用的设置：自动注册、时区
	instance string
	now      func() time.Time

	syncMu  sync.Mutex             // 保护 syncing
	syncing map[string]*sync.Mutex // 每个应用一把：本进程内同一时刻只有一个请求对同一应用执行对账

	// Killer 用于通知执行器终止正在执行的执行（「覆盖」阻塞策略使用）；允许不设置。
	Killer func(ctx context.Context, run *model.JobRun, reason string) error
}

// New 创建任务服务。instance 是本中心的实例标识，用于任务清单对账的锁。
func New(db *gorm.DB, log *slog.Logger, settings *apps.Service, instance string) *Service {
	return &Service{db: db, log: log, settings: settings, instance: instance, now: time.Now, syncing: map[string]*sync.Mutex{}}
}

// SetClock 替换获取时间的函数；测试使用。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// View 是控制台中的一行任务：任务信息及最近一次执行的结果。
type View struct {
	ID               string    `json:"id"`
	App              string    `json:"app"`
	Name             string    `json:"name"`
	Title            string    `json:"title"`
	Description      string    `json:"description"`
	Cron             string    `json:"cron"`
	Param            string    `json:"param"`
	TimeoutSec       int       `json:"timeoutSec"`
	BlockStrategy    string    `json:"blockStrategy"`
	RouteStrategy    string    `json:"routeStrategy"`
	RetryCount       int       `json:"retryCount"`
	RetryIntervalSec int       `json:"retryIntervalSec"`
	DepMode          string    `json:"depMode"`    // 上游依赖的触发方式：all（全部上游成功）或 any（任一上游成功）
	Upstream         []DepView `json:"upstream"`   // 上游任务
	Downstream       []DepDown `json:"downstream"` // 下游任务
	Enabled          bool      `json:"enabled"`
	Missing          bool      `json:"missing"`
	FromCode         bool      `json:"fromCode"`
	Changed          []string  `json:"changed,omitempty"` // 在控制台修改过的项；仅在单个任务的详情中返回
	// 代码中声明、尚未生效的上游（missing：应用里还没有这个名字的任务；cycle：连上会成环）。
	// 只对跟随代码的任务返回：在控制台修改过依赖（Changed 含 upstream）的任务不返回。
	Unresolved       []DepIssue `json:"unresolved,omitempty"`
	DeclaredUpstream []string   `json:"declaredUpstream,omitempty"` // 代码中声明的上游；仅在单个任务的详情中返回，非空时才有
	NextTrigger      model.Time `json:"nextTrigger"`
	LastTrigger      model.Time `json:"lastTrigger"`
	LastStatus       string     `json:"lastStatus"` // 最近一次执行的状态；未执行过时为空
	LastFinished     model.Time `json:"lastFinished"`
	Created          model.Time `json:"created"`
	Updated          model.Time `json:"updated"`
}

// Filter 是控制台查询任务的条件。零值表示不限。
type Filter struct {
	App      string
	Apps     []string // 仅查询这些应用；nil 表示不限
	Keyword  string   // 名称或标题包含的关键字
	Enabled  *bool
	Page     int // 从 1 开始
	PageSize int
}

// CreateRequest 是在控制台创建任务的请求：应用、任务名，加上可选的初始设置和上游依赖。
type CreateRequest struct {
	App  string `json:"app" binding:"required"`
	Name string `json:"name" binding:"required"`
	model.JobOverrides
	DepMode  string `json:"depMode"`  // 依赖触发方式，缺省为 all
	Upstream JobIDs `json:"upstream"` // 上游任务
}

// UpdateRequest 是修改任务的请求：给出的设置项改为指定值，未给出的项保持不变。
//
// DepMode 与 Upstream 是上游依赖的配置：给出时按给出的值修改，未给出时保持不变；Upstream 给出空数组表示删除全部上游。
// 代码中声明的任务提交的依赖与代码中的声明不同时，记为「在控制台修改过依赖」，此后不再随代码中的声明变化；
// RevertUpstream 为真时撤销控制台的修改、恢复代码中的声明（此时忽略 DepMode 与 Upstream）。
type UpdateRequest struct {
	model.JobOverrides
	DepMode        *string `json:"depMode,omitempty"`
	Upstream       JobIDs  `json:"upstream,omitempty"`
	RevertUpstream bool    `json:"revertUpstream,omitempty"`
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
	if f.Apps != nil {
		q = q.Where("app IN ?", f.Apps) // 空列表不匹配任何记录（IN (NULL)）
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
	views, err := s.views(ctx, jobs, false)
	return views, total, err
}

// Get 按 ID 获取任务。
func (s *Service) Get(ctx context.Context, id uint64) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	views, err := s.views(ctx, []model.Job{*job}, true)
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

// views 为任务补充控制台显示的内容：最近一次执行的结果、依赖关系；detail 为真时附带在控制台修改过的项（仅单个任务的详情使用，列表不返回）。
func (s *Service) views(ctx context.Context, jobs []model.Job, detail bool) ([]View, error) {
	if len(jobs) == 0 {
		return []View{}, nil
	}
	ids := make([]uint64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	// 每个任务最近创建的一条执行记录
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
		}
		if detail {
			if _, overrides, err := j.ParseSettings(); err == nil {
				v.Changed = overrides.Changed()
			}
		}
		if r, ok := last[j.ID]; ok {
			v.LastStatus, v.LastFinished = r.Status, r.Finished
		}
		v.DepMode = depModeOf(&j)
		views = append(views, v)
	}
	if err := s.attachDeps(ctx, jobs, views, detail); err != nil {
		return nil, err
	}
	return views, nil
}

// depModeOf 返回任务生效的依赖触发方式；没有上游时为 all。
func depModeOf(j *model.Job) string {
	if j.DepMode == model.DepAny {
		return model.DepAny
	}
	return model.DepAll
}

// Update 修改任务设置和上游依赖。req 中给出的项改为指定值，未给出的项保持不变。
//
// 提交的值即任务实际生效的值：与代码中声明相同的项不视为「在控制台修改过」，之后代码中的值变化时随之变化。
// 上游任务和触发方式各自独立：只改了一项，另一项仍随代码中的声明变化。req.RevertUpstream 为真时，两项都恢复为代码中的声明。
func (s *Service) Update(ctx context.Context, id uint64, req UpdateRequest) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if req.RevertUpstream && !job.FromCode {
		return View{}, apperr.BadRequest("控制台创建的任务没有代码中的依赖，无法恢复；请直接修改")
	}
	now := model.FromTime(s.now())
	depsChanged := req.DepMode != nil || req.Upstream != nil || req.RevertUpstream
	err = store.RetryContention(ctx, func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 修改依赖配置：先按编号顺序锁定该应用的全部任务行，再更新本任务（原因见 lockAppJobs）；只改设置时只锁定本任务行
			if depsChanged {
				if _, err := lockAppJobs(tx, job.App); err != nil {
					return err
				}
			}
			// 锁定后重新读取：在控制台修改过哪些项、依赖配置是什么，以此刻库中的记录为准，并发修改时后提交的不会抹掉先提交的
			var fresh model.Job
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Find(&fresh).Error; err != nil {
				return err
			}
			if fresh.ID == 0 {
				return ErrNotFound
			}
			cur := &fresh
			decl, overrides, err := cur.ParseSettings()
			if err != nil {
				return err
			}
			wanted := model.Effective(decl, overrides)         // 当前生效的设置
			wanted = model.Effective(wanted, req.JobOverrides) // 叠加本次修改
			changed, stored, err := settle(decl, wanted)
			if err != nil {
				return err
			}
			// 依赖是否在控制台修改过不随设置的修改而变：沿用此刻库中的标记，下面提交了依赖时再更新
			changed.Upstream, changed.DepMode = overrides.Upstream, overrides.DepMode
			cols := columnMap(stored)
			cols["overrides"], cols["updated"] = changed.JSON(), now
			if stored.Cron != cur.Cron {
				cols["next_trigger"] = s.nextTrigger(ctx, cur.App, stored, cur.Enabled && !cur.Missing, now)
			}
			if req.RevertUpstream {
				changed.Upstream, changed.DepMode = false, false
				cols["overrides"] = changed.JSON()
				if err := tx.Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error; err != nil {
					return err
				}
				return s.revertDeps(tx, cur, decl, model.JobOverrides{}, now)
			}
			if err := s.saveDeps(tx, cur, DependencySettings{Mode: req.DepMode, Upstream: req.Upstream}, now); err != nil {
				return err
			}
			if cur.FromCode && (req.DepMode != nil || req.Upstream != nil) {
				if err := markDeps(tx, cur, decl, &changed, req.Upstream != nil, req.DepMode != nil); err != nil {
					return err
				}
				cols["overrides"] = changed.JSON()
			}
			return tx.Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error
		})
	})
	if err != nil {
		return View{}, err
	}
	if depsChanged {
		s.refreshDeclarations(ctx, job.App)
	}
	return s.Get(ctx, id)
}

// Revert 撤销在控制台修改过的全部设置和上游依赖，任务恢复为代码中声明的值（代码中未声明的项使用默认值）。
// 只对代码中声明的任务有效：控制台创建的任务没有代码中的设置可恢复。
func (s *Service) Revert(ctx context.Context, id uint64) (View, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if !job.FromCode {
		return View{}, apperr.BadRequest("控制台创建的任务没有代码中的设置，无法恢复；请直接修改设置")
	}
	now := model.FromTime(s.now())
	err = store.RetryContention(ctx, func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := lockAppJobs(tx, job.App); err != nil {
				return err
			}
			// 锁定后重新读取：以此刻库中的代码声明为准，并发修改时后提交的不会抹掉先提交的
			var fresh model.Job
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Find(&fresh).Error; err != nil {
				return err
			}
			if fresh.ID == 0 {
				return ErrNotFound
			}
			if !fresh.FromCode {
				return apperr.BadRequest("控制台创建的任务没有代码中的设置，无法恢复；请直接修改设置")
			}
			decl, err := model.ParseDecl(fresh.Decl)
			if err != nil {
				return err
			}
			stored := decl.WithDefaults()
			cols := columnMap(stored)
			cols["overrides"], cols["updated"] = model.JobOverrides{}.JSON(), now
			if stored.Cron != fresh.Cron {
				cols["next_trigger"] = s.nextTrigger(ctx, job.App, stored, fresh.Enabled && !fresh.Missing, now)
			}
			if err := tx.Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error; err != nil {
				return err
			}
			fresh.Overrides = model.JobOverrides{}.JSON()
			return s.revertDeps(tx, &fresh, decl, model.JobOverrides{}, now)
		})
	})
	if err != nil {
		return View{}, err
	}
	s.log.Info("任务已恢复代码中的设置", "app", job.App, "name", job.Name)
	s.refreshDeclarations(ctx, job.App)
	return s.Get(ctx, id)
}

// settle 校验设置是否合法，并计算要存入库的两项：在控制台修改过的项，以及填充默认值后的实际设置。
func settle(decl, wanted model.JobDecl) (model.JobOverrides, model.JobDecl, error) {
	// 控制台选择默认值的策略按「未指定」保存：代码中改为其它策略时该设置随之变化。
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

// columnMap 将设置映射为库中 jobs 表的各列。
func columnMap(d model.JobDecl) map[string]any {
	return map[string]any{
		"title": d.Title, "description": d.Description, "cron": d.Cron, "param": d.Param,
		"timeout_sec": d.TimeoutSec, "block_strategy": d.BlockStrategy, "route_strategy": d.RouteStrategy,
		"retry_count": d.RetryCount, "retry_interval_sec": d.RetryIntervalSec,
	}
}

// nextTrigger 按应用 app 的时区计算下一次定时触发的时刻。scheduling 为假（已停用、代码中已删除）或不定时执行时返回零值。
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

// location 返回应用 app 的定时表达式所用的时区（执行器配置中的 timezone，未设置时为 UTC）；查询失败时按 UTC。
func (s *Service) location(ctx context.Context, app string) *time.Location {
	st, err := s.settings.Get(ctx, app)
	if err != nil {
		s.log.Warn("读取应用设置失败，定时表达式按 UTC 计算", "app", app, "err", err)
		return time.UTC
	}
	loc, err := st.Location()
	if err != nil {
		return time.UTC
	}
	return loc
}

// refreshTriggers 按应用当前时区重新计算其各任务下一次触发的时刻；应用时区变更后调用。
func (s *Service) refreshTriggers(ctx context.Context, app string, now model.Time) error {
	var list []model.Job
	if err := s.db.WithContext(ctx).Where("app = ? AND enabled = ? AND missing = ? AND cron <> ''", app, true, false).Find(&list).Error; err != nil {
		return err
	}
	for i := range list {
		job := &list[i]
		decl, err := job.Effective()
		if err != nil {
			continue // 该记录的设置无法解析，调度和控制台均无法使用，需人工处理
		}
		next := s.nextTrigger(ctx, app, decl, true, now)
		if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", job.ID).Update("next_trigger", next).Error; err != nil {
			return err
		}
	}
	return nil
}

// SetEnabled 启用或停用任务。停用时，排队中尚未执行的执行记录作废。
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

// Create 在控制台创建任务。应用在线的执行器已上报同名任务时，沿用其代码中的设置。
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
		return View{}, apperr.New(409, "应用下已存在同名任务")
	}
	var decl model.JobDecl
	fromCode := false
	if reported, err := s.Reported(ctx, app); err != nil {
		return View{}, err
	} else {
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
	mode, err := normalizeDepMode(req.DepMode)
	if err != nil {
		return View{}, err
	}
	now := model.FromTime(s.now())
	var id uint64
	err = store.RetryContention(ctx, func() error {
		job := model.Job{
			App: app, Name: name, FromCode: fromCode, Decl: decl.JSON(), Overrides: changed.JSON(),
			Enabled: true, NextTrigger: s.nextTrigger(ctx, app, stored, true, now), Created: now, Updated: now,
			DepMode: mode,
		}
		apply(&job, stored)
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 与修改依赖配置、处理依赖的顺序一致：先按编号顺序锁定该应用的全部任务行，再写任务和依赖关系（原因见 lockAppJobs）
			if _, err := lockAppJobs(tx, app); err != nil {
				return err
			}
			// 同一应用里此时可能已有同名任务（并发创建，或刚才的心跳自动注册了它）
			var n int64
			if err := tx.Model(&model.Job{}).Where("app = ? AND name = ?", app, name).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return apperr.New(409, "应用下已存在同名任务")
			}
			if err := tx.Create(&job).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return apperr.New(409, "应用下已存在同名任务")
				}
				return err
			}
			if err := s.saveDeps(tx, &job, DependencySettings{Upstream: req.Upstream}, now); err != nil {
				return err
			}
			if !fromCode {
				return nil
			}
			// 没有提交上游任务（upstream 未给出或为 null）时按代码中的声明连上：由事务后的同步完成。
			// 提交了依赖（upstream 给出了数组，或提交了触发方式）且与代码中的声明不同时，记为在控制台修改过；
			// 给出空数组算提交了依赖，与声明不同。
			if req.Upstream == nil && req.DepMode == "" {
				return nil
			}
			if err := markDeps(tx, &job, decl, &changed, req.Upstream != nil, req.DepMode != ""); err != nil {
				return err
			}
			if job.Overrides != changed.JSON() {
				return tx.Model(&model.Job{}).Where("id = ?", job.ID).Update("overrides", changed.JSON()).Error
			}
			return nil
		})
		id = job.ID
		return err
	})
	if err != nil {
		return View{}, err
	}
	s.log.Info("已创建任务", "app", app, "name", name, "fromCode", fromCode)
	// 新注册的任务可能是其他任务在代码中声明的上游：把等待它的依赖连上。任务已经创建成功，这一步出错不影响结果。
	s.refreshDeclarations(ctx, app)
	return s.Get(ctx, id)
}

// apply 将填充默认值后的设置写入任务的各列。
func apply(job *model.Job, d model.JobDecl) {
	job.Title, job.Description, job.Cron, job.Param = d.Title, d.Description, d.Cron, d.Param
	job.TimeoutSec, job.BlockStrategy, job.RouteStrategy = d.TimeoutSec, d.BlockStrategy, d.RouteStrategy
	job.RetryCount, job.RetryIntervalSec = d.RetryCount, d.RetryIntervalSec
	if job.Title == "" {
		job.Title = job.Name
	}
}

// Delete 删除任务。排队中尚未执行的执行记录作废；正在执行的执行不打断，结束后照常记录结果。
// 与该任务相连的上游依赖关系一并删除。
func (s *Service) Delete(ctx context.Context, id uint64) error {
	job, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	now := model.FromTime(s.now())
	err = store.RetryContention(ctx, func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 先按编号顺序锁定该应用的全部任务行，再改执行记录和依赖关系：和修改依赖配置、处理依赖的顺序一致，不会互相等待（原因见 lockAppJobs）
			if _, err := lockAppJobs(tx, job.App); err != nil {
				return err
			}
			if err := tx.Model(&model.JobRun{}).
				Where("job_id = ? AND status = ?", id, model.RunQueued).
				Updates(map[string]any{"status": model.RunSkipped, "error": "任务已删除", "finished": now, "lease": 0}).Error; err != nil {
				return err
			}
			if err := tx.Where("upstream_id = ? OR downstream_id = ?", id, id).Delete(&model.JobDependency{}).Error; err != nil {
				return err
			}
			return tx.Delete(&model.Job{}, id).Error
		})
	})
	if err != nil {
		return err
	}
	s.log.Info("已删除任务", "app", job.App, "name", job.Name)
	// 删掉的依赖关系可能挡着代码中声明的依赖：重新按声明同步。任务已经删除成功，这一步出错不影响结果。
	s.refreshDeclarations(ctx, job.App)
	return nil
}

// TriggerNow 立即触发一次执行。param 非空时替代任务自身的参数；withDeps 为真时，本次执行成功后照常处理它的下游依赖
// （定时触发的执行总是处理下游，手动执行默认不处理）。返回创建的执行记录。
func (s *Service) TriggerNow(ctx context.Context, id uint64, operator string, param *string, withDeps bool) (*model.JobRun, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !job.Enabled {
		return nil, apperr.BadRequest("任务已停用，请先启用")
	}
	if job.Missing {
		return nil, apperr.BadRequest("代码中已删除该任务，无法执行；请先在代码中恢复")
	}
	p := job.Param
	if param != nil {
		p = *param
	}
	var run *model.JobRun
	var killed []*model.JobRun
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if run, killed, err = s.trigger(tx, job, model.TriggerManual, operator, p, s.now(), triggerOptions{propagate: withDeps}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.notifyKills(killed)
	return run, nil
}

// misfireGrace 是到点触发允许迟到的时长。调度中心或它所在的机器停了一阵（重启、升级、电脑睡眠），
// 停机期间到点的任务在恢复后补跑一次；停得比这更久的不再补跑，直接等下一次。
const misfireGrace = 10 * time.Minute

// TriggerCron 为到点的任务创建一次定时执行，并将下一次触发时刻推进到 triggerAt 之后。
// 返回创建的执行记录；任务已停用、已删除或不再定时执行时返回 nil。
//
// 迟到不超过 misfireGrace 的照常执行，所以中心短暂重启后会补跑一次，停机期间错过的多次触发也只补这一次；
// 迟到更久的只推进下一次触发时刻，不创建执行记录。
//
// 同一次到点只创建一次执行记录：先推进任务上的 next_trigger，推进成功后才创建。主实例的锁按各机器本地时钟判断过期，
// 两台机器时钟偏差较大时，短时间内可能两个中心都是主实例：后到的一个读到的是先到的推进之后的任务，
// 推进时库里的 next_trigger 已不是这次到点的时刻，推进不到，因此不创建执行记录。
func (s *Service) TriggerCron(ctx context.Context, id uint64, triggerAt time.Time) (*model.JobRun, error) {
	job, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.cronOnce(ctx, job, triggerAt)
}

// errTriggered 表示读到的任务已在别处为本次触发创建过执行记录，next_trigger 无法推进。
var errTriggered = errors.New("本次触发已创建执行记录")

// cronOnce 是 TriggerCron 的实现，job 是刚读取的任务。库里任务的 next_trigger 已不是 triggerAt（这次到点已在别处触发过）时不创建执行记录。
func (s *Service) cronOnce(ctx context.Context, job *model.Job, triggerAt time.Time) (*model.JobRun, error) {
	if !job.Enabled || job.Missing || job.Cron == "" {
		return nil, nil
	}
	now := s.now()
	loc := s.location(ctx, job.App)
	next, err := nextAfter(job.Cron, triggerAt, now, loc)
	if err != nil {
		s.log.Warn("定时表达式无法解析，已停止该任务的定时触发", "app", job.App, "name", job.Name, "cron", job.Cron, "err", err)
	}
	// advance 把任务上的 next_trigger 从 triggerAt 推进到 next；库里的值已经不是 triggerAt（别处已为这次到点触发过）时返回 false。
	advance := func(tx *gorm.DB) (bool, error) {
		res := tx.Model(&model.Job{}).Where("id = ? AND next_trigger = ?", job.ID, model.FromTime(triggerAt)).
			Updates(map[string]any{"next_trigger": model.FromTime(next), "updated": model.FromTime(now)})
		return res.RowsAffected == 1, res.Error
	}
	if late := now.Sub(triggerAt); late > misfireGrace {
		done, err := advance(s.db.WithContext(ctx))
		if err != nil || !done {
			return nil, err
		}
		s.log.Info("到点时调度中心没有在运行，这次不补跑", "app", job.App, "name", job.Name,
			"scheduled", triggerAt.In(loc).Format("2006-01-02 15:04:05"), "late", late.Round(time.Second),
			"next", next.In(loc).Format("2006-01-02 15:04:05"))
		return nil, nil
	}
	var run *model.JobRun
	var killed []*model.JobRun
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		done, err := advance(tx)
		if err != nil {
			return err
		}
		if !done {
			return errTriggered
		}
		if run, killed, err = s.trigger(tx, job, model.TriggerCron, "", job.Param, now, triggerOptions{propagate: true}); err != nil {
			return err
		}
		return nil
	})
	if errors.Is(err, errTriggered) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.notifyKills(killed)
	return run, nil
}

// nextAfter 按 loc 时区计算 triggerAt 之后的一次触发时刻。若该时刻也已过去（本拍延迟或中途停机），继续向后查找，
// 直到找到 now 之后的第一次触发。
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

// triggerOptions 是创建执行记录时的依赖属性。
type triggerOptions struct {
	propagate bool   // 本次执行结束后是否处理它的下游依赖
	depRunID  string // 依赖触发时，触发本次执行的上游执行
}

// trigger 按阻塞策略创建一次执行，并记录任务的最近触发时刻。
// 第二个返回值是被「覆盖」、需要通知执行器终止的执行；调用方在事务提交后再通知。
// 阻塞策略为「合并」且已有一条排队中的执行时，不新建执行记录，返回该排队中的执行（其 Merged 为真）。
//
// 进入后先锁定任务行：同一任务的创建执行记录和下发认领均先获取该锁再操作执行记录，加锁顺序一致，
// 并发时依次执行，不会互相等待形成死锁。处理下游依赖时先锁定已结束的那次执行、再锁定下游任务行，
// 两种锁涉及的是不同任务的执行，不构成环路。
func (s *Service) trigger(tx *gorm.DB, job *model.Job, trigger, operator, param string, now time.Time, opt triggerOptions) (*model.JobRun, []*model.JobRun, error) {
	at := model.FromTime(now)
	var locked model.Job
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", job.ID).Limit(1).Find(&locked).Error; err != nil {
		return nil, nil, err
	}
	run := &model.JobRun{
		ID: NewRunID(), JobID: job.ID, App: job.App, JobName: job.Name, Trigger: trigger,
		Param: param, TimeoutSec: job.TimeoutSec, Operator: operator, Triggered: at, Status: model.RunQueued,
		DepRunID: opt.depRunID, Propagate: opt.propagate,
	}
	block := job.BlockStrategy
	if block == "" {
		block = model.DefaultBlockStrategy
	}
	active, err := activeRuns(tx, job.ID)
	if err != nil {
		return nil, nil, err
	}
	var killed []*model.JobRun
	switch {
	case len(active) == 0, block == model.BlockSerial: // 排队：本次执行排在后面，等待前一次执行结束
	case block == model.BlockDiscard:
		run.Status, run.Error, run.Finished = model.RunSkipped, "上一次执行尚未结束，本次触发已丢弃", at
	case block == model.BlockCover:
		for i := range active {
			if err := tx.Model(&model.JobRun{}).
				Where("id = ? AND status IN ?", active[i].ID, []string{model.RunQueued, model.RunRunning}).
				Updates(map[string]any{"status": model.RunKilled, "error": "被后一次执行覆盖", "finished": at, "lease": 0}).Error; err != nil {
				return nil, nil, err
			}
			if active[i].Status == model.RunRunning {
				killed = append(killed, &active[i])
			}
		}
	case block == model.BlockMerge:
		// 合并：已有一条排队中的执行时并入该执行，触发时刻、参数、操作人改为本次的值；仅有正在执行的执行时，新建一条排队中的执行记录
		if i := waiting(active); i >= 0 {
			// 修改前先锁定这条排队中的执行：在判断其是否仍在排队与修改之间，它不会被下发；
			// 也不根据「更新了几行」判断：新值与旧值相同时，MySQL 返回 0 行
			var current model.JobRun
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ?", active[i].ID, model.RunQueued).
				Limit(1).Find(&current).Error; err != nil {
				return nil, nil, err
			}
			if current.ID != "" {
				// 本次触发需要处理下游依赖时，排队中的那一次也照此处理：它此时代表两次触发
				cols := map[string]any{"triggered": at, "param": param, "operator": operator, "timeout_sec": job.TimeoutSec}
				if opt.propagate {
					cols["propagate"] = true
				}
				if opt.depRunID != "" {
					cols["dep_run_id"] = opt.depRunID
				}
				if err := tx.Model(&model.JobRun{}).Where("id = ?", current.ID).Updates(cols).Error; err != nil {
					return nil, nil, err
				}
				current.Triggered, current.Param, current.Operator, current.TimeoutSec, current.Merged = at, param, operator, job.TimeoutSec, true
				current.Propagate, current.DepRunID = current.Propagate || opt.propagate, opt.depRunID
				if err := tx.Model(&model.Job{}).Where("id = ?", job.ID).Update("last_trigger", at).Error; err != nil {
					return nil, nil, err
				}
				s.log.Info("本次触发已并入排队中的执行", "app", job.App, "name", job.Name, "runId", current.ID, "trigger", trigger)
				return &current, nil, nil
			}
			// 未锁定到记录：该执行刚好被下发，按新的一次触发创建执行记录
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

// activeRuns 获取任务 jobID 当前排队中和正在执行的执行，先触发的在前。「覆盖」要终止全部，「合并」要找到排队中的那一条。
// 用一条语句读取，结果是一致的快照；分片广播的任务一次有几十片在执行，因此不分页。超过 5 万条时只取前 5 万条。
func activeRuns(tx *gorm.DB, jobID uint64) ([]model.JobRun, error) {
	var active []model.JobRun
	err := tx.Where("job_id = ? AND status IN ?", jobID, []string{model.RunQueued, model.RunRunning}).
		Order("triggered, id").Limit(50000).Find(&active).Error
	return active, err
}

// waiting 返回 active 中最前面一条排队中执行的下标。重试不计入（重试是上一次执行的收尾，不与其他触发合并），
// 分片广播展开的分片也不计入（它们各自独立执行）；不存在时返回 -1。
func waiting(active []model.JobRun) int {
	for i := range active {
		if active[i].Status == model.RunQueued && active[i].Trigger != model.TriggerRetry && active[i].ShardTotal == 0 {
			return i
		}
	}
	return -1
}

// killTimeout 是通知执行器终止执行的最长等待时间。
const killTimeout = 5 * time.Second

// notifyKills 将被覆盖的执行通知执行器终止，仅在事务提交后调用。
// 每条通知单独发送且不等待结果：执行器不可达时每次都要等到超时，几十片同时被覆盖时不应让触发方等待过久。
// 通知失败不影响结果（库中状态已改为终止），仅记录日志。
func (s *Service) notifyKills(killed []*model.JobRun) {
	if s.Killer == nil {
		return
	}
	for _, run := range killed {
		go func(run *model.JobRun) {
			ctx, cancel := context.WithTimeout(context.Background(), killTimeout)
			defer cancel()
			if err := s.Killer(ctx, run, "被后一次执行覆盖"); err != nil {
				s.log.Warn("通知执行器终止执行失败", "runId", run.ID, "address", run.Address, "err", err)
			}
		}(run)
	}
}

// NewRunID 生成一次执行的编号：16 字节随机数，编码为 32 位十六进制。
func NewRunID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand 读取失败表明系统异常
	}
	return hex.EncodeToString(b[:])
}

// JobID 将任务编号转换为控制台使用的十进制字符串（编号超出 JavaScript 数字类型的表示范围）。
func JobID(id uint64) string { return strconv.FormatUint(id, 10) }

// likeEscape 是 LIKE 使用的转义符，写在 escapeLike 转义后的 % 和 _ 之前。
// 它通过参数传给数据库，不拼入 SQL 文本：反斜杠写入 SQL 文本时 MySQL 将其视为字符串内的转义符，
// 同一条 SQL 在 MySQL 上会返回语法错误。
const likeEscape = `\`

// escapeLike 使字符串中的 % 和 _ 在 LIKE 中按字面匹配：在其前面加上 likeEscape，likeEscape 本身重复一次。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, likeEscape, likeEscape+likeEscape)
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", likeEscape+"%"), "_", likeEscape+"_")
}

// sortNames 将名称排序，使结果只与内容有关，与心跳先后无关。
func sortNames(m map[string]model.JobDecl) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

package jobs

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/schedule"
	"github.com/Lookfukc/job-center/internal/store"
)

// ErrNoInstance：应用没有在线的执行器。
var ErrNoInstance = apperr.Conflict("应用没有在线的执行器")

// HeartbeatRequest 是执行器上报心跳时附带的数据。
type HeartbeatRequest struct {
	App      string          `json:"app" binding:"required"`
	Address  string          `json:"address" binding:"required"` // 执行器监听的地址，host:port
	Name     string          `json:"name,omitempty"`             // 实例名称，仅用于显示
	Version  string          `json:"version,omitempty"`
	Jobs     []model.JobSpec `json:"jobs"`
	Settings *apps.Settings  `json:"settings,omitempty"` // 应用设置（自动注册、时区、保留天数），来自业务程序的配置；未携带时保持数据库中的现有值
}

// Heartbeat 更新执行器实例的最近心跳时间，保存其携带的应用设置，并将其上报的任务清单与数据库中的任务对账。
//
// 清单对账按应用加锁：同一应用的多个实例同时上报心跳时，仅一个请求执行对账，其余请求只更新各自的实例记录。
func (s *Service) Heartbeat(ctx context.Context, req HeartbeatRequest) error {
	app, address := strings.TrimSpace(req.App), strings.TrimSpace(req.Address)
	if !model.ValidJobName(app) {
		return apperr.BadRequest("应用名不合法：%s", model.NameRule)
	}
	if !executor.ValidAddress(address) {
		return apperr.BadRequest("address 不合法：须为 host:port，即执行器监听且中心可访问的地址")
	}
	specs, err := cleanSpecs(req.Jobs)
	if err != nil {
		return err
	}
	now := s.now()
	raw, _ := json.Marshal(specs)
	at := model.FromTime(now)

	if req.Settings != nil {
		v := req.Settings.WithDefaults()
		if err := v.Validate(); err != nil {
			return apperr.BadRequest("settings 不合法：%s", err)
		}
		before, changed, err := s.settings.Save(ctx, app, v, at)
		if err != nil {
			return err
		}
		if changed {
			s.log.Info("已保存应用设置", "app", app, "autoCreate", v.AutoCreate, "timezone", timezoneName(v.Timezone), "retentionDays", v.RetentionDays)
		}
		// 时区变更后，该应用各任务的下一次触发时刻按新时区重新计算
		if changed && before.Timezone != v.Timezone {
			if err := s.refreshTriggers(ctx, app, at); err != nil {
				return err
			}
		}
	}

	// 实例记录的写入：记录存在则更新，不存在则创建，由一条语句完成。
	// 同一份心跳的另一次请求（上一次超时后执行器重发）或另一个中心实例可能同时处理，并发冲突由该语句自行解决。
	// 不采用「先更新、更新不到再创建」：MySQL 上更新不到记录的语句会给这段索引加间隙锁，
	// 几十个实例同时首次上报心跳时会互相等待并形成死锁。
	err = store.RetryContention(ctx, func() error {
		return s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "app"}, {Name: "address"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "version", "jobs", "last_beat"}),
		}).Create(&model.Instance{
			App: app, Address: address, Name: req.Name, Version: req.Version, Jobs: string(raw),
			Registered: at, LastBeat: at,
		}).Error
	})
	if err != nil {
		return err
	}

	// 本进程内已有其他请求在对该应用执行对账时，当前请求只更新自己的实例记录。
	// 数据库中的锁按中心实例区分，无法阻止同一进程内同时到达的多个请求。
	if !s.beginSync(app) {
		return nil
	}
	defer s.endSync(app)

	lock := "jobs-sync:" + app
	held, err := store.TryLock(ctx, s.db, lock, s.instance, 30*time.Second)
	if err != nil {
		return err
	}
	if !held {
		return nil // 同应用的其他实例正在对账，任务清单差异不大，等待下一次心跳
	}
	defer func() { _ = store.ReleaseLock(context.Background(), s.db, lock, s.instance) }()
	return s.syncApp(ctx, app, now)
}

// cleanSpecs 校验上报的任务清单：任务名须合法且不重复，设置须合法（定时表达式可解析），并按任务名排序。
func cleanSpecs(specs []model.JobSpec) ([]model.JobSpec, error) {
	out := make([]model.JobSpec, 0, len(specs))
	seen := map[string]bool{}
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if !model.ValidJobName(name) {
			return nil, apperr.BadRequest("上报的任务清单含不合法的任务名：%s", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if err := spec.JobDecl.Validate(); err != nil {
			return nil, apperr.BadRequest("任务 %s 的设置不合法：%s", name, err)
		}
		if !schedule.Valid(spec.Cron) {
			_, err := schedule.Parse(spec.Cron)
			return nil, apperr.BadRequest("任务 %s 的定时表达式不合法：%s", name, err)
		}
		spec.Name = name
		if slices.Contains(spec.Upstream, name) {
			return nil, apperr.BadRequest("任务 %s 的上游不能是它自己", name)
		}
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// beginSync 尝试获取应用在进程内的对账锁：获取成功返回 true，使用完毕后调用 endSync；本进程内已有请求持有时返回 false。
func (s *Service) beginSync(app string) bool {
	s.syncMu.Lock()
	mu, ok := s.syncing[app]
	if !ok {
		mu = &sync.Mutex{}
		s.syncing[app] = mu
	}
	s.syncMu.Unlock()
	return mu.TryLock()
}

// endSync 释放进程内的对账锁。
func (s *Service) endSync(app string) {
	s.syncMu.Lock()
	s.syncing[app].Unlock()
	s.syncMu.Unlock()
}

// syncApp 合并应用 app 在线实例上报的任务清单，并与数据库中的任务对账：
// 代码中新增的任务自动注册（应用启用自动注册时）、代码中修改的设置同步到任务记录、代码中删除的任务标记为 Missing，
// 跟随代码的任务的上游依赖按代码中的声明更新。
func (s *Service) syncApp(ctx context.Context, app string, now time.Time) error {
	union, err := s.reportedDecls(ctx, app, now)
	if err != nil || len(union) == 0 {
		return err
	}
	st, err := s.settings.Get(ctx, app)
	if err != nil {
		return err
	}
	var existing []model.Job
	if err := s.db.WithContext(ctx).Where("app = ?", app).Find(&existing).Error; err != nil {
		return err
	}
	names := sortNames(union)
	registered := make(map[string]bool, len(existing))
	for _, job := range existing {
		registered[job.Name] = true
	}
	since := model.FromTime(now)
	// 先把代码中新增的任务注册完，再逐个同步：同一份清单里排在后面的任务此时已存在，才能作为前面任务声明的上游
	if st.AutoCreate {
		for _, name := range names {
			if registered[name] {
				continue
			}
			decl := union[name]
			stored := decl.WithDefaults()
			created := model.Job{
				App: app, Name: name, FromCode: true, Decl: decl.JSON(), Overrides: "{}",
				Enabled: true, NextTrigger: s.nextTrigger(ctx, app, stored, true, since), Created: since, Updated: since,
			}
			apply(&created, stored)
			if err := s.db.WithContext(ctx).Create(&created).Error; err != nil {
				return err
			}
			existing = append(existing, created)
			s.log.Info("自动注册", "app", app, "name", name)
		}
	} else {
		// 未启用自动注册：等待用户在控制台注册，只同步已有的任务
		known := names[:0]
		for _, name := range names {
			if registered[name] {
				known = append(known, name)
			}
		}
		names = known
	}
	byName := make(map[string]*model.Job, len(existing))
	for i := range existing {
		byName[existing[i].Name] = &existing[i]
	}
	for _, name := range names {
		if err := s.syncOne(ctx, byName[name].ID, union[name], since); err != nil {
			return err
		}
	}
	// 跟随代码的任务的上游依赖按代码中的声明更新。只同步本次上报的任务：其余任务随后会标记为「代码中已删除」，不再为它们连新的依赖。
	reported := make(map[uint64]bool, len(names))
	for _, name := range names {
		reported[byName[name].ID] = true
	}
	if err := s.syncDeclaredJobs(ctx, app, since, reported); err != nil {
		return err
	}
	for _, job := range existing {
		if _, ok := union[job.Name]; ok || !job.FromCode || job.Missing {
			continue
		}
		// 代码中声明过、在线实例均不再上报的任务，多为代码中已删除：停止定时触发，等待用户删除任务记录。
		if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", job.ID).
			Updates(map[string]any{"missing": true, "next_trigger": 0, "updated": since}).Error; err != nil {
			return err
		}
		s.log.Info("在线执行器均不再上报该任务，已停止定时触发", "app", app, "name", job.Name)
	}
	return nil
}

// syncOne 将代码中当前的声明同步到已有任务：控制台修改过的项保持不变，未修改的项随代码变化。
// 上游依赖不在这里改，由 syncDeclaredJobs 统一按代码中的声明计算。
func (s *Service) syncOne(ctx context.Context, id uint64, decl model.JobDecl, since model.Time) error {
	return store.RetryContention(ctx, func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 对账用的是心跳开始时的快照：锁定任务行后重新读取，期间在控制台做过的修改不会被覆盖
			var job model.Job
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Find(&job).Error; err != nil {
				return err
			}
			if job.ID == 0 {
				return nil // 任务已被删除
			}
			_, overrides, err := job.ParseSettings()
			if err != nil {
				return err
			}
			stored := model.Effective(decl, overrides).WithDefaults()
			if job.Missing || !job.FromCode || job.Decl != decl.JSON() || stored.Cron != job.Cron ||
				stored.BlockStrategy != job.BlockStrategy || stored.RouteStrategy != job.RouteStrategy ||
				stored.TimeoutSec != job.TimeoutSec || stored.RetryCount != job.RetryCount || stored.RetryIntervalSec != job.RetryIntervalSec ||
				stored.Title != job.Title || stored.Description != job.Description || stored.Param != job.Param {
				cols := columnMap(stored)
				cols["decl"], cols["from_code"], cols["missing"], cols["updated"] = decl.JSON(), true, false, since
				if stored.Cron != job.Cron || job.Missing {
					cols["next_trigger"] = s.nextTrigger(ctx, job.App, stored, job.Enabled, since)
				}
				if !job.FromCode {
					// 控制台创建的任务第一次被执行器上报：已有的依赖配置视为在控制台做的修改
					if err := adoptDeps(tx, &job, decl, &overrides); err != nil {
						return err
					}
					cols["overrides"] = overrides.JSON()
				}
				return tx.Model(&model.Job{}).Where("id = ?", id).Updates(cols).Error
			}
			return nil
		})
	})
}

// Live 返回应用 app 当前在线的实例，按地址排序。
func (s *Service) Live(ctx context.Context, app string, now time.Time) ([]model.Instance, error) {
	var list []model.Instance
	err := s.db.WithContext(ctx).
		Where("app = ? AND last_beat >= ?", app, model.FromTime(now.Add(-LiveAfter))).
		Order("address").Find(&list).Error
	return list, err
}

// reportedDecls 将应用 app 各在线实例上报的任务清单合并为一份：任务名 → 设置。
//
// 同一任务在多份清单中声明不一致时（发布过程中），以按地址排序靠后的清单为准：结果只与当前在线的实例有关，与心跳先后无关。
func (s *Service) reportedDecls(ctx context.Context, app string, now time.Time) (map[string]model.JobDecl, error) {
	live, err := s.Live(ctx, app, now)
	if err != nil {
		return nil, err
	}
	union := map[string]model.JobDecl{}
	for _, inst := range live {
		var specs []model.JobSpec
		if err := json.Unmarshal([]byte(inst.Jobs), &specs); err != nil {
			s.log.Warn("执行器上报的任务清单无法解析", "app", app, "address", inst.Address, "err", err)
			continue
		}
		for _, spec := range specs {
			union[spec.Name] = spec.JobDecl
		}
	}
	return union, nil
}

// InstanceView 是控制台中的一个执行器实例。
type InstanceView struct {
	App        string     `json:"app"`
	Address    string     `json:"address"`
	Name       string     `json:"name"`
	Version    string     `json:"version"`
	Jobs       int        `json:"jobs"` // 上报的任务数
	Live       bool       `json:"live"`
	Registered model.Time `json:"registered"`
	LastBeat   model.Time `json:"lastBeat"`
}

// Instances 按最近心跳时间从新到旧列出实例。app 非空时只列该应用的实例；onlyLive 为真时只列在线的实例。
func (s *Service) Instances(ctx context.Context, app string, onlyLive bool) ([]InstanceView, error) {
	now := s.now()
	q := s.db.WithContext(ctx).Model(&model.Instance{})
	if app != "" {
		q = q.Where("app = ?", app)
	}
	if onlyLive {
		q = q.Where("last_beat >= ?", model.FromTime(now.Add(-LiveAfter)))
	}
	var rows []model.Instance
	if err := q.Order("last_beat DESC").Limit(1000).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]InstanceView, 0, len(rows))
	for _, r := range rows {
		var specs []model.JobSpec
		_ = json.Unmarshal([]byte(r.Jobs), &specs)
		out = append(out, InstanceView{
			App: r.App, Address: r.Address, Name: r.Name, Version: r.Version, Jobs: len(specs),
			Live: r.LastBeat.Time.After(now.Add(-LiveAfter)), Registered: r.Registered, LastBeat: r.LastBeat,
		})
	}
	return out, nil
}

// ErrInstanceLive：实例仍在线。在线的实例不移除，其下一次心跳会重新注册该实例，需先停止执行器。
var ErrInstanceLive = apperr.Conflict("实例仍在线：请先停止执行器")

// offlineBefore 返回判定离线的最近心跳时刻：最近心跳不晚于该时刻的实例视为离线（与 Live、Instances 的判断一致）。
func offlineBefore(now time.Time) model.Time {
	return model.FromTime(now.Add(-LiveAfter))
}

// RemoveInstance 移除一个离线的实例：删除其实例记录和上报的任务清单，任务和执行记录保持不变。
// 实例仍在线时返回 ErrInstanceLive，实例不存在时返回 404。
// 执行器仍在运行时，下一次心跳会重新注册该实例。
func (s *Service) RemoveInstance(ctx context.Context, app, address string) error {
	if !model.ValidJobName(app) {
		return apperr.BadRequest("应用名不合法：%s", model.NameRule)
	}
	if !executor.ValidAddress(address) {
		return apperr.BadRequest("address 不合法：须为 host:port，即执行器监听且中心可访问的地址")
	}
	res := s.db.WithContext(ctx).
		Where("app = ? AND address = ? AND last_beat <= ?", app, address, offlineBefore(s.now())).
		Delete(&model.Instance{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		s.log.Info("移除执行器实例", "app", app, "address", address)
		return nil
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.Instance{}).Where("app = ? AND address = ?", app, address).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrInstanceLive
	}
	return apperr.NotFound("实例不存在：%s 的 %s", app, address)
}

// CleanupInstances 移除全部离线的实例，app 非空时只移除该应用的实例，返回移除的数量。
// 执行器更换地址重启或容器重建后，旧地址的实例会一直保留在列表中，调用此方法可一次清除。
func (s *Service) CleanupInstances(ctx context.Context, app string) (int64, error) {
	if app != "" && !model.ValidJobName(app) {
		return 0, apperr.BadRequest("应用名不合法：%s", model.NameRule)
	}
	q := s.db.WithContext(ctx).Where("last_beat <= ?", offlineBefore(s.now()))
	if app != "" {
		q = q.Where("app = ?", app)
	}
	res := q.Delete(&model.Instance{})
	if res.Error != nil {
		return 0, res.Error
	}
	s.log.Info("已清理离线的执行器实例", "app", app, "removed", res.RowsAffected)
	return res.RowsAffected, nil
}

// AppView 是控制台中的一个应用。
type AppView struct {
	App           string     `json:"app"`
	Instances     int        `json:"instances"`  // 在线的实例数
	Jobs          int        `json:"jobs"`       // 数据库中的任务数
	Reported      int        `json:"reported"`   // 在线实例上报的任务数
	Registered    int        `json:"registered"` // 上报的任务中已注册的数量
	LatestBeat    model.Time `json:"latestBeat"`
	AutoCreate    bool       `json:"autoCreate"`    // 应用已启用自动注册
	Timezone      string     `json:"timezone"`      // 定时表达式使用的时区；为空时为 UTC
	RetentionDays int        `json:"retentionDays"` // 执行记录和日志的保留天数；-1 表示永久保留
}

// Apps 列出全部应用（数据库中存在的或有实例上报过心跳的）及其设置。
func (s *Service) Apps(ctx context.Context) ([]AppView, error) {
	now := s.now()
	type count struct {
		App string
		N   int
	}
	var jobs, live []count
	if err := s.db.WithContext(ctx).Model(&model.Job{}).Select("app, COUNT(*) AS n").Group("app").Scan(&jobs).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Model(&model.Instance{}).Select("app, COUNT(*) AS n").
		Where("last_beat >= ?", model.FromTime(now.Add(-LiveAfter))).Group("app").Scan(&live).Error; err != nil {
		return nil, err
	}
	var beats []struct {
		App    string
		Latest model.Time
	}
	if err := s.db.WithContext(ctx).Model(&model.Instance{}).Select("app, MAX(last_beat) AS latest").Group("app").Scan(&beats).Error; err != nil {
		return nil, err
	}
	settings, err := s.settings.All(ctx)
	if err != nil {
		return nil, err
	}
	views := map[string]*AppView{}
	get := func(app string) *AppView {
		v, ok := views[app]
		if !ok {
			v = &AppView{App: app, RetentionDays: apps.DefaultRetentionDays}
			if st, ok := settings[app]; ok {
				v.AutoCreate, v.Timezone, v.RetentionDays = st.AutoCreate, st.Timezone, st.WithDefaults().RetentionDays
			}
			views[app] = v
		}
		return v
	}
	for app := range settings {
		get(app)
	}
	for _, r := range jobs {
		get(r.App).Jobs = r.N
	}
	for _, r := range live {
		get(r.App).Instances = r.N
	}
	for _, r := range beats {
		get(r.App).LatestBeat = r.Latest
	}
	for _, v := range views {
		if v.Instances == 0 {
			continue
		}
		reported, err := s.Reported(ctx, v.App)
		if err != nil {
			return nil, err
		}
		v.Reported = len(reported)
		for _, r := range reported {
			if r.Registered {
				v.Registered++
			}
		}
	}
	out := make([]AppView, 0, len(views))
	for _, v := range views {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].App < out[j].App })
	return out, nil
}

// Reported 是在线执行器上报的一个任务。
type Reported struct {
	model.JobSpec
	Registered bool     `json:"registered"` // 数据库中是否存在对应的任务
	JobID      string   `json:"jobId,omitempty"`
	From       []string `json:"from"` // 上报该任务的实例
}

// Reported 返回应用 app 在线实例上报的任务清单（合并后），并标明哪些已注册。应用不在线时返回空列表。
func (s *Service) Reported(ctx context.Context, app string) ([]Reported, error) {
	live, err := s.Live(ctx, app, s.now())
	if err != nil {
		return nil, err
	}
	merged := map[string]*Reported{}
	for _, inst := range live {
		var specs []model.JobSpec
		if err := json.Unmarshal([]byte(inst.Jobs), &specs); err != nil {
			continue
		}
		for _, spec := range specs {
			r, ok := merged[spec.Name]
			if !ok {
				r = &Reported{}
				merged[spec.Name] = r
			}
			r.JobSpec, r.From = spec, append(r.From, inst.Address) // 地址靠后的覆盖靠前的，与 reportedDecls 一致
		}
	}
	var jobs []model.Job
	if err := s.db.WithContext(ctx).Select("id", "name").Where("app = ?", app).Find(&jobs).Error; err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if r, ok := merged[j.Name]; ok {
			r.Registered, r.JobID = true, JobID(j.ID)
		}
	}
	out := make([]Reported, 0, len(merged))
	for _, name := range sortReported(merged) {
		out = append(out, *merged[name])
	}
	return out, nil
}

func sortReported(m map[string]*Reported) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// timezoneName 返回日志中显示的时区名，为空时为 UTC。
func timezoneName(tz string) string {
	if tz == "" {
		return "UTC"
	}
	return tz
}

package jobs

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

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

// HeartbeatRequest 是执行器报心跳时带来的内容。
type HeartbeatRequest struct {
	App      string          `json:"app" binding:"required"`
	Address  string          `json:"address" binding:"required"` // 执行器自己监听的地址，host:port
	Name     string          `json:"name,omitempty"`             // 实例的名字，只用来显示
	Version  string          `json:"version,omitempty"`
	Jobs     []model.JobSpec `json:"jobs"`
	Settings *apps.Settings  `json:"settings,omitempty"` // 这个应用的设置（自动建档、时区、保留天数），写在业务程序的配置里；没带就不动库里原有的
}

// Heartbeat 记下执行器还活着，把它带的设置记下来，并把它上报的任务清单和库里的档案对一遍。
//
// 清单对账按应用加锁：同一个应用的几个实例同时报心跳时，只有一个做对账，别的只更新自己那一行。
func (s *Service) Heartbeat(ctx context.Context, req HeartbeatRequest) error {
	app, address := strings.TrimSpace(req.App), strings.TrimSpace(req.Address)
	if !model.ValidJobName(app) {
		return apperr.BadRequest("应用名不合法：%s", model.NameRule)
	}
	if !executor.ValidAddress(address) {
		return apperr.BadRequest("address 要写成 host:port，是执行器自己监听的地址，中心要能访问到它")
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
			s.log.Info("记下了应用的设置", "app", app, "autoCreate", v.AutoCreate, "timezone", timezoneName(v.Timezone), "retentionDays", v.RetentionDays)
		}
		// 时区变了，这个应用各个任务的下一次触发要按新时区重算
		if changed && before.Timezone != v.Timezone {
			if err := s.refreshTriggers(ctx, app, at); err != nil {
				return err
			}
		}
	}

	// 实例的登记：有这一行就更新，没有就建一行，一句写完。
	// 同一份心跳的另一次请求（上一次超时后执行器重发的）、或者另一份中心，可能刚好同时在处理，都交给这一句自己解决。
	// 不用「先改、改不到再建」：MySQL 上改不到的那一句会给这一段索引加间隙锁，几十个实例同时第一次报心跳时互相等着，就死锁了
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

	// 这个进程里已经有别的请求在给这个应用做对账：这一个只更新自己那一行就够了。
	// 库里那把锁按中心实例区分，挡不住同一个进程里同时进来的几个请求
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
		return nil // 同应用的别的实例正在对账，清单差不了多少，等它下一次心跳
	}
	defer func() { _ = store.ReleaseLock(context.Background(), s.db, lock, s.instance) }()
	return s.syncApp(ctx, app, now)
}

// cleanSpecs 检查上报的任务清单：任务名要合法、不能重复、设置要合法（定时表达式要能解析），按名字排好序。
func cleanSpecs(specs []model.JobSpec) ([]model.JobSpec, error) {
	out := make([]model.JobSpec, 0, len(specs))
	seen := map[string]bool{}
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if !model.ValidJobName(name) {
			return nil, apperr.BadRequest("上报的任务清单里有不合法的任务名: %s", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if err := spec.JobDecl.Validate(); err != nil {
			return nil, apperr.BadRequest("任务 %s 的设置不合法: %s", name, err)
		}
		if !schedule.Valid(spec.Cron) {
			_, err := schedule.Parse(spec.Cron)
			return nil, apperr.BadRequest("任务 %s 的定时表达式不合法: %s", name, err)
		}
		spec.Name = name
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// beginSync 试着拿到这个应用在进程内的对账锁：拿到了返回 true，用完调 endSync；这个进程里已经有请求在做返回 false。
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

// endSync 放掉进程内的对账锁。
func (s *Service) endSync(app string) {
	s.syncMu.Lock()
	s.syncing[app].Unlock()
	s.syncMu.Unlock()
}

// syncApp 把应用 app 的在线实例上报的任务清单合起来，和库里的档案对一遍：
// 代码里新加的任务建档（这个应用开了自动建档的话）、代码里改了的设置透给档案、代码里删掉的任务标成 Missing。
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
	byName := map[string]*model.Job{}
	for i := range existing {
		byName[existing[i].Name] = &existing[i]
	}
	since := model.FromTime(now)
	for _, name := range sortNames(union) {
		decl := union[name]
		job, ok := byName[name]
		if !ok {
			if !st.AutoCreate {
				continue // 等人在页面上登记
			}
			stored := decl.WithDefaults()
			created := &model.Job{
				App: app, Name: name, FromCode: true, Decl: decl.JSON(), Overrides: "{}",
				Enabled: true, NextTrigger: s.nextTrigger(ctx, app, stored, true, since), Created: since, Updated: since,
			}
			apply(created, stored)
			if err := s.db.WithContext(ctx).Create(created).Error; err != nil {
				return err
			}
			s.log.Info("自动建档", "app", app, "name", name)
			continue
		}
		if err := s.syncOne(ctx, job, decl, since); err != nil {
			return err
		}
	}
	for _, job := range existing {
		if _, ok := union[job.Name]; ok || !job.FromCode || job.Missing {
			continue
		}
		// 代码里声明过、现在在线的实例都不再上报：多半是代码里删掉了。停掉定时触发，等人来删除档案。
		if err := s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", job.ID).
			Updates(map[string]any{"missing": true, "next_trigger": 0, "updated": since}).Error; err != nil {
			return err
		}
		s.log.Info("在线的执行器都不再上报这个任务，已停止定时触发", "app", app, "name", job.Name)
	}
	return nil
}

// syncOne 把代码里现在的声明同步到已有的档案上：页面上改过的项留着，没改的项跟着代码变。
func (s *Service) syncOne(ctx context.Context, job *model.Job, decl model.JobDecl, since model.Time) error {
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
		return s.db.WithContext(ctx).Model(&model.Job{}).Where("id = ?", job.ID).Updates(cols).Error
	}
	return nil
}

// Live 返回应用 app 此刻在线的实例，按地址排好序。
func (s *Service) Live(ctx context.Context, app string, now time.Time) ([]model.Instance, error) {
	var list []model.Instance
	err := s.db.WithContext(ctx).
		Where("app = ? AND last_beat >= ?", app, model.FromTime(now.Add(-LiveAfter))).
		Order("address").Find(&list).Error
	return list, err
}

// reportedDecls 把应用 app 的在线实例各自上报的任务清单合成一份：任务名 → 设置。
//
// 同一个任务几份清单写的不一样时（发版中途），按地址排序靠后的那份算：结果只和此刻在线的实例有关，和谁先报心跳无关。
func (s *Service) reportedDecls(ctx context.Context, app string, now time.Time) (map[string]model.JobDecl, error) {
	live, err := s.Live(ctx, app, now)
	if err != nil {
		return nil, err
	}
	union := map[string]model.JobDecl{}
	for _, inst := range live {
		var specs []model.JobSpec
		if err := json.Unmarshal([]byte(inst.Jobs), &specs); err != nil {
			s.log.Warn("执行器上报的任务清单读不出来", "app", app, "address", inst.Address, "err", err)
			continue
		}
		for _, spec := range specs {
			union[spec.Name] = spec.JobDecl
		}
	}
	return union, nil
}

// InstanceView 是页面上的一行执行器实例。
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

// Instances 列出实例，按最近心跳从新到旧。app 给了只列那个应用的；onlyLive 为真只列在线的。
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

// ErrInstanceLive：实例还在线。在线的实例不移，它下一次心跳又会把自己登记回来，要先停掉执行器。
var ErrInstanceLive = apperr.Conflict("这个实例还在线，停掉执行器之后才能移除")

// offlineBefore 是此刻算离线的最近心跳时刻：不晚于它的都算离线（和 Live、Instances 的判断一致）。
func offlineBefore(now time.Time) model.Time {
	return model.FromTime(now.Add(-LiveAfter))
}

// RemoveInstance 移除一个离线的实例：删掉它的登记和它上报的任务清单。任务档案和执行记录不动。
// 实例还在线时返回 ErrInstanceLive，没有这个实例返回 404。
// 执行器其实还在跑的话，下一次心跳会把它重新登记上来。
func (s *Service) RemoveInstance(ctx context.Context, app, address string) error {
	if !model.ValidJobName(app) {
		return apperr.BadRequest("应用名不合法：%s", model.NameRule)
	}
	if !executor.ValidAddress(address) {
		return apperr.BadRequest("address 要写成 host:port，是执行器自己监听的地址，中心要能访问到它")
	}
	res := s.db.WithContext(ctx).
		Where("app = ? AND address = ? AND last_beat <= ?", app, address, offlineBefore(s.now())).
		Delete(&model.Instance{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		s.log.Info("移除了执行器实例", "app", app, "address", address)
		return nil
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.Instance{}).Where("app = ? AND address = ?", app, address).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return ErrInstanceLive
	}
	return apperr.NotFound("没有这个实例：%s 的 %s", app, address)
}

// CleanupInstances 移除全部离线的实例，app 给了只移除这个应用的，返回移除了几个。
// 执行器换了地址重启、容器重建之后，旧地址的实例会一直留在列表里，用这个一次清掉。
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
	s.log.Info("清理了离线的执行器实例", "app", app, "removed", res.RowsAffected)
	return res.RowsAffected, nil
}

// AppView 是页面上的一行应用。
type AppView struct {
	App           string     `json:"app"`
	Instances     int        `json:"instances"`  // 在线的实例数
	Jobs          int        `json:"jobs"`       // 库里的任务数
	Reported      int        `json:"reported"`   // 在线实例上报的任务数
	Registered    int        `json:"registered"` // 上报的任务里已经建档的数
	LatestBeat    model.Time `json:"latestBeat"`
	AutoCreate    bool       `json:"autoCreate"`    // 这个应用开了自动建档
	Timezone      string     `json:"timezone"`      // 定时表达式按哪个时区算；空是 UTC
	RetentionDays int        `json:"retentionDays"` // 执行记录和日志保留几天；-1 是永久
}

// Apps 列出全部应用：库里有的、或者有实例报过心跳的，带上各自的设置。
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

// Reported 是在线的执行器上报的一个任务。
type Reported struct {
	model.JobSpec
	Registered bool     `json:"registered"` // 库里有没有它的档案
	JobID      string   `json:"jobId,omitempty"`
	From       []string `json:"from"` // 哪些实例上报了它
}

// Reported 返回应用 app 的在线实例上报的任务清单（合起来的），标明哪些已经建档。应用不在线时返回空。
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
			r.JobSpec, r.From = spec, append(r.From, inst.Address) // 靠后的地址覆盖靠前的，同 reportedDecls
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

// timezoneName 是日志里写的时区：没写就是 UTC。
func timezoneName(tz string) string {
	if tz == "" {
		return "UTC"
	}
	return tz
}

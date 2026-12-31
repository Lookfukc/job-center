package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// MaxUpstream 是一个任务最多可配置的上游任务数。
const MaxUpstream = 20

// DepBatch 是调度主实例每拍最多处理的执行数。
const DepBatch = 500

// JobIDs 是请求体中的任务编号数组。任务编号超出 JavaScript 数字类型的表示范围，控制台以字符串传递；也接受数字。
type JobIDs []uint64

// UnmarshalJSON 解析任务编号数组：元素可以是数字或十进制数字字符串；null 解析为 nil。
func (ids *JobIDs) UnmarshalJSON(b []byte) error {
	if strings.TrimSpace(string(b)) == "null" {
		*ids = nil
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(b, &items); err != nil {
		return errors.New("须为任务编号数组")
	}
	out := make(JobIDs, 0, len(items))
	for _, item := range items {
		s := strings.TrimSpace(string(item))
		switch {
		case strings.HasPrefix(s, `"`):
			var v string
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return fmt.Errorf("任务编号不合法：%s", v)
			}
			out = append(out, n)
		default:
			var f float64
			if err := json.Unmarshal(item, &f); err != nil || f < 0 || f != math.Trunc(f) || f >= 18446744073709551616 {
				return fmt.Errorf("任务编号须为非负整数：%s", s)
			}
			out = append(out, uint64(f))
		}
	}
	*ids = out
	return nil
}

// DepView 是任务视图中的一个上游任务。
type DepView struct {
	JobID   string `json:"jobId"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	Enabled bool   `json:"enabled"`
	Missing bool   `json:"missing"` // 代码中已删除
}

// DepDown 是任务视图中的一个下游任务。
type DepDown struct {
	JobID string `json:"jobId"`
	Name  string `json:"name"`
}

// DependencySettings 是控制台提交的上游依赖配置：Mode 为 nil 表示不修改触发方式，Upstream 为 nil 表示不修改上游。
type DependencySettings struct {
	Mode     *string
	Upstream JobIDs
}

// normalizeDepMode 校验依赖触发方式，空串视为 all。
func normalizeDepMode(mode string) (string, error) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return model.DepAll, nil
	}
	if !model.ValidDepMode(mode) {
		return "", apperr.BadRequest("依赖触发方式取值非法：%q（可选 all、any）", mode)
	}
	return mode, nil
}

// uniqueIDs 去掉重复的编号，保持原有顺序。
func uniqueIDs(ids []uint64) []uint64 {
	seen := make(map[uint64]bool, len(ids))
	out := make([]uint64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// attachDeps 为每个任务视图补充它的上游和下游任务。
func (s *Service) attachDeps(ctx context.Context, jobs []model.Job, views []View) error {
	ids := make([]uint64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	var edges []model.JobDependency
	if err := s.db.WithContext(ctx).Where("downstream_id IN ? OR upstream_id IN ?", ids, ids).Order("id").Find(&edges).Error; err != nil {
		return err
	}
	for i := range views {
		views[i].Upstream, views[i].Downstream = []DepView{}, []DepDown{}
	}
	if len(edges) == 0 {
		return nil
	}
	related := map[uint64]bool{}
	for _, e := range edges {
		related[e.UpstreamID], related[e.DownstreamID] = true, true
	}
	keys := make([]uint64, 0, len(related))
	for id := range related {
		keys = append(keys, id)
	}
	var refs []model.Job
	if err := s.db.WithContext(ctx).Select("id", "name", "title", "enabled", "missing").Where("id IN ?", keys).Find(&refs).Error; err != nil {
		return err
	}
	byID := make(map[uint64]*model.Job, len(refs))
	for i := range refs {
		byID[refs[i].ID] = &refs[i]
	}
	ups, downs := map[uint64][]DepView{}, map[uint64][]DepDown{}
	for _, e := range edges {
		if u, ok := byID[e.UpstreamID]; ok {
			ups[e.DownstreamID] = append(ups[e.DownstreamID], DepView{JobID: JobID(u.ID), Name: u.Name, Title: u.Title, Enabled: u.Enabled, Missing: u.Missing})
		}
		if d, ok := byID[e.DownstreamID]; ok {
			downs[e.UpstreamID] = append(downs[e.UpstreamID], DepDown{JobID: JobID(d.ID), Name: d.Name})
		}
	}
	for i := range views {
		if v, ok := ups[jobs[i].ID]; ok {
			views[i].Upstream = v
		}
		if v, ok := downs[jobs[i].ID]; ok {
			views[i].Downstream = v
		}
	}
	return nil
}

// saveDeps 按控制台提交的配置修改任务的上游依赖：触发方式与上游列表。须在事务内调用。
//
// 上游必须存在、与本任务属于同一个应用，且不是本任务自身；加上这些边以后依赖关系不能成环。
// 这些配置只在控制台中维护，不属于代码中的设置。
func (s *Service) saveDeps(tx *gorm.DB, job *model.Job, deps DependencySettings, now model.Time) error {
	if deps.Mode == nil && deps.Upstream == nil {
		return nil
	}
	mode := depModeOf(job)
	if deps.Mode != nil {
		var err error
		if mode, err = normalizeDepMode(*deps.Mode); err != nil {
			return err
		}
	}
	if deps.Upstream != nil {
		if err := s.replaceUpstream(tx, job, deps.Upstream, now); err != nil {
			return err
		}
	}
	if deps.Mode != nil && mode != job.DepMode {
		if err := tx.Model(&model.Job{}).Where("id = ?", job.ID).
			Updates(map[string]any{"dep_mode": mode, "updated": now}).Error; err != nil {
			return err
		}
	}
	job.DepMode = mode
	return nil
}

// replaceUpstream 把任务 job 的上游改为 upstream。
//
// 同一应用的依赖配置在此串行修改：先按编号顺序锁定该应用的全部任务行，再检查成环。
// 否则两个请求同时为 A 配置上游 B、为 B 配置上游 A 时，各自检查时都看不到对方尚未提交的边。
//
// 新增的边以上游最近一次成功执行为起点，上游此前已结束的执行也不再参与依赖：
// 否则保存配置后，下游会立即被上游此前的成功触发一次，或者为其此前的失败补记「已跳过」。
// 保留的边维持已消费的进度不变。
func (s *Service) replaceUpstream(tx *gorm.DB, job *model.Job, upstream JobIDs, now model.Time) error {
	up := uniqueIDs(upstream)
	if len(up) > MaxUpstream {
		return apperr.BadRequest("上游任务最多 %d 个", MaxUpstream)
	}
	var appJobs []model.Job
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "name").
		Where("app = ?", job.App).Order("id").Find(&appJobs).Error; err != nil {
		return err
	}
	names := make(map[uint64]string, len(appJobs))
	for _, j := range appJobs {
		names[j.ID] = j.Name
	}
	if len(up) > 0 {
		var found []model.Job
		if err := tx.Select("id", "app", "name").Where("id IN ?", up).Find(&found).Error; err != nil {
			return err
		}
		byID := make(map[uint64]*model.Job, len(found))
		for i := range found {
			byID[found[i].ID] = &found[i]
		}
		for _, id := range up {
			if id == job.ID {
				return apperr.BadRequest("任务不能依赖自身")
			}
			u, ok := byID[id]
			if !ok {
				return apperr.BadRequest("上游任务不存在：%s", JobID(id))
			}
			if u.App != job.App {
				return apperr.BadRequest("上游任务须与本任务属于同一个应用：%s", u.Name)
			}
		}
	}
	if err := checkCycle(tx, job, up, names); err != nil {
		return err
	}

	var old []model.JobDependency
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("downstream_id = ?", job.ID).Order("id").Find(&old).Error; err != nil {
		return err
	}
	kept := make(map[uint64]bool, len(old))
	remove := make([]uint64, 0, len(old))
	for _, e := range old {
		if containsID(up, e.UpstreamID) {
			kept[e.UpstreamID] = true
		} else {
			remove = append(remove, e.ID)
		}
	}
	if len(remove) > 0 {
		if err := tx.Where("id IN ?", remove).Delete(&model.JobDependency{}).Error; err != nil {
			return err
		}
	}
	for _, uid := range up {
		if kept[uid] {
			continue
		}
		edge := &model.JobDependency{App: job.App, DownstreamID: job.ID, UpstreamID: uid, Created: now}
		latest, err := latestSuccess(tx, uid, false)
		if err != nil {
			return err
		}
		if latest != nil {
			edge.ConsumedRunID, edge.ConsumedTrigger = latest.ID, latest.Triggered
		}
		if err := tx.Create(edge).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.JobRun{}).
			Where("job_id = ? AND propagate = ? AND dep_done = ? AND status IN ?", uid, true, false, model.FinalStatuses()).
			Update("dep_done", true).Error; err != nil {
			return err
		}
	}
	return nil
}

func containsID(ids []uint64, id uint64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// checkCycle 判断为任务 job 加上上游 upstream 后依赖关系是否成环：从 job 出发沿「上游 → 下游」的方向遍历，
// 能走到 upstream 中的任何一个任务即成环。names 是应用内各任务的名称，用于组织提示。
func checkCycle(tx *gorm.DB, job *model.Job, upstream []uint64, names map[uint64]string) error {
	target := make(map[uint64]bool, len(upstream))
	for _, id := range upstream {
		target[id] = true
	}
	if len(target) == 0 {
		return nil
	}
	var edges []model.JobDependency
	if err := tx.Select("upstream_id", "downstream_id").Where("app = ?", job.App).Find(&edges).Error; err != nil {
		return err
	}
	down := map[uint64][]uint64{}
	for _, e := range edges {
		down[e.UpstreamID] = append(down[e.UpstreamID], e.DownstreamID)
	}
	parent := map[uint64]uint64{job.ID: 0}
	queue := []uint64{job.ID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, d := range down[cur] {
			if _, seen := parent[d]; seen {
				continue
			}
			parent[d] = cur
			if target[d] {
				return apperr.BadRequest("存在循环依赖：%s", strings.Join(cyclePath(d, cur, job.ID, parent, names), " → "))
			}
			queue = append(queue, d)
		}
	}
	return nil
}

// cyclePath 返回环上各任务的名称，顺序为 被修改的任务 origin → … → cur → end → origin：
// end 是将要成为 origin 上游的任务，而从 origin 出发沿下游方向已经能走到 end。
func cyclePath(end, cur, origin uint64, parent map[uint64]uint64, names map[uint64]string) []string {
	var chain []uint64
	for n := cur; ; n = parent[n] {
		chain = append(chain, n)
		if n == origin {
			break
		}
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	chain = append(chain, end, origin)
	path := make([]string, 0, len(chain))
	for _, id := range chain {
		path = append(path, names[id])
	}
	return path
}

// latestSuccess 返回任务 jobID 最近一次成功、且需要处理下游依赖的执行；没有时返回 nil。
// 手动执行默认不处理下游依赖，这类执行不计入。
// lock 为真时加锁读取：处理下游依赖期间，并发的事务不能同时依据同一条记录判断是否触发。
func latestSuccess(tx *gorm.DB, jobID uint64, lock bool) (*model.JobRun, error) {
	q := tx.Select("id", "job_id", "job_name", "triggered").
		Where("job_id = ? AND status = ? AND propagate = ?", jobID, model.RunSuccess, true).
		Order("triggered DESC, id DESC").Limit(1)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var run model.JobRun
	if err := q.Find(&run).Error; err != nil {
		return nil, err
	}
	if run.ID == "" {
		return nil, nil
	}
	return &run, nil
}

// ProcessDependencies 处理已结束、需要处理下游依赖且尚未处理的执行，由调度主实例每拍调用。
// limit 是本次最多处理的执行数，按结束时刻从早到晚处理；返回本次处理的执行数。
//
// 任何应用都没有依赖关系时只做一次计数，不查询执行记录。
// 每条执行在一个事务内处理完毕并标记为已处理：处理中途退出时事务回滚，重启后重新处理，不会丢失，也不会重复。
func (s *Service) ProcessDependencies(ctx context.Context, now time.Time, limit int) (int, error) {
	var edges int64
	if err := s.db.WithContext(ctx).Model(&model.JobDependency{}).Count(&edges).Error; err != nil {
		return 0, err
	}
	if edges == 0 {
		return 0, nil
	}
	if limit <= 0 {
		limit = DepBatch
	}
	var pending []model.JobRun
	err := s.db.WithContext(ctx).
		Where("propagate = ? AND dep_done = ? AND status IN ?", true, false, model.FinalStatuses()).
		Where("job_id IN (SELECT upstream_id FROM job_dependencies)").
		Order("finished, id").Limit(limit).Find(&pending).Error
	if err != nil {
		return 0, err
	}
	processed := 0
	for i := range pending {
		done, killed, err := s.processDependency(ctx, &pending[i], now)
		if err != nil {
			return processed, err
		}
		if done {
			processed++
		}
		s.notifyKills(killed)
	}
	return processed, nil
}

// processDependency 处理一次已结束的执行对下游的影响，返回是否由本次调用完成处理，以及被「覆盖」需要通知终止的执行。
//
// 先把这次执行标记为已处理并锁定它的下游任务行，再判断是否触发：同一应用的下游任务在同一时刻只有一个事务在处理，
// 判断所依据的消费进度不会被并发的事务改动。上游执行成功时，对每个启用且未在代码中删除的下游任务：
//
//   - all：它的每一条上游边都有未消费的成功执行才触发一次，并把各边的消费进度推进到各自上游最近一次成功执行；
//     否则等待其余上游。
//   - any：这条边有未消费的成功执行就触发一次，并推进这条边的消费进度。
//
// 上游执行以失败、失联、已终止、已跳过结束且不再重试时，为 all 模式的下游任务记一条「已跳过」的执行，不触发它的真正执行。
func (s *Service) processDependency(ctx context.Context, run *model.JobRun, now time.Time) (bool, []*model.JobRun, error) {
	var killed []*model.JobRun
	done := false
	at := model.FromTime(now)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		done = false
		// 认领这次执行：标记为已处理。已被其它实例或上一拍处理过时更新不到记录，本次不再处理。
		res := tx.Model(&model.JobRun{}).Where("id = ? AND dep_done = ?", run.ID, false).Update("dep_done", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		done = true
		var cur model.JobRun
		if err := tx.Select("id", "job_id", "status", "job_name").Where("id = ?", run.ID).First(&cur).Error; err != nil {
			return err
		}
		var edgeIDs []model.JobDependency
		if err := tx.Select("downstream_id").Where("upstream_id = ?", cur.JobID).Find(&edgeIDs).Error; err != nil {
			return err
		}
		if len(edgeIDs) == 0 {
			return nil
		}
		ids := make([]uint64, 0, len(edgeIDs))
		for _, e := range edgeIDs {
			ids = append(ids, e.DownstreamID)
		}
		var downs []model.Job
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Order("id").Find(&downs).Error; err != nil {
			return err
		}
		byID := make(map[uint64]*model.Job, len(downs))
		for i := range downs {
			byID[downs[i].ID] = &downs[i]
		}
		// 锁定下游任务后重新读取边，只处理仍然存在的
		var edges []model.JobDependency
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("upstream_id = ?", cur.JobID).Order("id").Find(&edges).Error; err != nil {
			return err
		}
		if cur.Status != model.RunSuccess {
			return s.skipDownstream(tx, &cur, edges, byID, at)
		}
		var err error
		for _, e := range edges {
			d := byID[e.DownstreamID]
			if d == nil || !d.Enabled || d.Missing {
				continue
			}
			if depModeOf(d) == model.DepAny {
				err = s.consumeEdge(tx, d, &e, &cur, now, &killed)
			} else {
				err = s.consumeAll(tx, d, &cur, now, &killed)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	return done, killed, nil
}

// unconsumed 判断边 e 是否有未消费的成功执行：它的上游最近一次成功执行的触发时刻晚于已消费的那一次。
func unconsumed(tx *gorm.DB, e *model.JobDependency) (*model.JobRun, bool, error) {
	latest, err := latestSuccess(tx, e.UpstreamID, true)
	if err != nil {
		return nil, false, err
	}
	if latest == nil || !latest.Triggered.After(e.ConsumedTrigger) {
		return nil, false, nil
	}
	return latest, true, nil
}

// consume 处理 any 模式的下游任务 d：边 e 有未消费的成功执行时触发 d 一次，并把 e 的消费进度推进到最近一次成功执行。
func (s *Service) consumeEdge(tx *gorm.DB, d *model.Job, e *model.JobDependency, cur *model.JobRun, now time.Time, killed *[]*model.JobRun) error {
	latest, ok, err := unconsumed(tx, e)
	if err != nil || !ok {
		return err
	}
	if err := s.triggerDownstream(tx, d, latest, now, killed); err != nil {
		return err
	}
	return advance(tx, e, latest)
}

// consumeAll 处理 all 模式的下游任务 d：d 的每一条上游边都有未消费的成功执行时触发 d 一次，
// 并把各边的消费进度推进到各自上游最近一次成功执行；否则本次不触发，等待其余上游。
func (s *Service) consumeAll(tx *gorm.DB, d *model.Job, cur *model.JobRun, now time.Time, killed *[]*model.JobRun) error {
	var edges []model.JobDependency
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("downstream_id = ?", d.ID).Order("id").Find(&edges).Error; err != nil {
		return err
	}
	if len(edges) == 0 {
		return nil
	}
	latest := make([]*model.JobRun, len(edges))
	for i := range edges {
		l, ok, err := unconsumed(tx, &edges[i])
		if err != nil {
			return err
		}
		if !ok {
			return nil // 等待其余上游
		}
		latest[i] = l
	}
	// 下游的执行记录指向这次处理的上游执行；该上游已有更新的成功执行时，指向最近的一次
	source := cur
	for i := range edges {
		if edges[i].UpstreamID == cur.JobID {
			source = latest[i]
		}
	}
	if err := s.triggerDownstream(tx, d, source, now, killed); err != nil {
		return err
	}
	for i := range edges {
		if err := advance(tx, &edges[i], latest[i]); err != nil {
			return err
		}
	}
	return nil
}

// triggerDownstream 为下游任务 d 创建一次依赖触发：d 自己的阻塞策略、超时、重试照常生效。
// 创建的执行标记为需要处理它的下游依赖，链条得以一路传递。
func (s *Service) triggerDownstream(tx *gorm.DB, d *model.Job, cur *model.JobRun, now time.Time, killed *[]*model.JobRun) error {
	run, k, err := s.trigger(tx, d, model.TriggerDep, "", d.Param, now, triggerOptions{propagate: true, depRunID: cur.ID})
	if err != nil {
		return err
	}
	*killed = append(*killed, k...)
	if run.Merged {
		s.log.Info("依赖触发已并入排队中的执行", "app", d.App, "name", d.Name, "runId", run.ID, "upstream", cur.JobName, "upstreamRunId", cur.ID)
	} else {
		s.log.Info("已触发下游任务", "app", d.App, "name", d.Name, "runId", run.ID, "upstream", cur.JobName, "upstreamRunId", cur.ID)
	}
	return nil
}

// advance 把边 e 的消费进度推进到上游的执行 latest。
func advance(tx *gorm.DB, e *model.JobDependency, latest *model.JobRun) error {
	return tx.Model(&model.JobDependency{}).Where("id = ?", e.ID).
		Updates(map[string]any{"consumed_run_id": latest.ID, "consumed_trigger": latest.Triggered}).Error
}

// skipDownstream 在上游执行失败、失联、已终止或被跳过时，为 all 模式的下游任务各记一条「已跳过」的执行。
// 上游还会重试时，以重试的结果为准，本次不记录。
func (s *Service) skipDownstream(tx *gorm.DB, cur *model.JobRun, edges []model.JobDependency, byID map[uint64]*model.Job, at model.Time) error {
	var retries int64
	// 条件用映射写：trigger 是 MySQL 的保留字，映射里的列名会被加上引号
	if err := tx.Model(&model.JobRun{}).Where(map[string]any{"job_id": cur.JobID, "trigger": model.TriggerRetry, "retry_of": cur.ID}).Count(&retries).Error; err != nil {
		return err
	}
	if retries > 0 {
		return nil
	}
	for _, e := range edges {
		d := byID[e.DownstreamID]
		if d == nil || depModeOf(d) == model.DepAny {
			continue
		}
		skipped := &model.JobRun{
			ID: NewRunID(), JobID: d.ID, App: d.App, JobName: d.Name, Trigger: model.TriggerDep,
			Param: d.Param, TimeoutSec: d.TimeoutSec, Triggered: at, Finished: at, Status: model.RunSkipped,
			Error: "上游未成功：" + cur.JobName, DepRunID: cur.ID,
		}
		if err := tx.Create(skipped).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Job{}).Where("id = ?", d.ID).Update("last_trigger", at).Error; err != nil {
			return err
		}
		s.log.Info("上游未成功，已跳过下游任务", "app", d.App, "name", d.Name, "runId", skipped.ID, "upstream", cur.JobName, "upstreamRunId", cur.ID)
	}
	return nil
}

// GraphNode 是依赖图中的一个任务。
type GraphNode struct {
	JobID      string `json:"jobId"`
	Name       string `json:"name"`
	Title      string `json:"title"`
	Enabled    bool   `json:"enabled"`
	Missing    bool   `json:"missing"` // 代码中已删除
	Cron       string `json:"cron"`
	LastStatus string `json:"lastStatus"`          // 最近一次执行的状态；未执行过时为空
	LastRunID  string `json:"lastRunId,omitempty"` // 最近一次执行的编号；未执行过时省略
}

// GraphEdge 是依赖图中的一条边：From 是上游任务编号，To 是下游任务编号，Mode 是下游任务的依赖触发方式。
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Mode string `json:"mode"`
}

// DependencyGraph 是一个应用的依赖图，只含有依赖关系的任务。
type DependencyGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// DependencyGraph 返回应用 app 的依赖图。
func (s *Service) DependencyGraph(ctx context.Context, app string) (DependencyGraph, error) {
	graph := DependencyGraph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	var edges []model.JobDependency
	if err := s.db.WithContext(ctx).Where("app = ?", app).Order("upstream_id, downstream_id").Find(&edges).Error; err != nil {
		return graph, err
	}
	if len(edges) == 0 {
		return graph, nil
	}
	ids := make([]uint64, 0, 2*len(edges))
	for _, e := range edges {
		ids = append(ids, e.UpstreamID, e.DownstreamID)
	}
	ids = uniqueIDs(ids)
	var jobs []model.Job
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Order("name").Find(&jobs).Error; err != nil {
		return graph, err
	}
	// 各任务最近一次执行（按触发时刻；同一时刻有多条时取编号最小的）
	var latest []model.JobRun
	if err := s.db.WithContext(ctx).
		Table("job_runs AS r").
		Select("r.job_id, r.id, r.status").
		Joins("JOIN (SELECT job_id, MAX(triggered) AS t FROM job_runs WHERE job_id IN ? GROUP BY job_id) AS m ON m.job_id = r.job_id AND m.t = r.triggered", ids).
		Order("r.id").
		Find(&latest).Error; err != nil {
		return graph, err
	}
	last := map[uint64]model.JobRun{}
	for _, r := range latest {
		if _, ok := last[r.JobID]; !ok {
			last[r.JobID] = r
		}
	}
	inGraph := make(map[uint64]bool, len(jobs))
	modes := make(map[uint64]string, len(jobs))
	for _, j := range jobs {
		inGraph[j.ID] = true
		modes[j.ID] = depModeOf(&j)
		n := GraphNode{
			JobID: JobID(j.ID), Name: j.Name, Title: j.Title, Enabled: j.Enabled, Missing: j.Missing, Cron: j.Cron,
		}
		if r, ok := last[j.ID]; ok {
			n.LastStatus, n.LastRunID = r.Status, r.ID
		}
		graph.Nodes = append(graph.Nodes, n)
	}
	// 任务已不存在时（删除任务会一并删除它的边，此处仅为防御），图上不出现它的边
	for _, e := range edges {
		if !inGraph[e.UpstreamID] || !inGraph[e.DownstreamID] {
			continue
		}
		graph.Edges = append(graph.Edges, GraphEdge{From: JobID(e.UpstreamID), To: JobID(e.DownstreamID), Mode: modes[e.DownstreamID]})
	}
	return graph, nil
}

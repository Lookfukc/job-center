package jobs

import (
	"context"
	"errors"
	"slices"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

// 代码中声明的上游尚未生效的原因（DepIssue.Reason）
const (
	DepMissing = "missing" // 应用里还没有这个名字的任务：注册后自动生效
	DepCycle   = "cycle"   // 连上会处于循环依赖之中：不生效
)

// DepIssue 是代码中声明、尚未生效的一个上游任务。
type DepIssue struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// depState 是一个应用此刻的任务和依赖关系，用于按任务名解析代码中声明的上游。
type depState struct {
	jobs   []model.Job           // 应用中全部的任务
	byName map[string]*model.Job // 应用中的任务：任务名 → 任务
	byID   map[uint64]string     // 应用中的任务：编号 → 任务名
	loaded bool                  // 依赖关系已读取
	edges  []model.JobDependency
	up     map[uint64][]uint64 // 各任务当前的上游
}

// newDepState 用应用 app 当前全部的任务建立快照。existing 须包含该应用的全部任务，之后不再增删：
// 快照引用其中的任务，调用方在其中追加任务会使引用指向旧的底层数组。依赖关系在第一次用到时才读取。
func newDepState(existing []model.Job) *depState {
	st := &depState{byName: make(map[string]*model.Job, len(existing)), byID: make(map[uint64]string, len(existing)),
		up: map[uint64][]uint64{}}
	for i := range existing {
		st.jobs = append(st.jobs, existing[i])
		st.byName[existing[i].Name] = &existing[i]
		st.byID[existing[i].ID] = existing[i].Name
	}
	return st
}

// loadDepState 读取应用 app 的任务和依赖关系。
func loadDepState(db *gorm.DB, app string) (*depState, error) {
	var jobs []model.Job
	if err := db.Select("id", "app", "name", "from_code", "missing", "decl", "overrides", "dep_mode").
		Where("app = ?", app).Find(&jobs).Error; err != nil {
		return nil, err
	}
	st := newDepState(jobs)
	if err := st.loadEdges(db, app); err != nil {
		return nil, err
	}
	return st, nil
}

// loadEdges 读取应用 app 的依赖关系；已读取过时不再读取。
func (st *depState) loadEdges(db *gorm.DB, app string) error {
	if st.loaded {
		return nil
	}
	var edges []model.JobDependency
	if err := db.Select("id", "downstream_id", "upstream_id").Where("app = ?", app).Order("id").Find(&edges).Error; err != nil {
		return err
	}
	st.loaded = true
	st.edges = edges
	for _, e := range edges {
		st.up[e.DownstreamID] = append(st.up[e.DownstreamID], e.UpstreamID)
	}
	return nil
}

// set 把任务的依赖改为 upstream，与 replaceUpstream 写入库中的结果一致。
func (st *depState) set(job uint64, upstream []uint64) {
	st.up[job] = slices.Clone(upstream)
}

// names 返回这些编号对应的任务名。
func (st *depState) names(ids []uint64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, st.byID[id])
	}
	return out
}

// followsCode 判断任务的上游是否跟随代码中的声明：代码中声明的、未被标记为「代码中已删除」的任务，且没有在控制台修改过上游。
// 已从代码中删除的任务不再同步依赖，也不把它的声明当作等待中的依赖。
func followsCode(job *model.Job, overrides model.JobOverrides) bool {
	return job.FromCode && !job.Missing && !overrides.Upstream
}

// declaredMode 返回代码中声明的依赖触发方式；未声明时为 all。
func declaredMode(decl model.JobDecl) string {
	if decl.DepMode == model.DepAny {
		return model.DepAny
	}
	return model.DepAll
}

// codeMode 返回跟随代码的任务应生效的触发方式：在控制台修改过触发方式的取任务当前的值，否则取代码中声明的值。
func codeMode(job *model.Job, decl model.JobDecl, overrides model.JobOverrides) string {
	if overrides.DepMode {
		return depModeOf(job)
	}
	return declaredMode(decl)
}

// sameIDs 判断两组任务编号是否相同（不计顺序）。
func sameIDs(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// keepIDs 返回 a 中也出现在 b 里的编号，顺序与 a 相同。
func keepIDs(a, b []uint64) []uint64 {
	out := make([]uint64, 0, len(a))
	for _, id := range a {
		if slices.Contains(b, id) {
			out = append(out, id)
		}
	}
	return out
}

func issueNames(issues []DepIssue) []string {
	out := make([]string, 0, len(issues))
	for _, i := range issues {
		out = append(out, i.Name+"("+i.Reason+")")
	}
	return out
}

// declaredPlan 是按代码中的声明为一组跟随代码的任务算出的上游依赖。
type declaredPlan struct {
	members []*model.Job // 本次要同步依赖的任务
	decls   map[uint64]model.JobDecl
	modes   map[uint64]string     // 各任务要生效的触发方式
	up      map[uint64]JobIDs     // 各任务要连上的上游，按编号排序
	issues  map[uint64][]DepIssue // 各任务尚未生效的声明
	adds    bool                  // 是否有任务要新增上游
}

// planDeclarations 按任务名解析 members 的代码声明，算出每个任务的上游。
//
// 不跟随代码的任务（控制台创建的、在控制台修改过上游的、代码中已删除的）的依赖保持不变，是图中的固定边；
// 声明了且已经连上的依赖继续生效，不会被别的任务新加的声明挤掉。
// 其余的声明是可以新连上的边，合在一起看：固定边、继续生效的边和新连上的边合在一起处于循环依赖之中的新声明不生效（原因 cycle）——
// 包括几个任务在代码里互相声明的情形，这时谁都不连，不会因为处理顺序连上一半。
// 这样算出的结果与处理顺序无关，连上之后的依赖图不成环。
func planDeclarations(st *depState, members []*model.Job) *declaredPlan {
	plan := &declaredPlan{members: members, decls: map[uint64]model.JobDecl{},
		modes: map[uint64]string{}, up: map[uint64]JobIDs{}, issues: map[uint64][]DepIssue{}}
	member := make(map[uint64]bool, len(members))
	for _, job := range members {
		member[job.ID] = true
	}
	next := map[uint64][]uint64{} // 合并后的依赖图：上游 → 下游
	for _, e := range st.edges {
		if !member[e.DownstreamID] {
			next[e.UpstreamID] = append(next[e.UpstreamID], e.DownstreamID)
		}
	}
	type edge struct{ from, to uint64 }
	var kept, fresh []edge // kept：声明了且已经连上的依赖；fresh：声明了、还没连上的依赖
	for _, job := range members {
		decl, overrides, _ := job.ParseSettings()
		plan.decls[job.ID] = decl
		plan.modes[job.ID] = codeMode(job, decl, overrides)
		plan.up[job.ID] = JobIDs{}
		for _, name := range decl.Upstream {
			u := st.byName[name]
			switch {
			case u == nil:
				plan.issues[job.ID] = append(plan.issues[job.ID], DepIssue{Name: name, Reason: DepMissing})
			case u.ID == job.ID:
				plan.issues[job.ID] = append(plan.issues[job.ID], DepIssue{Name: name, Reason: DepCycle})
			case slices.Contains(st.up[job.ID], u.ID):
				kept = append(kept, edge{u.ID, job.ID})
			default:
				fresh = append(fresh, edge{u.ID, job.ID})
			}
		}
	}
	for _, e := range kept {
		next[e.from] = append(next[e.from], e.to)
		plan.up[e.to] = append(plan.up[e.to], e.from)
	}
	for _, e := range fresh {
		next[e.from] = append(next[e.from], e.to)
	}
	// 新连上的依赖合在一起看：处在循环依赖里的声明不生效，与处理的先后无关
	comp := components(next)
	for _, e := range fresh {
		a, okA := comp[e.from]
		b, okB := comp[e.to]
		if okA && okB && a == b {
			plan.issues[e.to] = append(plan.issues[e.to], DepIssue{Name: st.byID[e.from], Reason: DepCycle})
			continue
		}
		plan.up[e.to] = append(plan.up[e.to], e.from)
	}
	for id, up := range plan.up {
		slices.Sort(up)
		if len(keepIDs(up, st.up[id])) != len(up) {
			plan.adds = true
		}
	}
	return plan
}

// components 求有向图 next 的强连通分量：互相可达的节点归入同一个分量，返回各节点所在分量的编号。
func components(next map[uint64][]uint64) map[uint64]int {
	index, low := map[uint64]int{}, map[uint64]int{}
	onStack := map[uint64]bool{}
	comp := make(map[uint64]int, len(next))
	var stack []uint64
	counter := 0
	var visit func(v uint64)
	visit = func(v uint64) {
		index[v], low[v] = counter, counter
		counter++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range next[v] {
			if _, seen := index[w]; !seen {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = index[v]
				if w == v {
					return
				}
			}
		}
	}
	nodes := make([]uint64, 0, len(next))
	for v := range next {
		nodes = append(nodes, v)
	}
	slices.Sort(nodes)
	for _, v := range nodes {
		if _, seen := index[v]; !seen {
			visit(v)
		}
	}
	return comp
}

// syncDeclaredJobs 按代码中的声明更新应用中跟随代码的任务的上游依赖。
//
// only 不为空时只同步其中的任务（心跳对账：本次上报的任务）；为空时同步应用中全部跟随代码的任务
// （控制台注册、修改、删除任务之后：被声明为上游的任务此时才存在，或挡在声明前面的依赖此时才去掉，不必等到下一次心跳）。
//
// 分两遍写：先只断开不再声明的上游，再连上要新增的上游，否则一次改动里新增的边可能和另一个任务尚未断开的旧边短暂成环而被拒绝。
func (s *Service) syncDeclaredJobs(ctx context.Context, app string, since model.Time, only map[uint64]bool) error {
	st, err := loadDepState(s.db.WithContext(ctx), app)
	if err != nil {
		return err
	}
	var members []*model.Job
	for i := range st.jobs {
		job := &st.jobs[i]
		if only != nil && !only[job.ID] {
			continue
		}
		_, overrides, err := job.ParseSettings()
		if err != nil || !followsCode(job, overrides) {
			continue
		}
		members = append(members, job)
	}
	plan := planDeclarations(st, members)
	if plan.adds {
		for _, job := range plan.members {
			if keep := keepIDs(st.up[job.ID], plan.up[job.ID]); len(keep) != len(st.up[job.ID]) {
				if err := s.writeDeclared(ctx, job, keep, plan, since, st); err != nil {
					return err
				}
			}
		}
	}
	for _, job := range plan.members {
		if sameIDs(st.up[job.ID], plan.up[job.ID]) && depModeOf(job) == plan.modes[job.ID] {
			continue
		}
		if err := s.writeDeclared(ctx, job, plan.up[job.ID], plan, since, st); err != nil {
			return err
		}
	}
	return nil
}

// writeDeclared 把跟随代码的任务 job 的上游改为 upstream、触发方式改为计划中的值。
//
// 算计划用的是开始时的快照：加锁后重新读取任务，期间任务被删除、标记为「代码中已删除」或在控制台修改过上游时不再改动。
// 按声明连不上时（库中的依赖关系与快照不同、连上会成环等）不算同步失败：保留原有的依赖，下一次再算。
func (s *Service) writeDeclared(ctx context.Context, job *model.Job, upstream JobIDs, plan *declaredPlan, since model.Time, st *depState) error {
	mode, issues := plan.modes[job.ID], plan.issues[job.ID]
	done := false // 本次是否真的改了任务（重试时重新判定）
	err := store.RetryContention(ctx, func() error {
		done = false
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 与控制台修改依赖的顺序一致：先按编号顺序锁定应用内的任务行，再改依赖关系（原因见 lockAppJobs）
			if _, err := lockAppJobs(tx, job.App); err != nil {
				return err
			}
			var fresh model.Job
			if err := tx.Select("id", "from_code", "missing", "overrides", "dep_mode").Where("id = ?", job.ID).Find(&fresh).Error; err != nil {
				return err
			}
			if fresh.ID == 0 {
				return nil // 任务已被删除
			}
			_, overrides, err := fresh.ParseSettings()
			if err != nil {
				return err
			}
			if !followsCode(&fresh, overrides) {
				return nil // 期间在控制台修改过上游，或已标记为代码中已删除：不再跟代码
			}
			m := mode
			if overrides.DepMode {
				m = depModeOf(&fresh)
			}
			mode = m
			if !sameIDs(upstream, st.up[job.ID]) {
				if err := s.replaceUpstream(tx, job, upstream, since); err != nil {
					return err
				}
			}
			done = true
			return tx.Model(&model.Job{}).Where("id = ?", job.ID).Updates(map[string]any{"dep_mode": m, "updated": since}).Error
		})
	})
	if err != nil {
		if declarationRejected(err) {
			s.log.Warn("代码中声明的上游依赖暂不能生效", "app", job.App, "name", job.Name, "declared", plan.decls[job.ID].Upstream, "err", err)
			return nil
		}
		return err
	}
	if !done {
		s.log.Info("任务已删除、在控制台修改过上游或已标记为代码中已删除，不按代码中的声明更新依赖", "app", job.App, "name", job.Name)
		return nil
	}
	s.log.Info("已按代码中的声明更新上游依赖", "app", job.App, "name", job.Name, "upstream", st.names(upstream), "mode", mode, "unresolved", issueNames(issues))
	st.set(job.ID, upstream)
	job.DepMode = mode
	return nil
}

// refreshDeclarations 在控制台注册、修改、删除任务之后调用：按代码中的声明重新同步应用中跟随代码的任务的上游依赖。
// 操作本身已经完成，这一步出错不影响结果，下一次心跳会再同步。
func (s *Service) refreshDeclarations(ctx context.Context, app string) {
	if err := s.syncDeclaredJobs(ctx, app, model.FromTime(s.now()), nil); err != nil {
		s.log.Warn("按代码中的声明更新上游依赖失败", "app", app, "err", err)
	}
}

// applyDeclared 让任务的依赖回到代码中的声明：上游按声明连上（其余任务的依赖保持不变，与它们成环的声明不生效），
// 触发方式在未于控制台修改过时取声明的值。须在事务内调用；overrides 是任务的控制台修改记录。
func (s *Service) applyDeclared(tx *gorm.DB, job *model.Job, decl model.JobDecl, overrides model.JobOverrides, now model.Time) error {
	if _, err := lockAppJobs(tx, job.App); err != nil {
		return err
	}
	st, err := loadDepState(tx, job.App)
	if err != nil {
		return err
	}
	plan := planDeclarations(st, []*model.Job{job})
	up, issues := plan.up[job.ID], plan.issues[job.ID]
	if !sameIDs(st.up[job.ID], up) {
		if err := s.replaceUpstream(tx, job, up, now); err != nil {
			return err
		}
	}
	mode := codeMode(job, decl, overrides)
	if depModeOf(job) != mode {
		if err := tx.Model(&model.Job{}).Where("id = ?", job.ID).Update("dep_mode", mode).Error; err != nil {
			return err
		}
	}
	job.DepMode = mode
	if len(issues) > 0 {
		s.log.Info("代码中声明的上游依赖有尚未生效的", "app", job.App, "name", job.Name, "unresolved", issueNames(issues))
	}
	return nil
}

// revertDeps 让任务的依赖回到代码中的声明（上游和触发方式都取代码中的值）。须在事务内调用。
// 代码中的声明此刻连不上时不视为失败：保留原有的依赖。
func (s *Service) revertDeps(tx *gorm.DB, job *model.Job, decl model.JobDecl, overrides model.JobOverrides, now model.Time) error {
	err := s.applyDeclared(tx, job, decl, overrides, now)
	if err == nil || !declarationRejected(err) {
		return err
	}
	s.log.Warn("代码中声明的上游依赖暂不能生效，保留原有的依赖", "app", job.App, "name", job.Name, "declared", decl.Upstream, "err", err)
	return nil
}

// markDeps 在控制台提交依赖配置后调用（事务内）：提交了上游任务（list 为真）且与代码中的声明不同时，记为「在控制台修改过上游」；
// 提交了触发方式（mode 为真）且与代码中声明的不同时，记为「在控制台修改过触发方式」。改回与代码中声明相同时，标记随之取消。
// 两项各自独立：只改了触发方式，上游仍随代码中的声明变化。调用方须先确认任务来自代码。
func markDeps(tx *gorm.DB, job *model.Job, decl model.JobDecl, changed *model.JobOverrides, list, mode bool) error {
	if list {
		current, err := upstreamOf(tx, job.ID)
		if err != nil {
			return err
		}
		same, err := matchesDeclared(tx, job, decl, current)
		if err != nil {
			return err
		}
		changed.Upstream = !same
	}
	if mode {
		changed.DepMode = depModeOf(job) != declaredMode(decl)
	}
	return nil
}

// adoptDeps 在控制台创建的任务第一次被执行器上报时调用（事务内，已锁定任务行）。
// 它已有的依赖配置视为在控制台做的修改：没有配置过上游的任务跟随代码中的声明；
// 配置过的，上游任务、触发方式与代码中的声明不同时分别记为在控制台修改过，此后不随代码变化。
func adoptDeps(tx *gorm.DB, job *model.Job, decl model.JobDecl, changed *model.JobOverrides) error {
	current, err := upstreamOf(tx, job.ID)
	if err != nil || len(current) == 0 {
		return err
	}
	return markDeps(tx, job, decl, changed, true, true)
}

// declarationRejected 判断 err 是否为「代码中的声明此刻不能生效」的拒绝：按声明连上游时被拒绝（会成环、上游不存在等）。
// 库中的依赖关系与解析时的快照不同时会出现，不是对账失败，下一次重新算。
func declarationRejected(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e)
}

// upstreamOf 返回任务当前的上游编号。
func upstreamOf(tx *gorm.DB, jobID uint64) (JobIDs, error) {
	var ids []uint64
	err := tx.Model(&model.JobDependency{}).Where("downstream_id = ?", jobID).Order("upstream_id").Pluck("upstream_id", &ids).Error
	return ids, err
}

// matchesDeclared 判断任务当前的上游是否与代码中的声明一致：当前的上游正是声明中已注册的那些任务
// （声明了但尚未注册的不算）。一致时不视为「在控制台修改过」，此后上游随代码中的声明变化。
func matchesDeclared(tx *gorm.DB, job *model.Job, decl model.JobDecl, upstream JobIDs) (bool, error) {
	var current []string
	if len(upstream) > 0 {
		if err := tx.Model(&model.Job{}).Where("id IN ?", []uint64(upstream)).Pluck("name", &current).Error; err != nil {
			return false, err
		}
	}
	var declared []string // 声明中已注册的任务名
	if len(decl.Upstream) > 0 {
		if err := tx.Model(&model.Job{}).Where("app = ? AND name IN ?", job.App, decl.Upstream).Pluck("name", &declared).Error; err != nil {
			return false, err
		}
	}
	slices.Sort(current)
	slices.Sort(declared)
	return slices.Equal(current, declared), nil
}

// attachDeclared 为任务视图补充代码中声明的上游（declared 为真时），以及尚未生效的声明。
// 代码中已删除的任务不再同步依赖，它记录的声明已过时，不返回。
func (s *Service) attachDeclared(ctx context.Context, jobs []model.Job, views []View, declared bool) error {
	var pending []int // 跟随代码、且声明了上游的任务在 views 中的下标
	apps, names := []string{}, []string{}
	for i := range jobs {
		if jobs[i].Missing {
			continue
		}
		decl, overrides, err := jobs[i].ParseSettings()
		if err != nil {
			continue // 该记录的声明无法解析，按没有声明处理
		}
		if declared {
			views[i].DeclaredUpstream = decl.Upstream
		}
		if !followsCode(&jobs[i], overrides) || len(decl.Upstream) == 0 {
			continue
		}
		pending = append(pending, i)
		apps, names = append(apps, jobs[i].App), append(names, decl.Upstream...)
	}
	if len(pending) == 0 {
		return nil
	}
	// 声明的上游里，应用中已有同名任务的
	var existing []model.Job
	if err := s.db.WithContext(ctx).Select("app", "name").Where("app IN ? AND name IN ?", apps, names).Find(&existing).Error; err != nil {
		return err
	}
	has := make(map[string]bool, len(existing))
	for _, j := range existing {
		has[j.App+"/"+j.Name] = true
	}
	for _, i := range pending {
		decl, _, _ := jobs[i].ParseSettings()
		linked := make(map[string]bool, len(views[i].Upstream))
		for _, u := range views[i].Upstream {
			linked[u.Name] = true
		}
		for _, name := range decl.Upstream {
			if linked[name] {
				continue // 已生效
			}
			reason := DepCycle
			if !has[jobs[i].App+"/"+name] {
				reason = DepMissing
			}
			views[i].Unresolved = append(views[i].Unresolved, DepIssue{Name: name, Reason: reason})
		}
	}
	return nil
}

// unregisteredID 是未注册的上游在依赖图中的占位编号：任务编号是十进制数字，不会与它重复。
func unregisteredID(name string) string { return "unregistered:" + name }

// pendingDeclarations 返回应用 app 中代码声明、尚未生效的上游：未注册的上游占位节点、尚未生效的边，
// 以及声明了这些上游的任务的编号。st 是该应用此刻的任务和依赖关系。
func pendingDeclarations(app string, st *depState) ([]GraphNode, []GraphEdge, []uint64) {
	var nodes []GraphNode
	var edges []GraphEdge
	var declared []uint64
	seen := map[string]bool{} // 已加入的占位节点
	for i := range st.jobs {
		job := &st.jobs[i]
		decl, overrides, err := job.ParseSettings()
		if err != nil || !followsCode(job, overrides) || len(decl.Upstream) == 0 {
			continue
		}
		declared = append(declared, job.ID)
		for _, name := range decl.Upstream {
			u := st.byName[name]
			if u != nil && containsID(st.up[job.ID], u.ID) {
				continue // 已生效
			}
			reason, from := DepCycle, ""
			if u == nil {
				reason, from = DepMissing, unregisteredID(name)
				if !seen[name] {
					seen[name] = true
					nodes = append(nodes, GraphNode{JobID: from, Name: name, Enabled: true, Unregistered: true})
				}
			} else {
				from = JobID(u.ID)
			}
			edges = append(edges, GraphEdge{From: from, To: JobID(job.ID), Mode: declaredMode(decl), Pending: reason})
		}
	}
	return nodes, edges, declared
}

package jobs

import (
	"testing"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
)

// declaredBeat 在应用 demo 上上报一份自动注册的清单，每个任务声明 upstream 为上游。
func declaredBeat(e *depEnv, jobs map[string][]string) {
	e.t.Helper()
	specs := make([]model.JobSpec, 0, len(jobs))
	for name, upstream := range jobs {
		specs = append(specs, model.JobSpec{Name: name, JobDecl: model.JobDecl{Upstream: upstream}})
	}
	req := HeartbeatRequest{App: "demo", Address: "10.0.0.1:8080", Jobs: specs, Settings: &apps.Settings{AutoCreate: true}}
	if err := e.s.Heartbeat(e.ctx, req); err != nil {
		e.t.Fatalf("心跳失败: %v", err)
	}
}

// declaredIDs 返回应用 demo 中各任务的编号。
func declaredIDs(e *depEnv) map[string]uint64 {
	e.t.Helper()
	var list []model.Job
	if err := e.s.db.Where("app = ?", "demo").Order("id").Find(&list).Error; err != nil {
		e.t.Fatal(err)
	}
	out := make(map[string]uint64, len(list))
	for _, j := range list {
		out[j.Name] = j.ID
	}
	return out
}

// 同一份清单里互相声明的依赖谁都不生效：第一个处理的任务不会先把它的声明连上。
// 库中已有这条边时（上一次同步留下的），另一次心跳也不会再把它连上。
func TestDeclaredMutualCycle(t *testing.T) {
	e := newDepEnv(t)
	declaredBeat(e, map[string][]string{"a": {"b"}, "b": {"a"}})
	id := declaredIDs(e)
	if len(e.edgesOf(id["a"])) != 0 || len(e.edgesOf(id["b"])) != 0 {
		t.Fatalf("互相声明的依赖谁都不应生效: a=%v b=%v", e.edgesOf(id["a"]), e.edgesOf(id["b"]))
	}
	for name, other := range map[string]string{"a": "b", "b": "a"} {
		v := e.get(id[name])
		if len(v.Unresolved) != 1 || v.Unresolved[0].Name != other || v.Unresolved[0].Reason != DepCycle {
			t.Fatalf("任务 %s 应列出未生效的声明 %s:cycle: %+v", name, other, v.Unresolved)
		}
	}

	// 改掉代码：b 不再依赖 a，a 的声明自动连上
	declaredBeat(e, map[string][]string{"a": {"b"}, "b": nil})
	if ups := e.edgesOf(id["a"]); len(ups) != 1 || ups[0].UpstreamID != id["b"] {
		t.Fatalf("不再成环的声明应自动连上: %v", ups)
	}
	if v := e.get(id["a"]); len(v.Unresolved) != 0 {
		t.Fatalf("声明生效后不应再列出未生效的声明: %+v", v.Unresolved)
	}
}

// 心跳算好了各任务该连的依赖之后、写入之前，任务在控制台被修改了上游、或被标记为代码中已删除：
// 写入时重新读取并跳过这些任务，不用代码中的声明覆盖控制台的修改。
func TestDeclaredSyncSkipsJobsChangedMeanwhile(t *testing.T) {
	e := newDepEnv(t)
	since := model.FromTime(e.at)
	declaredBeat(e, map[string][]string{"a": {"b"}, "b": nil, "c": nil, "d": {"e"}, "e": nil})
	id := declaredIDs(e)
	for _, name := range []string{"a", "d"} {
		if ups := e.edgesOf(id[name]); len(ups) != 1 {
			t.Fatalf("任务 %s 应已连上声明的上游: %v", name, ups)
		}
	}

	// 代码里的声明变了（a、d 改为依赖 c），对账的第一步已把新的声明写进任务记录，还没算依赖
	for _, name := range []string{"a", "d"} {
		if err := e.s.syncOne(e.ctx, id[name], model.JobDecl{Upstream: []string{"c"}}, since); err != nil {
			e.t.Fatal(err)
		}
	}
	st, err := loadDepState(e.s.db, "demo")
	if err != nil {
		e.t.Fatal(err)
	}
	var members []*model.Job
	for i := range st.jobs {
		if job := &st.jobs[i]; job.Name == "a" || job.Name == "d" {
			members = append(members, job)
		}
	}
	plan := planDeclarations(st, members)
	for _, name := range []string{"a", "d"} {
		if up := plan.up[id[name]]; len(up) != 1 || up[0] != id["c"] {
			t.Fatalf("计划中任务 %s 应连上 c: %v", name, up)
		}
	}

	// 期间 d 被标记为代码中已删除；在控制台清空了 a 的上游
	if err := e.s.db.Model(&model.Job{}).Where("id = ?", id["d"]).Update("missing", true).Error; err != nil {
		e.t.Fatal(err)
	}
	e.deps(id["a"], "")
	for _, name := range []string{"a", "d"} {
		for _, job := range members {
			if job.Name == name {
				if err := e.s.writeDeclared(e.ctx, job, plan.up[job.ID], plan, since, st); err != nil {
					e.t.Fatalf("写入任务 %s 的依赖失败: %v", name, err)
				}
			}
		}
	}
	if ups := e.edgesOf(id["a"]); len(ups) != 0 {
		t.Fatalf("控制台修改过的上游不应被代码中的声明覆盖: %v", ups)
	}
	if ups := e.edgesOf(id["d"]); len(ups) != 1 || ups[0].UpstreamID != id["e"] {
		t.Fatalf("代码中已删除的任务不应再改动依赖: %v", ups)
	}
	var job model.Job
	if err := e.s.db.Where("id = ?", id["a"]).Find(&job).Error; err != nil {
		e.t.Fatal(err)
	}
	if _, overrides, err := job.ParseSettings(); err != nil || !overrides.Upstream {
		t.Fatalf("任务 a 应记为在控制台修改过上游: %+v %v", overrides, err)
	}

	// 撤销在控制台的修改之后，下一次心跳按代码中的声明连上
	if _, err := e.s.Revert(e.ctx, id["a"]); err != nil {
		e.t.Fatal(err)
	}
	if ups := e.edgesOf(id["a"]); len(ups) != 1 || ups[0].UpstreamID != id["c"] {
		t.Fatalf("撤销之后应是代码中声明的依赖: %v", ups)
	}
}

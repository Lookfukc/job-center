package scheduler

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
)

// shardUpstream 建两个在线执行器，上报一个分片广播的上游任务 u 和一个普通任务 d，并让 d 依赖 u；返回两个任务的编号和第二个执行器。
func shardUpstream(e *env, retry int) (uint64, uint64, *fakeExecutor) {
	e.t.Helper()
	other := newFakeExecutor(e.t, "executor-token")
	u := model.JobSpec{Name: "u", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard, RetryCount: retry}}
	d := model.JobSpec{Name: "d"}
	e.beatOther(other, "demo-2", u)
	e.heartbeat(u, d)
	uid, did := e.jobID("u"), e.jobID("d")
	e.setUpstream(did, uid)
	return uid, did, other
}

// shardOf 返回任务 id 指定片号的分片。
func shardOf(e *env, id uint64, index int) model.JobRun {
	e.t.Helper()
	for _, r := range e.allRuns(id) {
		if r.ShardIndex == index && r.ShardTotal > 0 && r.Trigger == model.TriggerManual {
			return r
		}
	}
	e.t.Fatalf("没有找到第 %d 片", index)
	return model.JobRun{}
}

func reportSuccess(e *env, id string) {
	e.t.Helper()
	if _, _, err := e.runs.Report(e.ctx, id, runs.ReportRequest{Status: model.RunSuccess}); err != nil {
		e.t.Fatal(err)
	}
}

// 上游是分片广播：各片都成功之后才触发下游一次，下游的依赖来源是这一次执行里触发时刻最早的那一片。
func TestShardUpstreamTriggersDownstreamOnlyAfterAllShardsSucceed(t *testing.T) {
	e := newEnv(t, true)
	uid, did, other := shardUpstream(e, 0)
	up := e.triggerDeps(uid)
	e.tick()
	if got := append(e.exec.delivered(), other.delivered()...); len(got) != 2 {
		t.Fatalf("两个在线实例应各收到一片: %+v", got)
	}
	first, second := shardOf(e, uid, 0), shardOf(e, uid, 1)
	if first.ID != up.ID {
		t.Fatalf("创建的那条执行记录应是第 0 片: %+v", first)
	}

	reportSuccess(e, first.ID)
	e.clock.Advance(time.Second)
	e.tick()
	if rows := e.allRuns(did); len(rows) != 0 {
		t.Fatalf("还有分片没结束，不应触发下游，也不应记跳过: %+v", rows)
	}

	reportSuccess(e, second.ID)
	e.clock.Advance(time.Second)
	e.tick()
	rows := e.allRuns(did)
	if len(rows) != 1 || rows[0].Trigger != model.TriggerDep || rows[0].DepRunID != up.ID || rows[0].Status != model.RunRunning {
		t.Fatalf("各片都成功后应触发下游一次，依赖来源为这一次执行: %+v", rows)
	}
	for _, r := range e.allRuns(uid) {
		if !r.DepDone {
			t.Errorf("这一次执行的各片都应标记为已处理: %+v", r)
		}
	}
	e.clock.Advance(time.Second)
	e.tick()
	if n := len(e.allRuns(did)); n != 1 {
		t.Fatalf("下游只应触发一次: %d", n)
	}
}

// 上游的一片失败后进入重试：重试结束前不触发下游，也不记跳过；重试成功后各片都算成功，触发下游一次。
func TestShardUpstreamRetriedShardIsWaitedFor(t *testing.T) {
	e := newEnv(t, true)
	uid, did, _ := shardUpstream(e, 1)
	up := e.triggerDeps(uid)
	e.tick()
	first, second := shardOf(e, uid, 0), shardOf(e, uid, 1)
	reportSuccess(e, first.ID)
	e.reportFailed(second.ID)

	e.clock.Advance(time.Second)
	e.tick() // 重试已下发、执行中
	if rows := e.allRuns(did); len(rows) != 0 {
		t.Fatalf("重试还没结束，不应触发下游，也不应记跳过: %+v", rows)
	}
	var retry model.JobRun
	for _, r := range e.runsIn(uid, model.RunRunning) {
		retry = r
	}
	if retry.ID == "" || retry.ShardIndex != 1 || retry.ShardGroup != up.ID {
		t.Fatalf("重试应是第 1 片，且属于同一次执行: %+v", retry)
	}
	reportSuccess(e, retry.ID)
	e.clock.Advance(time.Second)
	e.tick()
	rows := e.allRuns(did)
	if len(rows) != 1 || rows[0].Trigger != model.TriggerDep || rows[0].DepRunID != up.ID || rows[0].Status != model.RunRunning {
		t.Fatalf("重试成功后应触发下游一次: %+v", rows)
	}
}

// 上游的一片失败且不再重试：这一次执行不算成功，all 模式的下游记一条已跳过的执行，不下发。
func TestShardUpstreamFailureSkipsDownstream(t *testing.T) {
	e := newEnv(t, true)
	uid, did, _ := shardUpstream(e, 0)
	e.triggerDeps(uid)
	e.tick()
	first, second := shardOf(e, uid, 0), shardOf(e, uid, 1)
	reportSuccess(e, first.ID)
	e.reportFailed(second.ID)
	e.clock.Advance(time.Second)
	e.tick()

	rows := e.allRuns(did)
	if len(rows) != 1 || rows[0].Status != model.RunSkipped || rows[0].Trigger != model.TriggerDep {
		t.Fatalf("上游没有全部成功，下游应记一条已跳过的执行: %+v", rows)
	}
	for _, r := range e.allRuns(uid) {
		if r.Propagate {
			t.Errorf("没全部成功的分片不应算一次成功的上游执行: %+v", r)
		}
	}
}

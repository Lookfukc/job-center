package scheduler

import (
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
)

// shard 是一次下发请求里的分片，写成「片号/总数」。
func shard(r executor.RunRequest) string {
	return strconv.Itoa(r.ShardIndex) + "/" + strconv.Itoa(r.ShardTotal)
}

// beatOther 让另一个假执行器报一次心跳，上报 specs。
func (e *env) beatOther(ex *fakeExecutor, name string, specs ...model.JobSpec) {
	e.t.Helper()
	err := e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: ex.addr, Name: name, Jobs: specs})
	if err != nil {
		e.t.Fatalf("%s 心跳失败: %v", name, err)
	}
}

// allRuns 取一项任务的全部执行记录，早的在前。
func (e *env) allRuns(id uint64) []model.JobRun {
	e.t.Helper()
	var rows []model.JobRun
	if err := e.db.Where("job_id = ?", id).Order("triggered, shard_index, id").Find(&rows).Error; err != nil {
		e.t.Fatal(err)
	}
	return rows
}

// runningShards 数一项任务正在执行的分片，返回它们在库里的片号。
func (e *env) runningShards(id uint64) []int {
	e.t.Helper()
	var out []int
	for _, r := range e.runsIn(id, model.RunRunning) {
		out = append(out, r.ShardIndex)
	}
	sort.Ints(out)
	return out
}

// goOffline 让一个实例下线：最近一次心跳改到一小时前。
func (e *env) goOffline(address string) {
	e.t.Helper()
	if err := e.db.Model(&model.Instance{}).Where("address = ?", address).Update("last_beat", model.FromTime(e.clock.Now().Add(-time.Hour))).Error; err != nil {
		e.t.Fatal(err)
	}
}

// 分片广播：一次触发，上报了这个任务的在线实例每个跑一份，各带一个分片号；没上报它的实例不参与。
func TestShardBroadcast(t *testing.T) {
	e := newEnv(t, true)
	second, third, old := newFakeExecutor(t, "executor-token"), newFakeExecutor(t, "executor-token"), newFakeExecutor(t, "executor-token")
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard, RetryCount: 1}}
	e.beatOther(second, "demo-2", spec)
	e.beatOther(third, "demo-3", spec)
	e.beatOther(old, "demo-0") // 这个实例没有上报 calc：分片不发给它
	e.heartbeat(spec)
	id := e.jobID("calc")

	run := e.trigger(id)
	if run.Sharded() || run.Status != model.RunQueued {
		t.Fatalf("登记时不分片，只是一条排队中的执行: %+v", run)
	}
	e.tick()

	got := map[string]string{}
	for _, ex := range []*fakeExecutor{e.exec, second, third} {
		for _, r := range ex.delivered() {
			got[r.RunID] = shard(r)
		}
	}
	if len(got) != 3 || len(old.delivered()) != 0 {
		t.Fatalf("三个实例应各收到一份，没上报的实例不收: %v", got)
	}
	seen := map[string]bool{}
	for _, v := range got {
		seen[v] = true
	}
	if !seen["0/3"] || !seen["1/3"] || !seen["2/3"] {
		t.Fatalf("片号应是 0、1、2，总数 3: %v", got)
	}
	if got[run.ID] != "0/3" {
		t.Errorf("登记下来的那一次应改成第 0 片: %v", got)
	}
	rows := e.allRuns(id)
	if len(rows) != 3 {
		t.Fatalf("库里应有三条执行记录，一片一条: %d", len(rows))
	}
	for i, r := range rows {
		if r.ShardIndex != i || r.ShardTotal != 3 || r.Status != model.RunRunning || r.Trigger != model.TriggerManual || !r.Triggered.Time.Equal(rows[0].Triggered.Time) {
			t.Errorf("第 %d 片不对: %+v", i, r)
		}
		if v := runs.ViewOf(&rows[i]); v.ShardIndex != i || v.ShardTotal != 3 {
			t.Errorf("页面上的第 %d 片不对: %+v", i, v)
		}
	}

	// 串行（默认）：分片还在跑的时候再触发，只登记、不下发；都跑完之后才发出下一批
	next := e.trigger(id)
	e.tick()
	if n := len(e.runsIn(id, model.RunQueued)); n != 1 || e.runCount(id, model.RunRunning) != 3 {
		t.Fatalf("上一批还在跑，新的一次应等着: 排队 %d，在跑 %d", n, e.runCount(id, model.RunRunning))
	}
	for _, r := range rows {
		if _, _, err := e.runs.Report(e.ctx, r.ID, runs.ReportRequest{Status: model.RunSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	e.tick()
	if idx := e.runningShards(id); len(idx) != 3 || idx[0] != 0 || idx[2] != 2 {
		t.Fatalf("上一批跑完后应发出新的一批三片: %v", idx)
	}
	if row := e.run(next.ID); row.Status != model.RunRunning || row.ShardIndex != 0 || row.ShardTotal != 3 {
		t.Errorf("新的一次应是新一批的第 0 片: %+v", row)
	}
}

// 分片里的某一片失败了，重试还是同一片（片号不变），不会重新展开成几份。
func TestShardRetryKeepsIndex(t *testing.T) {
	e := newEnv(t, true)
	other := newFakeExecutor(t, "executor-token")
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard, RetryCount: 2}}
	e.beatOther(other, "demo-2", spec)
	e.heartbeat(spec)
	id := e.jobID("calc")
	e.trigger(id)
	e.tick()

	// 找到第 1 片，让它失败
	var failed model.JobRun
	for _, r := range e.allRuns(id) {
		if r.ShardIndex == 1 {
			failed = r
		}
	}
	if failed.ID == "" {
		t.Fatal("没有第 1 片")
	}
	e.reportFailed(failed.ID)
	retries := e.runsIn(id, model.RunQueued)
	if len(retries) != 1 || retries[0].Trigger != model.TriggerRetry || retries[0].ShardIndex != 1 || retries[0].ShardTotal != 2 || retries[0].RetryOf != failed.ID {
		t.Fatalf("重试应是同一片: %+v", retries)
	}
	// 这期间另一个实例下线了：分片总数、片号照旧，任务代码按「第 1 片，共 2 片」处理
	e.goOffline(other.addr)
	e.clock.Advance(time.Second)
	e.tick()
	if row := e.run(retries[0].ID); row.Status != model.RunRunning || row.ShardIndex != 1 || row.ShardTotal != 2 || row.Address != e.exec.addr {
		t.Fatalf("重试应发给还在线的实例，片号不变: %+v", row)
	}
	if got := e.exec.delivered(); len(got) != 2 || shard(got[1]) != "1/2" {
		t.Fatalf("执行器收到的重试应带原来的分片号: %+v", got)
	}
	if got := e.runningShards(id); len(got) != 2 {
		t.Fatalf("重试不应重新展开: 在跑的分片 %v", got)
	}
}

// 只有一个实例时分片广播就是一片：片号 0，总数 1。
func TestShardSingleInstance(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "solo", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}})
	id := e.jobID("solo")
	run := e.trigger(id)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 1 || shard(got[0]) != "0/1" || got[0].RunID != run.ID {
		t.Fatalf("一个实例应是一片: %+v", got)
	}
	if rows := e.allRuns(id); len(rows) != 1 || rows[0].ShardIndex != 0 || rows[0].ShardTotal != 1 {
		t.Fatalf("库里应只有一条: %+v", rows)
	}
}

// 没有在线的实例上报这个任务：分片广播发不出去，这一次执行按失败结束，不展开。
func TestShardNoInstance(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}}
	e.heartbeat(spec)
	e.goOffline(e.exec.addr)
	id := e.jobID("calc")
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || row.ShardTotal != 0 || !strings.Contains(row.Error, "没有在线的执行器") {
		t.Fatalf("没有实例时应按失败结束，且不展开: %+v", row)
	}
	if n := len(e.allRuns(id)); n != 1 {
		t.Fatalf("库里应只有一条: %d", n)
	}
}

// 合并：最多一条在跑、一条在等。已经有一条在等的时候再触发，不新建执行，那一条按最新的一次算。
func TestMergeStrategy(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "merge", JobDecl: model.JobDecl{BlockStrategy: model.BlockMerge, Cron: "@every 1m", RetryCount: 1}})
	id := e.jobID("merge")

	first := e.trigger(id)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("第一次应马上发出: %+v", row)
	}

	// 正在跑、没有在等的：再触发，另排一条在后面等
	e.clock.Advance(time.Second)
	second := e.trigger(id)
	if second.ID == first.ID || second.Merged || second.Status != model.RunQueued {
		t.Fatalf("只有正在跑的时应另排一条: %+v", second)
	}
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunQueued {
		t.Fatalf("上一次还在跑，排队的这条要等: %+v", row)
	}

	// 已经有一条在等：再触发（带着参数）就并进去
	e.clock.Advance(time.Second)
	param := "p=3"
	third, err := e.jobs.TriggerNow(e.ctx, id, "admin", &param)
	if err != nil || third == nil || !third.Merged || third.ID != second.ID || third.Param != "p=3" || third.Operator != "admin" || !third.Triggered.After(second.Triggered) {
		t.Fatalf("应并进已经在等的那一次，并按这一次算: %+v %v", third, err)
	}
	e.clock.Advance(time.Second)
	fourth, err := e.jobs.TriggerCron(e.ctx, id, e.clock.Now())
	if err != nil || fourth == nil || !fourth.Merged || fourth.ID != second.ID {
		t.Fatalf("定时触发也应并进去: %+v %v", fourth, err)
	}
	if rows := e.allRuns(id); len(rows) != 2 {
		t.Fatalf("合并后还是只有两条执行记录: %d", len(rows))
	}
	// 定时触发带的是任务自己的参数（空）：并进去之后按它算
	if row := e.run(second.ID); row.Status != model.RunQueued || row.Param != "" || row.Operator != "" || !row.Triggered.Time.Equal(fourth.Triggered.Time) {
		t.Errorf("在等的那一条应已按最新的一次改过: %+v", row)
	}
	e.tick()
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("上一次没跑完，合并的那条不能发: 已发 %d", n)
	}

	// 上一次跑完：合并的那一条发出去
	if _, _, err := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{Status: model.RunSuccess}); err != nil {
		t.Fatal(err)
	}
	e.tick()
	got := e.exec.delivered()
	if row := e.run(second.ID); row.Status != model.RunRunning || len(got) != 2 || got[1].RunID != second.ID {
		t.Fatalf("上一次跑完后应发出合并的那一条: %+v %+v", row, got)
	}
	// 「并进去了」只在触发那一刻的返回里带着：执行记录列表里看不出这一次是不是并进去的
	if v := runs.ViewOf(third); !v.Merged || v.ID != second.ID {
		t.Errorf("触发的返回里应看得出这一次是并进去的: %+v", v)
	}

	// 排队中的重试不和别的触发合并：失败的登记一条重试，再触发是另一条
	e.reportFailed(second.ID)
	retries := e.runsIn(id, model.RunQueued)
	if len(retries) != 1 || retries[0].Trigger != model.TriggerRetry {
		t.Fatalf("失败应登记一条重试: %+v", retries)
	}
	fifth := e.trigger(id)
	if fifth.Merged || fifth.ID == retries[0].ID || fifth.Status != model.RunQueued {
		t.Fatalf("重试不算在等的那一条，应另排一条: %+v", fifth)
	}
	if rows := e.allRuns(id); len(rows) != 4 {
		t.Fatalf("应有四条执行记录: %d", len(rows))
	}
}

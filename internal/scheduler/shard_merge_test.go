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

// shard 返回一次下发请求中的分片，格式为「片号/总数」。
func shard(r executor.RunRequest) string {
	return strconv.Itoa(r.ShardIndex) + "/" + strconv.Itoa(r.ShardTotal)
}

// beatOther 使另一个模拟执行器上报一次心跳，任务清单为 specs。
func (e *env) beatOther(ex *fakeExecutor, name string, specs ...model.JobSpec) {
	e.t.Helper()
	err := e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{Settings: e.settings(), App: "demo", Address: ex.addr, Name: name, Jobs: specs})
	if err != nil {
		e.t.Fatalf("%s 心跳失败: %v", name, err)
	}
}

// allRuns 返回一个任务的全部执行记录，按触发时间升序。
func (e *env) allRuns(id uint64) []model.JobRun {
	e.t.Helper()
	var rows []model.JobRun
	if err := e.db.Where("job_id = ?", id).Order("triggered, shard_index, id").Find(&rows).Error; err != nil {
		e.t.Fatal(err)
	}
	return rows
}

// runningShards 返回一个任务处于执行中的分片在数据库中的片号。
func (e *env) runningShards(id uint64) []int {
	e.t.Helper()
	var out []int
	for _, r := range e.runsIn(id, model.RunRunning) {
		out = append(out, r.ShardIndex)
	}
	sort.Ints(out)
	return out
}

// goOffline 使一个实例离线：将最近一次心跳时间改为一小时前。
func (e *env) goOffline(address string) {
	e.t.Helper()
	if err := e.db.Model(&model.Instance{}).Where("address = ?", address).Update("last_beat", model.FromTime(e.clock.Now().Add(-time.Hour))).Error; err != nil {
		e.t.Fatal(err)
	}
}

// 分片广播：一次触发后，上报该任务的每个在线实例各执行一份，各带一个分片号；未上报该任务的实例不参与。
func TestShardBroadcast(t *testing.T) {
	e := newEnv(t, true)
	second, third, old := newFakeExecutor(t, "executor-token"), newFakeExecutor(t, "executor-token"), newFakeExecutor(t, "executor-token")
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard, RetryCount: 1}}
	e.beatOther(second, "demo-2", spec)
	e.beatOther(third, "demo-3", spec)
	e.beatOther(old, "demo-0") // 该实例未上报 calc：不向其下发分片
	e.heartbeat(spec)
	id := e.jobID("calc")

	run := e.trigger(id)
	if run.Sharded() || run.Status != model.RunQueued {
		t.Fatalf("创建执行记录时不展开分片，仅为一条排队中的执行: %+v", run)
	}
	e.tick()

	got := map[string]string{}
	for _, ex := range []*fakeExecutor{e.exec, second, third} {
		for _, r := range ex.delivered() {
			got[r.RunID] = shard(r)
		}
	}
	if len(got) != 3 || len(old.delivered()) != 0 {
		t.Fatalf("三个实例应各收到一份，未上报的实例不应收到: %v", got)
	}
	seen := map[string]bool{}
	for _, v := range got {
		seen[v] = true
	}
	if !seen["0/3"] || !seen["1/3"] || !seen["2/3"] {
		t.Fatalf("片号应为 0、1、2，总数为 3: %v", got)
	}
	if got[run.ID] != "0/3" {
		t.Errorf("创建的那条执行记录应改为第 0 片: %v", got)
	}
	rows := e.allRuns(id)
	if len(rows) != 3 {
		t.Fatalf("数据库中应有三条执行记录，每个分片一条: %d", len(rows))
	}
	for i, r := range rows {
		if r.ShardIndex != i || r.ShardTotal != 3 || r.Status != model.RunRunning || r.Trigger != model.TriggerManual || !r.Triggered.Time.Equal(rows[0].Triggered.Time) {
			t.Errorf("第 %d 片不符合预期: %+v", i, r)
		}
		if v := runs.ViewOf(&rows[i]); v.ShardIndex != i || v.ShardTotal != 3 {
			t.Errorf("控制台视图中的第 %d 片不符合预期: %+v", i, v)
		}
	}

	// 阻塞策略为「排队」（默认）：分片仍在执行时再次触发，只创建执行记录、不下发；全部结束后才下发下一批
	next := e.trigger(id)
	e.tick()
	if n := len(e.runsIn(id, model.RunQueued)); n != 1 || e.runCount(id, model.RunRunning) != 3 {
		t.Fatalf("上一批仍在执行，新的一次应等待: 排队 %d，执行中 %d", n, e.runCount(id, model.RunRunning))
	}
	for _, r := range rows {
		if _, _, err := e.runs.Report(e.ctx, r.ID, runs.ReportRequest{Status: model.RunSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	e.tick()
	if idx := e.runningShards(id); len(idx) != 3 || idx[0] != 0 || idx[2] != 2 {
		t.Fatalf("上一批结束后应下发新一批的三个分片: %v", idx)
	}
	if row := e.run(next.ID); row.Status != model.RunRunning || row.ShardIndex != 0 || row.ShardTotal != 3 {
		t.Errorf("新的一次应为新一批的第 0 片: %+v", row)
	}
}

// 某个分片失败后，重试仍为同一分片（片号不变），不会重新展开。
func TestShardRetryKeepsIndex(t *testing.T) {
	e := newEnv(t, true)
	other := newFakeExecutor(t, "executor-token")
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard, RetryCount: 2}}
	e.beatOther(other, "demo-2", spec)
	e.heartbeat(spec)
	id := e.jobID("calc")
	e.trigger(id)
	e.tick()

	// 找到第 1 片，使其失败
	var failed model.JobRun
	for _, r := range e.allRuns(id) {
		if r.ShardIndex == 1 {
			failed = r
		}
	}
	if failed.ID == "" {
		t.Fatal("未找到第 1 片")
	}
	e.reportFailed(failed.ID)
	retries := e.runsIn(id, model.RunQueued)
	if len(retries) != 1 || retries[0].Trigger != model.TriggerRetry || retries[0].ShardIndex != 1 || retries[0].ShardTotal != 2 || retries[0].RetryOf != failed.ID {
		t.Fatalf("重试应为同一分片: %+v", retries)
	}
	// 此期间另一个实例离线：分片总数与片号保持不变，任务代码仍按「第 1 片，共 2 片」处理
	e.goOffline(other.addr)
	e.clock.Advance(time.Second)
	e.tick()
	if row := e.run(retries[0].ID); row.Status != model.RunRunning || row.ShardIndex != 1 || row.ShardTotal != 2 || row.Address != e.exec.addr {
		t.Fatalf("重试应下发到仍在线的实例，片号不变: %+v", row)
	}
	if got := e.exec.delivered(); len(got) != 2 || shard(got[1]) != "1/2" {
		t.Fatalf("执行器收到的重试应带原分片号: %+v", got)
	}
	if got := e.runningShards(id); len(got) != 2 {
		t.Fatalf("重试不应重新展开: 执行中的分片 %v", got)
	}
}

// 仅有一个实例时分片广播只有一个分片：片号 0，总数 1。
func TestShardSingleInstance(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "solo", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}})
	id := e.jobID("solo")
	run := e.trigger(id)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 1 || shard(got[0]) != "0/1" || got[0].RunID != run.ID {
		t.Fatalf("一个实例应为一个分片: %+v", got)
	}
	if rows := e.allRuns(id); len(rows) != 1 || rows[0].ShardIndex != 0 || rows[0].ShardTotal != 1 {
		t.Fatalf("数据库中应只有一条执行记录: %+v", rows)
	}
}

// 无在线实例上报该任务：分片广播无法下发，该次执行以失败结束，不展开。
func TestShardNoInstance(t *testing.T) {
	e := newEnv(t, true)
	spec := model.JobSpec{Name: "calc", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}}
	e.heartbeat(spec)
	e.goOffline(e.exec.addr)
	id := e.jobID("calc")
	run := e.trigger(id)
	e.tick()
	if row := e.run(run.ID); row.Status != model.RunFailed || row.ShardTotal != 0 || !strings.Contains(row.Error, "没有在线的执行器") {
		t.Fatalf("无在线实例时应以失败结束，且不展开: %+v", row)
	}
	if n := len(e.allRuns(id)); n != 1 {
		t.Fatalf("数据库中应只有一条执行记录: %d", n)
	}
}

// 合并：最多一条执行中、一条等待中。已有一条等待中的执行时再次触发，不新建执行记录，该条执行按最新一次触发计算。
func TestMergeStrategy(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "merge", JobDecl: model.JobDecl{BlockStrategy: model.BlockMerge, Cron: "@every 1m", RetryCount: 1}})
	id := e.jobID("merge")

	first := e.trigger(id)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("第一次应立即下发: %+v", row)
	}

	// 有一条执行中、无等待中的执行：再次触发，另创建一条排队等待
	e.clock.Advance(time.Second)
	second := e.trigger(id)
	if second.ID == first.ID || second.Merged || second.Status != model.RunQueued {
		t.Fatalf("仅有执行中的执行时应另创建一条排队: %+v", second)
	}
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunQueued {
		t.Fatalf("上一次仍在执行，排队的这条应继续等待: %+v", row)
	}

	// 已有一条等待中的执行：再次触发（带参数）时合并进去
	e.clock.Advance(time.Second)
	param := "p=3"
	third, err := e.jobs.TriggerNow(e.ctx, id, "admin", &param, false)
	if err != nil || third == nil || !third.Merged || third.ID != second.ID || third.Param != "p=3" || third.Operator != "admin" || !third.Triggered.After(second.Triggered) {
		t.Fatalf("应合并到已在等待的那一次，并按本次触发计算: %+v %v", third, err)
	}
	e.clock.Advance(time.Second)
	fourth, err := e.jobs.TriggerCron(e.ctx, id, e.nextTrigger("merge"))
	if err != nil || fourth == nil || !fourth.Merged || fourth.ID != second.ID {
		t.Fatalf("定时触发也应合并进去: %+v %v", fourth, err)
	}
	if rows := e.allRuns(id); len(rows) != 2 {
		t.Fatalf("合并后应仍只有两条执行记录: %d", len(rows))
	}
	// 定时触发使用任务自身的参数（空）：合并后按该次触发计算
	if row := e.run(second.ID); row.Status != model.RunQueued || row.Param != "" || row.Operator != "" || !row.Triggered.Time.Equal(fourth.Triggered.Time) {
		t.Errorf("等待中的那条执行应已按最新一次触发更新: %+v", row)
	}
	e.tick()
	if n := len(e.exec.delivered()); n != 1 {
		t.Fatalf("上一次未结束，合并的那条不应下发: 已下发 %d", n)
	}

	// 上一次结束：下发合并的那一条
	if _, _, err := e.runs.Report(e.ctx, first.ID, runs.ReportRequest{Status: model.RunSuccess}); err != nil {
		t.Fatal(err)
	}
	e.tick()
	got := e.exec.delivered()
	if row := e.run(second.ID); row.Status != model.RunRunning || len(got) != 2 || got[1].RunID != second.ID {
		t.Fatalf("上一次结束后应下发合并的那一条: %+v %+v", row, got)
	}
	// 「已合并」标记只在触发时的返回值中：执行记录列表中无法看出某次触发是否已合并
	if v := runs.ViewOf(third); !v.Merged || v.ID != second.ID {
		t.Errorf("触发的返回值应表明该次触发已合并: %+v", v)
	}

	// 排队中的重试不与其它触发合并：失败后创建一条重试，再次触发为另一条执行记录
	e.reportFailed(second.ID)
	retries := e.runsIn(id, model.RunQueued)
	if len(retries) != 1 || retries[0].Trigger != model.TriggerRetry {
		t.Fatalf("失败应创建一条重试: %+v", retries)
	}
	fifth := e.trigger(id)
	if fifth.Merged || fifth.ID == retries[0].ID || fifth.Status != model.RunQueued {
		t.Fatalf("重试不视为等待中的那条执行，应另创建一条排队: %+v", fifth)
	}
	if rows := e.allRuns(id); len(rows) != 4 {
		t.Fatalf("应有四条执行记录: %d", len(rows))
	}
}

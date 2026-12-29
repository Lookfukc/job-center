package scheduler

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
)

// runningRow 往库里直接放一条正在执行的记录：发给了 address，租约在 at 就到期了。分片广播的那一片带上片号。
func (e *env) runningRow(jobID uint64, name, address string, at time.Time, shardIndex, shardTotal int) model.JobRun {
	e.t.Helper()
	row := model.JobRun{
		ID: jobs.NewRunID(), JobID: jobID, App: "demo", JobName: name, Trigger: model.TriggerManual,
		Status: model.RunRunning, Address: address,
		Triggered: model.FromTime(at), Started: model.FromTime(at), Lease: model.FromTime(at),
		ShardIndex: shardIndex, ShardTotal: shardTotal,
	}
	if err := e.db.Create(&row).Error; err != nil {
		e.t.Fatal(err)
	}
	e.exec.setStatus(row.ID, model.RunRunning)
	return row
}

// waitUntil 等到 done 为真，最多等 3 秒。
func waitUntil(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !done() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// 看门狗是同时问执行器的：三次执行的租约一起到期，执行器那边应同时收到三个查询。
// 一个一个问的话，执行器连不上时每一次都要等到超时，这一拍会被拖得很长，到点的任务跟着晚触发。
func TestWatchdogAsksInParallel(t *testing.T) {
	e := newEnv(t, true)
	at := e.clock.Now()
	gate := make(chan struct{})
	e.exec.gateStatus(gate)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, e.runningRow(0, "calc", e.exec.addr, at, 0, 0).ID)
	}
	// 三个查询都到了才放行；到两秒还没到齐（是一个一个问的）也放行，好让下面的断言失败，而不是卡住
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for e.exec.statusPeak.Load() < 3 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		close(gate)
	}()
	e.tick()
	if got := e.exec.statusPeak.Load(); got != 3 {
		t.Fatalf("看门狗应同时问这几个执行器，同时在处理的查询应到 3 个，实际最多 %d 个", got)
	}
	for _, id := range ids {
		if row := e.run(id); row.Status != model.RunRunning || !row.Lease.After(model.FromTime(at)) {
			t.Errorf("问过、还在跑的应续上租约: %+v", row)
		}
	}
}

// 「覆盖」要把分片广播里在跑的每一片都顶掉，几十片也一样，并且每一片都通知到执行器。
func TestCoverKillsEveryShard(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "calc", JobDecl: model.JobDecl{BlockStrategy: model.BlockCover, RouteStrategy: model.RouteShard}})
	id := e.jobID("calc")
	at := e.clock.Now()
	const shards = 60
	for i := 0; i < shards; i++ {
		e.runningRow(id, "calc", e.exec.addr, at, i, shards)
	}
	next := e.trigger(id)
	if next.Status != model.RunQueued {
		t.Fatalf("顶掉之后，新的这一次应排在后面: %+v", next)
	}
	if got := e.runsIn(id, model.RunKilled); len(got) != shards {
		t.Errorf("在跑的 %d 片应全部被顶掉，实际 %d 片", shards, len(got))
	}
	if got := e.runsIn(id, model.RunRunning); len(got) != 0 {
		t.Errorf("不应还有在跑的: %d 片", len(got))
	}
	waitUntil(t, func() bool { return len(e.exec.killed()) >= shards })
	if got := e.exec.killed(); len(got) != shards {
		t.Errorf("应通知执行器终止每一片: %d 个通知", len(got))
	}
}

// 同一次执行只展开一遍：两份中心同时当主实例时，后到的那一份不该再展开出几片来。
func TestSplitOnlyOnce(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "calc"})
	id := e.jobID("calc")
	run := e.trigger(id)
	first, err := e.runs.Split(e.ctx, &run, 3)
	if err != nil || len(first) != 3 {
		t.Fatalf("第一次展开应得到 3 片: %d, %v", len(first), err)
	}
	second, err := e.runs.Split(e.ctx, &run, 3)
	if err != nil || len(second) != 0 {
		t.Fatalf("展开过的执行不应再展开: %d, %v", len(second), err)
	}
	rows := e.runsIn(id, model.RunQueued)
	if len(rows) != 3 {
		t.Fatalf("应只有 3 片，实际 %d 条", len(rows))
	}
	seen := map[int]bool{}
	for _, r := range rows {
		if r.ShardTotal != 3 || seen[r.ShardIndex] {
			t.Errorf("片号应是从 0 到 2、各出现一次: %+v", r)
		}
		seen[r.ShardIndex] = true
	}
}

// 两份中心同时当主实例：「排队」的任务排着两次触发，两份各自看过「没有在跑的」之后同时去认领，也只能发出一条。
func TestSerialClaimIsExclusive(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "calc", JobDecl: model.JobDecl{BlockStrategy: model.BlockSerial}})
	id := e.jobID("calc")
	first, second := e.trigger(id), e.trigger(id)

	type outcome struct {
		claimed bool
		err     error
	}
	outcomes := make(chan outcome, 2)
	for _, run := range []model.JobRun{first, second} {
		go func(run model.JobRun) {
			ok, err := e.runs.Claim(e.ctx, run.JobID, run.ID, e.exec.addr, e.clock.Now(), e.clock.Now().Add(time.Minute), true)
			outcomes <- outcome{ok, err}
		}(run)
	}
	claimed := 0
	for i := 0; i < 2; i++ {
		o := <-outcomes
		if o.err != nil {
			t.Fatalf("认领不应出错: %v", o.err)
		}
		if o.claimed {
			claimed++
		}
	}
	if claimed != 1 {
		t.Fatalf("同一个任务上同时只能有一条在执行，实际认领了 %d 条", claimed)
	}
	if got := e.runsIn(id, model.RunRunning); len(got) != 1 {
		t.Errorf("应在执行 1 条，实际 %d 条", len(got))
	}
	if got := e.runsIn(id, model.RunQueued); len(got) != 1 {
		t.Errorf("应还有 1 条在排队，实际 %d 条", len(got))
	}

	// 不是排队的任务不做这个限制：分片广播的任务本来就要同时跑很多条
	e.heartbeat(model.JobSpec{Name: "fan", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}})
	fan := e.trigger(e.jobID("fan"))
	a, b := fan, e.trigger(e.jobID("fan"))
	for _, run := range []model.JobRun{a, b} {
		ok, err := e.runs.Claim(e.ctx, run.JobID, run.ID, e.exec.addr, e.clock.Now(), e.clock.Now().Add(time.Minute), false)
		if err != nil || !ok {
			t.Fatalf("不做限制的认领应成功: %v, %v", ok, err)
		}
	}
}

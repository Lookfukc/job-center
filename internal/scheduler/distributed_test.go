package scheduler

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
)

// runningRow 直接向数据库写入一条执行中的执行记录：下发到 address，租约到期时间为 at。分片广播的分片带片号。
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

// waitUntil 等待至 done 为真，最长等待 3 秒。
func waitUntil(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !done() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

// 看门狗并发查询执行器：三次执行的租约同时到期，执行器应同时收到三个查询。
// 串行查询时，执行器不可达时每次查询都须等待至超时，本拍耗时会显著延长，到点任务随之延迟触发。
func TestWatchdogAsksInParallel(t *testing.T) {
	e := newEnv(t, true)
	at := e.clock.Now()
	gate := make(chan struct{})
	e.exec.gateStatus(gate)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, e.runningRow(0, "calc", e.exec.addr, at, 0, 0).ID)
	}
	// 三个查询全部到达后才放行；两秒后仍未全部到达（串行查询）也放行，使后续断言失败而不是阻塞
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for e.exec.statusPeak.Load() < 3 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		close(gate)
	}()
	e.tick()
	if got := e.exec.statusPeak.Load(); got != 3 {
		t.Fatalf("看门狗应并发查询执行器，并发处理的查询应为 3 个，实际最多 %d 个", got)
	}
	for _, id := range ids {
		if row := e.run(id); row.Status != model.RunRunning || !row.Lease.After(model.FromTime(at)) {
			t.Errorf("已查询且仍在执行的执行应续租: %+v", row)
		}
	}
}

// 「覆盖」须终止分片广播中执行中的每一个分片（数量较多时同样如此），并逐一通知执行器。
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
		t.Fatalf("覆盖后，新的一次应排队等待: %+v", next)
	}
	if got := e.runsIn(id, model.RunKilled); len(got) != shards {
		t.Errorf("执行中的 %d 片应全部被终止，实际 %d 片", shards, len(got))
	}
	if got := e.runsIn(id, model.RunRunning); len(got) != 0 {
		t.Errorf("不应仍有执行中的分片: %d 片", len(got))
	}
	waitUntil(t, func() bool { return len(e.exec.killed()) >= shards })
	if got := e.exec.killed(); len(got) != shards {
		t.Errorf("应通知执行器终止每一个分片: %d 个通知", len(got))
	}
}

// 同一次执行只展开一次：两个中心实例同时为主实例时，后到的一方不应再次展开分片。
func TestSplitOnlyOnce(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "calc"})
	id := e.jobID("calc")
	run := e.trigger(id)
	first, err := e.runs.Split(e.ctx, &run, 3)
	if err != nil || len(first) != 3 {
		t.Fatalf("第一次展开应得到 3 个分片: %d, %v", len(first), err)
	}
	second, err := e.runs.Split(e.ctx, &run, 3)
	if err != nil || len(second) != 0 {
		t.Fatalf("已展开的执行不应再次展开: %d, %v", len(second), err)
	}
	rows := e.runsIn(id, model.RunQueued)
	if len(rows) != 3 {
		t.Fatalf("应只有 3 个分片，实际 %d 条", len(rows))
	}
	seen := map[int]bool{}
	for _, r := range rows {
		if r.ShardTotal != 3 || seen[r.ShardIndex] {
			t.Errorf("片号应为 0 到 2、各出现一次: %+v", r)
		}
		seen[r.ShardIndex] = true
	}
}

// 两个中心实例同时为主实例：阻塞策略为「排队」的任务有两次排队中的触发，双方各自确认「无执行中的执行」后同时认领，至多下发一条。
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
			t.Fatalf("认领不应返回错误: %v", o.err)
		}
		if o.claimed {
			claimed++
		}
	}
	if claimed != 1 {
		t.Fatalf("同一任务同时只能有一条执行，实际认领 %d 条", claimed)
	}
	if got := e.runsIn(id, model.RunRunning); len(got) != 1 {
		t.Errorf("应有 1 条执行中，实际 %d 条", len(got))
	}
	if got := e.runsIn(id, model.RunQueued); len(got) != 1 {
		t.Errorf("应仍有 1 条排队中，实际 %d 条", len(got))
	}

	// 阻塞策略非「排队」的任务不受此限制：分片广播的任务本身需要多条同时执行
	e.heartbeat(model.JobSpec{Name: "fan", JobDecl: model.JobDecl{RouteStrategy: model.RouteShard}})
	fan := e.trigger(e.jobID("fan"))
	a, b := fan, e.trigger(e.jobID("fan"))
	for _, run := range []model.JobRun{a, b} {
		ok, err := e.runs.Claim(e.ctx, run.JobID, run.ID, e.exec.addr, e.clock.Now(), e.clock.Now().Add(time.Minute), false)
		if err != nil || !ok {
			t.Fatalf("不受限制的认领应成功: %v, %v", ok, err)
		}
	}
}

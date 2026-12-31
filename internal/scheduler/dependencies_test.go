package scheduler

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
)

// triggerDeps 手动触发一次，并要求本次执行成功后处理它的下游依赖。
func (e *env) triggerDeps(id uint64) model.JobRun {
	e.t.Helper()
	run, err := e.jobs.TriggerNow(e.ctx, id, "admin", nil, true)
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

func (e *env) setUpstream(id uint64, upstream ...uint64) {
	e.t.Helper()
	if _, err := e.jobs.Update(e.ctx, id, jobs.UpdateRequest{Upstream: jobs.JobIDs(upstream)}); err != nil {
		e.t.Fatalf("配置上游依赖失败: %v", err)
	}
}

// 调度主实例在每一拍处理依赖：上游执行成功后，下游任务被触发并在同一拍下发。
func TestSchedulerTriggersDownstreamAfterUpstreamSuccess(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "u"}, model.JobSpec{Name: "d"})
	u, d := e.jobID("u"), e.jobID("d")
	e.setUpstream(d, u)

	up := e.triggerDeps(u)
	e.tick()
	if got := e.exec.delivered(); len(got) != 1 || got[0].JobName != "u" {
		t.Fatalf("应只下发上游: %+v", got)
	}
	if _, applied, err := e.runs.Report(e.ctx, up.ID, runs.ReportRequest{Status: model.RunSuccess}); !applied || err != nil {
		t.Fatalf("上游结果上报应被采纳: applied=%v err=%v", applied, err)
	}
	e.clock.Advance(time.Second)
	e.tick()
	got := e.exec.delivered()
	if len(got) != 2 || got[1].JobName != "d" {
		t.Fatalf("上游成功后下游应被触发并下发: %+v", got)
	}
	down := e.run(got[1].RunID)
	if down.Trigger != model.TriggerDep || down.DepRunID != up.ID || !down.Propagate || down.Status != model.RunRunning {
		t.Fatalf("下游的执行记录不正确: %+v", down)
	}

	// 默认的手动执行不触发下游
	again := e.trigger(u)
	e.tick()
	e.runs.Report(e.ctx, again.ID, runs.ReportRequest{Status: model.RunSuccess})
	e.runs.Report(e.ctx, down.ID, runs.ReportRequest{Status: model.RunSuccess})
	e.clock.Advance(time.Second)
	e.tick()
	if got := e.exec.delivered(); len(got) != 3 {
		t.Fatalf("默认的手动执行不应触发下游，下游自身也没有下游: %+v", got)
	}
	if e.runCount(d, model.RunQueued) != 0 {
		t.Error("下游不应有新的排队中的执行")
	}
}

// 上游失败时，all 模式的下游记一条已跳过的执行，不下发。
func TestSchedulerSkipsDownstreamAfterUpstreamFailure(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "u"}, model.JobSpec{Name: "d"})
	u, d := e.jobID("u"), e.jobID("d")
	e.setUpstream(d, u)

	up := e.triggerDeps(u)
	e.tick()
	e.reportFailed(up.ID)
	e.clock.Advance(time.Second)
	e.tick()
	rows := e.runsIn(d, model.RunSkipped)
	if len(rows) != 1 || rows[0].Trigger != model.TriggerDep || rows[0].Error != "上游未成功：u" || rows[0].DepRunID != up.ID {
		t.Fatalf("上游失败时应为下游记一条已跳过的执行: %+v", rows)
	}
	if got := e.exec.delivered(); len(got) != 1 {
		t.Fatalf("已跳过的执行不应下发: %+v", got)
	}
}

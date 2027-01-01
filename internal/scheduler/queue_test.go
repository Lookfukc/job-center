package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
)

// 「排队」的任务前一次一直不结束时，后面排着的那条不会一直等下去：排到 10 分钟就跳过，并写明原因。
func TestQueuedTooLongIsSkipped(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "slow", JobDecl: model.JobDecl{Cron: "@every 1m"}})
	id := e.jobID("slow")

	first := e.trigger(id)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("第一次应立即下发: %+v", row)
	}
	e.clock.Advance(time.Minute)
	second := e.trigger(id)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunQueued {
		t.Fatalf("上一次仍在执行，这一条应排队等待: %+v", row)
	}

	// 排队 9 分钟：还在等
	e.clock.Advance(9 * time.Minute)
	e.tick()
	if row := e.run(second.ID); row.Status != model.RunQueued {
		t.Fatalf("排队不满 10 分钟不应跳过: %+v", row)
	}

	// 排满 10 分钟：跳过
	e.clock.Advance(time.Minute + time.Second)
	e.tick()
	row := e.run(second.ID)
	if row.Status != model.RunSkipped || row.Error != jobs.StaleQueuedReason || row.Finished.IsZero() {
		t.Fatalf("排队超过 10 分钟应跳过并写明原因: %+v", row)
	}
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("正在执行的那一条不受影响: %+v", row)
	}
	if got := e.exec.delivered(); len(got) != 1 {
		t.Fatalf("被跳过的执行不应下发: 已下发 %d", len(got))
	}
}

// 一个「排队」的任务积压了几百条等待的执行时，别的任务的执行照常下发。
func TestBlockedJobDoesNotStarveOthers(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(
		model.JobSpec{Name: "stuck", JobDecl: model.JobDecl{Cron: "@every 1m"}},
		model.JobSpec{Name: "quick", JobDecl: model.JobDecl{Cron: "@every 1m"}},
	)
	stuck, quick := e.jobID("stuck"), e.jobID("quick")

	first := e.trigger(stuck)
	e.tick()
	if row := e.run(first.ID); row.Status != model.RunRunning {
		t.Fatalf("第一次应立即下发: %+v", row)
	}
	// 这个任务后面排着 520 条（超过一页 500 条），都排在别的任务前面
	now := e.clock.Now()
	rows := make([]model.JobRun, 0, 520)
	for i := 0; i < 520; i++ {
		rows = append(rows, model.JobRun{
			ID: fmt.Sprintf("wait-%03d", i), JobID: stuck, App: "demo", JobName: "stuck",
			Trigger: model.TriggerCron, Status: model.RunQueued, Triggered: model.FromTime(now),
		})
	}
	if err := e.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Second)
	other := e.trigger(quick)

	e.tick()
	if row := e.run(other.ID); row.Status != model.RunRunning {
		t.Fatalf("积压的排队执行不应挡住别的任务: %+v", row)
	}
	var waiting int64
	if err := e.db.Model(&model.JobRun{}).Where("job_id = ? AND status = ?", stuck, model.RunQueued).Count(&waiting).Error; err != nil {
		t.Fatal(err)
	}
	if waiting != 520 {
		t.Fatalf("卡住的任务只应下发第一条，其余 520 条继续排队，现为 %d", waiting)
	}
	if got := e.exec.delivered(); len(got) != 2 {
		t.Fatalf("应只下发两条: 已下发 %d", len(got))
	}
}

// 租约不超过 5 分钟：设了很长超时的执行，执行器挂掉后不用等到超时就能被发现；超时短的照超时算。
func TestLeaseCappedAtFiveMinutes(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(
		model.JobSpec{Name: "day", JobDecl: model.JobDecl{Cron: "@every 1m", TimeoutSec: 86400}},
		model.JobSpec{Name: "short", JobDecl: model.JobDecl{Cron: "@every 1m", TimeoutSec: 60}},
	)
	long, short := e.trigger(e.jobID("day")), e.trigger(e.jobID("short"))
	e.tick()

	now := e.clock.Now()
	if row := e.run(long.ID); row.Status != model.RunRunning || !row.Lease.Time.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("超时 24 小时的执行，租约应为 5 分钟: %+v", e.run(long.ID))
	}
	if row := e.run(short.ID); row.Status != model.RunRunning || !row.Lease.Time.Equal(now.Add(90*time.Second)) {
		t.Fatalf("超时 60 秒的执行，租约应为超时加 30 秒: %+v", e.run(short.ID))
	}
}

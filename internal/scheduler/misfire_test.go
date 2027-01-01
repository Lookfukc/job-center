package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// runTotal 返回一个任务的执行记录总数（不分状态）。
func (e *env) runTotal(id uint64) int64 {
	e.t.Helper()
	var n int64
	if err := e.db.Model(&model.JobRun{}).Where("job_id = ?", id).Count(&n).Error; err != nil {
		e.t.Fatal(err)
	}
	return n
}

// 到点时调度中心不在运行（电脑睡眠、停机）：恢复后迟到的这一次不补跑，不生成执行记录，下一次触发按恢复后的时间重新计算。
// 只迟到几分钟的（中心短暂重启）照常执行。
func TestMissedScheduleIsNotCaughtUp(t *testing.T) {
	e := newEnv(t, true)
	e.heartbeat(model.JobSpec{Name: "tick", JobDecl: model.JobDecl{Cron: "@every 1m"}})
	id := e.jobID("tick")
	e.tick()

	// 睡了 8 个小时后恢复
	e.clock.Advance(8 * time.Hour)
	e.tick()
	if n := e.runTotal(id); n != 0 {
		t.Fatalf("停机期间错过的不应补跑，现有 %d 条执行记录", n)
	}
	now := e.clock.Now()
	next := e.nextTrigger("tick")
	if !next.After(now) || next.Sub(now) > time.Minute {
		t.Fatalf("下一次触发时刻应在恢复后一分钟内: 现在 %v，下一次 %v", now, next)
	}

	// 中心短暂重启，晚了 2 分钟：照常执行；执行器早已离线，这次执行在下发时记为失败。
	e.clock.Advance(next.Sub(now) + 2*time.Minute)
	e.tick()
	rows := e.runsIn(id, model.RunFailed)
	if n := e.runTotal(id); n != 1 || len(rows) != 1 {
		t.Fatalf("迟到不久应照常执行一次: 共 %d 条，失败 %d 条", n, len(rows))
	}
	if !strings.Contains(rows[0].Error, "没有在线的执行器") {
		t.Fatalf("执行器离线时应注明原因，现为 %q", rows[0].Error)
	}
}

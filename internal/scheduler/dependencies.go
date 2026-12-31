package scheduler

import (
	"context"
	"time"

	"github.com/Lookfukc/job-center/internal/jobs"
)

// dependencies 处理已结束的执行对下游任务的影响：触发依赖它的下游任务，或在上游未成功时为 all 模式的下游记「已跳过」的执行。
// 与其它步骤相同，仅在调度主实例上执行，位于下发之前：本拍触发的下游执行随后下发。
func (s *Scheduler) dependencies(ctx context.Context, now time.Time) {
	if _, err := s.jobs.ProcessDependencies(ctx, now, jobs.DepBatch); err != nil {
		s.log.Warn("处理任务依赖失败", "err", err)
	}
}

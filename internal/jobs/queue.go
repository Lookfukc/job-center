package jobs

import (
	"context"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// StaleQueuedReason 写在排队过久被跳过的执行上。
const StaleQueuedReason = "排队超过 10 分钟，已跳过"

// StaleQueued 返回「排队」策略下排队过久的执行的编号，按触发时刻从早到晚，最多 limit 条。
//
// 排队中的执行要等同一任务前一次执行结束才下发。前一次卡住时，后面排队的越积越多。
// 和到点没补跑用同一个时限 misfireGrace：触发生成了、排队超过它还没轮到的不再执行。
// 只管「排队」策略：「合并」只留一条在等，等再久也只跑一次，跳掉反而丢触发。手动执行、重试只要在排队，同样照此办。
func (s *Service) StaleQueued(ctx context.Context, now time.Time, limit int) ([]string, error) {
	var ids []string
	err := s.db.WithContext(ctx).Model(&model.JobRun{}).
		Where("status = ? AND shard_total = 0 AND triggered < ?", model.RunQueued, model.FromTime(now.Add(-misfireGrace))).
		Where("job_id IN (?)", s.db.Model(&model.Job{}).Select("id").
			Where("block_strategy IN ?", []string{model.BlockSerial, ""})).
		Order("triggered, id").Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

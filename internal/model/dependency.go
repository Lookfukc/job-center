package model

// JobDependency 是依赖关系中的一条边：UpstreamID 所指的任务（上游）的一次执行满足下游的依赖条件后，
// 触发 DownstreamID 所指的任务（下游）。
//
// ConsumedRunID 与 ConsumedTrigger 记录该上游最近一次已被下游消费的成功执行：
// 上游存在触发时刻晚于 ConsumedTrigger 的成功执行时，称这条边有「未消费的成功执行」。
// 执行编号是随机串，本身没有先后，执行记录还会按保留天数清理，因此比较先后须依赖触发时刻，而不是编号。
// 两者都为零值表示这条边尚未消费过。
type JobDependency struct {
	ID              uint64 `gorm:"primaryKey"`
	App             string `gorm:"size:63;index;not null"`
	DownstreamID    uint64 `gorm:"uniqueIndex:idx_job_dependencies_pair,priority:1;not null"`
	UpstreamID      uint64 `gorm:"uniqueIndex:idx_job_dependencies_pair,priority:2;index;not null"`
	ConsumedRunID   string `gorm:"size:32;not null;default:''"`
	ConsumedTrigger Time   `gorm:"type:bigint;not null"`
	Created         Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储任务依赖关系的表。
func (JobDependency) TableName() string { return "job_dependencies" }

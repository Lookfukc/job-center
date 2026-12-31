package model

// 报表定时发送在操作日志中使用的模块名和操作名，以及设置所在行的 ID（整个中心仅一份设置）。
const (
	ModuleReport     = "report"
	OpSend           = "send"
	ReportScheduleID = 1
)

// ReportSchedule 是报表定时发送的设置行。整个中心仅一份，ID 固定为 1，Value 为设置的 JSON 文本。
// NextAt 为下一次发送时刻，未启用时为零值；LastSentAt、LastError 为最近一次发送（定时或手动）的结果。
type ReportSchedule struct {
	ID         int64  `gorm:"primaryKey"`
	Value      string `gorm:"type:text;not null"`
	NextAt     Time   `gorm:"type:bigint;not null;index"`
	LastSentAt Time   `gorm:"type:bigint;not null"`
	LastError  string `gorm:"type:text"`
	Updated    Time   `gorm:"type:bigint;not null"`
}

// TableName 返回表名。
func (ReportSchedule) TableName() string { return "report_schedules" }

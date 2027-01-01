package model

// AlertSetting 是「告警设置」页保存的内容。整个中心只有一行（编号固定为 1），设置按原值存储为 JSON。
type AlertSetting struct {
	ID      int64  `gorm:"primaryKey"`
	Value   string `gorm:"type:text"`
	Updated Time   `gorm:"not null"`
}

func (AlertSetting) TableName() string { return "alert_settings" }

// AlertEvent 是一条告警记录：发生异常时创建，发送成功或发送失败后不再修改。
type AlertEvent struct {
	ID        int64  `gorm:"primaryKey"`
	Kind      string `gorm:"size:16;not null;index"`            // fail：任务失败；recover：任务恢复；offline：执行器全部离线；online：执行器恢复在线
	Subject   string `gorm:"size:191;not null;index"`           // 告警对象：job:<编号> 或 app:<应用名>
	App       string `gorm:"size:63;not null;default:'';index"` // 告警对象所属的应用；普通用户只能看到被授权应用的告警
	Title     string `gorm:"size:255;not null"`
	Text      string `gorm:"type:text"`
	Status    string `gorm:"size:16;not null;index"` // pending：待发送；sent：已发送；failed：发送失败
	Error     string `gorm:"type:text"`              // 最近一次发送失败的原因
	Attempts  int    `gorm:"not null;default:0"`     // 发送尝试次数
	NextAt    Time   `gorm:"not null;index"`         // 下一次尝试发送的时刻
	Recovered bool   `gorm:"not null;default:false"` // 该告警之后是否已恢复
	Created   Time   `gorm:"not null;index"`         // 告警发生的时刻
	Sent      Time   `gorm:"not null"`
	TZ        string `gorm:"size:64;not null;default:''"` // 正文时刻使用的时区（应用自身的时区）
}

func (AlertEvent) TableName() string { return "alert_events" }

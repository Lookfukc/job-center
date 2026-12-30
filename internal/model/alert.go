package model

// AlertSetting 是「告警设置」页保存下来的东西。整个中心只有一行（编号固定是 1），设置原样存成 JSON。
type AlertSetting struct {
	ID      int64  `gorm:"primaryKey"`
	Value   string `gorm:"type:text"`
	Updated Time   `gorm:"not null"`
}

func (AlertSetting) TableName() string { return "alert_settings" }

// AlertEvent 是一条告警：出事了记一条，发出去（或者发送失败）之后不再改。
type AlertEvent struct {
	ID        int64  `gorm:"primaryKey"`
	Kind      string `gorm:"size:16;not null;index"`  // fail：任务失败；recover：任务恢复；offline：执行器全部离线；online：执行器恢复在线
	Subject   string `gorm:"size:191;not null;index"` // 是哪一件事：job:<编号> 或者 app:<应用名>
	Title     string `gorm:"size:255;not null"`
	Text      string `gorm:"type:text"`
	Status    string `gorm:"size:16;not null;index"` // pending：待发送；sent：已发送；failed：发送失败
	Error     string `gorm:"type:text"`              // 最近一次发送失败的原因
	Attempts  int    `gorm:"not null;default:0"`     // 试过几次
	NextAt    Time   `gorm:"not null;index"`         // 下一次尝试发送的时刻
	Recovered bool   `gorm:"not null;default:false"` // 这件事之后有没有恢复过
	Created   Time   `gorm:"not null;index"`         // 出事的时刻
	Sent      Time   `gorm:"not null"`
	TZ        string `gorm:"size:64;not null;default:''"` // 正文里的时刻按哪个时区写的（这个应用自己的时区）
}

func (AlertEvent) TableName() string { return "alert_events" }

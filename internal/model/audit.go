package model

// AuditLog 是控制台上的一条操作记录：谁、什么时候、从哪个地址、做了什么、对谁做的。
type AuditLog struct {
	ID       uint64 `gorm:"primaryKey" json:"id"`
	AdminID  uint64 `gorm:"not null;index" json:"-"`
	UserName string `gorm:"size:63;not null;index" json:"userName"`
	Action   string `gorm:"size:64;not null" json:"action"`
	Detail   string `gorm:"type:text" json:"detail"`
	IP       string `gorm:"size:64" json:"ip"`
	Created  Time   `gorm:"not null;index" json:"createdAt"`
}

func (AuditLog) TableName() string { return "audit_logs" }

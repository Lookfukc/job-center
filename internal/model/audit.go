package model

// 操作日志的模块：与控制台页面名称一致。
const (
	ModuleAuth     = "auth"     // 用户：登录、修改密码
	ModuleUser     = "user"     // 用户管理
	ModuleJob      = "job"      // 任务
	ModuleRun      = "run"      // 执行记录
	ModuleExecutor = "executor" // 执行器
	ModuleAlert    = "alert"    // 告警设置
)

// 操作日志的操作类型
const (
	OpLogin    = "login"    // 登录
	OpPassword = "password" // 修改密码
	OpCreate   = "create"   // 新增
	OpUpdate   = "update"   // 修改
	OpDelete   = "delete"   // 删除
	OpEnable   = "enable"   // 启用
	OpDisable  = "disable"  // 停用
	OpRun      = "run"      // 执行
	OpKill     = "kill"     // 终止
	OpDownload = "download" // 下载
	OpExport   = "export"   // 导出
	OpRevert   = "revert"   // 恢复默认设置
	OpRemove   = "remove"   // 移除
	OpCleanup  = "cleanup"  // 清理
	OpTest     = "test"     // 发送测试消息
)

// OperationLog 是一条操作日志：记录操作人、时间、来源地址、接口、请求参数和结果。
type OperationLog struct {
	ID          uint64 `gorm:"primaryKey" json:"id"`
	UserID      uint64 `gorm:"not null;default:0" json:"userId"` // 操作人的编号；登录失败时为 0
	UserName    string `gorm:"size:63;not null;index" json:"userName"`
	Module      string `gorm:"size:32;not null" json:"module"`
	Operation   string `gorm:"size:32;not null" json:"operation"`
	Description string `gorm:"size:255;not null" json:"description"` // 一句话描述，如「新建用户 ops」
	Method      string `gorm:"size:10;not null" json:"method"`
	Path        string `gorm:"size:255;not null" json:"path"`
	Params      string `gorm:"type:text" json:"-"` // 请求参数（JSON）；密码、密钥等字段脱敏
	Status      int    `gorm:"not null;default:200;index" json:"status"`
	Error       string `gorm:"type:text" json:"errorMsg"` // 失败原因
	IP          string `gorm:"size:64;not null" json:"ip"`
	CostMs      int64  `gorm:"not null;default:0" json:"costMs"` // 耗时（毫秒）
	Created     Time   `gorm:"not null;index" json:"createdAt"`
	App         string `gorm:"size:63;not null;default:'';index" json:"app"` // 操作涉及的应用；不涉及具体应用时为空
}

func (OperationLog) TableName() string { return "operation_logs" }

// LegacyAuditLog 是 0.6.x 的操作日志表。0.7.0 起改用 operation_logs 并删除该表，原有记录不迁移。
type LegacyAuditLog struct {
	ID uint64 `gorm:"primaryKey"`
}

func (LegacyAuditLog) TableName() string { return "audit_logs" }

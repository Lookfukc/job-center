// Package model 定义 job-center 的数据库对象、任务设置的结构以及各处的取值范围。
package model

// Admin 是可登录控制台的用户。
//
// 管理员拥有全部权限；普通用户按选中的功能（Permissions）和选中的应用（Apps）授权，两列均存储 JSON 数组。
// Role 为空表示由旧版本升级而来的用户，视为管理员，启动时补齐角色。
type Admin struct {
	ID           uint64 `gorm:"primaryKey"`
	Username     string `gorm:"size:63;uniqueIndex;not null"` // 统一小写存储
	PasswordHash string `gorm:"size:100;not null"`            // bcrypt
	Role         string `gorm:"size:16;not null;default:''"`
	// 以下两列存储 JSON 数组。允许为空、不带默认值：MySQL 不允许 text 列有默认值，否则建表和补列均会失败；读出的空值为空串
	Permissions string `gorm:"type:text"`
	Apps        string `gorm:"type:text"`
	Enabled     bool   `gorm:"not null;default:true"`
	Created     Time   `gorm:"type:bigint;not null"`
	Updated     Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储用户的表。
func (Admin) TableName() string { return "admins" }

// 会话的种类：访问令牌用于调用接口，刷新令牌仅用于换取新的一对令牌。
const (
	KindAccess  = "access"
	KindRefresh = "refresh"
)

// Session 是已发放的一个令牌。
//
// 数据库只存储令牌的摘要：令牌原文只发送给浏览器，不写入数据库；即使数据库泄露，也无法据此调用接口。
type Session struct {
	TokenHash string `gorm:"size:64;primaryKey"` // 令牌的 SHA-256（十六进制）
	AdminID   uint64 `gorm:"index;not null"`
	Kind      string `gorm:"size:8;not null"` // access 或 refresh
	Pair      string `gorm:"size:64"`         // 与该令牌一同发放的另一个令牌的摘要：注销时据此作废
	IP        string `gorm:"size:64"`         // 获取该令牌的登录或刷新请求的来源地址，仅用于展示
	Expires   Time   `gorm:"type:bigint;index;not null"`
	Created   Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储会话的表。
func (Session) TableName() string { return "sessions" }

// Instance 是一个执行器实例（进程）：定时向中心上报心跳，接收中心下发的调度指令。
type Instance struct {
	ID         uint64 `gorm:"primaryKey"`
	App        string `gorm:"size:63;uniqueIndex:idx_instances_app_address;not null"`  // 执行器所属的应用
	Address    string `gorm:"size:255;uniqueIndex:idx_instances_app_address;not null"` // 执行器接收调度指令的地址，host:port
	Name       string `gorm:"size:63"`                                                 // 执行器自定义的名称，仅用于展示
	Version    string `gorm:"size:64"`                                                 // 执行器程序版本，仅用于展示
	Jobs       string `gorm:"type:text"`                                               // 上报的任务清单：JSON 数组，每项为一个 JobSpec
	Registered Time   `gorm:"type:bigint;not null"`                                    // 第一次注册的时刻
	LastBeat   Time   `gorm:"type:bigint;index;not null"`                              // 最近一次心跳的时刻
}

// TableName 是存储执行器实例的表。
func (Instance) TableName() string { return "instances" }

// AppSetting 是应用的设置，由执行器随心跳上报（自动注册、时区、保留天数）。
type AppSetting struct {
	App           string `gorm:"size:63;primaryKey"`
	AutoCreate    bool   `gorm:"not null"`         // 执行器上报未注册的任务时自动注册
	Timezone      string `gorm:"size:64;not null"` // 定时表达式使用的时区；空为 UTC
	RetentionDays int    `gorm:"not null"`         // 执行记录和日志的保留天数；-1 为永久保留
	Updated       Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储应用设置的表。
func (AppSetting) TableName() string { return "app_settings" }

// Job 是一个任务：在代码中声明或在控制台手动注册的一项定时执行工作。
//
// 任务设置来自两处：代码中的声明（Decl）和控制台修改的项（Overrides）。
// 实际生效的是两者叠加的结果，已计算并存储在前面的各列中（Cron、TimeoutSec 等），调度器和控制台直接读取这些列。
type Job struct {
	ID               uint64 `gorm:"primaryKey"`
	App              string `gorm:"size:63;uniqueIndex:idx_jobs_app_name;not null"`
	Name             string `gorm:"size:63;uniqueIndex:idx_jobs_app_name;not null"` // 代码中的任务名
	FromCode         bool   `gorm:"not null"`                                       // 代码中声明的任务（控制台手动注册的为 false）。仅此类任务在代码中删除后标记为 Missing
	Title            string `gorm:"size:127;not null"`
	Description      string `gorm:"type:text"`
	Param            string `gorm:"type:text"`                   // 执行时传给任务的参数
	Cron             string `gorm:"size:127;not null"`           // 空：不定时执行，仅支持手动执行
	TimeoutSec       int    `gorm:"not null"`                    // 单次执行的最长秒数，0：不限制
	BlockStrategy    string `gorm:"size:16;not null"`            // 上一次执行尚未结束时的处理策略
	RouteStrategy    string `gorm:"size:16;not null"`            // 选择下发目标实例的策略
	RetryCount       int    `gorm:"not null"`                    // 失败后的最大重试次数
	RetryIntervalSec int    `gorm:"not null"`                    // 每次重试前的等待秒数
	DepMode          string `gorm:"size:8;not null;default:all"` // 上游依赖的触发方式：all（全部上游成功）或 any（任一上游成功）；没有上游时不生效
	Enabled          bool   `gorm:"not null"`                    // 停用后既不定时执行，也不支持手动执行
	Missing          bool   `gorm:"not null"`                    // 代码中声明过、但应用在线的执行器都不再上报（通常为代码中已删除）：不再定时执行
	NextTrigger      Time   `gorm:"type:bigint;index"`           // 下一次定时触发的时刻；不定时执行或已停用时为零值
	LastTrigger      Time   `gorm:"type:bigint"`                 // 最近一次触发（定时或手动）的时刻
	Decl             string `gorm:"type:text"`                   // 代码中声明的设置，JobDecl 的 JSON；无代码声明时为 {}
	Overrides        string `gorm:"type:text"`                   // 控制台修改的项，JobOverrides 的 JSON；只存储与代码声明不同的项
	Created          Time   `gorm:"type:bigint;not null"`
	Updated          Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储任务的表。
func (Job) TableName() string { return "jobs" }

// 上游依赖的触发方式（Job.DepMode）。
const (
	DepAll = "all" // 全部上游各有一次成功执行后才触发
	DepAny = "any" // 任一上游有一次成功执行就触发
)

// ValidDepMode 判断取值是否为合法的依赖触发方式。
func ValidDepMode(mode string) bool {
	return mode == DepAll || mode == DepAny
}

// ParseSettings 解析任务的代码声明和控制台修改的项。
func (j *Job) ParseSettings() (JobDecl, JobOverrides, error) {
	decl, err := ParseDecl(j.Decl)
	if err != nil {
		return decl, JobOverrides{}, err
	}
	overrides, err := ParseOverrides(j.Overrides)
	return decl, overrides, err
}

// Effective 返回任务实际生效的设置（未填充默认值的原始叠加结果）。
func (j *Job) Effective() (JobDecl, error) {
	decl, overrides, err := j.ParseSettings()
	if err != nil {
		return decl, err
	}
	return Effective(decl, overrides), nil
}

// 触发一次执行的原因。
const (
	TriggerCron   = "cron"   // 到达定时时间
	TriggerManual = "manual" // 在控制台手动执行
	TriggerRetry  = "retry"  // 上一次失败后的重试
	TriggerDep    = "dep"    // 上游任务的一次执行满足依赖条件
)

// 一次执行的状态。
const (
	RunQueued  = "queued"  // 已创建执行记录，尚未下发
	RunRunning = "running" // 已下发给执行器，正在执行
	RunSuccess = "success"
	RunFailed  = "failed"
	RunKilled  = "killed"  // 超时或人工终止
	RunLost    = "lost"    // 执行该记录的实例失联，结果未知
	RunSkipped = "skipped" // 未执行：被阻塞策略丢弃，或任务已停用
)

// RunFinal 判断 status 是否为终态；终态的执行不再变化。
func RunFinal(status string) bool {
	switch status {
	case RunSuccess, RunFailed, RunKilled, RunLost, RunSkipped:
		return true
	}
	return false
}

// FinalStatuses 返回全部终态。
func FinalStatuses() []string {
	return []string{RunSuccess, RunFailed, RunKilled, RunLost, RunSkipped}
}

// JobRun 是一条执行记录。每次重试各占一行，RetryOf 指向被重试的那一次执行。
//
// 应用名和任务名各存储一份：任务从数据库删除后，其执行记录仍可按名称检索。
type JobRun struct {
	ID         string `gorm:"size:32;primaryKey"` // runId，创建执行记录时生成，回调、日志、终止指令均以此定位
	JobID      uint64 `gorm:"index:idx_job_runs_job_trigger,priority:1;index:idx_job_runs_job_prop,priority:1;index:idx_job_runs_job_status,priority:1;not null"`
	App        string `gorm:"size:63;index;not null"`
	JobName    string `gorm:"size:63;not null"`
	Trigger    string `gorm:"size:8;not null"` // cron、manual、retry 或 dep
	Attempt    int    `gorm:"not null"`        // 0 为首次执行，1、2… 为第几次重试
	RetryOf    string `gorm:"size:32"`         // 被重试的执行记录 ID
	Status     string `gorm:"size:16;index;index:idx_job_runs_job_status,priority:2;not null"`
	Address    string `gorm:"size:255"` // 下发到的实例地址
	Param      string `gorm:"type:text"`
	TimeoutSec int    `gorm:"not null"`
	Operator   string `gorm:"size:63"`                                                                                                       // 手动执行的用户
	Triggered  Time   `gorm:"type:bigint;index;index:idx_job_runs_job_trigger,priority:2;index:idx_job_runs_job_status,priority:3;not null"` // 创建执行记录的时刻
	Started    Time   `gorm:"type:bigint;not null"`                                                                                          // 执行器上报的开始时刻
	Finished   Time   `gorm:"type:bigint;not null"`                                                                                          // 结束时刻
	Lease      Time   `gorm:"type:bigint;index"`                                                                                             // 看门狗的租约到期时刻：超过该时刻仍无结果时向执行器查询
	Result     string `gorm:"type:text"`                                                                                                     // 执行器上报的结果摘要
	Error      string `gorm:"type:text"`                                                                                                     // 失败原因
	ShardIndex int    `gorm:"not null;default:0"`                                                                                            // 分片广播时的分片序号，从 0 开始；非分片执行为 0
	ShardTotal int    `gorm:"not null;default:0"`                                                                                            // 分片广播时的总分片数；非分片执行为 0

	// 依赖关系的三个列。DepRunID 是依赖触发时满足依赖条件的那一次上游执行，其余情况为空。
	// Propagate 表示本次执行结束后是否处理它的下游依赖：定时触发、失败重试、依赖触发的执行为 true；
	// 手动执行默认为 false，调用方可以选择为 true。
	// DepDone 表示本次执行的下游依赖已处理完毕：仅 Propagate 为 true 且已结束的执行会被处理，每条执行只处理一次。
	DepRunID  string `gorm:"size:32;not null;default:''"`
	Propagate bool   `gorm:"index:idx_job_runs_job_prop,priority:2;not null;default:false"`
	DepDone   bool   `gorm:"index:idx_job_runs_job_prop,priority:3;not null;default:false"`

	// Merged 表示本次触发未新建执行记录，而是合并到已在排队的那一次（阻塞策略为「合并」）。不存储到数据库。
	Merged bool `gorm:"-" json:"merged,omitempty"`
}

// Sharded 判断本次执行是否为分片广播中的一个分片。
func (r *JobRun) Sharded() bool { return r.ShardTotal > 0 }

// TableName 是存储执行记录的表。
func (JobRun) TableName() string { return "job_runs" }

// RunLog 是执行日志的一行。执行器分批上报日志，每批追加若干行。
type RunLog struct {
	Seq     uint64 `gorm:"primaryKey"` // 自增编号；查询「某一行之后的日志」时作为游标
	RunID   string `gorm:"size:32;index;not null"`
	At      Time   `gorm:"type:bigint;not null"` // 执行器写入该行的时刻
	Level   string `gorm:"size:8;not null"`      // debug、info、warn、error
	Message string `gorm:"type:text"`
}

// TableName 是存储执行日志的表。
func (RunLog) TableName() string { return "run_logs" }

// Lock 是带过期时间的锁。中心多实例部署时，定时调度、修改表结构等操作仅可由一个实例执行，
// 由获得锁的实例执行；持有者须在过期前续期，否则锁会被其他实例获取。
type Lock struct {
	Name    string `gorm:"size:63;primaryKey"`
	Holder  string `gorm:"size:127;not null"`
	Expires Time   `gorm:"type:bigint;not null"`
}

// TableName 是存储锁的表。
func (Lock) TableName() string { return "locks" }

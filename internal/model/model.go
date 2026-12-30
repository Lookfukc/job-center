// Package model 定义 job-center 存进数据库的对象、任务设置的写法，以及各处的取值范围。
package model

// Admin 是能登录控制台的账号。
//
// 角色是管理员的什么都能做；普通用户按勾了的功能（Permissions）和勾了的应用（Apps）来，两栏里存的是 JSON 数组。
// Role 为空的是老版本升级上来的账号，按管理员算，启动时会给它补上。
type Admin struct {
	ID           uint64 `gorm:"primaryKey"`
	Username     string `gorm:"size:63;uniqueIndex;not null"` // 一律小写
	PasswordHash string `gorm:"size:100;not null"`            // bcrypt
	Role         string `gorm:"size:16;not null;default:''"`
	// 下面两栏存的是 JSON 数组。允许为空、不带默认值：MySQL 不允许 text 列有默认值，带上的话建表和补列都会失败；读出来空值就是空串
	Permissions string `gorm:"type:text"`
	Apps        string `gorm:"type:text"`
	Enabled     bool   `gorm:"not null;default:true"`
	Created     Time   `gorm:"type:bigint;not null"`
	Updated     Time   `gorm:"type:bigint;not null"`
}

// TableName 是存账号的表。
func (Admin) TableName() string { return "admins" }

// 会话的种类：访问令牌用来调接口，刷新令牌只用来换一对新的令牌。
const (
	KindAccess  = "access"
	KindRefresh = "refresh"
)

// Session 是发出去的一个登录令牌。
//
// 库里只存令牌的摘要：令牌原文只发给浏览器，不落库；拿到数据库的人也没法拿它来调接口。
type Session struct {
	TokenHash string `gorm:"size:64;primaryKey"` // 令牌的 SHA-256（十六进制）
	AdminID   uint64 `gorm:"index;not null"`
	Kind      string `gorm:"size:8;not null"` // access 或 refresh
	Pair      string `gorm:"size:64"`         // 和它一起发出来的另一半令牌的摘要：注销时顺着它把另一半也作废
	IP        string `gorm:"size:64"`         // 拿到这个令牌的那次登录或刷新来自哪个地址，只用于展示
	Expires   Time   `gorm:"type:bigint;index;not null"`
	Created   Time   `gorm:"type:bigint;not null"`
}

// TableName 是存会话的表。
func (Session) TableName() string { return "sessions" }

// Instance 是一个执行器进程：它定时向中心报心跳，中心的调度指令发给它。
type Instance struct {
	ID         uint64 `gorm:"primaryKey"`
	App        string `gorm:"size:63;uniqueIndex:idx_instances_app_address;not null"`  // 执行器所属的应用
	Address    string `gorm:"size:255;uniqueIndex:idx_instances_app_address;not null"` // 执行器接收调度指令的地址，host:port
	Name       string `gorm:"size:63"`                                                 // 执行器给自己起的名字，只用于展示
	Version    string `gorm:"size:64"`                                                 // 执行器程序的版本，只用于展示
	Jobs       string `gorm:"type:text"`                                               // 上报的任务清单：JSON 数组，每一项是一个 JobSpec
	Registered Time   `gorm:"type:bigint;not null"`                                    // 第一次注册的时刻
	LastBeat   Time   `gorm:"type:bigint;index;not null"`                              // 最近一次心跳的时刻
}

// TableName 是存执行器实例的表。
func (Instance) TableName() string { return "instances" }

// AppSetting 是一个应用的设置，由它的执行器随心跳报上来（自动建档、时区、保留天数）。
type AppSetting struct {
	App           string `gorm:"size:63;primaryKey"`
	AutoCreate    bool   `gorm:"not null"`         // 执行器上报了库里没有的任务时自动建档
	Timezone      string `gorm:"size:64;not null"` // 定时表达式按哪个时区算；空是 UTC
	RetentionDays int    `gorm:"not null"`         // 执行记录和日志保留几天；-1 是永久保留
	Updated       Time   `gorm:"type:bigint;not null"`
}

// TableName 是存应用设置的表。
func (AppSetting) TableName() string { return "app_settings" }

// Job 是一个任务：代码里声明、或者页面上手动登记的一项定时执行的工作。
//
// 一项任务的设置来自两处：代码里的声明（Decl）和页面上改过的项（Overrides）。
// 生效的是两者叠起来的结果，已经算好写在前面的各列里（Cron、TimeoutSec 等），调度和页面都直接读它们。
type Job struct {
	ID               uint64 `gorm:"primaryKey"`
	App              string `gorm:"size:63;uniqueIndex:idx_jobs_app_name;not null"`
	Name             string `gorm:"size:63;uniqueIndex:idx_jobs_app_name;not null"` // 代码里的任务名
	FromCode         bool   `gorm:"not null"`                                       // 代码里声明的任务（页面上手动登记的是 false）。只有这类任务会在代码里删掉之后被标成 Missing
	Title            string `gorm:"size:127;not null"`
	Description      string `gorm:"type:text"`
	Param            string `gorm:"type:text"`         // 执行时传给任务的参数
	Cron             string `gorm:"size:127;not null"` // 空：不定时执行，只能手动执行
	TimeoutSec       int    `gorm:"not null"`          // 单次执行的最长秒数，0：不限制
	BlockStrategy    string `gorm:"size:16;not null"`  // 上一次还没跑完时怎么办
	RouteStrategy    string `gorm:"size:16;not null"`  // 发给应用下的哪个实例
	RetryCount       int    `gorm:"not null"`          // 失败后最多重试几次
	RetryIntervalSec int    `gorm:"not null"`          // 每次重试前等多少秒
	Enabled          bool   `gorm:"not null"`          // 停用后既不定时执行，也不能手动执行
	Missing          bool   `gorm:"not null"`          // 代码里声明过、但应用在线的执行器都不再上报它（多半是代码里删掉了）：不再定时执行
	NextTrigger      Time   `gorm:"type:bigint;index"` // 下一次定时触发的时刻；不定时执行或已停用时是零值
	LastTrigger      Time   `gorm:"type:bigint"`       // 最近一次触发（定时或手动）的时刻
	Decl             string `gorm:"type:text"`         // 代码里声明的设置，JobDecl 的 JSON；没有代码声明是 {}
	Overrides        string `gorm:"type:text"`         // 页面上改过的项，JobOverrides 的 JSON；只存和代码声明不同的项
	Created          Time   `gorm:"type:bigint;not null"`
	Updated          Time   `gorm:"type:bigint;not null"`
}

// TableName 是存任务的表。
func (Job) TableName() string { return "jobs" }

// ParseSettings 读出任务的代码声明和页面上改过的项。
func (j *Job) ParseSettings() (JobDecl, JobOverrides, error) {
	decl, err := ParseDecl(j.Decl)
	if err != nil {
		return decl, JobOverrides{}, err
	}
	overrides, err := ParseOverrides(j.Overrides)
	return decl, overrides, err
}

// Effective 返回任务实际生效的设置（没有填默认值的原始叠加结果）。
func (j *Job) Effective() (JobDecl, error) {
	decl, overrides, err := j.ParseSettings()
	if err != nil {
		return decl, err
	}
	return Effective(decl, overrides), nil
}

// 触发一次执行的原因。
const (
	TriggerCron   = "cron"   // 到了定时时间
	TriggerManual = "manual" // 在页面上点了「立即执行」
	TriggerRetry  = "retry"  // 上一次失败后的重试
)

// 一次执行的状态。
const (
	RunQueued  = "queued"  // 已登记，还没发出去
	RunRunning = "running" // 已发给执行器，正在执行
	RunSuccess = "success"
	RunFailed  = "failed"
	RunKilled  = "killed"  // 超时或者人工终止
	RunLost    = "lost"    // 执行它的实例失联，结果不明
	RunSkipped = "skipped" // 没有执行：被阻塞策略丢掉，或者任务已停用
)

// RunFinal 说明 status 是不是终态：到了终态的执行不会再变。
func RunFinal(status string) bool {
	switch status {
	case RunSuccess, RunFailed, RunKilled, RunLost, RunSkipped:
		return true
	}
	return false
}

// FinalStatuses 是所有结束状态。
func FinalStatuses() []string {
	return []string{RunSuccess, RunFailed, RunKilled, RunLost, RunSkipped}
}

// JobRun 是一次执行。重试的每一次各占一行，RetryOf 指向它重试的那一次。
//
// 应用名和任务名各存一份：任务从库里删掉以后，它的执行记录还能按名字找回来。
type JobRun struct {
	ID         string `gorm:"size:32;primaryKey"` // runId，登记时生成，回调、日志、终止指令都靠它对上
	JobID      uint64 `gorm:"index:idx_job_runs_job_trigger,priority:1;not null"`
	App        string `gorm:"size:63;index;not null"`
	JobName    string `gorm:"size:63;not null"`
	Trigger    string `gorm:"size:8;not null"` // cron、manual 或 retry
	Attempt    int    `gorm:"not null"`        // 0 是第一次，1、2… 是第几次重试
	RetryOf    string `gorm:"size:32"`         // 重试自哪一次执行
	Status     string `gorm:"size:16;index;not null"`
	Address    string `gorm:"size:255"` // 发给了哪个实例
	Param      string `gorm:"type:text"`
	TimeoutSec int    `gorm:"not null"`
	Operator   string `gorm:"size:63"`                                                              // 手动执行的管理员
	Triggered  Time   `gorm:"type:bigint;index;index:idx_job_runs_job_trigger,priority:2;not null"` // 登记的时刻
	Started    Time   `gorm:"type:bigint;not null"`                                                 // 执行器报的开始时刻
	Finished   Time   `gorm:"type:bigint;not null"`                                                 // 结束的时刻
	Lease      Time   `gorm:"type:bigint;index"`                                                    // 看门狗的租约到期时刻：过了它还没有结果，就要去问执行器
	Result     string `gorm:"type:text"`                                                            // 执行器报的结果摘要
	Error      string `gorm:"type:text"`                                                            // 失败原因
	ShardIndex int    `gorm:"not null;default:0"`                                                   // 分片广播时这一片是第几片，从 0 数；不是分片的执行是 0
	ShardTotal int    `gorm:"not null;default:0"`                                                   // 分片广播时一共分成几片；不是分片的执行是 0

	// Merged 说明这一次触发没有新建执行，而是并进了已经在等的那一次（阻塞策略是「合并」）。不存库。
	Merged bool `gorm:"-" json:"merged,omitempty"`
}

// Sharded 说明这次执行是不是分片广播里的一片。
func (r *JobRun) Sharded() bool { return r.ShardTotal > 0 }

// TableName 是存执行记录的表。
func (JobRun) TableName() string { return "job_runs" }

// RunLog 是执行日志的一行。执行器把日志分批报上来，每批追加几行。
type RunLog struct {
	Seq     uint64 `gorm:"primaryKey"` // 自增编号；取「某一行之后的日志」时拿它当游标
	RunID   string `gorm:"size:32;index;not null"`
	At      Time   `gorm:"type:bigint;not null"` // 执行器写下这一行的时间
	Level   string `gorm:"size:8;not null"`      // debug、info、warn、error
	Message string `gorm:"type:text"`
}

// TableName 是存执行日志的表。
func (RunLog) TableName() string { return "run_logs" }

// Lock 是一把带过期时间的锁。中心同时跑着两个实例时，定时调度、改表结构这些只能有一个实例来做，
// 谁拿到锁谁做；持有者要赶在过期之前续期，不然锁会被别的实例拿走。
type Lock struct {
	Name    string `gorm:"size:63;primaryKey"`
	Holder  string `gorm:"size:127;not null"`
	Expires Time   `gorm:"type:bigint;not null"`
}

// TableName 是存锁的表。
func (Lock) TableName() string { return "locks" }

// Package jobcenter 是 job-center 调度中心的 Go 执行器 SDK。
//
// SDK 嵌入业务程序，负责三件事：按间隔向调度中心上报心跳（附带程序中声明的任务清单）；
// 接收中心下发的执行并在后台运行任务方法；将执行过程中的日志和最终结果上报给中心。
//
// 接入一个程序只需三步：
//
//	exe, err := jobcenter.New(jobcenter.Config{
//		Center: "http://job-center:8080",
//		App:    "orders",
//		Token:  "执行器令牌",
//		Address: ":9700",
//	})
//	if err != nil {
//		log.Fatal(err)
//	}
//	exe.MustRegister(jobcenter.Job{
//		Name: "cleanup",
//		Cron: "0 3 * * *",
//		Run: func(ctx context.Context) (string, error) {
//			jobcenter.Logger(ctx).Info("开始清理")
//			return "清理完毕", nil
//		},
//	})
//	log.Fatal(exe.Run())
//
// 任务在代码中声明（名称、定时表达式、超时、重试等），随心跳上报给中心。之后可在控制台修改这些设置，
// 修改过的项不再跟随代码中的值，直到在控制台撤销。协议全文见仓库中的 docs/protocol.md。
package jobcenter

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // 将时区数据库编译进程序：镜像中不存在 /usr/share/zoneinfo 时仍可识别配置中的 timezone
	"unicode"
)

// DefaultAddress 是执行器默认监听的地址。
const DefaultAddress = ":9700"

// TokenHeader 是承载执行器令牌的请求头，中心发给执行器、执行器发给中心均使用该请求头。
const TokenHeader = "X-Job-Center-Token"

// ConfigFromEnv 读取的环境变量：前三项必填，其余未设置时使用默认值。
const (
	EnvServer    = "JOB_CENTER_SERVER"             // 调度中心地址，必填
	EnvApp       = "JOB_CENTER_APP"                // 应用名，必填
	EnvToken     = "JOB_CENTER_EXECUTOR_TOKEN"     // 执行器令牌，必填，与中心的 executor_token 相同
	EnvAddress   = "JOB_CENTER_EXECUTOR_ADDRESS"   // 监听地址，默认 :9700
	EnvAdvertise = "JOB_CENTER_EXECUTOR_ADVERTISE" // 中心回调本执行器的 host:port，默认按监听地址推断
	EnvName      = "JOB_CENTER_INSTANCE_NAME"      // 实例名，默认为主机名
	EnvVersion   = "JOB_CENTER_APP_VERSION"        // 业务程序版本，仅用于显示

	// 以下三项是应用在中心侧的设置，随每次心跳上报。同一应用的各实例必须配置为相同的值：
	// 中心以最后收到的一次心跳为准。
	EnvAutoCreate    = "JOB_CENTER_AUTO_CREATE"    // 上报的任务自动注册，默认 false
	EnvTimezone      = "JOB_CENTER_TIMEZONE"       // 应用的定时表达式所用的时区，默认 UTC
	EnvRetentionDays = "JOB_CENTER_RETENTION_DAYS" // 中心保留该应用执行记录的天数，默认 30；-1 表示永久保留

	// 以下三项只在本程序内生效，不上报给中心。
	EnvLogLevel      = "JOB_CENTER_LOG_LEVEL"       // 任务日志发送到中心的最低级别：debug、info、warn、error，默认 info
	EnvMaxReportSize = "JOB_CENTER_MAX_REPORT_SIZE" // 单次推送日志、上报结果的请求体上限的数值，默认 1
	EnvMaxReportUnit = "JOB_CENTER_MAX_REPORT_UNIT" // 该上限的单位：KB 或 MB，不区分大小写，默认 MB
)

// 默认值
const (
	defaultHeartbeat    = 30 * time.Second // 中心未指定心跳间隔时使用
	defaultShutdownWait = 10 * time.Second // 退出时等待运行中任务的最长时间
	defaultRetention    = 30               // 未设置时中心保留执行记录的天数
)

// UnitKB、UnitMB 是请求体上限（Config.MaxReportSize）的单位；DefaultMaxReportSize、DefaultMaxReportUnit 是未设置时的
// 数值与单位，即默认上限 1048576 字节（1 MB）；MinReportBytes、MaxReportBytes 是该上限换算为字节数后的取值范围。
const (
	UnitKB = "KB" // 1024 字节
	UnitMB = "MB" // 1048576 字节

	DefaultMaxReportSize = 1      // 未设置时的数值
	DefaultMaxReportUnit = UnitMB // 未设置时的单位

	MinReportBytes = 64 << 10 // 下限 65536（64 KB）
	MaxReportBytes = 16 << 20 // 上限 16777216（16 MB）：中心一侧的限制，超过时中心会拒收
)

// retryHeartbeat 是心跳上报失败后的重试间隔。测试中会调短该值。
var retryHeartbeat = 10 * time.Second

// Config 是执行器的配置。
type Config struct {
	Center string // 调度中心地址，如 http://job-center:8080
	App    string // 应用名：字母、数字、点、下划线、连字符，1–63 位，点不能连续出现或放在首尾。同一程序的各实例使用相同的名称。
	Token  string // 执行器令牌，与中心的 executor_token 相同

	Address   string // 执行器的监听地址；为空时使用 DefaultAddress
	Advertise string // 中心回调本执行器的 host:port；为空时按 Address 推断，见 New 的说明
	Name      string // 实例名，仅用于显示；为空时使用主机名
	Version   string // 业务程序版本，仅用于显示

	// ShutdownTimeout 是退出时等待运行中任务的最长时间。超时仍未结束的任务按失败上报给中心
	//（原因注明执行器关闭），中心按任务的重试设置处理。默认 10 秒。
	ShutdownTimeout time.Duration

	// 以下三项是应用在中心侧的设置，随每次心跳上报给中心，可在控制台查看和修改。
	// 同一应用的各实例必须配置为相同的值：中心以最后收到的一次心跳为准。

	// AutoCreate 表示执行器上报的任务在中心尚不存在时，由中心自动注册。未开启时须在控制台逐个创建。
	AutoCreate bool
	// Timezone 是应用的定时表达式所用的时区（如 Asia/Shanghai）。为空表示 UTC。
	Timezone string
	// RetentionDays 是中心保留该应用执行记录和日志的天数，到期后自动清理。0 使用默认的 30 天，-1 表示永久保留。
	RetentionDays int

	// LogLevel 是任务日志发送到中心的最低级别：debug、info、warn、error。为空表示 info。
	// 该设置只在本程序内过滤日志，不上报给中心。
	LogLevel string

	// MaxReportSize 是单次向中心推送日志、上报结果时请求体上限的数值，单位由 MaxReportUnit 指定：日志特别多时按这个大小分批推送。
	// 与单位的乘积须在 65536–16777216（64KB–16MB）之间，16 MB 是中心一侧的限制，超了中心会拒收。
	// 0 表示未设置，使用默认值 1。只在本程序内生效，不上报给中心。
	MaxReportSize int
	// MaxReportUnit 是 MaxReportSize 的单位：KB 或 MB，不区分大小写；为空表示未设置，使用默认的 MB。
	MaxReportUnit string

	// Disabled 为 true 时关闭执行器，对应配置项 enabled: false：不连接中心、不监听端口，注册的任务不生效。
	// New 对此配置返回错误；包级 Run、Start、Attach 仍等待至程序退出后返回。
	Disabled bool

	Logger *slog.Logger // SDK 自身的日志器；为空时使用 slog.Default()

	// 环境变量中的布尔值、数字格式非法时先记录原文，New 时连同变量名一并报出；
	// 请求体上限的数值与单位同样先记录原文，由 New 解析，并优先于代码中设置的值
	rawAutoCreate    string
	rawRetentionDays string
	rawLogLevel      string
	rawMaxReportSize string // JOB_CENTER_MAX_REPORT_SIZE 的原文
	rawMaxReportUnit string // JOB_CENTER_MAX_REPORT_UNIT 的原文
	// 请求体上限的数值、单位来自环境变量或配置文件时在此记录其名字，New 报错时使用；
	// 为空表示由代码设置，报错时使用字段名
	maxReportSizeName string
	maxReportUnitName string
	minLevel          slog.Level // LogLevel 对应的 slog 级别，由 New 计算
	reportBytes       int        // MaxReportSize × MaxReportUnit 换算的字节数，由 New 计算
}

// ConfigFromEnv 从环境变量读取配置，未设置的项留空（由 New 填充默认值）。
//
//	cfg := jobcenter.ConfigFromEnv()
//	exe, err := jobcenter.New(cfg)
//
// 配置写在程序自身的配置文件中时，使用 ConfigFromMap 从对应的配置段读取；两者同时提供时，环境变量优先。
func ConfigFromEnv() Config {
	c := Config{
		Center:    strings.TrimSpace(os.Getenv(EnvServer)),
		App:       strings.TrimSpace(os.Getenv(EnvApp)),
		Token:     strings.TrimSpace(os.Getenv(EnvToken)),
		Address:   strings.TrimSpace(os.Getenv(EnvAddress)),
		Advertise: strings.TrimSpace(os.Getenv(EnvAdvertise)),
		Name:      strings.TrimSpace(os.Getenv(EnvName)),
		Version:   strings.TrimSpace(os.Getenv(EnvVersion)),
	}
	if v, ok := envValue(EnvAutoCreate); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			c.AutoCreate = b
		} else {
			c.rawAutoCreate = v
		}
	}
	if v, ok := envValue(EnvTimezone); ok {
		c.Timezone = v
	}
	if v, ok := envValue(EnvRetentionDays); ok {
		if n, err := strconv.Atoi(v); err == nil {
			c.RetentionDays = n
		} else {
			c.rawRetentionDays = v
		}
	}
	if v, ok := envValue(EnvLogLevel); ok {
		if validLogLevel(strings.ToLower(v)) {
			c.LogLevel = v
		} else {
			c.rawLogLevel = v
		}
	}
	if v, ok := envValue(EnvMaxReportSize); ok {
		c.rawMaxReportSize, c.maxReportSizeName = v, EnvMaxReportSize
	}
	if v, ok := envValue(EnvMaxReportUnit); ok {
		c.rawMaxReportUnit, c.maxReportUnitName = v, EnvMaxReportUnit
	}
	return c
}

// envValue 读取一个环境变量：未设置或仅含空白时均视为未设置。
func envValue(name string) (string, bool) {
	v := strings.TrimSpace(os.Getenv(name))
	return v, v != ""
}

// validLogLevel 判断 s 是否为受支持的日志级别（s 须先转为小写）。
func validLogLevel(s string) bool {
	switch s {
	case "debug", "info", "warn", "error":
		return true
	}
	return false
}

// normalize 填充默认值并校验各项配置。
func (c *Config) normalize() error {
	c.Center = strings.TrimRight(strings.TrimSpace(c.Center), "/")
	if c.Center == "" {
		return errors.New("调度中心地址（Config.Center）不能为空，如 http://job-center:8080")
	}
	u, err := url.Parse(c.Center)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("调度中心地址 %q 不合法：应为 http://主机:端口 形式", c.Center)
	}

	c.App = strings.TrimSpace(c.App)
	if !validName(c.App) {
		return fmt.Errorf("应用名 %q 不合法：应由字母、数字、点、下划线、连字符组成，长度 1–63 位，点不能连续出现或放在首尾", c.App)
	}

	c.Token = strings.TrimSpace(c.Token)
	if c.Token == "" {
		return errors.New("执行器令牌（Config.Token）不能为空：须与中心的 executor_token 相同")
	}
	if strings.ContainsFunc(c.Token, unicode.IsSpace) {
		return errors.New("执行器令牌不能包含空白字符")
	}

	// 环境变量中的布尔值、数字格式非法：连同变量名一并报出
	if c.rawAutoCreate != "" {
		return fmt.Errorf("%s 取值非法：%q（应为 true 或 false）", EnvAutoCreate, c.rawAutoCreate)
	}
	if c.rawRetentionDays != "" {
		return fmt.Errorf("%s 取值非法：%q（应为 1–3650 的天数，-1 表示永久保留）", EnvRetentionDays, c.rawRetentionDays)
	}
	if c.rawLogLevel != "" {
		return fmt.Errorf("%s 取值非法：%q（可选 debug、info、warn、error）", EnvLogLevel, c.rawLogLevel)
	}
	// 请求体上限：环境变量中的数值、单位优先于代码中设置的值，数值在此解析，格式非法时连同变量名一并报出
	if c.rawMaxReportSize != "" {
		n, err := strconv.Atoi(c.rawMaxReportSize)
		if err != nil {
			return badReportNumber(EnvMaxReportSize, strconv.Quote(c.rawMaxReportSize))
		}
		c.MaxReportSize = n
	}
	if c.rawMaxReportUnit != "" {
		c.MaxReportUnit = c.rawMaxReportUnit
	}
	c.Timezone = strings.TrimSpace(c.Timezone)
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return fmt.Errorf("时区 %q 无法识别：应为 Asia/Shanghai 等合法时区名", c.Timezone)
		}
	}
	if c.RetentionDays == 0 {
		c.RetentionDays = defaultRetention
	}
	if c.RetentionDays < -1 || c.RetentionDays > 3650 {
		return fmt.Errorf("Config.RetentionDays 取值非法：%d，应为 -1（永久保留）或 1–3650", c.RetentionDays)
	}
	// 请求体上限：单位为空、数值为 0 均表示未设置，由 checkReportLimit 填充默认值；
	// 报错时按来源称呼：环境变量名、配置项名，由代码设置时为字段名
	sizeName, unitName := c.maxReportSizeName, c.maxReportUnitName
	if sizeName == "" {
		sizeName = "Config.MaxReportSize"
	}
	if unitName == "" {
		unitName = "Config.MaxReportUnit"
	}
	limit, err := checkReportLimit(sizeName, unitName, c.MaxReportSize, c.MaxReportUnit)
	if err != nil {
		return err
	}
	c.MaxReportSize, c.MaxReportUnit, c.reportBytes = limit.size, limit.unit, int(limit.bytes)
	switch c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel)); c.LogLevel {
	case "":
		c.LogLevel, c.minLevel = "info", slog.LevelInfo
	case "debug":
		c.minLevel = slog.LevelDebug
	case "info":
		c.minLevel = slog.LevelInfo
	case "warn":
		c.minLevel = slog.LevelWarn
	case "error":
		c.minLevel = slog.LevelError
	default:
		return fmt.Errorf("日志级别 %q 无法识别：可选 debug、info、warn、error", c.LogLevel)
	}

	c.Address = strings.TrimSpace(c.Address)
	if c.Address == "" {
		c.Address = DefaultAddress
	}
	if _, _, err := net.SplitHostPort(c.Address); err != nil {
		return fmt.Errorf("监听地址 %q 不合法：应为 :9700 或 0.0.0.0:9700 形式", c.Address)
	}

	c.Advertise = strings.TrimSpace(c.Advertise)
	// 为空时不校验：监听所有网卡（未指定主机或 0.0.0.0）时由 New 选择一块网卡补全
	if c.Advertise != "" {
		if host, _, err := net.SplitHostPort(c.Advertise); err != nil || host == "" {
			return fmt.Errorf("Config.Advertise %q 不合法：应为中心可访问的 host:port", c.Advertise)
		}
	}

	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		if host, err := os.Hostname(); err == nil {
			c.Name = host
		}
	}
	if c.ShutdownTimeout < 0 {
		return fmt.Errorf("Config.ShutdownTimeout 不能为负数：%s", c.ShutdownTimeout)
	}
	if c.ShutdownTimeout == 0 {
		c.ShutdownTimeout = defaultShutdownWait
	}
	return nil
}

// validName 校验应用名、任务名，规则与中心一致。点不能连续出现，也不能放在开头和结尾：
// a..b、.a、a. 这类名字容易看错，也不像 Java 包名和类名的写法。
func validName(name string) bool {
	if len(name) == 0 || len(name) > 63 || name[0] == '.' || name[len(name)-1] == '.' || strings.Contains(name, "..") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// validRunID 检查中心下发的执行编号能否安全地放入 URL 路径：中心生成的编号为 32 位十六进制，
// 此处仅要求由字母、数字、下划线、连字符组成，以便自行编号的程序使用本 SDK。
func validRunID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// formatTime 将时间格式化为中心要求的 RFC 3339 格式。
func formatTime(t time.Time) string { return t.Format(time.RFC3339Nano) }

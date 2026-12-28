// Package jobcenter 是 job-center 调度中心的 Go 执行器 SDK。
//
// 它嵌在业务程序里做三件事：按间隔向调度中心报心跳（带上这个程序声明的任务清单）、
// 接收中心下发的一次执行并在后台跑任务方法、把执行过程中的日志和最终结果报给中心。
//
// 接入一个程序只需要三步：
//
//	exe, err := jobcenter.New(jobcenter.Config{
//		Center: "http://job-center:8080",
//		App:    "orders",
//		Token:  "执行器接入令牌",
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
// 任务写在代码里（名字、定时表达式、超时、重试……），随心跳报给中心。之后在中心的页面上可以改这些设置，
// 改过的项不再跟代码走，直到在页面上撤掉。协议全文见仓库里的 docs/protocol.md。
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
	_ "time/tzdata" // 把时区数据库编进程序：镜像里没有 /usr/share/zoneinfo 时，配置里的 timezone 照样认得
	"unicode"
)

// DefaultAddress 是执行器默认监听的地址。
const DefaultAddress = ":9700"

// TokenHeader 是执行器接入令牌所在的请求头，中心发给执行器、执行器发给中心都是它。
const TokenHeader = "X-Job-Center-Token"

// ConfigFromEnv 读的环境变量。前三项必填，其余不写用默认值。
const (
	EnvServer    = "JOB_CENTER_SERVER"             // 调度中心地址，必填
	EnvApp       = "JOB_CENTER_APP"                // 应用名，必填
	EnvToken     = "JOB_CENTER_EXECUTOR_TOKEN"     // 执行器接入令牌，必填，和中心的 executor_token 是同一个值
	EnvAddress   = "JOB_CENTER_EXECUTOR_ADDRESS"   // 监听地址，默认 :9700
	EnvAdvertise = "JOB_CENTER_EXECUTOR_ADVERTISE" // 中心回调本执行器用的 host:port，默认按监听地址推断
	EnvName      = "JOB_CENTER_INSTANCE_NAME"      // 实例名，默认主机名
	EnvVersion   = "JOB_CENTER_APP_VERSION"        // 业务程序的版本，只用来显示

	// 下面四项是这个应用在中心那边的设置，随每次心跳报上去。同一个应用的几个实例要写成一样的值：
	// 中心按最后收到的那一次心跳算。
	EnvAutoCreate    = "JOB_CENTER_AUTO_CREATE"    // 上报的任务自动建档，默认 false
	EnvTimezone      = "JOB_CENTER_TIMEZONE"       // 这个应用的定时表达式按哪个时区算，默认 UTC
	EnvRetentionDays = "JOB_CENTER_RETENTION_DAYS" // 中心给这个应用的执行记录留多少天，默认 30；-1 一直留着
	EnvLogLevel      = "JOB_CENTER_LOG_LEVEL"      // 任务执行时的日志报哪些级别到中心：debug、info、warn、error，默认 info
)

// 默认值。
const (
	defaultHeartbeat    = 30 * time.Second // 中心没说多久报一次心跳时用
	defaultShutdownWait = 10 * time.Second // 退出时最多等正在跑的任务多久
	defaultRetention    = 30               // 没写时中心的执行记录留多少天
)

// retryHeartbeat 是报心跳失败后隔多久再试。测试会把它调短。
var retryHeartbeat = 10 * time.Second

// Config 是执行器的配置。
type Config struct {
	Center string // 调度中心的地址，如 http://job-center:8080
	App    string // 应用名：字母、数字、点、下划线、连字符，1–63 位。同一个程序的几个实例用同一个名字
	Token  string // 执行器接入令牌，和中心的 executor_token 是同一个值

	Address   string // 执行器监听的地址；空则用 DefaultAddress
	Advertise string // 中心回调本执行器用的 host:port；空则按 Address 推断，见 New 的说明
	Name      string // 实例名，只用来显示；空则用主机名
	Version   string // 业务程序的版本，只用来显示

	// ShutdownTimeout 是退出时最多等正在跑的任务多久。过了还没跑完的任务按失败报给中心
	//（原因写明是执行器关闭），中心会按任务的重试设置处理。默认 10 秒。
	ShutdownTimeout time.Duration

	// 下面四项是这个应用在调度中心那边的设置，随每次心跳报给中心，在中心的页面上也看得到、改得了。
	// 同一个应用的几个实例要写成一样的值：中心按最后收到的那一次心跳算。

	// AutoCreate：执行器上报了、而中心里还没有档案的任务，由中心自动建档。没开时要在页面上逐个点「创建」
	AutoCreate bool
	// Timezone：这个应用的定时表达式按哪个时区算（Asia/Shanghai 这样的时区名）。空表示 UTC
	Timezone string
	// RetentionDays：中心给这个应用的执行记录和日志留多少天，到期自动清掉。0 用默认的 30 天，-1 一直留着
	RetentionDays int
	// LogLevel：任务执行过程中的日志报哪些级别到中心：debug、info、warn、error 及更严重的。空表示 info
	LogLevel string

	// Disabled 关掉执行器，对应配置里的 enabled: false：不连中心、不监听端口，登记的任务不生效。
	// New 对这样的配置返回错误；包级的 Run、Start、Attach 照样等到程序退出再返回。
	Disabled bool

	Logger *slog.Logger // SDK 自己的日志；空则用 slog.Default()

	// 环境变量里的布尔、数字写错时先记下原文，New 的时候连变量名一起报出来
	rawAutoCreate    string
	rawRetentionDays string
	rawLogLevel      string
	minLevel         slog.Level // LogLevel 对应的 slog 级别，New 的时候算出来
}

// ConfigFromEnv 从环境变量读配置，没设的项留空（交给 New 填默认值）。
//
//	cfg := jobcenter.ConfigFromEnv()
//	exe, err := jobcenter.New(cfg)
//
// 配置写在程序自己的配置文件里时，用 ConfigFromMap 从那一段里取；两样都给了的地方，环境变量优先。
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
	return c
}

// envValue 读一个环境变量：没设、或者只有空白，都当作没设。
func envValue(name string) (string, bool) {
	v := strings.TrimSpace(os.Getenv(name))
	return v, v != ""
}

// validLogLevel 说明 s 是不是认识的日志级别（要先用小写）。
func validLogLevel(s string) bool {
	switch s {
	case "debug", "info", "warn", "error":
		return true
	}
	return false
}

// normalize 填默认值并检查各项合不合法。
func (c *Config) normalize() error {
	c.Center = strings.TrimRight(strings.TrimSpace(c.Center), "/")
	if c.Center == "" {
		return errors.New("调度中心地址（Config.Center）不能为空，如 http://job-center:8080")
	}
	u, err := url.Parse(c.Center)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("调度中心地址 %q 不合法（写成 http://主机:端口）", c.Center)
	}

	c.App = strings.TrimSpace(c.App)
	if !validName(c.App) {
		return fmt.Errorf("应用名 %q 不合法（字母、数字、点、下划线、连字符，1–63 位）", c.App)
	}

	c.Token = strings.TrimSpace(c.Token)
	if c.Token == "" {
		return errors.New("执行器接入令牌（Config.Token）不能为空，要和中心的 executor_token 是同一个值")
	}
	if strings.ContainsFunc(c.Token, unicode.IsSpace) {
		return errors.New("执行器接入令牌不能包含空白字符")
	}

	// 环境变量里的布尔、数字写错了：连变量名一起报
	if c.rawAutoCreate != "" {
		return fmt.Errorf("%s 取值非法: %q（写 true 或者 false）", EnvAutoCreate, c.rawAutoCreate)
	}
	if c.rawRetentionDays != "" {
		return fmt.Errorf("%s 取值非法: %q（写 1–3650 的天数，-1 表示一直留着）", EnvRetentionDays, c.rawRetentionDays)
	}
	if c.rawLogLevel != "" {
		return fmt.Errorf("%s 取值非法: %q（可选 debug、info、warn、error）", EnvLogLevel, c.rawLogLevel)
	}
	c.Timezone = strings.TrimSpace(c.Timezone)
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return fmt.Errorf("时区 %q 不认识（写成 Asia/Shanghai 这样的时区名）", c.Timezone)
		}
	}
	if c.RetentionDays == 0 {
		c.RetentionDays = defaultRetention
	}
	if c.RetentionDays < -1 || c.RetentionDays > 3650 {
		return fmt.Errorf("Config.RetentionDays 只能是 -1（一直留着）或者 1–3650，现在是 %d", c.RetentionDays)
	}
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
		return fmt.Errorf("日志级别 %q 不认识（可选 debug、info、warn、error）", c.LogLevel)
	}

	c.Address = strings.TrimSpace(c.Address)
	if c.Address == "" {
		c.Address = DefaultAddress
	}
	if _, _, err := net.SplitHostPort(c.Address); err != nil {
		return fmt.Errorf("监听地址 %q 不合法（写成 :9700 或 0.0.0.0:9700）", c.Address)
	}

	c.Advertise = strings.TrimSpace(c.Advertise)
	// 空着不查：监听所有网卡（没写主机或 0.0.0.0）时 New 会挑一块网卡补上
	if c.Advertise != "" {
		if host, _, err := net.SplitHostPort(c.Advertise); err != nil || host == "" {
			return fmt.Errorf("Config.Advertise %q 不合法（写成中心能访问到的 host:port）", c.Advertise)
		}
	}

	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		if host, err := os.Hostname(); err == nil {
			c.Name = host
		}
	}
	if c.ShutdownTimeout < 0 {
		return fmt.Errorf("Config.ShutdownTimeout 不能是负数，现在是 %s", c.ShutdownTimeout)
	}
	if c.ShutdownTimeout == 0 {
		c.ShutdownTimeout = defaultShutdownWait
	}
	return nil
}

// validName 是应用名、任务名的规则，和中心一致。
func validName(name string) bool {
	if len(name) == 0 || len(name) > 63 {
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

// validRunID 检查中心给的执行编号能不能放进路径里：中心生成的是 32 位十六进制，
// 这里只要求是字母、数字、下划线、连字符，别的程序拿这个 SDK 自己编号也能用。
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

// formatTime 把时刻写成中心认的 RFC 3339。
func formatTime(t time.Time) string { return t.Format(time.RFC3339Nano) }

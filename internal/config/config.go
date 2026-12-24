// Package config 读取并校验 job-center 的运行配置。
//
// 配置只来自环境变量，没有配置文件。每个环境变量对应 Config 的一个字段，含义见各字段的说明。
package config

import (
	"os"
	"strings"
	"time"
)

// 支持的数据库。
const (
	DriverSQLite   = "sqlite"
	DriverMySQL    = "mysql"
	DriverPostgres = "postgres"
)

// Config 是 job-center 的运行配置。
type Config struct {
	Address         string        // HTTP 监听地址。控制台页面、管理接口、执行器接入接口都在这一个口上
	DataDir         string        // 数据目录。数据库是 SQLite 时，数据库文件放在这里
	DBDriver        string        // 数据库：sqlite、mysql 或 postgres
	DBDSN           string        // 数据库连接串。mysql、postgres 必填；sqlite 留空时用数据目录里的 job-center.db
	AdminUser       string        // 管理员用户名，一律按小写存。只在库里一个管理员都没有时，用它创建第一个管理员
	AdminPassword   string        // 管理员密码，同上。用户名和密码都只要求不为空、不含空白字符
	ExecutorToken   string        // 执行器接入令牌。执行器调用中心、中心调用执行器时都要带上，两边设成同一个值
	AutoCreate      bool          // 是否按执行器上报的任务清单自动建档
	TrustProxy      bool          // 中心在反向代理后面时打开：日志和登录记录里的来源地址按 X-Forwarded-For 取
	AccessTokenTTL  time.Duration // 访问令牌的有效期
	RefreshTokenTTL time.Duration // 刷新令牌的有效期
	RetentionDays   int           // 执行记录和执行日志的保留天数
	LogLevel        string        // 日志级别：debug、info、warn、error
	LogFormat       string        // 日志格式：text、json
}

// Load 从环境变量读取配置并校验。
func Load() (*Config, error) { return FromEnv(os.LookupEnv) }

// FromEnv 用 get 读配置并校验，get 的用法同 os.LookupEnv。测试里用它喂入假的配置。
func FromEnv(get func(string) (string, bool)) (*Config, error) {
	autoCreate, err := envBool(get, "JOB_CENTER_AUTO_CREATE", false)
	if err != nil {
		return nil, err
	}
	trustProxy, err := envBool(get, "JOB_CENTER_TRUST_PROXY", false)
	if err != nil {
		return nil, err
	}
	accessTTL, err := envDuration(get, "JOB_CENTER_ACCESS_TOKEN_TTL", 2*time.Hour)
	if err != nil {
		return nil, err
	}
	refreshTTL, err := envDuration(get, "JOB_CENTER_REFRESH_TOKEN_TTL", 7*24*time.Hour)
	if err != nil {
		return nil, err
	}
	retentionDays, err := envInt(get, "JOB_CENTER_RETENTION_DAYS", 30)
	if err != nil {
		return nil, err
	}
	c := &Config{
		Address:         env(get, "JOB_CENTER_ADDRESS", ":8080"),
		DataDir:         env(get, "JOB_CENTER_DATA_DIR", "./data"),
		DBDriver:        strings.ToLower(env(get, "JOB_CENTER_DB_DRIVER", DriverSQLite)),
		DBDSN:           strings.TrimSpace(raw(get, "JOB_CENTER_DB_DSN")),
		AdminUser:       strings.ToLower(raw(get, "JOB_CENTER_ADMIN_USER")), // 不去首尾空白：带了空白就按规则报错，不悄悄改掉
		AdminPassword:   raw(get, "JOB_CENTER_ADMIN_PASSWORD"),
		ExecutorToken:   raw(get, "JOB_CENTER_EXECUTOR_TOKEN"),
		AutoCreate:      autoCreate,
		TrustProxy:      trustProxy,
		AccessTokenTTL:  accessTTL,
		RefreshTokenTTL: refreshTTL,
		RetentionDays:   retentionDays,
		LogLevel:        strings.ToLower(env(get, "JOB_CENTER_LOG_LEVEL", "info")),
		LogFormat:       strings.ToLower(env(get, "JOB_CENTER_LOG_FORMAT", "text")),
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

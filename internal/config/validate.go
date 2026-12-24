package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// Validate 检查各项配置合不合法。必填的三项（管理员账号、密码、执行器接入令牌）没有默认值：
// 缺了进程起不来，不会带着谁都能猜到的账号跑起来。
func (c *Config) Validate() error {
	switch c.DBDriver {
	case DriverSQLite, DriverMySQL, DriverPostgres:
	default:
		return fmt.Errorf("JOB_CENTER_DB_DRIVER 取值非法: %q（可选 sqlite、mysql、postgres）", c.DBDriver)
	}
	if c.DBDriver != DriverSQLite && c.DBDSN == "" {
		return fmt.Errorf("数据库是 %s 时必须设置 JOB_CENTER_DB_DSN（连接串）", c.DBDriver)
	}
	if c.AdminUser == "" {
		return errors.New("必须设置 JOB_CENTER_ADMIN_USER：库里一个管理员都没有时，用它创建第一个管理员")
	}
	if err := model.CheckAdminUser(c.AdminUser); err != nil {
		return errors.New("JOB_CENTER_ADMIN_USER 不合法：" + err.Error())
	}
	if c.AdminPassword == "" {
		return errors.New("必须设置 JOB_CENTER_ADMIN_PASSWORD：库里一个管理员都没有时，用它创建第一个管理员")
	}
	if err := model.CheckPassword(c.AdminPassword); err != nil {
		return errors.New("JOB_CENTER_ADMIN_PASSWORD 不合法：" + err.Error() + "（多半是复制时带上了空格或换行）")
	}
	if strings.TrimSpace(c.ExecutorToken) == "" {
		return errors.New("必须设置 JOB_CENTER_EXECUTOR_TOKEN：执行器接入令牌，执行器和中心要设成同一个值")
	}
	if len(c.ExecutorToken) < 16 {
		return errors.New("JOB_CENTER_EXECUTOR_TOKEN 至少 16 位：它是执行器接入的唯一凭据")
	}
	if err := checkAddress(c.Address); err != nil {
		return err
	}
	if c.AccessTokenTTL < time.Minute {
		return errors.New("JOB_CENTER_ACCESS_TOKEN_TTL 至少 1m")
	}
	if c.RefreshTokenTTL < c.AccessTokenTTL || c.RefreshTokenTTL > 365*24*time.Hour {
		return errors.New("JOB_CENTER_REFRESH_TOKEN_TTL 不能短于 JOB_CENTER_ACCESS_TOKEN_TTL，也不能超过 365d")
	}
	if c.RetentionDays < 1 || c.RetentionDays > 3650 {
		return errors.New("JOB_CENTER_RETENTION_DAYS 取值范围是 1–3650")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("JOB_CENTER_LOG_LEVEL 取值非法: %q（可选 debug/info/warn/error）", c.LogLevel)
	}
	switch c.LogFormat {
	case "text", "json":
	default:
		return fmt.Errorf("JOB_CENTER_LOG_FORMAT 取值非法: %q（可选 text/json）", c.LogFormat)
	}
	return nil
}

// checkAddress 检查监听地址：主机只能是 IP 或者留空，端口是 0–65535。
func checkAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("JOB_CENTER_ADDRESS 取值非法: %q（写成 :8080 或 127.0.0.1:8080）", addr)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("JOB_CENTER_ADDRESS 的主机只能是 IP 或者留空，现在是 %q", host)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("JOB_CENTER_ADDRESS 的端口非法: %q", port)
	}
	return nil
}

// raw 读一项不允许改写的配置原文（密码、令牌、连接串）：首尾的空白不动，免得悄悄改掉用户设的值。
func raw(get func(string) (string, bool), key string) string {
	v, _ := get(key)
	return v
}

func env(get func(string) (string, bool), key, def string) string {
	if v, ok := get(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

// envBool 读开关。只认 Go 的 bool 写法（true、false、1、0）；写错了直接报错，不猜用户的意思。
func envBool(get func(string) (string, bool), key string, def bool) (bool, error) {
	v, ok := get(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("%s 取值非法: %q（写成 true 或 false）", key, v)
	}
	return b, nil
}

func envInt(get func(string) (string, bool), key string, def int) (int, error) {
	v, ok := get(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("%s 取值非法: %q（写整数）", key, v)
	}
	return n, nil
}

func envDuration(get func(string) (string, bool), key string, def time.Duration) (time.Duration, error) {
	v, ok := get(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s 取值非法: %q（写成 30m、2h、168h 这类时长）", key, v)
	}
	return d, nil
}

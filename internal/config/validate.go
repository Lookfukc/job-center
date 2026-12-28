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

// Validate 检查各项配置合不合法。管理员账号、密码、执行器接入令牌没有默认值：
// 缺了进程起不来，不会带着谁都能猜到的账号跑起来。
func (c *Config) Validate() error {
	if missing := c.missing(); len(missing) > 0 {
		vars := make([]string, len(missing))
		for i, key := range missing {
			vars[i] = EnvPrefix + strings.ToUpper(key)
		}
		return fmt.Errorf("下面几项还没有设置：%s。写进配置文件，或者用环境变量 %s 给", strings.Join(missing, "、"), strings.Join(vars, "、"))
	}
	if _, err := ParseDatabase(c.Database); err != nil {
		return err
	}
	if err := model.CheckAdminUser(c.AdminUser); err != nil {
		return errors.New("admin_user 不合法：" + err.Error())
	}
	if err := model.CheckPassword(c.AdminPassword); err != nil {
		return errors.New("admin_password 不合法：" + err.Error() + "（多半是复制时带上了空格或换行）")
	}
	if len(c.ExecutorToken) < 16 {
		return errors.New("executor_token 至少 16 位：它是执行器接入的唯一凭据")
	}
	if _, err := c.Location(); err != nil {
		return err
	}
	if err := checkAddress(c.Address); err != nil {
		return err
	}
	if c.AccessTokenTTL < time.Minute {
		return errors.New("access_token_ttl 至少 1m")
	}
	if c.RefreshTokenTTL < c.AccessTokenTTL || c.RefreshTokenTTL > 365*24*time.Hour {
		return errors.New("refresh_token_ttl 不能短于 access_token_ttl，也不能超过 365d")
	}
	if c.RetentionDays < 1 || c.RetentionDays > 3650 {
		return errors.New("retention_days 取值范围是 1–3650")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level 取值非法: %q（可选 debug/info/warn/error）", c.LogLevel)
	}
	switch c.LogFormat {
	case "text", "json":
	default:
		return fmt.Errorf("log.format 取值非法: %q（可选 text/json）", c.LogFormat)
	}
	return nil
}

// missing 列出没有设置的必填项的项名。
func (c *Config) missing() []string {
	var keys []string
	if c.AdminUser == "" {
		keys = append(keys, "admin_user")
	}
	if c.AdminPassword == "" {
		keys = append(keys, "admin_password")
	}
	if strings.TrimSpace(c.ExecutorToken) == "" {
		keys = append(keys, "executor_token")
	}
	return keys
}

// checkAddress 检查监听地址：主机只能是 IP 或者留空，端口是 0–65535。
func checkAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address 取值非法: %q（写成 :8080 或 127.0.0.1:8080）", addr)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("address 的主机只能是 IP 或者留空，现在是 %q", host)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("address 的端口非法: %q", port)
	}
	return nil
}

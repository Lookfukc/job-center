package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Lookfukc/job-center/internal/model"
)

// Validate 检查各项配置合不合法。执行器接入令牌没有默认值：缺了进程起不来，
// 免得带着谁都能猜到的令牌跑起来。
func (c *Config) Validate() error {
	if strings.TrimSpace(c.ExecutorToken) == "" {
		return errors.New("必须设置 executor_token：执行器接入令牌，执行器和中心要设成同一个值。写进配置文件，或者用环境变量 " + EnvPrefix + "EXECUTOR_TOKEN 给")
	}
	if len(c.ExecutorToken) < minExecutorTokenBytes {
		return fmt.Errorf("executor_token 至少 %d 位：它是执行器接入的唯一凭据", minExecutorTokenBytes)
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
	if c.PublicURL != "" {
		if err := checkPublicURL(c.PublicURL); err != nil {
			return err
		}
	}
	return checkAddress(c.Address)
}

// checkPublicURL 检查对外访问地址：要带 http:// 或 https://，要有主机名，里面不能有空白。
func checkPublicURL(raw string) error {
	if strings.ContainsAny(raw, " \t\r\n") || !strings.Contains(raw, "://") {
		return fmt.Errorf("public_url 取值非法: %q（写成完整的地址，比如 http://192.168.1.10:8080）", raw)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("public_url 取值非法: %q（写成 http://主机:端口 或者 https://域名）", raw)
	}
	return nil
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

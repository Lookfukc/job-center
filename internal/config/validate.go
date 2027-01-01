package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/Lookfukc/job-center/internal/model"
)

// Validate 检查各项配置是否合法。执行器令牌没有默认值：缺失时进程无法启动，
// 以避免使用可被猜测的令牌运行。
func (c *Config) Validate() error {
	if strings.TrimSpace(c.ExecutorToken) == "" {
		return errors.New("必须设置 executor_token：执行器令牌，执行器和中心须设置为同一个值，写入配置文件，或通过环境变量 " + EnvPrefix + "EXECUTOR_TOKEN 提供")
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
		return errors.New("admin_password 不合法：" + err.Error() + "（通常为复制时带入了空格或换行）")
	}
	return checkAddress(c.Address)
}

// checkAddress 检查监听地址：主机仅可为 IP 或留空，端口范围为 0–65535。
func checkAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address 取值非法: %q（应写成 :8080 或 127.0.0.1:8080）", addr)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("address 的主机仅可为 IP 或留空，当前为 %q", host)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("address 的端口非法: %q", port)
	}
	return nil
}

package config

import (
	"strings"
	"testing"
	"time"
)

func validEnv() map[string]string {
	return map[string]string{
		"JOB_CENTER_ADMIN_USER":     "Admin",
		"JOB_CENTER_ADMIN_PASSWORD": "secret-password-1",
		"JOB_CENTER_EXECUTOR_TOKEN": "0123456789abcdef",
	}
}

func from(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestFromEnvDefaults(t *testing.T) {
	c, err := FromEnv(from(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	want := &Config{
		Address:         ":8080",
		DataDir:         "./data",
		DBDriver:        DriverSQLite,
		AdminUser:       "admin",
		AdminPassword:   "secret-password-1",
		ExecutorToken:   "0123456789abcdef",
		AccessTokenTTL:  2 * time.Hour,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		RetentionDays:   30,
		LogLevel:        "info",
		LogFormat:       "text",
	}
	if *c != *want {
		t.Fatalf("默认配置 = %+v\nwant %+v", *c, *want)
	}
}

func TestFromEnvOverrides(t *testing.T) {
	m := validEnv()
	set := map[string]string{
		"JOB_CENTER_ADDRESS":           "127.0.0.1:9000",
		"JOB_CENTER_DATA_DIR":          "/var/lib/job-center",
		"JOB_CENTER_DB_DRIVER":         "MySQL",
		"JOB_CENTER_DB_DSN":            " user:pass@/db ",
		"JOB_CENTER_AUTO_CREATE":       "true",
		"JOB_CENTER_TRUST_PROXY":       "1",
		"JOB_CENTER_ACCESS_TOKEN_TTL":  "30m",
		"JOB_CENTER_REFRESH_TOKEN_TTL": "24h",
		"JOB_CENTER_RETENTION_DAYS":    "7",
		"JOB_CENTER_LOG_LEVEL":         "Debug",
		"JOB_CENTER_LOG_FORMAT":        "JSON",
		"JOB_CENTER_ADMIN_PASSWORD":    "Padded-Passw0rd!~",
		"JOB_CENTER_EXECUTOR_TOKEN":    "  0123456789abcdef-token  ",
	}
	for k, v := range set {
		m[k] = v
	}
	c, err := FromEnv(from(m))
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name string
		got  any
		want any
	}{
		{"监听地址", c.Address, "127.0.0.1:9000"},
		{"数据目录", c.DataDir, "/var/lib/job-center"},
		{"数据库驱动", c.DBDriver, DriverMySQL},
		{"连接串", c.DBDSN, "user:pass@/db"},
		{"自动建档", c.AutoCreate, true},
		{"信任代理", c.TrustProxy, true},
		{"访问令牌有效期", c.AccessTokenTTL.String(), "30m0s"},
		{"刷新令牌有效期", c.RefreshTokenTTL.String(), "24h0m0s"},
		{"保留天数", c.RetentionDays, 7},
		{"日志级别", c.LogLevel, "debug"},
		{"日志格式", c.LogFormat, "json"},
		{"管理员用户名", c.AdminUser, "admin"},
		{"密码原文（不改大小写、不动符号）", c.AdminPassword, "Padded-Passw0rd!~"},
		{"接入令牌原文（首尾空白不动）", c.ExecutorToken, "  0123456789abcdef-token  "},
	}
	for _, ch := range checks {
		if ch.got != ch.want {
			t.Errorf("%s = %v, want %v", ch.name, ch.got, ch.want)
		}
	}
}

func TestFromEnvInvalid(t *testing.T) {
	cases := []struct{ key, val, want string }{
		{"JOB_CENTER_DB_DRIVER", "oracle", "JOB_CENTER_DB_DRIVER"},
		{"JOB_CENTER_AUTO_CREATE", "yes", "JOB_CENTER_AUTO_CREATE"},
		{"JOB_CENTER_ACCESS_TOKEN_TTL", "30s", "JOB_CENTER_ACCESS_TOKEN_TTL"},
		{"JOB_CENTER_ACCESS_TOKEN_TTL", "soon", "JOB_CENTER_ACCESS_TOKEN_TTL"},
		{"JOB_CENTER_REFRESH_TOKEN_TTL", "1m", "JOB_CENTER_REFRESH_TOKEN_TTL"},
		{"JOB_CENTER_REFRESH_TOKEN_TTL", "8761h", "JOB_CENTER_REFRESH_TOKEN_TTL"},
		{"JOB_CENTER_RETENTION_DAYS", "x", "JOB_CENTER_RETENTION_DAYS"},
		{"JOB_CENTER_RETENTION_DAYS", "0", "JOB_CENTER_RETENTION_DAYS"},
		{"JOB_CENTER_ADMIN_USER", "a b", "JOB_CENTER_ADMIN_USER"},
		{"JOB_CENTER_ADMIN_USER", " admin", "空白字符"},
		{"JOB_CENTER_ADMIN_PASSWORD", "pass word", "JOB_CENTER_ADMIN_PASSWORD"},
		{"JOB_CENTER_ADMIN_PASSWORD", "password\n", "空白字符"},
		{"JOB_CENTER_EXECUTOR_TOKEN", "short", "JOB_CENTER_EXECUTOR_TOKEN"},
		{"JOB_CENTER_ADDRESS", "localhost:8080", "JOB_CENTER_ADDRESS"},
		{"JOB_CENTER_ADDRESS", ":99999", "JOB_CENTER_ADDRESS"},
		{"JOB_CENTER_ADDRESS", "8080", "JOB_CENTER_ADDRESS"},
		{"JOB_CENTER_LOG_LEVEL", "verbose", "JOB_CENTER_LOG_LEVEL"},
		{"JOB_CENTER_LOG_FORMAT", "xml", "JOB_CENTER_LOG_FORMAT"},
	}
	for _, c := range cases {
		m := validEnv()
		m[c.key] = c.val
		_, err := FromEnv(from(m))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s=%q: err = %v, 应点名 %s", c.key, c.val, err, c.want)
		}
	}
}

func TestFromEnvRequired(t *testing.T) {
	for _, key := range []string{"JOB_CENTER_ADMIN_USER", "JOB_CENTER_ADMIN_PASSWORD", "JOB_CENTER_EXECUTOR_TOKEN"} {
		m := validEnv()
		delete(m, key)
		if _, err := FromEnv(from(m)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("缺 %s 时应拒绝启动: %v", key, err)
		}
	}
	m := validEnv()
	m["JOB_CENTER_DB_DRIVER"] = "postgres"
	if _, err := FromEnv(from(m)); err == nil || !strings.Contains(err.Error(), "JOB_CENTER_DB_DSN") {
		t.Errorf("用 postgres 而没给连接串时应拒绝启动: %v", err)
	}
}

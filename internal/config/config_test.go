package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// identities 是必填的三项账号凭据；sqliteLine 是最简单的数据库地址。每份测试配置都从这两段拼起来。
const (
	identities = "admin_user: Admin\nadmin_password: secret-password-1\nexecutor_token: 0123456789abcdef\n"
	sqlite     = "sqlite:///data/job-center.db"
	sqliteLine = "database: " + sqlite + "\n"
)

// replace 把 base 里以 key: 开头的那一行换成 line；base 里没有这一行就直接加上。
func replace(base, key, line string) string {
	var kept []string
	for _, l := range strings.Split(base, "\n") {
		if !strings.HasPrefix(l, key+":") {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "\n") + line + "\n"
}

// abs 是 path 按当前目录算出来的绝对路径，和 ParseDatabase 的算法一致。
func abs(t *testing.T, path string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mustParse(t *testing.T, text string) *Config {
	t.Helper()
	c, err := Parse([]byte(text))
	if err != nil {
		t.Fatalf("这份配置应当合法，却报错: %v\n%s", err, text)
	}
	return c
}

func TestParseDefaults(t *testing.T) {
	c := mustParse(t, identities+sqliteLine)
	want := Config{
		Address:         ":8080",
		Database:        sqlite,
		AdminUser:       "admin",
		AdminPassword:   "secret-password-1",
		ExecutorToken:   "0123456789abcdef",
		AccessTokenTTL:  2 * time.Hour,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		RetentionDays:   30,
		LogLevel:        "info",
		LogFormat:       "text",
	}
	if *c != want {
		t.Fatalf("没写的项应当用默认值:\ngot  %+v\nwant %+v", *c, want)
	}
	loc, err := c.Location()
	if err != nil || loc != nil {
		t.Fatalf("没写时区时应沿用进程时区（返回 nil）: %v, %v", loc, err)
	}
}

func TestParseEveryKey(t *testing.T) {
	c := mustParse(t, `
address: "127.0.0.1:9000"
timezone: "Asia/Tokyo"
database: "MySQL://root:s3cret@db:3307/job_center?charset=utf8mb4"
admin_user: "Admin"
admin_password: "Padded-Passw0rd!~"
executor_token: "0123456789abcdef-token"
auto_create: true
trust_proxy: true
access_token_ttl: "30m"
refresh_token_ttl: "7d"
retention_days: 7
log:
  level: Debug
  format: JSON
`)
	type pair struct{ name, got, want string }
	for _, p := range []pair{
		{"address", c.Address, "127.0.0.1:9000"},
		{"timezone", c.Timezone, "Asia/Tokyo"},
		{"database（原样保留）", c.Database, "MySQL://root:s3cret@db:3307/job_center?charset=utf8mb4"},
		{"admin_user（转小写）", c.AdminUser, "admin"},
		{"admin_password（不改大小写、不动符号）", c.AdminPassword, "Padded-Passw0rd!~"},
		{"executor_token（首尾空白不动）", c.ExecutorToken, "0123456789abcdef-token"},
		{"access_token_ttl", c.AccessTokenTTL.String(), "30m0s"},
		{"refresh_token_ttl（7d）", c.RefreshTokenTTL.String(), "168h0m0s"},
		{"log.level", c.LogLevel, "debug"},
		{"log.format", c.LogFormat, "json"},
	} {
		if p.got != p.want {
			t.Errorf("%s = %q, want %q", p.name, p.got, p.want)
		}
	}
	if !c.AutoCreate || !c.TrustProxy || c.RetentionDays != 7 {
		t.Errorf("auto_create=%v trust_proxy=%v retention_days=%d", c.AutoCreate, c.TrustProxy, c.RetentionDays)
	}
	loc, err := c.Location()
	if err != nil || loc == nil || loc.String() != "Asia/Tokyo" {
		t.Errorf("timezone 应能解析出时区: %v, %v", loc, err)
	}
	db, err := c.DB()
	if err != nil || db.Driver != DriverMySQL || db.DSN != "root:s3cret@tcp(db:3307)/job_center?charset=utf8mb4" {
		t.Errorf("MySQL 地址应换成驱动要的连接串: %+v, %v", db, err)
	}
}

func TestParseDurations(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"":         defaultRefreshTokenTTL,
		" 24h ":    24 * time.Hour,
		"7d":       168 * time.Hour,
		"0.5d":     12 * time.Hour,
		"90m":      90 * time.Minute,
		"900000ms": 15 * time.Minute,
	} {
		d, err := duration(text, defaultRefreshTokenTTL)
		if err != nil || d != want {
			t.Errorf("duration(%q) = %v, %v, want %v", text, d, err, want)
		}
	}
	for _, text := range []string{"7", "soon", "1M", "-1h", "0d", "0", "1e3h?"} {
		if _, err := duration(text, defaultRefreshTokenTTL); err == nil {
			t.Errorf("duration(%q) 应报错", text)
		}
	}
}

func TestParseInvalid(t *testing.T) {
	cases := []struct{ key, text, want string }{
		{"address", `address: "localhost:8080"`, "address"},
		{"address", `address: ":99999"`, "address"},
		{"address", `address: "8080"`, "address"},
		{"timezone", `timezone: "Mars/Olympus"`, "timezone"},
		{"access_token_ttl", `access_token_ttl: "30s"`, "access_token_ttl"},
		{"access_token_ttl", `access_token_ttl: "soon"`, "access_token_ttl"},
		{"refresh_token_ttl", `refresh_token_ttl: "1m"`, "refresh_token_ttl"},
		{"refresh_token_ttl", `refresh_token_ttl: "8761h"`, "refresh_token_ttl"},
		{"retention_days", `retention_days: 0`, "retention_days"},
		{"retention_days", `retention_days: "seven"`, "retention_days"},
		{"admin_user", `admin_user: "a b"`, "admin_user"},
		{"admin_user", `admin_user: " admin"`, "admin_user"},
		{"admin_password", `admin_password: "pass word"`, "admin_password"},
		{"executor_token", `executor_token: "short"`, "executor_token"},
		{"executor_token", `executor_token: [a, b]`, "executor_token"},
		{"", "log:\n  level: verbose", "log.level"},
		{"", "log:\n  format: xml", "log.format"},
		{"", "log:\n  lvl: info", "lvl"},
		{"", "retention_day: 5", "retention_day"},
		{"", "auto_creat: true", "auto_creat"},
		{"retention_days", "retention_days: 1\nretention_days: 2", "retention_days"},
	}
	for _, c := range cases {
		text := identities + sqliteLine
		if c.key != "" {
			text = replace(text, c.key, c.text)
		} else {
			text = strings.TrimSuffix(text, "\n") + "\n" + c.text + "\n"
		}
		_, err := Parse([]byte(text))
		t.Logf("%s -> %v", c.text, err)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v，应点名 %s", c.text, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: 报错应当只有一行，得到:\n%v", c.text, err)
		}
	}
	// 类型写错的那一行紧挨着密码：报错里要把那一行点出来，但不能把密码带出来
	_, err := Parse([]byte(identities + sqliteLine + "retention_days: x\n"))
	if err == nil || !strings.Contains(err.Error(), "retention_days") {
		t.Errorf("类型写错时应点名出错的项: %v", err)
	}
	for _, text := range []string{
		identities + sqliteLine + "retention_days: x\n",
		`admin_password: secret-password-1
admin_password: [a, b]
executor_token: 0123456789abcdef
database: sqlite:///data/job-center.db
`,
	} {
		if _, err := Parse([]byte(text)); err != nil && strings.Contains(err.Error(), "secret-password-1") {
			t.Errorf("报错里不该带出密码: %v", err)
		}
	}
	for _, text := range []string{"", "# 只有注释\n", "- a\n- b\n"} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%q 不该是合法的配置", text)
		}
	}
}

func TestParseRequired(t *testing.T) {
	for _, key := range []string{"database", "admin_user", "admin_password", "executor_token"} {
		text := replace(identities+sqliteLine, key, key+`: ""`)
		if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s 留空时应拒绝启动并点名: %v", key, err)
		}
	}
}

// dbCase 是一条数据库地址和它解析出来的样子。
type dbCase struct{ raw, driver, dsn string }

func TestParseDatabase(t *testing.T) {
	cases := []dbCase{
		{"sqlite:///data/job-center.db", DriverSQLite, abs(t, "/data/job-center.db")},
		{"  sqlite://data/job-center.db  ", DriverSQLite, abs(t, "data/job-center.db")},
		{"sqlite://./data/job-center.db", DriverSQLite, abs(t, "data/job-center.db")},
		{"MySQL://root:p@ss:w/d@db/job_center", DriverMySQL, "root:p@ss:w/d@tcp(db)/job_center"},
		{"mysql://root:pw@db:3306/job_center?charset=utf8mb4&parseTime=True&loc=Local", DriverMySQL, "root:pw@tcp(db:3306)/job_center?charset=utf8mb4&parseTime=True&loc=Local"},
		{"mysql://root@db/job_center", DriverMySQL, "root@tcp(db)/job_center"},
		{"mysql://root:pw@[::1]:3306/job_center", DriverMySQL, "root:pw@tcp([::1]:3306)/job_center"},
		{"postgres://u:p@h:5432/db?sslmode=disable", DriverPostgres, "postgres://u:p@h:5432/db?sslmode=disable"},
		{"postgresql://u@h/db", DriverPostgres, "postgresql://u@h/db"},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			dbCase{"sqlite:///C:/data/job-center.db", DriverSQLite, `C:\data\job-center.db`},
			dbCase{"sqlite://C:/data/job-center.db", DriverSQLite, `C:\data\job-center.db`},
		)
	}
	for _, c := range cases {
		got, err := ParseDatabase(c.raw)
		if err != nil || got.Driver != c.driver || got.DSN != c.dsn {
			t.Errorf("ParseDatabase(%q) = %+v, %v, want %s %s", c.raw, got, err, c.driver, c.dsn)
		}
		if name := DriverName(c.raw); name != c.driver {
			t.Errorf("DriverName(%q) = %q, want %q", c.raw, name, c.driver)
		}
	}
	for _, raw := range []string{"", "data/job-center.db", "root:s3cret@h/db", "oracle://x", "sqlite://", "sqlite://   ", "sqlite:///data/x.db?_pragma=1",
		"mysql://root:s3cret@localhost", "mysql://root:s3cret@localhost/", "mysql://localhost/job_center", "mysql://:pw@localhost/job_center",
		"mysql://root:s3cret@tcp(localhost:3306)/job_center", "://x"} {
		_, err := ParseDatabase(raw)
		if err == nil {
			t.Errorf("ParseDatabase(%q) 应报错", raw)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("报错里不该带密码: %v", err)
		}
		if !strings.Contains(err.Error(), "database") {
			t.Errorf("报错应点名 database: %v", err)
		}
	}
	if got := DriverName("root:pw@tcp(h)/db"); got != "" {
		t.Errorf("不认识的地址 DriverName 应是空串，得到 %q", got)
	}
	if got := SQLiteURL(filepath.Join("data", "job-center.db")); got != "sqlite://data/job-center.db" {
		t.Errorf("SQLiteURL = %q", got)
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFile)
	if err := os.WriteFile(path, []byte(identities+sqliteLine), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err == nil || !strings.Contains(err.Error(), "config.example.yaml") || !strings.Contains(err.Error(), "-c") {
		t.Errorf("文件不存在时应说明怎么办: %v", err)
	}
	if err := os.WriteFile(path, []byte(identities+sqliteLine+"log:\n  level: loud\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "log.level") {
		t.Errorf("内容有问题时应带上文件路径和出错的项: %v", err)
	}
}

// 仓库里的样例：不改密码和令牌就起不来，免得有人带着样例里的值上线；补上这两项之后应当能直接用。
func TestExampleFile(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "admin_password") {
		t.Fatalf("样例里的管理员密码留空时不应通过校验: %v", err)
	}
	filled := strings.Replace(string(data), `admin_password: ""`, "admin_password: secret-password-1", 1)
	filled = strings.Replace(filled, `executor_token: ""`, "executor_token: 0123456789abcdef", 1)
	if filled == string(data) {
		t.Fatal("样例里应有留空的 admin_password 和 executor_token")
	}
	if _, err := Parse([]byte(filled)); err != nil {
		t.Fatalf("样例补上密码和令牌后应能通过校验: %v", err)
	}
}

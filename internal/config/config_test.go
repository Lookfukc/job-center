package config

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// identities 是必填的三项账号凭据；sqlite 是最简单的数据库地址。每份测试配置都从这两段拼起来。
const (
	identities = "admin_user: Admin\nadmin_password: secret-password-1\nexecutor_token: 0123456789abcdef\n"
	sqlite     = "sqlite:///data/job-center.db"
	sqliteLine = "database: " + sqlite + "\n"

	password = "secret-password-1"
	token    = "0123456789abcdef"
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

// chdir 切到 dir，测试结束切回去。
func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
}

// writeFile 把 text 写到 path。
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fromMap 把一张表当成环境变量：表里有的键才算设置过。
func fromMap(m map[string]string) lookup {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// quiet 是什么都没设置的环境；envOnly 是只用环境变量、必填项齐全的一组变量。
var quiet = fromMap(nil)

func envOnly() map[string]string {
	return map[string]string{
		"JOB_CENTER_ADMIN_USER":     "Admin",
		"JOB_CENTER_ADMIN_PASSWORD": password,
		"JOB_CENTER_EXECUTOR_TOKEN": token,
	}
}

// clearEnv 把中心认的环境变量都置空（空值当作没设），免得开发机上设了的变量串进测试。
// keep 里的除外。
func clearEnv(t *testing.T, keep ...string) {
	t.Helper()
	for _, name := range []string{"ADDRESS", "TIMEZONE", "DATABASE", "ADMIN_USER", "ADMIN_PASSWORD", "EXECUTOR_TOKEN",
		"AUTO_CREATE", "TRUST_PROXY", "ACCESS_TOKEN_TTL", "REFRESH_TOKEN_TTL", "RETENTION_DAYS", "LOG_LEVEL", "LOG_FORMAT"} {
		if !slices.Contains(keep, name) {
			t.Setenv(EnvPrefix+name, "")
		}
	}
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
		AdminPassword:   password,
		ExecutorToken:   token,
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
		{"executor_token", c.ExecutorToken, "0123456789abcdef-token"},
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
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v，应点名 %s", c.text, err, c.want)
		}
	}
	for _, text := range []string{"", "# 只有注释\n", "- a\n- b\n"} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%q 不该是合法的配置", text)
		}
	}
}

func TestParseRequired(t *testing.T) {
	for _, key := range []string{"admin_password", "executor_token"} {
		text := replace(identities+sqliteLine, key, key+`: ""`)
		if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s 留空时应拒绝启动并点名: %v", key, err)
		}
	}
}

func TestDefaultDatabase(t *testing.T) {
	chdir(t, t.TempDir())
	c := mustParse(t, identities) // 不写数据库
	db, err := c.DB()
	if err != nil || db.Driver != DriverSQLite || db.DSN != abs(t, "data/job-center.db") {
		t.Fatalf("不写数据库时应是启动目录下的 SQLite 文件: %+v, %v", db, err)
	}
	if c.RetentionDays != 30 || c.Address != ":8080" {
		t.Errorf("别的默认值不对: %+v", *c)
	}
}

func TestParseDatabase(t *testing.T) {
	cases := []struct {
		raw, driver, dsn string
	}{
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
			struct{ raw, driver, dsn string }{"sqlite:///C:/data/job-center.db", DriverSQLite, `C:\data\job-center.db`},
			struct{ raw, driver, dsn string }{"sqlite://C:/data/job-center.db", DriverSQLite, `C:\data\job-center.db`},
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

// load 是 Load 的本体：只用环境变量也能启动，缺的几项一次点齐，数据库默认落在启动目录下。
func TestLoadEnvOnly(t *testing.T) {
	chdir(t, t.TempDir())
	_, err := load("", quiet)
	if err == nil || !strings.Contains(err.Error(), "admin_user、admin_password、executor_token") || !strings.Contains(err.Error(), "JOB_CENTER_ADMIN_PASSWORD") {
		t.Fatalf("什么都没给时应一次点齐缺的几项: %v", err)
	}
	c, err := load("", fromMap(envOnly()))
	if err != nil {
		t.Fatalf("只用环境变量应当能启动: %v", err)
	}
	if c.File != "" {
		t.Errorf("没有配置文件时 File 应是空串，得到 %q", c.File)
	}
	for _, name := range []string{"JOB_CENTER_ADMIN_USER", "JOB_CENTER_ADMIN_PASSWORD", "JOB_CENTER_EXECUTOR_TOKEN"} {
		if !strings.Contains(c.Env, name) {
			t.Errorf("Env 应记下 %s: %q", name, c.Env)
		}
	}
	if c.AdminUser != "admin" || c.AdminPassword != password || c.ExecutorToken != token || c.Address != ":8080" ||
		c.RetentionDays != 30 || c.AutoCreate || c.LogLevel != "info" {
		t.Errorf("值不对: %+v", *c)
	}
	db, err := c.DB()
	if err != nil || db.Driver != DriverSQLite || db.DSN != abs(t, "data/job-center.db") {
		t.Errorf("数据库默认值不对: %+v, %v", db, err)
	}
}

// 找配置文件的顺序：-c 指定的没有就报错；不带 -c 先找启动目录下的 config.yaml；都没有就只用环境变量。
func TestLoadFindsFile(t *testing.T) {
	chdir(t, t.TempDir())
	if c, err := load("", fromMap(envOnly())); err != nil || c.File != "" {
		t.Fatalf("没有配置文件时应只用环境变量: %+v, %v", c, err)
	}
	writeFile(t, DefaultFile, identities+sqliteLine+"retention_days: 7\n")
	c, err := load("", quiet)
	if err != nil || c.File != DefaultFile || c.RetentionDays != 7 || c.Env != "" {
		t.Fatalf("应读到启动目录下的 %s: %+v, %v", DefaultFile, c, err)
	}
	_, err = load(filepath.Join(t.TempDir(), "nope.yaml"), quiet)
	if err == nil || !strings.Contains(err.Error(), "环境变量") {
		t.Fatalf("-c 指定的文件没有时应说明可以用环境变量: %v", err)
	}
	// 文件写坏了：报错带上文件路径
	writeFile(t, DefaultFile, identities+sqliteLine+"log:\n  level: loud\n")
	if _, err := load("", quiet); err == nil || !strings.Contains(err.Error(), DefaultFile) || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("内容有问题时应带上文件路径和出错的项: %v", err)
	}
}

// 环境变量盖过配置文件；空值的环境变量当作没设。
func TestLoadEnvOverridesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFile)
	writeFile(t, path, identities+sqliteLine+"auto_create: true\nretention_days: 7\ntimezone: \"Asia/Tokyo\"\n")
	env := envOnly()
	env["JOB_CENTER_ADMIN_PASSWORD"] = "from-env-2"
	env["JOB_CENTER_RETENTION_DAYS"] = "9"
	env["JOB_CENTER_AUTO_CREATE"] = "false"
	env["JOB_CENTER_LOG_LEVEL"] = "DEBUG"
	env["JOB_CENTER_TIMEZONE"] = "   " // 只有空白：当作没设，文件里的值保留
	c, err := load(path, fromMap(env))
	if err != nil {
		t.Fatalf("应能启动: %v", err)
	}
	if c.File != path || c.AdminPassword != "from-env-2" || c.RetentionDays != 9 || c.AutoCreate || c.LogLevel != "debug" || c.Timezone != "Asia/Tokyo" {
		t.Errorf("环境变量应盖过文件、空值不盖: %+v", *c)
	}
	if !strings.Contains(c.Env, "JOB_CENTER_ADMIN_PASSWORD") || strings.Contains(c.Env, "JOB_CENTER_TIMEZONE") {
		t.Errorf("Env 应记下盖上去的变量: %q", c.Env)
	}
}

// 环境变量写错了：点名是哪个变量；值不合法的按项名报。
func TestLoadEnvInvalid(t *testing.T) {
	chdir(t, t.TempDir())
	cases := []struct{ name, value, want string }{
		{"JOB_CENTER_AUTO_CREATE", "yes", "JOB_CENTER_AUTO_CREATE"},
		{"JOB_CENTER_TRUST_PROXY", "on", "JOB_CENTER_TRUST_PROXY"},
		{"JOB_CENTER_RETENTION_DAYS", "seven", "JOB_CENTER_RETENTION_DAYS"},
		{"JOB_CENTER_RETENTION_DAYS", "0", "retention_days"},
		{"JOB_CENTER_ACCESS_TOKEN_TTL", "soon", "JOB_CENTER_ACCESS_TOKEN_TTL"},
		{"JOB_CENTER_REFRESH_TOKEN_TTL", "1m", "refresh_token_ttl"},
		{"JOB_CENTER_ADMIN_PASSWORD", "pass word", "admin_password"},
		{"JOB_CENTER_EXECUTOR_TOKEN", "short", "executor_token"},
		{"JOB_CENTER_ADDRESS", "localhost:8080", "address"},
		{"JOB_CENTER_DATABASE", "oracle://x", "database"},
	}
	for _, c := range cases {
		env := envOnly()
		env[c.name] = c.value
		_, err := load("", fromMap(env))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s=%q: err = %v，应点名 %s", c.name, c.value, err, c.want)
		}
	}
}

// Load 走的是真的环境变量：开发机上设了的变量置空后，行为和上面一样。
func TestLoad(t *testing.T) {
	clearEnv(t)
	chdir(t, t.TempDir())
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil || !strings.Contains(err.Error(), "config.example.yaml") {
		t.Fatalf("文件不存在时应说明怎么办: %v", err)
	}
	if err := os.MkdirAll(filepath.Join("data"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("data", DefaultFile)
	writeFile(t, path, identities+sqliteLine)
	if _, err := Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Setenv(EnvPrefix+"ADMIN_PASSWORD", "from-real-env")
	c, err := Load(path)
	if err != nil || c.AdminPassword != "from-real-env" || c.Env != "JOB_CENTER_ADMIN_PASSWORD" {
		t.Fatalf("环境变量应盖过文件: %+v, %v", c, err)
	}
	writeFile(t, path, identities+sqliteLine+"log:\n  level: loud\n")
	t.Setenv(EnvPrefix+"ADMIN_PASSWORD", "")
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
	filled := strings.Replace(string(data), `admin_password: ""`, "admin_password: "+password, 1)
	filled = strings.Replace(filled, `executor_token: ""`, "executor_token: "+token, 1)
	if filled == string(data) || !strings.Contains(filled, token) {
		t.Fatal("样例里应有留空的 admin_password 和 executor_token")
	}
	if _, err := Parse([]byte(filled)); err != nil {
		t.Fatalf("样例补上密码和令牌后应能通过校验: %v", err)
	}
	// 只补环境变量也一样：样例里除了这两项都能直接用
	t.Setenv(EnvPrefix+"ADMIN_PASSWORD", password)
	t.Setenv(EnvPrefix+"EXECUTOR_TOKEN", token)
	clearEnv(t, "ADMIN_PASSWORD", "EXECUTOR_TOKEN")
	if _, err := Parse(data); err == nil {
		t.Fatal("样例原样不应通过校验")
	}
	if c, err := load(filepath.Join("..", "..", "config.example.yaml"), os.LookupEnv); err != nil || c.AdminPassword != password || c.ExecutorToken != token {
		t.Fatalf("样例加两个环境变量应能启动: %+v, %v", c, err)
	}
}

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// token 是必填的执行器接入令牌，sqlite 是最简单的数据库地址。
// minimal 是只写了执行器接入令牌和数据库地址的配置，每份测试配置都从它拼起来。
const (
	token   = "0123456789abcdef"
	sqlite  = "sqlite:///data/job-center.db"
	minimal = "executor_token: " + token + "\ndatabase: " + sqlite + "\n"
)

// everyKey 是五项都写了的配置。
const everyKey = `address: "127.0.0.1:9000"
database: "mysql://root:s3cret@db:3306/job_center"
admin_user: "Admin"
admin_password: "secret-password-1"
executor_token: "0123456789abcdef-token"
`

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

// fromMap 把一张表当成环境变量：表里有的键才算设置过。quiet 是什么都没设置的环境。
func fromMap(m map[string]string) lookup {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

var quiet = fromMap(nil)

// required 是执行器接入令牌和数据库地址都给了的环境。
func required() map[string]string {
	return map[string]string{EnvPrefix + "EXECUTOR_TOKEN": token, EnvPrefix + "DATABASE": sqlite}
}

// clearEnv 把中心的配置项对应的环境变量都置空（空值当作没设），免得开发机上设了的变量串进用例。
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ADDRESS", "DATABASE", "ADMIN_USER", "ADMIN_PASSWORD", "EXECUTOR_TOKEN"} {
		t.Setenv(EnvPrefix+name, "")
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
	c := mustParse(t, minimal)
	want := Config{
		Address:       ":8080",
		Database:      sqlite,
		AdminUser:     "admin",
		AdminPassword: DefaultAdminPassword,
		ExecutorToken: token,
	}
	if *c != want {
		t.Fatalf("没写的项应当用默认值:\ngot  %+v\nwant %+v", *c, want)
	}
}

func TestParseEveryKey(t *testing.T) {
	c := mustParse(t, everyKey)
	for _, p := range []struct{ name, got, want string }{
		{"address", c.Address, "127.0.0.1:9000"},
		{"database（原样保留）", c.Database, "mysql://root:s3cret@db:3306/job_center"},
		{"admin_user（转小写）", c.AdminUser, "admin"},
		{"admin_password（不改大小写）", c.AdminPassword, "secret-password-1"},
		{"executor_token", c.ExecutorToken, "0123456789abcdef-token"},
	} {
		if p.got != p.want {
			t.Errorf("%s = %q, want %q", p.name, p.got, p.want)
		}
	}
	db, err := c.DB()
	if err != nil || db.Driver != DriverMySQL || db.DSN != "root:s3cret@tcp(db:3306)/job_center?clientFoundRows=true" {
		t.Errorf("MySQL 地址应换成驱动要的连接串: %+v, %v", db, err)
	}
}

func TestParseInvalid(t *testing.T) {
	cases := []struct{ key, text, want string }{
		{"address", `address: "localhost:8080"`, "address"},
		{"address", `address: ":99999"`, "address"},
		{"address", `address: "8080"`, "address"},
		{"admin_user", `admin_user: "a b"`, "admin_user"},
		{"admin_user", `admin_user: " admin"`, "admin_user"},
		{"admin_password", `admin_password: "pass word"`, "admin_password"},
		{"database", `database: "oracle://x"`, "database"},
		{"executor_token", `executor_token: "short"`, "至少 16 位"},
		{"executor_token", `executor_token: [a, b]`, "第 2 行写错了"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(replace(minimal, c.key, c.text)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v，应包含 %q", c.text, err, c.want)
		}
	}

	// 不认识的项：说明在第几行
	for _, text := range []string{"auto_create: true\n", "timezone: Asia/Shanghai\n", "foo: 1\n"} {
		_, err := Parse([]byte(minimal + text))
		if err == nil || !strings.Contains(err.Error(), "第 3 行") || !strings.Contains(err.Error(), "不认识") {
			t.Errorf("%s: err = %v，应说明第 3 行有一项不认识", text, err)
		}
	}
	for _, text := range []string{"", "# 只有注释\n", "- a\n- b\n", minimal + "executor_token: x\n"} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%q 不该是合法的配置", text)
		}
	}
}

// 执行器接入令牌没有默认值：缺了拒绝启动，并说明用哪个环境变量给。
func TestParseRequired(t *testing.T) {
	onlyDB := "database: " + sqlite + "\n"
	_, err := Parse([]byte(onlyDB))
	if err == nil || !strings.Contains(err.Error(), "executor_token") || !strings.Contains(err.Error(), EnvPrefix+"EXECUTOR_TOKEN") {
		t.Fatalf("令牌留空时应拒绝启动，并说明用哪个环境变量给: %v", err)
	}
	for _, text := range []string{"", "# 只有注释\n"} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%q 不该是合法的配置", text)
		}
	}
}

// 数据库地址不写（或者写成空的）就是启动目录下的 SQLite 文件；写了别的就用别的。
func TestDefaultDatabase(t *testing.T) {
	chdir(t, t.TempDir())
	for _, text := range []string{"executor_token: " + token + "\n", "executor_token: " + token + "\ndatabase: \"\"\n", "executor_token: " + token + "\ndatabase: \"   \"\n"} {
		c := mustParse(t, text)
		db, err := c.DB()
		if err != nil || db.Driver != DriverSQLite || db.DSN != abs(t, "data/job-center.db") {
			t.Errorf("不写数据库时应是启动目录下的 SQLite 文件: %+v, %v\n%s", db, err, text)
		}
	}
	if db, err := mustParse(t, everyKey).DB(); err != nil || db.Driver != DriverMySQL {
		t.Errorf("写了 MySQL 就用 MySQL: %+v, %v", db, err)
	}
}

// 对外访问地址是可选的：写了就在启动时打印它。两头的空白和结尾的斜杠去掉，不合法的拒绝启动。
func TestPublicURL(t *testing.T) {
	c := mustParse(t, "executor_token: "+token+"\npublic_url: \" http://192.168.1.10:1080/ \"\n")
	if c.PublicURL != "http://192.168.1.10:1080" {
		t.Errorf("配置文件里的 public_url: %q", c.PublicURL)
	}
	env := map[string]string{EnvPrefix + "EXECUTOR_TOKEN": token, EnvPrefix + "PUBLIC_URL": "https://jc.example.com/"}
	c, err := load("", fromMap(env))
	if err != nil || c.PublicURL != "https://jc.example.com" || c.Env != EnvPrefix+"PUBLIC_URL,"+EnvPrefix+"EXECUTOR_TOKEN" {
		t.Fatalf("环境变量给的 public_url: %+v, %v", c, err)
	}
	for text, want := range map[string]string{
		"192.168.1.10:1080": "http://",
		"ftp://x":           "public_url",
		"http://":           "public_url",
		"http://a b":        "public_url",
	} {
		_, err := Parse([]byte("executor_token: " + token + "\npublic_url: \"" + text + "\"\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("public_url %q: err = %v，应包含 %q", text, err, want)
		}
	}
}

func TestParseDatabase(t *testing.T) {
	cases := []struct {
		raw, driver, dsn string
	}{
		{"sqlite:///data/job-center.db", DriverSQLite, abs(t, "/data/job-center.db")},
		{"  sqlite://data/job-center.db  ", DriverSQLite, abs(t, "data/job-center.db")},
		{"sqlite://./data/job-center.db", DriverSQLite, abs(t, "data/job-center.db")},
		{"MySQL://root:p@ss:w/d@db/job_center", DriverMySQL, "root:p@ss:w/d@tcp(db)/job_center?clientFoundRows=true"},
		{"mysql://root:pw@db:3306/job_center?charset=utf8mb4&parseTime=True&loc=Local", DriverMySQL, "root:pw@tcp(db:3306)/job_center?charset=utf8mb4&parseTime=True&loc=Local&clientFoundRows=true"},
		{"mysql://root@db/job_center", DriverMySQL, "root@tcp(db)/job_center?clientFoundRows=true"},
		{"mysql://root:pw@[::1]:3306/job_center", DriverMySQL, "root:pw@tcp([::1]:3306)/job_center?clientFoundRows=true"},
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

// load 是 Load 的本体：只用环境变量也能启动，缺的必填项会点名。
func TestLoadEnvOnly(t *testing.T) {
	_, err := load("", quiet)
	if err == nil || !strings.Contains(err.Error(), EnvPrefix+"EXECUTOR_TOKEN") {
		t.Fatalf("什么都没给时应点名缺执行器接入令牌: %v", err)
	}
	// 只给了令牌：数据库用默认的 SQLite，照常启动
	env := map[string]string{EnvPrefix + "EXECUTOR_TOKEN": token}
	c, err := load("", fromMap(env))
	if err != nil || c.Database != defaultDatabase || c.Env != EnvPrefix+"EXECUTOR_TOKEN" {
		t.Fatalf("只给令牌应能用默认的 SQLite 启动: %+v, %v", c, err)
	}
	c, err = load("", fromMap(required()))
	if err != nil {
		t.Fatalf("令牌和数据库地址都给了应当能启动: %v", err)
	}
	want := Config{Address: ":8080", Database: sqlite, AdminUser: "admin", AdminPassword: DefaultAdminPassword, ExecutorToken: token,
		Env: EnvPrefix + "DATABASE," + EnvPrefix + "EXECUTOR_TOKEN"}
	if *c != want {
		t.Fatalf("load = %+v\nwant %+v", *c, want)
	}
	if c.File != "" {
		t.Errorf("没有配置文件时 File 应是空串，得到 %q", c.File)
	}
}

// 找配置文件的顺序：-c 指定的没有就报错；不带 -c 先找启动目录下的 config.yaml；都没有就只用环境变量。
func TestLoadFindsFile(t *testing.T) {
	chdir(t, t.TempDir())
	if c, err := load("", fromMap(required())); err != nil || c.File != "" {
		t.Fatalf("没有配置文件时应只用环境变量: %+v, %v", c, err)
	}
	writeFile(t, DefaultFile, minimal+`admin_password: "from-file-1"`+"\n")
	c, err := load("", quiet)
	if err != nil || c.File != DefaultFile || c.AdminPassword != "from-file-1" || c.Env != "" {
		t.Fatalf("应读到启动目录下的 %s: %+v, %v", DefaultFile, c, err)
	}
	_, err = load(filepath.Join(t.TempDir(), "nope.yaml"), fromMap(required()))
	if err == nil || !strings.Contains(err.Error(), "找不到配置文件") {
		t.Fatalf("-c 指定的文件没有时应直说: %v", err)
	}
	// 文件写坏了：报错带上文件路径
	writeFile(t, DefaultFile, minimal+"admin_user: \"a b\"\n")
	if _, err := load("", quiet); err == nil || !strings.Contains(err.Error(), DefaultFile) || !strings.Contains(err.Error(), "admin_user") {
		t.Fatalf("内容有问题时应带上文件路径和出错的项: %v", err)
	}
}

// 环境变量盖过配置文件；空值的环境变量当作没设。
func TestLoadEnvOverridesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFile)
	writeFile(t, path, everyKey)
	env := map[string]string{
		EnvPrefix + "ADMIN_PASSWORD": "from-env-2",
		EnvPrefix + "ADMIN_USER":     "root",
		EnvPrefix + "ADDRESS":        "127.0.0.1:9001",
		EnvPrefix + "DATABASE":       "   ", // 只有空白：当作没设，文件里的值保留
	}
	c, err := load(path, fromMap(env))
	if err != nil {
		t.Fatalf("应能启动: %v", err)
	}
	if c.File != path || c.AdminPassword != "from-env-2" || c.AdminUser != "root" || c.Address != "127.0.0.1:9001" ||
		c.Database != "mysql://root:s3cret@db:3306/job_center" {
		t.Errorf("环境变量应盖过文件、空值不盖: %+v", *c)
	}
	for _, name := range []string{"JOB_CENTER_ADMIN_PASSWORD", "JOB_CENTER_ADMIN_USER", "JOB_CENTER_ADDRESS"} {
		if !strings.Contains(c.Env, name) {
			t.Errorf("Env 应记下 %s: %q", name, c.Env)
		}
	}
	if strings.Contains(c.Env, "JOB_CENTER_DATABASE") {
		t.Errorf("空值不应记进 Env: %q", c.Env)
	}
}

// 环境变量写错了：值不合法的按项名报，并写明是哪个变量给的。
func TestLoadEnvInvalid(t *testing.T) {
	cases := []struct{ name, value, want string }{
		{"ADMIN_PASSWORD", "pass word", "admin_password"},
		{"ADMIN_USER", "a b", "admin_user"},
		{"EXECUTOR_TOKEN", "short", "至少 16 位"},
		{"ADDRESS", "localhost:8080", "address"},
		{"DATABASE", "oracle://x", "database"},
	}
	for _, c := range cases {
		env := required()
		env[EnvPrefix+c.name] = c.value
		_, err := load("", fromMap(env))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s=%q: err = %v，应包含 %q", c.name, c.value, err, c.want)
		}
	}
	// 别的 JOB_CENTER_ 开头的变量中心不读，设了也不影响启动
	env := required()
	env[EnvPrefix+"RETENTION_DAYS"] = "7"
	if _, err := load("", fromMap(env)); err != nil {
		t.Errorf("不读的变量不应影响启动: %v", err)
	}
}

// Load 走的是真的环境变量：开发机上设了的变量置空后，行为和上面一样。
func TestLoad(t *testing.T) {
	clearEnv(t)
	chdir(t, t.TempDir())
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil || !strings.Contains(err.Error(), "config.example.yaml") {
		t.Fatalf("文件不存在时应说明怎么办: %v", err)
	}
	path := filepath.Join("data", DefaultFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, minimal)
	if _, err := Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Setenv(EnvPrefix+"EXECUTOR_TOKEN", "from-real-env-0123456789")
	c, err := Load(path)
	if err != nil || c.ExecutorToken != "from-real-env-0123456789" || c.Env != EnvPrefix+"EXECUTOR_TOKEN" {
		t.Fatalf("环境变量应盖过文件: %+v, %v", c, err)
	}
	t.Setenv(EnvPrefix+"EXECUTOR_TOKEN", "")
	writeFile(t, path, minimal+"foo: 1\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "不认识") {
		t.Errorf("内容有问题时应带上文件路径，并说明是哪一项: %v", err)
	}
}

// 仓库里的样例：令牌留空时起不来，免得有人带着样例里的值上线；填上令牌之后应当能直接用。
func TestExampleFile(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "executor_token") {
		t.Fatalf("样例里的执行器接入令牌留空时不应通过校验: %v", err)
	}
	filled := strings.Replace(string(data), `executor_token: ""`, "executor_token: "+token, 1)
	if filled == string(data) {
		t.Fatal("样例里应有留空的 executor_token")
	}
	if _, err := Parse([]byte(filled)); err != nil {
		t.Fatalf("样例填上令牌后应能通过校验: %v", err)
	}
}

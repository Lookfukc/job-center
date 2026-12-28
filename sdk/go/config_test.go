package jobcenter

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// quietEnv 把 SDK 读的环境变量都置空，免得开发机上设了的变量串进用例。
func quietEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvServer, EnvApp, EnvToken, EnvAddress, EnvAdvertise, EnvName, EnvVersion,
		EnvAutoCreate, EnvTimezone, EnvRetentionDays, EnvLogLevel,
	} {
		t.Setenv(name, "")
	}
}

// 各家配置库解析出来的表长得差不多，差别在键的写法和数字的类型：YAML 库给 int，TOML 库给 int64，JSON 给 float64。
func TestConfigFromMap(t *testing.T) {
	quietEnv(t)
	want := Config{
		Center:          "http://job-center:8080",
		App:             "orders",
		Token:           "secret",
		Address:         "10.0.0.5:9701",
		Advertise:       "10.0.0.5:9701",
		Name:            "orders-1",
		Version:         "v1.2.3",
		ShutdownTimeout: 90 * time.Second,
	}
	cases := map[string]map[string]any{
		"YAML：连字符的键，address 写完整的监听地址": {
			"server": " http://job-center:8080 ", "app": "orders", "token": " secret ", "address": "10.0.0.5:9701",
			"advertise": " 10.0.0.5:9701 ", "instance-name": "orders-1", "version": "v1.2.3", "shutdown-timeout": "1m30s",
		},
		"TOML：下划线的键，port 和 bind 分开写": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret", "port": int64(9701), "bind": "10.0.0.5",
			"advertise": "10.0.0.5:9701", "instance_name": "orders-1", "app_version": "v1.2.3", "shutdown_timeout": int64(90),
		},
		"JSON：驼峰的键，数字是 float64": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret", "port": float64(9701), "bind": "10.0.0.5",
			"advertise": "10.0.0.5:9701", "instanceName": "orders-1", "version": "v1.2.3", "shutdownTimeout": "90s",
		},
	}
	for name, section := range cases {
		got, err := ConfigFromMap(section)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != want {
			t.Errorf("%s:\n got  %+v\nwant %+v", name, got, want)
		}
		if _, err := New(got); err != nil {
			t.Errorf("%s: 交给 New 不该报错: %v", name, err)
		}
	}

	// 只写必填的三项：其余留空，默认值交给 New 去填
	got, err := ConfigFromMap(map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret"})
	if err != nil || got != (Config{Center: "http://job-center:8080", App: "orders", Token: "secret"}) {
		t.Fatalf("只写必填的三项: %+v, %v", got, err)
	}

	// port 和 bind 的其它写法
	only := func(section map[string]any) string {
		t.Helper()
		cfg, err := ConfigFromMap(section)
		if err != nil {
			t.Fatalf("%v: %v", section, err)
		}
		return cfg.Address
	}
	base := map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret"}
	with := func(pairs ...any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(pairs); i += 2 {
			m[pairs[i].(string)] = pairs[i+1]
		}
		return m
	}
	for _, c := range []struct {
		section map[string]any
		want    string
	}{
		{with("port", 9700), ":9700"},
		{with("port", "9702"), ":9702"},
		{with("bind", "10.0.0.5"), "10.0.0.5:9700"},
		{with("port", 0), ":0"},
		{with("bind", "::1", "port", 9701), "[::1]:9701"},
	} {
		if got := only(c.section); got != c.want {
			t.Errorf("%v: 监听地址 = %q, want %q", c.section, got, c.want)
		}
	}
}

func TestConfigFromMapTimeouts(t *testing.T) {
	quietEnv(t)
	for value, want := range map[any]time.Duration{
		"500ms": 500 * time.Millisecond, "1m30s": 90 * time.Second, "2h": 2 * time.Hour, "7d": 7 * 24 * time.Hour,
		"0.5d": 12 * time.Hour, "20": 20 * time.Second, 20: 20 * time.Second, int64(20): 20 * time.Second, float64(20): 20 * time.Second,
		"": 0, 0: 0, "0": 0, nil: 0,
	} {
		got, err := ConfigFromMap(map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret", "shutdown-timeout": value})
		if err != nil || got.ShutdownTimeout != want {
			t.Errorf("shutdown-timeout=%v: %v, %v, want %v", value, got.ShutdownTimeout, err, want)
		}
	}
}

// 应用设置这四项：三种键的写法都认，分一层的 log 表也认；不写的留空，默认值由 New 填。
func TestConfigFromMapSettings(t *testing.T) {
	quietEnv(t)
	want := Config{
		Center: "http://job-center:8080", App: "orders", Token: "secret",
		AutoCreate: true, Timezone: "Asia/Shanghai", RetentionDays: 7, LogLevel: "debug",
	}
	cases := map[string]map[string]any{
		"YAML：连字符的键，开关写 true": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret",
			"auto-create": true, "timezone": " Asia/Shanghai ", "retention-days": 7, "log-level": "DEBUG",
		},
		"TOML：下划线的键，开关写成字符串，数字是 int64": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret",
			"auto_create": "true", "timezone": "Asia/Shanghai", "retention_days": int64(7), "log_level": "Debug",
		},
		"JSON：驼峰的键，日志级别分一层写": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret",
			"autoCreate": true, "timezone": "Asia/Shanghai", "retentionDays": float64(7), "log": map[string]any{"level": "debug"},
		},
	}
	for name, section := range cases {
		got, err := ConfigFromMap(section)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != want {
			t.Errorf("%s:\n got  %+v\nwant %+v", name, got, want)
		}
	}

	base := map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret"}
	// 不写：都留空
	got, err := ConfigFromMap(base)
	if err != nil || got.AutoCreate || got.Timezone != "" || got.RetentionDays != 0 || got.LogLevel != "" {
		t.Fatalf("不写应用设置时应都留空: %+v, %v", got, err)
	}
	// 保留天数：留空、空串、0 都当没写；-1 一直留着
	for value, days := range map[any]int{nil: 0, "": 0, "  ": 0, 0: 0, int64(0): 0, "0": 0, -1: -1, "3650": 3650} {
		section := map[string]any{"server": base["server"], "app": base["app"], "token": base["token"], "retention-days": value}
		cfg, err := ConfigFromMap(section)
		if err != nil || cfg.RetentionDays != days {
			t.Errorf("retention-days=%v: %d, %v，应该是 %d", value, cfg.RetentionDays, err, days)
		}
	}
	// 时区、级别在这里只看写法，取值合不合法由 New 检查
	cfg, err := ConfigFromMap(map[string]any{"server": base["server"], "app": base["app"], "token": base["token"], "timezone": "Asia/Shanghai", "log-level": "warn"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(cfg)
	if err != nil || e.cfg.Timezone != "Asia/Shanghai" || e.cfg.LogLevel != "warn" || e.cfg.minLevel != slog.LevelWarn || e.cfg.RetentionDays != defaultRetention {
		t.Errorf("New 应填上默认值并算出级别: %+v, %v", e.cfg, err)
	}
}

func TestConfigFromMapErrors(t *testing.T) {
	quietEnv(t)
	good := map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret"}
	with := func(pairs ...any) map[string]any {
		m := map[string]any{}
		for k, v := range good {
			m[k] = v
		}
		for i := 0; i+1 < len(pairs); i += 2 {
			m[pairs[i].(string)] = pairs[i+1]
		}
		return m
	}
	cases := []struct {
		name, want string
		section    map[string]any
	}{
		{"空的配置段", "至少要有 server、app、token", nil},
		{"缺两项", "还缺：app、token", map[string]any{"server": "http://job-center:8080"}},
		{"server 写了个空值", "还缺：server", with("server", "  ")},
		{"不认识的键", "addr 不认识", with("addr", ":9700")},
		{"令牌没加引号，被解析成了数字", "token 应该是字符串", with("token", 1234567890123456)},
		{"端口超出范围", "port 应该是 0–65535", with("port", 70000)},
		{"两种监听地址都写了", "只能写一种", with("address", ":9700", "port", 9700)},
		{"时长写错", "shutdown-timeout 取值非法", with("shutdown-timeout", "soon")},
		{"时长是负数", "shutdown-timeout 不能是负数", with("shutdown-timeout", "-5s")},
		{"时长类型不对", "shutdown-timeout 应该是时长", with("shutdown-timeout", true)},
		{"enabled 写错", "enabled 应该是 true 或者 false", with("enabled", "nope")},
		{"自动建档写错", "auto-create 应该是 true 或者 false", with("auto-create", "yes")},
		{"保留天数太大", "retention-days 应该是 1–3650", with("retention-days", 3651)},
		{"保留天数是 -2", "retention-days 应该是 1–3650", with("retention-days", -2)},
		{"保留天数类型不对", "retention-days 应该是 1–3650", with("retention-days", "7 days")},
		{"日志级别不认识", "log-level 应该是 debug、info、warn、error 之一", with("log-level", "loud")},
		{"日志级别类型不对", "log-level 应该是字符串", with("log-level", 1)},
		{"log 层里不是表", "log 应该是一层", with("log", "debug")},
		{"log 层里有不认识的项", "log.format 不认识，只认 log.level", with("log", map[string]any{"format": "json"})},
		{"log.level 不认识", "log.level 应该是 debug、info、warn、error 之一", with("log", map[string]any{"level": "loud"})},
		{"时区类型不对", "timezone 应该是字符串", with("timezone", 8)},
	}
	for _, c := range cases {
		_, err := ConfigFromMap(c.section)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v，应包含 %q", c.name, err, c.want)
		}
	}
	// 报错里列出全部可用的项，不认识的键一眼能对出来
	if _, err := ConfigFromMap(with("addr", ":9700")); err == nil || !strings.Contains(err.Error(), strings.Join(configKeys, "、")) {
		t.Errorf("不认识的键时应列出可用的项: %v", err)
	}
	// 写错的不止一项时，每次报的是同一项
	two := with("zzz", 1, "addr", 1)
	for i := 0; i < 20; i++ {
		if _, err := ConfigFromMap(two); err == nil || !strings.Contains(err.Error(), "addr") {
			t.Fatalf("应先报排在前面的那一项: %v", err)
		}
	}
}

// 同一项环境变量设了的话，环境变量优先于配置文件；配置文件里缺的必填项，环境变量给了也算。
func TestConfigFromMapEnvWins(t *testing.T) {
	quietEnv(t)
	t.Setenv(EnvServer, "http://from-env:8080")
	t.Setenv(EnvAddress, ":9702")
	got, err := ConfigFromMap(map[string]any{
		"server": "http://from-file:8080", "app": "orders", "token": "secret", "port": 9701, "advertise": "10.0.0.5:9701",
	})
	want := Config{Center: "http://from-env:8080", App: "orders", Token: "secret", Address: ":9702", Advertise: "10.0.0.5:9701"}
	if err != nil || got != want {
		t.Fatalf("ConfigFromMap = %+v, %v\nwant %+v", got, err, want)
	}

	quietEnv(t)
	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvApp, "demo")
	t.Setenv(EnvToken, "0123456789abcdef")
	if got, err := ConfigFromMap(map[string]any{"port": 9701}); err != nil || got.Address != ":9701" {
		t.Fatalf("必填的三项都在环境变量里时不应再报缺: %+v, %v", got, err)
	}

	// 应用设置也是环境变量优先
	quietEnv(t)
	t.Setenv(EnvServer, "http://job-center:8080")
	t.Setenv(EnvApp, "orders")
	t.Setenv(EnvToken, "secret")
	t.Setenv(EnvAutoCreate, "false")
	t.Setenv(EnvRetentionDays, "14")
	got, err = ConfigFromMap(map[string]any{
		"auto-create": true, "timezone": "Asia/Shanghai", "retention-days": 7, "log-level": "debug",
	})
	want2 := Config{Center: "http://job-center:8080", App: "orders", Token: "secret", Timezone: "Asia/Shanghai", RetentionDays: 14, LogLevel: "debug"}
	if err != nil || got != want2 {
		t.Fatalf("环境变量应盖过配置文件里的应用设置: %+v, %v\nwant %+v", got, err, want2)
	}
}

func TestConfigure(t *testing.T) {
	resetDefault()
	quietEnv(t)

	// 配置不对，当场报错
	if err := Configure(map[string]any{"app": "demo", "token": "0123456789abcdef"}); err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("缺 server 应报错: %v", err)
	}
	if err := Configure(nil); err == nil {
		t.Fatal("空配置应报错")
	}

	// 任务先登记、配置后给，都行
	MustRegister(nopJob("a"))
	section := map[string]any{"server": "http://127.0.0.1:1", "app": "demo", "token": "0123456789abcdef", "port": 0, "advertise": "127.0.0.1:9700"}
	if err := Configure(section); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	exe, err := Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	if exe.cfg.App != "demo" || exe.cfg.Address != ":0" || exe.cfg.ShutdownTimeout != defaultShutdownWait {
		t.Errorf("默认执行器应按 Configure 给的配置建: %+v", exe.cfg)
	}
	if jobs := exe.Jobs(); !reflect.DeepEqual(jobs, []string{"a"}) {
		t.Errorf("先登记的任务应登记在默认执行器上: %v", jobs)
	}

	// 默认执行器建好之后，再配置不起作用
	if err := Configure(section); err == nil || !strings.Contains(err.Error(), "之前调用") {
		t.Fatalf("建好之后 Configure 应报错: %v", err)
	}

	resetDefault()
}

// enabled: false：执行器不启动，不连中心、不监听端口；任务照常登记，Start 照样等到 ctx 结束。
func TestConfigureDisabled(t *testing.T) {
	resetDefault()
	t.Cleanup(resetDefault)
	quietEnv(t)

	if err := Configure(map[string]any{"enabled": false}); err != nil {
		t.Fatalf("关掉执行器时不该要求 server、app、token: %v", err)
	}
	if _, err := Default(); !errors.Is(err, errDisabled) {
		t.Fatalf("Default 应说明执行器没有启用: %v", err)
	}
	MustRegister(nopJob("a")) // 关掉之后登记任务也不报错
	if jobs := Jobs(); !reflect.DeepEqual(jobs, []string{"a"}) {
		t.Fatalf("关掉时登记的任务应先记着: %v", jobs)
	}
	if _, err := New(Config{Disabled: true}); !errors.Is(err, errDisabled) {
		t.Fatalf("New 应说明执行器没有启用: %v", err)
	}
	rec := httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "没有启用") {
		t.Fatalf("关掉时接口应回 503 并说明原因: %d %s", rec.Code, rec.Body.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Start(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("ctx 还没结束，Start 不该返回: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 结束后 Start 应返回")
	}

	// 没有关掉时照常
	resetDefault()
	on := map[string]any{"enabled": "true", "server": "http://127.0.0.1:1", "app": "demo", "token": "0123456789abcdef", "port": 0}
	if err := Configure(on); err != nil {
		t.Fatalf("enabled: true 应照常配置: %v", err)
	}
	if _, err := Default(); err != nil {
		t.Fatalf("Default: %v", err)
	}
	resetDefault()
}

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

// quietEnv 将 SDK 读取的环境变量全部置空，避免开发机上已设置的变量影响用例。
func quietEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvServer, EnvApp, EnvToken, EnvAddress, EnvAdvertise, EnvName, EnvVersion,
		EnvAutoCreate, EnvTimezone, EnvRetentionDays, EnvLogLevel, EnvMaxReportBytes,
	} {
		t.Setenv(name, "")
	}
}

// 各配置库解析出的表结构相近，区别在于键的写法和数字的类型：YAML 库为 int，TOML 库为 int64，JSON 为 float64。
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
		"YAML：连字符的键，address 为完整的监听地址": {
			"server": " http://job-center:8080 ", "app": "orders", "token": " secret ", "address": "10.0.0.5:9701",
			"advertise": " 10.0.0.5:9701 ", "instance-name": "orders-1", "version": "v1.2.3", "shutdown-timeout": "1m30s",
		},
		"TOML：下划线的键，port 和 bind 分开指定": {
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
			t.Errorf("%s: 传入 New 不应报错: %v", name, err)
		}
	}

	// 只写三项必填项：其余留空，默认值由 New 填充
	got, err := ConfigFromMap(map[string]any{"server": "http://job-center:8080", "app": "orders", "token": "secret"})
	if err != nil || got != (Config{Center: "http://job-center:8080", App: "orders", Token: "secret"}) {
		t.Fatalf("只写三项必填项: %+v, %v", got, err)
	}

	// port 和 bind 的其他写法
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

// 应用设置的四项：支持三种键的写法，也支持嵌套一层的 log 表；未写的留空，默认值由 New 填充。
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
		"TOML：下划线的键，开关为字符串，数字为 int64": {
			"server": "http://job-center:8080", "app": "orders", "token": "secret",
			"auto_create": "true", "timezone": "Asia/Shanghai", "retention_days": int64(7), "log_level": "Debug",
		},
		"JSON：驼峰的键，日志级别嵌套一层": {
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
	// 未写：均留空
	got, err := ConfigFromMap(base)
	if err != nil || got.AutoCreate || got.Timezone != "" || got.RetentionDays != 0 || got.LogLevel != "" {
		t.Fatalf("未写应用设置时应全部留空: %+v, %v", got, err)
	}
	// 保留天数：留空、空串、0 均视为未设置；-1 表示永久保留
	for value, days := range map[any]int{nil: 0, "": 0, "  ": 0, 0: 0, int64(0): 0, "0": 0, -1: -1, "3650": 3650} {
		section := map[string]any{"server": base["server"], "app": base["app"], "token": base["token"], "retention-days": value}
		cfg, err := ConfigFromMap(section)
		if err != nil || cfg.RetentionDays != days {
			t.Errorf("retention-days=%v: %d, %v，应为 %d", value, cfg.RetentionDays, err, days)
		}
	}
	// 时区、级别在此只检查格式，取值是否合法由 New 检查
	cfg, err := ConfigFromMap(map[string]any{"server": base["server"], "app": base["app"], "token": base["token"], "timezone": "Asia/Shanghai", "log-level": "warn"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(cfg)
	if err != nil || e.cfg.Timezone != "Asia/Shanghai" || e.cfg.LogLevel != "warn" || e.cfg.minLevel != slog.LevelWarn || e.cfg.RetentionDays != defaultRetention {
		t.Errorf("New 应填充默认值并计算出级别: %+v, %v", e.cfg, err)
	}
}

// 单次请求的体积上限 max-report-bytes：纯数字按字节，字符串可带单位 KB、MB（不区分大小写）；
// 留空、0 视为未设置（默认值由 New 填充）；环境变量已设置时优先；取值非法时报错并指出该项、当前值和范围。
func TestConfigFromMapMaxReportBytes(t *testing.T) {
	quietEnv(t)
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
		key   string
		value any
		want  int
	}{
		{"max-report-bytes", "2MB", 2 << 20},
		{"max_report_bytes", "1048576", 1 << 20},
		{"maxReportBytes", int64(2097152), 2 << 20},
		{"max-report-bytes", float64(3145728), 3 << 20},
		{"max-report-bytes", " 8mb ", 8 << 20},
		{"max-report-bytes", "1.5MB", 3 << 19},
		{"max-report-bytes", "4 MB", 4 << 20},
		{"max-report-bytes", 65536, 65536},
		{"max-report-bytes", "16MB", 16777216},
	} {
		cfg, err := ConfigFromMap(with(c.key, c.value))
		if err != nil || cfg.MaxReportBytes != c.want {
			t.Errorf("%s=%v: MaxReportBytes=%d, err=%v，应为 %d", c.key, c.value, cfg.MaxReportBytes, err, c.want)
			continue
		}
		e, err := New(cfg)
		if err != nil || e.reportBytes != c.want {
			t.Errorf("%s=%v: New 后 reportBytes=%d, err=%v，应为 %d", c.key, c.value, e.reportBytes, err, c.want)
		}
	}
	// 未写、留空、写 0：均视为未设置，默认 4194304
	for _, value := range []any{nil, "", "  ", 0, int64(0), "0", "0MB"} {
		cfg, err := ConfigFromMap(with("max-report-bytes", value))
		if err != nil || cfg.MaxReportBytes != 0 {
			t.Errorf("max-report-bytes=%v: 应视为未设置，实际 %d, %v", value, cfg.MaxReportBytes, err)
			continue
		}
		e, err := New(cfg)
		if err != nil || e.reportBytes != 4194304 {
			t.Errorf("max-report-bytes=%v: 未设置时上限应为 4194304，实际 %d, %v", value, e.reportBytes, err)
		}
	}
	// 取值非法：类型错误、单位不认识、不是数字、换算结果不是整数字节、太小、太大
	for _, c := range []struct {
		value any
		shown string
	}{
		{1000, "1000"}, {20000000, "20000000"}, {"1.5KB", `"1.5KB"`}, {"32MB", `"32MB"`},
		{"4XB", `"4XB"`}, {"soon", `"soon"`}, {-5, "-5"}, {true, "true"}, {1.5, "1.5"}, {"0.1KB", `"0.1KB"`},
	} {
		_, err := ConfigFromMap(with("max-report-bytes", c.value))
		if err == nil || !strings.Contains(err.Error(), "max-report-bytes") || !strings.Contains(err.Error(), c.shown) ||
			!strings.Contains(err.Error(), "65536–16777216") {
			t.Errorf("max-report-bytes=%v: 应报错并指出该项、当前值和范围，实际为 %v", c.value, err)
		}
	}

	// 同一项的环境变量已设置时，环境变量优先于配置文件
	quietEnv(t)
	t.Setenv(EnvServer, "http://job-center:8080")
	t.Setenv(EnvApp, "orders")
	t.Setenv(EnvToken, "secret")
	t.Setenv(EnvMaxReportBytes, "512KB")
	got, err := ConfigFromMap(with("max-report-bytes", "2MB"))
	if err != nil || got.rawMaxReportBytes != "512KB" || got.MaxReportBytes != 0 {
		t.Fatalf("环境变量应优先于配置文件: %+v, %v", got, err)
	}
	e, err := New(got)
	if err != nil || e.reportBytes != 512<<10 {
		t.Errorf("JOB_CENTER_MAX_REPORT_BYTES=512KB 应生效: reportBytes=%d, err=%v", e.reportBytes, err)
	}
	// 环境变量写 0 表示未设置：仍以环境变量为准（默认值），配置文件中的值不生效
	t.Setenv(EnvMaxReportBytes, "0")
	got, err = ConfigFromMap(with("max-report-bytes", "2MB"))
	if e, err = New(got); err != nil || e.reportBytes != 4194304 {
		t.Errorf("JOB_CENTER_MAX_REPORT_BYTES=0 应使用默认值: reportBytes=%d, err=%v", e.reportBytes, err)
	}
	// 环境变量取值非法时照常报错，指出的是环境变量而不是配置文件中的值
	t.Setenv(EnvMaxReportBytes, "4XB")
	got, err = ConfigFromMap(with("max-report-bytes", "2MB"))
	if err != nil {
		t.Fatalf("取值非法的检查在 New 中进行，ConfigFromMap 不应报错: %v", err)
	}
	_, err = New(got)
	assertBadReportBytes(t, err, EnvMaxReportBytes, `"4XB"`)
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
		{"空的配置段", "至少包含 server、app、token", nil},
		{"缺两项", "缺少必填项：app、token", map[string]any{"server": "http://job-center:8080"}},
		{"server 为空值", "缺少必填项：server", with("server", "  ")},
		{"不支持的键", "addr 不支持", with("addr", ":9700")},
		{"令牌未加引号，被解析为数字", "token 类型错误：应为字符串", with("token", 1234567890123456)},
		{"端口超出范围", "port 取值非法：应为 0–65535", with("port", 70000)},
		{"同时写了两种监听地址", "只能使用一种", with("address", ":9700", "port", 9700)},
		{"时长格式错误", "shutdown-timeout 取值非法", with("shutdown-timeout", "soon")},
		{"时长为负数", "shutdown-timeout 取值非法：不能为负数", with("shutdown-timeout", "-5s")},
		{"时长类型错误", "shutdown-timeout 类型错误：应为时长", with("shutdown-timeout", true)},
		{"enabled 取值非法", "enabled 取值非法：应为 true 或 false", with("enabled", "nope")},
		{"auto-create 取值非法", "auto-create 取值非法：应为 true 或 false", with("auto-create", "yes")},
		{"保留天数超限", "retention-days 取值非法：应为 1–3650", with("retention-days", 3651)},
		{"保留天数为 -2", "retention-days 取值非法：应为 1–3650", with("retention-days", -2)},
		{"保留天数类型错误", "retention-days 取值非法：应为 1–3650", with("retention-days", "7 days")},
		{"日志级别无法识别", "log-level 取值非法：应为 debug、info、warn、error 之一", with("log-level", "loud")},
		{"日志级别类型错误", "log-level 类型错误：应为字符串", with("log-level", 1)},
		{"log 不是表", "log 格式错误", with("log", "debug")},
		{"log 中有不支持的项", "log.format 不支持：仅支持 log.level", with("log", map[string]any{"format": "json"})},
		{"log.level 无法识别", "log.level 取值非法：应为 debug、info、warn、error 之一", with("log", map[string]any{"level": "loud"})},
		{"时区类型错误", "timezone 类型错误：应为字符串", with("timezone", 8)},
	}
	for _, c := range cases {
		_, err := ConfigFromMap(c.section)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v，应包含 %q", c.name, err, c.want)
		}
	}
	// 报错中列出全部可用项，便于核对该键
	if _, err := ConfigFromMap(with("addr", ":9700")); err == nil || !strings.Contains(err.Error(), strings.Join(configKeys, "、")) {
		t.Errorf("不支持的键应列出可用配置项: %v", err)
	}
	// 多项配置错误时，每次报出的是同一项
	two := with("zzz", 1, "addr", 1)
	for i := 0; i < 20; i++ {
		if _, err := ConfigFromMap(two); err == nil || !strings.Contains(err.Error(), "addr") {
			t.Fatalf("应先报排在前面的那一项: %v", err)
		}
	}
}

// 同一项的环境变量已设置时，环境变量优先于配置文件；配置文件缺少的必填项由环境变量提供时同样有效。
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
		t.Fatalf("三项必填项均在环境变量中时不应报缺失: %+v, %v", got, err)
	}

	// 应用设置同样以环境变量优先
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
		t.Fatalf("环境变量应优先于配置文件中的应用设置: %+v, %v\nwant %+v", got, err, want2)
	}
}

func TestConfigure(t *testing.T) {
	resetDefault()
	quietEnv(t)

	// 配置错误立即报错
	if err := Configure(map[string]any{"app": "demo", "token": "0123456789abcdef"}); err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("缺 server 应报错: %v", err)
	}
	if err := Configure(nil); err == nil {
		t.Fatal("空配置应报错")
	}

	// 先注册任务、后提供配置均可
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
		t.Errorf("默认执行器应按 Configure 提供的配置创建: %+v", exe.cfg)
	}
	if jobs := exe.Jobs(); !reflect.DeepEqual(jobs, []string{"a"}) {
		t.Errorf("先注册的任务应注册在默认执行器上: %v", jobs)
	}

	// 默认执行器创建后，再配置不生效
	if err := Configure(section); err == nil || !strings.Contains(err.Error(), "之前调用") {
		t.Fatalf("创建后 Configure 应报错: %v", err)
	}

	resetDefault()
}

// enabled: false：执行器不启动，不连接中心、不监听端口；任务照常注册，Start 仍等待至 ctx 结束。
func TestConfigureDisabled(t *testing.T) {
	resetDefault()
	t.Cleanup(resetDefault)
	quietEnv(t)

	if err := Configure(map[string]any{"enabled": false}); err != nil {
		t.Fatalf("关闭执行器时不应要求 server、app、token: %v", err)
	}
	if _, err := Default(); !errors.Is(err, errDisabled) {
		t.Fatalf("Default 应说明执行器未启用: %v", err)
	}
	MustRegister(nopJob("a")) // 关闭后注册任务同样不报错
	if jobs := Jobs(); !reflect.DeepEqual(jobs, []string{"a"}) {
		t.Fatalf("关闭时注册的任务应先暂存: %v", jobs)
	}
	if _, err := New(Config{Disabled: true}); !errors.Is(err, errDisabled) {
		t.Fatalf("New 应说明执行器未启用: %v", err)
	}
	rec := httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "未启用") {
		t.Fatalf("关闭时接口应返回 503 并说明原因: %d %s", rec.Code, rec.Body.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Start(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("ctx 未结束时 Start 不应返回: %v", err)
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

	// 未关闭时照常
	resetDefault()
	on := map[string]any{"enabled": "true", "server": "http://127.0.0.1:1", "app": "demo", "token": "0123456789abcdef", "port": 0}
	if err := Configure(on); err != nil {
		t.Fatalf("enabled: true 时应正常配置: %v", err)
	}
	if _, err := Default(); err != nil {
		t.Fatalf("Default: %v", err)
	}
	resetDefault()
}

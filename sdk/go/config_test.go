package jobcenter

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// quietEnv 将 SDK 读取的环境变量全部置空，避免开发机上已设置的变量影响用例。
func quietEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvServer, EnvApp, EnvToken, EnvAddress, EnvAdvertise, EnvName, EnvVersion,
		EnvAutoCreate, EnvTimezone, EnvRetentionDays, EnvLogLevel, EnvMaxReportSize, EnvMaxReportUnit,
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

// 单次请求的体积上限 max-report-size、max-report-unit：数值支持三种键的写法和各配置库解析出的数字类型（字符串须为整数），
// 单位不区分大小写；留空、0 视为未设置（默认值由 New 填充）；环境变量已设置时优先；取值非法时报错并指出该项、当前值和范围。
func TestConfigFromMapMaxReport(t *testing.T) {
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
	// pair 构造同时写数值与单位的配置段；unit 为 nil 时不写单位
	pair := func(size, unit any) map[string]any {
		if unit == nil {
			return with("max-report-size", size)
		}
		return with("max-report-size", size, "max-report-unit", unit)
	}
	for _, c := range []struct {
		sizeKey, unitKey string
		size, unit       any
		wantSize         int    // ConfigFromMap 的结果：未写时为 0
		wantUnit         string // ConfigFromMap 的结果：未写时为空，写了的保留原文，大小写由 New 统一
		wantBytes        int    // New 之后执行器的上限
	}{
		{"max-report-size", "max-report-unit", 2, "MB", 2, "MB", 2 << 20},
		{"max_report_size", "max_report_unit", "512", "KB", 512, "KB", 512 << 10},
		{"maxReportSize", "maxReportUnit", int64(3), "mb", 3, "mb", 3 << 20},
		{"max-report-size", "max-report-unit", float64(4), "Mb", 4, "Mb", 4 << 20},
		{"max-report-size", "max-report-unit", " 8 ", " MB ", 8, "MB", 8 << 20},
		{"max-report-size", "max-report-unit", 64, "kb", 64, "kb", 64 << 10},
		{"max-report-size", "max-report-unit", "16384", "KB", 16384, "KB", 16 << 20},
		{"max-report-size", "max-report-unit", 1, "MB", 1, "MB", 1 << 20},
		{"max-report-size", "", 16, nil, 16, "", 16 << 20},
	} {
		pairs := []any{c.sizeKey, c.size}
		if c.unitKey != "" {
			pairs = append(pairs, c.unitKey, c.unit)
		}
		cfg, err := ConfigFromMap(with(pairs...))
		if err != nil || cfg.MaxReportSize != c.wantSize || cfg.MaxReportUnit != c.wantUnit {
			t.Errorf("%s=%v %s=%v: MaxReportSize=%d MaxReportUnit=%q, err=%v，应为 %d %q",
				c.sizeKey, c.size, c.unitKey, c.unit, cfg.MaxReportSize, cfg.MaxReportUnit, err, c.wantSize, c.wantUnit)
			continue
		}
		e, err := New(cfg)
		wantUnit := c.wantUnit // New 之后单位统一为大写，未设置时为默认的 MB
		if wantUnit == "" {
			wantUnit = DefaultMaxReportUnit
		}
		if err != nil || e.reportBytes != c.wantBytes || e.cfg.MaxReportUnit != strings.ToUpper(wantUnit) {
			t.Errorf("%s=%v %s=%v: New 后 reportBytes=%d MaxReportUnit=%q, err=%v，应为 %d %q",
				c.sizeKey, c.size, c.unitKey, c.unit, e.reportBytes, e.cfg.MaxReportUnit, err, c.wantBytes, strings.ToUpper(wantUnit))
		}
	}
	// 未写、留空、写 0：均视为未设置，默认 1048576（1 MB）
	for _, c := range []struct {
		key    string
		values []any
	}{
		{"max-report-size", []any{nil, "", "  ", 0, int64(0), "0"}},
		{"max-report-unit", []any{nil, "", "  "}},
	} {
		for _, value := range c.values {
			cfg, err := ConfigFromMap(with(c.key, value))
			if err != nil || cfg.MaxReportSize != 0 || cfg.MaxReportUnit != "" {
				t.Errorf("%s=%v: 应视为未设置，实际 %d %q, %v", c.key, value, cfg.MaxReportSize, cfg.MaxReportUnit, err)
				continue
			}
			e, err := New(cfg)
			if err != nil || e.reportBytes != 1<<20 {
				t.Errorf("%s=%v: 未设置时上限应为 1048576，实际 %d, %v", c.key, value, e.reportBytes, err)
			}
		}
	}
	// 数值不是整数
	for _, c := range []struct {
		value any
		shown string
	}{
		{"soon", `"soon"`}, {true, "true"}, {1.5, "1.5"}, {"512KB", `"512KB"`},
	} {
		_, err := ConfigFromMap(with("max-report-size", c.value))
		assertBadReport(t, err, "max-report-size", c.shown)
	}
	// 单位无法识别、单位类型错误
	for _, value := range []string{"GB", "bytes", "K"} {
		_, err := ConfigFromMap(with("max-report-unit", value))
		assertBadReport(t, err, "max-report-unit", strconv.Quote(value), "KB 或 MB")
	}
	_, err := ConfigFromMap(with("max-report-unit", 1024))
	assertBadReport(t, err, "max-report-unit", "类型错误：应为字符串")
	// 数值为负数；数值与单位的乘积不足 64 KB、超过 16 MB
	for _, c := range []struct {
		size, unit any
		shown      string
	}{
		{"-5", nil, "-5"}, {-5, "KB", "-5"},
		{1, "KB", "1 KB（1024 字节）"}, {"63", "kb", "63 KB（64512 字节）"}, {20000, "KB", "20000 KB（20480000 字节）"},
		{17, "MB", "17 MB（17825792 字节）"}, {17, nil, "17 MB（17825792 字节）"},
	} {
		_, err := ConfigFromMap(pair(c.size, c.unit))
		assertBadReport(t, err, "max-report-size", c.shown)
	}

	// 同一项的环境变量已设置时，环境变量优先于配置文件
	quietEnv(t)
	t.Setenv(EnvServer, "http://job-center:8080")
	t.Setenv(EnvApp, "orders")
	t.Setenv(EnvToken, "secret")
	file := map[string]any{"max-report-size": 2, "max-report-unit": "MB"}
	// load 按当前的环境变量重新读取配置文件：New 中的检查使用 ConfigFromMap 当时记录的环境变量原文，不再次读取环境变量
	load := func() Config {
		t.Helper()
		got, err := ConfigFromMap(file)
		if err != nil {
			t.Fatalf("环境变量优先于配置文件，ConfigFromMap 不应报错: %v", err)
		}
		return got
	}
	check := func(wantBytes int, wantSize int, wantUnit string, what string) {
		t.Helper()
		e, err := New(load())
		if err != nil || e.reportBytes != wantBytes || e.cfg.MaxReportSize != wantSize || e.cfg.MaxReportUnit != wantUnit {
			t.Errorf("%s: 上限为 %d %s（%d 字节），应为 %d %s（%d 字节），err=%v",
				what, e.cfg.MaxReportSize, e.cfg.MaxReportUnit, e.reportBytes, wantSize, wantUnit, wantBytes, err)
		}
	}
	t.Setenv(EnvMaxReportSize, "512")
	t.Setenv(EnvMaxReportUnit, "KB")
	if got := load(); got.rawMaxReportSize != "512" || got.rawMaxReportUnit != "KB" || got.MaxReportSize != 0 || got.MaxReportUnit != "" {
		t.Fatalf("环境变量应优先于配置文件: %+v", got)
	}
	check(512<<10, 512, "KB", "JOB_CENTER_MAX_REPORT_SIZE=512 JOB_CENTER_MAX_REPORT_UNIT=KB 应生效")
	// 只设置数值的环境变量：单位取配置文件中的值；只设置单位的环境变量：数值取配置文件中的值
	t.Setenv(EnvMaxReportUnit, "")
	file = map[string]any{"max-report-size": 2, "max-report-unit": "KB"}
	check(512<<10, 512, "KB", "单位未由环境变量设置时应取配置文件中的值")
	t.Setenv(EnvMaxReportSize, "")
	t.Setenv(EnvMaxReportUnit, "KB")
	file = map[string]any{"max-report-size": 64, "max-report-unit": "MB"}
	check(64<<10, 64, "KB", "数值未由环境变量设置时应取配置文件中的值")
	// 环境变量写 0 表示未设置：仍以环境变量为准（默认值），配置文件中的值不生效
	t.Setenv(EnvMaxReportSize, "0")
	t.Setenv(EnvMaxReportUnit, "")
	file = map[string]any{"max-report-size": 2, "max-report-unit": "MB"}
	check(1<<20, 1, "MB", "JOB_CENTER_MAX_REPORT_SIZE=0 应使用默认值")
	// 只设置单位、数值未设置时按默认的数值 1 换算：1 KB 低于下限，由 New 报错
	t.Setenv(EnvMaxReportSize, "")
	t.Setenv(EnvMaxReportUnit, "KB")
	file = map[string]any{"log-level": "debug"}
	_, err = New(load())
	assertBadReport(t, err, "Config.MaxReportSize", "1 KB（1024 字节）", "65536–16777216")
	// 环境变量取值非法时由 New 报错，指出的是环境变量而不是配置文件中的值，ConfigFromMap 不报错
	t.Setenv(EnvMaxReportSize, "abc")
	_, err = New(load())
	assertBadReport(t, err, EnvMaxReportSize, `"abc"`)
	t.Setenv(EnvMaxReportSize, "20000")
	t.Setenv(EnvMaxReportUnit, "KB")
	_, err = New(load())
	assertBadReport(t, err, EnvMaxReportSize, "20000 KB（20480000 字节）", "65536–16777216")
	t.Setenv(EnvMaxReportSize, "")
	t.Setenv(EnvMaxReportUnit, "GB")
	_, err = New(load())
	assertBadReport(t, err, EnvMaxReportUnit, `"GB"`, "KB 或 MB")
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
		{"上限数值类型错误", `max-report-size 取值非法："soon"`, with("max-report-size", "soon")},
		{"上限单位无法识别", `max-report-unit 取值非法："GB"（应为 KB 或 MB）`, with("max-report-unit", "GB")},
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

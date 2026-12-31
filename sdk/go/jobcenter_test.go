package jobcenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- 模拟中心 ----------

// fakeCenter 模拟调度中心：记录执行器上报的心跳、日志和结果，并可制造若干次失败。
type fakeCenter struct {
	srv   *httptest.Server
	token string

	mu        sync.Mutex
	beatSec   int // 中心建议的心跳间隔
	beatFailN int // 接下来该次数的心跳返回 503
	beats     []heartbeatRequest
	beatAt    []time.Time // 与 beats 一一对应：每次成功心跳的到达时刻
	tryTimes  []time.Time // 每次心跳尝试的到达时刻，包括失败和成功的
	reports   map[string]reportRequest
	logs      map[string][]logLine
	failN     int // 接下来该次数的日志推送、结果上报均返回 503
}

func newFakeCenter(t *testing.T) *fakeCenter {
	t.Helper()
	f := &fakeCenter{
		token:   "t0ken-0123456789abcdef",
		beatSec: 30,
		reports: map[string]reportRequest{},
		logs:    map[string][]logLine{},
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func ok(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "ok", "data": data})
}

func (f *fakeCenter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Header.Get(TokenHeader) != f.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	p := req.URL.Path
	const prefix = "/api/v1/executor/runs/"
	switch {
	case req.Method == http.MethodPost && p == "/api/v1/executor/heartbeat":
		var in heartbeatRequest
		_ = json.NewDecoder(req.Body).Decode(&in)
		f.mu.Lock()
		f.tryTimes = append(f.tryTimes, time.Now())
		if f.beatFailN > 0 {
			f.beatFailN--
			f.mu.Unlock()
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f.beats = append(f.beats, in)
		f.beatAt = append(f.beatAt, time.Now())
		sec := f.beatSec
		f.mu.Unlock()
		ok(w, heartbeatResponse{HeartbeatSec: sec})
	case req.Method == http.MethodPost && strings.HasPrefix(p, prefix):
		id := strings.TrimSuffix(strings.TrimPrefix(p, prefix), "/logs")
		id = strings.TrimSuffix(id, "/report")
		f.mu.Lock()
		if f.failN > 0 {
			f.failN--
			f.mu.Unlock()
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if strings.HasSuffix(p, "/logs") {
			var in logsRequest
			_ = json.NewDecoder(req.Body).Decode(&in)
			f.logs[id] = append(f.logs[id], in.Lines...)
			f.mu.Unlock()
			ok(w, map[string]any{"accepted": len(in.Lines)})
			return
		}
		var in reportRequest
		_ = json.NewDecoder(req.Body).Decode(&in)
		f.reports[id] = in
		f.logs[id] = append(f.logs[id], in.Logs...)
		f.mu.Unlock()
		ok(w, map[string]any{"applied": true, "status": in.Status})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeCenter) beatCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.beats)
}

func (f *fakeCenter) beat(n int) heartbeatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.beats[n]
}

// beatTime 是第 n 次成功心跳到达的时刻。
func (f *fakeCenter) beatTime(n int) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.beatAt[n]
}

func (f *fakeCenter) setBeatSec(sec int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beatSec = sec
}

// failBeats 使接下来 n 次心跳失败。
func (f *fakeCenter) failBeats(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beatFailN = n
}

// tryGaps 返回相邻两次心跳尝试之间的间隔。
func (f *fakeCenter) tryGaps() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var gaps []time.Duration
	for i := 1; i < len(f.tryTimes); i++ {
		gaps = append(gaps, f.tryTimes[i].Sub(f.tryTimes[i-1]))
	}
	return gaps
}

func (f *fakeCenter) report(id string) (reportRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.reports[id]
	return r, ok
}

func (f *fakeCenter) lines(id string) []logLine {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]logLine(nil), f.logs[id]...)
}

func (f *fakeCenter) setFail(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failN = n
}

// ---------- 启动执行器 ----------

// testWriter 将 SDK 的日志写入测试日志：测试通过时不显示，失败时可查看过程。
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

type harness struct {
	t    *testing.T
	f    *fakeCenter
	e    *Executor
	addr string

	stop func()
	done <-chan error
}

func start(t *testing.T, jobs ...Job) *harness {
	t.Helper()
	return startWith(t, nil, jobs...)
}

// startWith 启动一个执行器，先由 tune 修改配置和模拟中心（须在第一次心跳之前修改中心）。
func startWith(t *testing.T, tune func(cfg *Config, f *fakeCenter), jobs ...Job) *harness {
	t.Helper()
	f := newFakeCenter(t)
	cfg := Config{
		Center:  f.srv.URL,
		App:     "demo",
		Token:   f.token,
		Address: "127.0.0.1:0",
		Name:    "inst-1",
		Version: "v1",
		Logger:  slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if tune != nil {
		tune(&cfg, f)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, j := range jobs {
		e.MustRegister(j)
	}
	h := &harness{t: t, f: f, e: e}
	ctx, stop := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- e.Start(ctx) }()
	h.stop, h.done = stop, ch
	waitFor(t, "第一次心跳", 3*time.Second, func() bool { return f.beatCount() >= 1 })
	h.addr = f.beat(0).Address
	if _, port, err := net.SplitHostPort(h.addr); err != nil || port == "0" {
		t.Fatalf("上报给中心的地址不是实际端口: %q", h.addr)
	}
	t.Cleanup(func() {
		if h.stop == nil {
			return
		}
		h.stop()
		select {
		case err := <-h.done:
			if err != nil {
				t.Errorf("Start 返回了错误: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("执行器未退出")
		}
	})
	return h
}

// stopExecutor 停止执行器并等待其返回。停止后清理时不再重复停止。
func (h *harness) stopExecutor() {
	h.t.Helper()
	h.stop()
	h.stop = nil
	select {
	case err := <-h.done:
		if err != nil {
			h.t.Errorf("Start 返回了错误: %v", err)
		}
	case <-time.After(10 * time.Second):
		h.t.Fatal("执行器未退出")
	}
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待 %s 超时：%s", timeout, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitReport(id string) reportRequest {
	h.t.Helper()
	waitFor(h.t, "执行 "+id+" 的结果", 5*time.Second, func() bool {
		_, ok := h.f.report(id)
		return ok
	})
	r, _ := h.f.report(id)
	return r
}

func jsonBody(v any) io.Reader {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return strings.NewReader(string(b))
}

// do 直接向执行器发送请求，模拟中心。
func (h *harness) do(method, path, token string, body io.Reader) (int, []byte) {
	h.t.Helper()
	req, err := http.NewRequest(method, "http://"+h.addr+path, body)
	if err != nil {
		h.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("请求执行器 %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, payload
}

func (h *harness) deliver(id, job string, timeoutSec int, param string) {
	h.t.Helper()
	body := runRequest{RunID: id, App: "demo", JobName: job, Param: param, TimeoutSec: timeoutSec, TriggeredAt: formatTime(time.Now())}
	status, payload := h.do(http.MethodPost, "/run", h.f.token, jsonBody(body))
	if status != http.StatusOK {
		h.t.Fatalf("下发执行 %s 返回 %d: %s", id, status, payload)
	}
}

func (h *harness) status(id string) runStatus {
	h.t.Helper()
	status, payload := h.do(http.MethodGet, "/run/"+id+"/status", h.f.token, nil)
	var out runStatus
	_ = json.Unmarshal(payload, &out)
	if status != http.StatusOK {
		h.t.Fatalf("查询 %s 的状态返回 %d: %s", id, status, payload)
	}
	return out
}

func (h *harness) cancelled(id string) bool {
	r := h.e.lookup(id)
	return r != nil && r.ctx.Err() != nil
}

func messages(lines []logLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Message
	}
	return out
}

func assertHas(t *testing.T, lines []logLine, want ...string) {
	t.Helper()
	for _, w := range want {
		found := false
		for _, s := range messages(lines) {
			found = found || s == w
		}
		if !found {
			t.Errorf("日志里缺 %q：\n%s", w, strings.Join(messages(lines), "\n"))
		}
	}
}

func levelOf(lines []logLine, message string) string {
	for _, l := range lines {
		if l.Message == message {
			return l.Level
		}
	}
	return ""
}

// assertBefore 断言 first 行位于 last 行之前。
func assertBefore(t *testing.T, lines []logLine, first, last string) {
	t.Helper()
	i, j := -1, -1
	for n, l := range lines {
		if i < 0 && l.Message == first {
			i = n
		}
		if l.Message == last {
			j = n
		}
	}
	if i < 0 || j < 0 || i > j {
		t.Fatalf("日志中 %q 应位于 %q 之前：\n%s", first, last, strings.Join(messages(lines), "\n"))
	}
}

func utf8Intact(s string) bool {
	for _, r := range s {
		if r == '\uFFFD' {
			return false
		}
	}
	return true
}

// ---------- 配置与注册 ----------

func TestNewFillsDefaultsAndInfersAddress(t *testing.T) {
	base := Config{Center: " http://job-center:8080/ ", App: "orders", Token: "secret-token"}
	e, err := New(base)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if e.cfg.Center != "http://job-center:8080" {
		t.Errorf("中心地址 %q，应去除首尾空白和斜杠", e.cfg.Center)
	}
	if e.cfg.Address != DefaultAddress {
		t.Errorf("监听地址 %q，默认应为 %s", e.cfg.Address, DefaultAddress)
	}
	if e.cfg.ShutdownTimeout != defaultShutdownWait {
		t.Errorf("ShutdownTimeout %s，默认应为 %s", e.cfg.ShutdownTimeout, defaultShutdownWait)
	}
	if e.cfg.Name == "" {
		t.Error("实例名默认应为主机名")
	}
	if _, port, _ := net.SplitHostPort(e.Address()); port != "9700" {
		t.Errorf("上报给中心的地址 %q 端口错误", e.Address())
	}

	for _, tc := range []struct {
		name    string
		address string
		want    string // 为空：应推断出一个具体的 IP
	}{
		{"具体地址", "10.0.0.5:9700", "10.0.0.5:9700"},
		{"回环", "127.0.0.1:9711", "127.0.0.1:9711"},
		{"所有网卡", "0.0.0.0:9700", ""},
		{"未写主机", ":9700", ""},
	} {
		e, err := New(Config{Center: base.Center, App: base.App, Token: base.Token, Address: tc.address})
		if err != nil {
			t.Fatalf("%s: New: %v", tc.name, err)
		}
		host, port, _ := net.SplitHostPort(e.Address())
		if tc.want != "" && e.Address() != tc.want {
			t.Errorf("%s: 地址 %q，应为 %q", tc.name, e.Address(), tc.want)
		}
		if tc.want == "" && (isUnspecified(host) || net.ParseIP(host) == nil) {
			t.Errorf("%s: 监听所有网卡时应上报一个具体的 IP，实际为 %q", tc.name, e.Address())
		}
		_, wantPort, _ := net.SplitHostPort(tc.address)
		if port != wantPort {
			t.Errorf("%s: 端口 %q，应为 %q", tc.name, port, wantPort)
		}
	}

	e, err = New(Config{Center: base.Center, App: base.App, Token: base.Token, Address: "0.0.0.0:9700", Advertise: "jobs.internal:1"})
	if err != nil || e.Address() != "jobs.internal:1" {
		t.Errorf("指定 Advertise 时应按原值使用：err=%v address=%q", err, e.Address())
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	good := Config{Center: "http://c:8080", App: "orders", Token: "secret-token"}
	cases := map[string]func(*Config){
		"没有中心地址":   func(c *Config) { c.Center = "" },
		"中心地址没有协议": func(c *Config) { c.Center = "job-center:8080" },
		"中心地址协议错误": func(c *Config) { c.Center = "ftp://job-center" },
		"中心地址没有主机": func(c *Config) { c.Center = "http://" },
		"没有应用名":    func(c *Config) { c.App = "" },
		"应用名含空格":   func(c *Config) { c.App = "order sys" },
		"应用名太长":    func(c *Config) { c.App = strings.Repeat("a", 64) },
		"没有令牌":     func(c *Config) { c.Token = "" },
		"令牌中含空格":   func(c *Config) { c.Token = "abc def" },
		"监听地址没有端口": func(c *Config) { c.Address = "9700" },
		"回调地址没有主机": func(c *Config) { c.Advertise = ":9700" },
		"关闭等待为负数":  func(c *Config) { c.ShutdownTimeout = -time.Second },
		"时区不合法":    func(c *Config) { c.Timezone = "Mars/Olympus" },
		"保留天数超限":   func(c *Config) { c.RetentionDays = 3651 },
		"保留天数为 -2": func(c *Config) { c.RetentionDays = -2 },
		"日志级别不合法":  func(c *Config) { c.LogLevel = "loud" },
	}
	for name, tune := range cases {
		cfg := good
		tune(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s：应报错", name)
		}
	}
}

// newDefaults 创建一个只配置了三项必填项的执行器，用于查看 New 填充的默认值。
func newDefaults(t *testing.T) Config {
	t.Helper()
	e, err := New(Config{Center: "http://c:8080", App: "orders", Token: "secret-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e.cfg
}

func TestConfigFromEnv(t *testing.T) {
	quietEnv(t)
	if cfg := ConfigFromEnv(); cfg != (Config{}) {
		t.Errorf("环境变量均未设置时应为零值，实际为 %+v", cfg)
	}
	t.Setenv(EnvServer, " http://job-center:8080 ")
	t.Setenv(EnvApp, "orders")
	t.Setenv(EnvToken, " secret ")
	t.Setenv(EnvAddress, ":9701")
	t.Setenv(EnvAdvertise, "10.0.0.5:9701")
	t.Setenv(EnvName, "orders-1")
	t.Setenv(EnvVersion, "v1.2.3")
	want := Config{Center: "http://job-center:8080", App: "orders", Token: "secret", Address: ":9701", Advertise: "10.0.0.5:9701", Name: "orders-1", Version: "v1.2.3"}
	if cfg := ConfigFromEnv(); cfg != want {
		t.Errorf("ConfigFromEnv() = %+v，应为 %+v", cfg, want)
	}
}

// 未设置的应用设置由 New 填充默认值：保留 30 天、日志从 info 级别起上报、不自动注册、UTC。
func TestDefaultsForAppSettings(t *testing.T) {
	quietEnv(t)
	cfg := newDefaults(t)
	if cfg.AutoCreate || cfg.Timezone != "" || cfg.RetentionDays != defaultRetention || cfg.LogLevel != "info" || cfg.minLevel != slog.LevelInfo {
		t.Errorf("应用设置的默认值错误: autoCreate=%v timezone=%q retentionDays=%d logLevel=%q min=%v",
			cfg.AutoCreate, cfg.Timezone, cfg.RetentionDays, cfg.LogLevel, cfg.minLevel)
	}
	// 两个边界值均合法：-1 表示永久保留，3650 为上限；级别不区分大小写、允许首尾空白
	for name, want := range map[string]struct {
		tune func(*Config)
		days int
		min  slog.Level
	}{
		"永久保留":  {func(c *Config) { c.RetentionDays = -1 }, -1, slog.LevelInfo},
		"上限":    {func(c *Config) { c.RetentionDays = 3650 }, 3650, slog.LevelInfo},
		"级别大写":  {func(c *Config) { c.LogLevel = " ERROR " }, defaultRetention, slog.LevelError},
		"级别小写":  {func(c *Config) { c.LogLevel = "debug" }, defaultRetention, slog.LevelDebug},
		"时区带空白": {func(c *Config) { c.Timezone = " Asia/Shanghai " }, defaultRetention, slog.LevelInfo},
	} {
		c := Config{Center: "http://c:8080", App: "orders", Token: "secret-token"}
		want.tune(&c)
		e, err := New(c)
		if err != nil {
			t.Errorf("%s: New: %v", name, err)
			continue
		}
		if e.cfg.RetentionDays != want.days || e.cfg.minLevel != want.min {
			t.Errorf("%s: retentionDays=%d min=%v，应为 %d、%v", name, e.cfg.RetentionDays, e.cfg.minLevel, want.days, want.min)
		}
		if name == "时区带空白" && e.cfg.Timezone != "Asia/Shanghai" {
			t.Errorf("时区首尾的空白应去除: %q", e.cfg.Timezone)
		}
	}
}

// 环境变量中的应用设置同样被读取；布尔值、数字格式非法时 New 报错并指出变量名。
func TestConfigFromEnvAppSettings(t *testing.T) {
	quietEnv(t)
	t.Setenv(EnvServer, "http://c:8080")
	t.Setenv(EnvApp, "orders")
	t.Setenv(EnvToken, "secret-token")
	t.Setenv(EnvAutoCreate, " true ")
	t.Setenv(EnvTimezone, "Asia/Shanghai")
	t.Setenv(EnvRetentionDays, "7")
	t.Setenv(EnvLogLevel, "WARN")
	e, err := New(ConfigFromEnv())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !e.cfg.AutoCreate || e.cfg.Timezone != "Asia/Shanghai" || e.cfg.RetentionDays != 7 || e.cfg.LogLevel != "warn" || e.cfg.minLevel != slog.LevelWarn {
		t.Errorf("环境变量中的应用设置未读取: autoCreate=%v timezone=%q retentionDays=%d logLevel=%q",
			e.cfg.AutoCreate, e.cfg.Timezone, e.cfg.RetentionDays, e.cfg.LogLevel)
	}

	// 布尔值、数字格式非法：New 报错并指出变量名（每次报一个）
	for name, value := range map[string]string{EnvAutoCreate: "yes", EnvRetentionDays: "seven", EnvLogLevel: "loud"} {
		for _, n := range []string{EnvAutoCreate, EnvRetentionDays, EnvLogLevel} {
			t.Setenv(n, "")
		}
		t.Setenv(name, value)
		_, err := New(ConfigFromEnv())
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%q: 应报错并指出该变量，实际为 %v", name, value, err)
		}
	}
	// 格式合法但超出范围的取值，同样由 New 拒绝
	for _, n := range []string{EnvAutoCreate, EnvRetentionDays, EnvLogLevel} {
		t.Setenv(n, "")
	}
	t.Setenv(EnvRetentionDays, "3651")
	if _, err := New(ConfigFromEnv()); err == nil || !strings.Contains(err.Error(), "RetentionDays") {
		t.Errorf("保留天数超出范围应报错: %v", err)
	}
}

// 心跳携带应用在中心侧的设置；配置中已设置的项均上报，未设置的项上报默认值。
func TestHeartbeatCarriesAppSettings(t *testing.T) {
	h := startWith(t, func(cfg *Config, _ *fakeCenter) {
		cfg.AutoCreate, cfg.Timezone, cfg.RetentionDays, cfg.LogLevel = true, "Asia/Shanghai", 7, "warn"
	})
	want := appSettings{AutoCreate: true, Timezone: "Asia/Shanghai", RetentionDays: 7, LogLevel: "warn"}
	if got := h.f.beat(0).Settings; got != want {
		t.Errorf("心跳中的应用设置 %+v，应为 %+v", got, want)
	}

	d := start(t)
	if want := (appSettings{RetentionDays: defaultRetention, LogLevel: "info"}); d.f.beat(0).Settings != want {
		t.Errorf("未设置应用设置时心跳应上报默认值 %+v，实际为 %+v", want, d.f.beat(0).Settings)
	}
}

// 低于 log-level 的日志不上报给中心；由 With、WithGroup 派生的日志器按同一级别过滤。
func TestLogLevelFiltersRunLogs(t *testing.T) {
	job := Job{Name: "noisy", Run: func(ctx context.Context) (string, error) {
		log := Logger(ctx)
		log.Debug("调试")
		log.Info("平常")
		log.With("批次", 1).Debug("带属性的调试")
		log.WithGroup("g").Warn("注意")
		log.Error("出错")
		return "做完了", nil
	}}
	run := func(t *testing.T, level string) []string {
		t.Helper()
		var h *harness
		if level == "" {
			h = start(t, job)
		} else {
			h = startWith(t, func(cfg *Config, _ *fakeCenter) { cfg.LogLevel = level }, job)
		}
		h.deliver("r1", "noisy", 0, "")
		if rep := h.waitReport("r1"); rep.Status != runSuccess {
			t.Fatalf("执行结果 %+v", rep)
		}
		return messages(h.f.lines("r1"))
	}
	for _, c := range []struct {
		level string
		want  []string
	}{
		{"debug", []string{"调试", "平常", "带属性的调试 批次=1", "注意", "出错"}},
		{"info", []string{"平常", "注意", "出错"}},
		{"warn", []string{"注意", "出错"}},
		{"error", []string{"出错"}},
		{"", []string{"平常", "注意", "出错"}}, // 未设置时为 info
	} {
		if got := run(t, c.level); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("log-level=%q 时中心收到：\n%s\n应为：\n%s", c.level, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func TestRegisterValidatesJobs(t *testing.T) {
	e, err := New(Config{Center: "http://c:8080", App: "orders", Token: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(context.Context) (string, error) { return "", nil }
	cases := map[string]Job{
		"任务名不合法":    {Name: "清 理", Run: run},
		"缺少任务方法":    {Name: "a"},
		"名称太长":      {Name: "a", Run: run, Title: strings.Repeat("字", 128)},
		"说明太长":      {Name: "a", Run: run, Description: strings.Repeat("字", 2001)},
		"超时为负数":     {Name: "a", Run: run, Timeout: -time.Second},
		"超时超过一天":    {Name: "a", Run: run, Timeout: 25 * time.Hour},
		"阻塞策略不合法":   {Name: "a", Run: run, BlockStrategy: "parallel"},
		"路由策略不合法":   {Name: "a", Run: run, RouteStrategy: "random"},
		"重试次数太多":    {Name: "a", Run: run, RetryCount: 11},
		"重试间隔超过一小时": {Name: "a", Run: run, RetryInterval: 61 * time.Minute},
	}
	for name, job := range cases {
		if err := e.Register(job); err == nil {
			t.Errorf("%s：应报错", name)
		}
	}
	e.MustRegister(Job{Name: "c", Run: run})
	if err := e.Register(Job{Name: "c", Run: run}); err == nil {
		t.Error("重名应报错")
	}
	e.MustRegister(Job{Name: "b", Run: run})
	if got := strings.Join(e.Jobs(), ","); got != "b,c" {
		t.Errorf("Jobs() = %q，应为按名称排序的 b,c", got)
	}
	specs := e.specs()
	if len(specs) != 2 || specs[0].Name != "b" || specs[1].Name != "c" {
		t.Errorf("心跳中的清单应按名称排序: %+v", specs)
	}
}

func TestSecondsRoundsUp(t *testing.T) {
	for in, want := range map[time.Duration]int{0: 0, -time.Second: 0, time.Millisecond: 1, 1500 * time.Millisecond: 2, time.Minute: 60} {
		if got := seconds(in); got != want {
			t.Errorf("seconds(%s) = %d，应为 %d", in, got, want)
		}
	}
}

// ---------- 单次执行 ----------

func TestRunSuccessPushesLogsAndReports(t *testing.T) {
	h := startWith(t, func(cfg *Config, _ *fakeCenter) { cfg.LogLevel = "debug" }, Job{
		Name: "hello", Title: "打招呼", Cron: "@every 1m",
		Timeout: 5 * time.Minute, RetryCount: 2, RetryInterval: 1500 * time.Millisecond,
		Run: func(ctx context.Context) (string, error) {
			if JobName(ctx) != "hello" || RunID(ctx) != "r1" {
				t.Errorf("JobName/RunID 错误: %q %q", JobName(ctx), RunID(ctx))
			}
			log := Logger(ctx)
			log.Info("开始", "参数", Param(ctx), "attempt", Attempt(ctx))
			log.With("批次", 1).Warn("第一行\n第二行")
			log.WithGroup("g").Debug("分组里的", "k", "v")
			for i := 0; i < flushLines+6; i++ {
				log.Info(fmt.Sprintf("进度 %d", i))
			}
			time.Sleep(3 * flushInterval) // 等待日志推送循环推送已缓存满的一批
			log.Info("结束")
			return "  做完了：" + Param(ctx) + "  ", nil
		},
	})
	old := flushInterval
	flushInterval = 30 * time.Millisecond
	t.Cleanup(func() { flushInterval = old })

	beat := h.f.beat(0)
	want := jobSpec{Name: "hello", Title: "打招呼", Cron: "@every 1m", TimeoutSec: 300, RetryCount: 2, RetryIntervalSec: 2}
	if len(beat.Jobs) != 1 || beat.Jobs[0] != want {
		t.Errorf("心跳中的任务清单 %+v，应为 %+v", beat.Jobs, want)
	}
	if beat.App != "demo" || beat.Address != h.addr || beat.Name != "inst-1" || beat.Version != "v1" {
		t.Errorf("心跳中的实例信息错误: %+v", beat)
	}

	h.deliver("r1", "hello", 0, "p1")
	rep := h.waitReport("r1")
	if rep.Status != runSuccess || rep.Result != "做完了：p1" {
		t.Errorf("上报的结果 %+v", rep)
	}
	started, err := time.Parse(time.RFC3339Nano, rep.StartedAt)
	if err != nil {
		t.Errorf("startedAt %q 无法解析: %v", rep.StartedAt, err)
	}
	if finished, err := time.Parse(time.RFC3339Nano, rep.FinishedAt); err != nil || finished.Before(started) {
		t.Errorf("finishedAt %q 应不早于 startedAt: %v", rep.FinishedAt, err)
	}

	// 4 行开头 + flushLines+6 行进度 + 1 行结束；前 flushLines 行由推送到达，其余随结果上报，合计仍为写入顺序
	lines := h.f.lines("r1")
	if n := len(lines); n != flushLines+11 {
		t.Fatalf("中心收到 %d 行日志，应为 %d 行：\n%s", n, flushLines+11, strings.Join(messages(lines), "\n"))
	}
	assertHas(t, lines, "开始 参数=p1 attempt=0", "第一行", "第二行 批次=1", "分组里的 g.k=v", "结束")
	assertBefore(t, lines, "开始 参数=p1 attempt=0", "第一行")
	assertBefore(t, lines, "第一行", "第二行 批次=1")
	assertBefore(t, lines, "第二行 批次=1", "进度 0")
	assertBefore(t, lines, fmt.Sprintf("进度 %d", flushLines+5), "结束")
	for msg, level := range map[string]string{"开始 参数=p1 attempt=0": levelInfo, "第一行": levelWarn, "分组里的 g.k=v": levelDebug} {
		if got := levelOf(lines, msg); got != level {
			t.Errorf("%q 的级别是 %q，应为 %q", msg, got, level)
		}
	}
	for _, l := range lines {
		if _, err := time.Parse(time.RFC3339Nano, l.At); err != nil {
			t.Fatalf("日志的时间 %q 无法解析", l.At)
		}
	}

	if st := h.status("r1"); st.Status != runSuccess || st.Result != "做完了：p1" || st.FinishedAt == "" {
		t.Errorf("查询状态 %+v", st)
	}
}

func TestRunFailedAndPanic(t *testing.T) {
	h := start(t,
		Job{Name: "boom", Run: func(context.Context) (string, error) { return "", errors.New("数据库无法连接") }},
		Job{Name: "panic", Run: func(context.Context) (string, error) { panic("故意 panic") }},
	)
	h.deliver("b1", "boom", 0, "")
	h.deliver("p1", "panic", 0, "")

	if rep := h.waitReport("b1"); rep.Status != runFailed || rep.Error != "数据库无法连接" {
		t.Errorf("boom 上报的结果 %+v", rep)
	}
	if rep := h.waitReport("p1"); rep.Status != runFailed || rep.Error != "任务 panic: 故意 panic" {
		t.Errorf("panic 上报的结果 %+v", rep)
	}
	stack := strings.Join(messages(h.f.lines("p1")), "\n")
	if !strings.Contains(stack, "goroutine") || !strings.Contains(stack, "TestRunFailedAndPanic") {
		t.Errorf("panic 的堆栈应写入执行日志：\n%s", stack)
	}
	if st := h.status("p1"); st.Status != runFailed || st.Error != "任务 panic: 故意 panic" {
		t.Errorf("panic 之后查状态 %+v", st)
	}
}

func TestUnknownJobAndDuplicateDelivery(t *testing.T) {
	var runs atomic.Int32
	h := start(t, Job{Name: "once", Run: func(context.Context) (string, error) { runs.Add(1); return "ok", nil }})
	h.deliver("u1", "nope", 0, "")
	rep := h.waitReport("u1")
	if rep.Status != runFailed || !strings.Contains(rep.Error, "不存在该执行对应的任务") || !strings.Contains(rep.Error, "nope") {
		t.Errorf("未知任务应返回 2xx 并上报 failed 及原因，实际为 %+v", rep)
	}

	// 同一 runId 送达多次只运行一次
	for i := 0; i < 3; i++ {
		h.deliver("d1", "once", 0, "")
	}
	h.waitReport("d1")
	if got := runs.Load(); got != 1 {
		t.Errorf("任务运行了 %d 次，应只运行 1 次", got)
	}

	// 应用名不匹配时不运行
	if status, payload := h.do(http.MethodPost, "/run", h.f.token, jsonBody(runRequest{RunID: "a1", App: "another", JobName: "once"})); status != http.StatusOK {
		t.Fatalf("应用名不匹配时也应返回 2xx，实际为 %d: %s", status, payload)
	}
	if rep := h.waitReport("a1"); rep.Status != runFailed {
		t.Errorf("应用名不匹配时应上报 failed，实际为 %+v", rep)
	}
	if got := runs.Load(); got != 1 {
		t.Errorf("任务运行了 %d 次，应用名不匹配时不应运行", got)
	}
}

func TestKillCancelsTheRun(t *testing.T) {
	started := make(chan struct{}, 10)
	released := make(chan struct{})
	h := start(t, Job{Name: "slow", Run: func(ctx context.Context) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		close(released)
		return "", ctx.Err()
	}})
	h.deliver("k1", "slow", 0, "")
	<-started

	status, payload := h.do(http.MethodPost, "/kill", h.f.token, jsonBody(map[string]string{"runId": "k1"}))
	if status != http.StatusOK || !strings.Contains(string(payload), `"killed":true`) {
		t.Fatalf("终止返回 %d: %s", status, payload)
	}
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("终止后任务方法的 ctx 未被取消")
	}

	if st := h.status("k1"); st.Status != runFailed || st.Error != "已被终止" {
		t.Errorf("终止之后查状态 %+v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if _, reported := h.f.report("k1"); reported {
		t.Error("终止后不应再上报结果")
	}

	// 已结束的和未知的执行均返回 2xx
	for _, id := range []string{"k1", "never-seen"} {
		if status, payload := h.do(http.MethodPost, "/kill", h.f.token, jsonBody(map[string]string{"runId": id})); status != http.StatusOK {
			t.Errorf("终止 %s 返回 %d: %s", id, status, payload)
		}
	}
}

func TestTimeoutEndsTheRunWithoutWaiting(t *testing.T) {
	started := make(chan struct{}, 10)
	h := start(t, Job{Name: "stubborn", Run: func(ctx context.Context) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(time.Second) // 被取消后也不立即退出
		return "超时后返回", nil
	}})
	h.deliver("t1", "stubborn", 1, "")
	<-started

	began := time.Now()
	rep := h.waitReport("t1")
	if rep.Status != runFailed || rep.Error != "执行超时（1s），已取消" {
		t.Errorf("超时应上报 failed 并注明超时，实际为 %+v", rep)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("任务不退出时超时也应准时结束，实际等待 %s", took)
	}
	if st := h.status("t1"); st.Status != runFailed {
		t.Errorf("超时之后查状态 %+v", st)
	}
}

func TestRetriesWhenCenterIsDown(t *testing.T) {
	h := start(t, Job{Name: "chatty", Run: func(ctx context.Context) (string, error) {
		log := Logger(ctx)
		for i := 0; i < flushLines+1; i++ {
			log.Info(fmt.Sprintf("行 %d", i))
		}
		time.Sleep(2 * flushInterval)
		return "完成", nil
	}})
	old := flushInterval
	flushInterval = 40 * time.Millisecond
	t.Cleanup(func() { flushInterval = old })
	h.f.setFail(3) // 日志推送、结果上报合计失败三次

	h.deliver("c1", "chatty", 0, "")
	rep := h.waitReport("c1")
	if rep.Status != runSuccess || rep.Result != "完成" {
		t.Errorf("中心恢复后结果应上报，实际为 %+v", rep)
	}
	lines := h.f.lines("c1")
	if len(lines) != flushLines+1 {
		t.Fatalf("中心收到 %d 行，应为 %d 行", len(lines), flushLines+1)
	}
	for i, l := range lines {
		if l.Message != fmt.Sprintf("行 %d", i) {
			t.Fatalf("第 %d 行为 %q，重试后顺序错乱", i, l.Message)
		}
	}
}

func TestLogsAreCapped(t *testing.T) {
	h := start(t, Job{Name: "flood", Run: func(ctx context.Context) (string, error) {
		log := Logger(ctx)
		log.Info("超长的一行" + strings.Repeat("很长", maxLineBytes))
		for i := 0; i < maxLinesPerRun; i++ {
			log.Info("x")
		}
		return "ok", nil
	}})
	old := flushLines
	flushLines = 4096
	t.Cleanup(func() { flushLines = old })
	h.deliver("f1", "flood", 0, "")
	h.waitReport("f1")
	lines := h.f.lines("f1")
	if len(lines) != maxLinesPerRun {
		t.Errorf("中心收到 %d 行，上限为 %d 行", len(lines), maxLinesPerRun)
	}
	first := lines[0].Message
	if len(first) > maxLineBytes || !strings.HasPrefix(first, "超长的一行") || !utf8Intact(first) {
		t.Errorf("超长行应截断至 %d 字节以内且不截断字符：长度 %d", maxLineBytes, len(first))
	}
}

// ---------- 执行器的接口 ----------

func TestExecutorEndpointsCheckToken(t *testing.T) {
	h := start(t, Job{Name: "noop", Run: func(context.Context) (string, error) { return "ok", nil }})

	if status, _ := h.do(http.MethodGet, "/healthz", "", nil); status != http.StatusOK {
		t.Errorf("健康检查无需令牌，实际返回 %d", status)
	}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/run", `{"runId":"x1","app":"demo","jobName":"noop"}`},
		{http.MethodPost, "/kill", `{"runId":"x1"}`},
		{http.MethodGet, "/run/x1/status", ""},
	} {
		for _, token := range []string{"", "wrong"} {
			if status, _ := h.do(tc.method, tc.path, token, strings.NewReader(tc.body)); status != http.StatusUnauthorized {
				t.Errorf("%s %s 令牌 %q 应返回 401，实际为 %d", tc.method, tc.path, token, status)
			}
		}
	}
	if r := h.e.lookup("x1"); r != nil {
		t.Error("令牌错误时不应接收执行")
	}
	if status, _ := h.do(http.MethodGet, "/run/never/status", h.f.token, nil); status != http.StatusNotFound {
		t.Errorf("不存在的执行查询状态应返回 404，实际为 %d", status)
	}
	if status, _ := h.do(http.MethodPost, "/run", h.f.token, strings.NewReader(`{not json`)); status != http.StatusBadRequest {
		t.Errorf("无法解析的请求体应返回 400，实际为 %d", status)
	}
	if status, _ := h.do(http.MethodPost, "/run", h.f.token, jsonBody(runRequest{RunID: "../x", App: "demo", JobName: "noop"})); status != http.StatusBadRequest {
		t.Errorf("非法的 runId 应返回 400，实际为 %d", status)
	}
	if status, _ := h.do(http.MethodPost, "/nowhere", h.f.token, nil); status != http.StatusNotFound {
		t.Errorf("不存在的接口应返回 404，实际为 %d", status)
	}
	if status, _ := h.do(http.MethodGet, "/run", h.f.token, nil); status != http.StatusNotFound {
		t.Errorf("/run 仅接受 POST，实际为 %d", status)
	}
}

func TestHeartbeatFollowsCenterInterval(t *testing.T) {
	h := startWith(t, func(_ *Config, f *fakeCenter) { f.setBeatSec(1) },
		Job{Name: "a", Run: func(context.Context) (string, error) { return "", nil }})
	waitFor(t, "按中心建议间隔上报的 4 次心跳", 6*time.Second, func() bool { return h.f.beatCount() >= 4 })
	// 两次到达之间的间隔，除 SDK 自身的等待时间外，还包含上一次请求的处理时间和线程调度延迟。
	// 机器负载高时（如同时运行其他测试）这两项可增加零点几秒，因此上限留有余量；SDK 等待本身的抖动范围由 TestJitter 验证。
	for n := 1; n < 4; n++ {
		if gap := h.f.beatTime(n).Sub(h.f.beatTime(n - 1)); gap < 850*time.Millisecond || gap > 1600*time.Millisecond {
			t.Errorf("第 %d 次心跳距上一次 %s，中心指定 1 秒一次，应在 0.85–1.6 秒之间", n, gap)
		}
	}
}

func TestJitter(t *testing.T) {
	for _, d := range []time.Duration{time.Second, 9 * time.Second, 30 * time.Second, 5 * time.Minute} {
		lo, hi := d-d/10-1, d+d/10+1 // 函数内的除法会舍去余数，边界放宽 1 纳秒
		for i := 0; i < 20000; i++ {
			if j := jitter(d); j < lo || j > hi {
				t.Fatalf("jitter(%s) = %s，超出正负一成范围", d, j)
			}
		}
	}
}

func TestHeartbeatRetriesUntilCenterAnswers(t *testing.T) {
	old := retryHeartbeat
	retryHeartbeat = 60 * time.Millisecond
	t.Cleanup(func() { retryHeartbeat = old })
	h := startWith(t, func(_ *Config, f *fakeCenter) { f.failBeats(3) },
		Job{Name: "a", Run: func(context.Context) (string, error) { return "", nil }})

	// 前三次均失败：每次按较短间隔重试，不按正常间隔等待
	gaps := h.f.tryGaps()
	if len(gaps) < 3 {
		t.Fatalf("中心仅收到 %d 次心跳，至少应有 4 次", len(gaps)+1)
	}
	for n := 0; n < 3; n++ {
		if gaps[n] > 500*time.Millisecond {
			t.Errorf("第 %d 次重试间隔 %s，失败后应快速重试", n+2, gaps[n])
		}
	}
	tries := len(gaps) + 1
	if h.f.beatCount() < 1 {
		t.Fatal("中心恢复后未上报心跳")
	}
	// 上报成功后按中心的间隔（模拟中心指定 30 秒）上报，不再按短间隔重试
	time.Sleep(10 * retryHeartbeat)
	if more := len(h.f.tryGaps()) + 1 - tries; more != 0 {
		t.Errorf("上报成功后又增加 %d 次心跳，应按中心的间隔上报", more)
	}
}

func TestHelpersOutsideARun(t *testing.T) {
	ctx := context.Background()
	if Param(ctx) != "" || JobName(ctx) != "" || RunID(ctx) != "" || Attempt(ctx) != 0 {
		t.Error("任务之外调用应返回零值")
	}
	if Logger(ctx) != slog.Default() {
		t.Error("任务之外 Logger 应返回 slog.Default()")
	}
}

// ---------- 挂载到自有路由、退出 ----------

func TestAttachServesOnAnExistingServer(t *testing.T) {
	f := newFakeCenter(t)
	e, err := New(Config{Center: f.srv.URL, App: "demo", Token: f.token, Address: "127.0.0.1:19181"})
	if err != nil {
		t.Fatal(err)
	}
	e.MustRegister(Job{Name: "hi", Run: func(ctx context.Context) (string, error) { return "hi " + Param(ctx), nil }})

	// 中心只识别 host:port，且回调根路径，因此接口须挂载在根路径下；业务自身的路由不受影响。
	mux := http.NewServeMux()
	mux.Handle("/business", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("business")) }))
	mux.Handle("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("business-health")) }))
	h := e.Handler()
	mux.Handle("/run", h)
	mux.Handle("/kill", h)
	mux.Handle("/run/", h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Attach(ctx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Attach 返回了错误: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Attach 未退出")
		}
	})

	waitFor(t, "第一次心跳", 3*time.Second, func() bool { return f.beatCount() >= 1 })
	if got := f.beat(0).Address; got != "127.0.0.1:19181" {
		t.Errorf("上报给中心的地址 %q，应为配置的 127.0.0.1:19181", got)
	}
	if err := e.Attach(ctx); err == nil {
		t.Error("第二次 Attach 应报错")
	}

	resp, err := http.Get(srv.URL + "/business")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("业务自身的路由受到影响: %v %v", err, resp)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	// 执行器的健康检查接口未挂载，/healthz 仍由业务处理。
	if resp, err := http.Get(srv.URL + "/healthz"); err != nil {
		t.Fatal(err)
	} else {
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(got) != "business-health" {
			t.Errorf("/healthz 返回 %q，应为业务自身的", got)
		}
	}

	body := `{"runId":"m1","app":"demo","jobName":"hi","param":"there"}`
	resp, err = http.Post(srv.URL+"/run", "application/json", strings.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("不携带令牌时应返回 401: %v %v", err, resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/run", strings.NewReader(body))
	req.Header.Set(TokenHeader, f.token)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusOK {
		var payload []byte
		if resp != nil {
			payload, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
		t.Fatalf("下发执行: %v %v %s", err, resp, payload)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	waitFor(t, "执行 m1 的结果", 5*time.Second, func() bool { _, ok := f.report("m1"); return ok })
	if rep, _ := f.report("m1"); rep.Result != "hi there" {
		t.Errorf("上报的结果 %+v", rep)
	}

	// 中心通过 GET /run/<runId>/status 查询状态。
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/run/m1/status", nil)
	req.Header.Set(TokenHeader, f.token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("查询状态: %v %v", err, resp)
	}
	var st struct {
		Status string `json:"status"`
		Result string `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.Status != "success" || st.Result != "hi there" {
		t.Errorf("查询到的状态 %+v", st)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/kill", strings.NewReader(`{"runId":"m1"}`))
	req.Header.Set(TokenHeader, f.token)
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("终止已结束的执行: %v %v", err, resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func TestShutdownLetsRunningJobsFinish(t *testing.T) {
	started := make(chan struct{}, 10)
	finished := make(chan struct{})
	h := start(t, Job{Name: "polite", Run: func(ctx context.Context) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond)
		close(finished)
		return "", ctx.Err()
	}})
	h.deliver("s1", "polite", 0, "")
	<-started

	began := time.Now()
	h.stopExecutor()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("任务 100ms 即可结束，执行器 %s 后才退出", took)
	}
	select {
	case <-finished:
	default:
		t.Error("未等待运行中的任务结束即退出")
	}
	if rep := h.waitReport("s1"); rep.Status != runFailed || rep.Error != "任务被取消" {
		t.Errorf("退出时被取消的任务应上报 failed，实际为 %+v", rep)
	}
	if err := h.e.Start(context.Background()); err == nil {
		t.Error("同一执行器不应 Start 两次")
	}
}

func TestShutdownGivesUpOnStuckJobs(t *testing.T) {
	started := make(chan struct{}, 10)
	h := startWith(t, func(cfg *Config, _ *fakeCenter) { cfg.ShutdownTimeout = 300 * time.Millisecond }, Job{Name: "stuck", Run: func(ctx context.Context) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(1500 * time.Millisecond) // 不响应取消
		return "超时后返回", nil
	}})
	h.deliver("g1", "stuck", 0, "")
	<-started

	began := time.Now()
	h.stopExecutor()
	if took := time.Since(began); took > 1200*time.Millisecond {
		t.Errorf("任务未结束时应在 ShutdownTimeout 之后退出，实际等待 %s", took)
	}
	if rep := h.waitReport("g1"); rep.Status != runFailed || rep.Error != "执行器关闭，任务未完成" {
		t.Errorf("未结束的任务应上报 failed 并注明原因，实际为 %+v", rep)
	}
}

// ---------- 辅助函数 ----------

func TestTextHelpers(t *testing.T) {
	if got := truncate("中文中文", 7); got != "中文" {
		t.Errorf("truncate = %q，应截断在字符边界", got)
	}
	if got := truncate("abc", 5); got != "abc" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("中文", 1); got != "" {
		t.Errorf("truncate = %q，应为空串", got)
	}
	for in, want := range map[string]string{"ab=1": `"ab=1"`, "a b": `"a b"`, "": `""`, "ok": "ok", "a\"b": `"a\"b"`} {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %s，应为 %s", in, got, want)
		}
	}
	if clip("  结果  ", 100) != "结果" || len(clip(strings.Repeat("字", 100), 7)) != 6 {
		t.Error("clip 应去除首尾空白并按字符截断")
	}
	for _, tc := range []struct {
		level slog.Level
		want  string
	}{{slog.LevelDebug, levelDebug}, {slog.LevelInfo, levelInfo}, {slog.LevelWarn - 1, levelInfo}, {slog.LevelWarn, levelWarn}, {slog.LevelError + 4, levelError}} {
		if got := levelName(tc.level); got != tc.want {
			t.Errorf("levelName(%v) = %q，应为 %q", tc.level, got, tc.want)
		}
	}
	for n := 0; n < 200; n++ {
		if got := jitter(time.Minute); got < 54*time.Second || got > 66*time.Second {
			t.Fatalf("jitter(1m) = %s，应在正负一成以内", got)
		}
	}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&apiError{status: 400}, true},
		{&apiError{status: 404}, true},
		{&apiError{status: 401}, true},
		{&apiError{status: 429}, false},
		{&apiError{status: 408}, false},
		{&apiError{status: 503}, false},
		{errors.New("无法连接"), false},
	} {
		if got := isFinal(tc.err); got != tc.want {
			t.Errorf("isFinal(%v) = %v，应为 %v", tc.err, got, tc.want)
		}
	}
	if !isNotFound(&apiError{status: 404}) || isNotFound(&apiError{status: 400}) {
		t.Error("isNotFound 结果错误")
	}
	if got := (&apiError{status: 400, msg: "任务清单不合法"}).Error(); got != "调度中心返回 400：任务清单不合法" {
		t.Errorf("apiError.Error() = %q", got)
	}
	if got := snippet([]byte("第一行\n第二行" + strings.Repeat("长", 300))); len([]rune(got)) > 201 || !strings.HasPrefix(got, "第一行") {
		t.Errorf("snippet 应只取第一行的开头: %q", got)
	}
	var sorted = []int{3, 1, 2}
	sort.Ints(sorted)
	if sorted[0] != 1 {
		t.Error("sort")
	}
}

func TestLogHandlerFormatsAttributes(t *testing.T) {
	r := newRun(context.Background(), runRequest{RunID: "x", JobName: "j"}, slog.LevelInfo)
	logger := slog.New(&runLogHandler{r: r})
	logger.Info("只有内容")
	logger.
		With("a", 1, slog.Group("g", "b", 1500*time.Millisecond), "c", "").
		WithGroup("outer").
		With("early", true).
		WithGroup("inner").
		Info("带属性", "d", time.Date(2026, 12, 24, 1, 2, 3, 0, time.UTC), "e", []int{1, 2}, "f", 3.5)
	logger.Info("上面用过的日志器是一次性的，这句不该带属性")
	logger.Error("有引号 \" 和空 格")
	logger.Info("多行\n内容")
	logger.Warn("空属性", slog.Attr{}, "x", 1)
	r.mu.Lock()
	got := messages(r.logs)
	total, dropped := r.logsTotal, r.dropped
	r.mu.Unlock()
	want := []string{
		"只有内容",
		`带属性 a=1 g.b=1.5s c="" outer.early=true outer.inner.d=2026-12-24T01:02:03Z outer.inner.e="[1 2]" outer.inner.f=3.5`,
		"上面用过的日志器是一次性的，这句不该带属性",
		`有引号 " 和空 格`,
		"多行",
		"内容",
		"空属性 x=1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("日志写成了：\n%s\n应为：\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if total != len(want) || dropped {
		t.Errorf("共记录 %d 行，丢弃=%v", total, dropped)
	}
	if r.logs[1].Level != levelInfo || r.logs[3].Level != levelError || r.logs[6].Level != levelWarn {
		t.Errorf("级别错误: %q %q %q", r.logs[1].Level, r.logs[3].Level, r.logs[6].Level)
	}
}

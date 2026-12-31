//go:build e2e

// 端到端测试：编译并启动调度中心，由 SDK 实际连接并运行一轮。
// 单元测试中的中心为模拟实现，此处验证 SDK 与真实中心的接口一致：心跳注册、手动执行、
// 定时触发、日志、失败、手动终止、超时。
//
// 默认不运行，须显式启用（中心位于仓库根目录，须先构建）：
//
//	go test -tags e2e -count=1 -v ./...
package jobcenter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	jobcenter "github.com/Lookfukc/job-center/sdk/go"
)

const (
	executorToken = "e2e-token-0123456789abcdef"
	adminUser     = "admin"
	adminPassword = "e2e-admin-password"
	appName       = "e2e-demo"
)

func TestSDKAgainstCenter(t *testing.T) {
	center := startCenter(t)
	a := &api{base: center.base, client: &http.Client{Timeout: 10 * time.Second}}

	// 以管理员登录，获取调用管理接口的令牌。
	data := a.call(t, http.MethodPost, "/api/v1/auth/login", map[string]string{"userName": adminUser, "password": adminPassword})
	a.token = fmt.Sprint(obj(data)["access_token"])
	if a.token == "" {
		t.Fatal("登录未返回 access_token")
	}

	// hang：持续运行直到被终止。slow：运行 2 秒以上，由中心按超时终止。
	hangStarted := make(chan error, 1)
	hangStopped := make(chan error, 1)
	slowStopped := make(chan error, 1)
	exe, err := jobcenter.New(jobcenter.Config{
		Center:  center.base,
		Token:   executorToken,
		App:     appName,
		Name:    "inst-1",
		Version: "e2e",
		Address: "127.0.0.1:0", // 中心同在本机，不经过网卡
		// 应用在中心侧的设置：随心跳上报
		AutoCreate:    true,
		Timezone:      "Asia/Shanghai",
		RetentionDays: 7,
		Logger:        testLogger(t),
	})
	if err != nil {
		t.Fatalf("创建执行器失败: %v", err)
	}
	exe.MustRegister(jobcenter.Job{
		Name:  "hello",
		Title: "问好",
		Cron:  "*/5 * * * * *",
		Param: "世界",
		Run: func(ctx context.Context) (string, error) {
			jobcenter.Logger(ctx).Info("开始问好", "参数", jobcenter.Param(ctx))
			return "你好，" + jobcenter.Param(ctx), nil
		},
	})
	exe.MustRegister(jobcenter.Job{
		Name: "boom",
		Run: func(ctx context.Context) (string, error) {
			jobcenter.Logger(ctx).Warn("立即失败")
			return "", errors.New("故意失败")
		},
	})
	exe.MustRegister(jobcenter.Job{
		Name:    "hang",
		Timeout: 2 * time.Minute,
		Run: func(ctx context.Context) (string, error) {
			hangStarted <- nil
			<-ctx.Done()
			hangStopped <- ctx.Err()
			return "", ctx.Err()
		},
	})
	exe.MustRegister(jobcenter.Job{
		Name:    "slow",
		Timeout: 2 * time.Second,
		Run: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			slowStopped <- ctx.Err()
			return "", ctx.Err()
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan error, 1)
	go func() { exited <- exe.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(20 * time.Second):
			t.Error("执行器未停止")
		}
	})

	// 执行器上报第一次心跳时附带任务清单，该应用开启了自动注册，中心据此注册这些任务。
	var jobs map[string]any
	deadline := time.Now().Add(15 * time.Second)
	for {
		if jobs = jobMap(t, a); len(jobs) == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("中心应注册上报的任务：15 秒后仅有 %d 个: %v\n上报清单: %s", len(jobs), keys(jobs),
				a.call(t, http.MethodGet, "/api/v1/reported?app="+appName, nil))
		}
		time.Sleep(200 * time.Millisecond)
	}
	if cron := obj(jobs["hello"])["cron"]; cron != "*/5 * * * * *" {
		t.Errorf("中心记录的定时表达式为 %v，应为 */5 * * * * *", cron)
	}
	jobParam, _ := obj(jobs["hello"])["param"].(string)

	// 心跳携带的应用设置由中心记录在该应用名下。
	var app map[string]any
	for _, row := range list(a.call(t, http.MethodGet, "/api/v1/apps", nil)) {
		if obj(row)["app"] == appName {
			app = obj(row)
		}
	}
	if app == nil {
		t.Fatal("应用列表中不存在该应用")
	}
	for key, want := range map[string]any{"autoCreate": true, "timezone": "Asia/Shanghai", "retentionDays": float64(7)} {
		if app[key] != want {
			t.Errorf("应用的 %s 为 %v，应为 %v", key, app[key], want)
		}
	}

	// 中心看到的执行器实例。
	instances := list(a.call(t, http.MethodGet, "/api/v1/instances?app="+appName, nil))
	if len(instances) != 1 {
		t.Fatalf("中心的在线实例数为 %d，应为 1", len(instances))
	}
	inst := obj(instances[0])
	for key, want := range map[string]any{"name": "inst-1", "version": "e2e", "live": true, "jobs": float64(4)} {
		if inst[key] != want {
			t.Errorf("实例的 %s 为 %v，应为 %v", key, inst[key], want)
		}
	}

	// 手动执行：验证参数、返回值和日志。
	runID := trigger(t, a, jobs, "hello", "中心")
	run := waitRun(t, a, runID, 10*time.Second)
	if run["status"] != "success" || run["result"] != "你好，中心" || run["trigger"] != "manual" || num(run, "attempt") != 0 {
		t.Fatalf("hello 的执行记录错误: status=%v result=%v trigger=%v attempt=%v", run["status"], run["result"], run["trigger"], run["attempt"])
	}
	lines := logLines(t, a, runID)
	if !containsLine(lines, "开始问好") || !containsLine(lines, "中心") {
		t.Errorf("中心存储的日志中没有任务写入的两行: %v", lines)
	}
	if obj(jobs["hello"])["param"] != jobParam {
		t.Error("仅对单次执行生效的参数修改了任务的参数")
	}

	// 失败：错误按原值带回中心。
	runID = trigger(t, a, jobs, "boom", "")
	run = waitRun(t, a, runID, 10*time.Second)
	if run["status"] != "failed" || !strings.Contains(fmt.Sprint(run["error"]), "故意失败") {
		t.Fatalf("boom 应失败并带回原因: status=%v error=%v", run["status"], run["error"])
	}
	if n := num(run, "logLines"); n < 1 {
		t.Errorf("失败的执行中心存储了 %v 行日志，任务写入了一行", n)
	}

	// 定时触发：hello 每 5 秒一次，使用任务自身的参数。
	waitFor(t, "定时触发 hello", 15*time.Second, func() bool {
		for _, r := range runs(t, a, "hello") {
			if obj(r)["trigger"] == "cron" && obj(r)["status"] == "success" {
				if obj(r)["result"] != "你好，"+jobParam {
					t.Errorf("定时执行使用的参数错误: result=%v，任务的参数为 %q", obj(r)["result"], jobParam)
				}
				return true
			}
		}
		return false
	})

	// 手动终止：中心修改状态并通知执行器，任务的 ctx 被取消。
	runID = trigger(t, a, jobs, "hang", "")
	waitSignal(t, "hang 开始执行", hangStarted, 10*time.Second)
	run = obj(a.call(t, http.MethodGet, "/api/v1/runs/"+runID, nil))
	if run["status"] != "running" {
		t.Fatalf("hang 应处于运行中，实际为 %v", run["status"])
	}
	killed := obj(a.call(t, http.MethodPost, "/api/v1/runs/"+runID+"/kill", map[string]string{"reason": "不需要了"}))
	if killed["status"] != "killed" || !strings.Contains(fmt.Sprint(killed["error"]), "不需要了") {
		t.Fatalf("终止后的状态错误: status=%v error=%v", killed["status"], killed["error"])
	}
	if err := waitSignal(t, "hang 的 ctx 被取消", hangStopped, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("hang 的 ctx 错误为 %v，应为 context.Canceled", err)
	}

	// 超时：任务 2 秒内未结束。SDK 到期后自行取消并上报失败（协议「给 SDK 的说明」第 5 条）；
	// 中心保留 30 秒宽限期后才处理，因此此处应为 failed；若中心先记录则为 killed。
	runID = trigger(t, a, jobs, "slow", "")
	run = waitRun(t, a, runID, 15*time.Second)
	if (run["status"] != "failed" && run["status"] != "killed") || !strings.Contains(fmt.Sprint(run["error"]), "超时") {
		t.Fatalf("slow 应按超时结束: status=%v error=%v", run["status"], run["error"])
	}
	if err := waitSignal(t, "slow 的 ctx 被取消", slowStopped, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("slow 的 ctx 错误为 %v，应为 context.Canceled", err)
	}

	// 再次终止已结束的执行：按原值返回，不报错。
	if again := obj(a.call(t, http.MethodPost, "/api/v1/runs/"+runID+"/kill", nil)); again["status"] != run["status"] {
		t.Errorf("终止已结束的执行返回了 %v", again)
	}
}

// cron.go 中的常量和函数生成的定时表达式须全部被中心识别：每项均在中心实际创建一个任务，检查能否计算出下一次触发时间。
func TestCronHelpersAgainstCenter(t *testing.T) {
	center := startCenter(t)
	a := &api{base: center.base, client: &http.Client{Timeout: 10 * time.Second}}
	data := a.call(t, http.MethodPost, "/api/v1/auth/login", map[string]string{"userName": adminUser, "password": adminPassword})
	a.token = fmt.Sprint(obj(data)["access_token"])

	specs := []struct{ name, cron string }{
		{"hourly", jobcenter.CronHourly},
		{"daily", jobcenter.CronDaily},
		{"weekly", jobcenter.CronWeekly},
		{"monthly", jobcenter.CronMonthly},
		{"yearly", jobcenter.CronYearly},
		{"every-10m", jobcenter.Every(10 * time.Minute)},
		{"at-half", jobcenter.Hourly(30)},
		{"at-3", jobcenter.Daily(3, 0)},
		{"friday-evening", jobcenter.Weekly(time.Friday, 18, 0)},
		{"first-day", jobcenter.Monthly(1, 9, 30)},
	}
	for _, s := range specs {
		job := obj(a.call(t, http.MethodPost, "/api/v1/jobs", map[string]any{"app": "cron-check", "name": s.name, "cron": s.cron}))
		if job["cron"] != s.cron {
			t.Errorf("%s：中心记录的定时表达式为 %v，应为 %q", s.name, job["cron"], s.cron)
		}
		if next, _ := job["nextTrigger"].(string); !strings.HasPrefix(next, "20") {
			t.Errorf("%s（%s）：中心未计算出下一次触发时间: %v", s.name, s.cron, job["nextTrigger"])
		}
	}
}

// center 是运行中的调度中心实例。
type center struct {
	base string
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  bytes.Buffer
}

// startCenter 编译仓库根目录的调度中心，使用临时数据目录启动，待其可访问后返回。
func startCenter(t *testing.T) *center {
	t.Helper()
	tmp := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	bin := filepath.Join(tmp, "job-center"+ext)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = root
	build.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("编译调度中心失败: %v\n%s", err, out)
	}

	addr := freeAddr(t)
	// 为中心写入临时配置文件：自动注册、时区等设置随应用生效，在下方执行器的配置中提供
	configFile := filepath.Join(tmp, "config.yaml")
	conf := fmt.Sprintf(
		"address: %q\ndatabase: %q\nadmin_user: %q\nadmin_password: %q\nexecutor_token: %q\n",
		addr, "sqlite://"+filepath.ToSlash(filepath.Join(tmp, "data", "job-center.db")), adminUser, adminPassword, executorToken)
	if err := os.WriteFile(configFile, []byte(conf), 0o600); err != nil {
		t.Fatalf("写入调度中心配置文件失败: %v", err)
	}
	c := &center{base: "http://" + addr, cmd: exec.Command(bin, "-c", configFile)}
	c.cmd.Stdout = &centerWriter{c: c}
	c.cmd.Stderr = &centerWriter{c: c}
	if err := c.cmd.Start(); err != nil {
		t.Fatalf("启动调度中心: %v", err)
	}
	t.Cleanup(func() {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		if t.Failed() {
			log := c.output()
			if len(log) > 8000 {
				log = "…（前文省略）…\n" + log[len(log)-8000:]
			}
			t.Logf("调度中心的输出:\n%s", log)
		}
	})

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := client.Get(c.base + "/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("调度中心 30 秒内未就绪:\n%s", c.output())
		}
		time.Sleep(100 * time.Millisecond)
	}
	return c
}

type centerWriter struct{ c *center }

func (w *centerWriter) Write(p []byte) (int, error) {
	w.c.mu.Lock()
	defer w.c.mu.Unlock()
	return w.c.out.Write(p)
}

func (c *center) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// freeAddr 获取一个当前未被占用的本机端口。关闭监听到中心实际使用之间存在极短的间隔，本机测试可以接受。
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// api 调用中心的管理接口。token 为空时不携带令牌。
type api struct {
	base   string
	token  string
	client *http.Client
}

// call 发送一个请求，返回应答中的 data（已解析为 map / 列表 / 数字 / 字符串）；HTTP 状态或业务码不正确时直接判定失败。
func (a *api) call(t *testing.T, method, path string, body any) any {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.base+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: 读取应答失败: %v", method, path, err)
	}
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("%s %s: HTTP %d，应答不是 JSON: %s", method, path, resp.StatusCode, raw)
	}
	if resp.StatusCode != http.StatusOK || env.Code != http.StatusOK {
		t.Fatalf("%s %s: HTTP %d code %d: %s", method, path, resp.StatusCode, env.Code, env.Msg)
	}
	var data any
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Fatalf("%s %s: data 解析失败: %v", method, path, err)
		}
	}
	return data
}

// jobMap 返回该应用的任务，按任务名索引。
func jobMap(t *testing.T, a *api) map[string]any {
	t.Helper()
	m := map[string]any{}
	for _, item := range list(obj(a.call(t, http.MethodGet, "/api/v1/jobs?app="+appName+"&pageSize=200", nil))["items"]) {
		if j := obj(item); j["name"] != nil {
			m[fmt.Sprint(j["name"])] = j
		}
	}
	return m
}

// trigger 相当于在控制台手动执行一次。param 为仅对本次执行生效的参数，空串表示不携带。
func trigger(t *testing.T, a *api, jobs map[string]any, name, param string) string {
	t.Helper()
	var body any
	if param != "" {
		body = map[string]string{"param": param}
	}
	run := obj(a.call(t, http.MethodPost, "/api/v1/jobs/"+fmt.Sprint(obj(jobs[name])["id"])+"/run", body))
	if run["status"] != "running" && run["status"] != "queued" {
		t.Fatalf("执行 %s 创建后的状态为 %v", name, run["status"])
	}
	return fmt.Sprint(run["id"])
}

// runs 返回某个任务的执行记录。
func runs(t *testing.T, a *api, jobName string) []any {
	t.Helper()
	return list(obj(a.call(t, http.MethodGet, "/api/v1/runs?app="+appName+"&jobName="+jobName+"&pageSize=200", nil))["items"])
}

// waitRun 等待一次执行结束，返回最终记录。
func waitRun(t *testing.T, a *api, runID string, limit time.Duration) map[string]any {
	t.Helper()
	path := "/api/v1/runs/" + runID
	run := obj(a.call(t, http.MethodGet, path, nil))
	waitFor(t, "执行 "+runID+" 结束", limit, func() bool {
		run = obj(a.call(t, http.MethodGet, path, nil))
		switch run["status"] {
		case "running", "queued":
			return false
		}
		return true
	})
	return run
}

// logLines 返回中心存储的某次执行的日志行。
func logLines(t *testing.T, a *api, runID string) []string {
	t.Helper()
	var lines []string
	for _, item := range list(obj(a.call(t, http.MethodGet, "/api/v1/runs/"+runID+"/logs?limit=5000", nil))["items"]) {
		lines = append(lines, fmt.Sprint(obj(item)["message"]))
	}
	return lines
}

func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

// keys 返回 map 的全部键，已排序，仅用于日志输出。
func keys(m map[string]any) []string {
	s := make([]string, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

func waitFor(t *testing.T, what string, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待 %s 超时：%s", limit, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitSignal 等待任务方法中发出的信号，超时则判定失败；收到后按原值返回信号中的错误。
func waitSignal(t *testing.T, what string, ch <-chan error, limit time.Duration) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(limit):
		t.Fatalf("等待 %s 超时：%s", limit, what)
		return nil
	}
}

func testLogger(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Logf("[执行器] %s", bytes.TrimRight(p, "\r\n"))
	return len(p), nil
}

// obj、list、num 将 JSON 解析出的值转换为便于使用的类型；类型不匹配时返回空值。
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func num(m map[string]any, key string) float64 {
	n, _ := m[key].(float64)
	return n
}

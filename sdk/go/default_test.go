package jobcenter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// resetDefault 清空默认执行器和暂存的任务，使每个用例从「未创建」状态开始。
func resetDefault() {
	defaultMu.Lock()
	defaultExe, defaultErr, defaultCfg, pending, pendingSet = nil, nil, nil, nil, nil
	defaultMu.Unlock()
}

func setDefaultEnv(t *testing.T) {
	t.Helper()
	t.Setenv(EnvServer, "http://127.0.0.1:1")
	t.Setenv(EnvApp, "demo")
	t.Setenv(EnvToken, "0123456789abcdef")
	t.Setenv(EnvAddress, "127.0.0.1:0")
}

func nopJob(name string) Job {
	return Job{Name: name, Run: func(context.Context) (string, error) { return "", nil }}
}

// 默认执行器尚未创建时暂存的任务同样复制上游列表，理由见 Executor.Register。
func TestDefaultRegisterCopiesUpstream(t *testing.T) {
	resetDefault()
	up := []string{"export"}
	if err := Register(Job{Name: "report", Upstream: up, Run: nopJob("report").Run}); err != nil {
		t.Fatalf("注册: %v", err)
	}
	up[0] = "report"
	defaultMu.Lock()
	got := append([]Job(nil), pending...)
	defaultMu.Unlock()
	if len(got) != 1 || !reflect.DeepEqual(got[0].Upstream, []string{"export"}) {
		t.Errorf("暂存的任务不应与调用方的切片共用底层数组: %+v", got)
	}
}

func TestDefaultRegisterBeforeTheExecutorExists(t *testing.T) {
	resetDefault()
	setDefaultEnv(t)

	// 执行器尚未创建即可注册：此时不读取环境变量，也不创建执行器
	MustRegister(Job{Name: "b", Timeout: time.Minute, Run: nopJob("b").Run})
	if err := Register(nopJob("a")); err != nil {
		t.Fatalf("注册 a: %v", err)
	}
	if defaultExe != nil {
		t.Fatalf("注册时不应创建执行器")
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("创建前 Jobs 应列出暂存的任务: %v", got)
	}

	// 重名或不合法立即报错，无需等到启动
	if err := Register(nopJob("a")); err == nil || !strings.Contains(err.Error(), "任务 a 重复注册") {
		t.Fatalf("重名应报错: %v", err)
	}
	if err := Register(Job{Run: nopJob("").Run}); err == nil {
		t.Fatalf("缺少任务名应报错")
	}

	// 创建时一并注册，之后注册直接进入执行器
	exe, err := Default()
	if err != nil {
		t.Fatalf("创建默认执行器: %v", err)
	}
	if got := exe.Jobs(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("暂存的任务应已注册: %v", got)
	}
	if err := Register(nopJob("c")); err != nil {
		t.Fatalf("创建后注册: %v", err)
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("创建后 Jobs: %v", got)
	}
	if err := Register(nopJob("c")); err == nil {
		t.Fatalf("创建后重名同样报错")
	}
	again, _ := Default()
	if again != exe {
		t.Fatalf("Default 每次应返回同一个执行器")
	}
	if pending != nil || pendingSet != nil {
		t.Fatalf("暂存的任务注册完成后应清空")
	}
}

func TestDefaultBadConfigIsReportedEveryTime(t *testing.T) {
	resetDefault()
	t.Setenv(EnvServer, "")
	t.Setenv(EnvApp, "")
	t.Setenv(EnvToken, "")

	// 配置不全时仍可注册（先暂存），启动时才报错
	MustRegister(nopJob("a"))

	err1 := Run()
	if err1 == nil {
		t.Fatalf("未配置时 Run 应报错")
	}
	if _, err := Default(); !errors.Is(err, err1) {
		t.Fatalf("创建失败后 Default 每次应返回同一个错误: %v", err)
	}
	if err := Register(nopJob("b")); !errors.Is(err, err1) {
		t.Fatalf("创建失败后 Register 应返回同一个错误: %v", err)
	}
	if err := Start(context.Background()); !errors.Is(err, err1) {
		t.Fatalf("Start 应返回同一个错误: %v", err)
	}
	if err := Attach(context.Background()); !errors.Is(err, err1) {
		t.Fatalf("Attach 应返回同一个错误: %v", err)
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("创建失败时 Jobs 仍为暂存的任务: %v", got)
	}
}

func TestDefaultHandlerWhenNotConfigured(t *testing.T) {
	resetDefault()
	t.Setenv(EnvServer, "")

	rec := httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "调度中心地址") {
		t.Fatalf("未配置时所有请求应返回 503 并说明原因: %d %s", rec.Code, rec.Body.String())
	}

	resetDefault()
	setDefaultEnv(t)
	rec = httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("配置后 Handler 为执行器自身的 Handler: 未带令牌应返回 401，实际为 %d", rec.Code)
	}
}

func TestDefaultRegisterFromManyGoroutines(t *testing.T) {
	resetDefault()
	setDefaultEnv(t)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := Register(nopJob("job-" + string(rune('a'+i%26)) + "-" + time.Duration(i).String())); err != nil {
				t.Errorf("并发注册: %v", err)
			}
			if _, err := Default(); err != nil {
				t.Errorf("并发获取默认执行器: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if n := len(Jobs()); n != 50 {
		t.Fatalf("并发注册后应有 50 个任务，实际为 %d", n)
	}
}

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

// resetDefault 把默认执行器和先记下来的任务清空，让每个用例都从「还没建」开始。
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

func TestDefaultRegisterBeforeTheExecutorExists(t *testing.T) {
	resetDefault()
	setDefaultEnv(t)

	// 执行器还没建就能登记：这时不读环境变量，也不建执行器
	MustRegister(Job{Name: "b", Timeout: time.Minute, Run: nopJob("b").Run})
	if err := Register(nopJob("a")); err != nil {
		t.Fatalf("登记 a: %v", err)
	}
	if defaultExe != nil {
		t.Fatalf("登记不应该就去建执行器")
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("没建之前 Jobs 应列出先记下来的任务: %v", got)
	}

	// 重名、不合法当场报错，不用等到启动
	if err := Register(nopJob("a")); err == nil || !strings.Contains(err.Error(), "任务 a 重复注册") {
		t.Fatalf("重名应报错: %v", err)
	}
	if err := Register(Job{Run: nopJob("").Run}); err == nil {
		t.Fatalf("没有任务名应报错")
	}

	// 建的时候一并登记，之后登记直接进执行器
	exe, err := Default()
	if err != nil {
		t.Fatalf("建默认执行器: %v", err)
	}
	if got := exe.Jobs(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("先记下来的任务应登记上: %v", got)
	}
	if err := Register(nopJob("c")); err != nil {
		t.Fatalf("建好之后登记: %v", err)
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("建好之后 Jobs: %v", got)
	}
	if err := Register(nopJob("c")); err == nil {
		t.Fatalf("建好之后重名同样报错")
	}
	again, _ := Default()
	if again != exe {
		t.Fatalf("Default 每次应返回同一个执行器")
	}
	if pending != nil || pendingSet != nil {
		t.Fatalf("记下来的任务登记完应清掉")
	}
}

func TestDefaultBadConfigIsReportedEveryTime(t *testing.T) {
	resetDefault()
	t.Setenv(EnvServer, "")
	t.Setenv(EnvApp, "")
	t.Setenv(EnvToken, "")

	// 配置不全时登记仍然可以（先记下来），到启动才报错
	MustRegister(nopJob("a"))

	err1 := Run()
	if err1 == nil {
		t.Fatalf("没有配置时 Run 应报错")
	}
	if _, err := Default(); !errors.Is(err, err1) {
		t.Fatalf("建失败之后 Default 应每次返回同一个错误: %v", err)
	}
	if err := Register(nopJob("b")); !errors.Is(err, err1) {
		t.Fatalf("建失败之后 Register 应报同一个错误: %v", err)
	}
	if err := Start(context.Background()); !errors.Is(err, err1) {
		t.Fatalf("Start 应报同一个错误: %v", err)
	}
	if err := Attach(context.Background()); !errors.Is(err, err1) {
		t.Fatalf("Attach 应报同一个错误: %v", err)
	}
	if got := Jobs(); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("建失败时 Jobs 仍是先记下来的那些: %v", got)
	}
}

func TestDefaultHandlerWhenNotConfigured(t *testing.T) {
	resetDefault()
	t.Setenv(EnvServer, "")

	rec := httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "调度中心地址") {
		t.Fatalf("没配置好时任何请求都应回 503 并说明原因: %d %s", rec.Code, rec.Body.String())
	}

	resetDefault()
	setDefaultEnv(t)
	rec = httptest.NewRecorder()
	HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/run/x/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("配置好之后 Handler 就是执行器自己的: 没带令牌应回 401，实际 %d", rec.Code)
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
				t.Errorf("并发登记: %v", err)
			}
			if _, err := Default(); err != nil {
				t.Errorf("并发取默认执行器: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if n := len(Jobs()); n != 50 {
		t.Fatalf("并发登记后应有 50 个任务，实际 %d", n)
	}
}

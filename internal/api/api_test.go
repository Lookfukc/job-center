package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/audit"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/console"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/store"
)

const (
	testToken  = "0123456789abcdef"
	testUser   = "admin"
	testPass   = "secret-password-1"
	testSecret = "new-password-1"
)

func newTestAPI(t *testing.T) (*API, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "job-center.db")), ExecutorToken: testToken}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	svc := auth.New(db, 15*time.Minute, 24*time.Hour)
	if _, err := svc.Bootstrap(context.Background(), testUser, testPass); err != nil {
		t.Fatal(err)
	}
	settings := apps.New(db)
	jobSvc, runSvc := newJobServices(t, cfg, db, settings)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	alerts := alert.New(db, log, settings, jobs.LiveAfter)
	runSvc.OnFinished = alerts.RunFinished
	a := New(cfg, log, "test", db, svc, jobSvc, runSvc, settings, alerts, audit.New(db, log))
	return a, a.Router()
}

// newJobServices 建任务和执行两个服务，接到一个假执行器上。
func newJobServices(t *testing.T, cfg *config.Config, db *gorm.DB, settings *apps.Service) (*jobs.Service, *runs.Service) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := executor.NewClient(cfg.ExecutorToken)
	jobSvc := jobs.New(db, log, settings, "test")
	runSvc := runs.New(db, log, client)
	jobSvc.Killer = runSvc.KillRemote
	return jobSvc, runSvc
}

// call 发一个带管理员登录令牌的请求，返回状态码和响应体。
func call(t *testing.T, r http.Handler, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	return callExec(t, r, method, path, "", token, body)
}

// callExec 发一个带执行器接入令牌的请求，返回状态码和响应体。executorToken、adminToken 为空时对应的请求头不带。
func callExec(t *testing.T, r http.Handler, method, path, executorToken, adminToken string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if adminToken != "" {
		req.Header.Set("Authorization", "Bearer "+adminToken)
	}
	if executorToken != "" {
		req.Header.Set("X-Job-Center-Token", executorToken)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func loginWith(t *testing.T, r http.Handler, password string) map[string]any {
	t.Helper()
	status, body := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": testUser, "password": password})
	if status != http.StatusOK {
		t.Fatalf("登录: %d %v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	return data
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func TestHealthz(t *testing.T) {
	_, r := newTestAPI(t)
	status, body := call(t, r, http.MethodGet, "/healthz", "", nil)
	if status != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("healthz: %d %v", status, body)
	}
}

func TestAuthEndpoints(t *testing.T) {
	_, r := newTestAPI(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/profile", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("没带令牌应回 401 并带 WWW-Authenticate: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/auth/profile", "not-a-token", nil); status != http.StatusUnauthorized || body["code"] != float64(401) {
		t.Fatalf("乱写的令牌应回 401: %d %v", status, body)
	}
	if status, body := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": testUser, "password": "wrong-password"}); status != http.StatusUnauthorized || body["code"] != float64(401) {
		t.Fatalf("密码错应回 401: %d %v", status, body)
	}
	if status, _ := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": testUser}); status != http.StatusUnauthorized {
		t.Fatalf("没给密码应回 401（和密码错同样处理）: %d", status)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{"))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("请求体不是 JSON 应回 400: %d", w.Code)
	}

	data := loginWith(t, r, testPass)
	if str(data, "token_type") != "Bearer" || data["expires_in"] != float64(900) || str(data, "access_token") == "" {
		t.Fatalf("登录应答不对: %v", data)
	}
	access, refresh := str(data, "access_token"), str(data, "refresh_token")

	if status, body := call(t, r, http.MethodGet, "/api/v1/auth/profile", access, nil); status != http.StatusOK {
		t.Fatalf("带令牌应能取到资料: %d %v", status, body)
	} else if admin, _ := body["data"].(map[string]any); str(admin, "userName") != testUser {
		t.Fatalf("资料里的用户名不对: %v", admin)
	}

	// 刷新：旧访问令牌作废。
	status, body := call(t, r, http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	if status != http.StatusOK {
		t.Fatalf("刷新: %d %v", status, body)
	}
	fresh, _ := body["data"].(map[string]any)
	if status, _ := call(t, r, http.MethodGet, "/api/v1/auth/profile", access, nil); status != http.StatusUnauthorized {
		t.Fatalf("刷新后旧的访问令牌应失效: %d", status)
	}
	access = str(fresh, "access_token")
	refresh = str(fresh, "refresh_token")

	// 改密码：所有登录失效，旧密码不能再登录。
	if status, body := call(t, r, http.MethodPut, "/api/v1/auth/password", access, map[string]string{"oldPassword": "wrong-password", "newPassword": testSecret}); status != http.StatusBadRequest || !strings.Contains(str(body, "msg"), "原密码不正确") {
		t.Fatalf("原密码错应回 400 并说明原因: %d %v", status, body)
	}
	if status, body := call(t, r, http.MethodPut, "/api/v1/auth/password", access, map[string]string{"oldPassword": testPass, "newPassword": testSecret}); status != http.StatusOK {
		t.Fatalf("改密码: %d %v", status, body)
	}
	if status, _ := call(t, r, http.MethodGet, "/api/v1/auth/profile", access, nil); status != http.StatusUnauthorized {
		t.Fatalf("改密码后原来的登录应失效: %d", status)
	}
	if status, _ := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": testUser, "password": testPass}); status != http.StatusUnauthorized {
		t.Fatalf("旧密码不应再能登录: %d", status)
	}

	// 退出：带上刷新令牌，配对的访问令牌一起作废。
	data = loginWith(t, r, testSecret)
	access, refresh = str(data, "access_token"), str(data, "refresh_token")
	if status, body := call(t, r, http.MethodPost, "/api/v1/auth/logout", access, map[string]string{"refresh_token": refresh}); status != http.StatusOK {
		t.Fatalf("退出: %d %v", status, body)
	}
	if status, _ := call(t, r, http.MethodGet, "/api/v1/auth/profile", access, nil); status != http.StatusUnauthorized {
		t.Fatalf("退出后访问令牌应失效: %d", status)
	}
	if status, _ := call(t, r, http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh}); status != http.StatusUnauthorized {
		t.Fatalf("退出后刷新令牌应失效: %d", status)
	}
}

func TestSystemInfo(t *testing.T) {
	a, r := newTestAPI(t)
	data := loginWith(t, r, testPass)
	status, body := call(t, r, http.MethodGet, "/api/v1/system/info", str(data, "access_token"), nil)
	if status != http.StatusOK {
		t.Fatalf("系统信息: %d %v", status, body)
	}
	info, _ := body["data"].(map[string]any)
	if info["version"] != "test" || info["leader"] != true || info["dbDriver"] != "sqlite" || info["startedAt"] == "" {
		t.Fatalf("系统信息不对: %v", info)
	}
	a.Leader = func() bool { return false }
	_, body = call(t, r, http.MethodGet, "/api/v1/system/info", str(data, "access_token"), nil)
	if info, _ = body["data"].(map[string]any); info["leader"] != false {
		t.Fatalf("调度器说不是主实例时应如实返回: %v", info)
	}
}

func TestExecutorAuth(t *testing.T) {
	a, _ := newTestAPI(t)
	r := gin.New()
	r.GET("/x", a.executorAuth(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	get := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		if token != "" {
			req.Header.Set(ExecutorTokenHeader, token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	if get("") != http.StatusUnauthorized || get("wrong-token-000000") != http.StatusUnauthorized {
		t.Fatal("没有令牌或令牌不对应回 401")
	}
	if get(testToken) != http.StatusOK {
		t.Fatal("令牌正确应放行")
	}
}

func TestUnknownRoutes(t *testing.T) {
	_, r := newTestAPI(t)
	status, body := call(t, r, http.MethodGet, "/api/v1/nope", "", nil)
	if status != http.StatusNotFound || body["code"] != float64(404) {
		t.Fatalf("不存在的接口应回 404 的统一响应体: %d %v", status, body)
	}
	// 接口之外不认识的路径：构建过页面就交给页面路由（TestConsolePages 覆盖），没构建过要说明原因。
	if console.Ready() {
		return
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/jobs", nil))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "构建进来") {
		t.Fatalf("控制台页面没构建进来时应说明原因: %d %s", w.Code, w.Body.String())
	}
}

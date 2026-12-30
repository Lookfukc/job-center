package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// loginAs 用给的用户名、密码登录，返回访问令牌。
func loginAs(t *testing.T, r http.Handler, userName, password string) string {
	t.Helper()
	status, body := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": userName, "password": password})
	if status != http.StatusOK {
		t.Fatalf("%s 登录: %d %v", userName, status, body)
	}
	data, _ := body["data"].(map[string]any)
	return str(data, "access_token")
}

// idText 把应答里的编号写成地址里能用的样子。
func idText(m map[string]any) string { return fmt.Sprintf("%.0f", m["id"]) }

// newJob 在页面上登记一个任务，返回编号。
func newJob(t *testing.T, r http.Handler, token, app, name string) string {
	t.Helper()
	id, _ := createJob(t, r, token, app, name, nil)
	return id
}

// triggerRun 立即执行一次，返回这次执行的编号。
func triggerRun(t *testing.T, r http.Handler, token, jobID string) string {
	t.Helper()
	status, body := call(t, r, http.MethodPost, "/api/v1/jobs/"+jobID+"/run", token, nil)
	if status != http.StatusOK {
		t.Fatalf("执行任务 %s: %d %v", jobID, status, body)
	}
	data, _ := body["data"].(map[string]any)
	return str(data, "id")
}

func createUser(t *testing.T, r http.Handler, admin string, in map[string]any) map[string]any {
	t.Helper()
	status, body := call(t, r, http.MethodPost, "/api/v1/users", admin, in)
	if status != http.StatusOK {
		t.Fatalf("新建用户: %d %v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	return data
}

func TestNormalUserSeesOnlyItsApps(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)

	alpha := newJob(t, r, admin, "alpha", "sync")
	beta := newJob(t, r, admin, "beta", "sync")
	runBeta := triggerRun(t, r, admin, beta)

	ops := createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermJobsView, model.PermJobsRun, model.PermRunsView, model.PermRunsExport, model.PermExecutorsCleanup},
		"apps":        []string{"alpha"},
	})
	if ops["role"] != model.RoleUser || ops["enabled"] != true {
		t.Fatalf("新建的应是启用着的普通用户: %v", ops)
	}
	token := loginAs(t, r, "ops", "ops-password-1")
	runAlpha := triggerRun(t, r, token, alpha)

	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/v1/auth/profile", nil, http.StatusOK}, // 自己的资料、改自己的密码，登录了就能用
		{http.MethodGet, "/api/v1/jobs", nil, http.StatusOK},
		{http.MethodGet, "/api/v1/jobs/" + alpha, nil, http.StatusOK},
		{http.MethodGet, "/api/v1/jobs/" + beta, nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/jobs", map[string]string{"app": "alpha", "name": "new"}, http.StatusForbidden},
		{http.MethodPost, "/api/v1/jobs", map[string]string{"app": "beta", "name": "new"}, http.StatusForbidden},
		{http.MethodPut, "/api/v1/jobs/" + alpha, map[string]string{"title": "改了"}, http.StatusForbidden},
		{http.MethodPut, "/api/v1/jobs/" + alpha + "/enabled", map[string]bool{"enabled": false}, http.StatusForbidden},
		{http.MethodDelete, "/api/v1/jobs/" + alpha, nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/jobs/" + beta + "/run", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/runs", nil, http.StatusOK},
		{http.MethodGet, "/api/v1/runs/" + runAlpha, nil, http.StatusOK},
		{http.MethodGet, "/api/v1/runs/" + runBeta, nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/runs/" + runBeta + "/logs", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/runs/" + runBeta + "/log.txt", nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/runs/" + runBeta + "/kill", map[string]string{"reason": "x"}, http.StatusForbidden},
		{http.MethodPost, "/api/v1/runs/" + runAlpha + "/kill", map[string]string{"reason": "x"}, http.StatusForbidden}, // 没勾「终止执行」
		{http.MethodGet, "/api/v1/apps", nil, http.StatusOK},                                                            // 应用一览登录了就能看，清单里只出勾给它的
		{http.MethodGet, "/api/v1/instances", nil, http.StatusOK},                                                       // 勾了「移除离线的实例」，页面的查看跟着勾上
		{http.MethodGet, "/api/v1/reported?app=beta", nil, http.StatusForbidden},
		{http.MethodDelete, "/api/v1/instances?app=beta&address=10.0.0.1:9700", nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/instances/cleanup", map[string]string{}, http.StatusBadRequest}, // 普通用户必须指定应用
		{http.MethodPost, "/api/v1/instances/cleanup", map[string]string{"app": "beta"}, http.StatusForbidden},
		{http.MethodPost, "/api/v1/instances/cleanup", map[string]string{"app": "alpha"}, http.StatusOK},
		{http.MethodGet, "/api/v1/alerts/settings", nil, http.StatusForbidden},
		{http.MethodPut, "/api/v1/alerts/settings", map[string]string{}, http.StatusForbidden},
		{http.MethodPost, "/api/v1/alerts/test", map[string]string{"channel": "wecom"}, http.StatusForbidden},
		{http.MethodGet, "/api/v1/alerts/events", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/stats/runs", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/audit", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/users", nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/users", map[string]string{"userName": "x", "password": "x-password-1"}, http.StatusForbidden},
	} {
		status, body := call(t, r, tc.method, tc.path, token, tc.body)
		if status != tc.want {
			t.Errorf("%s %s: 得到 %d，应为 %d: %v", tc.method, tc.path, status, tc.want, body)
		}
	}

	// 清单里只出现勾给它的应用
	status, body := call(t, r, http.MethodGet, "/api/v1/jobs", token, nil)
	if items, _ := body["data"].(map[string]any)["items"].([]any); status != http.StatusOK || len(items) != 1 {
		t.Fatalf("任务清单应只有 alpha 的那一个: %v", body)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?app=beta", token, nil)
	if data, _ := body["data"].(map[string]any); status != http.StatusOK || data["total"] != float64(0) {
		t.Fatalf("别的应用的执行记录查不到: %v", body)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/apps", token, nil)
	if items, _ := body["data"].([]any); status != http.StatusOK || len(items) != 1 {
		t.Fatalf("应用一览应只有 alpha: %v", body)
	}

	// 导出日志：别的应用一条都没有，包里只有说明文件
	status, _, raw := getRaw(r, "/api/v1/logs/export?app=beta", token)
	if status != http.StatusOK {
		t.Fatalf("导出: %d %s", status, raw)
	}
	if files := unzip(t, raw); len(files) != 1 {
		t.Fatalf("没有勾给它的应用，导出包里应只有说明文件: %v", files)
	}

	// 管理员两个都看得到
	status, body = call(t, r, http.MethodGet, "/api/v1/jobs", admin, nil)
	if data, _ := body["data"].(map[string]any); status != http.StatusOK || data["total"] != float64(2) {
		t.Fatalf("管理员应看到全部任务: %v", body)
	}
}

func TestUserWithoutOverviewCannotSeeStats(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	newJob(t, r, admin, "alpha", "sync")
	createUser(t, r, admin, map[string]any{"userName": "viewer", "password": "viewer-password-1", "permissions": []string{model.PermOverviewView}})
	token := loginAs(t, r, "viewer", "viewer-password-1")

	status, body := call(t, r, http.MethodGet, "/api/v1/stats/runs?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z", token, nil)
	if status != http.StatusOK {
		t.Fatalf("勾了概览就能看统计: %d %v", status, body)
	}
	if strings.Contains(fmt.Sprint(body["data"]), "alpha") {
		t.Fatalf("没勾应用，统计里不应出现别的应用: %v", body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/jobs", token, nil); status != http.StatusForbidden {
		t.Fatalf("没勾任务页就不能看任务: %d %v", status, body)
	}
}

func TestUserManagementAPI(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)

	ops := createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermJobsRun}, "apps": []string{"alpha"},
	})
	if perms, _ := ops["permissions"].([]any); len(perms) != 2 { // 勾了功能，页面的查看自动勾上
		t.Fatalf("功能不对: %v", ops)
	}
	if apps, _ := ops["apps"].([]any); len(apps) != 1 || apps[0] != "alpha" {
		t.Fatalf("应用不对: %v", ops)
	}

	for _, tc := range []struct {
		name string
		in   map[string]any
		want int
	}{
		{"重名", map[string]any{"userName": "OPS", "password": "another-password-1"}, http.StatusConflict},
		{"没给密码", map[string]any{"userName": "nobody"}, http.StatusBadRequest},
		{"密码带空格", map[string]any{"userName": "nobody", "password": "has space-1"}, http.StatusBadRequest},
		{"不认识的功能", map[string]any{"userName": "nobody", "password": "nobody-password-1", "permissions": []string{"jobs:explode"}}, http.StatusBadRequest},
		{"不认识的应用名", map[string]any{"userName": "nobody", "password": "nobody-password-1", "apps": []string{"a b"}}, http.StatusBadRequest},
		{"角色写错", map[string]any{"userName": "nobody", "password": "nobody-password-1", "role": "boss"}, http.StatusBadRequest},
	} {
		if status, body := call(t, r, http.MethodPost, "/api/v1/users", admin, tc.in); status != tc.want {
			t.Errorf("%s: 得到 %d，应为 %d: %v", tc.name, status, tc.want, body)
		}
	}

	opsID := "/api/v1/users/" + idText(ops)
	status, body := call(t, r, http.MethodGet, "/api/v1/users", admin, nil)
	if items, _ := body["data"].([]any); status != http.StatusOK || len(items) != 2 {
		t.Fatalf("应有管理员和 ops 两个: %v", body)
	}

	// 管理员重置密码：对方旧的登录失效
	old := loginAs(t, r, "ops", "ops-password-1")
	if status, body = call(t, r, http.MethodPost, opsID+"/password", admin, map[string]string{"newPassword": ""}); status != http.StatusBadRequest {
		t.Fatalf("新密码不能为空: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, opsID+"/password", admin, map[string]string{"newPassword": "reset-password-1"}); status != http.StatusOK {
		t.Fatalf("重置密码: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/auth/profile", old, nil); status != http.StatusUnauthorized {
		t.Fatalf("重置后旧的登录应失效: %d", status)
	}
	opsToken := loginAs(t, r, "ops", "reset-password-1")

	// 停用：登不进去，已经登录的失效
	if status, body = call(t, r, http.MethodPut, opsID, admin, map[string]any{"enabled": false}); status != http.StatusOK || body["data"].(map[string]any)["enabled"] != false {
		t.Fatalf("停用: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": "ops", "password": "reset-password-1"}); status != http.StatusForbidden {
		t.Fatalf("停用的账号不能登录: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/auth/profile", opsToken, nil); status != http.StatusUnauthorized {
		t.Fatalf("停用后已经登录的应失效: %d", status)
	}

	// 升成管理员：功能和应用清空
	if status, body = call(t, r, http.MethodPut, opsID, admin, map[string]any{"role": model.RoleAdmin, "enabled": true, "apps": []string{"alpha"}, "permissions": []string{model.PermJobsView}}); status != http.StatusOK {
		t.Fatalf("改成管理员: %d %v", status, body)
	}
	got, _ := body["data"].(map[string]any)
	if apps, _ := got["apps"].([]any); got["role"] != model.RoleAdmin || got["enabled"] != true || len(apps) != 0 || len(got["permissions"].([]any)) != 0 {
		t.Fatalf("管理员不分应用、不分功能: %v", got)
	}

	// 管理员不能停用自己、不能删自己；也不能把最后一个管理员降级
	status, body = call(t, r, http.MethodGet, "/api/v1/auth/profile", admin, nil)
	me, _ := body["data"].(map[string]any)
	mine := "/api/v1/users/" + idText(me)
	if status, _ = call(t, r, http.MethodPut, mine, admin, map[string]any{"enabled": false}); status != http.StatusBadRequest {
		t.Fatalf("不能停用自己: %d", status)
	}
	if status, _ = call(t, r, http.MethodDelete, mine, admin, nil); status != http.StatusBadRequest {
		t.Fatalf("不能删自己: %d", status)
	}
	if status, _ = call(t, r, http.MethodPut, opsID, admin, map[string]any{"role": model.RoleUser}); status != http.StatusOK {
		t.Fatalf("ops 降回普通用户: %d", status)
	}
	if status, _ = call(t, r, http.MethodPut, mine, admin, map[string]any{"role": model.RoleUser}); status != http.StatusBadRequest {
		t.Fatalf("最后一个管理员不能降级: %d", status)
	}

	if status, _ = call(t, r, http.MethodDelete, opsID, admin, nil); status != http.StatusOK {
		t.Fatalf("删除用户: %d", status)
	}
	if status, _ = call(t, r, http.MethodDelete, opsID, admin, nil); status != http.StatusNotFound {
		t.Fatalf("再删一次应 404: %d", status)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/users", admin, nil); status != http.StatusOK || len(body["data"].([]any)) != 1 {
		t.Fatalf("只剩管理员: %v", body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/users/99999", admin, nil); status != http.StatusNotFound {
		t.Fatalf("查不存在的用户应 404: %d", status)
	}
}

func TestAuditTrail(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	job := newJob(t, r, admin, "alpha", "sync")
	createUser(t, r, admin, map[string]any{"userName": "ops", "password": "ops-password-1", "permissions": []string{model.PermJobsView, model.PermJobsRun}, "apps": []string{"alpha"}})
	token := loginAs(t, r, "ops", "ops-password-1")
	triggerRun(t, r, token, job)
	triggerRun(t, r, admin, job)

	// 登录本身也记
	status, body := call(t, r, http.MethodGet, "/api/v1/audit?userName=ops", admin, nil)
	if status != http.StatusOK {
		t.Fatalf("操作记录: %d %v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if data["total"] != float64(2) {
		t.Fatalf("ops 登录一次、执行一次，应记两条: %v", data)
	}
	ran, _ := items[0].(map[string]any)
	if ran["userName"] != "ops" || ran["action"] != "执行了任务" || !strings.Contains(str(ran, "detail"), "应用：alpha") || !strings.Contains(str(ran, "detail"), "任务：sync") || ran["ip"] == "" {
		t.Fatalf("执行任务的那一条不对: %v", items[0])
	}

	if status, body = call(t, r, http.MethodGet, "/api/v1/audit?keyword="+url.QueryEscape("登录"), admin, nil); status != http.StatusOK {
		t.Fatalf("按操作筛: %d %v", status, body)
	}
	if body["data"].(map[string]any)["total"] != float64(2) {
		t.Fatalf("管理员和 ops 各登录一次: %v", body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/audit", token, nil); status != http.StatusForbidden {
		t.Fatalf("普通用户没勾操作记录就不能看: %d %v", status, body)
	}
}

package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// loginAs 使用指定的用户名和密码登录，返回访问令牌。
func loginAs(t *testing.T, r http.Handler, userName, password string) string {
	t.Helper()
	status, body := call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": userName, "password": password})
	if status != http.StatusOK {
		t.Fatalf("%s 登录: %d %v", userName, status, body)
	}
	data, _ := body["data"].(map[string]any)
	return str(data, "access_token")
}

// idText 将响应中的编号格式化为路径可用的文本。
func idText(m map[string]any) string { return fmt.Sprintf("%.0f", m["id"]) }

// newJob 在控制台创建任务，返回编号。
func newJob(t *testing.T, r http.Handler, token, app, name string) string {
	t.Helper()
	id, _ := createJob(t, r, token, app, name, nil)
	return id
}

// triggerRun 手动执行一次任务，返回执行编号。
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
		t.Fatalf("创建用户: %d %v", status, body)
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
		t.Fatalf("新建的用户应为启用状态的普通用户: %v", ops)
	}
	token := loginAs(t, r, "ops", "ops-password-1")
	runAlpha := triggerRun(t, r, token, alpha)

	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/v1/auth/profile", nil, http.StatusOK}, // 查看自身信息、修改自身密码，登录后即可使用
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
		{http.MethodPost, "/api/v1/runs/" + runAlpha + "/kill", map[string]string{"reason": "x"}, http.StatusForbidden}, // 未授予「终止执行」权限
		{http.MethodGet, "/api/v1/apps", nil, http.StatusOK},                                                            // 应用列表登录后即可查看，仅包含被授权的应用
		{http.MethodGet, "/api/v1/instances", nil, http.StatusOK},                                                       // 已授予「移除实例」，执行器查看权限随之授予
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
		{http.MethodGet, "/api/v1/operation-logs", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/users", nil, http.StatusForbidden},
		{http.MethodGet, "/api/v1/users/options", nil, http.StatusForbidden},
		{http.MethodPost, "/api/v1/users", map[string]string{"userName": "x", "password": "x-password-1"}, http.StatusForbidden},
	} {
		status, body := call(t, r, tc.method, tc.path, token, tc.body)
		if status != tc.want {
			t.Errorf("%s %s: 得到 %d，应为 %d: %v", tc.method, tc.path, status, tc.want, body)
		}
	}

	// 列表中只出现被授权的应用
	status, body := call(t, r, http.MethodGet, "/api/v1/jobs", token, nil)
	if items, _ := body["data"].(map[string]any)["items"].([]any); status != http.StatusOK || len(items) != 1 {
		t.Fatalf("任务列表应只有 alpha 的那一个: %v", body)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?app=beta", token, nil)
	if data, _ := body["data"].(map[string]any); status != http.StatusOK || data["total"] != float64(0) {
		t.Fatalf("其他应用的执行记录无法查询: %v", body)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/apps", token, nil)
	if items, _ := body["data"].([]any); status != http.StatusOK || len(items) != 1 {
		t.Fatalf("应用列表应只有 alpha: %v", body)
	}

	// 导出日志：其他应用无记录，压缩包中只有说明文件
	status, _, raw := getRaw(r, "/api/v1/logs/export?app=beta", token)
	if status != http.StatusOK {
		t.Fatalf("导出: %d %s", status, raw)
	}
	if files := unzip(t, raw); len(files) != 1 {
		t.Fatalf("没有被授权的应用时，导出包中应只有说明文件: %v", files)
	}

	// 管理员可以看到全部任务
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
		t.Fatalf("授予概览权限后应能查看统计: %d %v", status, body)
	}
	if strings.Contains(fmt.Sprint(body["data"]), "alpha") {
		t.Fatalf("未授予应用权限时，统计中不应出现其他应用: %v", body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/jobs", token, nil); status != http.StatusForbidden {
		t.Fatalf("未授予任务权限时应无法查看任务: %d %v", status, body)
	}
}

func TestUserManagementAPI(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)

	ops := createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermJobsRun}, "apps": []string{"alpha"},
	})
	if perms, _ := ops["permissions"].([]any); len(perms) != 2 { // 授予功能权限后，对应的查看权限自动授予
		t.Fatalf("权限不正确: %v", ops)
	}
	if apps, _ := ops["apps"].([]any); len(apps) != 1 || apps[0] != "alpha" {
		t.Fatalf("应用不正确: %v", ops)
	}

	for _, tc := range []struct {
		name string
		in   map[string]any
		want int
	}{
		{"用户名重复", map[string]any{"userName": "OPS", "password": "another-password-1"}, http.StatusConflict},
		{"缺少密码", map[string]any{"userName": "nobody"}, http.StatusBadRequest},
		{"密码包含空格", map[string]any{"userName": "nobody", "password": "has space-1"}, http.StatusBadRequest},
		{"未知的权限", map[string]any{"userName": "nobody", "password": "nobody-password-1", "permissions": []string{"jobs:explode"}}, http.StatusBadRequest},
		{"应用名不合法", map[string]any{"userName": "nobody", "password": "nobody-password-1", "apps": []string{"a b"}}, http.StatusBadRequest},
		{"角色不合法", map[string]any{"userName": "nobody", "password": "nobody-password-1", "role": "boss"}, http.StatusBadRequest},
	} {
		if status, body := call(t, r, http.MethodPost, "/api/v1/users", admin, tc.in); status != tc.want {
			t.Errorf("%s: 返回 %d，应为 %d: %v", tc.name, status, tc.want, body)
		}
	}

	opsID := "/api/v1/users/" + idText(ops)
	status, body := call(t, r, http.MethodGet, "/api/v1/users", admin, nil)
	if data, _ := body["data"].(map[string]any); status != http.StatusOK || data["total"] != float64(2) || len(data["items"].([]any)) != 2 {
		t.Fatalf("应有管理员和 ops 两个用户: %v", body)
	}

	// 管理员重置密码：该用户原有的登录失效
	old := loginAs(t, r, "ops", "ops-password-1")
	if status, body = call(t, r, http.MethodPost, opsID+"/password", admin, map[string]string{"newPassword": ""}); status != http.StatusBadRequest {
		t.Fatalf("新密码不能为空应返回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, opsID+"/password", admin, map[string]string{"newPassword": "reset-password-1"}); status != http.StatusOK {
		t.Fatalf("重置密码: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/auth/profile", old, nil); status != http.StatusUnauthorized {
		t.Fatalf("重置后原有登录应失效: %d", status)
	}
	opsToken := loginAs(t, r, "ops", "reset-password-1")

	// 停用：无法登录，已有登录失效
	if status, body = call(t, r, http.MethodPut, opsID, admin, map[string]any{"enabled": false}); status != http.StatusOK || body["data"].(map[string]any)["enabled"] != false {
		t.Fatalf("停用: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"userName": "ops", "password": "reset-password-1"}); status != http.StatusForbidden {
		t.Fatalf("已停用的用户不应能登录: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/auth/profile", opsToken, nil); status != http.StatusUnauthorized {
		t.Fatalf("停用后已有登录应失效: %d", status)
	}

	// 升级为管理员：权限和应用清空
	if status, body = call(t, r, http.MethodPut, opsID, admin, map[string]any{"role": model.RoleAdmin, "enabled": true, "apps": []string{"alpha"}, "permissions": []string{model.PermJobsView}}); status != http.StatusOK {
		t.Fatalf("升级为管理员: %d %v", status, body)
	}
	got, _ := body["data"].(map[string]any)
	if apps, _ := got["apps"].([]any); got["role"] != model.RoleAdmin || got["enabled"] != true || len(apps) != 0 || len(got["permissions"].([]any)) != 0 {
		t.Fatalf("管理员不区分应用和权限: %v", got)
	}

	// 管理员不能停用或删除自己；也不能将最后一个管理员降级
	status, body = call(t, r, http.MethodGet, "/api/v1/auth/profile", admin, nil)
	me, _ := body["data"].(map[string]any)
	mine := "/api/v1/users/" + idText(me)
	if status, _ = call(t, r, http.MethodPut, mine, admin, map[string]any{"enabled": false}); status != http.StatusBadRequest {
		t.Fatalf("不应允许停用自己: %d", status)
	}
	if status, _ = call(t, r, http.MethodDelete, mine, admin, nil); status != http.StatusBadRequest {
		t.Fatalf("不应允许删除自己: %d", status)
	}
	if status, _ = call(t, r, http.MethodPut, opsID, admin, map[string]any{"role": model.RoleUser}); status != http.StatusOK {
		t.Fatalf("将 ops 降级为普通用户: %d", status)
	}
	if status, _ = call(t, r, http.MethodPut, mine, admin, map[string]any{"role": model.RoleUser}); status != http.StatusBadRequest {
		t.Fatalf("不应允许降级最后一个管理员: %d", status)
	}

	if status, _ = call(t, r, http.MethodDelete, opsID, admin, nil); status != http.StatusOK {
		t.Fatalf("删除用户: %d", status)
	}
	if status, _ = call(t, r, http.MethodDelete, opsID, admin, nil); status != http.StatusNotFound {
		t.Fatalf("重复删除应返回 404: %d", status)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/users", admin, nil); status != http.StatusOK {
		t.Fatalf("查询用户: %d %v", status, body)
	} else if data := body["data"].(map[string]any); data["total"] != float64(1) || len(data["items"].([]any)) != 1 {
		t.Fatalf("应只剩管理员: %v", body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/users/99999", admin, nil); status != http.StatusNotFound {
		t.Fatalf("查询不存在的用户应返回 404: %d", status)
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

	// 登录本身也记录；ops 登录一次、执行一次，应有两条
	status, body := call(t, r, http.MethodGet, "/api/v1/operation-logs?userName=ops", admin, nil)
	if status != http.StatusOK {
		t.Fatalf("操作日志: %d %v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if data["total"] != float64(2) {
		t.Fatalf("ops 登录一次、执行一次，应有两条: %v", data)
	}
	ran, _ := items[0].(map[string]any)
	params, _ := ran["params"].(map[string]any)
	if ran["userName"] != "ops" || ran["module"] != model.ModuleJob || ran["operation"] != model.OpRun || ran["description"] != "手动执行任务 alpha/sync" ||
		ran["method"] != "POST" || !strings.HasPrefix(str(ran, "path"), "/api/v1/jobs/") || params["jobName"] != "sync" ||
		ran["status"] != float64(200) || ran["ip"] == "" {
		t.Fatalf("手动执行任务的那条记录不正确: %v", items[0])
	}
	logged, _ := items[1].(map[string]any)
	if logged["module"] != model.ModuleAuth || logged["operation"] != model.OpLogin || logged["description"] != "登录" {
		t.Fatalf("登录的那条记录不正确: %v", items[1])
	}

	// 失败的操作也记录：执行一个不存在的任务
	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs/999999/run", admin, nil); status != http.StatusNotFound {
		t.Fatalf("执行不存在的任务: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs?module="+model.ModuleJob+"&status=404", admin, nil); status != http.StatusOK {
		t.Fatalf("按响应码筛选: %d %v", status, body)
	}
	data = body["data"].(map[string]any)
	if data["total"] != float64(1) {
		t.Fatalf("应有一条失败的记录: %v", data)
	}
	failed := data["items"].([]any)[0].(map[string]any)
	if failed["status"] != float64(404) || failed["errorMsg"] == "" || failed["description"] != "手动执行任务" {
		t.Fatalf("失败的记录不正确: %v", failed)
	}

	if status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs?operation="+model.OpLogin, admin, nil); status != http.StatusOK {
		t.Fatalf("按操作类型筛选: %d %v", status, body)
	}
	if body["data"].(map[string]any)["total"] != float64(2) {
		t.Fatalf("应有管理员和 ops 各一次的登录记录: %v", body)
	}
	// 创建任务 alpha/sync 一次，管理员和 ops 各执行一次 sync
	if status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs?keyword="+url.QueryEscape("sync"), admin, nil); status != http.StatusOK || body["data"].(map[string]any)["total"] != float64(3) {
		t.Fatalf("按说明关键字筛选: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs", token, nil); status != http.StatusForbidden {
		t.Fatalf("未授予操作日志权限的普通用户不应能查看: %d %v", status, body)
	}
}

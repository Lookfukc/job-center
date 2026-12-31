package api

import (
	"net/http"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// GET /users 分页列出用户，按用户名升序，keyword 在用户名中模糊匹配且不区分大小写；
// GET /users/options 返回全部用户的最小清单。两个接口仅管理员可调用。
func TestListUsers(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	bob := createUser(t, r, admin, map[string]any{"userName": "bob", "password": "users-password-1"})
	createUser(t, r, admin, map[string]any{"userName": "Zed", "password": "users-password-1"})
	createUser(t, r, admin, map[string]any{"userName": "amber", "password": "users-password-1"})
	if status, body := call(t, r, http.MethodPut, "/api/v1/users/"+idText(bob), admin, map[string]any{"enabled": false}); status != http.StatusOK {
		t.Fatalf("停用用户: %d %v", status, body)
	}

	// 全部用户按用户名升序：admin、amber、bob、zed
	status, body := call(t, r, http.MethodGet, "/api/v1/users?page=1&pageSize=2", admin, nil)
	if status != http.StatusOK {
		t.Fatalf("查询用户: %d %v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if data["total"] != float64(4) || data["page"] != float64(1) || data["pageSize"] != float64(2) || len(items) != 2 {
		t.Fatalf("应分页返回 4 个用户中的前 2 个: %v", data)
	}
	if first, _ := items[0].(map[string]any); first["userName"] != testUser || first["role"] != model.RoleAdmin {
		t.Fatalf("第一项应为管理员: %v", items[0])
	}
	if second, _ := items[1].(map[string]any); second["userName"] != "amber" || second["enabled"] != true {
		t.Fatalf("第二项应为 amber: %v", items[1])
	}

	// 每一项与单个用户接口的结构相同
	if status, body = call(t, r, http.MethodGet, "/api/v1/users/"+idText(bob), admin, nil); status != http.StatusOK {
		t.Fatalf("查询单个用户: %d %v", status, body)
	}
	single, _ := body["data"].(map[string]any)
	if status, body = call(t, r, http.MethodGet, "/api/v1/users?keyword=bob", admin, nil); status != http.StatusOK {
		t.Fatalf("按关键字查询: %d %v", status, body)
	}
	item, _ := body["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if len(single) == 0 || len(item) != len(single) || item["enabled"] != false || item["role"] != model.RoleUser {
		t.Fatalf("列表项应与单个用户接口的结构相同: %v / %v", item, single)
	}
	for k := range single {
		if _, ok := item[k]; !ok {
			t.Fatalf("列表项缺少字段 %s: %v", k, item)
		}
	}

	// 关键字不区分大小写；无匹配时为空列表
	for kw, want := range map[string][]string{"BO": {"bob"}, "z": {"zed"}, "er": {"amber"}, "nobody": nil} {
		if status, body = call(t, r, http.MethodGet, "/api/v1/users?keyword="+kw, admin, nil); status != http.StatusOK {
			t.Fatalf("按关键字 %s 查询: %d %v", kw, status, body)
		}
		data = body["data"].(map[string]any)
		got := data["items"].([]any)
		if data["total"] != float64(len(want)) || len(got) != len(want) {
			t.Fatalf("关键字 %s 应匹配 %v: %v", kw, want, data)
		}
		for i := range want {
			if got[i].(map[string]any)["userName"] != want[i] {
				t.Fatalf("关键字 %s 的第 %d 项应为 %s: %v", kw, i, want[i], got)
			}
		}
	}
	// 默认分页；pageSize 超过上限时拒绝
	if status, body = call(t, r, http.MethodGet, "/api/v1/users", admin, nil); status != http.StatusOK || body["data"].(map[string]any)["total"] != float64(4) {
		t.Fatalf("默认分页应返回全部用户: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/users?pageSize=201", admin, nil); status != http.StatusBadRequest {
		t.Fatalf("pageSize 超过上限应返回 400: %d", status)
	}

	// 最小清单：全部用户（含已停用的），按用户名升序
	status, body = call(t, r, http.MethodGet, "/api/v1/users/options", admin, nil)
	if status != http.StatusOK {
		t.Fatalf("查询用户清单: %d %v", status, body)
	}
	options, _ := body["data"].([]any)
	if len(options) != 4 {
		t.Fatalf("清单应包含全部 4 个用户: %v", body)
	}
	for i, want := range []struct {
		name    string
		enabled bool
	}{{testUser, true}, {"amber", true}, {"bob", false}, {"zed", true}} {
		opt, _ := options[i].(map[string]any)
		if len(opt) != 2 || opt["userName"] != want.name || opt["enabled"] != want.enabled {
			t.Fatalf("清单第 %d 项应为 %s: %v", i, want.name, opt)
		}
	}

	// 普通用户无权调用
	createUser(t, r, admin, map[string]any{"userName": "ops", "password": "ops-password-1"})
	token := loginAs(t, r, "ops", "ops-password-1")
	for _, path := range []string{"/api/v1/users", "/api/v1/users/options"} {
		if status, _ = call(t, r, http.MethodGet, path, token, nil); status != http.StatusForbidden {
			t.Fatalf("普通用户调用 %s 应返回 403: %d", path, status)
		}
	}
}

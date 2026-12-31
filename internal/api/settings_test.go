package api

import (
	"net/http"
	"testing"
)

// 应用设置（自动注册、时区、保留天数）随心跳上报，可在应用列表中查看；不合法的心跳被拒绝。
func TestAppSettings(t *testing.T) {
	_, r := newTestAPI(t)
	path := executorPath + "/heartbeat"

	beat := heartbeat("orders", "10.0.0.5:8081", map[string]any{"name": "cleanup"})
	beat["settings"] = map[string]any{"autoCreate": true, "timezone": "Asia/Shanghai", "retentionDays": 7}
	if status, body := asExecutor(t, r, http.MethodPost, path, beat); status != http.StatusOK {
		t.Fatalf("携带设置的心跳: %d %v", status, body)
	}
	if status, body := asExecutor(t, r, http.MethodPost, path, heartbeat("billing", "10.0.0.6:8081")); status != http.StatusOK {
		t.Fatalf("未携带设置的心跳: %d %v", status, body)
	}

	_, body := call(t, r, http.MethodGet, "/api/v1/apps", login(t, r), nil)
	apps := map[string]map[string]any{}
	for _, a := range objects(t, body) {
		apps[str(a, "app")] = a
	}
	if a := apps["orders"]; a == nil || a["autoCreate"] != true || a["timezone"] != "Asia/Shanghai" || a["retentionDays"] != float64(7) {
		t.Errorf("orders 的设置不正确: %v", a)
	}
	// 未上报设置的应用：自动注册关闭、时区 UTC、保留 30 天
	if a := apps["billing"]; a == nil || a["autoCreate"] != false || a["timezone"] != "" || a["retentionDays"] != float64(30) {
		t.Errorf("未上报设置的应用应显示默认值: %v", a)
	}

	// 自动注册按应用生效：orders 已开启，上报的任务直接注册；billing 已关闭，不注册
	beat = heartbeat("orders", "10.0.0.5:8081", map[string]any{"name": "cleanup", "cron": "0 3 * * *"})
	beat["settings"] = map[string]any{"autoCreate": true, "timezone": "Asia/Shanghai", "retentionDays": 7}
	asExecutor(t, r, http.MethodPost, path, beat)
	if status, body := asExecutor(t, r, http.MethodPost, path, heartbeat("billing", "10.0.0.6:8081", map[string]any{"name": "invoice"})); status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}
	_, body = call(t, r, http.MethodGet, "/api/v1/apps", login(t, r), nil)
	for _, a := range objects(t, body) {
		want := float64(0)
		if str(a, "app") == "orders" {
			want = 1
		}
		if a["registered"] != want {
			t.Errorf("%s 已注册的任务数 = %v，应为 %v", str(a, "app"), a["registered"], want)
		}
	}

	for _, bad := range []map[string]any{
		{"timezone": "Mars/Olympus"},
		{"retentionDays": 3651},
		{"retentionDays": -2},
		{"retentionDays": 1.5},
	} {
		beat = heartbeat("orders", "10.0.0.5:8081")
		beat["settings"] = bad
		if status, body := asExecutor(t, r, http.MethodPost, path, beat); status != http.StatusBadRequest {
			t.Errorf("设置 %v 不合法应返回 400: %d %v", bad, status, body)
		}
	}
	// 永久保留（-1）合法；未上报的项使用默认值
	beat = heartbeat("orders", "10.0.0.5:8081")
	beat["settings"] = map[string]any{"retentionDays": -1}
	if status, body := asExecutor(t, r, http.MethodPost, path, beat); status != http.StatusOK {
		t.Fatalf("retentionDays 为 -1 应合法: %d %v", status, body)
	}
	_, body = call(t, r, http.MethodGet, "/api/v1/apps", login(t, r), nil)
	for _, a := range objects(t, body) {
		if str(a, "app") == "orders" && (a["retentionDays"] != float64(-1) || a["autoCreate"] != false) {
			t.Errorf("本次心跳未上报的设置项应恢复默认值: %v", a)
		}
	}
}

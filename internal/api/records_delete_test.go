package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/model"
)

// killedRun 手动执行一次任务并终止该执行，返回一个已结束（已终止）的执行编号。
func killedRun(t *testing.T, r http.Handler, token, jobID string) string {
	t.Helper()
	run := triggerRun(t, r, token, jobID)
	if status, body := call(t, r, http.MethodPost, "/api/v1/runs/"+run+"/kill", token, map[string]string{"reason": "清理测试数据"}); status != http.StatusOK {
		t.Fatalf("终止执行 %s: %d %v", run, status, body)
	}
	return run
}

// totalOf 返回列表接口响应中的 total。
func totalOf(t *testing.T, body map[string]any) float64 {
	t.Helper()
	data, _ := body["data"].(map[string]any)
	n, ok := data["total"].(float64)
	if !ok {
		t.Fatalf("响应 data.total 应为数值: %v", body)
	}
	return n
}

// numberOf 返回响应体 data 中的数值字段。
func numberOf(t *testing.T, body map[string]any, key string) float64 {
	t.Helper()
	data, _ := body["data"].(map[string]any)
	n, ok := data[key].(float64)
	if !ok {
		t.Fatalf("响应 data.%s 应为数值: %v", key, body)
	}
	return n
}

// listTotal 调用列表接口并返回 total。
func listTotal(t *testing.T, r http.Handler, token, path string) float64 {
	t.Helper()
	status, body := call(t, r, http.MethodGet, path, token, nil)
	if status != http.StatusOK {
		t.Fatalf("查询列表 %s: %d %v", path, status, body)
	}
	return totalOf(t, body)
}

// latestLog 返回最新一条符合查询条件的操作日志记录。
func latestLog(t *testing.T, r http.Handler, admin, query string) map[string]any {
	t.Helper()
	status, body := call(t, r, http.MethodGet, "/api/v1/operation-logs?"+query, admin, nil)
	if status != http.StatusOK {
		t.Fatalf("查询操作日志: %d %v", status, body)
	}
	items := body["data"].(map[string]any)["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("应有操作日志记录: %s %v", query, body)
	}
	row, _ := items[0].(map[string]any)
	return row
}

// POST /runs/delete 删除所选的已结束的执行及其日志；包含待执行、执行中的执行时整批拒绝；
// 普通用户只能删除被授权应用的执行。
func TestDeleteRuns(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	alpha := newJob(t, r, admin, "alpha", "sync")
	beta := newJob(t, r, admin, "beta", "sync")
	done := []string{killedRun(t, r, admin, alpha), killedRun(t, r, admin, alpha), killedRun(t, r, admin, beta)}
	active := triggerRun(t, r, admin, beta)

	for _, tc := range []struct {
		name string
		body any
	}{
		{"缺少 ids", map[string]any{}},
		{"ids 为空", map[string]any{"ids": []string{}}},
		{"ids 超过 500 个", map[string]any{"ids": manyRunIDs(501)}},
	} {
		if status, _ := call(t, r, http.MethodPost, "/api/v1/runs/delete", admin, tc.body); status != http.StatusBadRequest {
			t.Errorf("%s时应返回 400: %d", tc.name, status)
		}
	}

	// 待执行的执行不可删除：整批拒绝，已结束的执行也不删除
	status, body := call(t, r, http.MethodPost, "/api/v1/runs/delete", admin, map[string]any{"ids": []string{done[0], active}})
	if status != http.StatusBadRequest || body["msg"] != "执行 #"+active+" 进行中，请先终止" {
		t.Fatalf("包含待执行的执行时应整批拒绝: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/runs/"+done[0], admin, nil); status != http.StatusOK {
		t.Fatalf("整批拒绝时已结束的执行不应删除: %d", status)
	}

	// 普通用户只能删除被授权应用的执行：包含其他应用的执行时整批拒绝
	createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermRunsView, model.PermRunsKill, model.PermRunsDelete}, "apps": []string{"alpha"},
	})
	token := loginAs(t, r, "ops", "ops-password-1")
	status, body = call(t, r, http.MethodPost, "/api/v1/runs/delete", token, map[string]any{"ids": done})
	if status != http.StatusForbidden || body["msg"] != "没有权限：应用 beta" {
		t.Fatalf("包含未授权应用的执行时应整批拒绝: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, "/api/v1/runs/delete", token, map[string]any{"ids": done[:2]})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 2 {
		t.Fatalf("应删除 2 次执行: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/runs/"+done[0], admin, nil); status != http.StatusNotFound {
		t.Fatalf("删除后不应再查询到该执行: %d", status)
	}

	// 管理员删除；重复、不存在的编号忽略
	status, body = call(t, r, http.MethodPost, "/api/v1/runs/delete", admin, map[string]any{"ids": []string{done[2], "nope", done[2]}})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 1 {
		t.Fatalf("应删除 1 次执行: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/runs"); got != 1 {
		t.Fatalf("删除后应只剩 1 次待执行的执行: %v", got)
	}
	// 操作日志记录条数；被拒绝的请求也记录并写明原因
	row := latestLog(t, r, admin, "module="+model.ModuleRun+"&operation="+model.OpDelete+"&status=200")
	if params, _ := row["params"].(map[string]any); row["userName"] != testUser || row["description"] != "删除执行记录：1 条" || params["deleted"] != float64(1) {
		t.Fatalf("删除执行记录的操作日志不正确: %v", row)
	}
	if row = latestLog(t, r, admin, "module="+model.ModuleRun+"&operation="+model.OpDelete+"&status=403"); row["userName"] != "ops" ||
		row["description"] != "删除执行记录" || row["errorMsg"] == "" {
		t.Fatalf("被拒绝的请求也应记录操作日志及原因: %v", row)
	}

	// 编号不存在时删除 0 条
	if status, body = call(t, r, http.MethodPost, "/api/v1/runs/delete", admin, map[string]any{"ids": []string{"nope"}}); status != http.StatusOK || numberOf(t, body, "deleted") != 0 {
		t.Fatalf("编号不存在时应删除 0 次: %d %v", status, body)
	}
}

// POST /runs/clear 按筛选条件删除已结束的执行，待执行、执行中的执行保留并计入 skipped；
// 筛选条件不合法时返回 400；普通用户只能清空被授权应用的执行。
func TestClearRuns(t *testing.T) {
	_, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	alpha := newJob(t, r, admin, "alpha", "sync")
	beta := newJob(t, r, admin, "beta", "sync")
	for i := 0; i < 3; i++ {
		killedRun(t, r, admin, alpha)
	}
	killedRun(t, r, admin, beta)
	triggerRun(t, r, admin, alpha)
	triggerRun(t, r, admin, beta)

	// 筛选条件与查询执行记录使用同一套解析
	for _, tc := range []struct {
		body any
		msg  string
	}{
		{map[string]any{"jobId": "abc"}, "jobId 不合法"},
		{map[string]any{"from": "2026-12-01"}, "from 必须是 RFC 3339 格式的时间（如 2026-12-01T00:00:00Z）"},
	} {
		if status, body := call(t, r, http.MethodPost, "/api/v1/runs/clear", admin, tc.body); status != http.StatusBadRequest || body["msg"] != tc.msg {
			t.Fatalf("筛选条件不合法时应返回 400: %d %v", status, body)
		}
	}

	createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermRunsView, model.PermRunsDelete}, "apps": []string{"alpha"},
	})
	token := loginAs(t, r, "ops", "ops-password-1")
	status, body := call(t, r, http.MethodPost, "/api/v1/runs/clear", token, map[string]any{})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 3 || numberOf(t, body, "skipped") != 1 {
		t.Fatalf("普通用户应仅清空被授权应用的执行: %d %v", status, body)
	}
	if listTotal(t, r, admin, "/api/v1/runs?app=alpha") != 1 || listTotal(t, r, admin, "/api/v1/runs?app=beta") != 2 {
		t.Fatalf("其他应用的执行和待执行的执行不应删除: %v", body)
	}

	// 按状态筛选
	status, body = call(t, r, http.MethodPost, "/api/v1/runs/clear", admin, map[string]any{"app": "beta", "status": model.RunKilled})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 1 || numberOf(t, body, "skipped") != 0 {
		t.Fatalf("应删除 beta 应用中已终止的 1 次执行: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/runs"); got != 2 {
		t.Fatalf("应只剩 2 次待执行的执行: %v", got)
	}

	// 无请求体视为无条件；操作日志记录条数和已指定的筛选条件
	status, body = call(t, r, http.MethodPost, "/api/v1/runs/clear", admin, nil)
	if status != http.StatusOK || numberOf(t, body, "deleted") != 0 || numberOf(t, body, "skipped") != 2 {
		t.Fatalf("无条件时应删除 0 次、保留 2 次: %d %v", status, body)
	}
	row := latestLog(t, r, admin, "module="+model.ModuleRun+"&operation="+model.OpCleanup+"&status=200")
	params, _ := row["params"].(map[string]any)
	if row["description"] != "清空执行记录：删除 0 条，保留 2 条" || params["deleted"] != float64(0) || params["skipped"] != float64(2) || len(params) != 2 {
		t.Fatalf("无条件时操作日志仅记录条数: %v", row)
	}
	if row = latestLog(t, r, admin, "module="+model.ModuleRun+"&operation="+model.OpCleanup+"&status=200&userName=ops"); row["description"] != "清空执行记录：删除 3 条，保留 1 条" {
		t.Fatalf("普通用户清空执行记录的操作日志不正确: %v", row)
	}
	if row = latestLog(t, r, admin, "module="+model.ModuleRun+"&operation="+model.OpCleanup+"&status=400"); row["errorMsg"] == "" {
		t.Fatalf("被拒绝的请求也应记录操作日志及原因: %v", row)
	}
}

// POST /alerts/events/delete、POST /alerts/events/clear 删除告警记录，待发送的记录删除后不再发送。
func TestDeleteAlertEvents(t *testing.T) {
	a, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var pending *model.AlertEvent
	for i, status := range []string{alert.StatusPending, alert.StatusSent, alert.StatusFailed, alert.StatusPending, alert.StatusSent} {
		kind := alert.KindFail
		if i%2 == 1 {
			kind = alert.KindRecover
		}
		ev := &model.AlertEvent{Kind: kind, Subject: "job:1", Title: "任务失败：sync", Status: status, Created: model.FromTime(at.Add(time.Duration(i) * time.Hour))}
		if err := a.db.Create(ev).Error; err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			pending = ev
		}
	}

	for _, tc := range []struct {
		name string
		body any
	}{
		{"缺少 ids", map[string]any{}},
		{"ids 为空", map[string]any{"ids": []int64{}}},
		{"ids 超过 500 个", map[string]any{"ids": manyAlertIDs(501)}},
	} {
		if status, _ := call(t, r, http.MethodPost, "/api/v1/alerts/events/delete", admin, tc.body); status != http.StatusBadRequest {
			t.Errorf("%s时应返回 400: %d", tc.name, status)
		}
	}
	status, body := call(t, r, http.MethodPost, "/api/v1/alerts/events/delete", admin, map[string]any{"ids": []int64{pending.ID, pending.ID, 9999}})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 1 {
		t.Fatalf("应删除 1 条告警记录: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/alerts/events?status="+alert.StatusPending); got != 1 {
		t.Fatalf("删除后应剩 1 条待发送的记录: %v", got)
	}

	// 依次按类型、时间范围、无条件清空；剩余记录：第 3、5 条（第 2 小时、第 4 小时）
	for _, tc := range []struct {
		body      map[string]any
		deleted   float64
		remaining float64
	}{
		{map[string]any{"kind": alert.KindRecover}, 2, 2},
		{map[string]any{"from": at.Add(time.Hour).Format(time.RFC3339), "to": at.Add(3 * time.Hour).Format(time.RFC3339)}, 1, 1},
		{map[string]any{}, 1, 0},
	} {
		status, body = call(t, r, http.MethodPost, "/api/v1/alerts/events/clear", admin, tc.body)
		if status != http.StatusOK || numberOf(t, body, "deleted") != tc.deleted {
			t.Fatalf("按条件 %v 清空应删除 %.0f 条: %d %v", tc.body, tc.deleted, status, body)
		}
		if got := listTotal(t, r, admin, "/api/v1/alerts/events"); got != tc.remaining {
			t.Fatalf("清空后应剩 %.0f 条告警记录: %v", tc.remaining, got)
		}
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/alerts/events/clear", admin, map[string]any{"status": "ok"}); status != http.StatusBadRequest || body["msg"] != "status 只能是 pending、sent 或 failed" {
		t.Fatalf("筛选条件不合法时应返回 400: %d %v", status, body)
	}

	if row := latestLog(t, r, admin, "module="+model.ModuleAlert+"&operation="+model.OpDelete+"&status=200"); row["description"] != "删除告警记录：1 条" {
		t.Fatalf("删除告警记录的操作日志不正确: %v", row)
	}
	row := latestLog(t, r, admin, "module="+model.ModuleAlert+"&operation="+model.OpCleanup+"&status=200")
	if params, _ := row["params"].(map[string]any); row["description"] != "清空告警记录：1 条" || params["deleted"] != float64(1) || len(params) != 1 {
		t.Fatalf("无条件时操作日志仅记录条数: %v", row)
	}

	// 未授予删除权限的普通用户不可调用
	createUser(t, r, admin, map[string]any{"userName": "ops", "password": "ops-password-1", "permissions": []string{model.PermAlertsView}})
	token := loginAs(t, r, "ops", "ops-password-1")
	for _, path := range []string{"/api/v1/alerts/events/delete", "/api/v1/alerts/events/clear"} {
		if status, _ = call(t, r, http.MethodPost, path, token, map[string]any{}); status != http.StatusForbidden {
			t.Fatalf("未授予权限时调用 %s 应返回 403: %d", path, status)
		}
	}
}

// manyRunIDs 生成 n 个执行编号。
func manyRunIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("r%d", i)
	}
	return ids
}

// manyAlertIDs 生成 n 个告警记录编号。
func manyAlertIDs(n int) []int64 {
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	return ids
}

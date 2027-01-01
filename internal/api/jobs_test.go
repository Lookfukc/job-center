package api

import (
	"net/http"
	"strings"
	"testing"
)

// executorPath 是执行器接入接口的前缀。
const executorPath = "/api/v1/executor"

// login 用测试管理员的密码登录，返回访问令牌。
func login(t *testing.T, r http.Handler) string {
	t.Helper()
	return str(loginWith(t, r, testPass), "access_token")
}

// asExecutor 发送执行器接入接口的请求，并携带正确的执行器令牌。
func asExecutor(t *testing.T, r http.Handler, method, path string, body any) (int, map[string]any) {
	t.Helper()
	return callExec(t, r, method, path, testToken, "", body)
}

// data 读取响应体中的 data 对象。
func data(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	d, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("响应里没有 data 对象: %v", body)
	}
	return d
}

// objects 将响应体中的 data 数组解析为对象列表。
func objects(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["data"].([]any)
	if !ok {
		t.Fatalf("响应里的 data 不是数组: %v", body)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("数组里有不是对象的项: %v", body)
		}
		out = append(out, m)
	}
	return out
}

// pageItems 读取分页列表（data.items）中的条目。
func pageItems(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	return objects(t, map[string]any{"data": data(t, body)["items"]})
}

func heartbeat(app, address string, jobs ...map[string]any) map[string]any {
	if jobs == nil {
		jobs = []map[string]any{}
	}
	return map[string]any{"app": app, "address": address, "name": app + "-1", "version": "1.0.0", "jobs": jobs}
}

// createJob 在控制台创建任务，要求成功，返回任务 id。
func createJob(t *testing.T, r http.Handler, token, app, name string, extra map[string]any) (string, map[string]any) {
	t.Helper()
	body := map[string]any{"app": app, "name": name}
	for k, v := range extra {
		body[k] = v
	}
	status, resp := call(t, r, http.MethodPost, "/api/v1/jobs", token, body)
	if status != http.StatusOK {
		t.Fatalf("创建任务 %s/%s: %d %v", app, name, status, resp)
	}
	d := data(t, resp)
	if str(d, "id") == "" {
		t.Fatalf("创建任务未返回 id: %v", resp)
	}
	return str(d, "id"), d
}

func TestExecutorHeartbeat(t *testing.T) {
	_, r := newTestAPI(t)
	path := executorPath + "/heartbeat"
	beat := heartbeat("orders", "10.0.0.5:8081")

	if status, _ := call(t, r, http.MethodPost, path, login(t, r), beat); status != http.StatusUnauthorized {
		t.Fatalf("用户的访问令牌不可用作执行器令牌: %d", status)
	}

	status, body := asExecutor(t, r, http.MethodPost, path, beat)
	if status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}
	if d := data(t, body); d["heartbeatSec"] != float64(30) || d["serverTime"] == nil || d["version"] != "test" {
		t.Fatalf("心跳应返回建议的心跳间隔、服务器时间和中心版本: %v", body)
	}

	if status, _ = asExecutor(t, r, http.MethodPost, path, heartbeat("bad app!", "10.0.0.5:8081")); status != http.StatusBadRequest {
		t.Fatalf("应用名不合法应返回 400: %d", status)
	}
	if status, _ = asExecutor(t, r, http.MethodPost, path, map[string]any{"app": "orders", "address": "10.0.0.5:8081"}); status != http.StatusOK {
		t.Fatalf("未携带任务清单的心跳也应成功: %d", status)
	}
}

func TestHeartbeatRegistry(t *testing.T) {
	_, r := newTestAPI(t)
	token := login(t, r)
	const address = "10.0.0.5:8081"
	spec := map[string]any{"name": "cleanup", "title": "清理过期文件", "cron": "0 3 * * *", "timeoutSec": 300}
	if status, body := asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", heartbeat("orders", address, spec)); status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}

	// 自动注册关闭：上报的任务只出现在清单中，数据库中尚未创建。
	status, body := call(t, r, http.MethodGet, "/api/v1/reported?app=orders", token, nil)
	if status != http.StatusOK {
		t.Fatalf("上报清单: %d %v", status, body)
	}
	list := objects(t, body)
	if len(list) != 1 || str(list[0], "name") != "cleanup" || list[0]["registered"] != false || str(list[0], "cron") != "0 3 * * *" {
		t.Fatalf("上报清单应有一条未注册的 cleanup: %v", body)
	}
	if from, _ := list[0]["from"].([]any); len(from) != 1 || from[0] != address {
		t.Fatalf("上报清单应标明上报实例: %v", body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/reported", token, nil); status != http.StatusBadRequest {
		t.Fatalf("查询上报清单必须指定 app: %d %v", status, body)
	}

	if status, body = call(t, r, http.MethodGet, "/api/v1/jobs?app=orders", token, nil); status != http.StatusOK || data(t, body)["total"] != float64(0) {
		t.Fatalf("未开启自动注册时任务列表应为空: %d %v", status, body)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/instances?app=orders", token, nil)
	insts := objects(t, body)
	if status != http.StatusOK || len(insts) != 1 || insts[0]["live"] != true || insts[0]["jobs"] != float64(1) || str(insts[0], "address") != address {
		t.Fatalf("应有一个在线实例: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/instances?app=nobody", token, nil); status != http.StatusOK || len(objects(t, body)) != 0 {
		t.Fatalf("其他应用不应出现在实例列表中: %d %v", status, body)
	}

	apps := func() map[string]any {
		status, body := call(t, r, http.MethodGet, "/api/v1/apps", token, nil)
		if status != http.StatusOK {
			t.Fatalf("应用列表: %d %v", status, body)
		}
		return objects(t, body)[0]
	}
	if a := apps(); str(a, "app") != "orders" || a["instances"] != float64(1) || a["jobs"] != float64(0) || a["reported"] != float64(1) || a["registered"] != float64(0) {
		t.Fatalf("应用列表: %v", a)
	}

	// 在控制台创建已上报的任务：沿用代码中的设置。
	id, job := createJob(t, r, token, "orders", "cleanup", nil)
	if job["fromCode"] != true || str(job, "title") != "清理过期文件" || str(job, "cron") != "0 3 * * *" || job["timeoutSec"] != float64(300) {
		t.Fatalf("创建已上报的任务应沿用代码中的设置: %v", job)
	}
	if changed, _ := job["changed"].([]any); len(changed) != 0 {
		t.Fatalf("未修改设置时 changed 应为空: %v", job)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/reported?app=orders", token, nil)
	if list = objects(t, body); status != http.StatusOK || len(list) != 1 || list[0]["registered"] != true || str(list[0], "jobId") != id {
		t.Fatalf("创建后上报清单应标明已注册: %d %v", status, body)
	}
	if a := apps(); a["jobs"] != float64(1) || a["registered"] != float64(1) {
		t.Fatalf("创建后应用列表应同步更新: %v", a)
	}

	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]string{"app": "orders", "name": "cleanup"}); status != http.StatusConflict {
		t.Fatalf("重复创建应返回 409: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]any{"app": "orders", "name": "cleanup2", "cron": "not a cron"}); status != http.StatusBadRequest {
		t.Fatalf("定时表达式不合法应返回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]string{"app": "orders", "name": "bad name!"}); status != http.StatusBadRequest {
		t.Fatalf("任务名不合法应返回 400: %d %v", status, body)
	}
}

func TestJobLifecycle(t *testing.T) {
	_, r := newTestAPI(t)
	if status, _ := call(t, r, http.MethodGet, "/api/v1/jobs", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("未登录应返回 401: %d", status)
	}
	token := login(t, r)
	id, job := createJob(t, r, token, "billing", "sync", map[string]any{
		"title": "同步", "cron": "*/5 * * * *", "timeoutSec": 60, "param": "full", "retryCount": 2,
	})
	path := "/api/v1/jobs/" + id

	if job["fromCode"] != false || job["enabled"] != true || job["nextTrigger"] == nil {
		t.Fatalf("新建的任务: %v", job)
	}
	changed := map[string]bool{}
	for _, c := range job["changed"].([]any) {
		changed[c.(string)] = true
	}
	if !changed["cron"] || !changed["timeoutSec"] || !changed["param"] || !changed["retryCount"] || changed["description"] {
		t.Fatalf("控制台中给出的设置均计为已修改: %v", job["changed"])
	}

	// 修改设置：给出的项被修改，未给出的项保持不变。
	status, body := call(t, r, http.MethodPut, path, token, map[string]any{"timeoutSec": 120, "description": "每天同步"})
	job = data(t, body)
	if status != http.StatusOK || job["timeoutSec"] != float64(120) || str(job, "description") != "每天同步" || job["param"] != "full" {
		t.Fatalf("修改设置: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"blockStrategy": "nope"}); status != http.StatusBadRequest {
		t.Fatalf("阻塞策略不合法应返回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"cron": "x"}); status != http.StatusBadRequest {
		t.Fatalf("定时表达式不合法应返回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, path, token, nil); status != http.StatusOK || data(t, body)["timeoutSec"] != float64(120) {
		t.Fatalf("被拒绝的修改不应生效: %d %v", status, body)
	}

	// 控制台创建的任务没有代码中的设置可恢复。
	if status, body = call(t, r, http.MethodPost, path+"/revert", token, nil); status != http.StatusBadRequest {
		t.Fatalf("控制台创建的任务恢复设置应返回 400: %d %v", status, body)
	}

	// 停用后无法执行。
	if status, body = call(t, r, http.MethodPut, path+"/enabled", token, map[string]bool{"enabled": false}); status != http.StatusOK || data(t, body)["enabled"] != false || data(t, body)["nextTrigger"] != nil {
		t.Fatalf("停用: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, path+"/run", token, nil); status != http.StatusBadRequest {
		t.Fatalf("已停用的任务无法执行: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path+"/enabled", token, map[string]bool{"enabled": true}); status != http.StatusOK || data(t, body)["enabled"] != true || data(t, body)["nextTrigger"] == nil {
		t.Fatalf("启用: %d %v", status, body)
	}

	// 手动执行：先创建执行记录，由调度主实例下发。
	status, body = call(t, r, http.MethodPost, path+"/run", token, nil)
	run1 := data(t, body)
	if status != http.StatusOK || str(run1, "status") != "queued" || str(run1, "trigger") != "manual" || str(run1, "operator") != "admin" || str(run1, "jobId") != id || run1["param"] != "full" {
		t.Fatalf("手动执行: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, path+"/run", token, map[string]string{"param": "once"})
	run2 := data(t, body)
	if status != http.StatusOK || run2["param"] != "once" {
		t.Fatalf("仅对本次执行生效的参数: %d %v", status, body)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/runs?jobId="+id, token, nil)
	if status != http.StatusOK || data(t, body)["total"] != float64(2) || len(pageItems(t, body)) != 2 {
		t.Fatalf("执行记录: %d %v", status, body)
	}

	// 日志：执行器上报，控制台分批读取。
	run1Path := "/api/v1/runs/" + str(run1, "id")
	run1Exec := executorPath + "/runs/" + str(run1, "id")
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/logs", map[string]any{"lines": []map[string]string{{"message": "第一步"}, {"level": "WARN", "message": "第二步"}}}); status != http.StatusOK || data(t, body)["accepted"] != float64(2) {
		t.Fatalf("上报日志: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodGet, run1Path+"/logs", token, nil)
	logs := data(t, body)
	if status != http.StatusOK || len(logs["items"].([]any)) != 2 || logs["next"] != float64(0) {
		t.Fatalf("读取日志: %d %v", status, body)
	}
	first := logs["items"].([]any)[0].(map[string]any)
	if first["level"] != "info" || first["message"] != "第一步" || first["at"] == nil {
		t.Fatalf("未指定级别的日志按 info 保存: %v", first)
	}
	// 一批读满时 next 为该批最后一行的行号，表示可能还有未读取的日志；读取完毕后 next 为 0。
	for _, step := range []struct {
		query string
		next  float64
	}{
		{"limit=1", 1},
		{"after=1&limit=1", 2},
		{"after=2&limit=1", 0},
	} {
		status, body = call(t, r, http.MethodGet, run1Path+"/logs?"+step.query, token, nil)
		if status != http.StatusOK || data(t, body)["next"] != step.next {
			t.Fatalf("读取日志 %s: %d %v", step.query, status, body)
		}
	}
	if status, body = call(t, r, http.MethodGet, run1Path+"/logs?after=1&limit=1", token, nil); status != http.StatusOK || len(data(t, body)["items"].([]any)) != 1 || str(data(t, body)["items"].([]any)[0].(map[string]any), "message") != "第二步" {
		t.Fatalf("从上一次的行号继续读取: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/runs/r-nope/logs", token, nil); status != http.StatusNotFound {
		t.Fatalf("不存在的执行没有日志: %d %v", status, body)
	}

	// 上报结果。
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "running"}); status != http.StatusBadRequest {
		t.Fatalf("结果只能是成功或失败: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "failed", "error": "boom", "logs": "x"}); status != http.StatusBadRequest {
		t.Fatalf("请求体不合法应返回 400: %d %v", status, body)
	}
	status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]any{"status": "failed", "error": "boom", "logs": []map[string]string{{"message": "出错前"}}})
	if status != http.StatusOK || data(t, body)["applied"] != true || str(data(t, body), "status") != "failed" {
		t.Fatalf("上报失败结果: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run1Path, token, nil); status != http.StatusOK || data(t, body)["status"] != "failed" || str(data(t, body), "error") != "boom" || data(t, body)["logLines"] != float64(3) {
		t.Fatalf("失败的结果: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run1Path+"/logs", token, nil); status != http.StatusOK || len(data(t, body)["items"].([]any)) != 3 {
		t.Fatalf("随结果一并上报的日志也应保存: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "success", "result": "late"}); status != http.StatusOK || data(t, body)["applied"] != false || str(data(t, body), "status") != "failed" {
		t.Fatalf("已结束的执行再次上报结果不被采纳: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, "/api/v1/runs/r-nope/report", map[string]string{"status": "success"}); status != http.StatusNotFound {
		t.Fatalf("向不存在的执行上报结果应返回 404: %d %v", status, body)
	}

	// 失败后按任务的重试设置创建下一次重试。
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?jobId="+id+"&status=queued", token, nil)
	queued := pageItems(t, body)
	if status != http.StatusOK || len(queued) != 2 {
		t.Fatalf("失败后应新增一条排队中的重试: %d %v", status, body)
	}
	var retry map[string]any
	for _, item := range queued {
		if str(item, "trigger") == "retry" {
			retry = item
		}
	}
	if retry == nil || retry["attempt"] != float64(1) || str(retry, "retryOf") != str(run1, "id") || retry["param"] != "full" {
		t.Fatalf("重试的执行: %v", retry)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?app=billing&jobName=sync&status=failed", token, nil)
	if status != http.StatusOK || data(t, body)["total"] != float64(1) {
		t.Fatalf("按应用、任务、状态筛选: %d %v", status, body)
	}

	// 终止。
	run2Path := "/api/v1/runs/" + str(run2, "id")
	if status, body = call(t, r, http.MethodPost, run1Path+"/kill", token, map[string]string{"reason": "已经结束了"}); status != http.StatusOK || data(t, body)["status"] != "failed" {
		t.Fatalf("已结束的执行终止后按原值返回: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, run2Path+"/kill", token, map[string]string{"reason": "不需要了"})
	if status != http.StatusOK || data(t, body)["status"] != "killed" || !strings.Contains(str(data(t, body), "error"), "管理员 admin 终止：不需要了") {
		t.Fatalf("终止排队中的执行: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, run2Path+"/kill", token, nil); status != http.StatusOK || data(t, body)["status"] != "killed" {
		t.Fatalf("重复终止仍按原值返回: %d %v", status, body)
	}

	// 删除：排队中的执行作废，执行记录保留。
	if status, body = call(t, r, http.MethodPost, path+"/run", token, nil); status != http.StatusOK {
		t.Fatalf("手动执行: %d %v", status, body)
	}
	run3 := "/api/v1/runs/" + str(data(t, body), "id")
	if status, body = call(t, r, http.MethodDelete, path, token, nil); status != http.StatusOK {
		t.Fatalf("删除任务: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, path, token, nil); status != http.StatusNotFound {
		t.Fatalf("已删除的任务应返回 404: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"timeoutSec": 5}); status != http.StatusNotFound {
		t.Fatalf("修改不存在的任务应返回 404: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run3, token, nil); status != http.StatusOK || data(t, body)["status"] != "skipped" {
		t.Fatalf("任务删除后排队中的执行作废: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/jobs?app=billing", token, nil); status != http.StatusOK || data(t, body)["total"] != float64(0) {
		t.Fatalf("任务列表: %d %v", status, body)
	}
}

func TestBadRequests(t *testing.T) {
	_, r := newTestAPI(t)
	token := login(t, r)
	if status, body := asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", heartbeat("orders", "10.0.0.5:8081", map[string]any{"name": "cleanup"})); status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}
	id, _ := createJob(t, r, token, "orders", "cleanup", nil)
	job, run, enabled := "/api/v1/jobs/"+id, "/api/v1/jobs/"+id+"/run", "/api/v1/jobs/"+id+"/enabled"
	const missing, missingRun = "/api/v1/jobs/999999", "/api/v1/runs/r-nope"

	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/v1/jobs?page=0", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/jobs?page=abc", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/jobs?pageSize=201", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/jobs?pageSize=0", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/runs?page=-1", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/runs?jobId=abc", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/jobs/abc", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/jobs/0", nil, http.StatusBadRequest},
		{http.MethodGet, missing, nil, http.StatusNotFound},
		{http.MethodPut, missing, map[string]any{}, http.StatusNotFound},
		{http.MethodDelete, missing, nil, http.StatusNotFound},
		{http.MethodPut, missing + "/enabled", map[string]bool{"enabled": true}, http.StatusNotFound},
		{http.MethodPost, missing + "/run", nil, http.StatusNotFound},
		{http.MethodPost, missing + "/revert", nil, http.StatusNotFound},
		{http.MethodGet, missingRun, nil, http.StatusNotFound},
		{http.MethodGet, missingRun + "/logs?after=-1", nil, http.StatusBadRequest},
		{http.MethodGet, missingRun + "/logs?limit=5001", nil, http.StatusBadRequest},
		{http.MethodGet, missingRun + "/logs?limit=0", nil, http.StatusBadRequest},
		{http.MethodPost, missingRun + "/kill", nil, http.StatusNotFound},
		{http.MethodPost, "/api/v1/jobs", map[string]string{"app": "orders"}, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/jobs", map[string]string{"app": "orders", "name": "cleanup"}, http.StatusConflict},
		{http.MethodPut, job, "not an object", http.StatusBadRequest},
		{http.MethodPost, run, "not an object", http.StatusBadRequest},
		{http.MethodPost, run, map[string]any{"param": 5}, http.StatusBadRequest},
		{http.MethodPut, enabled, nil, http.StatusBadRequest},
		{http.MethodPut, enabled, map[string]any{"enabled": "yes"}, http.StatusBadRequest},
	} {
		if status, resp := call(t, r, tc.method, tc.path, token, tc.body); status != tc.want {
			t.Errorf("%s %s: 得到 %d，应为 %d: %v", tc.method, tc.path, status, tc.want, resp)
		}
	}
	// 执行器接口不识别用户的访问令牌，管理接口不识别执行器令牌。
	if status, _ := call(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", token, map[string]string{"status": "success"}); status != http.StatusUnauthorized {
		t.Fatalf("用户的访问令牌不可用于调用执行器接口: %d", status)
	}
	if status, _ := callExec(t, r, http.MethodGet, "/api/v1/jobs", testToken, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("执行器令牌不可用作访问令牌: %d", status)
	}
	if status, _ := asExecutor(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", map[string]any{"result": "x"}); status != http.StatusBadRequest {
		t.Fatalf("上报结果未提供状态应返回 400: %d", status)
	}
	if status, _ := asExecutor(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", map[string]string{"status": "success"}); status != http.StatusNotFound {
		t.Fatalf("向不存在的执行上报结果应返回 404: %d", status)
	}
}

func TestBodyLimit(t *testing.T) {
	_, r := newTestAPI(t)
	token := login(t, r)

	// 控制台接口的请求体上限为 1 MB：未超限时多余字段会被忽略，超过上限后整个请求都无法读取。
	huge := map[string]any{"app": "orders", "name": "big", "junk": strings.Repeat("x", 1<<20+16)}
	if status, _ := call(t, r, http.MethodPost, "/api/v1/jobs", token, huge); status != http.StatusBadRequest {
		t.Fatalf("控制台接口的请求体超过 1 MB 应返回 400: %d", status)
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/jobs?app=orders", token, nil); status != http.StatusOK || data(t, body)["total"] != float64(0) {
		t.Fatalf("被拒绝的请求不应创建任务: %d %v", status, body)
	}

	// 执行器日志上报接口的上限为 16 MB：一批一兆多的日志可以接受。
	id, _ := createJob(t, r, token, "orders", "big", nil)
	status, body := call(t, r, http.MethodPost, "/api/v1/jobs/"+id+"/run", token, nil)
	if status != http.StatusOK {
		t.Fatalf("手动执行: %d %v", status, body)
	}
	lines := make([]map[string]string, 300)
	for i := range lines {
		lines[i] = map[string]string{"message": strings.Repeat("y", 4096)}
	}
	status, body = asExecutor(t, r, http.MethodPost, executorPath+"/runs/"+str(data(t, body), "id")+"/logs", map[string]any{"lines": lines})
	if status != http.StatusOK || data(t, body)["accepted"] != float64(300) {
		t.Fatalf("执行器上报日志: %d %v", status, body)
	}
}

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

// asExecutor 发执行器接入接口的请求，带上正确的接入令牌。
func asExecutor(t *testing.T, r http.Handler, method, path string, body any) (int, map[string]any) {
	t.Helper()
	return callExec(t, r, method, path, testToken, "", body)
}

// data 取出响应体里的 data 对象。
func data(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	d, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("响应里没有 data 对象: %v", body)
	}
	return d
}

// objects 把响应体里的 data 数组看成一个个对象。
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

// pageItems 取出分页列表（data.items）里的条目。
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

// createJob 在页面上登记一个任务，要求成功，返回它的 id。
func createJob(t *testing.T, r http.Handler, token, app, name string, extra map[string]any) (string, map[string]any) {
	t.Helper()
	body := map[string]any{"app": app, "name": name}
	for k, v := range extra {
		body[k] = v
	}
	status, resp := call(t, r, http.MethodPost, "/api/v1/jobs", token, body)
	if status != http.StatusOK {
		t.Fatalf("登记任务 %s/%s: %d %v", app, name, status, resp)
	}
	d := data(t, resp)
	if str(d, "id") == "" {
		t.Fatalf("登记任务没有返回 id: %v", resp)
	}
	return str(d, "id"), d
}

func TestExecutorHeartbeat(t *testing.T) {
	_, r := newTestAPI(t)
	path := executorPath + "/heartbeat"
	beat := heartbeat("orders", "10.0.0.5:8081")

	if status, _ := call(t, r, http.MethodPost, path, login(t, r), beat); status != http.StatusUnauthorized {
		t.Fatalf("管理员的登录令牌不能当接入令牌用: %d", status)
	}

	status, body := asExecutor(t, r, http.MethodPost, path, beat)
	if status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}
	if d := data(t, body); d["heartbeatSec"] != float64(30) || d["serverTime"] == nil {
		t.Fatalf("心跳应返回建议的心跳间隔和服务器时间: %v", body)
	}

	if status, _ = asExecutor(t, r, http.MethodPost, path, heartbeat("bad app!", "10.0.0.5:8081")); status != http.StatusBadRequest {
		t.Fatalf("应用名不合法应回 400: %d", status)
	}
	if status, _ = asExecutor(t, r, http.MethodPost, path, map[string]any{"app": "orders", "address": "10.0.0.5:8081"}); status != http.StatusOK {
		t.Fatalf("没带任务清单的心跳也应成功: %d", status)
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

	// 自动建档关着：上报上来的任务只在清单里，库里还没有它。
	status, body := call(t, r, http.MethodGet, "/api/v1/reported?app=orders", token, nil)
	if status != http.StatusOK {
		t.Fatalf("上报清单: %d %v", status, body)
	}
	list := objects(t, body)
	if len(list) != 1 || str(list[0], "name") != "cleanup" || list[0]["registered"] != false || str(list[0], "cron") != "0 3 * * *" {
		t.Fatalf("上报清单应有一条未建档的 cleanup: %v", body)
	}
	if from, _ := list[0]["from"].([]any); len(from) != 1 || from[0] != address {
		t.Fatalf("上报清单应写明是哪个实例上报的: %v", body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/reported", token, nil); status != http.StatusBadRequest {
		t.Fatalf("查上报清单要指定 app: %d %v", status, body)
	}

	if status, body = call(t, r, http.MethodGet, "/api/v1/jobs?app=orders", token, nil); status != http.StatusOK || data(t, body)["total"] != float64(0) {
		t.Fatalf("没开自动建档时任务列表应是空的: %d %v", status, body)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/instances?app=orders", token, nil)
	insts := objects(t, body)
	if status != http.StatusOK || len(insts) != 1 || insts[0]["live"] != true || insts[0]["jobs"] != float64(1) || str(insts[0], "address") != address {
		t.Fatalf("应看到一个在线的实例: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/instances?app=nobody", token, nil); status != http.StatusOK || len(objects(t, body)) != 0 {
		t.Fatalf("别的应用不应出现在实例列表里: %d %v", status, body)
	}

	apps := func() map[string]any {
		status, body := call(t, r, http.MethodGet, "/api/v1/apps", token, nil)
		if status != http.StatusOK {
			t.Fatalf("应用一览: %d %v", status, body)
		}
		return objects(t, body)[0]
	}
	if a := apps(); str(a, "app") != "orders" || a["instances"] != float64(1) || a["jobs"] != float64(0) || a["reported"] != float64(1) || a["registered"] != float64(0) {
		t.Fatalf("应用一览: %v", a)
	}

	// 在页面上登记上报过的任务：沿用代码里的设置。
	id, job := createJob(t, r, token, "orders", "cleanup", nil)
	if job["fromCode"] != true || str(job, "title") != "清理过期文件" || str(job, "cron") != "0 3 * * *" || job["timeoutSec"] != float64(300) {
		t.Fatalf("登记上报过的任务应沿用代码里的设置: %v", job)
	}
	if changed, _ := job["changed"].([]any); len(changed) != 0 {
		t.Fatalf("没改过设置时 changed 应是空的: %v", job)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/reported?app=orders", token, nil)
	if list = objects(t, body); status != http.StatusOK || len(list) != 1 || list[0]["registered"] != true || str(list[0], "jobId") != id {
		t.Fatalf("登记之后上报清单应标明已建档: %d %v", status, body)
	}
	if a := apps(); a["jobs"] != float64(1) || a["registered"] != float64(1) {
		t.Fatalf("登记之后应用一览应跟上: %v", a)
	}

	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]string{"app": "orders", "name": "cleanup"}); status != http.StatusConflict {
		t.Fatalf("重复登记应回 409: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]any{"app": "orders", "name": "cleanup2", "cron": "not a cron"}); status != http.StatusBadRequest {
		t.Fatalf("定时表达式不合法应回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, "/api/v1/jobs", token, map[string]string{"app": "orders", "name": "bad name!"}); status != http.StatusBadRequest {
		t.Fatalf("任务名不合法应回 400: %d %v", status, body)
	}
}

func TestJobLifecycle(t *testing.T) {
	_, r := newTestAPI(t)
	if status, _ := call(t, r, http.MethodGet, "/api/v1/jobs", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("没登录应回 401: %d", status)
	}
	token := login(t, r)
	id, job := createJob(t, r, token, "billing", "sync", map[string]any{
		"title": "同步", "cron": "*/5 * * * *", "timeoutSec": 60, "param": "full", "retryCount": 2,
	})
	path := "/api/v1/jobs/" + id

	if job["fromCode"] != false || job["enabled"] != true || job["nextTrigger"] == nil {
		t.Fatalf("新登记的任务: %v", job)
	}
	changed := map[string]bool{}
	for _, c := range job["changed"].([]any) {
		changed[c.(string)] = true
	}
	if !changed["cron"] || !changed["timeoutSec"] || !changed["param"] || !changed["retryCount"] || changed["description"] {
		t.Fatalf("页面上给了的设置都算改过的: %v", job["changed"])
	}

	// 改设置：给了的项被改，没给的不动。
	status, body := call(t, r, http.MethodPut, path, token, map[string]any{"timeoutSec": 120, "description": "每天同步"})
	job = data(t, body)
	if status != http.StatusOK || job["timeoutSec"] != float64(120) || str(job, "description") != "每天同步" || job["param"] != "full" {
		t.Fatalf("改设置: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"blockStrategy": "nope"}); status != http.StatusBadRequest {
		t.Fatalf("阻塞策略不合法应回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"cron": "x"}); status != http.StatusBadRequest {
		t.Fatalf("定时表达式不合法应回 400: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, path, token, nil); status != http.StatusOK || data(t, body)["timeoutSec"] != float64(120) {
		t.Fatalf("被拒绝的修改不应生效: %d %v", status, body)
	}

	// 页面上登记的任务没有代码里的设置可以恢复。
	if status, body = call(t, r, http.MethodPost, path+"/revert", token, nil); status != http.StatusBadRequest {
		t.Fatalf("页面上登记的任务恢复设置应回 400: %d %v", status, body)
	}

	// 停用后不能执行。
	if status, body = call(t, r, http.MethodPut, path+"/enabled", token, map[string]bool{"enabled": false}); status != http.StatusOK || data(t, body)["enabled"] != false || data(t, body)["nextTrigger"] != nil {
		t.Fatalf("停用: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, path+"/run", token, nil); status != http.StatusBadRequest {
		t.Fatalf("停用的任务不能执行: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path+"/enabled", token, map[string]bool{"enabled": true}); status != http.StatusOK || data(t, body)["enabled"] != true || data(t, body)["nextTrigger"] == nil {
		t.Fatalf("启用: %d %v", status, body)
	}

	// 立即执行：先登记下来，等调度主实例发出去。
	status, body = call(t, r, http.MethodPost, path+"/run", token, nil)
	run1 := data(t, body)
	if status != http.StatusOK || str(run1, "status") != "queued" || str(run1, "trigger") != "manual" || str(run1, "operator") != "admin" || str(run1, "jobId") != id || run1["param"] != "full" {
		t.Fatalf("立即执行: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, path+"/run", token, map[string]string{"param": "once"})
	run2 := data(t, body)
	if status != http.StatusOK || run2["param"] != "once" {
		t.Fatalf("只对这一次执行生效的参数: %d %v", status, body)
	}

	status, body = call(t, r, http.MethodGet, "/api/v1/runs?jobId="+id, token, nil)
	if status != http.StatusOK || data(t, body)["total"] != float64(2) || len(pageItems(t, body)) != 2 {
		t.Fatalf("执行记录: %d %v", status, body)
	}

	// 日志：执行器推上来，页面分批取。
	run1Path := "/api/v1/runs/" + str(run1, "id")
	run1Exec := executorPath + "/runs/" + str(run1, "id")
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/logs", map[string]any{"lines": []map[string]string{{"message": "第一步"}, {"level": "WARN", "message": "第二步"}}}); status != http.StatusOK || data(t, body)["accepted"] != float64(2) {
		t.Fatalf("推日志: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodGet, run1Path+"/logs", token, nil)
	logs := data(t, body)
	if status != http.StatusOK || len(logs["items"].([]any)) != 2 || logs["next"] != float64(0) {
		t.Fatalf("取日志: %d %v", status, body)
	}
	first := logs["items"].([]any)[0].(map[string]any)
	if first["level"] != "info" || first["message"] != "第一步" || first["at"] == nil {
		t.Fatalf("没写级别的日志按 info 存: %v", first)
	}
	// 一批取满时 next 是这一批最后一行的行号，提示可能还有；取完了 next 是 0。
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
			t.Fatalf("取日志 %s: %d %v", step.query, status, body)
		}
	}
	if status, body = call(t, r, http.MethodGet, run1Path+"/logs?after=1&limit=1", token, nil); status != http.StatusOK || len(data(t, body)["items"].([]any)) != 1 || str(data(t, body)["items"].([]any)[0].(map[string]any), "message") != "第二步" {
		t.Fatalf("从上一次的行号接着取: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, "/api/v1/runs/r-nope/logs", token, nil); status != http.StatusNotFound {
		t.Fatalf("不存在的执行没有日志: %d %v", status, body)
	}

	// 报结果。
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "running"}); status != http.StatusBadRequest {
		t.Fatalf("结果只能是成功或失败: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "failed", "error": "boom", "logs": "x"}); status != http.StatusBadRequest {
		t.Fatalf("请求体不合法应回 400: %d %v", status, body)
	}
	status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]any{"status": "failed", "error": "boom", "logs": []map[string]string{{"message": "出错前"}}})
	if status != http.StatusOK || data(t, body)["applied"] != true || str(data(t, body), "status") != "failed" {
		t.Fatalf("报失败: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run1Path, token, nil); status != http.StatusOK || data(t, body)["status"] != "failed" || str(data(t, body), "error") != "boom" || data(t, body)["logLines"] != float64(3) {
		t.Fatalf("失败的结果: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run1Path+"/logs", token, nil); status != http.StatusOK || len(data(t, body)["items"].([]any)) != 3 {
		t.Fatalf("和结果一起报上来的日志也要存下: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, run1Exec+"/report", map[string]string{"status": "success", "result": "late"}); status != http.StatusOK || data(t, body)["applied"] != false || str(data(t, body), "status") != "failed" {
		t.Fatalf("已经结束的执行再报结果不采纳: %d %v", status, body)
	}
	if status, body = asExecutor(t, r, http.MethodPost, "/api/v1/runs/r-nope/report", map[string]string{"status": "success"}); status != http.StatusNotFound {
		t.Fatalf("给不存在的执行报结果应回 404: %d %v", status, body)
	}

	// 失败后按任务的重试设置登记下一次重试。
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?jobId="+id+"&status=queued", token, nil)
	queued := pageItems(t, body)
	if status != http.StatusOK || len(queued) != 2 {
		t.Fatalf("失败后应多出一次排队的重试: %d %v", status, body)
	}
	var retry map[string]any
	for _, item := range queued {
		if str(item, "trigger") == "retry" {
			retry = item
		}
	}
	if retry == nil || retry["attempt"] != float64(1) || str(retry, "retryOf") != str(run1, "id") || retry["param"] != "full" {
		t.Fatalf("重试的那一次: %v", retry)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?app=billing&jobName=sync&status=failed", token, nil)
	if status != http.StatusOK || data(t, body)["total"] != float64(1) {
		t.Fatalf("按应用、任务、状态筛选: %d %v", status, body)
	}

	// 终止。
	run2Path := "/api/v1/runs/" + str(run2, "id")
	if status, body = call(t, r, http.MethodPost, run1Path+"/kill", token, map[string]string{"reason": "已经结束了"}); status != http.StatusOK || data(t, body)["status"] != "failed" {
		t.Fatalf("已经结束的执行终止后原样返回: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, run2Path+"/kill", token, map[string]string{"reason": "不需要了"})
	if status != http.StatusOK || data(t, body)["status"] != "killed" || !strings.Contains(str(data(t, body), "error"), "管理员 admin 终止：不需要了") {
		t.Fatalf("终止排队中的执行: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPost, run2Path+"/kill", token, nil); status != http.StatusOK || data(t, body)["status"] != "killed" {
		t.Fatalf("再终止一次还是原样返回: %d %v", status, body)
	}

	// 删除：排着队的执行作废，执行记录留着。
	if status, body = call(t, r, http.MethodPost, path+"/run", token, nil); status != http.StatusOK {
		t.Fatalf("立即执行: %d %v", status, body)
	}
	run3 := "/api/v1/runs/" + str(data(t, body), "id")
	if status, body = call(t, r, http.MethodDelete, path, token, nil); status != http.StatusOK {
		t.Fatalf("删除任务: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, path, token, nil); status != http.StatusNotFound {
		t.Fatalf("删掉的任务应回 404: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodPut, path, token, map[string]any{"timeoutSec": 5}); status != http.StatusNotFound {
		t.Fatalf("改不存在的任务应回 404: %d %v", status, body)
	}
	if status, body = call(t, r, http.MethodGet, run3, token, nil); status != http.StatusOK || data(t, body)["status"] != "skipped" {
		t.Fatalf("任务删了，排着队的执行作废: %d %v", status, body)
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
	// 执行器接口不认管理员的登录令牌，管理接口不认执行器的接入令牌。
	if status, _ := call(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", token, map[string]string{"status": "success"}); status != http.StatusUnauthorized {
		t.Fatalf("管理员的登录令牌不能调执行器接口: %d", status)
	}
	if status, _ := callExec(t, r, http.MethodGet, "/api/v1/jobs", testToken, "", nil); status != http.StatusUnauthorized {
		t.Fatalf("接入令牌不能当登录令牌用: %d", status)
	}
	if status, _ := asExecutor(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", map[string]any{"result": "x"}); status != http.StatusBadRequest {
		t.Fatalf("报结果没给状态应回 400: %d", status)
	}
	if status, _ := asExecutor(t, r, http.MethodPost, executorPath+"/runs/r-nope/report", map[string]string{"status": "success"}); status != http.StatusNotFound {
		t.Fatalf("给不存在的执行报结果应回 404: %d", status)
	}
}

func TestBodyLimit(t *testing.T) {
	_, r := newTestAPI(t)
	token := login(t, r)

	// 控制台接口的请求体最多 1 MB：多出来的字段本来会被忽略，超了整个请求都读不进来。
	huge := map[string]any{"app": "orders", "name": "big", "junk": strings.Repeat("x", 1<<20+16)}
	if status, _ := call(t, r, http.MethodPost, "/api/v1/jobs", token, huge); status != http.StatusBadRequest {
		t.Fatalf("控制台接口的请求体超过 1 MB 应回 400: %d", status)
	}
	if status, body := call(t, r, http.MethodGet, "/api/v1/jobs?app=orders", token, nil); status != http.StatusOK || data(t, body)["total"] != float64(0) {
		t.Fatalf("被拒的请求不应留下任务: %d %v", status, body)
	}

	// 执行器推日志的接口放宽到 16 MB：一批一兆多的日志照收。
	id, _ := createJob(t, r, token, "orders", "big", nil)
	status, body := call(t, r, http.MethodPost, "/api/v1/jobs/"+id+"/run", token, nil)
	if status != http.StatusOK {
		t.Fatalf("立即执行: %d %v", status, body)
	}
	lines := make([]map[string]string, 300)
	for i := range lines {
		lines[i] = map[string]string{"message": strings.Repeat("y", 4096)}
	}
	status, body = asExecutor(t, r, http.MethodPost, executorPath+"/runs/"+str(data(t, body), "id")+"/logs", map[string]any{"lines": lines})
	if status != http.StatusOK || data(t, body)["accepted"] != float64(300) {
		t.Fatalf("执行器推日志: %d %v", status, body)
	}
}

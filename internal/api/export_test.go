package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// getRaw 发送携带管理员访问令牌的 GET 请求，返回状态码、响应头和未解析的响应体。
func getRaw(r http.Handler, path, token string) (int, http.Header, []byte) {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Header(), w.Body.Bytes()
}

// newRun 手动执行一次任务（任务尚未注册时先创建），返回执行编号。
func newRun(t *testing.T, r http.Handler, token, app, name string) string {
	t.Helper()
	id := ""
	if status, body := call(t, r, http.MethodGet, "/api/v1/jobs?app="+app+"&keyword="+name, token, nil); status == http.StatusOK {
		if items := pageItems(t, body); len(items) == 1 && str(items[0], "name") == name {
			id = str(items[0], "id")
		}
	}
	if id == "" {
		id, _ = createJob(t, r, token, app, name, nil)
	}
	status, body := call(t, r, http.MethodPost, "/api/v1/jobs/"+id+"/run", token, nil)
	if status != http.StatusOK || str(data(t, body), "id") == "" {
		t.Fatalf("手动执行 %s/%s: %d %v", app, name, status, body)
	}
	return str(data(t, body), "id")
}

// finishRun 以执行器身份为一次执行上报一批日志，然后上报结果。
func finishRun(t *testing.T, r http.Handler, runID, status, result, errMsg string, lines ...map[string]string) {
	t.Helper()
	if len(lines) > 0 {
		if code, body := asExecutor(t, r, http.MethodPost, executorPath+"/runs/"+runID+"/logs", map[string]any{"lines": lines}); code != http.StatusOK {
			t.Fatalf("上报日志: %d %v", code, body)
		}
	}
	report := map[string]any{"status": status, "result": result, "error": errMsg}
	if code, body := asExecutor(t, r, http.MethodPost, executorPath+"/runs/"+runID+"/report", report); code != http.StatusOK {
		t.Fatalf("上报结果: %d %v", code, body)
	}
}

// unzip 将导出的 zip 解析为「文件名 → 内容」映射。
func unzip(t *testing.T, body []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("导出内容不是 zip: %v", err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

// one 返回 files 中名称以 prefix 开头、suffix 结尾的唯一文件；不存在或不唯一均视为错误。
func one(t *testing.T, files map[string]string, prefix, suffix string) string {
	t.Helper()
	var got []string
	for name := range files {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			got = append(got, name)
		}
	}
	if len(got) != 1 {
		t.Fatalf("导出的 zip 里应有且只有一个 %s…%s: %v", prefix, suffix, files)
	}
	return files[got[0]]
}

func manifest(t *testing.T, files map[string]string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(files["manifest.json"]), &m); err != nil {
		t.Fatalf("manifest.json 解析失败: %v", err)
	}
	return m
}

func TestDownloadRunLog(t *testing.T) {
	_, r := newTestAPI(t)
	beat := heartbeat("orders", "10.0.0.5:8081", map[string]any{"name": "cleanup", "cron": "0 3 * * *"})
	beat["settings"] = map[string]any{"timezone": "Asia/Shanghai"} // 下载的日志按应用时区输出
	if status, body := asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", beat); status != http.StatusOK {
		t.Fatalf("心跳: %d %v", status, body)
	}
	token := login(t, r)
	runID := newRun(t, r, token, "orders", "cleanup")
	finishRun(t, r, runID, "success", "已删除 5 个文件", "",
		map[string]string{"at": "2026-12-28T01:00:00Z", "message": "开始清理"},
		map[string]string{"at": "2026-12-28T01:00:02Z", "level": "WARN", "message": "有 2 个文件正被占用"})

	status, header, body := getRaw(r, "/api/v1/runs/"+runID+"/log.txt", token)
	if status != http.StatusOK {
		t.Fatalf("下载日志: %d %s", status, body)
	}
	if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cd := header.Get("Content-Disposition"); !strings.Contains(cd, `attachment; filename="orders-cleanup-`) || !strings.Contains(cd, `.log"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", header.Get("Cache-Control"))
	}
	text := string(body)
	for _, want := range []string{
		"# 执行 " + runID, "# 任务 orders / cleanup", "# 触发 手动执行，第 1 次尝试", "# 状态 成功",
		"2026-12-28 09:00:00.000 INFO", "开始清理",
		"2026-12-28 09:00:02.000 WARN", "有 2 个文件正被占用",
		"\n# 结果\n已删除 5 个文件\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("下载的日志中应包含 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "# 错误") {
		t.Errorf("成功的执行不应包含「错误」段:\n%s", text)
	}

	// 失败且没有日志的执行：注明没有日志，并包含错误
	failed := newRun(t, r, token, "orders", "cleanup")
	finishRun(t, r, failed, "failed", "", "磁盘已满")
	if status, _, body = getRaw(r, "/api/v1/runs/"+failed+"/log.txt", token); status != http.StatusOK {
		t.Fatalf("下载失败执行的日志: %d", status)
	} else if text = string(body); !strings.Contains(text, "# 没有日志") || !strings.Contains(text, "# 状态 失败") || !strings.Contains(text, "\n# 错误\n磁盘已满\n") {
		t.Errorf("失败执行的日志不正确:\n%s", text)
	}

	if status, _, _ = getRaw(r, "/api/v1/runs/"+runID+"/log.txt", ""); status != http.StatusUnauthorized {
		t.Errorf("未携带访问令牌应返回 401: %d", status)
	}
	if status, _, _ = getRaw(r, "/api/v1/runs/r-nope/log.txt", token); status != http.StatusNotFound {
		t.Errorf("执行不存在应返回 404: %d", status)
	}
}

func TestExportLogs(t *testing.T) {
	_, r := newTestAPI(t)
	asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", heartbeat("orders", "10.0.0.5:8081"))
	asExecutor(t, r, http.MethodPost, executorPath+"/heartbeat", heartbeat("billing", "10.0.0.6:8081"))
	token := login(t, r)
	settle := newRun(t, r, token, "orders", "settle")
	finishRun(t, r, settle, "success", "ok", "", map[string]string{"message": "对账完成"})
	cleanup := newRun(t, r, token, "orders", "cleanup")
	finishRun(t, r, cleanup, "failed", "", "磁盘已满")
	invoice := newRun(t, r, token, "billing", "invoice")
	finishRun(t, r, invoice, "success", "已开具发票 3 张", "", map[string]string{"message": "开始开票"})

	export := func(query string) (int, http.Header, map[string]string) {
		t.Helper()
		status, header, body := getRaw(r, "/api/v1/logs/export"+query, token)
		if status != http.StatusOK {
			t.Fatalf("导出 %s: %d %s", query, status, body)
		}
		if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "application/zip") {
			t.Errorf("Content-Type = %q", ct)
		}
		return status, header, unzip(t, body)
	}

	_, header, files := export("")
	if cd := header.Get("Content-Disposition"); !strings.Contains(cd, `attachment; filename="job-center-logs-`) || !strings.Contains(cd, `.zip"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if m := manifest(t, files); m["runs"] != float64(3) || m["logLines"] != float64(2) || m["exportedAt"] == "" {
		t.Errorf("manifest 不正确: %v", m)
	}
	if len(files) != 4 {
		t.Fatalf("应包含 manifest.json 和三次执行的日志: %v", files)
	}
	if text := one(t, files, "orders/settle/", "-"+settle+".log"); !strings.Contains(text, " INFO  对账完成\n") || !strings.Contains(text, "\n# 结果\nok\n") {
		t.Errorf("settle 的日志不正确:\n%s", text)
	}
	if text := one(t, files, "orders/cleanup/", "-"+cleanup+".log"); !strings.Contains(text, "# 状态 失败") || !strings.Contains(text, "\n# 错误\n磁盘已满\n") {
		t.Errorf("cleanup 的日志不正确:\n%s", text)
	}
	one(t, files, "billing/invoice/", "-"+invoice+".log")

	// 按应用、状态、时间范围筛选
	if _, _, files = export("?app=orders"); len(files) != 3 || manifest(t, files)["runs"] != float64(2) {
		t.Errorf("按应用导出应只包含 orders 的两次执行: %v", files)
	}
	if _, _, files = export("?app=orders&status=failed"); len(files) != 2 || manifest(t, files)["runs"] != float64(1) {
		t.Errorf("按应用和状态导出应只包含失败的那一次执行: %v", files)
	}
	one(t, files, "orders/cleanup/", "-"+cleanup+".log")
	if _, _, files = export("?from=2100-01-01T00%3A00%3A00Z"); len(files) != 1 || manifest(t, files)["runs"] != float64(0) {
		t.Errorf("只导出将来的执行时结果应为空，仅保留 manifest: %v", files)
	}
	if _, _, files = export("?to=2000-01-01T00%3A00%3A00Z"); len(files) != 1 {
		t.Errorf("to 在过去时结果应为空: %v", files)
	}
	if _, _, files = export("?from=2000-01-01T00%3A00%3A00Z&to=2100-01-01T00%3A00%3A00Z"); len(files) != 4 {
		t.Errorf("包含当前时间的范围应导出全部: %v", files)
	}

	for query, want := range map[string]int{
		"?from=soon":           http.StatusBadRequest,
		"?to=2026-13-01T00:00": http.StatusBadRequest,
		"?jobId=abc":           http.StatusBadRequest,
	} {
		if status, _, _ := getRaw(r, "/api/v1/logs/export"+query, token); status != want {
			t.Errorf("导出 %s 应返回 %d: %d", query, want, status)
		}
	}
	if status, _, _ := getRaw(r, "/api/v1/logs/export", ""); status != http.StatusUnauthorized {
		t.Errorf("未携带访问令牌应返回 401: %d", status)
	}
}

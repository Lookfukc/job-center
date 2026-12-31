package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// setRunTimes 直接在数据库中修改一次执行的触发、开始、结束时刻。
func setRunTimes(t *testing.T, a *API, runID string, triggered, started, finished time.Time) {
	t.Helper()
	cols := map[string]any{"triggered": model.FromTime(triggered), "started": model.FromTime(started)}
	if !finished.IsZero() {
		cols["finished"] = model.FromTime(finished)
	}
	if err := a.db.WithContext(context.Background()).Model(&model.JobRun{}).Where("id = ?", runID).Updates(cols).Error; err != nil {
		t.Fatalf("修改执行 %s 的时刻: %v", runID, err)
	}
}

// statNum 读取统计结果中的一个整数。
func statNum(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("%s 不是数字: %v", key, m[key])
	}
	return int64(v)
}

// statMap 读取统计结果中的一个对象（状态 → 次数）。
func statMap(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("%s 不是对象: %v", key, m[key])
	}
	return v
}

// statHour 返回 hours 中 at 等于 want 的那一项。
func statHour(t *testing.T, hours []any, want string) map[string]any {
	t.Helper()
	for _, h := range hours {
		if m, ok := h.(map[string]any); ok && m["at"] == want {
			return m
		}
	}
	t.Fatalf("hours 中没有从 %s 开始的项: %v", want, hours)
	return nil
}

func TestRunStats(t *testing.T) {
	a, r := newTestAPI(t)
	token := login(t, r)

	// 东八区 2026-12-29 当天：00:30 有一次尚未结束；09:05 失败（耗时 10 秒）、09:40 成功（4 秒）；
	// 另一个任务 09:30 成功（1 秒）。前一天 22:00 的那次不在当天范围内。
	zone := time.FixedZone("cst", 8*3600)
	local := func(day, hour, min int) time.Time {
		return time.Date(2026, 12, day, hour, min, 0, 0, zone)
	}
	// status 为空表示尚未开始的执行：不上报结果，也没有开始时刻
	run := func(app, name, status string, at time.Time, took time.Duration) {
		t.Helper()
		id := newRun(t, r, token, app, name)
		if status != "" {
			finishRun(t, r, id, status, "done", "")
		}
		started, finished := at, time.Time{}
		if took > 0 {
			finished = at.Add(took)
		}
		if status == "" {
			started = time.Time{}
		}
		setRunTimes(t, a, id, at, started, finished)
	}
	run("orders", "cleanup", "success", local(28, 22, 0), 2*time.Second)
	run("orders", "cleanup", "", local(29, 0, 30), 0)
	run("orders", "cleanup", "failed", local(29, 9, 5), 10*time.Second)
	run("orders", "cleanup", "success", local(29, 9, 40), 4*time.Second)
	run("billing", "invoice", "success", local(29, 9, 30), time.Second)

	q := url.QueryEscape
	day := local(29, 0, 0).Format(time.RFC3339)
	next := local(30, 0, 0).Format(time.RFC3339)
	path := "/api/v1/stats/runs?from=" + q(day) + "&to=" + q(next) + "&tzOffset=480"
	status, body := call(t, r, http.MethodGet, path, token, nil)
	if status != http.StatusOK {
		t.Fatalf("统计: %d %v", status, body)
	}
	d := data(t, body)
	if statNum(t, d, "total") != 4 || statNum(t, d, "timed") != 3 || statNum(t, d, "avgMs") != 5000 || statNum(t, d, "maxMs") != 10000 {
		t.Errorf("总次数和耗时不正确: %v", d)
	}
	by := statMap(t, d, "byStatus")
	if len(by) != 3 || statNum(t, by, "success") != 2 || statNum(t, by, "failed") != 1 || statNum(t, by, "queued") != 1 {
		t.Errorf("各状态的次数不正确: %v", by)
	}

	// 小时按东八区划分：当地 0 点和 9 点各一项
	hours, _ := d["hours"].([]any)
	if len(hours) != 2 {
		t.Fatalf("应有 2 个小时项: %v", d["hours"])
	}
	if h := statMap(t, statHour(t, hours, "2026-12-28T16:00:00Z"), "byStatus"); statNum(t, h, "queued") != 1 || len(h) != 1 {
		t.Errorf("当地 0 点的项不正确: %v", h)
	}
	if h := statMap(t, statHour(t, hours, "2026-12-29T01:00:00Z"), "byStatus"); statNum(t, h, "success") != 2 || statNum(t, h, "failed") != 1 || len(h) != 2 {
		t.Errorf("当地 9 点的项不正确: %v", h)
	}

	// 每个任务一项，次数多的在前
	jobs, _ := d["jobs"].([]any)
	if len(jobs) != 2 {
		t.Fatalf("应有 2 个任务: %v", d["jobs"])
	}
	j, _ := jobs[0].(map[string]any)
	if j["name"] != "cleanup" || statNum(t, j, "total") != 3 || statNum(t, j, "success") != 1 || statNum(t, j, "failed") != 1 ||
		statNum(t, j, "running") != 1 || statNum(t, j, "avgMs") != 7000 || statNum(t, j, "maxMs") != 10000 {
		t.Errorf("cleanup 项不正确: %v", j)
	}
	j, _ = jobs[1].(map[string]any)
	if j["app"] != "billing" || j["name"] != "invoice" || statNum(t, j, "total") != 1 || statNum(t, j, "avgMs") != 1000 {
		t.Errorf("invoice 项不正确: %v", j)
	}

	// 未提供 tzOffset 时按 UTC 划分小时（东八区为整点偏移，此时各项起点相同）；未提供 to 时统计到现在
	status, body = call(t, r, http.MethodGet, "/api/v1/stats/runs?from="+q(local(28, 21, 0).Format(time.RFC3339)), token, nil)
	if status != http.StatusOK || statNum(t, data(t, body), "total") != 5 {
		t.Errorf("未提供 to 时应统计到现在，共 5 次: %d %v", status, body)
	}

	// 执行记录列表接口同样支持 from、to
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?from="+q(day)+"&to="+q(next)+"&pageSize=1", token, nil)
	if status != http.StatusOK || statNum(t, data(t, body), "total") != 4 {
		t.Errorf("按时间范围筛选执行记录: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/runs?from="+q(local(28, 21, 0).Format(time.RFC3339))+"&pageSize=1", token, nil)
	if status != http.StatusOK || statNum(t, data(t, body), "total") != 5 {
		t.Errorf("仅提供 from: %d %v", status, body)
	}
	if status, _ = call(t, r, http.MethodGet, "/api/v1/runs?from=2026-12-29", token, nil); status != http.StatusBadRequest {
		t.Errorf("from 格式错误应返回 400: %d", status)
	}

	for name, p := range map[string]string{
		"缺少 from":      "/api/v1/stats/runs",
		"from 不早于 to":  "/api/v1/stats/runs?from=" + q(next) + "&to=" + q(day),
		"时间范围过长":       "/api/v1/stats/runs?from=" + q("2025-01-01T00:00:00Z") + "&to=" + q(next),
		"from 格式错误":    "/api/v1/stats/runs?from=2026-12-29",
		"tzOffset 不合法": "/api/v1/stats/runs?from=" + q(day) + "&tzOffset=9999",
	} {
		if status, body = call(t, r, http.MethodGet, p, token, nil); status != http.StatusBadRequest {
			t.Errorf("%s 应返回 400: %d %v", name, status, body)
		}
	}
	if status, _, _ = getRaw(r, "/api/v1/stats/runs?from="+q(day), ""); status != http.StatusUnauthorized {
		t.Errorf("未携带访问令牌应返回 401: %d", status)
	}
}

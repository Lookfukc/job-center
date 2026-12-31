package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/metrics"
)

// /metrics 无需登录；处理过的请求应计入统计。
func TestMetricsWithoutLogin(t *testing.T) {
	a, _ := newTestAPI(t)
	a.Metrics = metrics.New("test-version")
	a.Metrics.Attach(a.db, nil, 0) // 连接测试库：依赖数据库的指标也应能输出
	r := a.Router()

	get := func(path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res
	}

	res := get("/metrics")
	if res.Code != http.StatusOK {
		t.Fatalf("/metrics: %d %s", res.Code, res.Body)
	}
	if got := res.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("Content-Type 为 %q", got)
	}
	body := res.Body.String()
	for _, want := range []string{`job_center_build_info{version="test-version"`, "job_center_db_up 1", "job_center_db_connections{"} {
		if !strings.Contains(body, want) {
			t.Errorf("输出中缺少 %s\n%s", want, body)
		}
	}

	// 未登录的请求计为 4xx；/metrics 自身不计入
	if res := get("/api/v1/jobs"); res.Code != http.StatusUnauthorized {
		t.Fatalf("未登录访问任务列表: %d", res.Code)
	}
	body = get("/metrics").Body.String()
	if !strings.Contains(body, `job_center_http_requests_total{route="/api/v1/jobs",status="4xx"} 1`) {
		t.Errorf("未登录的请求未计入统计\n%s", body)
	}
	if strings.Contains(body, `route="/metrics"`) {
		t.Errorf("/metrics 自身不应计入统计\n%s", body)
	}
}

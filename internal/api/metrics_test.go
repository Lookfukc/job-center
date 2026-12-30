package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/metrics"
)

// /metrics 不用登录；处理过的请求要数进去。
func TestMetricsWithoutLogin(t *testing.T) {
	a, _ := newTestAPI(t)
	a.Metrics = metrics.New("test-version")
	a.Metrics.Attach(a.db, nil, 0) // 接上测试库：随库走的数字也要给得出来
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
		t.Errorf("Content-Type 是 %q", got)
	}
	body := res.Body.String()
	for _, want := range []string{`job_center_build_info{version="test-version"`, "job_center_db_up 1", "job_center_db_connections{"} {
		if !strings.Contains(body, want) {
			t.Errorf("输出里没有 %s\n%s", want, body)
		}
	}

	// 一个没登录的请求：数成 4xx；/metrics 自己不数
	if res := get("/api/v1/jobs"); res.Code != http.StatusUnauthorized {
		t.Fatalf("没登录访问任务列表: %d", res.Code)
	}
	body = get("/metrics").Body.String()
	if !strings.Contains(body, `job_center_http_requests_total{route="/api/v1/jobs",status="4xx"} 1`) {
		t.Errorf("没登录的请求没有数进去\n%s", body)
	}
	if strings.Contains(body, `route="/metrics"`) {
		t.Errorf("/metrics 自己不该数进去\n%s", body)
	}
}

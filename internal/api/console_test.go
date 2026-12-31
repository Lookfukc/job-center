package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Lookfukc/job-center/internal/console"
)

// 控制台静态文件：首页和前端路由均返回 index.html，状态码为 200（不是 404 附带 index.html）；
// 接口下不存在的路径仍返回 JSON 格式的 404；带哈希的静态文件由浏览器长期缓存。
// 未构建控制台（dist 中仅有占位文件）时，只验证「控制台未构建」分支。
func TestConsolePages(t *testing.T) {
	_, r := newTestAPI(t)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !console.Ready() {
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "控制台未构建") {
			t.Fatalf("控制台未构建时首页应说明原因：状态码 %d，响应 %q", rec.Code, rec.Body.String())
		}
		return
	}

	index := rec.Body.String()
	for _, path := range []string{"/", "/login", "/runs/abc", "/jobs?app=demo", "/index.html", "/login/"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s：状态码 %d，应为 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s：Content-Type 是 %q，应为 text/html", path, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s：Cache-Control 是 %q，应为 no-cache（发布新版本后应立即可见）", path, cc)
		}
		if rec.Body.String() != index {
			t.Errorf("GET %s：未返回 index.html", path)
		}
	}
	if !strings.Contains(index, `<div id="root">`) {
		t.Errorf("index.html 中缺少挂载点 <div id=\"root\">")
	}

	// HEAD 只返回响应头，不返回内容
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /：状态码 %d、正文 %d 字节，应为 200 且无正文", rec.Code, rec.Body.Len())
	}

	// 控制台路径只接受 GET 和 HEAD
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("x")))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /login：状态码 %d，应为 405", rec.Code)
	}

	// 接口下不存在的路径不能由控制台路由处理
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nothing", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("GET /api/v1/nothing：状态码 %d、Content-Type %q，应为 JSON 格式的 404", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 构建产物的脚本文件名带哈希：由浏览器长期缓存
	m := regexp.MustCompile(`assets/[A-Za-z0-9._-]+\.js`).FindString(index)
	if m == "" {
		t.Fatalf("index.html 中找不到脚本文件")
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+m, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /%s：状态码 %d，应为 200", m, rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("GET /%s：Cache-Control 是 %q，应包含 immutable", m, cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("GET /%s：Content-Type 是 %q，应为 javascript", m, ct)
	}
	if n, err := io.Copy(io.Discard, rec.Body); err != nil || n == 0 {
		t.Errorf("GET /%s：正文 %d 字节、错误 %v，应为非空", m, n, err)
	}
}

// 接口路径中的斜杠必须准确：多余斜杠不做重定向，直接返回 404。
// 重定向后的请求可能不再携带访问令牌，调用方会收到难以理解的「登录已失效」。
func TestAPIDoesNotRedirectOnTrailingSlash(t *testing.T) {
	_, r := newTestAPI(t)

	for _, path := range []string{"/api/v1/", "/api/v1/runs/", "/api/v1/jobs/1/", "/api/v1/auth/profile/"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Location") != "" {
			t.Errorf("GET %s：状态码 %d、Location %q，应为 404 且不重定向", path, rec.Code, rec.Header().Get("Location"))
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("GET %s：Content-Type %q，应为 JSON", path, rec.Header().Get("Content-Type"))
		}
	}
}

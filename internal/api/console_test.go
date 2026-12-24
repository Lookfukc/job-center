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

// 控制台页面：首页和页面路由都回 index.html，状态码要是 200（不是 404 带一份页面）；
// 接口下不存在的路径还是 JSON 的 404；带哈希的静态文件让浏览器长期缓存。
// 没有构建过页面（dist 里只有占位文件）时，只验证「页面没有构建进来」这条分支。
func TestConsolePages(t *testing.T) {
	_, r := newTestAPI(t)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !console.Ready() {
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "没有构建进来") {
			t.Fatalf("没有构建页面时首页应说明情况：状态码 %d，响应 %q", rec.Code, rec.Body.String())
		}
		return
	}

	index := rec.Body.String()
	for _, path := range []string{"/", "/login", "/runs/abc", "/jobs?app=demo", "/index.html", "/login/"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s：状态码 %d，要 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s：Content-Type 是 %q，要 text/html", path, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s：Cache-Control 是 %q，要 no-cache（发了新版要立刻能看到）", path, cc)
		}
		if rec.Body.String() != index {
			t.Errorf("GET %s：没有回 index.html", path)
		}
	}
	if !strings.Contains(index, `<div id="root">`) {
		t.Errorf("index.html 里没有挂载点 <div id=\"root\">")
	}

	// HEAD 只回头，不回内容
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /：状态码 %d、正文 %d 字节，要 200 且没有正文", rec.Code, rec.Body.Len())
	}

	// 页面路径只接受 GET 和 HEAD
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("x")))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /login：状态码 %d，要 405", rec.Code)
	}

	// 接口下不存在的路径不能被页面接管
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nothing", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("GET /api/v1/nothing：状态码 %d、Content-Type %q，要 JSON 的 404", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 构建出来的脚本带哈希文件名：让浏览器长期缓存
	m := regexp.MustCompile(`assets/[A-Za-z0-9._-]+\.js`).FindString(index)
	if m == "" {
		t.Fatalf("index.html 里找不到脚本文件")
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+m, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /%s：状态码 %d，要 200", m, rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("GET /%s：Cache-Control 是 %q，要带 immutable", m, cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("GET /%s：Content-Type 是 %q，要 javascript", m, ct)
	}
	if n, err := io.Copy(io.Discard, rec.Body); err != nil || n == 0 {
		t.Errorf("GET /%s：正文 %d 字节、出错 %v，要非空", m, n, err)
	}
}

// 接口路径的斜杠要写对：多了斜杠不做重定向，直接 404。
// 重定向过去的请求可能不再带登录令牌，调用方看到的是莫名其妙的「登录已失效」。
func TestAPIDoesNotRedirectOnTrailingSlash(t *testing.T) {
	_, r := newTestAPI(t)

	for _, path := range []string{"/api/v1/", "/api/v1/runs/", "/api/v1/jobs/1/", "/api/v1/auth/profile/"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Location") != "" {
			t.Errorf("GET %s：状态码 %d、Location %q，要 404 且不重定向", path, rec.Code, rec.Header().Get("Location"))
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
			t.Errorf("GET %s：Content-Type %q，要 JSON", path, rec.Header().Get("Content-Type"))
		}
	}
}

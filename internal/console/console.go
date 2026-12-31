// Package console 提供控制台页面：由 web/ 目录构建的静态文件，已嵌入二进制。
package console

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// dist 是控制台页面的构建产物（在 web/ 目录执行 npm run build，产物复制到此处的 dist/）。
// 仓库中仅存放一个占位文件：未构建时 Ready() 返回 false，二进制仅提供接口。
//
//go:embed all:dist
var dist embed.FS

// files 返回去除 dist/ 前缀后的页面文件系统。
func files() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return embed.FS{} // 不会执行到这里：dist 目录已嵌入二进制
	}
	return sub
}

// Ready 返回控制台页面是否已构建并嵌入二进制。
func Ready() bool {
	_, err := fs.Stat(files(), "index.html")
	return err == nil
}

// Handler 返回控制台页面的处理器；页面未构建时返回 nil。
//
// 存在的文件按文件返回：文件名带哈希的 assets/ 允许浏览器长期缓存，其余文件不缓存。
// 不存在的路径均返回首页 index.html，由前端路由处理。
func Handler() http.Handler {
	f := files()
	index, err := fs.ReadFile(f, "index.html")
	if err != nil {
		return nil
	}
	static := http.FileServer(http.FS(f))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "." && name != "index.html" {
			if info, err := fs.Stat(f, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				static.ServeHTTP(w, r)
				return
			}
		}
		// 首页及前端路由路径：均返回 index.html，禁止浏览器缓存，新版本发布后立即生效。
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}

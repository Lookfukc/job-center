// Package console 提供控制台页面：web/ 目录里构建出来的静态文件，已经编进二进制。
package console

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// dist 是控制台页面的构建产物（在 web/ 目录里执行 npm run build，产物复制到这里的 dist/）。
// 仓库里只放一个占位文件：没有构建过时 Ready() 返回 false，二进制只提供接口。
//
//go:embed all:dist
var dist embed.FS

// files 是去掉 dist/ 这一层之后的页面文件。
func files() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return embed.FS{} // 走不到：dist 目录是编进二进制的
	}
	return sub
}

// Ready 说明控制台页面有没有构建进二进制。
func Ready() bool {
	_, err := fs.Stat(files(), "index.html")
	return err == nil
}

// Handler 返回控制台页面的处理器；页面没有构建进来时返回 nil。
//
// 确实存在的文件按文件返回：文件名带哈希的 assets/ 让浏览器长期缓存，其余的不缓存。
// 找不到的路径都回首页 index.html，由页面里的路由接管。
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
		// 首页和页面路由里的各个路径：都回 index.html，不让浏览器缓存它，发了新版立刻能看到。
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}

package api

import (
	"time"

	"github.com/gin-gonic/gin"
)

// countRequests 将已处理的请求计入指标：按路由模板和状态码类别统计。/metrics 自身不计入。
func (a *API) countRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		path := c.FullPath()
		switch path {
		case "":
			path = "(unmatched)" // 无匹配路由：通常为控制台静态文件或错误的路径
		case "/metrics":
			return
		}
		a.Metrics.Request(path, statusClass(c.Writer.Status()), time.Since(started))
	}
}

// statusClass 将状态码归类为 1xx 到 5xx。
func statusClass(code int) string {
	switch {
	case code < 200:
		return "1xx"
	case code < 300:
		return "2xx"
	case code < 400:
		return "3xx"
	case code < 500:
		return "4xx"
	default:
		return "5xx"
	}
}

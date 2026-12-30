package api

import (
	"time"

	"github.com/gin-gonic/gin"
)

// countRequests 把处理完的请求数进指标：按路由模板和状态码类别。/metrics 自己不数。
func (a *API) countRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		path := c.FullPath()
		switch path {
		case "":
			path = "(unmatched)" // 没有对应的路由：多半是控制台的静态文件，或者敲错了地址
		case "/metrics":
			return
		}
		a.Metrics.Request(path, statusClass(c.Writer.Status()), time.Since(started))
	}
}

// statusClass 把状态码归成一类：2xx、4xx、5xx。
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

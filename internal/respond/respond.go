// Package respond 定义接口统一的响应体。
//
// 成功：{ "code": 200, "msg": "ok", "data": ... }，HTTP 状态码也是 200。
// 失败：{ "code": <HTTP 状态码>, "msg": <说明> }，HTTP 状态码和 code 是同一个数。
package respond

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
)

// Body 是接口统一的响应体。
type Body struct {
	Code    int    `json:"code"`
	Msg     string `json:"msg"`
	Data    any    `json:"data"`
	Details any    `json:"details,omitempty"`
}

// OK 以 200 返回数据。
func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Body{Code: http.StatusOK, Msg: "ok", Data: data})
}

// Fail 按 err 对应的状态码返回失败：业务错误带它自己的说明，其它错误只回「服务内部错误」，细节记进日志。
// log 可以为空。
func Fail(c *gin.Context, log *slog.Logger, err error) {
	status, msg := apperr.HTTP(err)
	switch {
	case status >= 500:
		if log != nil {
			log.Error("接口处理出错", "method", c.Request.Method, "path", c.Request.URL.Path, "err", err)
		}
		c.Header("Retry-After", "5")
	case status == http.StatusUnauthorized:
		c.Header("WWW-Authenticate", `Bearer realm="job-center"`)
	}
	c.JSON(status, Body{Code: status, Msg: msg})
}

// Bind 读 JSON 请求体；读不了的直接回 400 并返回 false。
func Bind(c *gin.Context, v any) bool {
	if err := c.ShouldBindJSON(v); err != nil {
		c.JSON(http.StatusBadRequest, Body{Code: http.StatusBadRequest, Msg: "请求内容不合法: " + err.Error()})
		return false
	}
	return true
}

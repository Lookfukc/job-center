// Package apperr 定义带 HTTP 状态码的业务错误：处理函数直接返回该错误，响应中携带对应的状态码和说明。
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Error 是可返回给控制台的业务错误，携带对应的 HTTP 状态码。
type Error struct {
	Status int    // HTTP 状态码
	Msg    string // 返回给控制台的说明
}

func (e *Error) Error() string { return e.Msg }

// New 按状态码和说明创建错误。
func New(status int, format string, args ...any) *Error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, args...)}
}

// BadRequest 表示请求内容无效（400）。
func BadRequest(format string, args ...any) *Error {
	return New(http.StatusBadRequest, format, args...)
}

// Unauthorized 表示未登录或登录已失效（401）。
func Unauthorized(format string, args ...any) *Error {
	return New(http.StatusUnauthorized, format, args...)
}

// Forbidden 表示已登录但无权限（403）。
func Forbidden(format string, args ...any) *Error { return New(http.StatusForbidden, format, args...) }

// NotFound 表示资源不存在（404）。
func NotFound(format string, args ...any) *Error { return New(http.StatusNotFound, format, args...) }

// Conflict 表示与当前状态冲突（409）。
func Conflict(format string, args ...any) *Error { return New(http.StatusConflict, format, args...) }

// HTTP 返回 err 对应的状态码和返回给控制台的说明。非 *Error 的错误按 500 处理，说明不对外暴露：
// 数据库错误的细节只写入日志。
func HTTP(err error) (status int, msg string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Msg
	}
	return http.StatusInternalServerError, "服务内部错误"
}

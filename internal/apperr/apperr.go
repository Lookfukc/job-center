// Package apperr 定义带 HTTP 状态码的业务错误：处理函数把它原样返回，响应里就是对应的状态码和说明。
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Error 是可以给页面看的错误：知道对应的 HTTP 状态码。
type Error struct {
	Status int    // HTTP 状态码
	Msg    string // 给页面看的说明
}

func (e *Error) Error() string { return e.Msg }

// New 建一个错误。
func New(status int, format string, args ...any) *Error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, args...)}
}

// BadRequest 是请求内容有错的错误（400）。
func BadRequest(format string, args ...any) *Error {
	return New(http.StatusBadRequest, format, args...)
}

// Unauthorized 是没有登录或者登录已失效（401）。
func Unauthorized(format string, args ...any) *Error {
	return New(http.StatusUnauthorized, format, args...)
}

// Forbidden 是登录了但没有权限（403）。
func Forbidden(format string, args ...any) *Error { return New(http.StatusForbidden, format, args...) }

// NotFound 是要找的东西不存在（404）。
func NotFound(format string, args ...any) *Error { return New(http.StatusNotFound, format, args...) }

// Conflict 是和当前状态冲突（409）。
func Conflict(format string, args ...any) *Error { return New(http.StatusConflict, format, args...) }

// HTTP 返回 err 对应的状态码和给页面看的说明。不是 *Error 的错误按 500 算，说明不外露：
// 数据库出错的细节只进日志。
func HTTP(err error) (status int, msg string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Msg
	}
	return http.StatusInternalServerError, "服务内部错误"
}

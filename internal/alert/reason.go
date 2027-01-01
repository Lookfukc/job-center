package alert

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strings"
)

// Reason 把发送失败的错误写成给人看的原因。告警记录的「原因」、报表的「最近错误」和控制台的「发送测试」都用它。
//
// 只留结论和对方给的提示。连接、登录的原始报错是协议细节，SMTP 的还带着服务器地址，所以换成一句话的说法；
// 原始报错由调用方写进日志。
func Reason(err error) string {
	if err == nil {
		return ""
	}
	var se *sendError
	if errors.As(err, &se) {
		if hint := hint(se.err); hint != "" {
			return se.reason + "：" + hint
		}
		return se.reason
	}
	// 其余错误（没填收件人、对方返回的错误码、HTTP 状态码）本身就是写给人看的
	return err.Error()
}

// hint 从连接、登录的原始报错里挑出对人有用的那一句：服务器回了什么（如「535 Login fail」）、连接为什么没建立起来。
// 挑不出来时返回空串，这时只留结论。
func hint(err error) string {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return clip(strings.TrimSpace(fmt.Sprintf("%d %s", reply.Code, reply.Msg)), 200)
	}
	msg := err.Error()
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return "域名解析失败"
	case errors.Is(err, context.DeadlineExceeded) || has(msg, "i/o timeout", "timed out"):
		return "连接或等待应答超时"
	case has(msg, "connection refused", "ECONNREFUSED", "actively refused"):
		return "对方拒绝连接（地址或端口不对，或者服务没有启动）"
	case has(msg, "connection reset"):
		return "连接被对方重置"
	case has(msg, "no route to host", "network is unreachable", "No connection could be made"):
		return "网络不通（地址不可达）"
	case strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:"):
		return "加密连接失败：" + clip(msg, 300)
	}
	return ""
}

func has(msg string, marks ...string) bool {
	for _, mark := range marks {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

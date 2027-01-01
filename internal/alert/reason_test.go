package alert

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"time"
)

func refused() error {
	_, err := net.DialTimeout("tcp", "127.0.0.1:1", time.Second)
	return err
}

// 记录里只写给人看的原因：结论，加上对人有用的那一句（服务器的应答、连接为什么失败），不带原始报错。
func TestReasonKeepsTheConclusionNotTheRawError(t *testing.T) {
	raw := refused()
	if raw == nil {
		t.Fatal("1 号端口应当拒绝连接")
	}
	if strings.Contains(raw.Error(), "127.0.0.1:1") == false {
		t.Fatalf("原始报错里应带着服务器地址，实际 %q", raw)
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"服务器拒绝了登录", &sendError{"登录失败（账号、密码或授权码不正确）", &textproto.Error{Code: 535, Msg: "Login fail, please enter your authorization code"}}, "登录失败（账号、密码或授权码不正确）：535 Login fail, please enter your authorization code"},
		{"连接被拒绝", &sendError{"连接 SMTP 服务器失败", raw}, "连接 SMTP 服务器失败：对方拒绝连接（地址或端口不对，或者服务没有启动）"},
		{"超时", &sendError{"无法连接", &url.Error{Op: "Post", URL: "https://oapi.dingtalk.com/robot/send?access_token=secret", Err: context.DeadlineExceeded}}, "无法连接：连接或等待应答超时"},
		{"域名解析失败", &sendError{"无法连接", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "qyapi.weixin.qq.corp"}}}, "无法连接：域名解析失败"},
		{"被重置", &sendError{"无法连接", errors.New("read tcp 10.0.0.1:443->10.0.0.2:5000: read: connection reset by peer")}, "无法连接：连接被对方重置"},
		{"证书不对", &sendError{"TLS 升级失败", x509.UnknownAuthorityError{}}, "TLS 升级失败：加密连接失败：x509: certificate signed by unknown authority"},
		{"挑不出提示时只留结论", &sendError{"发送邮件失败", errors.New("short write")}, "发送邮件失败"},
		{"本来就是写给人看的", errors.New("企业微信返回错误码（errcode 93000）：invalid webhook url"), "企业微信返回错误码（errcode 93000）：invalid webhook url"},
	}
	for _, c := range cases {
		got := Reason(c.err)
		if got != c.want {
			t.Errorf("%s: 得到 %q，应为 %q", c.name, got, c.want)
		}
		lower := strings.ToLower(got)
		for _, leak := range []string{"127.0.0.1", "access_token", "dial tcp", "connectex"} {
			if strings.Contains(lower, leak) {
				t.Errorf("%s: 原因里不该带原始报错 %q：%q", c.name, leak, got)
			}
		}
	}
}

// 发往 Webhook 的请求连接不上时，错误里不能带着 Webhook 地址（里面有 key），但日志用的原始报错不受影响。
func TestWebhookErrorHidesTheAddress(t *testing.T) {
	var st Settings
	st.WeCom.Enabled, st.WeCom.Webhook = true, "http://127.0.0.1:1/robot/send?key=secret-key"
	err := st.Send(context.Background(), toServer("http://127.0.0.1:1"), ChannelWeCom, Message{Title: "t", Text: "t", At: time.Now()})
	if err == nil || !strings.Contains(err.Error(), "无法连接") {
		t.Fatalf("无法连接时应返回错误: %v", err)
	}
	if got := Reason(err); got != "无法连接：对方拒绝连接（地址或端口不对，或者服务没有启动）" {
		t.Errorf("得到 %q", got)
	}
	st.WeCom.Webhook = "://bad"
	if err := st.Send(context.Background(), toServer("http://127.0.0.1:1"), ChannelWeCom, Message{Title: "t", Text: "t", At: time.Now()}); err == nil || Reason(err) != "请求地址不正确" {
		t.Errorf("地址不正确时应只说结论，实际 %v / %q", err, Reason(err))
	}
}

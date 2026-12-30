package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	apiWeComHook  = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"
	apiFeishuHook = "https://open.feishu.cn/open-apis/bot/v2/hook/abc"
)

// mailBox 存假 SMTP 服务器收到的最后一封信。
type mailBox struct {
	mu   sync.Mutex
	body string
}

func (b *mailBox) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.body
}

// fakeSMTP 是最小的 SMTP 服务器：什么命令都答应，把收到的信放进 box。
func fakeSMTP(t *testing.T) (host string, port int, box *mailBox) {
	t.Helper()
	box = &mailBox{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				c := textproto.NewConn(conn)
				defer c.Close()
				_ = c.PrintfLine("220 test")
				for {
					line, err := c.ReadLine()
					if err != nil {
						return
					}
					verb := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(verb, "AUTH"):
						_ = c.PrintfLine("235 ok")
					case strings.HasPrefix(verb, "DATA"):
						_ = c.PrintfLine("354 go")
						body, err := c.Reader.ReadDotBytes()
						if err != nil {
							return
						}
						box.mu.Lock()
						box.body = string(body)
						box.mu.Unlock()
						_ = c.PrintfLine("250 ok")
					case strings.HasPrefix(verb, "QUIT"):
						_ = c.PrintfLine("221 bye")
						return
					default: // EHLO、HELO、MAIL、RCPT
						_ = c.PrintfLine("250 ok")
					}
				}
			}(conn)
		}
	}()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(portText)
	return host, port, box
}

// mailText 是一封信里的正文（解码之后的文字）。
func mailText(t *testing.T, raw string) string {
	t.Helper()
	_, body, _ := strings.Cut(raw, "\n\n")
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
	if err != nil {
		t.Fatalf("信的正文解不开: %v\n%s", err, raw)
	}
	return string(dec)
}

// subjectOf 是一封信的主题（解码之后的文字）。
func subjectOf(t *testing.T, raw string) string {
	t.Helper()
	for _, line := range strings.Split(raw, "\n") {
		if value, ok := strings.CutPrefix(line, "Subject: "); ok {
			decoded, err := (&mime.WordDecoder{}).DecodeHeader(value)
			if err != nil {
				t.Fatalf("主题解不开: %v\n%s", err, raw)
			}
			return decoded
		}
	}
	t.Fatalf("信里没有主题:\n%s", raw)
	return ""
}

// 告警的接口：读出来的密钥和密码是打码的、留空保存就是不改、测试消息按页面上的设置发、告警记录列得出来。
func TestAlertAPI(t *testing.T) {
	a, r := newTestAPI(t)
	token := login(t, r)

	if code, _ := call(t, r, http.MethodGet, "/api/v1/alerts/settings", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("没登录不应能读告警设置: %d", code)
	}
	// 还没保存过：是默认值
	code, body := call(t, r, http.MethodGet, "/api/v1/alerts/settings", token, nil)
	st := data(t, body)
	if code != http.StatusOK || st["failStreak"] != float64(1) || st["silenceMinutes"] != float64(30) {
		t.Fatalf("默认的告警设置不对: %d %v", code, body)
	}

	mailHost, mailPort, box := fakeSMTP(t)
	in := map[string]any{
		"enabled": true, "failStreak": 1, "executorOffline": false, "silenceMinutes": 60,
		"wecom":    map[string]any{"enabled": false, "webhook": apiWeComHook},
		"feishu":   map[string]any{"enabled": false, "webhook": apiFeishuHook, "secret": "f-key"},
		"dingtalk": map[string]any{"enabled": false},
		"email": map[string]any{
			"enabled": true, "host": mailHost, "port": mailPort, "encryption": "none",
			"user": "jc@example.com", "password": "mail-pass", "from": "jc@example.com", "recipients": []string{"a@example.com", "b@example.com"},
		},
	}
	clone := func() map[string]any {
		raw, _ := json.Marshal(in)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	}

	code, body = call(t, r, http.MethodPut, "/api/v1/alerts/settings", token, in)
	st = data(t, body)
	if code != http.StatusOK || st["failStreak"] != float64(1) {
		t.Fatalf("保存告警设置: %d %v", code, body)
	}
	feishu, _ := st["feishu"].(map[string]any)
	email, _ := st["email"].(map[string]any)
	if feishu["secret"] != "" || feishu["secretSet"] != true || email["password"] != "" || email["passwordSet"] != true {
		t.Fatalf("读回来的密钥和密码应当是打码的: %v", st)
	}

	// 不合法的设置不收：400，说明原因
	for _, c := range []struct {
		name   string
		mutate func(m map[string]any)
		want   string
	}{
		{"静默时间太长", func(m map[string]any) { m["silenceMinutes"] = 20000 }, "silenceMinutes"},
		{"飞书的地址不对", func(m map[string]any) {
			m["feishu"].(map[string]any)["enabled"] = true
			m["feishu"].(map[string]any)["webhook"] = "https://example.com/hook"
		}, "Webhook 地址不对"},
		{"邮件开了没填服务器", func(m map[string]any) { m["email"].(map[string]any)["host"] = "" }, "SMTP 服务器没填"},
		{"收件人地址不对", func(m map[string]any) { m["email"].(map[string]any)["recipients"] = []string{"not-an-address"} }, "收件人"},
	} {
		bad := clone()
		c.mutate(bad)
		if code, body := call(t, r, http.MethodPut, "/api/v1/alerts/settings", token, bad); code != http.StatusBadRequest || !strings.Contains(str(body, "msg"), c.want) {
			t.Errorf("%s: 应当 400 并说明原因: %d %v", c.name, code, body)
		}
	}

	// 密钥和密码留空再存一次：库里那个还在
	code, body = call(t, r, http.MethodPut, "/api/v1/alerts/settings", token, clone())
	feishu, _ = data(t, body)["feishu"].(map[string]any)
	if code != http.StatusOK || feishu["secretSet"] != true {
		t.Fatalf("留空保存应当沿用原来的密钥: %d %v", code, body)
	}

	// 测试消息：按页面上的设置发，不用先保存。邮件发到假服务器上
	code, body = call(t, r, http.MethodPost, "/api/v1/alerts/test", token, map[string]any{"settings": in, "channel": "email"})
	if code != http.StatusOK || !strings.Contains(box.text(), "To: a@example.com") || !strings.HasPrefix(mailText(t, box.text()), "收到这一条") {
		t.Fatalf("发测试消息: %d %v\n收到的信:\n%s", code, body, box.text())
	}
	if code, body := call(t, r, http.MethodPost, "/api/v1/alerts/test", token, map[string]any{"settings": in, "channel": "sms"}); code != http.StatusBadRequest {
		t.Fatalf("没有的渠道应当 400: %d %v", code, body)
	}
	wrong := clone()
	wrong["wecom"].(map[string]any)["webhook"] = "https://example.com/x"
	if code, body := call(t, r, http.MethodPost, "/api/v1/alerts/test", token, map[string]any{"settings": wrong, "channel": "wecom"}); code != http.StatusBadRequest ||
		!strings.Contains(str(body, "msg"), "Webhook 地址不对") {
		t.Fatalf("机器人地址不对时不该发: %d %v", code, body)
	}

	// 执行失败会进告警：开了「第一次失败就通知」，邮件是启用的，所以发出去
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.alerts.Run(ctx)
	t.Cleanup(a.alerts.Stop)
	runID := newRun(t, r, token, "demo", "calc")
	finishRun(t, r, runID, "failed", "", "boom")
	var rows []map[string]any
	for i := 0; i < 300 && len(rows) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
		_, body = call(t, r, http.MethodGet, "/api/v1/alerts/events?status=sent", token, nil)
		rows = pageItems(t, body)
	}
	if len(rows) != 1 || str(rows[0], "title") != "任务失败：calc" || str(rows[0], "kind") != "fail" {
		t.Fatalf("任务失败应当记一条告警并发出去: %v", rows)
	}
	if text := mailText(t, box.text()); subjectOf(t, box.text()) != "【调度中心告警】任务失败：calc" || !strings.Contains(text, "任务：calc") ||
		!strings.Contains(text, "连续失败：1 次") || !strings.Contains(text, "错误：boom") {
		t.Fatalf("告警邮件的内容不对: 主题 %q\n%s", subjectOf(t, box.text()), text)
	}
	// 按类型、按出事时间筛
	inAnHour := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	for q, want := range map[string]float64{
		"kind=fail":                  1,
		"kind=recover":               0,
		"kind=fail&from=" + inAnHour: 0, // 一小时以后才出事的：没有
		"kind=fail&to=" + inAnHour:   1, // 到一小时以前为止出的事：有
	} {
		_, body = call(t, r, http.MethodGet, "/api/v1/alerts/events?"+q, token, nil)
		if total, _ := data(t, body)["total"].(float64); total != want {
			t.Errorf("按 %s 筛应当有 %v 条，实际 %v", q, want, total)
		}
	}
	for q, want := range map[string]string{"kind=whatever": "kind 只能是", "from=yesterday": "from 要写成"} {
		if code, body := call(t, r, http.MethodGet, "/api/v1/alerts/events?"+q, token, nil); code != http.StatusBadRequest || !strings.Contains(str(body, "msg"), want) {
			t.Errorf("%s 不合法应当 400: %d %v", q, code, body)
		}
	}
	if code, _ := call(t, r, http.MethodGet, "/api/v1/alerts/events?status=whatever", token, nil); code != http.StatusBadRequest {
		t.Fatalf("status 不合法应当 400: %d", code)
	}
	if code, _ := call(t, r, http.MethodGet, "/api/v1/alerts/events", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("没登录不应能看告警记录: %d", code)
	}
}

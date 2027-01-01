package alert

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

// newService 创建使用临时数据库的告警服务。返回的第三个值是当前时间，测试中修改该值可推进时间。
func newService(t *testing.T) (*Service, *gorm.DB, *time.Time) {
	t.Helper()
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "alert.db"))}
	db, err := store.Open(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	svc := New(db, slog.New(slog.NewTextHandler(io.Discard, nil)), apps.New(db), 90*time.Second)
	svc.SetClock(func() time.Time { return now })
	return svc, db, &now
}

// roundTripperFunc 将函数适配为 HTTP 传输层。
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// toServer 返回 HTTP 客户端：无论请求的地址为何，均发送至 base 指定的测试服务器。
// 设置中的 Webhook 地址须为平台地址，此处将请求转发至模拟机器人。
func toServer(base string) *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		u.Scheme, u.Host = "http", strings.TrimPrefix(base, "http://")
		sent := req.Clone(req.Context())
		sent.URL, sent.Host = &u, ""
		return http.DefaultTransport.RoundTrip(sent)
	})}
}

type botHit struct {
	query url.Values
	body  map[string]any
}

// fakeBot 是模拟的机器人接口：记录收到的请求，始终返回同一应答。
type fakeBot struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reply string
	hits  []botHit
}

func newFakeBot(t *testing.T, reply string) *fakeBot {
	t.Helper()
	b := &fakeBot{reply: reply}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		b.mu.Lock()
		b.hits = append(b.hits, botHit{query: r.URL.Query(), body: body})
		reply := b.reply
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *fakeBot) setReply(reply string) {
	b.mu.Lock()
	b.reply = reply
	b.mu.Unlock()
}

// take 取出目前已收到的全部请求，并清空记录。
func (b *fakeBot) take() []botHit {
	b.mu.Lock()
	defer b.mu.Unlock()
	hits := b.hits
	b.hits = nil
	return hits
}

func hmacBase64(key, msg string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(msg))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

const (
	wecomHook    = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc"
	dingtalkHook = "https://oapi.dingtalk.com/robot/send?access_token=abc"
	feishuHook   = "https://open.feishu.cn/open-apis/bot/v2/hook/abc"
)

// str 按路径从解码后的 JSON 中读取字符串，数组层级以序号为路径。
func str(cur any, path ...string) string {
	for _, p := range path {
		switch c := cur.(type) {
		case map[string]any:
			cur = c[p]
		case []any:
			i, _ := strconv.Atoi(p)
			if i < 0 || i >= len(c) {
				return ""
			}
			cur = c[i]
		default:
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

// TestSendToBots 验证三个机器人的消息格式，以及飞书、钉钉的签名。
func TestSendToBots(t *testing.T) {
	svc, _, _ := newService(t)
	ctx := context.Background()
	wecom := newFakeBot(t, `{"errcode":0,"errmsg":"ok"}`)
	ding := newFakeBot(t, `{"errcode":0,"errmsg":"ok"}`)
	fei := newFakeBot(t, `{"code":0,"msg":"success"}`)
	st, err := svc.Save(ctx, Settings{
		Enabled:  true,
		WeCom:    Bot{Enabled: true, Webhook: wecomHook},
		DingTalk: Bot{Enabled: true, Webhook: dingtalkHook, Secret: "s3cret"},
		Feishu:   Bot{Enabled: true, Webhook: feishuHook, Secret: "f-key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	bots := map[string]*fakeBot{ChannelWeCom: wecom, ChannelDingTalk: ding, ChannelFeishu: fei}

	msg := Message{Title: "任务失败：calc", Text: "应用：demo\n任务：calc", At: time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)}
	for ch, bot := range bots {
		if err := st.Send(ctx, toServer(bot.srv.URL), ch, msg); err != nil {
			t.Fatalf("%s 发送失败: %v", ch, err)
		}
		hits := bot.take()
		if len(hits) != 1 {
			t.Fatalf("%s 应收到 1 条请求，实际 %d 条", ch, len(hits))
		}
		body := hits[0].body
		footer := "job-center · " + time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC).In(time.Local).Format("2006-01-02 15:04:05")
		switch ch {
		case ChannelWeCom:
			if body["msgtype"] != "markdown" || !strings.HasPrefix(str(body, "markdown", "content"), "## 🚨 任务失败：calc\n\n应用：demo\n任务：calc\n\n> "+footer) {
				t.Errorf("企业微信消息不正确: %v", body)
			}
		case ChannelDingTalk:
			if body["msgtype"] != "markdown" || str(body, "markdown", "title") != "🚨 任务失败：calc" || !strings.Contains(str(body, "markdown", "text"), footer) {
				t.Errorf("钉钉消息不正确: %v", body)
			}
			ts, sign := hits[0].query.Get("timestamp"), hits[0].query.Get("sign")
			if ts == "" || sign != hmacBase64("s3cret", ts+"\n"+"s3cret") {
				t.Errorf("钉钉签名不正确: timestamp=%s sign=%s", ts, sign)
			}
		case ChannelFeishu:
			if body["msg_type"] != "interactive" || str(body, "card", "header", "title", "content") != "🚨 任务失败：calc" ||
				str(body, "card", "header", "template") != "red" || str(body, "card", "elements", "0", "text", "content") != msg.Text {
				t.Errorf("飞书卡片不正确: %v", body)
			}
			if ts, _ := body["timestamp"].(string); ts == "" || body["sign"] != hmacBase64(ts+"\n"+"f-key", "") {
				t.Errorf("飞书签名不正确: timestamp=%v sign=%v", body["timestamp"], body["sign"])
			}
		}
	}
	// 恢复类通知的卡片为绿色
	ok := msg
	ok.Title, ok.OK = "任务恢复：calc", true
	if err := st.Send(ctx, toServer(fei.srv.URL), ChannelFeishu, ok); err != nil {
		t.Fatal(err)
	}
	if hit := fei.take(); len(hit) != 1 || str(hit[0].body, "card", "header", "template") != "green" ||
		str(hit[0].body, "card", "header", "title", "content") != "✅ 任务恢复：calc" {
		t.Errorf("恢复通知应为绿色卡片: %v", hit)
	}
	// 未设置密钥时不附带签名
	st.Feishu.Secret = ""
	if err := st.Send(ctx, toServer(fei.srv.URL), ChannelFeishu, msg); err != nil {
		t.Fatal(err)
	}
	if hit := fei.take(); len(hit) != 1 || hit[0].body["sign"] != nil {
		t.Errorf("未设置密钥时不应附带签名: %v", hit)
	}
}

// 机器人返回错误码或非 200 状态码均视为发送失败，错误中包含原因。
func TestBotErrors(t *testing.T) {
	ctx := context.Background()
	st := Settings{WeCom: Bot{Enabled: true, Webhook: wecomHook}, DingTalk: Bot{Enabled: true, Webhook: dingtalkHook}, Feishu: Bot{Enabled: true, Webhook: feishuHook}}
	msg := Message{Title: "t", At: time.Now()}

	bad := newFakeBot(t, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	err := st.Send(ctx, toServer(bad.srv.URL), ChannelWeCom, msg)
	if err == nil || !strings.Contains(err.Error(), "errcode 93000") || !strings.Contains(err.Error(), "invalid webhook url") {
		t.Errorf("企业微信返回错误码时应返回错误: %v", err)
	}
	bad.setReply(`{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`)
	if err := st.Send(ctx, toServer(bad.srv.URL), ChannelFeishu, msg); err == nil || !strings.Contains(err.Error(), "sign match fail") {
		t.Errorf("飞书返回错误码时应返回错误: %v", err)
	}
	bad.setReply(`<html>502 Bad Gateway</html>`)
	if err := st.Send(ctx, toServer(bad.srv.URL), ChannelDingTalk, msg); err == nil || !strings.Contains(err.Error(), "不是合法的 JSON") {
		t.Errorf("响应内容不是 JSON 时应返回错误: %v", err)
	}
	if err := st.Send(ctx, toServer("http://127.0.0.1:1"), ChannelWeCom, msg); err == nil || !strings.Contains(err.Error(), "无法连接") {
		t.Errorf("无法连接时应返回错误: %v", err)
	}
	if err := (Settings{}).Send(ctx, http.DefaultClient, "sms", msg); err == nil {
		t.Error("不支持的渠道应返回错误")
	}
}

// TestLongText 验证正文超过上限时截断并追加省略号。
func TestLongText(t *testing.T) {
	m := Message{Title: "t", Text: strings.Repeat("错", maxText+50), At: time.Now()}
	if got := []rune(m.text()); len(got) != maxText+1 || got[maxText] != '…' {
		t.Errorf("正文应截断至 %d 个字符并追加省略号，实际 %d 个", maxText, len(got))
	}
}

// TestMailMessage 验证纯文本邮件的格式：发件人、收件人、中文主题编码、base64 编码的正文。
func TestMailMessage(t *testing.T) {
	raw := mailMIME("jc@example.com", []string{"a@example.com", "b@example.com"}, Mail{
		Subject: "【调度中心告警】任务失败：calc", Text: "应用：demo\n\n-- \njob-center · 2026-12-29 10:00:00",
		At: time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC),
	})
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	for _, want := range []string{"From: \"job-center\" <jc@example.com>\r\n", "To: a@example.com, b@example.com\r\n", "Date: ", "Content-Type: text/plain; charset=UTF-8\r\n", "Content-Transfer-Encoding: base64"} {
		if !strings.Contains(head, want) {
			t.Errorf("邮件头应包含 %q:\n%s", want, head)
		}
	}
	if !strings.Contains(head, "Subject: =?UTF-8?q?") && !strings.Contains(head, "Subject: =?UTF-8?b?") {
		t.Errorf("中文主题应编码:\n%s", head)
	}
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil || string(dec) != "应用：demo\n\n-- \njob-center · 2026-12-29 10:00:00" {
		t.Errorf("正文解码后与预期不符: %q, %v", dec, err)
	}
}

type smtpLog struct {
	mu    sync.Mutex
	cmds  []string
	auth  string
	data  []byte
	start bool // 是否支持 STARTTLS
}

// fakeSMTP 启动最小化的 SMTP 服务器：不加密、仅支持 PLAIN 登录，记录收到的命令和正文。
func fakeSMTP(t *testing.T, startTLS bool) (int, *smtpLog) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	lg := &smtpLog{start: startTLS}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 fake ESMTP")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			lg.mu.Lock()
			lg.cmds = append(lg.cmds, strings.SplitN(line, " ", 2)[0])
			lg.mu.Unlock()
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				_ = c.PrintfLine("250-fake")
				if startTLS {
					_ = c.PrintfLine("250-STARTTLS")
				}
				_ = c.PrintfLine("250 AUTH PLAIN")
			case strings.HasPrefix(line, "AUTH PLAIN"):
				lg.mu.Lock()
				lg.auth = strings.TrimPrefix(line, "AUTH PLAIN ")
				lg.mu.Unlock()
				_ = c.PrintfLine("235 ok")
			case strings.HasPrefix(line, "MAIL FROM"), strings.HasPrefix(line, "RCPT TO"):
				_ = c.PrintfLine("250 ok")
			case line == "DATA":
				_ = c.PrintfLine("354 go")
				data, _ := c.Reader.ReadDotBytes()
				lg.mu.Lock()
				lg.data = data
				lg.mu.Unlock()
				_ = c.PrintfLine("250 ok")
			case line == "QUIT":
				_ = c.PrintfLine("221 bye")
				return
			default:
				_ = c.PrintfLine("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, lg
}

// TestSendMail 验证 SMTP 发信流程：登录、发件人、收件人、正文。
func TestSendMail(t *testing.T) {
	port, lg := fakeSMTP(t, false)
	e := Email{Enabled: true, Host: "127.0.0.1", Port: port, Encryption: EncryptNone, User: "jc@example.com", Password: "code", Recipients: []string{"a@example.com"}}
	msg := Message{Title: "任务失败：calc", Text: "应用：demo", At: time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)}
	if err := e.sendMail(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	want := []string{"EHLO", "AUTH", "MAIL", "RCPT", "DATA", "QUIT"}
	lg.mu.Lock()
	defer lg.mu.Unlock()
	if strings.Join(lg.cmds, ",") != strings.Join(want, ",") {
		t.Errorf("SMTP 命令顺序不正确: %v", lg.cmds)
	}
	if plain, _ := base64.StdEncoding.DecodeString(lg.auth); string(plain) != "\x00jc@example.com\x00code" {
		t.Errorf("PLAIN 登录内容不正确: %q", plain)
	}
	// 服务器端收到的数据已转换换行符（SMTP 的点号读取将 CRLF 转为 LF）
	if !bytes.Contains(lg.data, []byte("To: a@example.com\n")) || !bytes.Contains(lg.data, []byte("From: \"job-center\" <jc@example.com>\n")) {
		t.Errorf("邮件头不正确:\n%s", lg.data)
	}
	_, body, _ := bytes.Cut(lg.data, []byte("\n\n"))
	dec, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(string(body), "\r\n", ""), "\n", ""))
	if !strings.HasPrefix(string(dec), "应用：demo\n\n-- \njob-center · ") {
		t.Errorf("邮件正文不正确: %q", dec)
	}
}

// TestSendMailMultipart 验证带 HTML 正文和中文附件名的邮件：结构为 multipart/mixed（正文为 multipart/alternative），
// 主题和附件名可按标准解码，收件人为调用方指定的地址，附件内容完整。
func TestSendMailMultipart(t *testing.T) {
	port, lg := fakeSMTP(t, false)
	e := Email{Enabled: true, Host: "127.0.0.1", Port: port, Encryption: EncryptNone, User: "jc@example.com", Password: "code", Recipients: []string{"alert@example.com"}}
	m := Mail{
		Subject:     "调度报表 · 2026-12-29 日报",
		Text:        "统计范围：2026-12-29 00:00 至 2026-12-30 00:00",
		HTML:        "<p>统计范围：2026-12-29 00:00 至 2026-12-30 00:00</p>",
		Attachments: []Attachment{{Name: "调度报表-2026-12-29-日报.xlsx", Data: []byte("PK\u0003\u0004xlsx-bytes")}},
		At:          time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC),
	}
	to := []string{"a@example.com", "b@example.com"}
	if err := SendMail(context.Background(), e, to, m); err != nil {
		t.Fatal(err)
	}
	lg.mu.Lock()
	defer lg.mu.Unlock()
	// 服务器端收到的数据以 LF 换行，恢复为 CRLF 后按 MIME 解析
	data := bytes.ReplaceAll(lg.data, []byte("\n"), []byte("\r\n"))
	raw, body, _ := bytes.Cut(data, []byte("\r\n\r\n"))
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw))).ReadMIMEHeader()
	if err != nil && err != io.EOF { // 头部之后没有空行时以 EOF 结束，头部已完整解析
		t.Fatal(err)
	}
	var decoder mime.WordDecoder
	if got, _ := decoder.DecodeHeader(h.Get("Subject")); got != m.Subject {
		t.Errorf("主题不正确: %q", got)
	}
	if got := h.Get("To"); got != strings.Join(to, ", ") {
		t.Errorf("收件人不正确: %q", got)
	}
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" {
		t.Fatalf("邮件类型应为 multipart/mixed: %q %v", kind, err)
	}
	parts := readParts(t, body, params["boundary"])
	if len(parts) != 2 {
		t.Fatalf("应有正文和附件两部分，实际 %d 部分", len(parts))
	}

	// 第一部分：纯文本与 HTML
	kind, params, err = mime.ParseMediaType(parts[0].header.Get("Content-Type"))
	if err != nil || kind != "multipart/alternative" {
		t.Fatalf("正文应为 multipart/alternative: %q %v", kind, err)
	}
	alt := readParts(t, parts[0].body, params["boundary"])
	if len(alt) != 2 {
		t.Fatalf("正文应有两个部分，实际 %d 部分", len(alt))
	}
	for i, want := range []struct{ kind, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		if kind, _, _ := mime.ParseMediaType(alt[i].header.Get("Content-Type")); kind != want.kind {
			t.Errorf("第 %d 部分的类型应为 %s: %q", i+1, want.kind, kind)
		}
		if got := decodePart(t, alt[i].body); got != want.body {
			t.Errorf("第 %d 部分的内容不正确: %q", i+1, got)
		}
	}

	// 第二部分：附件
	kind, _, err = mime.ParseMediaType(parts[1].header.Get("Content-Type"))
	if err != nil || kind != attachmentTypes[".xlsx"] {
		t.Errorf("附件类型不正确: %q %v", kind, err)
	}
	_, params, err = mime.ParseMediaType(parts[1].header.Get("Content-Disposition"))
	if err != nil || params["filename"] != m.Attachments[0].Name {
		t.Errorf("附件名解码结果不正确: %q %v", params["filename"], err)
	}
	if got := decodePart(t, parts[1].body); got != string(m.Attachments[0].Data) {
		t.Errorf("附件内容不正确: %q", got)
	}
}

// decodePart 解码 MIME 部分的正文：去掉换行后按 base64 解码。
func decodePart(t *testing.T, body []byte) string {
	t.Helper()
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(body), "\r\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	return string(dec)
}

// mailPart 是解析出的一个 MIME 部分。
type mailPart struct {
	header textproto.MIMEHeader
	body   []byte
}

// readParts 按 boundary 解析 multipart 的各个部分。
func readParts(t *testing.T, body []byte, boundary string) []mailPart {
	t.Helper()
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	var out []mailPart
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, mailPart{header: p.Header, body: data})
	}
}

// TestStartTLSRequired 验证指定 STARTTLS 而服务器不支持时不发送邮件，不在未加密的连接上继续传输密码。
func TestStartTLSRequired(t *testing.T) {
	port, lg := fakeSMTP(t, false)
	e := Email{Host: "127.0.0.1", Port: port, Encryption: EncryptStartTLS, User: "u", Password: "p", Recipients: []string{"a@example.com"}}
	err := e.sendMail(context.Background(), Message{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "不支持 STARTTLS") {
		t.Fatalf("服务器不支持 STARTTLS 时应返回错误: %v", err)
	}
	lg.mu.Lock()
	defer lg.mu.Unlock()
	if len(lg.cmds) != 1 || strings.Contains(strings.Join(lg.cmds, ","), "AUTH") {
		t.Errorf("不应在未加密的连接上登录: %v", lg.cmds)
	}
}

// TestSaveSettings 验证保存后密钥和密码不回传；留空表示不修改，更换地址后不沿用。
func TestSaveSettings(t *testing.T) {
	svc, _, now := newService(t)
	ctx := context.Background()
	if st := svc.Settings(); !st.Enabled || st.FailStreak != 1 || !st.ExecutorOffline || st.SilenceMinutes != 30 {
		t.Fatalf("尚未保存时应为默认值: %+v", st)
	}
	in := Settings{
		Enabled: true, FailStreak: 2, SilenceMinutes: 10,
		Feishu: Bot{Enabled: true, Webhook: feishuHook, Secret: "f-key"},
		Email:  Email{Enabled: true, Host: "smtp.qq.com", User: "jc@qq.com", Password: "auth-code", Recipients: []string{" a@example.com ", ""}},
	}
	st, err := svc.Save(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if st.Feishu.Secret != "f-key" || st.Email.Password != "auth-code" || st.Email.Port != 587 || st.Email.Encryption != EncryptStartTLS ||
		len(st.Email.Recipients) != 1 || !st.UpdatedAt.Time.Equal(*now) {
		t.Errorf("保存后返回的应为已存储的设置: %+v", st)
	}
	view := st.View()
	if view.Feishu.Secret != "" || !view.Feishu.SecretSet || view.Email.Password != "" || !view.Email.PasswordSet || view.Feishu.Webhook != feishuHook {
		t.Errorf("返回控制台的设置不应包含密钥和密码: %+v", view)
	}
	if got := svc.Settings(); got.Feishu.Secret != "f-key" || got.FailStreak != 2 || got.Email.Recipients[0] != "a@example.com" {
		t.Errorf("内存中的设置应同步更新: %+v", got)
	}
	if got := svc.Settings().Channels(); strings.Join(got, ",") != ChannelFeishu+","+ChannelEmail {
		t.Errorf("启用的渠道不正确: %v", got)
	}

	// 再次保存：密钥和密码留空，地址未变更，沿用原值
	again := st
	again.Feishu.Secret, again.Email.Password = "", ""
	again.Email.Port = 0
	if st, err = svc.Save(ctx, again); err != nil || st.Feishu.Secret != "f-key" || st.Email.Password != "auth-code" || st.Email.Port != 587 {
		t.Fatalf("留空的密钥和密码应沿用原值: %+v, %v", st, err)
	}
	// 更换地址后密钥不沿用（控制台无法获取密钥，提交的值为空）
	moved := st.View()
	moved.Feishu.Webhook = feishuHook + "x"
	if st, err = svc.Save(ctx, moved); err != nil || st.Feishu.Secret != "" {
		t.Fatalf("更换 Webhook 地址后不应沿用密钥: %+v, %v", st, err)
	}

	for _, bad := range []Settings{
		{Feishu: Bot{Enabled: true, Webhook: "https://example.com/hook"}},
		{DingTalk: Bot{Enabled: true}},
		{WeCom: Bot{Webhook: "http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=1"}},
		{Email: Email{Enabled: true}},
		{Email: Email{Enabled: true, Host: "smtp.qq.com", User: "u", Password: "p", Recipients: []string{"not-an-address"}}},
		{Email: Email{Enabled: true, Host: "smtp.qq.com", User: "u"}},
		{FailStreak: 101},
		{SilenceMinutes: 10081},
	} {
		if _, err := svc.Save(ctx, bad); err == nil {
			t.Errorf("%+v 应保存失败", bad)
		}
	}
	// 邮件端口按加密方式推导：未指定加密方式时 465 端口视为 SSL
	st, _ = svc.Save(ctx, Settings{Email: Email{Host: "smtp.qq.com", Port: 465, User: "u", Password: "p", Recipients: []string{"a@example.com"}}})
	if st.Email.Port != 465 || st.Email.Encryption != EncryptSSL {
		t.Errorf("465 端口应视为 SSL: %+v", st.Email)
	}

	// 测试发送可使用尚未保存的设置；未填写地址的渠道不可测试发送
	fake := newFakeBot(t, `{"errcode":0}`)
	old := svc.client
	svc.SetHTTPClient(toServer(fake.srv.URL))
	defer svc.SetHTTPClient(old)
	try := Settings{WeCom: Bot{Enabled: true, Webhook: wecomHook}}
	if err := svc.Test(ctx, try, ChannelWeCom); err != nil || len(fake.take()) != 1 {
		t.Errorf("按控制台设置测试发送: %v", err)
	}
	if err := svc.Test(ctx, try, ChannelDingTalk); err == nil || !strings.Contains(err.Error(), "钉钉的 Webhook 地址未填写") {
		t.Errorf("未填写地址的渠道测试发送应返回错误: %v", err)
	}
	if err := svc.Test(ctx, try, "sms"); err == nil {
		t.Error("不支持的渠道测试发送应返回错误")
	}
}

func seedJob(t *testing.T, db *gorm.DB, app, name string) *model.Job {
	t.Helper()
	job := &model.Job{App: app, Name: name, Title: name, Enabled: true, Decl: "{}", Overrides: "{}"}
	if err := db.Create(job).Error; err != nil {
		t.Fatal(err)
	}
	return job
}

func finishedRun(job *model.Job, status, id string, at time.Time) *model.JobRun {
	return &model.JobRun{ID: id, JobID: job.ID, App: job.App, JobName: job.Name, Status: status, Trigger: model.TriggerCron,
		Triggered: model.FromTime(at), Finished: model.FromTime(at), Error: "boom"}
}

// end 模拟一次执行结束：先将执行记录写入数据库，再交由告警服务判断。
func (s *Service) end(t *testing.T, db *gorm.DB, run *model.JobRun) {
	t.Helper()
	if err := db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	s.judge(context.Background(), run)
}

func allEvents(t *testing.T, db *gorm.DB) []model.AlertEvent {
	t.Helper()
	var rows []model.AlertEvent
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func titles(rows []model.AlertEvent) string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Kind+":"+r.Title+":"+r.Status)
	}
	return strings.Join(out, " | ")
}

// TestFailAlertAndRecover 验证：连续失败达到次数才通知、静默期内不重复通知、恢复后记录一条恢复通知；已登记重试的失败不计入。
func TestFailAlertAndRecover(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 2, SilenceMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	job := seedJob(t, db, "demo", "calc")

	// 第一次失败：未达到 2 次
	svc.end(t, db, finishedRun(job, model.RunFailed, "r1", *now))
	if rows := allEvents(t, db); len(rows) != 0 {
		t.Fatalf("连续失败未达到次数时不应通知: %s", titles(rows))
	}
	// 本次失败后创建了重试：本次不计入，待重试的执行有结果后再处理
	retry := finishedRun(job, model.RunQueued, "r2-retry", now.Add(time.Second))
	retry.RetryOf, retry.Trigger, retry.Error, retry.Finished = "r2", model.TriggerRetry, "", model.Time{}
	if err := db.Create(finishedRun(job, model.RunFailed, "r2", *now)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(retry).Error; err != nil {
		t.Fatal(err)
	}
	svc.judge(ctx, finishedRun(job, model.RunFailed, "r2", *now))
	if rows := allEvents(t, db); len(rows) != 0 {
		t.Fatalf("已创建重试的失败不应立即通知: %s", titles(rows))
	}
	// 重试仍失败：该次为最后一次，连同前一次共 2 次，应通知
	db.Model(&model.JobRun{}).Where("id = ?", "r2-retry").Updates(map[string]any{"status": model.RunFailed, "error": "boom", "finished": model.FromTime(now.Add(time.Second))})
	last := finishedRun(job, model.RunFailed, "r2-retry", now.Add(time.Second))
	last.RetryOf, last.Trigger = "r2", model.TriggerRetry
	svc.judge(ctx, last)
	rows := allEvents(t, db)
	if len(rows) != 1 || rows[0].Kind != KindFail || rows[0].Title != "任务失败：calc" || rows[0].Status != StatusPending ||
		!strings.Contains(rows[0].Text, "连续失败：2 次") || !strings.Contains(rows[0].Text, "错误：boom") || !strings.Contains(rows[0].Text, "执行编号：r2-retry") {
		t.Fatalf("重试失败后应通知: %s\n%s", titles(rows), rows[0].Text)
	}

	// 静默期内再次失败（失联同理）：不重复通知
	svc.end(t, db, finishedRun(job, model.RunLost, "r3", now.Add(time.Minute)))
	svc.end(t, db, finishedRun(job, model.RunFailed, "r4", now.Add(time.Minute)))
	if rows := allEvents(t, db); len(rows) != 1 {
		t.Fatalf("静默期内不应重复通知: %s", titles(rows))
	}
	// 静默期结束后仍在失败：再次通知，次数为截至当前的累计值
	*now = now.Add(31 * time.Minute)
	svc.end(t, db, finishedRun(job, model.RunFailed, "r5", *now))
	rows = allEvents(t, db)
	if len(rows) != 2 || !strings.Contains(rows[1].Text, "连续失败：5 次") {
		t.Fatalf("静默期结束后应再次通知: %s", titles(rows))
	}

	// 第一条已发送，第二条尚未发送。任务恢复：删除未发送的一条，记录一条恢复通知。
	if err := db.Model(&model.AlertEvent{}).Where("id = ?", rows[0].ID).Updates(map[string]any{"status": StatusSent, "sent": model.FromTime(*now)}).Error; err != nil {
		t.Fatal(err)
	}
	svc.end(t, db, finishedRun(job, model.RunSuccess, "r-ok", now.Add(time.Minute)))
	rows = allEvents(t, db)
	if len(rows) != 2 || rows[0].Kind != KindFail || !rows[0].Recovered || rows[1].Kind != KindRecover ||
		rows[1].Title != "任务恢复：calc" || rows[1].Status != StatusPending || !strings.Contains(rows[1].Text, "应用：demo\n任务：calc\n失败时间：") {
		t.Fatalf("恢复后的告警记录不正确: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}
	// 再次失败：上一轮已结束，次数从零开始累计。第一次未达到，第二次才通知。
	svc.end(t, db, finishedRun(job, model.RunFailed, "r6", now.Add(time.Minute)))
	svc.end(t, db, finishedRun(job, model.RunFailed, "r7", now.Add(time.Minute)))
	rows = allEvents(t, db)
	if len(rows) != 3 || rows[2].Kind != KindFail || rows[2].Recovered || !strings.Contains(rows[2].Text, "连续失败：2 次") ||
		!strings.Contains(rows[2].Text, "执行编号：r7") {
		t.Fatalf("恢复后再次失败应重新累计次数后通知: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}
	// 关闭失败通知：不再记录
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 0}); err != nil {
		t.Fatal(err)
	}
	svc.end(t, db, finishedRun(job, model.RunFailed, "r8", now.Add(time.Minute)))
	if rows := allEvents(t, db); len(rows) != 3 {
		t.Fatalf("关闭失败通知后不应再记录: %s", titles(rows))
	}

	// 总开关关闭时，执行结果不进入队列；仍会重试的失败也不进入队列
	if _, err := svc.Save(ctx, Settings{Enabled: false, FailStreak: 1}); err != nil {
		t.Fatal(err)
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r9", *now), false)
	if len(svc.queue) != 0 {
		t.Fatal("总开关关闭后不应再排入队列")
	}
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 1}); err != nil {
		t.Fatal(err)
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r9", *now), true)
	if len(svc.queue) != 0 {
		t.Fatal("仍会重试的失败不应立即排入队列")
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r10", *now), false)
	if len(svc.queue) != 1 {
		t.Fatal("不再重试的失败应排入队列")
	}
}

// TestExecutorOffline 验证：无在线执行器时告警；早已离线的不视为新事件；恢复在线后记录一条恢复通知。
func TestExecutorOffline(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	seedJob(t, db, "demo", "calc")
	inst := &model.Instance{App: "demo", Address: "10.0.0.1:9700", Registered: model.FromTime(now.Add(-time.Hour))}
	if err := db.Create(inst).Error; err != nil {
		t.Fatal(err)
	}

	// 最近一次心跳为 5 分钟前：已超过在线判定时间（90 秒），但仍在「近期在线」窗口内，应通知
	db.Model(inst).Update("last_beat", model.FromTime(now.Add(-5*time.Minute)))
	svc.checkOffline(ctx)
	rows := allEvents(t, db)
	if len(rows) != 1 || rows[0].Kind != KindOffline || rows[0].Title != "执行器全部离线：demo" || !strings.Contains(rows[0].Text, "实例：1 个") {
		t.Fatalf("执行器全部离线应通知: %s\n%s", titles(rows), rows[0].Text)
	}
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 1 {
		t.Fatalf("静默期内不应重复通知: %s", titles(rows))
	}
	// 静默期结束后仍未恢复：再次通知
	*now = now.Add(31 * time.Minute)
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 2 {
		t.Fatalf("持续离线时应按间隔再次通知: %s", titles(rows))
	}
	// 第一条已发送。恢复在线：删除未发送的一条，记录一条恢复通知。
	db.Model(&model.AlertEvent{}).Where("id = ?", rows[0].ID).Updates(map[string]any{"status": StatusSent, "sent": model.FromTime(*now)})
	db.Model(inst).Update("last_beat", model.FromTime(*now))
	svc.checkOffline(ctx)
	rows = allEvents(t, db)
	if len(rows) != 2 || rows[0].Kind != KindOffline || !rows[0].Recovered || rows[1].Kind != KindOnline ||
		rows[1].Title != "执行器恢复在线：demo" || !strings.Contains(rows[1].Text, "离线时间：") {
		t.Fatalf("执行器恢复在线应记录恢复通知: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}

	// 早已离线的实例（中心启动时数据库中的旧记录）不视为新事件；无启用任务的应用不通知
	for app, address := range map[string]string{"ghost": "10.0.0.9:9700", "idle": "10.0.0.8:9700"} {
		ago := 2 * time.Hour
		if app == "idle" {
			ago = 5 * time.Minute
		}
		if err := db.Create(&model.Instance{App: app, Address: address, LastBeat: model.FromTime(now.Add(-ago))}).Error; err != nil {
			t.Fatal(err)
		}
	}
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 2 {
		t.Fatalf("早已离线或无启用任务的应用不应通知: %s", titles(rows))
	}
	// 存在启用的任务时通知
	seedJob(t, db, "idle", "noop")
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 3 || rows[2].Title != "执行器全部离线：idle" {
		t.Fatalf("有启用任务且刚离线的应用应通知: %s", titles(rows))
	}
	// 关闭该项后不通知
	if _, err := svc.Save(ctx, Settings{Enabled: true, ExecutorOffline: false}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Instance{App: "later", Address: "10.0.0.7:9700", LastBeat: model.FromTime(now.Add(-5 * time.Minute))}).Error; err != nil {
		t.Fatal(err)
	}
	seedJob(t, db, "later", "noop")
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 3 {
		t.Fatalf("关闭「执行器全部离线」后不应通知: %s", titles(rows))
	}
}

// TestFlush 验证：发送至每个启用的渠道；有渠道失败时按间隔重试，重试次数用尽后视为发送失败；一小时内的条数有上限。
func TestFlush(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	good := newFakeBot(t, `{"errcode":0,"errmsg":"ok"}`)
	flaky := newFakeBot(t, `{"errcode":93000,"errmsg":"bad webhook"}`)
	svc.SetHTTPClient(&http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, "dingtalk") {
			return toServer(flaky.srv.URL).Transport.RoundTrip(req)
		}
		return toServer(good.srv.URL).Transport.RoundTrip(req)
	})})
	if _, err := svc.Save(ctx, Settings{Enabled: true, WeCom: Bot{Enabled: true, Webhook: wecomHook}, DingTalk: Bot{Enabled: true, Webhook: dingtalkHook}, Feishu: Bot{Webhook: feishuHook}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.add(ctx, &model.AlertEvent{Kind: KindFail, Subject: "job:1", Title: "任务失败：calc", Text: "应用：demo"}); err != nil {
		t.Fatal(err)
	}
	// 未到发送时刻的不发送
	db.Model(&model.AlertEvent{}).Where("id = ?", 1).Update("next_at", model.FromTime(now.Add(time.Minute)))
	svc.flush(ctx)
	if len(good.take()) != 0 {
		t.Fatal("未到发送时刻的告警不应发送")
	}
	db.Model(&model.AlertEvent{}).Where("id = ?", 1).Update("next_at", model.FromTime(*now))

	svc.flush(ctx)
	var ev model.AlertEvent
	if err := db.First(&ev, 1).Error; err != nil {
		t.Fatal(err)
	}
	if len(good.take()) != 1 || len(flaky.take()) != 1 {
		t.Fatalf("应发送至两个启用的渠道: 企业微信 1 次、钉钉 1 次")
	}
	if ev.Status != StatusSent || ev.Attempts != 1 || !strings.Contains(ev.Error, "钉钉：钉钉返回错误码（errcode 93000）") {
		t.Fatalf("任一渠道发送成功即视为已发送，钉钉的失败记录在原因中: %+v", ev)
	}

	// 全部渠道失败：间隔 10 秒、30 秒、1 分钟、5 分钟各重试一次，之后不再重试
	all := newFakeBot(t, `{"errcode":93000,"errmsg":"bad webhook"}`)
	svc.SetHTTPClient(toServer(all.srv.URL))
	if err := svc.add(ctx, &model.AlertEvent{Kind: KindFail, Subject: "job:2", Title: "任务失败：sync"}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []time.Duration{0, 10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute} {
		*now = now.Add(step)
		svc.flush(ctx)
	}
	var second model.AlertEvent
	if err := db.First(&second, 2).Error; err != nil {
		t.Fatal(err)
	}
	if got := len(all.take()); got != 8 || second.Status != StatusFailed || second.Attempts != 4 {
		t.Fatalf("重试四次均失败应记为发送失败: 发送 %d 次, %+v", got, second)
	}

	// 一小时内最多记录 maxPerHour 条
	for i := 0; i < maxPerHour+5; i++ {
		if err := svc.add(ctx, &model.AlertEvent{Kind: KindFail, Subject: "job:3", Title: "任务失败：other"}); err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	db.Model(&model.AlertEvent{}).Count(&n)
	if n != maxPerHour {
		t.Fatalf("一小时内最多记录 %d 条，实际 %d 条", maxPerHour, n)
	}
}

// TestEvents 验证告警列表：新的在前，可按状态、类型、时间范围筛选。
func TestEvents(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	start := *now
	for i, status := range []string{StatusSent, StatusFailed, StatusPending} {
		kind := KindFail
		if i == 1 {
			kind = KindRecover
		}
		if err := db.Create(&model.AlertEvent{Kind: kind, Subject: "job:1", Title: "任务失败：calc", Status: status, Created: model.FromTime(*now)}).Error; err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
	}
	list, total, err := svc.Events(ctx, EventFilter{}, 1, 2)
	if err != nil || total != 3 || len(list) != 2 || list[0].Status != StatusPending || list[1].Status != StatusFailed {
		t.Fatalf("应按新的在前排列: %v, %d, %v", list, total, err)
	}
	for status, want := range map[string]int64{StatusPending: 1, StatusFailed: 1, StatusSent: 1} {
		if _, total, _ = svc.Events(ctx, EventFilter{Status: status}, 1, 10); total != want {
			t.Errorf("按状态 %s 筛选结果不正确: %d", status, total)
		}
	}
	// 三条记录各间隔一秒：从第 1 秒（含）到第 2 秒（不含）仅包含中间一条
	range1 := EventFilter{From: model.FromTime(start.Add(time.Second)), To: model.FromTime(start.Add(2 * time.Second))}
	if _, total, _ = svc.Events(ctx, range1, 1, 10); total != 1 {
		t.Errorf("按时间范围筛选结果不正确: %d", total)
	}
	if _, total, _ = svc.Events(ctx, EventFilter{Kind: KindRecover}, 1, 10); total != 1 {
		t.Errorf("按类型筛选结果不正确: %d", total)
	}
}

// 发信失败的报错：控制台只看到原因，原始报错（带服务器地址、协议细节）只写进日志
func TestSMTPFailureHidesRawError(t *testing.T) {
	svc, _, _ := newService(t)
	// 先监听再关掉，得到一个确定没有服务在听的端口
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portText)
	in := Settings{Email: Email{
		Enabled: true, Host: host, Port: port, Encryption: EncryptNone,
		User: "jc@example.com", Password: "mail-pass", From: "jc@example.com", Recipients: []string{"a@example.com"},
	}}
	err = svc.Test(context.Background(), in, ChannelEmail)
	if err == nil {
		t.Fatal("没有服务器在监听，测试发送应失败")
	}
	msg := err.Error()
	if !strings.Contains(msg, "连接 SMTP 服务器失败") {
		t.Errorf("应返回能看懂的原因，实际 %q", msg)
	}
	for _, raw := range []string{host, portText, "dial", "connect"} {
		if strings.Contains(msg, raw) {
			t.Errorf("原始报错不应返回给控制台：%q 含 %q", msg, raw)
		}
	}
}

// 连接机器人失败时的报错不带 Webhook 地址：地址里有 key，会进告警记录和测试接口的返回
func TestWebhookErrorHidesKey(t *testing.T) {
	svc, _, _ := newService(t)
	old := svc.client
	svc.SetHTTPClient(&http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp 10.0.0.1:443: i/o timeout")
	})})
	defer svc.SetHTTPClient(old)
	err := svc.Test(context.Background(), Settings{WeCom: Bot{Enabled: true, Webhook: wecomHook}}, ChannelWeCom)
	if err == nil || !strings.Contains(err.Error(), "无法连接") || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("连接失败的原因应以看得懂的说法保留: %v", err)
	}
	for _, raw := range []string{"key=abc", "qyapi.weixin.qq.com", "i/o timeout", "10.0.0.1"} {
		if strings.Contains(err.Error(), raw) {
			t.Errorf("报错不应带 Webhook 地址：%q 含 %q", err.Error(), raw)
		}
	}
}

// Webhook 地址打码：只保留能认出渠道的平台地址；控制台把打码后的地址原样提交时视为未修改
func TestMaskedWebhook(t *testing.T) {
	for _, tc := range []struct{ channel, hook, want string }{
		{ChannelWeCom, wecomHook, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=****"},
		{ChannelFeishu, "https://open.larksuite.com/open-apis/bot/v2/hook/fs-key", "https://open.larksuite.com/open-apis/bot/v2/hook/****"},
		{ChannelDingTalk, "https://oapi.dingtalk.com/robot/send?access_token=xyz", "https://oapi.dingtalk.com/robot/send?access_token=****"},
	} {
		if got := maskWebhook(tc.channel, tc.hook); got != tc.want {
			t.Errorf("%s 打码不正确: %q", tc.channel, got)
		}
	}
	if maskWebhook(ChannelWeCom, "") != "" || maskWebhook(ChannelWeCom, "https://example.com/x") != "****" {
		t.Error("空地址应仍为空，不是平台地址的应整体打码")
	}

	svc, _, _ := newService(t)
	ctx := context.Background()
	full := Settings{
		WeCom:  Bot{Enabled: true, Webhook: wecomHook, Secret: "w-key"},
		Feishu: Bot{Enabled: false, Webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/fs-key", Secret: "f-key"},
	}
	saved, err := svc.Save(ctx, full)
	if err != nil {
		t.Fatal(err)
	}
	// 普通用户把看到的设置原样提交，只改了静默时长：库中的地址和密钥都不变
	view := saved.MaskedWebhooks().View()
	if strings.Contains(view.WeCom.Webhook, "key=abc") || strings.Contains(view.Feishu.Webhook, "fs-key") {
		t.Fatalf("打码后的地址不应含 key: %+v", view)
	}
	view.SilenceMinutes = 45
	again, err := svc.Save(ctx, view)
	if err != nil {
		t.Fatal(err)
	}
	if again.WeCom.Webhook != wecomHook || again.WeCom.Secret != "w-key" || again.Feishu.Webhook != full.Feishu.Webhook || again.Feishu.Secret != "f-key" || again.SilenceMinutes != 45 {
		t.Errorf("提交打码的地址应视为未修改: %+v", again)
	}
	// 换成别的地址后，原密钥不再沿用
	view.WeCom.Webhook = wecomHook + "2"
	again, err = svc.Save(ctx, view)
	if err != nil {
		t.Fatal(err)
	}
	if again.WeCom.Webhook != wecomHook+"2" || again.WeCom.Secret != "" {
		t.Errorf("更换地址后不应沿用原密钥: %+v", again.WeCom)
	}
}

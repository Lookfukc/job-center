package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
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

// newService 建一个接在临时库上的告警服务。返回的第三个值是「现在」，测试里要往前拨就改它。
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

// roundTripperFunc 把一个函数当成 HTTP 的传输层。
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// toServer 是一个 HTTP 客户端：不管请求的地址写的是什么，都发给 base 这台测试服务器。
// 设置里的 Webhook 地址得是平台的地址，这里让它落到假机器人上。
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

// fakeBot 是一台假的机器人接口：记下收到的请求，每次都回同一句话。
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

// take 拿走到现在为止收到的请求。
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

// str 按路径从解码出来的 JSON 里取一个字符串，数组的那一层写序号。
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

// 三个机器人的消息格式，和飞书、钉钉的签名。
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
			t.Fatalf("%s 没发出去: %v", ch, err)
		}
		hits := bot.take()
		if len(hits) != 1 {
			t.Fatalf("%s 应收到一条请求，收到 %d 条", ch, len(hits))
		}
		body := hits[0].body
		footer := "job-center · " + time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC).In(time.Local).Format("2006-01-02 15:04:05")
		switch ch {
		case ChannelWeCom:
			if body["msgtype"] != "markdown" || !strings.HasPrefix(str(body, "markdown", "content"), "## 🚨 任务失败：calc\n\n应用：demo\n任务：calc\n\n> "+footer) {
				t.Errorf("企业微信的消息不对: %v", body)
			}
		case ChannelDingTalk:
			if body["msgtype"] != "markdown" || str(body, "markdown", "title") != "🚨 任务失败：calc" || !strings.Contains(str(body, "markdown", "text"), footer) {
				t.Errorf("钉钉的消息不对: %v", body)
			}
			ts, sign := hits[0].query.Get("timestamp"), hits[0].query.Get("sign")
			if ts == "" || sign != hmacBase64("s3cret", ts+"\n"+"s3cret") {
				t.Errorf("钉钉的签名不对: timestamp=%s sign=%s", ts, sign)
			}
		case ChannelFeishu:
			if body["msg_type"] != "interactive" || str(body, "card", "header", "title", "content") != "🚨 任务失败：calc" ||
				str(body, "card", "header", "template") != "red" || str(body, "card", "elements", "0", "text", "content") != msg.Text {
				t.Errorf("飞书的卡片不对: %v", body)
			}
			if ts, _ := body["timestamp"].(string); ts == "" || body["sign"] != hmacBase64(ts+"\n"+"f-key", "") {
				t.Errorf("飞书的签名不对: timestamp=%v sign=%v", body["timestamp"], body["sign"])
			}
		}
	}
	// 好消息的卡片是绿的
	ok := msg
	ok.Title, ok.OK = "任务恢复：calc", true
	if err := st.Send(ctx, toServer(fei.srv.URL), ChannelFeishu, ok); err != nil {
		t.Fatal(err)
	}
	if hit := fei.take(); len(hit) != 1 || str(hit[0].body, "card", "header", "template") != "green" ||
		str(hit[0].body, "card", "header", "title", "content") != "✅ 任务恢复：calc" {
		t.Errorf("恢复的通知应当是绿色的卡片: %v", hit)
	}
	// 没设密钥的不带签名
	st.Feishu.Secret = ""
	if err := st.Send(ctx, toServer(fei.srv.URL), ChannelFeishu, msg); err != nil {
		t.Fatal(err)
	}
	if hit := fei.take(); len(hit) != 1 || hit[0].body["sign"] != nil {
		t.Errorf("没设密钥时不该带签名: %v", hit)
	}
}

// 机器人回了错误码、或者回的不是 200，都算没发出去，原因要带回来。
func TestBotErrors(t *testing.T) {
	ctx := context.Background()
	st := Settings{WeCom: Bot{Enabled: true, Webhook: wecomHook}, DingTalk: Bot{Enabled: true, Webhook: dingtalkHook}, Feishu: Bot{Enabled: true, Webhook: feishuHook}}
	msg := Message{Title: "t", At: time.Now()}

	bad := newFakeBot(t, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	err := st.Send(ctx, toServer(bad.srv.URL), ChannelWeCom, msg)
	if err == nil || !strings.Contains(err.Error(), "errcode 93000") || !strings.Contains(err.Error(), "invalid webhook url") {
		t.Errorf("企业微信回了错误码应当报出来: %v", err)
	}
	bad.setReply(`{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`)
	if err := st.Send(ctx, toServer(bad.srv.URL), ChannelFeishu, msg); err == nil || !strings.Contains(err.Error(), "sign match fail") {
		t.Errorf("飞书回了错误码应当报出来: %v", err)
	}
	bad.setReply(`<html>502 Bad Gateway</html>`)
	if err := st.Send(ctx, toServer(bad.srv.URL), ChannelDingTalk, msg); err == nil || !strings.Contains(err.Error(), "看不懂") {
		t.Errorf("回的不是 JSON 应当报出来: %v", err)
	}
	if err := st.Send(ctx, toServer("http://127.0.0.1:1"), ChannelWeCom, msg); err == nil || !strings.Contains(err.Error(), "连不上") {
		t.Errorf("连不上应当报出来: %v", err)
	}
	if err := (Settings{}).Send(ctx, http.DefaultClient, "sms", msg); err == nil {
		t.Error("没有的渠道应当报错")
	}
}

// 正文太长时只留前面一段。
func TestLongText(t *testing.T) {
	m := Message{Title: "t", Text: strings.Repeat("错", maxText+50), At: time.Now()}
	if got := []rune(m.text()); len(got) != maxText+1 || got[maxText] != '…' {
		t.Errorf("正文应当截到 %d 个字符再加省略号，现在是 %d 个", maxText, len(got))
	}
}

// 邮件的格式：发件人、收件人、中文主题、base64 的正文。
func TestMailMessage(t *testing.T) {
	raw := mailMessage("jc@example.com", []string{"a@example.com", "b@example.com"}, "【调度中心告警】任务失败：calc", "应用：demo\n\n-- \njob-center · 2026-12-29 10:00:00",
		time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC))
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	for _, want := range []string{"From: \"job-center\" <jc@example.com>\r\n", "To: a@example.com, b@example.com\r\n", "Date: ", "Content-Type: text/plain; charset=UTF-8\r\n", "Content-Transfer-Encoding: base64"} {
		if !strings.Contains(head, want) {
			t.Errorf("邮件头里应当有 %q:\n%s", want, head)
		}
	}
	if !strings.Contains(head, "Subject: =?UTF-8?q?") && !strings.Contains(head, "Subject: =?UTF-8?b?") {
		t.Errorf("中文主题应当编码:\n%s", head)
	}
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil || string(dec) != "应用：demo\n\n-- \njob-center · 2026-12-29 10:00:00" {
		t.Errorf("正文解码后不对: %q, %v", dec, err)
	}
}

type smtpLog struct {
	mu    sync.Mutex
	cmds  []string
	auth  string
	data  []byte
	start bool // 支不支持 STARTTLS
}

// fakeSMTP 是一台最小的 SMTP 服务器：不加密、只认 PLAIN 登录，记下收到的命令和正文。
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

// 用 SMTP 发信的整个过程：登录、发件人、收件人、正文。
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
		t.Errorf("SMTP 的命令顺序不对: %v", lg.cmds)
	}
	if plain, _ := base64.StdEncoding.DecodeString(lg.auth); string(plain) != "\x00jc@example.com\x00code" {
		t.Errorf("PLAIN 登录的内容不对: %q", plain)
	}
	// 服务器那头收到的是收过换行的（SMTP 的点号读法把 CRLF 变成 LF）
	if !bytes.Contains(lg.data, []byte("To: a@example.com\n")) || !bytes.Contains(lg.data, []byte("From: \"job-center\" <jc@example.com>\n")) {
		t.Errorf("邮件头不对:\n%s", lg.data)
	}
	_, body, _ := bytes.Cut(lg.data, []byte("\n\n"))
	dec, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(string(body), "\r\n", ""), "\n", ""))
	if !strings.HasPrefix(string(dec), "应用：demo\n\n-- \njob-center · ") {
		t.Errorf("邮件正文不对: %q", dec)
	}
}

// 选了 STARTTLS 而服务器不支持时不发（不带着密码明文往下走）。
func TestStartTLSRequired(t *testing.T) {
	port, lg := fakeSMTP(t, false)
	e := Email{Host: "127.0.0.1", Port: port, Encryption: EncryptStartTLS, User: "u", Password: "p", Recipients: []string{"a@example.com"}}
	err := e.sendMail(context.Background(), Message{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "不支持 STARTTLS") {
		t.Fatalf("服务器不支持 STARTTLS 时应当报错: %v", err)
	}
	lg.mu.Lock()
	defer lg.mu.Unlock()
	if len(lg.cmds) != 1 || strings.Contains(strings.Join(lg.cmds, ","), "AUTH") {
		t.Errorf("不应当在没加密的连接上登录: %v", lg.cmds)
	}
}

// 保存后密钥和密码不回传；留空表示不改，换了地址就不沿用。
func TestSaveSettings(t *testing.T) {
	svc, _, now := newService(t)
	ctx := context.Background()
	if st := svc.Settings(); !st.Enabled || st.FailStreak != 1 || !st.ExecutorOffline || st.SilenceMinutes != 30 {
		t.Fatalf("还没保存时应当是默认值: %+v", st)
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
		t.Errorf("保存后返回的应当是存好的那份: %+v", st)
	}
	view := st.View()
	if view.Feishu.Secret != "" || !view.Feishu.SecretSet || view.Email.Password != "" || !view.Email.PasswordSet || view.Feishu.Webhook != feishuHook {
		t.Errorf("给页面看的那份不能带密钥和密码: %+v", view)
	}
	if got := svc.Settings(); got.Feishu.Secret != "f-key" || got.FailStreak != 2 || got.Email.Recipients[0] != "a@example.com" {
		t.Errorf("内存里的设置应当跟着更新: %+v", got)
	}
	if got := svc.Settings().Channels(); strings.Join(got, ",") != ChannelFeishu+","+ChannelEmail {
		t.Errorf("启用的渠道不对: %v", got)
	}

	// 再保存一次：密钥和密码留空，地址没换，沿用原来的
	again := st
	again.Feishu.Secret, again.Email.Password = "", ""
	again.Email.Port = 0
	if st, err = svc.Save(ctx, again); err != nil || st.Feishu.Secret != "f-key" || st.Email.Password != "auth-code" || st.Email.Port != 587 {
		t.Fatalf("留空的密钥和密码应当沿用: %+v, %v", st, err)
	}
	// 换了地址，密钥不沿用（页面上拿不到密钥，交上来的是空的）
	moved := st.View()
	moved.Feishu.Webhook = feishuHook + "x"
	if st, err = svc.Save(ctx, moved); err != nil || st.Feishu.Secret != "" {
		t.Fatalf("换了 Webhook 地址之后密钥不应当沿用: %+v, %v", st, err)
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
			t.Errorf("%+v 不该能保存", bad)
		}
	}
	// 邮件的端口按加密方式带出来：不写加密方式时 465 就当 SSL
	st, _ = svc.Save(ctx, Settings{Email: Email{Host: "smtp.qq.com", Port: 465, User: "u", Password: "p", Recipients: []string{"a@example.com"}}})
	if st.Email.Port != 465 || st.Email.Encryption != EncryptSSL {
		t.Errorf("465 端口应当按 SSL 算: %+v", st.Email)
	}

	// 试发用的可以是还没保存的设置；没填地址的渠道不能试
	fake := newFakeBot(t, `{"errcode":0}`)
	old := svc.client
	svc.SetHTTPClient(toServer(fake.srv.URL))
	defer svc.SetHTTPClient(old)
	try := Settings{WeCom: Bot{Enabled: true, Webhook: wecomHook}}
	if err := svc.Test(ctx, try, ChannelWeCom); err != nil || len(fake.take()) != 1 {
		t.Errorf("按页面上的设置试发: %v", err)
	}
	if err := svc.Test(ctx, try, ChannelDingTalk); err == nil || !strings.Contains(err.Error(), "钉钉的 Webhook 地址没填") {
		t.Errorf("没填地址的渠道试发应当报错: %v", err)
	}
	if err := svc.Test(ctx, try, "sms"); err == nil {
		t.Error("没有的渠道试发应当报错")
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

// end 像是真的跑完了一次：先把执行记进库，再交给告警去判断。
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

// 任务连续失败几次才通知、静默期内不重复、恢复了报一条；登记过重试的那次失败不算。
func TestFailAlertAndRecover(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 2, SilenceMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	job := seedJob(t, db, "demo", "calc")

	// 第一次失败：还不够 2 次
	svc.end(t, db, finishedRun(job, model.RunFailed, "r1", *now))
	if rows := allEvents(t, db); len(rows) != 0 {
		t.Fatalf("连续失败没到次数不该通知: %s", titles(rows))
	}
	// 这一次失败之后登记了重试：它自己不算数，等重试的那次有了结果再说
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
		t.Fatalf("登记了重试的失败不该现在就通知: %s", titles(rows))
	}
	// 重试也失败了：这才是最后一次。加上前面那次一共 2 次 → 通知
	db.Model(&model.JobRun{}).Where("id = ?", "r2-retry").Updates(map[string]any{"status": model.RunFailed, "error": "boom", "finished": model.FromTime(now.Add(time.Second))})
	last := finishedRun(job, model.RunFailed, "r2-retry", now.Add(time.Second))
	last.RetryOf, last.Trigger = "r2", model.TriggerRetry
	svc.judge(ctx, last)
	rows := allEvents(t, db)
	if len(rows) != 1 || rows[0].Kind != KindFail || rows[0].Title != "任务失败：calc" || rows[0].Status != StatusPending ||
		!strings.Contains(rows[0].Text, "连续失败：2 次") || !strings.Contains(rows[0].Text, "错误：boom") || !strings.Contains(rows[0].Text, "执行编号：r2-retry") {
		t.Fatalf("重试也失败了应当通知: %s\n%s", titles(rows), rows[0].Text)
	}

	// 静默期内再失败（失联也一样）：不重复
	svc.end(t, db, finishedRun(job, model.RunLost, "r3", now.Add(time.Minute)))
	svc.end(t, db, finishedRun(job, model.RunFailed, "r4", now.Add(time.Minute)))
	if rows := allEvents(t, db); len(rows) != 1 {
		t.Fatalf("静默期内不该重复通知: %s", titles(rows))
	}
	// 过了静默时间还在失败：再报一次，次数是到现在为止全部的
	*now = now.Add(31 * time.Minute)
	svc.end(t, db, finishedRun(job, model.RunFailed, "r5", *now))
	rows = allEvents(t, db)
	if len(rows) != 2 || !strings.Contains(rows[1].Text, "连续失败：5 次") {
		t.Fatalf("过了静默时间应当再报: %s", titles(rows))
	}

	// 第一条发出去了，第二条还没发。任务恢复：没发的那条撤掉，报一条「恢复了」
	if err := db.Model(&model.AlertEvent{}).Where("id = ?", rows[0].ID).Updates(map[string]any{"status": StatusSent, "sent": model.FromTime(*now)}).Error; err != nil {
		t.Fatal(err)
	}
	svc.end(t, db, finishedRun(job, model.RunSuccess, "r-ok", now.Add(time.Minute)))
	rows = allEvents(t, db)
	if len(rows) != 2 || rows[0].Kind != KindFail || !rows[0].Recovered || rows[1].Kind != KindRecover ||
		rows[1].Title != "任务恢复：calc" || rows[1].Status != StatusPending || !strings.Contains(rows[1].Text, "应用：demo\n任务：calc\n失败时间：") {
		t.Fatalf("恢复后的告警记录不对: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}
	// 又失败了：上一次的事已经了结，次数从零数起。第一次不够数，第二次才报
	svc.end(t, db, finishedRun(job, model.RunFailed, "r6", now.Add(time.Minute)))
	svc.end(t, db, finishedRun(job, model.RunFailed, "r7", now.Add(time.Minute)))
	rows = allEvents(t, db)
	if len(rows) != 3 || rows[2].Kind != KindFail || rows[2].Recovered || !strings.Contains(rows[2].Text, "连续失败：2 次") ||
		!strings.Contains(rows[2].Text, "执行编号：r7") {
		t.Fatalf("恢复之后再失败要重新数够次数才报: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}
	// 关掉失败通知：不再记
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 0}); err != nil {
		t.Fatal(err)
	}
	svc.end(t, db, finishedRun(job, model.RunFailed, "r8", now.Add(time.Minute)))
	if rows := allEvents(t, db); len(rows) != 3 {
		t.Fatalf("关掉失败通知之后不该再记: %s", titles(rows))
	}

	// 总开关关了，执行结果连队列都不进；还会重试的失败也不进
	if _, err := svc.Save(ctx, Settings{Enabled: false, FailStreak: 1}); err != nil {
		t.Fatal(err)
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r9", *now), false)
	if len(svc.queue) != 0 {
		t.Fatal("总开关关了之后不该再排进队列")
	}
	if _, err := svc.Save(ctx, Settings{Enabled: true, FailStreak: 1}); err != nil {
		t.Fatal(err)
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r9", *now), true)
	if len(svc.queue) != 0 {
		t.Fatal("还会重试的失败不该现在就排进队列")
	}
	svc.RunFinished(finishedRun(job, model.RunFailed, "r10", *now), false)
	if len(svc.queue) != 1 {
		t.Fatal("不再重试的失败应当排进队列")
	}
}

// 没有在线的执行器时才告警；早就掉线的不算新事；回来了报一条恢复。
func TestExecutorOffline(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	seedJob(t, db, "demo", "calc")
	inst := &model.Instance{App: "demo", Address: "10.0.0.1:9700", Registered: model.FromTime(now.Add(-time.Hour))}
	if err := db.Create(inst).Error; err != nil {
		t.Fatal(err)
	}

	// 最后一次心跳是 5 分钟前：在线期（90 秒）早就过了，又还在「刚才还在线」的范围里 → 报
	db.Model(inst).Update("last_beat", model.FromTime(now.Add(-5*time.Minute)))
	svc.checkOffline(ctx)
	rows := allEvents(t, db)
	if len(rows) != 1 || rows[0].Kind != KindOffline || rows[0].Title != "执行器全部离线：demo" || !strings.Contains(rows[0].Text, "实例：1 个") {
		t.Fatalf("执行器全部掉线应当通知: %s\n%s", titles(rows), rows[0].Text)
	}
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 1 {
		t.Fatalf("静默期内不该重复: %s", titles(rows))
	}
	// 过了静默时间还没回来：再报一次
	*now = now.Add(31 * time.Minute)
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 2 {
		t.Fatalf("一直没回来应当隔一段时间再报: %s", titles(rows))
	}
	// 第一条发出去了。回来了：没发的那条撤掉，记一条恢复
	db.Model(&model.AlertEvent{}).Where("id = ?", rows[0].ID).Updates(map[string]any{"status": StatusSent, "sent": model.FromTime(*now)})
	db.Model(inst).Update("last_beat", model.FromTime(*now))
	svc.checkOffline(ctx)
	rows = allEvents(t, db)
	if len(rows) != 2 || rows[0].Kind != KindOffline || !rows[0].Recovered || rows[1].Kind != KindOnline ||
		rows[1].Title != "执行器恢复在线：demo" || !strings.Contains(rows[1].Text, "掉线时间：") {
		t.Fatalf("执行器回来应当报恢复: %s\n%s", titles(rows), rows[len(rows)-1].Text)
	}

	// 早就掉线的（中心刚启动时库里的旧记录）不算新事；没有启用的任务的应用也不报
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
		t.Fatalf("早就掉线的、没有任务的不该报: %s", titles(rows))
	}
	// 有了启用的任务就报
	seedJob(t, db, "idle", "noop")
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 3 || rows[2].Title != "执行器全部离线：idle" {
		t.Fatalf("有启用的任务、刚掉线的应用应当报: %s", titles(rows))
	}
	// 关掉这一项就不报
	if _, err := svc.Save(ctx, Settings{Enabled: true, ExecutorOffline: false}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Instance{App: "later", Address: "10.0.0.7:9700", LastBeat: model.FromTime(now.Add(-5 * time.Minute))}).Error; err != nil {
		t.Fatal(err)
	}
	seedJob(t, db, "later", "noop")
	svc.checkOffline(ctx)
	if rows := allEvents(t, db); len(rows) != 3 {
		t.Fatalf("关掉「执行器全部离线」之后不该报: %s", titles(rows))
	}
}

// 发送：发到每个启用的渠道；有渠道失败按间隔重试，试够了算发不出去；一个钟头里的条数有上限。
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
	// 还没到点的先不发
	db.Model(&model.AlertEvent{}).Where("id = ?", 1).Update("next_at", model.FromTime(now.Add(time.Minute)))
	svc.flush(ctx)
	if len(good.take()) != 0 {
		t.Fatal("没到点的告警不该发")
	}
	db.Model(&model.AlertEvent{}).Where("id = ?", 1).Update("next_at", model.FromTime(*now))

	svc.flush(ctx)
	var ev model.AlertEvent
	if err := db.First(&ev, 1).Error; err != nil {
		t.Fatal(err)
	}
	if len(good.take()) != 1 || len(flaky.take()) != 1 {
		t.Fatalf("应当发到两个启用的渠道: 企业微信 1 次、钉钉 1 次")
	}
	if ev.Status != StatusSent || ev.Attempts != 1 || !strings.Contains(ev.Error, "钉钉：钉钉没有收下（errcode 93000）") {
		t.Fatalf("企业微信发出去了就算发出去了，钉钉失败记在原因里: %+v", ev)
	}

	// 每个渠道都失败：隔 10 秒、30 秒、1 分、5 分各试一次，之后不再试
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
		t.Fatalf("试了四回都失败应当记成发不出去: 发了 %d 次, %+v", got, second)
	}

	// 一个钟头里最多记 maxPerHour 条
	for i := 0; i < maxPerHour+5; i++ {
		if err := svc.add(ctx, &model.AlertEvent{Kind: KindFail, Subject: "job:3", Title: "任务失败：other"}); err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	db.Model(&model.AlertEvent{}).Count(&n)
	if n != maxPerHour {
		t.Fatalf("一个钟头里最多记 %d 条，现在 %d 条", maxPerHour, n)
	}
}

// 列告警：新的在前，可以按状态、类型、时间范围筛。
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
		t.Fatalf("应当新的在前: %v, %d, %v", list, total, err)
	}
	for status, want := range map[string]int64{StatusPending: 1, StatusFailed: 1, StatusSent: 1} {
		if _, total, _ = svc.Events(ctx, EventFilter{Status: status}, 1, 10); total != want {
			t.Errorf("按状态 %s 筛不对: %d", status, total)
		}
	}
	// 三条各隔一秒：从第 1 秒（含）到第 2 秒（不含）只有中间那一条
	range1 := EventFilter{From: model.FromTime(start.Add(time.Second)), To: model.FromTime(start.Add(2 * time.Second))}
	if _, total, _ = svc.Events(ctx, range1, 1, 10); total != 1 {
		t.Errorf("按时间范围筛不对: %d", total)
	}
	if _, total, _ = svc.Events(ctx, EventFilter{Kind: KindRecover}, 1, 10); total != 1 {
		t.Errorf("按类型筛不对: %d", total)
	}
}

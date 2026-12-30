package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Message 是要发出去的一条通知。Text 是纯文本，一行一项。
type Message struct {
	Title string
	Text  string
	OK    bool           // 好消息（恢复了）：卡片的标题栏用绿色
	At    time.Time      // 发出的时刻
	Loc   *time.Location // 末尾的时刻按哪个时区写；nil 按中心自己的时区
}

var httpClient = &http.Client{Timeout: 10 * time.Second}

// maxText 是正文的上限（按字符数）：机器人的消息有长度限制，太长的错误只留前面一段。
const maxText = 1500

func (m Message) mark() string {
	if m.OK {
		return "✅"
	}
	return "🚨"
}

func (m Message) footer() string {
	if m.At.IsZero() {
		return "job-center"
	}
	loc := m.Loc
	if loc == nil {
		loc = time.Local
	}
	return "job-center · " + m.At.In(loc).Format("2006-01-02 15:04:05")
}

func (m Message) text() string {
	r := []rune(m.Text)
	if len(r) <= maxText {
		return m.Text
	}
	return string(r[:maxText]) + "…"
}

// Send 往 channel（wecom、feishu、dingtalk、email 之一）发一条消息。发不出去时返回的原因是给人看的。
func (s Settings) Send(ctx context.Context, client *http.Client, channel string, m Message) error {
	switch channel {
	case ChannelWeCom:
		return s.WeCom.sendWeCom(ctx, client, m)
	case ChannelFeishu:
		return s.Feishu.sendFeishu(ctx, client, m)
	case ChannelDingTalk:
		return s.DingTalk.sendDingTalk(ctx, client, m)
	case ChannelEmail:
		return s.Email.sendMail(ctx, m)
	}
	return fmt.Errorf("没有 %s 这个渠道", channel)
}

// sendWeCom 发到企业微信的群机器人。机器人收到 markdown，限 4096 字节，超出的部分不显示。
func (b Bot) sendWeCom(ctx context.Context, client *http.Client, m Message) error {
	body := map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"content": fmt.Sprintf("## %s %s\n\n%s\n\n> %s", m.mark(), m.Title, m.text(), m.footer()),
		},
	}
	var reply struct {
		Code int    `json:"errcode"`
		Msg  string `json:"errmsg"`
	}
	if err := postJSON(ctx, client, b.Webhook, body, &reply); err != nil {
		return err
	}
	if reply.Code != 0 {
		return fmt.Errorf("企业微信没有收下（errcode %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// sendDingTalk 发到钉钉的群机器人。开了「加签」的机器人要带上时间戳和签名。
func (b Bot) sendDingTalk(ctx context.Context, client *http.Client, m Message) error {
	body := map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"title": fmt.Sprintf("%s %s", m.mark(), m.Title),
			"text":  fmt.Sprintf("#### %s %s\n\n%s\n\n> %s", m.mark(), m.Title, m.text(), m.footer()),
		},
	}
	link := b.Webhook
	if b.Secret != "" {
		ts := time.Now().UnixMilli()
		mac := hmac.New(sha256.New, []byte(b.Secret))
		mac.Write([]byte(fmt.Sprintf("%d\n%s", ts, b.Secret)))
		link += "&timestamp=" + strconv.FormatInt(ts, 10) + "&sign=" + url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	var reply struct {
		Code int    `json:"errcode"`
		Msg  string `json:"errmsg"`
	}
	if err := postJSON(ctx, client, link, body, &reply); err != nil {
		return err
	}
	if reply.Code != 0 {
		return fmt.Errorf("钉钉没有收下（errcode %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// feishuSign 是飞书机器人的签名：以「时间戳\n密钥」为密钥、空串为内容算 HMAC-SHA256，再 base64。
func feishuSign(secret string, at time.Time) (timestamp, sign string) {
	ts := at.Unix()
	mac := hmac.New(sha256.New, []byte(fmt.Sprintf("%d\n%s", ts, secret)))
	return strconv.FormatInt(ts, 10), base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// sendFeishu 发到飞书（Lark）的群机器人，是一条卡片。开了「签名校验」的机器人要带上时间戳和签名。
func (b Bot) sendFeishu(ctx context.Context, client *http.Client, m Message) error {
	color := "red"
	if m.OK {
		color = "green"
	}
	body := map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"header": map[string]any{
				"title":    map[string]string{"tag": "plain_text", "content": fmt.Sprintf("%s %s", m.mark(), m.Title)},
				"template": color,
			},
			"elements": []any{
				map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": m.text()}},
				map[string]string{"tag": "hr"},
				map[string]any{"tag": "note", "elements": []any{map[string]string{"tag": "plain_text", "content": m.footer()}}},
			},
		},
	}
	if b.Secret != "" {
		body["timestamp"], body["sign"] = feishuSign(b.Secret, time.Now())
	}
	var reply struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := postJSON(ctx, client, b.Webhook, body, &reply); err != nil {
		return err
	}
	if reply.Code != 0 {
		return fmt.Errorf("飞书没有收下（code %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// postJSON 发一个 POST，把回的 JSON 读进 out。状态码不是 200、或者回的不是 JSON，都算发不出去。
func postJSON(ctx context.Context, client *http.Client, link string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, link, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("地址不对：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连不上：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("返回了 HTTP %d：%s", resp.StatusCode, snippet(raw))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("返回的内容看不懂：%s", snippet(raw))
	}
	return nil
}

// snippet 是给人在原因里看的一小段。
func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	if s == "" {
		return "（没有内容）"
	}
	return s
}

// plainAuth 是明文登录。标准库的 PlainAuth 在不加密的连接上会拒绝发送密码，这里连上的是部署的人自己选的不加密的中继，
// 所以把这条限制去掉。
type plainAuth struct {
	smtp.Auth
}

func (a plainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	return a.Auth.Start(&smtp.ServerInfo{Name: server.Name, TLS: true, Auth: server.Auth})
}

// tlsClientConfig 是连 SMTP 时的 TLS 设置（按主机名校验证书）。测试里换成认测试证书的。
var tlsClientConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host} }

// sendMail 用 SMTP 发一封纯文本邮件。
func (e Email) sendMail(ctx context.Context, m Message) error {
	from := e.From
	if from == "" {
		from = e.User
	}
	subject := "【调度中心告警】" + m.Title
	if m.OK {
		subject = "【调度中心】" + m.Title
	}
	msg := mailMessage(from, e.Recipients, subject, m.text()+"\n\n-- \n"+m.footer(), m.At)

	host := e.Host
	addr := net.JoinHostPort(host, strconv.Itoa(e.Port))
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if e.Encryption == EncryptSSL {
		conn, err = tls.DialWithDialer(&dialer, "tcp", addr, tlsClientConfig(host))
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连不上 %s：%w", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer c.Close()
	if e.Encryption == EncryptStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%s 不支持 STARTTLS：换成 SSL 的端口（一般是 465），或者把加密方式改成 none", addr)
		}
		if err := c.StartTLS(tlsClientConfig(host)); err != nil {
			return fmt.Errorf("升级成 TLS 失败：%w", err)
		}
	}
	if ok, _ := c.Extension("AUTH"); ok {
		if err := c.Auth(plainAuth{smtp.PlainAuth("", e.User, e.Password, host)}); err != nil {
			return fmt.Errorf("登录失败（账号或者密码、授权码不对）：%w", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("发件人 %s 被拒：%w", from, err)
	}
	for _, to := range e.Recipients {
		if err := c.Rcpt(to); err != nil {
			return fmt.Errorf("收件人 %s 被拒：%w", to, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// mailMessage 拼出一封邮件：发件人、收件人、主题（中文按 RFC 2047 编码）、纯文本正文（base64）。
func mailMessage(from string, to []string, subject, body string, at time.Time) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", (&mail.Address{Name: "job-center", Address: from}).String())
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", subject))
	if at.IsZero() {
		at = time.Now()
	}
	fmt.Fprintf(&b, "Date: %s\r\n", at.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}

package alert

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Mail 是待发送的一封邮件。HTML 为空且没有附件时为纯文本邮件；否则为 multipart/mixed，
// 其中正文为 multipart/alternative（纯文本在前、HTML 在后，由邮件客户端选择显示其一），附件各占一部分。
type Mail struct {
	Subject     string       // 主题；中文按 RFC 2047 编码
	Text        string       // 纯文本正文
	HTML        string       // HTML 正文；为空时不包含该部分
	Attachments []Attachment // 附件，按顺序排列
	At          time.Time    // 发送时刻，写入 Date 头；零值取当前时间
}

// Attachment 是邮件的一个附件。
type Attachment struct {
	Name string // 文件名；含中文时按 RFC 2231 和 RFC 2047 编码
	Data []byte // 内容
}

// attachmentTypes 是按扩展名确定的附件类型；未列出的扩展名按二进制流处理。
var attachmentTypes = map[string]string{
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pdf":  "application/pdf",
	".png":  "image/png",
	".zip":  "application/zip",
	".csv":  "text/csv; charset=UTF-8",
	".txt":  "text/plain; charset=UTF-8",
	".html": "text/html; charset=UTF-8",
}

// SendMail 用 email 的 SMTP 账号向 to 发送 m。连接、加密、登录的流程与告警邮件相同。
func SendMail(ctx context.Context, email Email, to []string, m Mail) error {
	if len(to) == 0 {
		return errors.New("收件人为空：请填写收件人")
	}
	from := email.From
	if from == "" {
		from = email.User
	}
	return smtpSend(ctx, email, from, to, mailMIME(from, to, m))
}

// sendError 是发送失败的错误：reason 是给人看的原因，err 是原始报错（写日志用）。
// 邮件和 Webhook 共用。控制台只显示 reason（见 Reason）：原始报错是协议细节，还带着 SMTP 服务器地址、带 key 的 Webhook 地址。
type sendError struct {
	reason string
	err    error
}

func (e *sendError) Error() string { return e.reason + "：" + e.err.Error() }

func (e *sendError) Unwrap() error { return e.err }

// smtpSend 连接 e 指定的 SMTP 服务器并投递完整的邮件 msg：SSL 端口直接建立 TLS 连接，STARTTLS 端口在 EHLO 后升级；
// 服务器支持 AUTH 时以 PLAIN 登录。单次连接的全部读写限时 30 秒。
func smtpSend(ctx context.Context, e Email, from string, to []string, msg []byte) error {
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
		return &sendError{"连接 SMTP 服务器失败", err}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return &sendError{"连接 SMTP 服务器失败", err}
	}
	defer c.Close()
	if e.Encryption == EncryptStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%s 不支持 STARTTLS：请改用 SSL 端口（通常为 465），或将加密方式改为 none", addr)
		}
		if err := c.StartTLS(tlsClientConfig(host)); err != nil {
			return &sendError{"TLS 升级失败", err}
		}
	}
	if ok, _ := c.Extension("AUTH"); ok {
		if err := c.Auth(plainAuth{smtp.PlainAuth("", e.User, e.Password, host)}); err != nil {
			return &sendError{"登录失败（账号、密码或授权码不正确）", err}
		}
	}
	if err := c.Mail(from); err != nil {
		return &sendError{"发件人 " + from + " 被拒绝", err}
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return &sendError{"收件人 " + rcpt + " 被拒绝", err}
		}
	}
	w, err := c.Data()
	if err != nil {
		return &sendError{"发送邮件失败", err}
	}
	if _, err := w.Write(msg); err != nil {
		return &sendError{"发送邮件失败", err}
	}
	if err := w.Close(); err != nil {
		return &sendError{"发送邮件失败", err}
	}
	if err := c.Quit(); err != nil {
		return &sendError{"发送邮件失败", err}
	}
	return nil
}

// plainAuth 是明文登录。标准库的 PlainAuth 在未加密的连接上拒绝发送密码；此处连接的是部署时选择的不加密的中继，
// 因此去除该限制。
type plainAuth struct {
	smtp.Auth
}

func (a plainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	return a.Auth.Start(&smtp.ServerInfo{Name: server.Name, TLS: true, Auth: server.Auth})
}

// tlsClientConfig 返回连接 SMTP 时的 TLS 配置（按主机名校验证书）。测试中替换为信任测试证书的配置。
var tlsClientConfig = func(host string) *tls.Config { return &tls.Config{ServerName: host} }

// mailMIME 生成完整的邮件内容（以 CRLF 换行）：发件人、收件人、主题、日期、MIME 正文。
// 没有 HTML 和附件时只有 text/plain 一部分；正文与附件均为 base64 编码，每行 76 个字符。
func mailMIME(from string, to []string, m Mail) []byte {
	at := m.At
	if at.IsZero() {
		at = time.Now()
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", (&mail.Address{Name: "job-center", Address: from}).String())
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", m.Subject))
	fmt.Fprintf(&b, "Date: %s\r\n", at.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	if m.HTML == "" && len(m.Attachments) == 0 {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		writeBase64(&b, []byte(m.Text))
		return b.Bytes()
	}

	mixed := boundary()
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mixed)
	if m.HTML != "" {
		alt := boundary()
		fmt.Fprintf(&b, "--%s\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", mixed, alt)
		writePart(&b, alt, "text/plain; charset=UTF-8", "", []byte(m.Text))
		writePart(&b, alt, "text/html; charset=UTF-8", "", []byte(m.HTML))
		fmt.Fprintf(&b, "--%s--\r\n", alt)
	} else {
		writePart(&b, mixed, "text/plain; charset=UTF-8", "", []byte(m.Text))
	}
	for _, a := range m.Attachments {
		writePart(&b, mixed, attachmentType(a.Name), attachmentDisposition(a.Name), a.Data)
	}
	fmt.Fprintf(&b, "--%s--\r\n", mixed)
	return b.Bytes()
}

// writePart 写入 MIME 的一个部分：类型、可选的附加头（如 Content-Disposition）和 base64 编码的正文。
func writePart(b *bytes.Buffer, boundary, contentType, extra string, body []byte) {
	fmt.Fprintf(b, "--%s\r\nContent-Type: %s\r\nContent-Transfer-Encoding: base64\r\n", boundary, contentType)
	if extra != "" {
		b.WriteString(extra)
	}
	b.WriteString("\r\n")
	writeBase64(b, body)
}

// base76 将 base64 编码结果按每行 76 个字符写入，行尾为 CRLF。
type base76 struct {
	b *bytes.Buffer
	n int // 当前行已写入的字符数
}

func (w *base76) Write(p []byte) (int, error) {
	for _, c := range p {
		if w.n == 76 {
			w.b.WriteString("\r\n")
			w.n = 0
		}
		w.b.WriteByte(c)
		w.n++
	}
	return len(p), nil
}

// writeBase64 将 data 以 base64 编码写入 b，末尾带 CRLF。
func writeBase64(b *bytes.Buffer, data []byte) {
	w := &base76{b: b}
	enc := base64.NewEncoder(base64.StdEncoding, w)
	_, _ = enc.Write(data)
	_ = enc.Close()
	b.WriteString("\r\n")
}

// boundary 生成 MIME 分隔线：随机的十六进制串，两侧以「=-」「-=」包围，不会出现在正文或 base64 编码的内容中。
func boundary() string {
	var p [16]byte
	_, _ = rand.Read(p[:])
	return "=-" + hex.EncodeToString(p[:]) + "-="
}

// attachmentType 按附件名的扩展名返回内容类型。
func attachmentType(name string) string {
	if t, ok := attachmentTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

// attachmentDisposition 生成附件的 Content-Disposition 头。名称全为 ASCII 时直接使用；含其他字符时同时给出
// filename（RFC 2047 编码，供不支持 RFC 2231 的客户端使用）和 filename*（RFC 2231 编码，支持的客户端优先采用）。
func attachmentDisposition(name string) string {
	if isASCII(name) {
		return fmt.Sprintf("Content-Disposition: attachment; filename=%q\r\n", name)
	}
	return fmt.Sprintf("Content-Disposition: attachment; filename=%q; filename*=UTF-8''%s\r\n",
		mime.BEncoding.Encode("UTF-8", name), encode2231(name))
}

// isASCII 判断名称的每个字节是否均为可打印的 ASCII 字符。
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 {
			return false
		}
	}
	return true
}

// encode2231 按 RFC 2231 的 ext-value 编码附件名：仅保留 attribute-char，其余字节以 %XX 表示。
func encode2231(s string) string {
	const allowed = "!#$&+-.^_`~'"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(allowed, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

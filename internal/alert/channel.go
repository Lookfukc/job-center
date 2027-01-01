package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Message 是待发送的一条通知。Text 为纯文本，一行一项。
type Message struct {
	Title string
	Text  string
	OK    bool           // 恢复类通知：卡片标题栏显示为绿色
	At    time.Time      // 发送时刻
	Loc   *time.Location // 末尾时刻使用的时区；nil 时使用中心自身的时区
}

var httpClient = &http.Client{Timeout: 10 * time.Second}

// maxText 是正文的字符数上限：群机器人的消息有长度限制，过长的内容仅保留前面一段。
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

// Send 向 channel（wecom、feishu、dingtalk、email 之一）发送一条消息。发送失败时返回的错误信息供用户查看。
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
	return fmt.Errorf("不支持的告警渠道：%s", channel)
}

// sendWeCom 发送到企业微信群机器人。机器人接收 markdown，上限 4096 字节，超出部分不显示。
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
		return fmt.Errorf("企业微信返回错误码（errcode %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// sendDingTalk 发送至钉钉群机器人。启用「加签」的机器人须附带时间戳和签名。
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
		return fmt.Errorf("钉钉返回错误码（errcode %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// feishuSign 计算飞书机器人的签名：以「时间戳\n密钥」为密钥、空串为内容计算 HMAC-SHA256，再进行 base64 编码。
func feishuSign(secret string, at time.Time) (timestamp, sign string) {
	ts := at.Unix()
	mac := hmac.New(sha256.New, []byte(fmt.Sprintf("%d\n%s", ts, secret)))
	return strconv.FormatInt(ts, 10), base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// sendFeishu 发送至飞书（Lark）群机器人，消息为卡片。启用「签名校验」的机器人须附带时间戳和签名。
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
		return fmt.Errorf("飞书返回错误码（code %d）：%s", reply.Code, reply.Msg)
	}
	return nil
}

// postJSON 发送 POST 请求，并将响应的 JSON 解析到 out。状态码非 200 或响应不是 JSON 时返回错误。
func postJSON(ctx context.Context, client *http.Client, link string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, link, bytes.NewReader(data))
	if err != nil {
		// 原始报错里带着完整的请求地址，其中有 Webhook 的 key：只给人看原因，原始报错进日志
		return &sendError{"请求地址不正确", err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// http.Client 的报错带完整请求地址，其中有 Webhook 的 key：只保留底层的原因
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return &sendError{"无法连接", err}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("返回 HTTP 状态码 %d：%s", resp.StatusCode, snippet(raw))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("响应内容不是合法的 JSON：%s", snippet(raw))
	}
	return nil
}

// snippet 返回供错误信息展示的一小段内容。
func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	if s == "" {
		return "（无内容）"
	}
	return s
}

// sendMail 通过 SMTP 向告警设置中的收件人发送纯文本的告警邮件：主题为「【调度中心告警】」或「【调度中心】」加标题，
// 正文为通知内容加落款。
func (e Email) sendMail(ctx context.Context, m Message) error {
	subject := "【调度中心告警】" + m.Title
	if m.OK {
		subject = "【调度中心】" + m.Title
	}
	return SendMail(ctx, e, e.Recipients, Mail{Subject: subject, Text: m.text() + "\n\n-- \n" + m.footer(), At: m.At})
}

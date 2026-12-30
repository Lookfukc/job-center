// Package alert 做告警：任务连续失败、应用的执行器全部掉线时，往企业微信、飞书、钉钉的群机器人或者邮箱里发通知，
// 恢复了再发一条。
//
// 告警设置整个中心一份，存在库里的 alert_settings 表里，在控制台的「告警设置」页上改。
// 出了事先记一条到 alert_events（待发送），由主实例每隔几秒发一轮；静默期内同一件事不重复发。
package alert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// 四个渠道的名字。
const (
	ChannelWeCom    = "wecom"
	ChannelFeishu   = "feishu"
	ChannelDingTalk = "dingtalk"
	ChannelEmail    = "email"
)

// 邮件的三种加密方式。
const (
	EncryptSSL      = "ssl"      // 一连上就是 TLS，一般是 465 端口
	EncryptStartTLS = "starttls" // 连上之后再升级成 TLS，一般是 587 端口
	EncryptNone     = "none"     // 不加密。只在可信的内网里、发信中继不要求加密时用
)

// DefaultSilenceMinutes 是静默时间的默认值：同一件事通知过之后 30 分钟内不再重复通知。
const DefaultSilenceMinutes = 30

// Bot 是一个群机器人：Webhook 地址，外加可选的签名密钥（飞书叫「签名校验」，钉钉叫「加签」）。
type Bot struct {
	Enabled   bool   `json:"enabled"`
	Webhook   string `json:"webhook"`
	Secret    string `json:"secret"` // 读出来时是空的，由 SecretSet 说明库里有没有
	SecretSet bool   `json:"secretSet"`
}

// Email 是用邮箱发通知时要的东西：一个能发信的 SMTP 账号，和收件人。
type Email struct {
	Enabled     bool     `json:"enabled"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Encryption  string   `json:"encryption"` // ssl、starttls、none，见上面的常量
	User        string   `json:"user"`       // 登录 SMTP 的账号
	Password    string   `json:"password"`   // 密码或者授权码。读出来时是空的，由 PasswordSet 说明库里有没有
	PasswordSet bool     `json:"passwordSet"`
	From        string   `json:"from"` // 发件人地址，不写就是登录账号
	Recipients  []string `json:"recipients"`
}

// Settings 是「告警设置」页上的全部内容。
type Settings struct {
	Enabled         bool `json:"enabled"`         // 总开关
	FailStreak      int  `json:"failStreak"`      // 任务连续失败几次才通知：1 是第一次失败就通知，0 是失败不通知
	ExecutorOffline bool `json:"executorOffline"` // 应用的执行器全部掉线时通知
	SilenceMinutes  int  `json:"silenceMinutes"`  // 同一件事通知过之后，多少分钟内不再重复通知

	WeCom    Bot   `json:"wecom"`
	Feishu   Bot   `json:"feishu"`
	DingTalk Bot   `json:"dingtalk"`
	Email    Email `json:"email"`

	UpdatedAt model.Time `json:"updatedAt,omitempty"` // 最近一次保存的时刻，只读
}

// Default 是还没保存过时的设置：开启、第一次失败就通知、执行器全部掉线也通知、静默 30 分钟，渠道都没填。
func Default() Settings {
	return Settings{Enabled: true, FailStreak: 1, ExecutorOffline: true, SilenceMinutes: DefaultSilenceMinutes}
}

// Silence 是静默时间。
func (s Settings) Silence() time.Duration {
	return time.Duration(s.SilenceMinutes) * time.Minute
}

// Channels 返回启用着的渠道，顺序固定。
func (s Settings) Channels() []string {
	out := make([]string, 0, 4)
	for _, c := range []struct {
		name string
		on   bool
	}{{ChannelWeCom, s.WeCom.Enabled}, {ChannelFeishu, s.Feishu.Enabled}, {ChannelDingTalk, s.DingTalk.Enabled}, {ChannelEmail, s.Email.Enabled}} {
		if c.on {
			out = append(out, c.name)
		}
	}
	return out
}

// View 是给页面看的设置：密钥和密码不回传，只说明库里有没有。
func (s Settings) View() Settings {
	v := s
	mask := func(b *Bot) {
		b.SecretSet = b.Secret != ""
		b.Secret = ""
	}
	mask(&v.WeCom)
	mask(&v.Feishu)
	mask(&v.DingTalk)
	v.Email.PasswordSet = v.Email.Password != ""
	v.Email.Password = ""
	return v
}

// Normalize 填上没写的默认值，去掉首尾空白。
func (s Settings) Normalize() Settings {
	if s.SilenceMinutes <= 0 {
		s.SilenceMinutes = DefaultSilenceMinutes
	}
	if s.FailStreak < 0 {
		s.FailStreak = 0
	}
	clean := func(b *Bot) {
		b.Webhook = strings.TrimSpace(b.Webhook)
		b.Secret = strings.TrimSpace(b.Secret)
	}
	clean(&s.WeCom)
	clean(&s.Feishu)
	clean(&s.DingTalk)

	e := &s.Email
	e.Host = strings.TrimSpace(e.Host)
	e.User = strings.TrimSpace(e.User)
	e.Password = strings.TrimSpace(e.Password)
	e.From = strings.TrimSpace(e.From)
	if e.Port == 0 {
		switch e.Encryption {
		case EncryptSSL:
			e.Port = 465
		case EncryptNone:
			e.Port = 25
		default:
			e.Port = 587
		}
	}
	if e.Encryption == "" {
		if e.Port == 465 {
			e.Encryption = EncryptSSL
		} else {
			e.Encryption = EncryptStartTLS
		}
	}
	recipients := make([]string, 0, len(e.Recipients))
	for _, r := range e.Recipients {
		if r = strings.TrimSpace(r); r != "" {
			recipients = append(recipients, r)
		}
	}
	e.Recipients = recipients
	return s
}

var webhookPrefixes = map[string][]string{
	ChannelWeCom:    {"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="},
	ChannelFeishu:   {"https://open.feishu.cn/open-apis/bot/v2/hook/", "https://open.larksuite.com/open-apis/bot/v2/hook/"},
	ChannelDingTalk: {"https://oapi.dingtalk.com/robot/send?access_token="},
}

// Validate 检查各项能不能用：启用的渠道要填全，地址要是对应平台的。
func (s Settings) Validate() error {
	if s.FailStreak > 100 {
		return apperr.BadRequest("failStreak 要在 0 到 100 之间")
	}
	if s.SilenceMinutes > 7*24*60 {
		return apperr.BadRequest("silenceMinutes 不能超过 10080（一个星期）")
	}
	for _, c := range []struct {
		channel string
		bot     Bot
	}{{ChannelWeCom, s.WeCom}, {ChannelFeishu, s.Feishu}, {ChannelDingTalk, s.DingTalk}} {
		if err := s.checkBot(c.channel, c.bot); err != nil {
			return err
		}
	}
	if s.Email.Enabled {
		if err := s.checkEmail(s.Email); err != nil {
			return err
		}
	}
	return nil
}

// Check 检查 channel 这一个渠道（不管有没有启用）填得对不对。页面上试发之前用它。
func (s Settings) Check(channel string) error {
	switch channel {
	case ChannelEmail:
		return s.checkEmail(s.Email)
	case ChannelWeCom, ChannelFeishu, ChannelDingTalk:
		var bot Bot
		switch channel {
		case ChannelWeCom:
			bot = s.WeCom
		case ChannelFeishu:
			bot = s.Feishu
		default:
			bot = s.DingTalk
		}
		if strings.TrimSpace(bot.Webhook) == "" {
			return apperr.BadRequest("%s的 Webhook 地址没填：在群机器人的设置里复制", botName(channel))
		}
		return s.checkBot(channel, bot)
	}
	return apperr.BadRequest("没有 %s 这个渠道", channel)
}

func botName(channel string) string {
	switch channel {
	case ChannelWeCom:
		return "企业微信"
	case ChannelFeishu:
		return "飞书"
	case ChannelDingTalk:
		return "钉钉"
	case ChannelEmail:
		return "邮件"
	}
	return channel
}

func (s Settings) checkBot(channel string, b Bot) error {
	u := strings.ToLower(strings.TrimSpace(b.Webhook))
	if u == "" {
		if b.Enabled {
			return apperr.BadRequest("%s的 Webhook 地址没填：在群机器人的设置里复制", botName(channel))
		}
		return nil
	}
	for _, prefix := range webhookPrefixes[channel] {
		if strings.HasPrefix(u, prefix) {
			return nil
		}
	}
	return apperr.BadRequest("%s的 Webhook 地址不对：要以 %s 开头", botName(channel), webhookPrefixes[channel][0])
}

func (s Settings) checkEmail(e Email) error {
	name := botName(ChannelEmail)
	if e.Host == "" {
		return apperr.BadRequest("%s的 SMTP 服务器没填，比如 smtp.qq.com", name)
	}
	if e.Port < 1 || e.Port > 65535 {
		return apperr.BadRequest("%s的端口不对：%d", name, e.Port)
	}
	switch e.Encryption {
	case EncryptSSL, EncryptStartTLS, EncryptNone:
	default:
		return apperr.BadRequest("%s的加密方式只能是 ssl、starttls 或者 none", name)
	}
	if e.User == "" {
		return apperr.BadRequest("%s的登录账号没填", name)
	}
	if e.Password == "" {
		return apperr.BadRequest("%s的密码（授权码）没填", name)
	}
	if e.From != "" {
		if _, err := mail.ParseAddress(e.From); err != nil {
			return apperr.BadRequest("%s的发件人地址不对：%s", name, e.From)
		}
	}
	if len(e.Recipients) == 0 {
		return apperr.BadRequest("%s至少要有一个收件人", name)
	}
	for _, r := range e.Recipients {
		addr, err := mail.ParseAddress(r)
		if err != nil || addr.Address != r {
			return apperr.BadRequest("%s的收件人不对：%s（写成 name@example.com 这样）", name, r)
		}
	}
	return nil
}

// merge 把页面没重填的密钥和密码换成库里原来的：留空表示不改。换了地址或者账号的就不沿用。
func (s *Settings) mergeSecrets(old Settings) {
	keep := func(cur, prev Bot) Bot {
		if cur.Secret == "" && cur.Webhook == prev.Webhook {
			cur.Secret = prev.Secret
		}
		return cur
	}
	s.WeCom = keep(s.WeCom, old.WeCom)
	s.Feishu = keep(s.Feishu, old.Feishu)
	s.DingTalk = keep(s.DingTalk, old.DingTalk)
	if s.Email.Password == "" && s.Email.Host == old.Email.Host && s.Email.User == old.Email.User {
		s.Email.Password = old.Email.Password
	}
}

// load 读库里的设置；还没保存过就是默认值。
func (s *Service) load(ctx context.Context) (Settings, error) {
	var row model.AlertSetting
	err := s.db.WithContext(ctx).First(&row, 1).Error
	if isMissing(err) {
		return Default(), nil
	}
	if err != nil {
		return Default(), err
	}
	var st Settings
	if err := json.Unmarshal([]byte(row.Value), &st); err != nil {
		return Default(), fmt.Errorf("告警设置读不出来: %w", err)
	}
	st.UpdatedAt = row.Updated
	return st.Normalize(), nil
}

func isMissing(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

// Settings 返回现在的设置（内存里缓存的那份，每隔一分钟和每次保存之后更新）。
func (s *Service) Settings() Settings {
	if st := s.cache.Load(); st != nil {
		return *st
	}
	return Default()
}

// Save 存下设置并返回存好的那份（密钥和密码已经换回真值）。密钥和密码留空表示不改。
func (s *Service) Save(ctx context.Context, in Settings) (Settings, error) {
	old, err := s.load(ctx)
	if err != nil {
		return Settings{}, err
	}
	in = in.Normalize()
	in.UpdatedAt = model.Time{}
	in.mergeSecrets(old)
	if err := in.Validate(); err != nil {
		return Settings{}, err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return Settings{}, err
	}
	in.UpdatedAt = model.FromTime(s.now())
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.AlertSetting{
		ID: 1, Value: string(data), Updated: in.UpdatedAt,
	})
	if res.Error != nil {
		return Settings{}, res.Error
	}
	stored := in
	s.cache.Store(&stored)
	s.log.Info("保存了告警设置", "enabled", in.Enabled, "failStreak", in.FailStreak, "channels", strings.Join(in.Channels(), ","))
	return in, nil
}

// Test 按给定的设置往 channel 发一条测试消息，看这个渠道通不通。密钥和密码留空时用库里存的。
func (s *Service) Test(ctx context.Context, in Settings, channel string) error {
	old, err := s.load(ctx)
	if err != nil {
		return err
	}
	in = in.Normalize()
	in.mergeSecrets(old)
	if err := in.Check(channel); err != nil {
		return err
	}
	now := s.now()
	msg := Message{Title: "测试消息", Text: "收到这一条，说明 job-center 的告警通知能发到这里。", OK: true, At: now}
	if err := in.Send(ctx, s.client, channel, msg); err != nil {
		return apperr.BadRequest("发送失败：%s", err.Error())
	}
	s.log.Info("告警测试消息已发送", "channel", channel)
	return nil
}

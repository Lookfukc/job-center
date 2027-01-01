// Package alert 负责告警：任务连续失败、应用的执行器全部离线时，向企业微信、飞书、钉钉的群机器人或邮箱发送通知，
// 恢复后再发送一条恢复通知。
//
// 告警设置整个中心仅一份，存储在 alert_settings 表中，在控制台「告警设置」页修改。
// 发生异常时先向 alert_events 写入一条记录（待发送），由主实例每隔数秒发送一轮；静默期内同一对象不重复发送。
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

// 四个渠道的名称
const (
	ChannelWeCom    = "wecom"
	ChannelFeishu   = "feishu"
	ChannelDingTalk = "dingtalk"
	ChannelEmail    = "email"
)

// 邮件的三种加密方式
const (
	EncryptSSL      = "ssl"      // 建立连接即使用 TLS，通常为 465 端口
	EncryptStartTLS = "starttls" // 建立连接后升级为 TLS，通常为 587 端口
	EncryptNone     = "none"     // 不加密，仅在可信内网且发信中继不要求加密时使用
)

// DefaultSilenceMinutes 是静默时间的默认值：同一对象通知过之后 30 分钟内不再重复通知。
const DefaultSilenceMinutes = 30

// Bot 是一个群机器人：Webhook 地址及可选的签名密钥（飞书称「签名校验」，钉钉称「加签」）。
type Bot struct {
	Enabled   bool   `json:"enabled"`
	Webhook   string `json:"webhook"`
	Secret    string `json:"secret"` // 读取时为空，由 SecretSet 表示库中是否已设置
	SecretSet bool   `json:"secretSet"`
}

// Email 是通过邮箱发送通知所需的配置：可发信的 SMTP 账号和收件人。
type Email struct {
	Enabled     bool     `json:"enabled"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Encryption  string   `json:"encryption"` // ssl、starttls、none，见上述常量
	User        string   `json:"user"`       // SMTP 登录账号
	Password    string   `json:"password"`   // 密码或授权码，读取时为空，由 PasswordSet 表示库中是否已设置
	PasswordSet bool     `json:"passwordSet"`
	From        string   `json:"from"` // 发件人地址，未设置时使用登录账号
	Recipients  []string `json:"recipients"`
}

// Settings 是「告警设置」页的全部设置。
type Settings struct {
	Enabled         bool `json:"enabled"`         // 总开关
	FailStreak      int  `json:"failStreak"`      // 触发通知所需的任务连续失败次数：1 表示首次失败即通知，0 表示失败不通知
	ExecutorOffline bool `json:"executorOffline"` // 应用的执行器全部离线时通知
	SilenceMinutes  int  `json:"silenceMinutes"`  // 同一对象通知后不再重复通知的分钟数

	WeCom    Bot   `json:"wecom"`
	Feishu   Bot   `json:"feishu"`
	DingTalk Bot   `json:"dingtalk"`
	Email    Email `json:"email"`

	UpdatedAt model.Time `json:"updatedAt,omitempty"` // 最近一次保存的时刻，只读
}

// Default 是尚未保存时的默认设置：开启、首次失败即通知、执行器全部离线时通知、静默 30 分钟，渠道均未填写。
func Default() Settings {
	return Settings{Enabled: true, FailStreak: 1, ExecutorOffline: true, SilenceMinutes: DefaultSilenceMinutes}
}

// Silence 返回静默时长。
func (s Settings) Silence() time.Duration {
	return time.Duration(s.SilenceMinutes) * time.Minute
}

// Channels 返回已启用的渠道，顺序固定。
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

// View 返回供控制台使用的设置：密钥和密码不回传，仅由 SecretSet、PasswordSet 表示数据库中是否已设置。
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

// MaskedWebhooks 返回三个机器人的 Webhook 地址打码后的设置：只保留能认出渠道的平台地址，其后的 key 以 **** 代替。
// Webhook 地址即凭据，得到地址就能往群里发消息：普通用户查看设置、写操作日志时用它，整串只有管理员可见。
func (s Settings) MaskedWebhooks() Settings {
	s.WeCom.Webhook = maskWebhook(ChannelWeCom, s.WeCom.Webhook)
	s.Feishu.Webhook = maskWebhook(ChannelFeishu, s.Feishu.Webhook)
	s.DingTalk.Webhook = maskWebhook(ChannelDingTalk, s.DingTalk.Webhook)
	return s
}

// maskWebhook 把 Webhook 地址中平台地址之后的部分换成 ****。地址为空时仍为空；不是该平台的地址时整体打码。
func maskWebhook(channel, hook string) string {
	if hook == "" {
		return ""
	}
	for _, prefix := range webhookPrefixes[channel] {
		if len(hook) >= len(prefix) && strings.EqualFold(hook[:len(prefix)], prefix) {
			return hook[:len(prefix)] + "****"
		}
	}
	return "****"
}

// Normalize 为未填写的项填充默认值，并去除首尾空白。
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

// Validate 检查各项是否可用：启用的渠道须填写完整，Webhook 地址须为对应平台的地址。
func (s Settings) Validate() error {
	if s.FailStreak > 100 {
		return apperr.BadRequest("failStreak 取值范围是 0 到 100")
	}
	if s.SilenceMinutes > 7*24*60 {
		return apperr.BadRequest("silenceMinutes 不得超过 10080（一周）")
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

// Check 检查单个渠道 channel 的填写是否正确，不要求已启用。控制台测试发送前调用。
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
			return apperr.BadRequest("%s的 Webhook 地址未填写：从群机器人的设置中复制", botName(channel))
		}
		return s.checkBot(channel, bot)
	}
	return apperr.BadRequest("不支持的告警渠道：%s", channel)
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
			return apperr.BadRequest("%s的 Webhook 地址未填写：从群机器人的设置中复制", botName(channel))
		}
		return nil
	}
	for _, prefix := range webhookPrefixes[channel] {
		if strings.HasPrefix(u, prefix) {
			return nil
		}
	}
	return apperr.BadRequest("%s的 Webhook 地址不正确：须以 %s 开头", botName(channel), webhookPrefixes[channel][0])
}

func (s Settings) checkEmail(e Email) error {
	name := botName(ChannelEmail)
	if e.Host == "" {
		return apperr.BadRequest("%s的 SMTP 服务器未填写，如 smtp.qq.com", name)
	}
	if e.Port < 1 || e.Port > 65535 {
		return apperr.BadRequest("%s的端口不正确：%d", name, e.Port)
	}
	switch e.Encryption {
	case EncryptSSL, EncryptStartTLS, EncryptNone:
	default:
		return apperr.BadRequest("%s的加密方式仅支持 ssl、starttls、none", name)
	}
	if e.User == "" {
		return apperr.BadRequest("%s的登录账号未填写", name)
	}
	if e.Password == "" {
		return apperr.BadRequest("%s的密码（授权码）未填写", name)
	}
	if e.From != "" {
		if _, err := mail.ParseAddress(e.From); err != nil {
			return apperr.BadRequest("%s的发件人地址不正确：%s", name, e.From)
		}
	}
	if len(e.Recipients) == 0 {
		return apperr.BadRequest("%s须至少填写一个收件人", name)
	}
	for _, r := range e.Recipients {
		addr, err := mail.ParseAddress(r)
		if err != nil || addr.Address != r {
			return apperr.BadRequest("%s的收件人地址不正确：%s（格式如 name@example.com）", name, r)
		}
	}
	return nil
}

// mergeSecrets 将控制台未重新填写的密钥和密码替换为数据库中的原值：留空表示不修改。更换地址或账号后不沿用。
// 普通用户看到的 Webhook 地址是打码后的，原样提交时（与库中地址的打码形式相同）同样视为未修改。
func (s *Settings) mergeSecrets(old Settings) {
	keep := func(channel string, cur, prev Bot) Bot {
		if cur.Webhook == maskWebhook(channel, prev.Webhook) {
			cur.Webhook = prev.Webhook
		}
		if cur.Secret == "" && cur.Webhook == prev.Webhook {
			cur.Secret = prev.Secret
		}
		return cur
	}
	s.WeCom = keep(ChannelWeCom, s.WeCom, old.WeCom)
	s.Feishu = keep(ChannelFeishu, s.Feishu, old.Feishu)
	s.DingTalk = keep(ChannelDingTalk, s.DingTalk, old.DingTalk)
	if s.Email.Password == "" && s.Email.Host == old.Email.Host && s.Email.User == old.Email.User {
		s.Email.Password = old.Email.Password
	}
}

// load 读取数据库中的设置；尚未保存时返回默认值。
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
		return Default(), fmt.Errorf("告警设置解析失败：%w", err)
	}
	st.UpdatedAt = row.Updated
	return st.Normalize(), nil
}

func isMissing(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

// Settings 返回当前设置（内存中的缓存，每隔一分钟及每次保存后更新）。
func (s *Service) Settings() Settings {
	if st := s.cache.Load(); st != nil {
		return *st
	}
	return Default()
}

// Save 保存设置并返回保存后的设置（密钥和密码已替换为实际值）。密钥和密码留空表示不修改。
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
	s.log.Info("告警设置已保存", "enabled", in.Enabled, "failStreak", in.FailStreak, "channels", strings.Join(in.Channels(), ","))
	return in, nil
}

// Test 按给定设置向 channel 发送一条测试消息，验证该渠道是否可用。密钥和密码留空时使用数据库中的值。
// 发送失败时控制台只看到原因，原始报错写进日志。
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
	msg := Message{Title: "测试消息", Text: "收到本消息，说明 job-center 的告警通知可发送至该渠道。", OK: true, At: now}
	if err := in.Send(ctx, s.client, channel, msg); err != nil {
		s.log.Warn("告警测试消息发送失败", "channel", channel, "err", err)
		return apperr.BadRequest("发送失败：%s", Reason(err))
	}
	s.log.Info("告警测试消息已发送", "channel", channel)
	return nil
}

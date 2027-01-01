package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
)

// checkEvery 是 Run 检查发送时刻的间隔；测试中缩短。
var checkEvery = 15 * time.Second

// Service 管理报表定时发送：保存设置、计算发送时刻、生成并发送报表邮件。
type Service struct {
	db     *gorm.DB
	log    *slog.Logger
	stats  *runs.Service
	alerts *alert.Service
	now    func() time.Time

	// Leading 判断当前实例是否为调度主实例；nil 时视为主实例。Run 仅在主实例上检查并发送。
	Leading func() bool
}

// New 创建报表定时发送服务。stats 用于统计执行记录（只读），alerts 用于读取告警设置中的邮件渠道。
func New(db *gorm.DB, log *slog.Logger, stats *runs.Service, alerts *alert.Service) *Service {
	return &Service{db: db, log: log, stats: stats, alerts: alerts, now: time.Now}
}

// SetClock 替换时钟来源，供测试使用。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// View 是控制台展示的设置及发送状态。
type View struct {
	Settings
	NextSendAt model.Time `json:"nextSendAt"` // 下一次发送时刻；未启用时为空
	LastSentAt model.Time `json:"lastSentAt"` // 最近一次发送成功的时刻；从未发送成功时为空
	LastError  string     `json:"lastError"`  // 最近一次发送失败的原因；最近一次发送成功时为空
	UpdatedAt  model.Time `json:"updatedAt"`  // 设置最近一次保存的时刻；从未保存时为空
}

// SendResult 是一次发送的结果。
type SendResult struct {
	Subject    string   // 主题；设置无法读取时为空
	Recipients []string // 收件人
	Err        error    // 失败原因；成功时为空
}

// Get 返回当前设置；未保存时返回默认设置。
func (s *Service) Get(ctx context.Context) (Settings, error) {
	row, err := s.load(ctx)
	if err != nil {
		return Settings{}, err
	}
	if row == nil {
		return Default(), nil
	}
	return decode(row.Value)
}

// decode 解析存储的设置 JSON。
func decode(raw string) (Settings, error) {
	var st Settings
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return Settings{}, fmt.Errorf("报表定时发送的设置解析失败：%w", err)
	}
	return st.Normalize(), nil
}

// Save 校验并保存设置，返回保存后的视图。启用时按保存时刻重算下一次发送时刻，未启用时清空；
// 最近发送时刻和最近错误保持不变。
func (s *Service) Save(ctx context.Context, in Settings) (View, error) {
	in = in.Normalize()
	if err := in.Validate(); err != nil {
		return View{}, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return View{}, err
	}
	now := s.now()
	row := model.ReportSchedule{ID: model.ReportScheduleID, Value: string(raw), Updated: model.FromTime(now)}
	if in.Enabled {
		row.NextAt = model.FromTime(in.NextAt(now))
	}
	err = s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "next_at", "updated"}),
	}).Create(&row).Error
	if err != nil {
		return View{}, err
	}
	return s.View(ctx)
}

// View 返回设置及发送状态。
func (s *Service) View(ctx context.Context) (View, error) {
	row, err := s.load(ctx)
	if err != nil {
		return View{}, err
	}
	v := View{Settings: Default()}
	if row == nil {
		return v, nil
	}
	if v.Settings, err = decode(row.Value); err != nil {
		return View{}, err
	}
	v.NextSendAt, v.LastSentAt, v.LastError, v.UpdatedAt = row.NextAt, row.LastSentAt, row.LastError, row.Updated
	return v, nil
}

// SendNow 立即发送一封报表邮件，不论设置是否启用。统计范围按发送频率取最近一个完整的周期；
// 发送结果记入最近发送时刻或最近错误，不改变下一次发送时刻。
func (s *Service) SendNow(ctx context.Context) SendResult {
	now := s.now()
	st, err := s.Get(ctx)
	if err != nil {
		return SendResult{Recipients: []string{}, Err: err}
	}
	at := now
	if st.Frequency == FrequencyHourly {
		at = st.prevHourly(now)
	}
	return s.send(ctx, st, at, now)
}

// Run 周期性检查发送时刻，直到 ctx 结束，仅当前实例为主实例时检查；发送权通过条件更新抢占，
// 多个实例不会重复发送同一封报表。发送失败不重试，等待下一个发送时刻。
func (s *Service) Run(ctx context.Context) {
	s.tick(ctx)
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

// leading 判断当前实例是否为主实例。
func (s *Service) leading() bool { return s.Leading == nil || s.Leading() }

// tick 检查一次：当前为主实例、设置已启用且发送时刻已到时，抢占发送权并发送。
func (s *Service) tick(ctx context.Context) {
	if !s.leading() {
		return
	}
	now := s.now()
	row, err := s.load(ctx)
	if err != nil {
		s.log.Warn("读取报表定时发送的设置失败", "err", err)
		return
	}
	if row == nil || row.NextAt.IsZero() || row.NextAt.After(model.FromTime(now)) {
		return
	}
	st, err := decode(row.Value)
	if err != nil {
		s.log.Warn("报表定时发送的设置解析失败", "err", err)
		return
	}
	if !st.Enabled {
		return
	}
	ok, err := s.claim(ctx, row.NextAt, model.FromTime(st.NextAt(now)))
	if err != nil {
		s.log.Warn("更新报表的下一次发送时刻失败", "err", err)
		return
	}
	if !ok {
		return // 其他实例已发送，或设置在读取之后被修改
	}
	if res := s.send(ctx, st, row.NextAt.Time, now); res.Err != nil {
		s.log.Warn("报表邮件发送失败", "subject", res.Subject, "err", res.Err)
	}
}

// claim 以条件更新抢占发送权：行中的 next_at 仍为 seen 时改为 next。返回是否抢占成功；
// 多个实例同时检查到同一发送时刻时，只有一个实例的更新影响行数为 1。
func (s *Service) claim(ctx context.Context, seen, next model.Time) (bool, error) {
	res := s.db.WithContext(ctx).Model(&model.ReportSchedule{}).
		Where("id = ? AND next_at = ?", model.ReportScheduleID, seen).
		Updates(map[string]any{"next_at": next})
	return res.RowsAffected == 1, res.Error
}

// send 生成并发送一封报表邮件，并把结果记入行中：成功时记录最近发送时刻并清空最近错误，失败时记录原因。
// at 为本次发送对应的发送时刻，决定统计范围；now 为实际发送的时刻。
// 记下的原因是给人看的（见 alert.Reason），发送失败的原始报错写进日志。
func (s *Service) send(ctx context.Context, st Settings, at, now time.Time) SendResult {
	res := s.deliver(ctx, st, at, now)
	var err error
	if res.Err == nil {
		err = s.record(ctx, map[string]any{"last_sent_at": model.FromTime(now), "last_error": ""})
	} else {
		err = s.record(ctx, map[string]any{"last_error": truncate(alert.Reason(res.Err), 1000)})
	}
	if err != nil {
		s.log.Warn("记录报表的发送结果失败", "err", err)
	}
	return res
}

// record 更新 ID 为 1 的行的发送结果。发送结果在 Run 的 ctx 结束（进程退出）时也要写入，因此使用不可取消的 ctx。
func (s *Service) record(ctx context.Context, values map[string]any) error {
	return s.db.WithContext(context.WithoutCancel(ctx)).Model(&model.ReportSchedule{}).Where("id = ?", model.ReportScheduleID).Updates(values).Error
}

// deliver 生成报表邮件并通过告警设置中的邮件渠道发送。收件人或邮件渠道未配置时不发送并说明原因。
func (s *Service) deliver(ctx context.Context, st Settings, at, now time.Time) SendResult {
	res := SendResult{Subject: st.Title(at), Recipients: st.Recipients}
	if len(st.Recipients) == 0 {
		res.Recipients = []string{}
		res.Err = errors.New("收件人未填写：请在报表定时发送的设置中填写收件人")
		return res
	}
	email := s.alerts.Settings().Email
	if !email.Enabled || email.Host == "" || email.User == "" || email.Password == "" {
		res.Err = errors.New("邮件渠道未启用或未配置：请在告警设置中配置")
		return res
	}
	from, to := st.Range(at)
	rep, err := s.build(ctx, st, at, from, to, now)
	if err != nil {
		res.Err = err
		return res
	}
	res.Err = alert.SendMail(ctx, email, st.Recipients, alert.Mail{
		Subject: res.Subject, Text: rep.text, HTML: rep.html,
		Attachments: []alert.Attachment{{Name: st.AttachmentName(at), Data: rep.xlsx}}, At: now,
	})
	return res
}

// load 读取 ID 为 1 的行；不存在时返回 nil。
func (s *Service) load(ctx context.Context) (*model.ReportSchedule, error) {
	var row model.ReportSchedule
	err := s.db.WithContext(ctx).First(&row, model.ReportScheduleID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// truncate 把文本截断到 n 个字符，超出时以「…」结尾。
func truncate(text string, n int) string {
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	return string(r[:n]) + "…"
}

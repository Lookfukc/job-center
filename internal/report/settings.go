// Package report 按设置的周期统计执行情况，生成报表（HTML 正文与 Excel 附件），通过告警设置中的邮件渠道发送。
package report

import (
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/Lookfukc/job-center/internal/apperr"
)

// 发送频率。
const (
	FrequencyDaily   = "daily"   // 每天
	FrequencyWorkday = "workday" // 周一至周五
	FrequencyWeekly  = "weekly"  // 每周
	FrequencyMonthly = "monthly" // 每月
	FrequencyHourly  = "hourly"  // 每隔若干小时
)

// DefaultTimezone 是未指定时区时使用的时区。
const DefaultTimezone = "Asia/Shanghai"

// Settings 是报表定时发送的设置。整个中心一份，以 JSON 存储在 report_schedules 表中 ID 为 1 的行。
type Settings struct {
	Enabled    bool     `json:"enabled"`
	Frequency  string   `json:"frequency"`  // 发送频率：daily、workday、weekly、monthly、hourly
	Hour       int      `json:"hour"`       // 发送时刻的小时，0–23
	Minute     int      `json:"minute"`     // 发送时刻的分钟，0–59
	Weekday    int      `json:"weekday"`    // 发送日，1–7，1 为周一；weekly 时使用
	DayOfMonth int      `json:"dayOfMonth"` // 发送日，1–31；monthly 时使用，当月没有该日期时取当月最后一天
	EveryHours int      `json:"everyHours"` // 间隔小时数，1–72；hourly 时使用，按整点对齐
	Apps       []string `json:"apps"`       // 应用范围；为空表示全部应用
	Recipients []string `json:"recipients"` // 收件人邮箱
	Timezone   string   `json:"timezone"`   // 统计范围使用的时区，IANA 名称
}

// Default 返回未保存时的设置：每天 09:00 发送，未启用，没有收件人。
func Default() Settings {
	return Settings{
		Frequency: FrequencyDaily, Hour: 9, Weekday: 1, DayOfMonth: 1, EveryHours: 6,
		Apps: []string{}, Recipients: []string{}, Timezone: DefaultTimezone,
	}
}

// Normalize 为未填写（零值）的字段补上默认值，去除首尾空白，保证清单不为 nil。
// 小时与分钟的零值（0 点 0 分）是合法取值，不替换；应用范围中的空项保留，由 Validate 报错。
func (s Settings) Normalize() Settings {
	d := Default()
	if s.Frequency = strings.TrimSpace(s.Frequency); s.Frequency == "" {
		s.Frequency = d.Frequency
	}
	if s.Weekday == 0 {
		s.Weekday = d.Weekday
	}
	if s.DayOfMonth == 0 {
		s.DayOfMonth = d.DayOfMonth
	}
	if s.EveryHours == 0 {
		s.EveryHours = d.EveryHours
	}
	if s.Timezone = strings.TrimSpace(s.Timezone); s.Timezone == "" {
		s.Timezone = d.Timezone
	}
	apps := s.Apps
	s.Apps = make([]string, len(apps))
	for i, a := range apps {
		s.Apps[i] = strings.TrimSpace(a)
	}
	recipients := s.Recipients
	s.Recipients = []string{}
	for _, r := range recipients {
		if r = strings.TrimSpace(r); r != "" {
			s.Recipients = append(s.Recipients, r)
		}
	}
	return s
}

// Validate 检查设置的各项取值；不合法时返回 400 错误，说明对象与原因。
func (s Settings) Validate() error {
	switch s.Frequency {
	case FrequencyDaily, FrequencyWorkday, FrequencyWeekly, FrequencyMonthly, FrequencyHourly:
	default:
		return apperr.BadRequest("发送频率不正确：%s（可选 daily、workday、weekly、monthly、hourly）", s.Frequency)
	}
	if s.Hour < 0 || s.Hour > 23 {
		return apperr.BadRequest("发送时刻的小时不正确：%d（须在 0 到 23 之间）", s.Hour)
	}
	if s.Minute < 0 || s.Minute > 59 {
		return apperr.BadRequest("发送时刻的分钟不正确：%d（须在 0 到 59 之间）", s.Minute)
	}
	if s.Weekday < 1 || s.Weekday > 7 {
		return apperr.BadRequest("每周发送日不正确：%d（须在 1 到 7 之间，1 为周一）", s.Weekday)
	}
	if s.DayOfMonth < 1 || s.DayOfMonth > 31 {
		return apperr.BadRequest("每月发送日不正确：%d（须在 1 到 31 之间）", s.DayOfMonth)
	}
	if s.EveryHours < 1 || s.EveryHours > 72 {
		return apperr.BadRequest("间隔小时数不正确：%d（须在 1 到 72 之间）", s.EveryHours)
	}
	if n := len(s.Recipients); n < 1 || n > 50 {
		return apperr.BadRequest("收件人数量不正确：%d 个（须在 1 到 50 个之间）", n)
	}
	for _, r := range s.Recipients {
		if !isEmail(r) {
			return apperr.BadRequest("收件人格式不正确：%s", r)
		}
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return apperr.BadRequest("时区无法识别：%s（须为 IANA 名称，如 Asia/Shanghai）", s.Timezone)
	}
	for i, a := range s.Apps {
		if a == "" {
			return apperr.BadRequest("应用范围第 %d 项为空：请填写应用名称或删除该项", i+1)
		}
	}
	return nil
}

// isEmail 判断 s 是否为合法的邮箱地址：可解析，且不含显示名。
func isEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s
}

// location 返回设置中的时区；无法加载时使用默认时区。保存前的校验保证已保存的时区可加载。
func (s Settings) location() *time.Location {
	if loc, err := time.LoadLocation(s.Timezone); err == nil {
		return loc
	}
	loc, _ := time.LoadLocation(DefaultTimezone)
	return loc
}

// NextAt 返回严格晚于 now 的下一个发送时刻，按设置的时区计算。
// hourly 的发送时刻为该时区 2000 年 1 月 1 日 0 点起每隔 everyHours 小时的整点（能整除 24 时即每天 0 点起算）。
func (s Settings) NextAt(now time.Time) time.Time {
	loc := s.location()
	local := now.In(loc)
	day := startOfDay(local)
	at := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), s.Hour, s.Minute, 0, 0, loc)
	}
	switch s.Frequency {
	case FrequencyWorkday:
		for d := day; ; d = d.AddDate(0, 0, 1) {
			if w := d.Weekday(); w == time.Saturday || w == time.Sunday {
				continue
			}
			if t := at(d); t.After(now) {
				return t
			}
		}
	case FrequencyWeekly:
		d := day.AddDate(0, 0, (s.Weekday-weekday(day)+7)%7)
		if t := at(d); t.After(now) {
			return t
		}
		return at(d.AddDate(0, 0, 7))
	case FrequencyMonthly:
		if t := at(monthDay(local.Year(), local.Month(), s.DayOfMonth, loc)); t.After(now) {
			return t
		}
		next := time.Date(local.Year(), local.Month()+1, 1, 0, 0, 0, 0, loc) // 先取下月 1 日，避免 31 日加一个月溢出到下下月
		return at(monthDay(next.Year(), next.Month(), s.DayOfMonth, loc))
	case FrequencyHourly:
		step := time.Duration(s.EveryHours) * time.Hour
		anchor := hourlyAnchor(loc)
		elapsed := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, loc).Sub(anchor)
		k, r := elapsed/step, elapsed%step
		if r != 0 {
			k++
		}
		t := anchor.Add(k * step)
		for !t.After(now) {
			t = t.Add(step)
		}
		return t
	default:
		if t := at(day); t.After(now) {
			return t
		}
		return at(day.AddDate(0, 0, 1))
	}
}

// prevHourly 返回 hourly 频率下不晚于 now 的最近一个发送时刻（整点）。
func (s Settings) prevHourly(now time.Time) time.Time {
	loc := s.location()
	local := now.In(loc)
	step := time.Duration(s.EveryHours) * time.Hour
	anchor := hourlyAnchor(loc)
	elapsed := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, loc).Sub(anchor)
	return anchor.Add(elapsed / step * step)
}

// hourlyAnchor 返回 hourly 频率的对齐基准：该时区 2000 年 1 月 1 日 0 点。
func hourlyAnchor(loc *time.Location) time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, loc) }

// Range 返回发送时刻 at 对应的统计范围（左闭右开，UTC 时刻），按设置的时区对齐到整天或整点：
// daily、workday 为前一天 0 点至当天 0 点；weekly 为上周一 0 点至本周一 0 点；monthly 为上月 1 日 0 点至本月 1 日 0 点；
// hourly 为发送时刻前 everyHours 小时至发送时刻。
func (s Settings) Range(at time.Time) (from, to time.Time) {
	loc := s.location()
	local := at.In(loc)
	switch s.Frequency {
	case FrequencyWeekly:
		monday := startOfDay(local).AddDate(0, 0, -(weekday(local) - 1))
		from, to = monday.AddDate(0, 0, -7), monday
	case FrequencyMonthly:
		to = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
		from = to.AddDate(0, -1, 0)
	case FrequencyHourly:
		from, to = at.Add(-time.Duration(s.EveryHours)*time.Hour), at
	default:
		from, to = startOfDay(local).AddDate(0, 0, -1), startOfDay(local)
	}
	return from.UTC(), to.UTC()
}

// Title 返回发送时刻 at 对应的报表标题，如「调度报表 · 2026-12-29 日报」「调度报表 · 12-22 至 12-28 周报」
// 「调度报表 · 2026-11 月报」「调度报表 · 12-29 08:00 至 14:00」（跨天时为「12-29 08:00 至 12-30 14:00」）。
func (s Settings) Title(at time.Time) string {
	from, to := s.Range(at)
	f, t := from.In(s.location()), to.In(s.location())
	switch s.Frequency {
	case FrequencyWeekly:
		return fmt.Sprintf("调度报表 · %s 至 %s 周报", f.Format("01-02"), t.AddDate(0, 0, -1).Format("01-02"))
	case FrequencyMonthly:
		return fmt.Sprintf("调度报表 · %s 月报", f.Format("2006-01"))
	case FrequencyHourly:
		if startOfDay(f).Equal(startOfDay(t)) {
			return fmt.Sprintf("调度报表 · %s 至 %s", f.Format("01-02 15:04"), t.Format("15:04"))
		}
		return fmt.Sprintf("调度报表 · %s 至 %s", f.Format("01-02 15:04"), t.Format("01-02 15:04"))
	default:
		return fmt.Sprintf("调度报表 · %s 日报", f.Format("2006-01-02"))
	}
}

// AttachmentName 返回发送时刻 at 对应的附件文件名，如「调度报表-2026-12-29-日报.xlsx」；
// hourly 为「调度报表-2026-12-29-0800至1400.xlsx」，跨天时为「调度报表-2026-12-29-0800至12-30-1400.xlsx」。
func (s Settings) AttachmentName(at time.Time) string {
	from, to := s.Range(at)
	f, t := from.In(s.location()), to.In(s.location())
	switch s.Frequency {
	case FrequencyWeekly:
		return fmt.Sprintf("调度报表-%s-周报.xlsx", f.Format("2006-01-02"))
	case FrequencyMonthly:
		return fmt.Sprintf("调度报表-%s-月报.xlsx", f.Format("2006-01"))
	case FrequencyHourly:
		if startOfDay(f).Equal(startOfDay(t)) {
			return fmt.Sprintf("调度报表-%s-%s至%s.xlsx", f.Format("2006-01-02"), f.Format("1504"), t.Format("1504"))
		}
		return fmt.Sprintf("调度报表-%s-%s至%s-%s.xlsx", f.Format("2006-01-02"), f.Format("1504"), t.Format("01-02"), t.Format("1504"))
	default:
		return fmt.Sprintf("调度报表-%s-日报.xlsx", f.Format("2006-01-02"))
	}
}

// startOfDay 返回 t 所在日期的 0 点（同一时区）。
func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// weekday 返回 1–7 的星期，1 为周一。
func weekday(t time.Time) int {
	if t.Weekday() == time.Sunday {
		return 7
	}
	return int(t.Weekday())
}

// monthDay 返回 y 年 m 月 dom 日的 0 点；dom 超过该月的天数时取该月最后一天。
func monthDay(y int, m time.Month, dom int, loc *time.Location) time.Time {
	last := time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
	return time.Date(y, m, min(dom, last), 0, 0, 0, 0, loc)
}

package report

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apperr"
)

// shanghai 是测试使用的时区。
var shanghai = func() *time.Location {
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		panic(err)
	}
	return loc
}()

// at 构造上海时间。
func at(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, shanghai)
}

// 常用的设置。
var (
	daily    = Settings{Frequency: FrequencyDaily, Hour: 9, Timezone: DefaultTimezone}
	workday  = Settings{Frequency: FrequencyWorkday, Hour: 9, Timezone: DefaultTimezone}
	weekly   = Settings{Frequency: FrequencyWeekly, Hour: 9, Weekday: 1, Timezone: DefaultTimezone}
	monthly  = Settings{Frequency: FrequencyMonthly, Hour: 9, DayOfMonth: 31, Timezone: DefaultTimezone}
	hourly6  = Settings{Frequency: FrequencyHourly, EveryHours: 6, Timezone: DefaultTimezone}
	hourly72 = Settings{Frequency: FrequencyHourly, EveryHours: 72, Timezone: DefaultTimezone}
)

// TestNextAt 验证五种频率的下一次发送时刻：严格晚于当前时刻，按设置的时区计算。
// 2026-12-29 是周二。
func TestNextAt(t *testing.T) {
	cases := []struct {
		name string
		st   Settings
		now  time.Time
		want time.Time
	}{
		{"日报：当天尚未到发送时刻", daily, at(2026, 12, 29, 0, 0), at(2026, 12, 29, 9, 0)},
		{"日报：恰在发送时刻，跳到明天", daily, at(2026, 12, 29, 9, 0), at(2026, 12, 30, 9, 0)},
		{"日报：跨年", daily, at(2026, 12, 31, 10, 0), at(2027, 1, 1, 9, 0)},
		{"日报：0 点发送", Settings{Frequency: FrequencyDaily, Timezone: DefaultTimezone}, at(2026, 12, 29, 0, 0), at(2026, 12, 30, 0, 0)},
		{"日报：按设置的时区计算", Settings{Frequency: FrequencyDaily, Hour: 9, Timezone: "UTC"}, at(2026, 12, 29, 8, 59), time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)},

		{"工作日：周五发送前", workday, at(2026, 12, 25, 8, 0), at(2026, 12, 25, 9, 0)},
		{"工作日：周五已过，跳到下周一", workday, at(2026, 12, 25, 10, 0), at(2026, 12, 28, 9, 0)},
		{"工作日：周六", workday, at(2026, 12, 26, 10, 0), at(2026, 12, 28, 9, 0)},
		{"工作日：跨年，元旦为周五，正常发送", workday, at(2026, 12, 31, 10, 0), at(2027, 1, 1, 9, 0)},

		{"周报：当天为周一且未到发送时刻", weekly, at(2026, 12, 28, 8, 0), at(2026, 12, 28, 9, 0)},
		{"周报：周三，跳到下周一", weekly, at(2026, 12, 30, 10, 0), at(2027, 1, 4, 9, 0)},
		{"周报：发送日为周日", Settings{Frequency: FrequencyWeekly, Hour: 9, Weekday: 7, Timezone: DefaultTimezone}, at(2026, 12, 30, 10, 0), at(2027, 1, 3, 9, 0)},
		{"周报：跨年", weekly, at(2026, 12, 28, 10, 0), at(2027, 1, 4, 9, 0)},

		{"月报：当月 31 日", monthly, at(2026, 12, 10, 10, 0), at(2026, 12, 31, 9, 0)},
		{"月报：已过当月日期，跳到下月", monthly, at(2026, 12, 31, 10, 0), at(2027, 1, 31, 9, 0)},
		{"月报：平年 2 月没有 31 日，取 28 日", monthly, at(2027, 1, 31, 10, 0), at(2027, 2, 28, 9, 0)},
		{"月报：闰年 2 月取 29 日", monthly, at(2028, 1, 31, 10, 0), at(2028, 2, 29, 9, 0)},
		{"月报：30 日的月份", monthly, at(2027, 2, 28, 10, 0), at(2027, 3, 31, 9, 0)},
		{"月报：跨年", Settings{Frequency: FrequencyMonthly, Hour: 9, DayOfMonth: 1, Timezone: DefaultTimezone}, at(2026, 12, 1, 10, 0), at(2027, 1, 1, 9, 0)},

		{"小时：两个整点之间", hourly6, at(2026, 12, 29, 15, 37), at(2026, 12, 29, 18, 0)},
		{"小时：恰在整点，跳到下一个", hourly6, at(2026, 12, 29, 12, 0), at(2026, 12, 29, 18, 0)},
		{"小时：跨天", hourly6, at(2026, 12, 29, 19, 5), at(2026, 12, 30, 0, 0)},
		{"小时：按设置的时区对齐整点（加尔各答为东 5 半时区，整点对应北京时间 30 分）", Settings{Frequency: FrequencyHourly, EveryHours: 6, Timezone: "Asia/Kolkata"}, at(2026, 12, 29, 18, 30), at(2026, 12, 29, 20, 30)},
		{"小时：72 小时，对齐点为 12-28、12-31、01-03 的 0 点", hourly72, at(2026, 12, 30, 10, 0), at(2026, 12, 31, 0, 0)},
		{"小时：5 小时不能整除 24，按 2000-01-01 0 点起算", Settings{Frequency: FrequencyHourly, EveryHours: 5, Timezone: DefaultTimezone}, at(2026, 12, 29, 7, 0), at(2026, 12, 29, 9, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.st.NextAt(c.now)
			if !got.After(c.now) {
				t.Errorf("发送时刻 %s 不晚于当前时刻 %s", got, c.now)
			}
			if !got.Equal(c.want) {
				t.Errorf("NextAt(%s) = %s, 期望 %s", c.now, got.In(shanghai), c.want)
			}
		})
	}
}

// TestRange 验证五种频率的统计范围：按设置的时区对齐整天或整点，左闭右开，以 UTC 时刻返回。
func TestRange(t *testing.T) {
	cases := []struct {
		name         string
		st           Settings
		at, from, to time.Time
	}{
		{"日报：前一天 0 点至当天 0 点", daily, at(2026, 12, 29, 9, 0), at(2026, 12, 28, 0, 0), at(2026, 12, 29, 0, 0)},
		{"日报：跨年", daily, at(2027, 1, 1, 9, 0), at(2026, 12, 31, 0, 0), at(2027, 1, 1, 0, 0)},
		{"工作日：周一仍为前一天 0 点至当天 0 点", workday, at(2026, 12, 28, 9, 0), at(2026, 12, 27, 0, 0), at(2026, 12, 28, 0, 0)},
		{"周报：上周一 0 点至本周一 0 点", weekly, at(2026, 12, 29, 9, 0), at(2026, 12, 21, 0, 0), at(2026, 12, 28, 0, 0)},
		{"月报：上月 1 日 0 点至本月 1 日 0 点", monthly, at(2026, 12, 31, 9, 0), at(2026, 11, 1, 0, 0), at(2026, 12, 1, 0, 0)},
		{"月报：1 月统计 12 月", Settings{Frequency: FrequencyMonthly, Hour: 9, DayOfMonth: 1, Timezone: DefaultTimezone}, at(2027, 1, 1, 9, 0), at(2026, 12, 1, 0, 0), at(2027, 1, 1, 0, 0)},
		{"小时：同一天", hourly6, at(2026, 12, 29, 14, 0), at(2026, 12, 29, 8, 0), at(2026, 12, 29, 14, 0)},
		{"小时：跨天", hourly6, at(2026, 12, 30, 0, 0), at(2026, 12, 29, 18, 0), at(2026, 12, 30, 0, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to := c.st.Range(c.at)
			if !from.Equal(c.from) || !to.Equal(c.to) {
				t.Errorf("Range = [%s, %s), 期望 [%s, %s)", from.In(shanghai), to.In(shanghai), c.from, c.to)
			}
			if from.Location() != time.UTC || to.Location() != time.UTC {
				t.Errorf("统计范围应以 UTC 时刻返回：%s %s", from.Location(), to.Location())
			}
		})
	}
}

// TestTitle 验证四种频率的标题与附件名。
func TestTitle(t *testing.T) {
	cases := []struct {
		name, title, file string
		st                Settings
		at                time.Time
	}{
		{"日报", "调度报表 · 2026-12-29 日报", "调度报表-2026-12-29-日报.xlsx", daily, at(2026, 12, 30, 9, 0)},
		{"周报", "调度报表 · 12-21 至 12-27 周报", "调度报表-2026-12-21-周报.xlsx", weekly, at(2026, 12, 28, 9, 0)},
		{"月报", "调度报表 · 2026-11 月报", "调度报表-2026-11-月报.xlsx", monthly, at(2026, 12, 31, 9, 0)},
		{"小时：同一天", "调度报表 · 12-29 08:00 至 14:00", "调度报表-2026-12-29-0800至1400.xlsx", hourly6, at(2026, 12, 29, 14, 0)},
		{"小时：跨天", "调度报表 · 12-28 00:00 至 12-31 00:00", "调度报表-2026-12-28-0000至12-31-0000.xlsx", hourly72, at(2026, 12, 31, 0, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.st.Title(c.at); got != c.title {
				t.Errorf("Title = %q, 期望 %q", got, c.title)
			}
			if got := c.st.AttachmentName(c.at); got != c.file {
				t.Errorf("AttachmentName = %q, 期望 %q", got, c.file)
			}
		})
	}
}

// TestValidate 验证各项校验：不合法时返回 400，错误说明对象与原因。
func TestValidate(t *testing.T) {
	valid := Settings{Frequency: FrequencyWeekly, Hour: 9, Minute: 30, Weekday: 1, DayOfMonth: 31, EveryHours: 72,
		Apps: []string{"demo"}, Recipients: []string{"a@example.com"}, Timezone: DefaultTimezone}
	if err := valid.Validate(); err != nil {
		t.Fatalf("合法的设置不应报错：%v", err)
	}
	hourly := Settings{Frequency: FrequencyHourly, EveryHours: 1, Weekday: 7, DayOfMonth: 1, Recipients: []string{"a@example.com"}, Timezone: "UTC"}
	if err := hourly.Validate(); err != nil {
		t.Fatalf("边界取值不应报错：%v", err)
	}

	many := make([]string, 51)
	for i := range many {
		many[i] = "a@example.com"
	}
	cases := []struct {
		name   string
		change func(*Settings)
		want   string
	}{
		{"频率不在五种之内", func(s *Settings) { s.Frequency = "yearly" }, "发送频率不正确：yearly"},
		{"频率未填写", func(s *Settings) { s.Frequency = "" }, "发送频率不正确："},
		{"小时为负", func(s *Settings) { s.Hour = -1 }, "发送时刻的小时不正确：-1"},
		{"小时超过 23", func(s *Settings) { s.Hour = 24 }, "发送时刻的小时不正确：24"},
		{"分钟超过 59", func(s *Settings) { s.Minute = 60 }, "发送时刻的分钟不正确：60"},
		{"每周发送日为 0", func(s *Settings) { s.Weekday = 0 }, "每周发送日不正确：0"},
		{"每周发送日超过 7", func(s *Settings) { s.Weekday = 8 }, "每周发送日不正确：8"},
		{"每月发送日为 0", func(s *Settings) { s.DayOfMonth = 0 }, "每月发送日不正确：0"},
		{"每月发送日超过 31", func(s *Settings) { s.DayOfMonth = 32 }, "每月发送日不正确：32"},
		{"间隔小时数为 0", func(s *Settings) { s.EveryHours = 0 }, "间隔小时数不正确：0"},
		{"间隔小时数超过 72", func(s *Settings) { s.EveryHours = 73 }, "间隔小时数不正确：73"},
		{"没有收件人", func(s *Settings) { s.Recipients = nil }, "收件人数量不正确：0 个"},
		{"收件人超过 50 个", func(s *Settings) { s.Recipients = many }, "收件人数量不正确：51 个"},
		{"收件人格式不正确", func(s *Settings) { s.Recipients = []string{"a@example.com", "not-an-email"} }, "收件人格式不正确：not-an-email"},
		{"收件人带显示名", func(s *Settings) { s.Recipients = []string{"张三 <a@example.com>"} }, "收件人格式不正确：张三 <a@example.com>"},
		{"时区无法加载", func(s *Settings) { s.Timezone = "Mars/Olympus" }, "时区无法识别：Mars/Olympus"},
		{"应用范围有空项", func(s *Settings) { s.Apps = []string{"demo", ""} }, "应用范围第 2 项为空"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := valid
			c.change(&s)
			err := s.Validate()
			if err == nil {
				t.Fatal("应返回错误")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("错误说明应包含 %q，实际 %q", c.want, err.Error())
			}
			if status, _ := apperr.HTTP(err); status != http.StatusBadRequest {
				t.Errorf("应返回 400，实际 %d", status)
			}
		})
	}
}

// TestNormalize 验证默认值与规范化：未填写的字段补默认值，清单去空白且不为 nil，小时与分钟的 0 保留。
func TestNormalize(t *testing.T) {
	d := Default()
	want := Settings{Enabled: false, Frequency: FrequencyDaily, Hour: 9, Minute: 0, Weekday: 1, DayOfMonth: 1, EveryHours: 6,
		Apps: []string{}, Recipients: []string{}, Timezone: DefaultTimezone}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("默认设置不正确：%+v", d)
	}

	got := Settings{Recipients: []string{" a@example.com ", ""}, Apps: []string{" demo "}}.Normalize()
	if got.Frequency != FrequencyDaily || got.Weekday != 1 || got.DayOfMonth != 1 || got.EveryHours != 6 || got.Timezone != DefaultTimezone {
		t.Errorf("未填写的字段应补默认值：%+v", got)
	}
	if got.Hour != 0 || got.Minute != 0 {
		t.Errorf("小时与分钟的 0 是合法取值，不应替换：%d:%d", got.Hour, got.Minute)
	}
	if strings.Join(got.Recipients, ",") != "a@example.com" || strings.Join(got.Apps, ",") != "demo" {
		t.Errorf("清单应去除空白和空项：%v %v", got.Recipients, got.Apps)
	}
	got = Settings{}.Normalize()
	if got.Apps == nil || got.Recipients == nil || len(got.Apps) != 0 || len(got.Recipients) != 0 {
		t.Errorf("清单应为空切片而不是 nil：%v %v", got.Apps, got.Recipients)
	}
}

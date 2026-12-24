package jobcenter

import (
	"strings"
	"testing"
	"time"
)

func TestCronHelpers(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"每小时整点", CronHourly, "0 0 * * * *"},
		{"每天 0 点", CronDaily, "0 0 0 * * *"},
		{"每周一 0 点", CronWeekly, "0 0 0 * * 1"},
		{"每月 1 号 0 点", CronMonthly, "0 0 0 1 * *"},
		{"每年 1 月 1 日 0 点", CronYearly, "0 0 0 1 1 *"},
		{"每 10 分钟", Every(10 * time.Minute), "@every 10m0s"},
		{"1 分 30 秒", Every(90 * time.Second), "@every 1m30s"},
		{"1 小时", Every(time.Hour), "@every 1h0m0s"},
		{"不足 1 秒按 1 秒", Every(500 * time.Millisecond), "@every 1s"},
		{"不足 1 秒的部分舍去", Every(1500 * time.Millisecond), "@every 1s"},
		{"每小时 30 分", Hourly(30), "0 30 * * * *"},
		{"每天 3 点", Daily(3, 0), "0 0 3 * * *"},
		{"每天 3 点 30 分", Daily(3, 30), "0 30 3 * * *"},
		{"每周五 18 点", Weekly(time.Friday, 18, 0), "0 0 18 * * 5"},
		{"星期日写成 0", Weekly(time.Sunday, 0, 0), "0 0 0 * * 0"},
		{"每月 1 号 9 点 30 分", Monthly(1, 9, 30), "0 30 9 1 * *"},
		{"每月 31 号 23 点 59 分", Monthly(31, 23, 59), "0 59 23 31 * *"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s：得到 %q，想要 %q", c.name, c.got, c.want)
		}
	}
}

func TestCronHelpersRejectValuesOutOfRange(t *testing.T) {
	bad := map[string]func(){
		"Every 间隔为 0":   func() { Every(0) },
		"Every 间隔为负":    func() { Every(-time.Second) },
		"Hourly 分钟 60":  func() { Hourly(60) },
		"Hourly 分钟 -1":  func() { Hourly(-1) },
		"Daily 小时 24":   func() { Daily(24, 0) },
		"Daily 分钟 60":   func() { Daily(3, 60) },
		"Weekly 星期超出范围": func() { Weekly(time.Weekday(7), 1, 0) },
		"Weekly 星期为负":   func() { Weekly(time.Weekday(-1), 1, 0) },
		"Monthly 日 0":   func() { Monthly(0, 1, 0) },
		"Monthly 日 32":  func() { Monthly(32, 1, 0) },
		"Monthly 小时 24": func() { Monthly(1, 24, 0) },
		"Monthly 分钟 60": func() { Monthly(1, 1, 60) },
	}
	for name, fn := range bad {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("%s：应该 panic", name)
					return
				}
				// 错在哪一项、给的是多少，要说清楚
				if msg, _ := r.(string); !strings.HasPrefix(msg, "jobcenter.") && !strings.HasPrefix(msg, "jobcenter：") {
					t.Errorf("%s：panic 的说明是 %q，没说清是哪一项", name, msg)
				}
			}()
			fn()
		}()
	}

	// 范围两端上的值都能用
	Every(time.Second)
	Hourly(0)
	Hourly(59)
	Daily(0, 0)
	Daily(23, 59)
	Weekly(time.Sunday, 0, 0)
	Weekly(time.Saturday, 23, 59)
	Monthly(1, 0, 0)
	Monthly(31, 23, 59)
}

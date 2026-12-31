package jobcenter

import (
	"fmt"
	"time"
)

// 常用的定时表达式：时刻固定的几种。均为字符串，用法与直接填写 "0 0 0 * * *" 相同。
const (
	CronHourly  = "0 0 * * * *" // 每小时整点
	CronDaily   = "0 0 0 * * *" // 每天 0 点
	CronWeekly  = "0 0 0 * * 1" // 每周一 0 点
	CronMonthly = "0 0 0 1 * *" // 每月 1 号 0 点
	CronYearly  = "0 0 0 1 1 *" // 每年 1 月 1 日 0 点
)

// Every 返回按固定间隔触发的定时表达式：Every(10 * time.Minute) 表示每 10 分钟。
// 按整秒计：不足 1 秒的部分舍去，最少 1 秒。d 不大于 0 时 panic。
func Every(d time.Duration) string {
	if d <= 0 {
		panic("jobcenter.Every：间隔必须大于 0")
	}
	if d < time.Second {
		d = time.Second
	}
	return "@every " + d.Truncate(time.Second).String()
}

// Hourly 返回每小时的第 minute 分触发的定时表达式：Hourly(30) 表示每小时 30 分。
func Hourly(minute int) string {
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d * * * *", minute)
}

// Daily 返回每天 hour 点 minute 分触发的定时表达式：Daily(3, 0) 表示每天 3:00。
func Daily(hour, minute int) string {
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d * * *", minute, hour)
}

// Weekly 返回每周 weekday 的 hour 点 minute 分触发的定时表达式：Weekly(time.Friday, 18, 0) 表示每周五 18:00。
func Weekly(weekday time.Weekday, hour, minute int) string {
	checkRange("星期", int(weekday), 0, 6)
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d * * %d", minute, hour, int(weekday))
}

// Monthly 返回每月 day 日的 hour 点 minute 分触发的定时表达式：Monthly(1, 9, 30) 表示每月 1 日 9:30。
// 指定 31 日时，没有 31 日的月份不触发。
func Monthly(day, hour, minute int) string {
	checkRange("日", day, 1, 31)
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d %d * *", minute, hour, day)
}

// checkRange 检查代码中固定的数值是否在范围内。这些值不来自运行时，出错即程序编写错误，直接 panic。
func checkRange(what string, value, min, max int) {
	if value < min || value > max {
		panic(fmt.Sprintf("jobcenter：%s应在 %d–%d 范围内，实际为 %d", what, min, max, value))
	}
}

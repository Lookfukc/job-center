package jobcenter

import (
	"fmt"
	"time"
)

// 常用的时间表：时刻固定的那几种。都是字符串，和直接写 "0 0 0 * * *" 一样填进 Job.Cron。
const (
	CronHourly  = "0 0 * * * *" // 每小时整点
	CronDaily   = "0 0 0 * * *" // 每天 0 点
	CronWeekly  = "0 0 0 * * 1" // 每周一 0 点
	CronMonthly = "0 0 0 1 * *" // 每月 1 号 0 点
	CronYearly  = "0 0 0 1 1 *" // 每年 1 月 1 日 0 点
)

// Every 每隔一段时间跑一次：Every(10 * time.Minute) 是每 10 分钟。
// 按整秒算：不足 1 秒的部分舍去，最少 1 秒。d 不大于 0 时 panic。
func Every(d time.Duration) string {
	if d <= 0 {
		panic("jobcenter.Every：间隔要大于 0")
	}
	if d < time.Second {
		d = time.Second
	}
	return "@every " + d.Truncate(time.Second).String()
}

// Hourly 每小时的第 minute 分：Hourly(30) 是每小时 30 分。
func Hourly(minute int) string {
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d * * * *", minute)
}

// Daily 每天 hour 点 minute 分：Daily(3, 0) 是每天 3:00。
func Daily(hour, minute int) string {
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d * * *", minute, hour)
}

// Weekly 每周 weekday 的 hour 点 minute 分：Weekly(time.Friday, 18, 0) 是每周五 18:00。
func Weekly(weekday time.Weekday, hour, minute int) string {
	checkRange("星期", int(weekday), 0, 6)
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d * * %d", minute, hour, int(weekday))
}

// Monthly 每月 day 号的 hour 点 minute 分：Monthly(1, 9, 30) 是每月 1 号 9:30。
// 写 31 号的话，没有 31 号的月份那个月不跑。
func Monthly(day, hour, minute int) string {
	checkRange("日", day, 1, 31)
	checkRange("小时", hour, 0, 23)
	checkRange("分钟", minute, 0, 59)
	return fmt.Sprintf("0 %d %d %d * *", minute, hour, day)
}

// checkRange 检查一个写死在代码里的数在不在范围内。这些值不是运行时来的，写错了就是程序写错了，直接 panic。
func checkRange(what string, value, min, max int) {
	if value < min || value > max {
		panic(fmt.Sprintf("jobcenter：%s要在 %d–%d 之间，给的是 %d", what, min, max, value))
	}
}

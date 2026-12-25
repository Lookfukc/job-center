// Package schedule 解析任务的定时表达式，算出下一次触发的时刻。
//
// 表达式的写法和 Spring 的 @Scheduled、xxl-job 是同一路：5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周），
// 也认 @every 30s、@hourly、@daily 这类写法。按中心配置文件里 timezone 指定的时区算；
// 要给单个任务指定时区，在表达式前面加「CRON_TZ=Asia/Shanghai 」。
package schedule

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse 解析定时表达式。
func Parse(spec string) (cron.Schedule, error) {
	s, err := parser.Parse(strings.TrimSpace(spec))
	if err != nil {
		return nil, fmt.Errorf("定时表达式 %q 不合法: %w", spec, err)
	}
	return s, nil
}

// Next 返回 from 之后（不含 from）的第一次触发时刻。
func Next(spec string, from time.Time) (time.Time, error) {
	s, err := Parse(spec)
	if err != nil {
		return time.Time{}, err
	}
	return s.Next(from), nil
}

// Valid 说明定时表达式能不能解析。空串不算错：它表示不定时执行。
func Valid(spec string) bool {
	if strings.TrimSpace(spec) == "" {
		return true
	}
	_, err := Parse(spec)
	return err == nil
}

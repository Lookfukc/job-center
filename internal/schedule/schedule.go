package schedule

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse 解析定时表达式，仅用于校验表达式是否合法。
func Parse(spec string) (cron.Schedule, error) {
	s, err := parser.Parse(strings.TrimSpace(spec))
	if err != nil {
		return nil, fmt.Errorf("定时表达式 %q 不合法: %w", spec, err)
	}
	return s, nil
}

// Next 返回 from 之后（不含 from）的下一次触发时刻。loc 为未指定 CRON_TZ 的表达式所用的时区；nil 表示 UTC。
func Next(spec string, from time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	spec = strings.TrimSpace(spec)
	s, err := parser.Parse(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("定时表达式 %q 不合法: %w", spec, err)
	}
	// 解析器对未指定时区的表达式按进程时区计算，此处替换为应用的时区；表达式已指定 CRON_TZ=…（或 TZ=…）时保持不变。
	if !strings.HasPrefix(spec, "CRON_TZ=") && !strings.HasPrefix(spec, "TZ=") {
		if ss, ok := s.(*cron.SpecSchedule); ok {
			ss.Location = loc
		}
	}
	return s.Next(from), nil
}

// Valid 判断定时表达式是否可解析。空字符串视为合法：表示不定时执行。
func Valid(spec string) bool {
	if strings.TrimSpace(spec) == "" {
		return true
	}
	_, err := Parse(spec)
	return err == nil
}

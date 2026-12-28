package schedule

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse 解析定时表达式，只用来检查写得对不对。
func Parse(spec string) (cron.Schedule, error) {
	s, err := parser.Parse(strings.TrimSpace(spec))
	if err != nil {
		return nil, fmt.Errorf("定时表达式 %q 不合法: %w", spec, err)
	}
	return s, nil
}

// Next 返回 from 之后（不含 from）的第一次触发时刻。loc 是没写 CRON_TZ 的表达式按哪个时区算；nil 按 UTC。
func Next(spec string, from time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	spec = strings.TrimSpace(spec)
	s, err := parser.Parse(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("定时表达式 %q 不合法: %w", spec, err)
	}
	// 解析器给没写时区的表达式一律按进程时区算，这里换成应用的时区。表达式前面自己写了 CRON_TZ=…（或 TZ=…）的不动。
	if !strings.HasPrefix(spec, "CRON_TZ=") && !strings.HasPrefix(spec, "TZ=") {
		if ss, ok := s.(*cron.SpecSchedule); ok {
			ss.Location = loc
		}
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

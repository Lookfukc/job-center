package schedule

import (
	"testing"
	"time"
)

func TestNextUsesLocation(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	// 当前时刻为 2026-12-01 08:00 UTC，即北京时间 16:00
	from := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	day := func(y int, mo time.Month, d, h int) time.Time { return time.Date(y, mo, d, h, 0, 0, 0, time.UTC) }

	for _, c := range []struct {
		name string
		spec string
		loc  *time.Location
		want time.Time
	}{
		{"未指定时区时按 UTC", "0 9 * * *", nil, day(2026, 12, 1, 9)},
		{"按应用时区计算", "0 9 * * *", sh, day(2026, 12, 2, 1)},    // 北京时间 9 点即 1 点 UTC，当日该时刻已过
		{"@daily 同样按时区", "@daily", sh, day(2026, 12, 1, 16)}, // 北京时间 12-02 0 点
		{"@every 与时区无关", "@every 30s", sh, from.Add(30 * time.Second)},
		{"表达式中的时区优先", "CRON_TZ=America/New_York 0 9 * * *", sh, day(2026, 12, 1, 14)},
	} {
		got, err := Next(c.spec, from, c.loc)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !got.Equal(c.want) {
			t.Errorf("%s: Next(%q) = %v, want %v", c.name, c.spec, got, c.want)
		}
	}
	if _, err := Next("every day", from, sh); err == nil {
		t.Error("不合法的表达式应返回错误")
	}
	if !Valid("") || Valid("every day") {
		t.Error("空表达式应视为合法（不定时执行），无效表达式应视为不合法")
	}
}

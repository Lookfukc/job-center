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
	// 时钟在 2026-12-01 08:00 UTC，也就是北京时间 16:00
	from := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	day := func(y int, mo time.Month, d, h int) time.Time { return time.Date(y, mo, d, h, 0, 0, 0, time.UTC) }

	for _, c := range []struct {
		name string
		spec string
		loc  *time.Location
		want time.Time
	}{
		{"没给时区按 UTC", "0 9 * * *", nil, day(2026, 12, 1, 9)},
		{"按应用的时区算", "0 9 * * *", sh, day(2026, 12, 2, 1)},   // 北京时间 9 点是 1 点 UTC，今天已经过了
		{"@daily 也按时区", "@daily", sh, day(2026, 12, 1, 16)}, // 北京时间 12-02 0 点
		{"@every 和时区无关", "@every 30s", sh, from.Add(30 * time.Second)},
		{"表达式里的时区优先", "CRON_TZ=America/New_York 0 9 * * *", sh, day(2026, 12, 1, 14)},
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
		t.Error("不合法的表达式应报错")
	}
	if !Valid("") || Valid("every day") {
		t.Error("空表达式算合法（不定时执行），乱写的不合法")
	}
}

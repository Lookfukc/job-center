package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTimeMillisRoundTrip(t *testing.T) {
	want := time.Date(2026, 12, 23, 10, 20, 30, 123_000_000, time.UTC)
	tm := FromTime(want)
	if got := tm.Millis(); got != want.UnixMilli() {
		t.Fatalf("Millis() = %d, want %d", got, want.UnixMilli())
	}
	if got := FromMillis(want.UnixMilli()); !got.Time.Equal(want) {
		t.Fatalf("FromMillis() = %v, want %v", got.Time, want)
	}
	var zero Time
	if zero.Millis() != 0 || !FromMillis(0).Time.IsZero() {
		t.Fatal("零值的毫秒数应是 0，FromMillis(0) 应是零值")
	}
}

func TestTimeJSON(t *testing.T) {
	tm := FromTime(time.Date(2026, 12, 23, 10, 20, 30, 123_000_000, time.UTC))
	if b, err := json.Marshal(tm); err != nil || string(b) != `"2026-12-23T10:20:30.123Z"` {
		t.Fatalf("Marshal = %s, %v", b, err)
	}
	var zero Time
	if b, _ := json.Marshal(zero); string(b) != "null" {
		t.Fatalf("零值应输出 null，实际为 %s", b)
	}
	var got Time
	if err := json.Unmarshal([]byte(`"2026-12-23T18:20:30.123+08:00"`), &got); err != nil || !got.Time.Equal(tm.Time) {
		t.Fatalf("Unmarshal = %v, %v", got.Time, err)
	}
	for _, s := range []string{"null", `""`} {
		if err := json.Unmarshal([]byte(s), &got); err != nil || !got.Time.IsZero() {
			t.Fatalf("%s 应解析为零值，实际为 %v, %v", s, got.Time, err)
		}
	}
	if err := json.Unmarshal([]byte(`"yesterday"`), &got); err == nil {
		t.Fatal("不合法的时间应返回错误")
	}
}

func TestTimeScanAndValue(t *testing.T) {
	const ms = 1_769_483_100_123
	for _, v := range []any{int64(ms), int(ms), float64(ms), "1769483100123", []byte("1769483100123"), time.UnixMilli(ms)} {
		var got Time
		if err := got.Scan(v); err != nil {
			t.Fatalf("Scan(%T): %v", v, err)
		}
		if got.Millis() != ms {
			t.Fatalf("Scan(%T) = %d, want %d", v, got.Millis(), ms)
		}
	}
	var zero Time
	if err := zero.Scan(nil); err != nil || !zero.Time.IsZero() {
		t.Fatalf("NULL 应解析为零值，实际为 %v, %v", zero.Time, err)
	}
	var bad Time
	if err := bad.Scan("soon"); err == nil {
		t.Fatal("无法识别的取值应返回错误")
	}
	if v, err := FromMillis(ms).Value(); err != nil || v != int64(ms) {
		t.Fatalf("Value() = %v, %v", v, err)
	}
}

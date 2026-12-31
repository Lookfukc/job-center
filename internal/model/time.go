package model

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Time 是精确到毫秒的时间点。
//
// 存储为 Unix 毫秒数（整数列）：在 SQLite、MySQL、PostgreSQL 中均为同一种整数，不受数据库和驱动时区设置的影响。
// 零值表示「无此时间」，存储为 0，接口中输出 null。
type Time struct {
	time.Time
}

// Now 是当前时间。
func Now() Time { return Time{time.Now()} }

// FromTime 将 time.Time 转换为 Time。
func FromTime(t time.Time) Time { return Time{t} }

// FromMillis 将 Unix 毫秒数转换为 Time；0 转换为零值。
func FromMillis(ms int64) Time {
	if ms == 0 {
		return Time{}
	}
	return Time{time.UnixMilli(ms)}
}

// Millis 返回 Unix 毫秒数；零值为 0。
func (t Time) Millis() int64 {
	if t.Time.IsZero() {
		return 0
	}
	return t.Time.UnixMilli()
}

// Add 返回推迟 d 之后的时刻。
func (t Time) Add(d time.Duration) Time { return Time{t.Time.Add(d)} }

// Sub 返回 t 晚于 u 的时长。
func (t Time) Sub(u Time) time.Duration { return t.Time.Sub(u.Time) }

// After 说明 t 是否晚于 u。
func (t Time) After(u Time) bool { return t.Time.After(u.Time) }

// Before 说明 t 是否早于 u。
func (t Time) Before(u Time) bool { return t.Time.Before(u.Time) }

// Value 实现 driver.Valuer：写入为整数。
func (t Time) Value() (driver.Value, error) { return t.Millis(), nil }

// Scan 实现 sql.Scanner：支持整数、数字字符串、time.Time；NULL 读为零值。
func (t *Time) Scan(v any) error {
	var ms int64
	switch x := v.(type) {
	case nil:
		*t = Time{}
		return nil
	case int64:
		ms = x
	case int:
		ms = int64(x)
	case float64:
		ms = int64(x)
	case []byte:
		n, err := strconv.ParseInt(string(x), 10, 64)
		if err != nil {
			return fmt.Errorf("时间列的值 %q 解析失败：%w", string(x), err)
		}
		ms = n
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return fmt.Errorf("时间列的值 %q 解析失败：%w", x, err)
		}
		ms = n
	case time.Time:
		*t = Time{x}
		return nil
	default:
		return fmt.Errorf("不支持的时间列类型 %T", v)
	}
	*t = FromMillis(ms)
	return nil
}

// MarshalJSON 输出 RFC 3339 格式（UTC）；零值输出 null。
func (t Time) MarshalJSON() ([]byte, error) {
	if t.Time.IsZero() {
		return []byte("null"), nil
	}
	return json.Marshal(t.UTC().Format(time.RFC3339Nano))
}

// UnmarshalJSON 解析 RFC 3339 格式；null 和空串解析为零值。
func (t *Time) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" || s == `""` {
		*t = Time{}
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, s[1:len(s)-1])
	if err != nil {
		return fmt.Errorf("时间格式须为 RFC 3339: %w", err)
	}
	*t = Time{parsed}
	return nil
}

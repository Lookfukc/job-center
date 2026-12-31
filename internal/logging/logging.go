// Package logging 提供进程统一使用的日志器：全部日志输出经由同一个日志器，每条一行，格式统一。
package logging

import (
	"log/slog"
	"os"
)

// New 按级别和格式（text 或 json）创建日志器，输出到标准输出。
// 级别和格式无法识别时按 info、text 处理：此时配置尚未校验，日志器必须能够创建。
func New(level, format string) *slog.Logger {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

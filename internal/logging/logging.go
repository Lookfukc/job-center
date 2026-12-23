// Package logging 建进程统一使用的日志器：全部输出走同一个日志器，一条一行，格式只有一种。
package logging

import (
	"log/slog"
	"os"
)

// New 按级别和格式（text 或 json）建日志器，输出到标准输出。
// 级别和格式不认识时按 info、text 处理：这时配置还没有校验过，日志器必须建得出来。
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

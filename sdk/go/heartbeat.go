package jobcenter

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"time"
)

const maxResponseBytes = 1 << 20 // 中心的应答最多读这么多

// 线上的心跳。
type heartbeatRequest struct {
	App      string      `json:"app"`
	Address  string      `json:"address"`
	Name     string      `json:"name,omitempty"`
	Version  string      `json:"version,omitempty"`
	Jobs     []jobSpec   `json:"jobs"`
	Settings appSettings `json:"settings"`
}

// appSettings 是这个应用在中心那边的设置，随心跳报上去：中心按最后收到的那一次算，
// 所以同一个应用的几个实例要配成一样的。
type appSettings struct {
	AutoCreate    bool   `json:"autoCreate"`         // 上报的任务自动建档
	Timezone      string `json:"timezone,omitempty"` // 定时表达式按哪个时区算；空是 UTC
	RetentionDays int    `json:"retentionDays"`      // 执行记录和日志保留几天；-1 一直留着
	LogLevel      string `json:"logLevel,omitempty"` // 这边的日志报到中心哪个级别起
}

type heartbeatResponse struct {
	HeartbeatSec int    `json:"heartbeatSec"`
	ServerTime   string `json:"serverTime"`
}

// apiError 是中心给了明确答复的错：status 是 HTTP 状态码（和应答里的 code 是同一个数），msg 是中心说的话。
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string {
	if e.msg == "" {
		return fmt.Sprintf("调度中心回了 %d", e.status)
	}
	return fmt.Sprintf("调度中心回了 %d: %s", e.status, e.msg)
}

// isFinal 判断一个错是不是「重试也不会变」的：中心给了 4xx，并且不是「稍后再试」「请求超时」这两种。
// 网络不通、5xx 都还能再试。
func isFinal(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	return ae.status >= 400 && ae.status < 500 && ae.status != http.StatusRequestTimeout && ae.status != http.StatusTooManyRequests
}

func isNotFound(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == http.StatusNotFound
}

// subtleEqual 比较令牌，用时不随内容变化。
func subtleEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// jitter 在时长上加减一成，免得一群执行器同一时刻一起报心跳。
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return d - d/10 + time.Duration(rand.Int63n(int64(d/5)+1))
}

// heartbeat 报一次心跳，返回中心建议的间隔。
func (e *Executor) heartbeat(ctx context.Context) (time.Duration, error) {
	req := heartbeatRequest{
		App:     e.cfg.App,
		Address: e.Address(),
		Name:    e.cfg.Name,
		Version: e.cfg.Version,
		Jobs:    e.specs(),
		Settings: appSettings{
			AutoCreate:    e.cfg.AutoCreate,
			Timezone:      e.cfg.Timezone,
			RetentionDays: e.cfg.RetentionDays,
			LogLevel:      e.cfg.LogLevel,
		},
	}
	var out heartbeatResponse
	if err := e.call(ctx, http.MethodPost, "/api/v1/executor/heartbeat", req, &out); err != nil {
		return 0, err
	}
	if out.HeartbeatSec <= 0 {
		return defaultHeartbeat, nil
	}
	return time.Duration(out.HeartbeatSec) * time.Second, nil
}

// call 调中心的一个执行器接口：带上令牌，解析统一的应答。
// body 是请求体（nil 表示不带），out 用来接应答里的 data（nil 表示不看）。
func (e *Executor) call(ctx context.Context, method, path string, body, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, e.cfg.Center+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TokenHeader, e.cfg.Token)

	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("联系不上调度中心: %w", err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("读调度中心的应答出错: %w", err)
	}

	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(payload, &env)
	if resp.StatusCode != http.StatusOK {
		msg := env.Msg
		if msg == "" || env.Code == 0 {
			msg = snippet(payload)
		}
		return &apiError{status: resp.StatusCode, msg: msg}
	}
	if env.Code != http.StatusOK {
		return &apiError{status: env.Code, msg: env.Msg}
	}
	if out == nil || len(env.Data) == 0 || bytes.Equal(bytes.TrimSpace(env.Data), []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("调度中心的应答读不出来: %w", err)
	}
	return nil
}

// snippet 取应答的开头一段，用在错误信息里。
func snippet(payload []byte) string {
	s := string(payload)
	if i := bytes.IndexByte(payload, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

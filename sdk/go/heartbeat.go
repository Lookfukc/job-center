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
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxResponseBytes = 1 << 20 // 读取中心应答的最大字节数

// 传输中的心跳格式
type heartbeatRequest struct {
	App      string      `json:"app"`
	Address  string      `json:"address"`
	Name     string      `json:"name,omitempty"`
	Version  string      `json:"version,omitempty"`
	Jobs     []jobSpec   `json:"jobs"`
	Settings appSettings `json:"settings"`
}

// appSettings 是应用在中心侧的设置，随心跳上报：中心以最后收到的一次为准，
// 因此同一应用的各实例必须配置为相同的值。日志级别（Config.LogLevel）只在本程序内过滤日志，中心不读取，不在此列。
type appSettings struct {
	AutoCreate    bool   `json:"autoCreate"`         // 上报的任务自动注册
	Timezone      string `json:"timezone,omitempty"` // 定时表达式所用的时区；为空时为 UTC
	RetentionDays int    `json:"retentionDays"`      // 执行记录和日志的保留天数；-1 表示永久保留
}

type heartbeatResponse struct {
	HeartbeatSec int    `json:"heartbeatSec"`
	ServerTime   string `json:"serverTime"`
	Version      string `json:"version"` // 中心的版本号；0.7.1 之前的中心不返回
}

// minDepVersion 是支持在代码中声明任务依赖（Job.Upstream）的最低中心版本，更早的中心忽略声明的依赖。
var minDepVersion = version{minor: 7, patch: 1}

// depMu 保护 depWarned：判断是否已警告与打日志、置位在同一临界区内，多个执行器的多次心跳之间只打一次。
var (
	depMu     sync.Mutex
	depWarned bool // 「中心版本过低」的警告是否已打过：整个进程只打一次
)

// warnDepUnsupported 在有任务声明了上游、而中心的版本不支持任务依赖时打一条警告，整个进程只打一次。
// 应答中没有版本号（0.7.1 之前的中心）或版本低于 minDepVersion 时视为不支持；
// 解析不出来的版本号（如 dev）视为未知，不警告。
func (e *Executor) warnDepUnsupported(ver string) {
	if !e.hasUpstream() {
		return
	}
	depMu.Lock()
	defer depMu.Unlock()
	if depWarned {
		return
	}
	if ver != "" {
		v, ok := parseVersion(ver)
		if !ok || !v.less(minDepVersion) {
			return
		}
	}
	e.log.Warn("调度中心版本过低，不支持在代码里声明任务依赖，声明的上游暂不生效，请升级调度中心到 "+minDepVersion.String()+" 及以上",
		"center", e.cfg.Center, "version", ver)
	depWarned = true
}

// hasUpstream 判断是否有已注册的任务声明了上游。
func (e *Executor) hasUpstream() bool {
	e.jobsMu.RLock()
	defer e.jobsMu.RUnlock()
	for _, j := range e.jobs {
		if len(j.Upstream) > 0 {
			return true
		}
	}
	return false
}

// version 是解析后的版本号。
type version struct{ major, minor, patch int }

// parseVersion 解析版本号：取 major.minor.patch，可带前导 v，忽略 - 之后的内容（如 v0.7.1-rc1 为 0.7.1），
// 缺少的部分按 0 计。解析不出来返回 false。
func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return version{}, false
	}
	var v version
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, false
		}
		switch i {
		case 0:
			v.major = n
		case 1:
			v.minor = n
		case 2:
			v.patch = n
		}
	}
	return v, true
}

func (v version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

// less 判断 v 是否低于 w。
func (v version) less(w version) bool {
	switch {
	case v.major != w.major:
		return v.major < w.major
	case v.minor != w.minor:
		return v.minor < w.minor
	}
	return v.patch < w.patch
}

// apiError 表示中心返回了明确答复的错误：status 为 HTTP 状态码（与应答中的 code 相同），msg 为中心返回的说明。
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string {
	if e.msg == "" {
		return fmt.Sprintf("调度中心返回 %d", e.status)
	}
	return fmt.Sprintf("调度中心返回 %d：%s", e.status, e.msg)
}

// isFinal 判断错误是否为重试也不会改变结果的错误：中心返回 4xx，且不包括 408（请求超时）与 429（请求过多）。
// 网络不通和 5xx 均可重试。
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

// subtleEqual 以恒定时间比较令牌，耗时不随内容变化。
func subtleEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// jitter 将时长在正负一成范围内随机浮动，避免多个执行器在同一时刻上报心跳。
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return d - d/10 + time.Duration(rand.Int63n(int64(d/5)+1))
}

// heartbeat 上报一次心跳，返回中心建议的间隔。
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
		},
	}
	var out heartbeatResponse
	if err := e.call(ctx, http.MethodPost, "/api/v1/executor/heartbeat", req, &out); err != nil {
		return 0, err
	}
	e.warnDepUnsupported(out.Version)
	if out.HeartbeatSec <= 0 {
		return defaultHeartbeat, nil
	}
	return time.Duration(out.HeartbeatSec) * time.Second, nil
}

// call 调用中心的一个执行器接口：附带令牌，解析统一格式的应答。
// body 为请求体（nil 表示不携带），out 用于接收应答中的 data（nil 表示忽略）。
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
		return fmt.Errorf("无法连接调度中心：%w", err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("读取调度中心应答失败：%w", err)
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
		return fmt.Errorf("调度中心应答解析失败：%w", err)
	}
	return nil
}

// snippet 提取应答的开头部分，用于错误信息。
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

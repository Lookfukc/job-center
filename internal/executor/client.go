// Package executor 是中心调用执行器的那一侧：下发一次执行、终止一次执行、查询一次执行的状态。
//
// 执行器是嵌在业务程序里的一个 HTTP 服务（由 SDK 提供），地址由执行器心跳时报上来。
// 两边的请求都带执行器接入令牌。
package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"
)

// TokenHeader 是执行器接入令牌所在的请求头。
const TokenHeader = "X-Job-Center-Token"

// RunRequest 是中心下发给执行器的一次执行。执行器收下后马上回 200，在后台执行，结果另行报给中心。
type RunRequest struct {
	RunID      string `json:"runId"`
	App        string `json:"app"`
	JobName    string `json:"jobName"`
	Param      string `json:"param"`
	TimeoutSec int    `json:"timeoutSec"`  // 单次执行的最长秒数；0 是不限制
	Attempt    int    `json:"attempt"`     // 0 是第一次，1、2… 是第几次重试
	Triggered  string `json:"triggeredAt"` // 中心登记这次执行的时刻，RFC 3339

	// 分片广播时带上：ShardIndex 是这一片的编号（从 0 数），ShardTotal 是一共几片。不分片的执行两项都是 0。
	ShardIndex int `json:"shardIndex,omitempty"`
	ShardTotal int `json:"shardTotal,omitempty"`
}

// RunStatus 是执行器所知的某一次执行的状态。
type RunStatus struct {
	Status   string `json:"status"` // running、success、failed
	Result   string `json:"result"`
	Error    string `json:"error"`
	Started  string `json:"startedAt"`
	Finished string `json:"finishedAt"`
}

// ErrUnknown：执行器不认识这次执行，多半是执行器重启过。
var ErrUnknown = errors.New("执行器不认识这次执行")

// ErrUncertain：请求发出去了却没有拿到明确的应答（等超时、连接中途断开）。执行器可能已经收到了。
// 下发执行时遇到它，中心不能当成「没发出去」，要把这次执行记成结果不明。
var ErrUncertain = errors.New("没有拿到执行器的明确应答")

// Client 调用执行器。
type Client struct {
	token string
	http  *http.Client
}

// NewClient 建调用执行器的客户端。token 是执行器接入令牌。
func NewClient(token string) *Client {
	return &Client{token: token, http: &http.Client{Timeout: 5 * time.Second}}
}

// Run 把一次执行下发给执行器。
func (c *Client) Run(ctx context.Context, address string, req RunRequest) error {
	return c.call(ctx, http.MethodPost, address, "/run", req, nil)
}

// Kill 让执行器终止一次还在跑的执行。
func (c *Client) Kill(ctx context.Context, address, runID string) error {
	return c.call(ctx, http.MethodPost, address, "/kill", map[string]string{"runId": runID}, nil)
}

// Status 向执行器查询一次执行的状态。执行器不认识这次执行时返回 ErrUnknown。
func (c *Client) Status(ctx context.Context, address, runID string) (*RunStatus, error) {
	var out RunStatus
	if err := c.call(ctx, http.MethodGet, address, "/run/"+runID+"/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) call(ctx context.Context, method, address, path string, body, out any) error {
	if !ValidAddress(address) {
		return fmt.Errorf("执行器的地址 %q 不是 host:port 的写法", address)
	}
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TokenHeader, c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		if uncertain(err) {
			return fmt.Errorf("联系不上执行器 %s: %w", address, errors.Join(ErrUncertain, err))
		}
		return fmt.Errorf("联系不上执行器 %s: %w", address, err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound && out != nil {
		return ErrUnknown
	}
	if resp.StatusCode >= 500 {
		// 5xx 多半来自执行器前面的代理或者执行器自己出的事：收没收到说不清。
		return fmt.Errorf("执行器 %s 回了 %d: %s: %w", address, resp.StatusCode, snippet(payload), ErrUncertain)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("执行器 %s 回了 %d: %s", address, resp.StatusCode, snippet(payload))
	}
	if out != nil && len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, out); err != nil {
			return fmt.Errorf("执行器 %s 的应答读不懂: %w", address, err)
		}
	}
	return nil
}

func snippet(b []byte) string {
	s := string(bytes.TrimSpace(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	if s == "" {
		s = "(没有内容)"
	}
	return s
}

// uncertain 判断一个传输错误是「没送到」还是「送到了但没拿到应答」：等超时、连接被重置、应答中途断开都算说不清。
func uncertain(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}

// ValidAddress 说明执行器的地址是不是 host:port 的写法。
func ValidAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	return err == nil && host != "" && port != ""
}

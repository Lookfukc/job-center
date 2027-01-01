// Package executor 实现中心调用执行器的一侧：下发执行、终止执行、查询执行状态。
//
// 执行器是嵌入业务程序的 HTTP 服务（由 SDK 提供），地址由执行器通过心跳上报。
// 双方的请求均携带执行器令牌。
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

// TokenHeader 是携带执行器令牌的请求头。
const TokenHeader = "X-Job-Center-Token"

// RunRequest 是中心下发给执行器的一次执行。执行器接收后立即返回 200，在后台执行，结果另行上报中心。
type RunRequest struct {
	RunID      string `json:"runId"`
	App        string `json:"app"`
	JobName    string `json:"jobName"`
	Param      string `json:"param"`
	TimeoutSec int    `json:"timeoutSec"`  // 单次执行的最长时长（秒）；0 表示不限制
	Attempt    int    `json:"attempt"`     // 0 表示首次执行，1、2… 表示第几次重试
	Triggered  string `json:"triggeredAt"` // 中心创建该执行记录的时刻，RFC 3339

	// 分片广播时携带：ShardIndex 为分片编号（从 0 开始），ShardTotal 为分片总数。非分片执行两项均为 0。
	ShardIndex int `json:"shardIndex,omitempty"`
	ShardTotal int `json:"shardTotal,omitempty"`
}

// RunStatus 是执行器记录的某次执行的状态。
type RunStatus struct {
	Status   string `json:"status"` // running、success、failed
	Result   string `json:"result"`
	Error    string `json:"error"`
	Started  string `json:"startedAt"`
	Finished string `json:"finishedAt"`
}

// ErrUnknown 表示执行器中不存在该执行记录，通常因执行器重启所致。
var ErrUnknown = errors.New("执行器中不存在该执行记录")

// ErrUncertain 表示请求已发出但未收到明确应答（等待超时、连接中途断开），执行器可能已收到请求。
// 下发执行时遇到该错误，中心不得视为「未下发」，须将该次执行记为失联。
var ErrUncertain = errors.New("未收到执行器的明确应答")

// Client 用于调用执行器。
type Client struct {
	token string
	http  *http.Client
}

// NewClient 创建调用执行器的客户端。token 为执行器令牌。
func NewClient(token string) *Client {
	return &Client{token: token, http: &http.Client{Timeout: 5 * time.Second}}
}

// Run 向执行器下发一次执行。
func (c *Client) Run(ctx context.Context, address string, req RunRequest) error {
	return c.call(ctx, http.MethodPost, address, "/run", req, nil)
}

// Kill 请求执行器终止一次执行中的执行。
func (c *Client) Kill(ctx context.Context, address, runID string) error {
	return c.call(ctx, http.MethodPost, address, "/kill", map[string]string{"runId": runID}, nil)
}

// Status 向执行器查询一次执行的状态。执行器中不存在该执行记录时返回 ErrUnknown。
func (c *Client) Status(ctx context.Context, address, runID string) (*RunStatus, error) {
	var out RunStatus
	if err := c.call(ctx, http.MethodGet, address, "/run/"+runID+"/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) call(ctx context.Context, method, address, path string, body, out any) error {
	if !ValidAddress(address) {
		return fmt.Errorf("执行器地址 %q 不是 host:port 格式", address)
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
			return fmt.Errorf("无法连接执行器 %s: %w", address, errors.Join(ErrUncertain, err))
		}
		return fmt.Errorf("无法连接执行器 %s: %w", address, err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound && out != nil {
		return ErrUnknown
	}
	if resp.StatusCode >= 500 {
		// 5xx 通常来自执行器前置的代理或执行器自身的异常：无法确定请求是否已收到。
		return fmt.Errorf("执行器 %s 返回 %d: %s: %w", address, resp.StatusCode, snippet(payload), ErrUncertain)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("执行器 %s 返回 %d: %s", address, resp.StatusCode, snippet(payload))
	}
	if out != nil && len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, out); err != nil {
			return fmt.Errorf("执行器 %s 的应答无法解析: %w", address, err)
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
		s = "(无内容)"
	}
	return s
}

// uncertain 判断传输错误属于「未送达」还是「已送达但未收到应答」：等待超时、连接被重置、应答中途断开均视为无法确定。
func uncertain(err error) bool {
	// 连都没连上，执行器不可能收到这次请求：比如拨号超时。这时按「没下发」算，可以放心重试。
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}

// ValidAddress 判断执行器地址是否为 host:port 格式。
func ValidAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	return err == nil && host != "" && port != ""
}

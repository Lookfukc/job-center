package executor

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 请求发出去之前就失败的（没连上执行器）不算结果未知，可以放心重试；发出去了没读到应答的才算。
func TestUncertain(t *testing.T) {
	// 没人监听的端口：连接被拒
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL[len("http://"):]
	srv.Close()
	_, refused := net.DialTimeout("tcp", addr, time.Second)

	// 连不上的地址：拨号超时
	_, dialTimeout := net.DialTimeout("tcp", "10.255.255.1:81", 200*time.Millisecond)

	for _, err := range []error{refused, dialTimeout} {
		var op *net.OpError
		if err == nil || !errors.As(err, &op) || op.Op != "dial" {
			continue // 这个环境里没有拿到拨号错误，看另一个
		}
		if uncertain(err) {
			t.Fatalf("没连上执行器时请求没有发出去，不应算结果未知: %v", err)
		}
	}
	if opErr, ok := dialTimeout.(*net.OpError); !ok || !opErr.Timeout() {
		t.Log("这个环境里拨号 10.255.255.1 没有超时，拨号超时的情形没有测到:", dialTimeout)
	}

	// 请求已发出，等应答超时
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(2 * time.Second) }))
	defer slow.Close()
	resp, err := (&http.Client{Timeout: 200 * time.Millisecond}).Get(slow.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("这个请求应该超时")
	}
	if !uncertain(err) {
		t.Fatalf("等应答超时时请求可能已被执行器收到，应算结果未知: %v", err)
	}

	// 应答读了一半连接断了：也算结果未知；别的错误不算
	if !uncertain(io.ErrUnexpectedEOF) || uncertain(errors.New("别的问题")) {
		t.Fatal("应答不完整应算结果未知，别的错误不算")
	}
}

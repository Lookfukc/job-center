package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestInDocker(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { dockerEnvFile = "/.dockerenv" })

	dockerEnvFile = filepath.Join(dir, "missing")
	if inDocker() {
		t.Error("没有标记文件时不算在容器里")
	}
	dockerEnvFile = filepath.Join(dir, "dockerenv")
	if err := os.WriteFile(dockerEnvFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !inDocker() {
		t.Error("有标记文件时算在容器里")
	}
}

func TestDisplayAddr(t *testing.T) {
	cases := map[string]string{
		":8080":            "127.0.0.1:8080",
		"0.0.0.0:9000":     "127.0.0.1:9000",
		"[::]:8080":        "127.0.0.1:8080",
		"127.0.0.1:8080":   "127.0.0.1:8080",
		"192.168.1.2:8080": "192.168.1.2:8080",
	}
	for in, want := range cases {
		if got := displayAddr(in); got != want {
			t.Errorf("displayAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPortOf(t *testing.T) {
	if got := portOf(":9000"); got != "9000" {
		t.Errorf("portOf(:9000) = %q", got)
	}
	if got := portOf("bad"); got != "8080" {
		t.Errorf("取不出端口时按默认端口算, got %q", got)
	}
}

func TestProbeAddr(t *testing.T) {
	t.Setenv("JOB_CENTER_ADDRESS", " 0.0.0.0:9100 ")
	if got := probeAddr(""); got != "127.0.0.1:9100" {
		t.Errorf("probeAddr(\"\") 应读环境变量: %q", got)
	}
	if got := probeAddr(":9200"); got != "127.0.0.1:9200" {
		t.Errorf("显式给的地址优先: %q", got)
	}
}

func TestHealthcheckExitCodes(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer down.Close()

	if code := healthcheck(ok.URL[len("http://"):]); code != 0 {
		t.Errorf("健康时应返回 0, got %d", code)
	}
	if code := healthcheck(down.URL[len("http://"):]); code != 1 {
		t.Errorf("不健康时应返回 1, got %d", code)
	}
	if code := healthcheck("127.0.0.1:1"); code != 1 {
		t.Errorf("连不上时应返回 1, got %d", code)
	}
}

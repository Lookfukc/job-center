//go:build e2e

package jobcenter_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"testing"
	"time"

	jobcenter "github.com/Lookfukc/job-center/sdk/go"
)

// 分片广播：两个执行器均上报任务，中心将一次触发分为两片、每片下发到一个实例，任务中通过 Shard 获取自己的分片号。
func TestShardBroadcastAgainstCenter(t *testing.T) {
	center := startCenter(t)
	a := &api{base: center.base, client: &http.Client{Timeout: 10 * time.Second}}
	data := a.call(t, http.MethodPost, "/api/v1/auth/login", map[string]string{"userName": adminUser, "password": adminPassword})
	a.token = fmt.Sprint(obj(data)["access_token"])
	if a.token == "" {
		t.Fatal("登录未返回 access_token")
	}

	got := make(chan string, 8)
	start := func(name string) {
		t.Helper()
		exe, err := jobcenter.New(jobcenter.Config{
			Center: center.base, Token: executorToken, App: appName, Name: name, Version: "e2e",
			Address:    "127.0.0.1:0", // 中心同在本机，不经过网卡
			AutoCreate: true,
			Logger:     testLogger(t),
		})
		if err != nil {
			t.Fatalf("创建执行器 %s 失败: %v", name, err)
		}
		exe.MustRegister(jobcenter.Job{
			Name: "shard", Title: "分片", RouteStrategy: jobcenter.RouteShard,
			Run: func(ctx context.Context) (string, error) {
				index, total := jobcenter.Shard(ctx)
				msg := fmt.Sprintf("%d/%d", index, total)
				jobcenter.Logger(ctx).Info("处理本实例的分片", "分片", msg)
				got <- msg
				return "片 " + msg, nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		exited := make(chan error, 1)
		go func() { exited <- exe.Start(ctx) }()
		t.Cleanup(func() {
			cancel()
			select {
			case <-exited:
			case <-time.After(20 * time.Second):
				t.Error("执行器未停止")
			}
		})
	}
	start("inst-1")
	start("inst-2")

	// 两个实例均上报心跳、中心注册任务后再触发
	waitFor(t, "任务注册", 15*time.Second, func() bool { return jobMap(t, a)["shard"] != nil })
	waitFor(t, "两个实例上线", 15*time.Second, func() bool {
		return len(list(a.call(t, http.MethodGet, "/api/v1/instances?app="+appName, nil))) == 2
	})
	runID := trigger(t, a, jobMap(t, a), "shard", "")

	// 两个实例各收到一份，分片号为 0 和 1
	var shards []string
	for len(shards) < 2 {
		select {
		case s := <-got:
			shards = append(shards, s)
		case <-time.After(15 * time.Second):
			t.Fatalf("15 秒后仅收到 %d 片: %v", len(shards), shards)
		}
	}
	sort.Strings(shards)
	if shards[0] != "0/2" || shards[1] != "1/2" {
		t.Fatalf("应为 0/2 和 1/2 两片: %v", shards)
	}

	// 两条执行记录均成功、各带自己的分片号；触发时创建的那一条为第 0 片
	waitFor(t, "两片都结束", 15*time.Second, func() bool {
		rows := runs(t, a, "shard")
		if len(rows) != 2 {
			return false
		}
		for _, r := range rows {
			if obj(r)["status"] != "success" {
				return false
			}
		}
		return true
	})
	seen := map[float64]bool{}
	for _, r := range runs(t, a, "shard") {
		m := obj(r)
		if num(m, "shardTotal") != 2 || m["result"] != fmt.Sprintf("片 %d/2", int(num(m, "shardIndex"))) {
			t.Errorf("执行记录的分片号错误: %v", m)
		}
		seen[num(m, "shardIndex")] = true
	}
	if !seen[0] || !seen[1] {
		t.Errorf("两条记录的分片号应为 0 和 1: %v", seen)
	}
	if first := waitRun(t, a, runID, 15*time.Second); num(first, "shardIndex") != 0 || num(first, "shardTotal") != 2 {
		t.Errorf("创建的那一次应为第 0 片: %v", first)
	}
}

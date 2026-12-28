// 接入 job-center 的最小例子：两个任务，一个每 10 秒跑一次，一个只能手动执行。
//
// 先起一个调度中心，再设好环境变量运行：
//
//	set JOB_CENTER_SERVER=http://127.0.0.1:8080
//	set JOB_CENTER_APP=demo
//	set JOB_CENTER_EXECUTOR_TOKEN=和中心一样的接入令牌（至少 16 位）
//	set JOB_CENTER_EXECUTOR_ADVERTISE=127.0.0.1:9700
//
//	go run ./example
//
// 最后一个变量是中心回调本程序用的地址，中心要能访问到它。不设的话程序自己挑一块网卡上的地址，
// 挑错了（容器里、有多块网卡时）就在中心的「执行器」页面上把任务下发给它，会一直连不上。
//
// 配置写在程序自己的配置文件里时，main 的开头改成把那一段交给 jobcenter.Configure，见 README 的「配置」。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"time"

	jobcenter "github.com/Lookfukc/job-center/sdk/go"
)

// main 里只管启动。配置（中心在哪、我是谁、令牌）从环境变量读，执行器在启动时才建。
//
// Run 一直跑到按 Ctrl+C 或收到 SIGTERM：那时先不再接新任务，等正在跑的任务做完（最多 10 秒）再退出。
func main() {
	if err := jobcenter.Run(); err != nil {
		slog.Error("执行器退出", "err", err)
		os.Exit(1)
	}
}

// 任务放在各自的业务代码里，每个任务一行登记。这里为了例子放在一个文件里。
func init() {
	// 每 10 秒报一次数。失败后隔 5 秒重试，最多两次。
	jobcenter.MustRegister(jobcenter.Job{
		Name:          "tick",
		Title:         "报数",
		Cron:          jobcenter.Every(10 * time.Second), // 每 10 秒
		Timeout:       time.Minute,
		RetryCount:    2,
		RetryInterval: 5 * time.Second,
		Run: func(ctx context.Context) (string, error) {
			log := jobcenter.Logger(ctx)
			log.Info("报数", "执行编号", jobcenter.RunID(ctx), "第几次", jobcenter.Attempt(ctx))
			if n := rand.Intn(5); n == 0 {
				return "", fmt.Errorf("随机失败（这次抽到 %d）", n)
			}
			return fmt.Sprintf("第 %d 次，抽到了数", jobcenter.Attempt(ctx)), nil
		},
	})

	// 不定时：在页面上点「立即执行」才跑，参数也由点的那一下给。
	jobcenter.MustRegister(jobcenter.Job{
		Name:  "greet",
		Title: "打招呼",
		Run: func(ctx context.Context) (string, error) {
			name := jobcenter.Param(ctx)
			if name == "" {
				return "", errors.New("没给参数：在页面上填要打招呼的名字")
			}
			// 耗时的操作把 ctx 传下去。到了超时时间、有人点了终止，ctx 会被取消，操作跟着停下。
			if err := wave(ctx); err != nil {
				return "", err
			}
			return "你好，" + name, nil
		},
	})
}

func wave(ctx context.Context) error {
	select {
	case <-time.After(300 * time.Millisecond):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

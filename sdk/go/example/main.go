// 接入 job-center 的最小示例：两个独立任务（一个每 10 秒执行一次，一个仅支持手动执行），加一个由上游触发、不定时的任务。
//
// 先启动调度中心，再设置环境变量后运行：
//
//	set JOB_CENTER_SERVER=http://127.0.0.1:8080
//	set JOB_CENTER_APP=demo
//	set JOB_CENTER_EXECUTOR_TOKEN=与中心配置相同的执行器令牌（至少 16 位）
//	set JOB_CENTER_EXECUTOR_ADVERTISE=127.0.0.1:9700
//
//	go run ./example
//
// 最后一个变量是中心回调本程序使用的地址，中心须能访问该地址。未设置时程序自行选取一块网卡上的地址；
// 选取错误时（容器中或多网卡环境），中心在控制台「执行器」页下发任务会一直无法连接。
//
// 配置写在程序自身的配置文件中时，在 main 开头改为将该配置段交给 jobcenter.Configure，见 README 的「配置」。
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

// main 只负责启动。配置（中心地址、应用名、令牌）从环境变量读取，执行器在启动时创建。
//
// Run 运行至按下 Ctrl+C 或收到 SIGTERM：此时先停止接收新任务，等待运行中的任务结束（最多 10 秒）后退出。
func main() {
	if err := jobcenter.Run(); err != nil {
		slog.Error("执行器退出", "err", err)
		os.Exit(1)
	}
}

// 任务放在各自的业务代码中，每个任务一行注册。本示例为便于演示放在同一个文件中。
func init() {
	// 每 10 秒上报一次数字。失败后间隔 5 秒重试，最多两次。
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
				return "", fmt.Errorf("随机失败（本次随机数为 %d）", n)
			}
			return fmt.Sprintf("第 %d 次，随机数非 0", jobcenter.Attempt(ctx)), nil
		},
	})

	// 不按定时触发：仅在控制台手动执行时运行，参数由手动执行时传入。
	jobcenter.MustRegister(jobcenter.Job{
		Name:  "greet",
		Title: "打招呼",
		Run: func(ctx context.Context) (string, error) {
			name := jobcenter.Param(ctx)
			if name == "" {
				return "", errors.New("缺少参数：在控制台填写要打招呼的名字")
			}
			// 耗时操作须传递 ctx。到达超时时间或任务被终止时，ctx 会被取消，操作随之停止。
			if err := wave(ctx); err != nil {
				return "", err
			}
			return "你好，" + name, nil
		},
	})
	// 由上游触发，不定时：tick 每次执行成功后跟着执行一次；tick 失败时本任务记「已跳过」，不执行。
	// 上游按任务名声明，须是同一应用内的任务。声明随心跳上报给中心，在中心的「依赖关系」页上可以看到这条连线。
	jobcenter.MustRegister(jobcenter.Job{
		Name:     "summary",
		Title:    "汇总",
		Upstream: []string{"tick"},
		DepMode:  jobcenter.DepAll, // 全部上游都成功才触发；这是默认值，可省略
		Run: func(ctx context.Context) (string, error) {
			jobcenter.Logger(ctx).Info("上游执行成功，开始汇总")
			return "已汇总", nil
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

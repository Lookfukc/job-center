package jobcenter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sort"
	"sync"
	"syscall"
)

// 这一组是包级的快捷方式：程序中只有一个执行器时，无需传递 *Executor。
//
// 任意包中均可直接调用 Register（放在 init 或各自的业务注册函数中），main 中调用一次 Run（或 Start、Attach）。
// 执行器在首次使用时创建，读取那一刻的环境变量（ConfigFromEnv 加 New）；main 中调用过 Configure 时，按其提供的配置创建。
//
// 需要自行管理配置时（如在测试中替换中心地址），使用 New 创建执行器，再调用其方法。
// 两种方式择一使用，不应混用：这里的函数操作的是 SDK 自身持有的那一个执行器。

var (
	defaultMu  sync.Mutex
	defaultExe *Executor // 已创建的默认执行器
	defaultErr error     // 创建失败的原因；之后每次均返回该错误
	defaultCfg *Config   // Configure 提供的配置；未提供时按环境变量创建
	pending    []Job     // 默认执行器创建前注册的任务，创建时一并注册
	pendingSet map[string]struct{}
)

// errDisabled 是配置 enabled: false 时 Default 和 New 返回的错误。
var errDisabled = errors.New("job-center 执行器未启用（配置 enabled: false）")

// Default 返回默认执行器，首次调用时按配置创建：调用过 Configure 时使用其提供的配置，否则使用环境变量。
// 创建失败（配置缺项或不合法）时返回错误，之后每次均返回同一个错误。
func Default() (*Executor, error) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	return defaultExecutor()
}

// defaultExecutor 返回默认执行器，不存在时创建；调用方须持有 defaultMu。
func defaultExecutor() (*Executor, error) {
	if defaultExe != nil || defaultErr != nil {
		return defaultExe, defaultErr
	}
	if defaultCfg != nil && defaultCfg.Disabled {
		defaultErr = errDisabled
		return nil, defaultErr
	}
	cfg := ConfigFromEnv()
	if defaultCfg != nil {
		cfg = *defaultCfg
	}
	exe, err := New(cfg)
	if err != nil {
		defaultErr = err
		return nil, err
	}
	for _, job := range pending {
		if err := exe.Register(job); err != nil {
			defaultErr = err
			return nil, err
		}
	}
	pending, pendingSet = nil, nil
	defaultExe = exe
	return exe, nil
}

// Configure 用程序配置文件中 job-center 配置段配置默认执行器，键名见 ConfigFromMap。
//
// 须在 main 开头、首次使用默认执行器（Run、Start、Attach、HTTPHandler）之前调用：
//
//	var file struct {
//		JobCenter map[string]any `yaml:"job-center"` // 程序自身配置文件中的配置段；TOML 的 tag 为 `toml:"job-center"`
//	}
//	if err := yaml.Unmarshal(data, &file); err != nil {
//		log.Fatal(err)
//	}
//	if err := jobcenter.Configure(file.JobCenter); err != nil {
//		log.Fatal(err)
//	}
//
// 配置缺项、存在不支持的键或值的类型错误时立即返回错误，无需等到启动。
// 默认执行器创建后调用不生效，返回错误。
func Configure(section map[string]any) error {
	cfg, err := ConfigFromMap(section)
	if err != nil {
		return err
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultExe != nil || defaultErr != nil {
		return errors.New("默认执行器已创建：Configure 须在 Run、Start、Attach 之前调用")
	}
	defaultCfg = &cfg
	return nil
}

// Register 将任务注册到默认执行器。默认执行器尚未创建时先暂存，创建时（首次 Run、Start、Attach）一并注册。
// 设置不合法或与已注册的任务重名时立即返回错误。
func Register(job Job) error {
	if err := job.validate(); err != nil {
		return err
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	// 配置关闭执行器时任务照常注册（仅暂存，不会执行），程序无需为此分支处理
	if (defaultExe == nil && defaultErr == nil) || (defaultCfg != nil && defaultCfg.Disabled) {
		if _, dup := pendingSet[job.Name]; dup {
			return fmt.Errorf("任务 %s 重复注册", job.Name)
		}
		if pendingSet == nil {
			pendingSet = map[string]struct{}{}
		}
		pendingSet[job.Name] = struct{}{}
		job.Upstream = slices.Clone(job.Upstream) // 不保留调用方切片的引用，理由见 Executor.Register
		pending = append(pending, job)
		return nil
	}
	exe, err := defaultExecutor()
	if err != nil {
		return err
	}
	return exe.Register(job)
}

// MustRegister 注册一个任务，出错时直接 panic。任务设置固定在代码中，出错即程序编写错误。
func MustRegister(job Job) {
	if err := Register(job); err != nil {
		panic(err)
	}
}

// Jobs 返回注册在默认执行器上的任务名（执行器尚未创建时包含暂存的任务），按字母顺序排列。
func Jobs() []string {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	names := make([]string, 0, len(pending))
	for _, job := range pending {
		names = append(names, job.Name)
	}
	if defaultExe != nil {
		names = append(names, defaultExe.Jobs()...)
	}
	sort.Strings(names)
	return names
}

// Run 启动默认执行器并运行至程序退出：自行监听 Ctrl+C、SIGTERM。通常放在 main 的最后一行。
// 默认执行器创建失败时返回错误。配置 enabled: false 时不连接中心、不监听端口，仍等待至程序退出。
func Run() error {
	exe, err := Default()
	if errors.Is(err, errDisabled) {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		<-ctx.Done()
		return nil
	}
	if err != nil {
		return err
	}
	return exe.Run()
}

// Start 启动默认执行器并运行至 ctx 结束，再等待运行中的任务结束。ctx 通常传入程序的主上下文。
// 配置 enabled: false 时不执行任何操作，等待至 ctx 结束后返回 nil。
func Start(ctx context.Context) error {
	exe, err := Default()
	if errors.Is(err, errDisabled) {
		<-ctx.Done()
		return nil
	}
	if err != nil {
		return err
	}
	return exe.Start(ctx)
}

// Attach 启动默认执行器但不监听端口，接口通过 Handler 挂载到程序已有的 HTTP 服务上，运行至 ctx 结束。
// 配置 enabled: false 时行为与 Start 相同。
func Attach(ctx context.Context) error {
	exe, err := Default()
	if errors.Is(err, errDisabled) {
		<-ctx.Done()
		return nil
	}
	if err != nil {
		return err
	}
	return exe.Attach(ctx)
}

// HTTPHandler 返回默认执行器的 http.Handler，供 Attach 使用（任务方法的类型已命名为 Handler，故此处带 HTTP 前缀）。
// 默认执行器创建失败或配置 enabled: false 时，返回的 Handler 对所有请求均返回 503，原因写在应答中。
func HTTPHandler() http.Handler {
	exe, err := Default()
	if err != nil {
		why := "job-center 执行器配置错误：" + err.Error()
		if errors.Is(err, errDisabled) {
			why = err.Error()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, why, http.StatusServiceUnavailable)
		})
	}
	return exe.Handler()
}

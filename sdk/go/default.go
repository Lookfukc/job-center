package jobcenter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
)

// 这一组是包级的快捷方式：程序里只有一个执行器时，不用把 *Executor 传来传去。
//
// 任何包里都能直接 Register（放在自己的 init 里，或者各自业务的登记函数里），main 里调一次 Run（或 Start、Attach）。
// 执行器在第一次用到时才建，读的是那一刻的环境变量（ConfigFromEnv 加 New）；main 里调过 Configure 的话，按它给的配置建。
//
// 想自己管配置（比如在测试里换掉中心地址），用 New 建一个执行器，再用它的方法。
// 两种写法选一种，不要混用：这里的函数管的是 SDK 自己持有的那一个执行器。

var (
	defaultMu  sync.Mutex
	defaultExe *Executor // 建好的默认执行器
	defaultErr error     // 建失败的原因；之后每次都返回它
	defaultCfg *Config   // Configure 给的配置；没有就按环境变量建
	pending    []Job     // 默认执行器还没建时登记的任务，建的时候一并登记
	pendingSet map[string]struct{}
)

// errDisabled 是配置里 enabled: false 时 Default 和 New 返回的错误。
var errDisabled = errors.New("job-center 执行器没有启用（配置里 enabled: false）")

// Default 返回默认执行器，第一次调用时按配置建：调过 Configure 就是它给的配置，不然是环境变量。
// 建不出来（配置缺项、不合法）返回错误，之后每次都返回同一个错误。
func Default() (*Executor, error) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	return defaultExecutor()
}

// defaultExecutor 取默认执行器，没有就建一个；调用方要持有 defaultMu。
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

// Configure 用程序配置文件里 job-center 这一段配置默认执行器，键名见 ConfigFromMap。
//
// 放在 main 的开头、第一次用到默认执行器（Run、Start、Attach、HTTPHandler）之前：
//
//	var file struct {
//		JobCenter map[string]any `yaml:"job-center"` // 程序自己的配置文件里那一段；TOML 的 tag 是 `toml:"job-center"`
//	}
//	if err := yaml.Unmarshal(data, &file); err != nil {
//		log.Fatal(err)
//	}
//	if err := jobcenter.Configure(file.JobCenter); err != nil {
//		log.Fatal(err)
//	}
//
// 配置缺项、有不认识的键、值的类型不对时当场报错，不用等到启动。
// 默认执行器已经建好之后调用不起作用，返回错误。
func Configure(section map[string]any) error {
	cfg, err := ConfigFromMap(section)
	if err != nil {
		return err
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultExe != nil || defaultErr != nil {
		return errors.New("默认执行器已经建好了，Configure 要在 Run、Start、Attach 之前调用")
	}
	defaultCfg = &cfg
	return nil
}

// Register 把任务登记到默认执行器上。默认执行器还没建时先记下来，建的时候（第一次 Run、Start、Attach）一并登记。
// 设置不合法、和已经登记的任务重名，当场报错。
func Register(job Job) error {
	if err := job.validate(); err != nil {
		return err
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	// 执行器被配置关掉时任务照常登记（先记着，不会跑），程序不用为它分支
	if (defaultExe == nil && defaultErr == nil) || (defaultCfg != nil && defaultCfg.Disabled) {
		if _, dup := pendingSet[job.Name]; dup {
			return fmt.Errorf("任务 %s 重复注册", job.Name)
		}
		if pendingSet == nil {
			pendingSet = map[string]struct{}{}
		}
		pendingSet[job.Name] = struct{}{}
		pending = append(pending, job)
		return nil
	}
	exe, err := defaultExecutor()
	if err != nil {
		return err
	}
	return exe.Register(job)
}

// MustRegister 登记一个任务，出错直接 panic。设置是写死在代码里的，错了就是程序写错了。
func MustRegister(job Job) {
	if err := Register(job); err != nil {
		panic(err)
	}
}

// Jobs 返回登记在默认执行器上的任务名（执行器还没建的，算上先记下来的那些），按字母顺序。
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

// Run 启动默认执行器，一直跑到程序退出：自己听 Ctrl+C、SIGTERM。一般放在 main 的最后一行。
// 默认执行器建不出来时返回错误。配置里 enabled: false 时不连中心、不监听端口，只是照样等到程序退出。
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

// Start 启动默认执行器，一直跑到 ctx 结束，再等正在跑的任务收尾。ctx 传程序的主上下文最合适。
// 配置里 enabled: false 时什么都不做，等到 ctx 结束返回 nil。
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

// Attach 不监听端口地启动默认执行器，接口用 Handler 挂到程序已有的 HTTP 服务上，一直跑到 ctx 结束。
// 配置里 enabled: false 时同 Start。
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

// HTTPHandler 返回默认执行器的 http.Handler，给 Attach 用（任务方法的类型已经叫 Handler，所以这里多两个字）。
// 默认执行器建不出来、或者配置里 enabled: false 时，返回的 Handler 对任何请求都回 503，原因写在应答里。
func HTTPHandler() http.Handler {
	exe, err := Default()
	if err != nil {
		why := "job-center 执行器没有配置好：" + err.Error()
		if errors.Is(err, errDisabled) {
			why = err.Error()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, why, http.StatusServiceUnavailable)
		})
	}
	return exe.Handler()
}

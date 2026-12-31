// job-center 是定时任务调度中心：单个进程、单个端口、单个配置文件。
//
// 调度中心按任务配置的定时表达式将任务下发给执行器，并记录每次执行的结果和日志。控制台、管理接口和执行器接口
// 共用同一个端口，数据存储在关系数据库中。自动注册、时区、日志保留天数等设置随应用生效，由业务程序写入
// 各自的执行器配置，随心跳上报；调度中心自身的配置仅包括监听地址、数据库、管理员账号和执行器令牌。
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
	// 将时区数据库编入二进制：镜像中没有 /usr/share/zoneinfo，执行器配置中的 timezone 仍可识别。
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/api"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/audit"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	consoleui "github.com/Lookfukc/job-center/internal/console"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/logging"
	"github.com/Lookfukc/job-center/internal/metrics"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/report"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/scheduler"
	"github.com/Lookfukc/job-center/internal/store"
)

var version = "0.7.0"

// usage 是命令行用法说明，-h 或参数错误时输出。
const usage = `用法：
  job-center [-c 配置文件]                        启动
  job-center healthcheck [监听地址] [-c 配置文件]   检查健康检查接口：正常返回 0，异常返回 1
  job-center version                             打印版本

  -c  配置文件路径。未指定时依次查找启动目录下的 config.yaml 和 /etc/job-center/config.yaml；
      均不存在时仅使用环境变量。每一项均可通过环境变量设置（如 JOB_CENTER_ADMIN_PASSWORD），环境变量优先。
`

func main() {
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "healthcheck":
			os.Exit(healthcheckCommand(args[1:]))
		case "version":
			fmt.Println("job-center", version)
			return
		case "help":
			fmt.Print(usage)
			return
		}
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	os.Exit(run(args))
}

// flags 解析命令行中的 -c，返回配置文件路径（未指定 -c 时为空串，表示自动查找）和 -c 之外的位置参数（不存在时为空串）。
func flags(args []string) (path, arg string, err error) {
	fs := flag.NewFlagSet("job-center", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&path, "c", "", "配置文件")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() > 1 {
		return "", "", fmt.Errorf("未知参数：%s", strings.Join(fs.Args()[1:], " "))
	}
	return path, fs.Arg(0), nil
}

// badFlags 在参数错误时输出用法并返回退出码 2；指定 -h 时仅输出用法，返回 0。
func badFlags(err error) int {
	fmt.Fprintln(os.Stderr, "job-center:", err)
	fmt.Fprint(os.Stderr, usage)
	if err == flag.ErrHelp {
		return 0
	}
	return 2
}

// run 执行从启动到退出的完整流程，返回进程退出码。
func run(args []string) int {
	path, extra, err := flags(args)
	if err != nil {
		return badFlags(err)
	}
	if extra != "" {
		return badFlags(fmt.Errorf("未知参数：%s", extra))
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "job-center:", err)
		return 1
	}
	// 日志级别固定为 info：中心日志仅包含启动信息和错误原因；详细的任务执行日志在控制台查看
	log := logging.New("info", "text")
	slog.SetDefault(log)
	gin.SetMode(gin.ReleaseMode)

	db, err := store.Open(cfg, log)
	if err != nil {
		log.Error("job-center 异常退出", "err", err)
		return 1
	}
	defer func() {
		if err := store.Close(db); err != nil {
			log.Warn("关闭数据库失败", "err", err)
		}
	}()

	instance := instanceID()
	if err := store.Migrate(context.Background(), db, instance); err != nil {
		log.Error("job-center 异常退出", "err", err)
		return 1
	}

	authSvc := auth.New(db, auth.DefaultAccessTTL, auth.DefaultRefreshTTL)
	created, err := authSvc.Bootstrap(context.Background(), cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		log.Error("job-center 异常退出", "err", err)
		return 1
	}

	client := executor.NewClient(cfg.ExecutorToken)
	// 各应用的设置随心跳上报：自动注册、时区、保留天数
	settings := apps.New(db)
	jobsSvc := jobs.New(db, log, settings, instance)
	runsSvc := runs.New(db, log, client)
	jobsSvc.Killer = runsSvc.KillRemote // 停用、删除、覆盖执行时通知执行器终止执行
	alertSvc := alert.New(db, log, settings, jobs.LiveAfter)
	sched := scheduler.New(db, log, client, jobsSvc, runsSvc, settings, instance, time.Second)
	alertSvc.Leader = sched.Leading // 告警仅由主实例发送，多个中心实例不会重复发送
	reports := report.New(db, log, runsSvc, alertSvc)
	reports.Leading = sched.Leading // 报表定时发送同样仅由主实例执行

	// 指标：统计结束的执行、告警和每一拍调度；随数据库变化的数据在访问 /metrics 时实时查询
	met := metrics.New(version)
	met.Attach(db, sched.Leading, jobs.LiveAfter)
	sched.OnTick = met.Tick
	alertSvc.OnEvent = met.AlertEvent
	// 一次执行结束：先计入指标，再由告警服务判断是否发送通知
	runsSvc.OnFinished = func(run *model.JobRun, retried bool) {
		met.RunFinished(run, retried)
		alertSvc.RunFinished(run, retried)
	}

	// 控制台的操作写入数据库，供操作日志页查询
	auditSvc := audit.New(db, log)
	a := api.New(cfg, log, version, db, authSvc, jobsSvc, runsSvc, settings, alertSvc, auditSvc)
	a.Leader = sched.Leading
	a.Metrics = met

	logStartup(log, cfg)
	if created {
		log.Info("管理员已创建", "user", cfg.AdminUser)
	}
	if !consoleui.Ready() {
		log.Warn("控制台未构建：须在 web/ 目录执行 npm install 和 npm run build 后重新编译；接口不受影响")
	}

	ln, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		log.Error("job-center 异常退出", "err", fmt.Errorf("监听 %s 失败：%w", cfg.Address, err))
		return 1
	}
	log.Info("开始监听", "addr", ln.Addr().String())

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go housekeeping(ctx, log, authSvc, auditSvc)
	go sched.Run(ctx)
	go alertSvc.Run(ctx)
	go reports.Run(ctx)

	code := serveExit(serve(log, ln, a.Router()))
	stop()          // 停止调度循环并释放主实例的锁
	sched.Stop()    // 等待在途的下发请求完成
	alertSvc.Stop() // 等待告警的后台协程退出，再关闭数据库
	return code
}

// logStartup 输出启动信息：版本、数据库；使用 SQLite 时附带数据库文件路径。
func logStartup(log *slog.Logger, cfg *config.Config) {
	database, _ := cfg.DB() // 配置已校验，解析不会失败
	attrs := []any{
		"version", version,
		"go", runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		"db", database.Driver,
	}
	if database.Driver == config.DriverSQLite {
		attrs = append(attrs, "path", database.DSN)
	}
	log.Info("job-center 启动", attrs...)
}

// serve 在已监听的 ln 上提供 HTTP 服务，直到进程收到退出信号或服务出错；返回前处理完在途请求。
func serve(log *slog.Logger, ln net.Listener, handler http.Handler) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	serveErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			serveErr <- fmt.Errorf("HTTP 服务异常退出：%w", err)
		}
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Info("收到退出信号，正在关闭")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		log.Warn("等待在途请求超时，已强制关闭")
	}
	return nil
}

// serveExit 将 serve 的结果转换为进程退出码并记录日志。
func serveExit(err error) int {
	if err != nil {
		slog.Error("job-center 异常退出", "err", err)
		return 1
	}
	slog.Info("job-center 已退出")
	return 0
}

// instanceID 生成本进程在锁中的标识：由主机名、进程号和一段随机数组成，同一台机器上运行多个进程时也不会重复。
func instanceID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	id := fmt.Sprintf("%s-%d-%x", host, os.Getpid(), suffix)
	if len(id) > 127 {
		id = id[len(id)-127:]
	}
	return id
}

// housekeeping 每 10 分钟执行一次清理：删除过期的会话和 90 天前的操作日志；随 ctx 结束停止。
func housekeeping(ctx context.Context, log *slog.Logger, authSvc *auth.Service, auditSvc *audit.Service) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := authSvc.CleanExpired(ctx)
			if err != nil {
				log.Warn("清理过期的访问令牌失败", "err", err)
			} else if n > 0 {
				log.Debug("已清理过期的访问令牌", "count", n)
			}
			n, err = auditSvc.Clean(ctx, time.Now(), 1000)
			if err != nil {
				log.Warn("清理过期的操作日志失败", "err", err)
			} else if n > 0 {
				log.Debug("已清理过期的操作日志", "count", n)
			}
		}
	}
}

// displayAddr 返回 healthcheck 访问的地址：监听全部网卡时替换为本机回环地址。
func displayAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// healthcheckCommand 处理 healthcheck 子命令：未指定监听地址时使用配置中的地址（来自配置文件或环境变量，查找方式与启动时一致）。
// 配置读取失败同样视为不健康：不回退到默认端口，否则会检测到其它进程。
func healthcheckCommand(args []string) int {
	path, addr, err := flags(args)
	if err != nil {
		return badFlags(err)
	}
	if addr == "" {
		cfg, err := config.Load(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "job-center:", err)
			return 1
		}
		addr = cfg.Address
	}
	return healthcheck(addr)
}

// probeAddr 将监听地址转换为 healthcheck 可访问的地址；未指定地址时使用默认端口。
func probeAddr(addr string) string {
	if addr == "" {
		addr = ":8080"
	}
	return displayAddr(addr)
}

// healthcheck 检测中心的健康检查接口：正常返回 0，异常返回 1；供容器和进程管理器使用。
func healthcheck(addr string) int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + probeAddr(addr) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "job-center healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "job-center healthcheck: 状态码 %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

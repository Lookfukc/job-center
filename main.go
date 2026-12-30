// job-center 是定时任务调度中心：一个进程、一个端口、一份配置。
//
// 它按任务配置的时间表把任务派给执行器，记下每次执行的结果和日志。控制台页面、管理接口和执行器接入接口
// 都在同一个端口上，数据存在关系数据库里。自动建档、时区、日志保留天数这些跟着各个应用走，由业务程序
// 在自己的执行器配置里写，随心跳报上来；调度中心自己的配置只有地址、数据库和账号这几项。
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
	// 把时区数据库编进二进制：镜像里没有 /usr/share/zoneinfo，业务程序在执行器配置里写的 timezone 照样认得。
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
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/scheduler"
	"github.com/Lookfukc/job-center/internal/store"
)

var version = "0.6.0"

// usage 是命令行的用法，-h 和参数写错时打印。
const usage = `用法：
  job-center [-c 配置文件]                        启动
  job-center healthcheck [监听地址] [-c 配置文件]   探一下健康检查接口：通返回 0，不通返回 1
  job-center version                             打印版本

  -c  配置文件的路径。不带的话先找启动目录下的 config.yaml，再找 /etc/job-center/config.yaml；
      都没有就只用环境变量。每一项都可以用环境变量给（JOB_CENTER_ADMIN_PASSWORD 这样），环境变量优先。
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

// flags 解析命令行上的 -c，返回配置文件的路径（不带 -c 就是空串，表示自己去找）和 -c 之外那个不带横线的参数（没有就是空串）。
func flags(args []string) (path, arg string, err error) {
	fs := flag.NewFlagSet("job-center", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&path, "c", "", "配置文件")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() > 1 {
		return "", "", fmt.Errorf("参数不认识: %s", strings.Join(fs.Args()[1:], " "))
	}
	return path, fs.Arg(0), nil
}

// 参数写错时打印用法，返回退出码 2；带了 -h 只打印用法，返回 0。
func badFlags(err error) int {
	fmt.Fprintln(os.Stderr, "job-center:", err)
	fmt.Fprint(os.Stderr, usage)
	if err == flag.ErrHelp {
		return 0
	}
	return 2
}

// run 是启动到退出的全过程，返回进程退出码。
func run(args []string) int {
	path, extra, err := flags(args)
	if err != nil {
		return badFlags(err)
	}
	if extra != "" {
		return badFlags(fmt.Errorf("参数不认识: %s", extra))
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "job-center:", err)
		return 1
	}
	// 日志级别写死 info：中心的日志只有启动信息和出错原因，要细的是各个任务的执行日志，在页面上看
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
	settings := apps.New(db) // 各应用的设置随心跳报上来：自动建档、时区、保留天数
	jobsSvc := jobs.New(db, log, settings, instance)
	runsSvc := runs.New(db, log, client)
	jobsSvc.Killer = runsSvc.KillRemote // 停用、删除、覆盖执行时，通知执行器停手
	alertSvc := alert.New(db, log, settings, jobs.LiveAfter)
	sched := scheduler.New(db, log, client, jobsSvc, runsSvc, settings, instance, time.Second)
	alertSvc.Leader = sched.Leading // 告警只由主实例发，几份中心不会各发一遍

	// 指标：结束的执行、告警、调度每一拍都数进去，随库走的数字在有人看 /metrics 的时候现查
	met := metrics.New(version)
	met.Attach(db, sched.Leading, jobs.LiveAfter)
	sched.OnTick = met.Tick
	alertSvc.OnEvent = met.AlertEvent
	runsSvc.OnFinished = func(run *model.JobRun, retried bool) { // 一次执行结束了：先数进指标，再交给告警判断要不要通知
		met.RunFinished(run, retried)
		alertSvc.RunFinished(run, retried)
	}

	auditSvc := audit.New(db, log) // 控制台上的操作记进库，「操作记录」页能查到
	a := api.New(cfg, log, version, db, authSvc, jobsSvc, runsSvc, settings, alertSvc, auditSvc)
	a.Leader = sched.Leading
	a.Metrics = met

	logStartup(log, cfg)
	if created {
		log.Info("管理员已创建", "user", cfg.AdminUser)
	}
	if !consoleui.Ready() {
		log.Warn("控制台页面没有构建进来：在 web/ 目录里执行 npm install 和 npm run build 后重新编译。接口不受影响。")
	}

	ln, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		log.Error("job-center 异常退出", "err", fmt.Errorf("监听 %s 失败: %w", cfg.Address, err))
		return 1
	}
	log.Info("开始监听", "addr", ln.Addr().String())

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go housekeeping(ctx, log, authSvc, auditSvc)
	go sched.Run(ctx)
	go alertSvc.Run(ctx)

	code := serveExit(serve(log, ln, a.Router()))
	stop()          // 让调度循环停下来、放掉主实例的锁
	sched.Stop()    // 等在途的下发请求发完
	alertSvc.Stop() // 等告警的后台协程停下来，再关数据库
	return code
}

// logStartup 打印启动信息：版本、数据库。用 SQLite 时带上库文件的位置。
func logStartup(log *slog.Logger, cfg *config.Config) {
	database, _ := cfg.DB() // 配置已经校验过，解析不会出错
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

// serve 在已经监听上的 ln 提供服务，等到进程收到退出信号或者服务出错，返回前把在途请求处理完。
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
			serveErr <- fmt.Errorf("HTTP 服务异常退出: %w", err)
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

// serveExit 把 serve 的结果翻译成进程退出码并打日志。
func serveExit(err error) int {
	if err != nil {
		slog.Error("job-center 异常退出", "err", err)
		return 1
	}
	slog.Info("job-center 已退出")
	return 0
}

// instanceID 是这个进程在锁里的名字：主机名、进程号加一段随机数，同一台机器上跑着两个也不会重名。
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

// housekeeping 定期做清理，每 10 分钟一次：删掉过期的登录令牌、90 天前的操作记录。跟着 ctx 停。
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
				log.Warn("清理过期的登录令牌失败", "err", err)
			} else if n > 0 {
				log.Debug("清理了过期的登录令牌", "count", n)
			}
			n, err = auditSvc.Clean(ctx, time.Now(), 1000)
			if err != nil {
				log.Warn("清理过期的操作记录失败", "err", err)
			} else if n > 0 {
				log.Debug("清理了过期的操作记录", "count", n)
			}
		}
	}
}

// displayAddr 是 healthcheck 去探的地址：监听在全部网卡上的，换成本机回环地址。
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

// healthcheckCommand 处理 healthcheck 子命令：不带监听地址时，用配置里的那个（配置文件或者环境变量，找法和启动时一样）。
// 配置读不了也算不健康：不退回去探默认端口，那会探到别的进程上。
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

// probeAddr 把监听地址换成 healthcheck 可以访问的地址；没给地址按默认端口算。
func probeAddr(addr string) string {
	if addr == "" {
		addr = ":8080"
	}
	return displayAddr(addr)
}

// healthcheck 探一下中心的健康检查接口：通返回 0，不通返回 1。给容器和进程管理器用。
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

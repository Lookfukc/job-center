// job-center 是定时任务调度中心：一个进程、一个端口、一份配置。
//
// 它按任务配置的时间表把任务派给执行器，记下每次执行的结果和日志。控制台页面、管理接口和执行器接入接口
// 都在同一个端口上，数据存在关系数据库里。
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
	// 把时区数据库编进二进制：镜像里没有 /usr/share/zoneinfo，TZ 环境变量照样生效。
	// 时间表按中心所在的时区计算，所以时区设得对不对，决定任务是不是在预期的时刻跑。
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/api"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	consoleui "github.com/Lookfukc/job-center/internal/console"
	"github.com/Lookfukc/job-center/internal/executor"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/logging"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/scheduler"
	"github.com/Lookfukc/job-center/internal/store"
)

var version = "0.1.0"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			addr := ""
			if len(os.Args) > 2 {
				addr = os.Args[2]
			}
			os.Exit(healthcheck(addr))
		case "version":
			fmt.Println("job-center", version)
			return
		default:
			fmt.Fprintln(os.Stderr, "用法: job-center [healthcheck [监听地址] | version]")
			os.Exit(2)
		}
	}
	os.Exit(run())
}

// run 是启动到退出的全过程，返回进程退出码。
func run() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "job-center:", err)
		return 1
	}
	log := logging.New(cfg.LogLevel, cfg.LogFormat)
	slog.SetDefault(log)
	gin.SetMode(gin.ReleaseMode)
	if cfg.LogLevel == "debug" {
		gin.SetMode(gin.DebugMode)
	}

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

	authSvc := auth.New(db, cfg.AccessTokenTTL, cfg.RefreshTokenTTL)
	created, err := authSvc.Bootstrap(context.Background(), cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		log.Error("job-center 异常退出", "err", err)
		return 1
	}

	client := executor.NewClient(cfg.ExecutorToken)
	jobsSvc := jobs.New(db, log, cfg.AutoCreate, instance)
	runsSvc := runs.New(db, log, client)
	jobsSvc.Killer = runsSvc.KillRemote // 停用、删除、覆盖执行时，通知执行器停手
	sched := scheduler.New(db, log, client, jobsSvc, runsSvc, instance, time.Second, time.Duration(cfg.RetentionDays)*24*time.Hour)

	a := api.New(cfg, log, version, db, authSvc, jobsSvc, runsSvc)
	a.Leader = sched.Leading

	logStartup(log, cfg)
	if created {
		log.Info("管理员已创建", "user", cfg.AdminUser)
	}
	if !consoleui.Ready() {
		log.Warn("控制台页面没有构建进来：在 web/ 目录里执行 npm install 和 npm run build 后重新编译。接口不受影响。")
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go housekeeping(ctx, log, authSvc)
	go sched.Run(ctx)

	code := serveExit(serve(log, cfg.Address, a.Router()))
	stop()       // 让调度循环停下来、放掉主实例的锁
	sched.Stop() // 等在途的下发请求发完，再关数据库
	return code
}

// logStartup 打印启动信息：版本、运行环境、访问地址。
func logStartup(log *slog.Logger, cfg *config.Config) {
	log.Info("job-center 启动",
		"version", version,
		"go", runtime.Version()+" "+runtime.GOOS+"/"+runtime.GOARCH,
		"db", cfg.DBDriver,
		"autoCreate", cfg.AutoCreate,
	)
	log.Info("控制台： http://" + displayAddr(cfg.Address))
	// 容器里的网卡地址在宿主机外面访问不到，端口映射由编排工具决定，所以不打印这一行
	if host, _, err := net.SplitHostPort(cfg.Address); err == nil && (host == "" || host == "0.0.0.0" || host == "::") && !inDocker() {
		if ip := nicIPv4(); ip != "" {
			log.Info("局域网： http://" + net.JoinHostPort(ip, portOf(cfg.Address)))
		}
	}
	log.Info("job-center 文档： https://github.com/Lookfukc/job-center")
}

// serve 在 addr 上提供 handler，等到进程收到退出信号或者服务出错，返回前把在途请求处理完。
func serve(log *slog.Logger, addr string, handler http.Handler) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", addr, err)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	log.Info("开始监听", "addr", ln.Addr().String())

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

// housekeeping 定期做清理：删掉过期的登录令牌，每 10 分钟一次。跟着 ctx 停。
func housekeeping(ctx context.Context, log *slog.Logger, authSvc *auth.Service) {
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
		}
	}
}

// displayAddr 是启动日志里打印的地址：监听在全部网卡上的，换成本机回环地址。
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

// dockerEnvFile 是 Docker 在每个容器根目录放的标记文件。
var dockerEnvFile = "/.dockerenv"

// inDocker 判断进程是不是跑在 Docker 容器里。
func inDocker() bool {
	_, err := os.Stat(dockerEnvFile)
	return err == nil
}

// portOf 取监听地址里的端口；取不出来按默认端口算。
func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "8080"
	}
	return port
}

// nicIPv4 找一个本机网卡上的 IPv4 地址；找不到返回空串。
func nicIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip4 := ip.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return ""
}

// probeAddr 把监听地址换成 healthcheck 可以访问的地址。
func probeAddr(addr string) string {
	if addr == "" {
		if v, ok := os.LookupEnv("JOB_CENTER_ADDRESS"); ok && strings.TrimSpace(v) != "" {
			addr = strings.TrimSpace(v)
		} else {
			addr = ":8080"
		}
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

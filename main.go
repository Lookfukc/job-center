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
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	// 把时区数据库编进二进制：镜像里没有 /usr/share/zoneinfo，业务程序在执行器配置里写的 timezone 照样认得。
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/api"
	"github.com/Lookfukc/job-center/internal/apps"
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

var version = "0.4.0"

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
	sched := scheduler.New(db, log, client, jobsSvc, runsSvc, settings, instance, time.Second)

	a := api.New(cfg, log, version, db, authSvc, jobsSvc, runsSvc, settings)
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

// logStartup 打印启动信息：版本、配置来源、数据库、访问地址。
func logStartup(log *slog.Logger, cfg *config.Config) {
	database, _ := cfg.DB() // 配置已经校验过，解析不会出错
	source := "环境变量（没有配置文件）"
	if cfg.File != "" {
		source = cfg.File
		if absPath, err := filepath.Abs(cfg.File); err == nil {
			source = absPath
		}
	}
	log.Info("job-center 启动",
		"version", version,
		"go", runtime.Version()+" "+runtime.GOOS+"/"+runtime.GOARCH,
		"config", source,
		"db", database.Driver,
	)
	if cfg.Env != "" {
		log.Info("这些项用的是环境变量里的值", "env", cfg.Env)
	}
	if database.Driver == config.DriverSQLite {
		log.Info("数据库文件", "path", database.DSN)
	}
	port := portOf(cfg.Address)
	switch {
	case cfg.PublicURL != "":
		// 对外的地址是人告诉中心的：在容器里、或者前面有反向代理时，中心自己推不出来
		log.Info("控制台： " + cfg.PublicURL)
	case inDocker():
		// 容器里的网卡地址在宿主机外面访问不到，端口映射也是 docker run 定的，中心都不知道，只能把拼法说清楚
		log.Info("控制台： 容器里监听的是 " + port + " 端口，在外面用「http://宿主机的IP:端口映射前面的端口」打开，比如映射写成 1080:" + port + " 就是 http://宿主机的IP:1080")
		log.Info("想让这里直接打印能用的地址：启动时设置 JOB_CENTER_PUBLIC_URL，比如 http://192.168.1.10:1080")
	default:
		log.Info("控制台： http://" + displayAddr(cfg.Address))
		// 只监听某个网卡地址时，别的地址打不开，所以只在对所有网卡开放时打印这一行
		if host, _, err := net.SplitHostPort(cfg.Address); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
			for _, ip := range nicIPv4s() {
				log.Info("局域网： http://" + net.JoinHostPort(ip, port))
			}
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

// virtualNicMarks 是虚拟网卡的名字里常见的字样。虚拟机、WSL、Docker、VPN 这些网卡上的地址，别的机器访问不到，不算数。
var virtualNicMarks = []string{"virtual", "vethernet", "vmnet", "vbox", "docker", "veth", "virbr", "cni", "wsl", "hyper-v", "tun", "tap"}

func virtualNic(name string) bool {
	name = strings.ToLower(name)
	for _, mark := range virtualNicMarks {
		if strings.Contains(name, mark) {
			return true
		}
	}
	return false
}

// nicIPv4s 列出本机每张在用的物理网卡上的 IPv4 地址（回环地址和虚拟网卡不算），去重；一张都没有返回空。
func nicIPv4s() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || virtualNic(iface.Name) {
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
			if ip4 := ip.To4(); ip4 != nil && !seen[ip4.String()] {
				seen[ip4.String()] = true
				out = append(out, ip4.String())
			}
		}
	}
	return out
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

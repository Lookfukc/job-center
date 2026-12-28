package jobcenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var errAlreadyStarted = errors.New("执行器只能启动一次")

// Executor 是嵌在业务程序里的执行器：报心跳、收中心的下发、跑任务、报结果。
// 用 New 建一个，Register 登记任务，Start（或 Run）启动。
type Executor struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client

	advertiseHost string // 报给中心的地址
	advertisePort string

	jobsMu sync.RWMutex
	jobs   map[string]*Job

	mu      sync.Mutex // 保护 runs
	runs    map[string]*run
	closing atomic.Bool

	started  atomic.Bool
	lifetime context.Context // 执行器这一辈子的上下文：跑任务、推日志、报结果都从它派生
	stop     context.CancelFunc
	wg       sync.WaitGroup // 还没跑完的任务，连同它们报结果的过程
}

var _ http.Handler = (*Executor)(nil)

// New 按配置建一个执行器。
//
// 中心按 address 把执行下发过来，所以它必须是中心能访问到的 host:port。没写 Advertise 时这样推断：
//   - Address 的主机是具体地址（10.0.0.5:9700、127.0.0.1:9700）：就用它。
//   - Address 监听所有网卡（:9700、0.0.0.0:9700）：取本机第一块网卡上的 IPv4 地址。
//   - 端口写 0（让系统挑一个空闲的）：监听之后换成实际的端口。
//
// 容器里、或者机器上有好几块网卡时，推断可能不对，用 Advertise 明确写一个。
// 配置里 enabled: false（Config.Disabled）时返回错误：关掉的执行器不建出来，见包级的 Run。
func New(cfg Config) (*Executor, error) {
	if cfg.Disabled {
		return nil, errDisabled
	}
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	source := cfg.Address
	if cfg.Advertise != "" {
		source = cfg.Advertise
	}
	host, port, _ := net.SplitHostPort(source)
	if cfg.Advertise == "" && isUnspecified(host) {
		host = detectHost()
	}
	lifetime, stop := context.WithCancel(context.Background())
	return &Executor{
		cfg:           cfg,
		log:           logger.With("component", "job-center"),
		client:        &http.Client{Timeout: callTimeout},
		advertiseHost: host,
		advertisePort: port,
		jobs:          map[string]*Job{},
		runs:          map[string]*run{},
		lifetime:      lifetime,
		stop:          stop,
	}, nil
}

// isUnspecified 判断一个监听地址的主机是不是「所有网卡」。
func isUnspecified(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

// detectHost 取本机第一块网卡上的 IPv4 地址（回环的、链路本地的不要）；取不到返回 127.0.0.1。
func detectHost() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipnet.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		return ip.String()
	}
	return "127.0.0.1"
}

// Address 返回报给中心的地址（host:port）。端口写 0 的要等 Start 之后才是实际的端口。
func (e *Executor) Address() string {
	return net.JoinHostPort(e.advertiseHost, e.advertisePort)
}

func (e *Executor) setActualPort(addr net.Addr) {
	if e.advertisePort != "0" {
		return
	}
	if _, port, err := net.SplitHostPort(addr.String()); err == nil {
		e.advertisePort = port
	}
}

// Register 登记一个任务。要在 Start 之前调；重名、设置不合法都报错。
func (e *Executor) Register(job Job) error {
	if err := job.validate(); err != nil {
		return err
	}
	e.jobsMu.Lock()
	defer e.jobsMu.Unlock()
	if _, dup := e.jobs[job.Name]; dup {
		return fmt.Errorf("任务 %s 重复注册", job.Name)
	}
	e.jobs[job.Name] = &job
	return nil
}

// MustRegister 登记一个任务，出错直接 panic。设置是写死在代码里的，错了就是程序写错了。
func (e *Executor) MustRegister(job Job) {
	if err := e.Register(job); err != nil {
		panic(err)
	}
}

func (e *Executor) job(name string) *Job {
	e.jobsMu.RLock()
	defer e.jobsMu.RUnlock()
	return e.jobs[name]
}

// Jobs 返回登记过的任务名，按字母顺序。
func (e *Executor) Jobs() []string {
	e.jobsMu.RLock()
	defer e.jobsMu.RUnlock()
	names := make([]string, 0, len(e.jobs))
	for name := range e.jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (e *Executor) specs() []jobSpec {
	e.jobsMu.RLock()
	defer e.jobsMu.RUnlock()
	names := make([]string, 0, len(e.jobs))
	for name := range e.jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]jobSpec, 0, len(names))
	for _, name := range names {
		out = append(out, e.jobs[name].spec())
	}
	return out
}

// Start 监听端口、报心跳，一直跑到 ctx 结束，然后等正在跑的任务收尾（最多等 ShutdownTimeout）再返回。
// ctx 是程序的主上下文最合适：程序退出时它取消，这里跟着退出。
func (e *Executor) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", e.cfg.Address)
	if err != nil {
		return fmt.Errorf("执行器监听 %s 失败: %w", e.cfg.Address, err)
	}
	e.setActualPort(ln.Addr())
	done, err := e.begin(ctx)
	if err != nil {
		_ = ln.Close()
		return err
	}
	srv := &http.Server{Handler: e, ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	var result error
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			result = fmt.Errorf("执行器的 HTTP 服务出错: %w", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
	}
	done()
	return result
}

// Run 就是 Start，只是自己听 SIGINT、SIGTERM：收到信号算 ctx 结束。一般放在 main 的最后一行。
func (e *Executor) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return e.Start(ctx)
}

// Attach 不自己监听端口，只报心跳、处理挂到你路由上的请求。程序里已经有 HTTP 服务时用它：
//
//	h := exe.Handler()
//	mux.Handle("/run", h)  // 下发执行：POST /run
//	mux.Handle("/kill", h) // 终止执行：POST /kill
//	mux.Handle("/run/", h) // 查状态：GET /run/<runId>/status
//	go func() { _ = exe.Attach(ctx) }()
//
// 中心只认 host:port，回调的也是这个地址的根路径，所以这三个接口要挂在根上，不能挂到子路径下面。
// 业务自己有同名的 /run、/kill 时，Go 1.22 起可以写成 "POST /run"、"POST /kill"、"GET /run/{runId}/status"，
// 只占这几个接口；再不行就用 Start 另开一个端口。
// 这时 Address 不监听，只用来算报给中心的地址，中心要能访问到它。
func (e *Executor) Attach(ctx context.Context) error {
	done, err := e.begin(ctx)
	if err != nil {
		return err
	}
	<-ctx.Done()
	done()
	return nil
}

// Handler 返回处理中心请求的 http.Handler，给 Attach 用。
func (e *Executor) Handler() http.Handler { return e }

// begin 报第一次心跳并进入心跳循环，返回收尾的函数（停心跳、等任务、报结果）。
func (e *Executor) begin(ctx context.Context) (func(), error) {
	if !e.started.CompareAndSwap(false, true) {
		return nil, errAlreadyStarted
	}
	hbCtx, stopHB := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		e.heartbeatLoop(hbCtx)
	}()
	e.log.Info("执行器已启动", "app", e.cfg.App, "center", e.cfg.Center, "address", e.Address(), "jobs", len(e.specs()))
	return func() {
		stopHB()
		<-hbDone
		e.shutdown()
	}, nil
}

// shutdown 是收尾：不再收新的执行，等正在跑的任务，等不完的按失败报给中心。
func (e *Executor) shutdown() {
	e.closing.Store(true)

	var running []*run
	e.mu.Lock()
	for _, r := range e.runs {
		r.mu.Lock()
		if !r.finished {
			running = append(running, r)
		}
		r.mu.Unlock()
	}
	e.mu.Unlock()

	if len(running) > 0 {
		e.log.Info("执行器退出，等任务收尾", "running", len(running), "wait", e.cfg.ShutdownTimeout.String())
	}
	for _, r := range running {
		r.cancel()
	}
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(e.cfg.ShutdownTimeout):
	}

	// 等了还没完的：按「执行器关闭」报失败，中心好按任务的重试设置处理。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, r := range running {
		e.finish(ctx, r, runFailed, "", "执行器关闭，任务没有跑完", true)
	}
	e.stop()
}

// ServeHTTP 处理中心发来的请求：POST /run、POST /kill、GET /run/:runId/status。
// 另有一个不用令牌的 GET /healthz，给容器的健康检查用。
func (e *Executor) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/healthz" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if subtleEqual(req.Header.Get(TokenHeader), e.cfg.Token) {
		e.serve(w, req)
		return
	}
	writeJSON(w, http.StatusUnauthorized, failure(http.StatusUnauthorized, "执行器接入令牌不对"))
}

func (e *Executor) serve(w http.ResponseWriter, req *http.Request) {
	p := req.URL.Path
	switch {
	case p == "/run" && req.Method == http.MethodPost:
		e.serveRun(w, req)
	case p == "/kill" && req.Method == http.MethodPost:
		e.serveKill(w, req)
	case req.Method == http.MethodGet && strings.HasPrefix(p, "/run/") && strings.HasSuffix(p, "/status"):
		e.serveStatus(w, strings.TrimSuffix(strings.TrimPrefix(p, "/run/"), "/status"))
	default:
		writeJSON(w, http.StatusNotFound, failure(http.StatusNotFound, "执行器没有这个接口: "+req.Method+" "+p))
	}
}

// serveRun 收下中心下发的一次执行，马上应答，任务在后台跑。
func (e *Executor) serveRun(w http.ResponseWriter, req *http.Request) {
	var body runRequest
	if !decodeJSON(w, req, &body) {
		return
	}
	if !validRunID(body.RunID) {
		writeJSON(w, http.StatusBadRequest, failure(http.StatusBadRequest, "runId 不合法"))
		return
	}
	if err := e.accept(body); err != nil {
		writeJSON(w, http.StatusConflict, failure(http.StatusConflict, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

// accept 记下一次执行。同一个 runId 重复送达的不跑第二遍；正在关闭时不收。
func (e *Executor) accept(req runRequest) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing.Load() {
		return errors.New("执行器正在关闭")
	}
	if _, dup := e.runs[req.RunID]; dup {
		return nil
	}
	e.pruneLocked()
	job := e.job(req.JobName)
	r := newRun(e.lifetime, req, e.cfg.minLevel)
	e.runs[req.RunID] = r
	e.wg.Add(1)
	go e.execute(r, job, req.App)
	return nil
}

// serveKill 终止一次还在跑的执行。已经结束的、不认识的也都回 2xx。
func (e *Executor) serveKill(w http.ResponseWriter, req *http.Request) {
	var body struct {
		RunID string `json:"runId"`
	}
	if !decodeJSON(w, req, &body) {
		return
	}
	r := e.lookup(body.RunID)
	killed := false
	if r != nil {
		killed = e.finish(e.lifetime, r, runFailed, "", "已被终止", false)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"killed": killed})
}

// serveStatus 回答一次执行此刻的状态。应答体是裸 JSON，中心直接读。
func (e *Executor) serveStatus(w http.ResponseWriter, id string) {
	r := e.lookup(id)
	if r == nil {
		writeJSON(w, http.StatusNotFound, failure(http.StatusNotFound, "执行器不认识这次执行"))
		return
	}
	writeJSON(w, http.StatusOK, r.snapshot())
}

func (e *Executor) lookup(id string) *run {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id]
}

// execute 跑一次执行：起一个推日志的循环，跑任务方法，收尾时报结果。
func (e *Executor) execute(r *run, job *Job, app string) {
	defer e.wg.Done()
	if job == nil || app != e.cfg.App {
		e.finish(e.lifetime, r, runFailed, "",
			fmt.Sprintf("执行器里没有这次执行对应的任务（应用 %s，任务 %s）", app, r.jobName), true)
		return
	}

	// 设了超时：到点就按超时收场并报给中心，不等任务方法自己退出。
	var timer *time.Timer
	if r.timeout > 0 {
		timer = time.AfterFunc(r.timeout, func() {
			e.finish(e.lifetime, r, runFailed, "", "执行超时（"+r.timeout.String()+"），已取消", true)
		})
	}
	stop := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		e.flushLoop(e.lifetime, r, stop)
	}()

	result, err := invoke(r, job.Run)
	if timer != nil {
		timer.Stop()
	}
	close(stop)
	<-flushed

	status, errMsg := runSuccess, ""
	if err != nil {
		status, errMsg = runFailed, describeErr(err)
	}
	e.finish(e.lifetime, r, status, result, errMsg, true)
}

// invoke 调任务方法；任务 panic 了算这次执行失败，栈写进执行日志。
func invoke(r *run, h Handler) (result string, err error) {
	defer func() {
		if p := recover(); p != nil {
			r.log(levelError, string(debug.Stack()))
			err = fmt.Errorf("任务 panic: %v", p)
		}
	}()
	return h(r.ctx)
}

// describeErr 把任务方法返回的错误写成一句话。
func describeErr(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "任务超时（DeadlineExceeded）"
	case errors.Is(err, context.Canceled):
		return "任务被取消"
	default:
		return err.Error()
	}
}

// finish 给一次执行收场：记下结果、取消它的上下文，需要的话把结果报给中心。先到的那次算数，返回是不是它收的场。
func (e *Executor) finish(ctx context.Context, r *run, status, result, errMsg string, report bool) bool {
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return false
	}
	r.finished = true
	r.status = status
	r.result = clip(result, maxResultBytes)
	r.errMsg = clip(errMsg, maxErrorBytes)
	r.finishedAt = time.Now()
	r.mu.Unlock()
	r.cancel()

	if report {
		e.report(ctx, r)
	}
	return true
}

// flushLoop 在执行过程中隔一会儿把攒下的日志推给中心；stop 关闭后退出。
func (e *Executor) flushLoop(ctx context.Context, r *run, stop <-chan struct{}) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-r.kick:
		case <-ticker.C:
		}
		e.flush(ctx, r)
	}
}

// flush 推一批日志。没推出去的放回去下次再推；中心不认这次执行了就不再推。
func (e *Executor) flush(ctx context.Context, r *run) {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	lines := r.takeLogs(flushLines)
	if len(lines) == 0 {
		return
	}
	err := e.call(ctx, http.MethodPost, "/api/v1/executor/runs/"+r.id+"/logs", logsRequest{Lines: lines}, nil)
	if err == nil {
		return
	}
	if isFinal(err) {
		e.logAbandoned(r, "推日志", err)
		r.dropLogs()
		return
	}
	r.putBack(lines)
}

// report 把结果报给中心，一直失败就退避重试；中心给了明确的拒绝、或者重试太久，就放弃。
// 每次重试时把还没推出去的日志一起带上。
func (e *Executor) report(ctx context.Context, r *run) {
	backoff := time.Second
	for attempt := 1; ; attempt++ {
		r.sendMu.Lock()
		lines := r.takeLogs(0)
		err := e.call(ctx, http.MethodPost, "/api/v1/executor/runs/"+r.id+"/report", r.reportBody(lines), nil)
		r.sendMu.Unlock()
		if err == nil {
			if attempt > 1 {
				e.log.Info("结果报给中心了", "runId", r.id, "job", r.jobName, "attempt", attempt)
			}
			return
		}
		r.putBack(lines)

		if isFinal(err) {
			e.logAbandoned(r, "报结果", err)
			return
		}
		if e.closing.Load() || time.Since(r.finishedAt) > reportTTL {
			e.log.Error("报结果失败，不再重试", "runId", r.id, "job", r.jobName, "err", err)
			return
		}
		if attempt <= 3 {
			e.log.Warn("报结果失败，稍后重试", "runId", r.id, "job", r.jobName, "err", err)
		} else {
			e.log.Debug("报结果失败，稍后重试", "runId", r.id, "job", r.jobName, "attempt", attempt, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// logAbandoned 记一条「中心不要了」的日志：中心不认识这次执行是常事，其它拒绝是配置或程序的毛病。
func (e *Executor) logAbandoned(r *run, what string, err error) {
	notFound := isNotFound(err)
	level, msg := e.log.Error, "被中心拒绝，放弃"
	if notFound {
		level, msg = e.log.Debug, "中心不认识这次执行，放弃"
	}
	level(what+msg, "runId", r.id, "job", r.jobName, "err", err)
}

// heartbeatLoop 先报一次心跳，之后按中心建议的间隔报；失败时隔一会儿再试。
func (e *Executor) heartbeatLoop(ctx context.Context) {
	interval := defaultHeartbeat
	failing := 0
	for {
		e.prune()
		next, err := e.heartbeat(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failing++
			if failing == 1 {
				e.log.Warn("报心跳失败，稍后重试", "center", e.cfg.Center, "err", err)
			} else {
				e.log.Debug("报心跳失败", "attempt", failing, "err", err)
			}
		} else {
			if failing > 0 {
				e.log.Info("调度中心重新连上", "center", e.cfg.Center)
			}
			failing = 0
			if next > 0 {
				interval = next // 中心建议的间隔从下一次起生效
			}
		}
		wait := jitter(interval)
		if err != nil {
			wait = retryHeartbeat
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// prune 把结束已久的执行从内存里丢掉，别越攒越多。
func (e *Executor) prune() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pruneLocked()
}

func (e *Executor) pruneLocked() {
	if len(e.runs) == 0 {
		return
	}
	cutoff := time.Now().Add(-keepFinished)
	type ended struct {
		id string
		at time.Time
	}
	var finished []ended
	for id, r := range e.runs {
		r.mu.Lock()
		done := r.finished
		at := r.finishedAt
		r.mu.Unlock()
		if !done {
			continue
		}
		if at.Before(cutoff) {
			delete(e.runs, id)
		} else {
			finished = append(finished, ended{id, at})
		}
	}
	if len(e.runs) <= maxKept || len(finished) == 0 {
		return
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].at.Before(finished[j].at) })
	for i := 0; i < len(finished) && len(e.runs) > maxKept; i++ {
		delete(e.runs, finished[i].id)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func failure(status int, msg string) map[string]any {
	return map[string]any{"code": status, "msg": msg}
}

func decodeJSON(w http.ResponseWriter, req *http.Request, v any) bool {
	if req.Body == nil {
		req.Body = http.NoBody
	}
	req.Body = http.MaxBytesReader(w, req.Body, 1<<20)
	if err := json.NewDecoder(req.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, failure(http.StatusBadRequest, "请求内容读不出来: "+err.Error()))
		return false
	}
	return true
}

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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var errAlreadyStarted = errors.New("执行器只能启动一次")

// Executor 是嵌入业务程序的执行器：上报心跳、接收中心下发、运行任务、上报结果。
// 使用 New 创建，Register 注册任务，Start（或 Run）启动。
type Executor struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client

	advertiseHost string // 上报给中心的地址
	advertisePort string

	reportBytes int // 单次推送日志、上报结果的请求体上限：Config.MaxReportSize 按其单位换算的字节数

	jobsMu sync.RWMutex
	jobs   map[string]*Job

	mu      sync.Mutex // 保护 runs
	runs    map[string]*run
	closing atomic.Bool

	started  atomic.Bool
	lifetime context.Context // 执行器的生命周期上下文：运行任务、推送日志、上报结果均由它派生
	stop     context.CancelFunc
	wg       sync.WaitGroup // 未结束的任务及其上报结果的过程
}

var _ http.Handler = (*Executor)(nil)

// New 按配置创建一个执行器。
//
// 中心按 address 下发执行，因此该地址必须是中心可访问的 host:port。未设置 Advertise 时按以下规则推断：
//   - Address 的主机为具体地址（10.0.0.5:9700、127.0.0.1:9700）：直接使用。
//   - Address 监听所有网卡（:9700、0.0.0.0:9700）：取本机第一块网卡的 IPv4 地址。
//   - 端口为 0（由系统分配空闲端口）：监听后替换为实际端口。
//
// 在容器中或机器有多块网卡时，推断结果可能不正确，此时应通过 Advertise 明确指定。
// 配置 enabled: false（Config.Disabled）时返回错误：已关闭的执行器不会创建，见包级 Run。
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
		reportBytes:   cfg.reportBytes,
		jobs:          map[string]*Job{},
		runs:          map[string]*run{},
		lifetime:      lifetime,
		stop:          stop,
	}, nil
}

// isUnspecified 判断监听地址的主机是否表示监听所有网卡。
func isUnspecified(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

// detectHost 返回本机第一块网卡上的 IPv4 地址（不含回环地址和链路本地地址）；获取失败时返回 127.0.0.1。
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

// Address 返回上报给中心的地址（host:port）。端口为 0 时，须在 Start 之后才是实际端口。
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

// Register 注册一个任务。须在 Start 之前调用；重名或设置不合法时返回错误。
// 上游任务（Upstream）在这里复制一份：注册之后调用方改动原来的切片，不影响上报的内容。
func (e *Executor) Register(job Job) error {
	if err := job.validate(); err != nil {
		return err
	}
	job.Upstream = slices.Clone(job.Upstream)
	e.jobsMu.Lock()
	defer e.jobsMu.Unlock()
	if _, dup := e.jobs[job.Name]; dup {
		return fmt.Errorf("任务 %s 重复注册", job.Name)
	}
	e.jobs[job.Name] = &job
	return nil
}

// MustRegister 注册一个任务，出错时直接 panic。任务设置固定在代码中，出错即程序编写错误。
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

// Jobs 返回已注册的任务名，按字母顺序排列。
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

// Start 监听端口并上报心跳，运行至 ctx 结束，再等待运行中的任务结束（最多等待 ShutdownTimeout）后返回。
// ctx 通常传入程序的主上下文：程序退出时 ctx 取消，Start 随之返回。
func (e *Executor) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", e.cfg.Address)
	if err != nil {
		return fmt.Errorf("执行器监听 %s 失败：%w", e.cfg.Address, err)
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
			result = fmt.Errorf("执行器 HTTP 服务异常：%w", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
	}
	done()
	return result
}

// Run 与 Start 相同，但自行监听 SIGINT、SIGTERM：收到信号视为 ctx 结束。通常放在 main 的最后一行。
func (e *Executor) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return e.Start(ctx)
}

// Attach 不自行监听端口，只上报心跳并处理挂载到程序路由上的请求；程序已有 HTTP 服务时使用：
//
//	h := exe.Handler()
//	mux.Handle("/run", h)  // 下发执行：POST /run
//	mux.Handle("/kill", h) // 终止执行：POST /kill
//	mux.Handle("/run/", h) // 查状态：GET /run/<runId>/status
//	go func() { _ = exe.Attach(ctx) }()
//
// 中心只识别 host:port，且回调该地址的根路径，因此这三个接口须挂载在根路径下，不支持子路径。
// 业务自身已有同名的 /run、/kill 时，Go 1.22 起可写成 "POST /run"、"POST /kill"、"GET /run/{runId}/status"，
// 仅占用这几个接口；否则使用 Start 在独立端口监听。
// 此时 Address 不监听，仅用于计算上报给中心的地址，中心须能访问该地址。
func (e *Executor) Attach(ctx context.Context) error {
	done, err := e.begin(ctx)
	if err != nil {
		return err
	}
	<-ctx.Done()
	done()
	return nil
}

// Handler 返回处理中心请求的 http.Handler，供 Attach 使用。
func (e *Executor) Handler() http.Handler { return e }

// begin 上报第一次心跳并进入心跳循环，返回收尾函数（停止心跳、等待任务、上报结果）。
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

// shutdown 执行收尾：不再接收新的执行，等待运行中的任务，超时未结束的按失败上报给中心。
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
		e.log.Info("执行器退出，等待任务结束", "running", len(running), "wait", e.cfg.ShutdownTimeout.String())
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

	// 超时仍未结束的：按「执行器关闭」报失败，中心据此按任务的重试设置处理。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, r := range running {
		e.finish(ctx, r, runFailed, "", "执行器关闭，任务未完成", true)
	}
	e.stop()
}

// ServeHTTP 处理中心发来的请求：POST /run、POST /kill、GET /run/:runId/status。
// 另提供无需令牌的 GET /healthz，供容器健康检查使用。
func (e *Executor) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/healthz" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if subtleEqual(req.Header.Get(TokenHeader), e.cfg.Token) {
		e.serve(w, req)
		return
	}
	writeJSON(w, http.StatusUnauthorized, failure(http.StatusUnauthorized, "执行器令牌错误"))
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
		writeJSON(w, http.StatusNotFound, failure(http.StatusNotFound, "执行器不支持该接口："+req.Method+" "+p))
	}
}

// serveRun 接收中心下发的一次执行并立即应答，任务在后台运行。
func (e *Executor) serveRun(w http.ResponseWriter, req *http.Request) {
	var body runRequest
	if !decodeJSON(w, req, &body) {
		return
	}
	if !validRunID(body.RunID) {
		writeJSON(w, http.StatusBadRequest, failure(http.StatusBadRequest, "runId 非法：仅允许字母、数字、下划线、连字符"))
		return
	}
	if err := e.accept(body); err != nil {
		writeJSON(w, http.StatusConflict, failure(http.StatusConflict, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

// accept 记录一次执行。同一 runId 重复送达时不重复运行；正在关闭时不接收。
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

// serveKill 终止一次运行中的执行。已结束的或未知的执行同样返回 2xx。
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

// serveStatus 返回一次执行的当前状态。应答体为 JSON 对象，中心直接读取。
func (e *Executor) serveStatus(w http.ResponseWriter, id string) {
	r := e.lookup(id)
	if r == nil {
		writeJSON(w, http.StatusNotFound, failure(http.StatusNotFound, "执行器中不存在该执行"))
		return
	}
	writeJSON(w, http.StatusOK, r.snapshot())
}

func (e *Executor) lookup(id string) *run {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id]
}

// execute 运行一次执行：启动推送日志的循环，运行任务方法，结束时上报结果。
func (e *Executor) execute(r *run, job *Job, app string) {
	defer e.wg.Done()
	if job == nil || app != e.cfg.App {
		e.finish(e.lifetime, r, runFailed, "",
			fmt.Sprintf("执行器中不存在该执行对应的任务（应用 %s，任务 %s）", app, r.jobName), true)
		return
	}

	// 设置了超时：到期即按超时结束并上报中心，不等待任务方法自行返回。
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

// invoke 调用任务方法；任务 panic 时本次执行记为失败，堆栈写入执行日志。
func invoke(r *run, h Handler) (result string, err error) {
	defer func() {
		if p := recover(); p != nil {
			r.log(levelError, string(debug.Stack()))
			err = fmt.Errorf("任务 panic: %v", p)
		}
	}()
	return h(r.ctx)
}

// describeErr 将任务方法返回的错误转换为说明文字。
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

// finish 结束一次执行：记录结果、取消其上下文，按需将结果上报给中心。以首次调用为准，返回是否由本次调用结束。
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

// flushLoop 在执行过程中周期性地将缓存的日志推送给中心；stop 关闭后退出。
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

// flush 推送一批日志。推送失败的日志放回队列等待下次推送；中心不存在该执行时停止推送。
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
		e.logAbandoned(r, "推送日志", err)
		r.dropLogs()
		return
	}
	r.putBack(lines)
}

// report 将结果上报给中心，持续失败时退避重试；中心明确拒绝或重试时间过长时放弃。
// 每次重试时附带尚未推送的日志，日志过多时的处理见 reportOnce。
func (e *Executor) report(ctx context.Context, r *run) {
	backoff := time.Second
	for attempt := 1; ; attempt++ {
		err := e.reportOnce(ctx, r)
		if err == nil {
			if attempt > 1 {
				e.log.Info("执行结果已上报", "runId", r.id, "job", r.jobName, "attempt", attempt)
			}
			return
		}
		if isFinal(err) {
			e.logAbandoned(r, "上报结果", err)
			return
		}
		if e.closing.Load() || time.Since(r.finishedAt) > reportTTL {
			e.log.Error("上报结果失败，停止重试", "runId", r.id, "job", r.jobName, "err", err)
			return
		}
		if attempt <= 3 {
			e.log.Warn("上报结果失败，稍后重试", "runId", r.id, "job", r.jobName, "err", err)
		} else {
			e.log.Debug("上报结果失败，稍后重试", "runId", r.id, "job", r.jobName, "attempt", attempt, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// reportOnce 上报一次结果，附带尚未推送的日志；失败时把尚未推送的日志全部放回队列，下次重试重新分批推送。
// 中心限制单次请求的体积（16 MB），日志特别多时一次上报放不下：超出单次上限（reportBytes，默认 1 MB）的部分先分批推送给中心；
// 推送不了（无法连接）时只携带开头和结尾各一部分，中间省略的行数写进日志。无论日志多少，结果都能上报。
// 省略只是本次请求的取舍：终报成功才算这些日志处理完，终报失败时中间那段仍留在队列里，不会丢。
func (e *Executor) reportOnce(ctx context.Context, r *run) error {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	lines := r.takeLogs(0)
	body := r.reportBody(nil, e.reportBytes)
	base, _ := json.Marshal(body)
	for len(lines) > 0 && len(base)+len(`,"logs":`)+logSize(lines) > e.reportBytes {
		n := chunkLen(lines, e.reportBytes)
		err := e.call(ctx, http.MethodPost, "/api/v1/executor/runs/"+r.id+"/logs", logsRequest{Lines: lines[:n]}, nil)
		if err != nil {
			if isFinal(err) {
				e.logAbandoned(r, "推送日志", err)
				r.dropLogs()
				lines = nil
				break
			}
			e.log.Warn("日志分批推送失败，上报结果时只携带放得下的部分", "runId", r.id, "job", r.jobName, "err", err)
			break
		}
		// 这一批中心已收到：从待处理的部分去掉，重试时不再推送
		lines = lines[n:]
	}
	body = r.reportBody(lines, e.reportBytes)
	err := e.call(ctx, http.MethodPost, "/api/v1/executor/runs/"+r.id+"/report", body, nil)
	if err != nil {
		// 放回的是尚未推送的全部日志，而不是随终报携带的开头和结尾：中间被省略的那段下次还在
		r.putBack(lines)
	}
	return err
}

// logAbandoned 记录一条放弃上报的日志：中心不存在该执行属于常见情况，其他拒绝源于配置或程序错误。
func (e *Executor) logAbandoned(r *run, what string, err error) {
	notFound := isNotFound(err)
	level, msg := e.log.Error, "：被调度中心拒绝，已放弃"
	if notFound {
		level, msg = e.log.Debug, "：调度中心不存在该执行，已放弃"
	}
	level(what+msg, "runId", r.id, "job", r.jobName, "err", err)
}

// heartbeatLoop 先上报一次心跳，之后按中心建议的间隔上报；失败时按 retryHeartbeat 的间隔重试。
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
				e.log.Warn("心跳上报失败，稍后重试", "center", e.cfg.Center, "err", err)
			} else {
				e.log.Debug("心跳上报失败", "attempt", failing, "err", err)
			}
		} else {
			if failing > 0 {
				e.log.Info("已重新连接调度中心", "center", e.cfg.Center)
			}
			failing = 0
			if next > 0 {
				interval = next // 中心建议的间隔自下一次起生效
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

// prune 从内存中清除已结束一段时间的执行，避免持续累积。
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
		writeJSON(w, http.StatusBadRequest, failure(http.StatusBadRequest, "请求体解析失败："+err.Error()))
		return false
	}
	return true
}

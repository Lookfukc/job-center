package jobcenter

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// 一次执行在执行器这边的状态，和中心用的是同一套词。
const (
	runRunning = "running"
	runSuccess = "success"
	runFailed  = "failed"
)

// 日志的级别，和中心一致。
const (
	levelDebug = "debug"
	levelInfo  = "info"
	levelWarn  = "warn"
	levelError = "error"
)

// 上限，都和协议里写的一样。
const (
	maxLineBytes   = 8 << 10  // 一行日志最多 8 KB
	maxLinesPerRun = 20000    // 一次执行最多记 20000 行
	maxResultBytes = 64 << 10 // 结果摘要最多 64 KB
	maxErrorBytes  = 4 << 10  // 失败原因最多 4 KB
)

// 几个可以调的地方。测试里会改它们。
var (
	flushInterval = 2 * time.Second  // 执行过程中每隔多久推一次日志
	flushLines    = 64               // 攒够这么多行就立刻推
	keepFinished  = 10 * time.Minute // 结束的执行在内存里留多久，中心可能来查状态
	maxKept       = 1000             // 内存里最多留多少次执行
	reportTTL     = time.Hour        // 报结果一直失败时最多重试多久
	callTimeout   = 10 * time.Second // 每次调中心接口的超时
)

// 线上的几种请求和应答。
type runRequest struct {
	RunID       string `json:"runId"`
	App         string `json:"app"`
	JobName     string `json:"jobName"`
	Param       string `json:"param"`
	TimeoutSec  int    `json:"timeoutSec"`
	Attempt     int    `json:"attempt"`
	TriggeredAt string `json:"triggeredAt"`
	// 分片广播：这是第几片（从 0 起）、一共几片。不是分片广播的执行两项都是 0
	ShardIndex int `json:"shardIndex"`
	ShardTotal int `json:"shardTotal"`
}

type logLine struct {
	At      string `json:"at,omitempty"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
}

type logsRequest struct {
	Lines []logLine `json:"lines"`
}

type reportRequest struct {
	Status     string    `json:"status"`
	Result     string    `json:"result,omitempty"`
	Error      string    `json:"error,omitempty"`
	StartedAt  string    `json:"startedAt,omitempty"`
	FinishedAt string    `json:"finishedAt,omitempty"`
	Logs       []logLine `json:"logs,omitempty"`
}

type runStatus struct {
	Status     string `json:"status"`
	Result     string `json:"result"`
	Error      string `json:"error"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// run 是执行器这一侧的一次执行：它的上下文、日志、结果。
type run struct {
	id         string
	jobName    string
	param      string
	attempt    int
	timeout    time.Duration
	shardIndex int
	shardTotal int

	startedAt time.Time
	ctx       context.Context
	cancel    context.CancelFunc
	logger    *slog.Logger
	kick      chan struct{} // 攒够一批日志了，叫推日志的循环别等了

	sendMu sync.Mutex // 推日志、报结果一次只发一路，中心收到的顺序才和写下的一样

	mu         sync.Mutex
	finished   bool
	status     string
	result     string
	errMsg     string
	finishedAt time.Time
	logs       []logLine // 写下了、还没推给中心的
	logsTotal  int       // 写下的总行数，到了上限就不再记
	dropped    bool      // 这次执行丢过日志
	logsDead   bool      // 中心不认这次执行了，日志不用再推
}

// newRun 建一次执行。min 是报给中心的最低日志级别（Config.LogLevel）。
func newRun(base context.Context, req runRequest, min slog.Level) *run {
	r := &run{
		id:         req.RunID,
		jobName:    req.JobName,
		param:      req.Param,
		attempt:    req.Attempt,
		timeout:    time.Duration(max(req.TimeoutSec, 0)) * time.Second,
		shardIndex: req.ShardIndex,
		shardTotal: req.ShardTotal,
		startedAt:  time.Now(),
		kick:       make(chan struct{}, 1),
	}
	r.ctx, r.cancel = context.WithCancel(context.WithValue(base, runKey{}, r))
	r.logger = slog.New(&runLogHandler{r: r, min: min})
	return r
}

// snapshot 返回此刻的状态，给中心来查时用。
func (r *run) snapshot() runStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := runStatus{Status: runRunning, StartedAt: formatTime(r.startedAt)}
	if r.finished {
		out.Status = r.status
		out.Result = r.result
		out.Error = r.errMsg
		out.FinishedAt = formatTime(r.finishedAt)
	}
	return out
}

// reportBody 组出报结果的请求体。
func (r *run) reportBody(lines []logLine) reportRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return reportRequest{
		Status:     r.status,
		Result:     r.result,
		Error:      r.errMsg,
		StartedAt:  formatTime(r.startedAt),
		FinishedAt: formatTime(r.finishedAt),
		Logs:       lines,
	}
}

// log 往这次执行的日志里写；内容里有换行的，按行拆开。
func (r *run) log(level, message string) {
	at := formatTime(time.Now())
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(message) > 0 {
		line := message
		if i := strings.IndexByte(message, '\n'); i >= 0 {
			line, message = message[:i], message[i+1:]
		} else {
			message = ""
		}
		line = strings.TrimSuffix(line, "\r")
		if r.logsTotal >= maxLinesPerRun {
			r.dropped = true
			break
		}
		r.logsTotal++
		r.logs = append(r.logs, logLine{At: at, Level: level, Message: truncate(line, maxLineBytes)})
	}
	if len(r.logs) >= flushLines {
		r.signal()
	}
}

// signal 叫推日志的循环现在就推；已经在等了就不重复叫。
func (r *run) signal() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// takeLogs 取走攒着的日志（最多 max 行，0 是全部）。
func (r *run) takeLogs(max int) []logLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logsDead || len(r.logs) == 0 {
		return nil
	}
	if max > 0 && len(r.logs) > max {
		out := make([]logLine, max)
		copy(out, r.logs[:max])
		r.logs = append([]logLine(nil), r.logs[max:]...)
		return out
	}
	out := r.logs
	r.logs = nil
	return out
}

// putBack 把没推出去的日志放回队首，下次接着推。
func (r *run) putBack(lines []logLine) {
	if len(lines) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(lines, r.logs...)
}

func (r *run) dropLogs() {
	r.mu.Lock()
	r.logsDead = true
	r.logs = nil
	r.mu.Unlock()
}

// runLogHandler 是写进执行日志的 slog.Handler：任务方法里用 Logger(ctx) 拿到的日志器就是它。
// 一条记录写成一行：内容，后面跟「键=值」。
//
// With 加的属性记在加它的时候所在的那一组里，所以这里按组记：states[0] 是最外层，
// 之后每个是 WithGroup 开出来的一组。slog 的 logger 每次用完就丢，所以这里从不修改、只复制。
type runLogHandler struct {
	r *run
	// min 是报给中心的最低级别（Config.LogLevel）：比它低的日志不记
	min    slog.Level
	states []logGroup
}

// logGroup 是一组属性和它的组名；最外层那组的名字是空。
type logGroup struct {
	name  string
	attrs []slog.Attr
}

var _ slog.Handler = (*runLogHandler)(nil)

func (h *runLogHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.min }

func (h *runLogHandler) Handle(_ context.Context, rec slog.Record) error {
	var b strings.Builder
	b.WriteString(rec.Message)
	prefix := ""
	for _, g := range h.states {
		prefix = joinGroup(prefix, g.name)
		for _, a := range g.attrs {
			writeAttr(&b, prefix, a)
		}
	}
	rec.Attrs(func(a slog.Attr) bool {
		writeAttr(&b, prefix, a)
		return true
	})
	h.r.log(levelName(rec.Level), b.String())
	return nil
}

func (h *runLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	// 属性加进最后一组；没有过 WithGroup 时最后一组就是最外层
	next := h.clone()
	g := &next[len(next)-1]
	g.attrs = append(slices.Clip(g.attrs), attrs...)
	return &runLogHandler{r: h.r, min: h.min, states: next}
}

func (h *runLogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := h.clone()
	return &runLogHandler{r: h.r, min: h.min, states: append(next, logGroup{name: name})}
}

// clone 复制一份组备用；还没有组时先补上最外层那一组。只有最后一组会被改，所以只复制它的属性。
func (h *runLogHandler) clone() []logGroup {
	if len(h.states) == 0 {
		return []logGroup{{}}
	}
	next := slices.Clone(h.states)
	last := next[len(next)-1]
	last.attrs = slices.Clip(last.attrs)
	next[len(next)-1] = last
	return next
}

func joinGroup(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "." + b
}

func writeAttr(b *strings.Builder, group string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() == slog.KindGroup {
		// 组里的属性平铺着写，键前面带上组名；没有名字的组直接并进当前这一组
		for _, g := range a.Value.Group() {
			writeAttr(b, joinGroup(group, a.Key), g)
		}
		return
	}
	if a.Key == "" { // 键和值都是空的属性按 slog 的规定忽略；只有键是空的没处放
		return
	}
	b.WriteByte(' ')
	b.WriteString(joinGroup(group, a.Key))
	b.WriteByte('=')
	b.WriteString(valueText(a.Value))
}

// valueText 把值写成文字；有空格、引号这些容易看岔的字符时加引号。
func valueText(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		return quote(v.String())
	case slog.KindTime:
		return v.Time().Format(time.RFC3339Nano)
	case slog.KindDuration:
		return v.Duration().String()
	default:
		return quote(fmt.Sprint(v.Any()))
	}
}

func quote(s string) string {
	if s == "" {
		return `""`
	}
	for _, c := range s {
		if unicode.IsSpace(c) || c == '"' || c == '=' || !unicode.IsPrint(c) {
			return strconv.Quote(s)
		}
	}
	return s
}

// levelName 把 slog 的级别归到中心的四档上。
func levelName(l slog.Level) string {
	switch {
	case l < slog.LevelInfo:
		return levelDebug
	case l < slog.LevelWarn:
		return levelInfo
	case l < slog.LevelError:
		return levelWarn
	default:
		return levelError
	}
}

// truncate 按字节截断，不截在半个字中间。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= utf8.RuneSelf {
		s = s[:len(s)-1] // 刚才切掉的那个字的头一个字节
	}
	return s
}

// clip 按字节上限截一段文字，先去掉首尾空白；超过上限的截掉。
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return truncate(s, max)
}

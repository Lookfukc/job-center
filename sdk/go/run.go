package jobcenter

import (
	"context"
	"encoding/json"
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

// 一次执行在执行器侧的状态，与中心使用的值一致。
const (
	runRunning = "running"
	runSuccess = "success"
	runFailed  = "failed"
)

// 日志级别，与中心一致。
const (
	levelDebug = "debug"
	levelInfo  = "info"
	levelWarn  = "warn"
	levelError = "error"
)

// 上限，均与协议一致。
const (
	maxLineBytes   = 8 << 10  // 单行日志最多 8 KB
	maxLinesPerRun = 20000    // 单次执行最多记录 20000 行
	maxResultBytes = 64 << 10 // 结果摘要最多 64 KB
	maxErrorBytes  = 4 << 10  // 失败原因最多 4 KB
)

// 可调节的参数，测试中会修改它们。
var (
	flushInterval = 2 * time.Second  // 执行过程中推送日志的间隔
	flushLines    = 64               // 缓存达到该行数时立即推送
	keepFinished  = 10 * time.Minute // 已结束的执行在内存中的保留时长，中心可能查询其状态
	maxKept       = 1000             // 内存中最多保留的执行数
	reportTTL     = time.Hour        // 上报结果持续失败时的最长重试时长
	callTimeout   = 10 * time.Second // 每次调用中心接口的超时时间
)

// 传输中的请求和应答类型
type runRequest struct {
	RunID       string `json:"runId"`
	App         string `json:"app"`
	JobName     string `json:"jobName"`
	Param       string `json:"param"`
	TimeoutSec  int    `json:"timeoutSec"`
	Attempt     int    `json:"attempt"`
	TriggeredAt string `json:"triggeredAt"`
	// 分片广播：当前是第几片（从 0 起）和总片数；非分片广播的执行两项均为 0。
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

// run 是执行器侧的一次执行：包含其上下文、日志和结果。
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
	kick      chan struct{} // 日志达到一批时通知推送循环立即推送

	sendMu sync.Mutex // 推送日志、上报结果串行发送，保证中心收到的顺序与写入顺序一致

	mu         sync.Mutex
	finished   bool
	status     string
	result     string
	errMsg     string
	finishedAt time.Time
	logs       []logLine // 已写入、尚未推送给中心的日志
	logsTotal  int       // 已写入的总行数，达到上限后不再记录
	dropped    bool      // 本次执行丢弃过日志
	logsDead   bool      // 中心不存在本次执行，日志不再推送
}

// newRun 创建一次执行。min 是上报给中心的最低日志级别（Config.LogLevel）。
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

// snapshot 返回当前状态，供中心查询使用。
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

// reportBody 组装上报结果的请求体。lines 为随结果上报的日志：写成 JSON 后超过 max 字节（单次请求的上限）时
// 只保留开头和结尾各一部分，中间用一行说明省略的行数，保证请求体不超限、结果能够上报。
func (r *run) reportBody(lines []logLine, max int) reportRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	body := reportRequest{
		Status:     r.status,
		Result:     r.result,
		Error:      r.errMsg,
		StartedAt:  formatTime(r.startedAt),
		FinishedAt: formatTime(r.finishedAt),
	}
	base, _ := json.Marshal(body)
	body.Logs = fitForReport(lines, len(base)+len(`,"logs":`), max)
	return body
}

// lineSize 返回一行日志写成 JSON 后在数组中占用的字节数，含与下一项之间的逗号。
func lineSize(l logLine) int {
	b, _ := json.Marshal(l)
	return len(b) + 1
}

// logSize 返回一组日志写成 JSON 数组的字节数。
func logSize(lines []logLine) int {
	n := 1 // 左右方括号，多算一个字节无妨
	for _, l := range lines {
		n += lineSize(l)
	}
	return n
}

// chunkLen 返回从 lines 开头起一次推送最多携带的行数：请求体不超过 max 字节，至少 1 行。
func chunkLen(lines []logLine, max int) int {
	const frame = len(`{"lines":[]}`)
	size, n := frame, 0
	for n < len(lines) {
		if n > 0 && size+lineSize(lines[n]) > max {
			break
		}
		size += lineSize(lines[n])
		n++
	}
	return n
}

// fitForReport 从 lines 中取出随结果上报的日志：连同 base 字节的其他内容不超过 max 字节。
// 全部放得下时按原值返回；否则保留开头和结尾各一部分，中间用一行说明省略的行数。
func fitForReport(lines []logLine, base, max int) []logLine {
	if len(lines) == 0 || base+logSize(lines) <= max {
		return lines
	}
	// 说明行的长度与省略、保留的行数有关，先按位数最多的数字预留
	marker := omittedLine(lines[0].At, len(lines), len(lines), len(lines))
	half := max - base - lineSize(marker)
	if half < 0 {
		half = 0
	}
	half /= 2
	head, used := 0, 0
	for head < len(lines) && used+lineSize(lines[head]) <= half {
		used += lineSize(lines[head])
		head++
	}
	tail := 0
	for used = 0; tail < len(lines)-head && used+lineSize(lines[len(lines)-1-tail]) <= half; {
		used += lineSize(lines[len(lines)-1-tail])
		tail++
	}
	out := make([]logLine, 0, head+tail+1)
	out = append(out, lines[:head]...)
	out = append(out, omittedLine(lines[head].At, len(lines)-head-tail, head, tail))
	return append(out, lines[len(lines)-tail:]...)
}

// omittedLine 是省略中间日志时写入的说明行：写明省略多少行、保留多少行。
func omittedLine(at string, omitted, head, tail int) logLine {
	return logLine{At: at, Level: levelWarn, Message: fmt.Sprintf("中间省略 %d 行日志（保留开头 %d 行、结尾 %d 行）", omitted, head, tail)}
}

// log 向本次执行的日志写入内容；内容含换行时按行拆分。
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

// signal 通知推送日志的循环立即推送；已有待处理通知时不重复发送。
func (r *run) signal() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// takeLogs 取走缓存的日志（最多 max 行，0 表示全部）。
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

// putBack 将未推送成功的日志放回队列头部，下次继续推送。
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

// runLogHandler 是写入执行日志的 slog.Handler：任务方法中通过 Logger(ctx) 获取的日志器即使用它。
// 一条记录写为一行：内容，后跟「键=值」。
//
// With 添加的属性记录在添加时所在的组中，因此按组保存：states[0] 为最外层，
// 之后每个为 WithGroup 开启的组。slog 的 logger 用后即弃，因此这里从不修改、只复制。
type runLogHandler struct {
	r *run
	// min 是上报给中心的最低级别（Config.LogLevel）：低于该级别的日志不记录
	min    slog.Level
	states []logGroup
}

// logGroup 是一组属性及其组名；最外层组的名字为空。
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
	// 属性加入最后一组；未经 WithGroup 时最后一组即最外层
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

// clone 复制一份组备用；尚无组时先补上最外层组。只有最后一组会被修改，因此仅复制其属性。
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
		// 组内的属性平铺写入，键前附带组名；无名称的组直接并入当前组
		for _, g := range a.Value.Group() {
			writeAttr(b, joinGroup(group, a.Key), g)
		}
		return
	}
	if a.Key == "" { // 键和值均为空的属性按 slog 规定忽略；仅键为空的属性无处存放
		return
	}
	b.WriteByte(' ')
	b.WriteString(joinGroup(group, a.Key))
	b.WriteByte('=')
	b.WriteString(valueText(a.Value))
}

// valueText 将值转换为文本；含空格、引号等易混淆的字符时加引号。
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

// levelName 将 slog 的级别归入中心的四个级别。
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

// truncate 按字节截断，不在字符中间截断。
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= utf8.RuneSelf {
		s = s[:len(s)-1] // 刚被截断的字符的首个字节
	}
	return s
}

// clip 按字节上限截断文本，先去除首尾空白；超过上限的部分截掉。
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return truncate(s, max)
}

package metrics

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/model"
)

// 指标：给 /metrics 看的数字，Prometheus 的文本格式，不用登录。
//
// 两类数字混在一起给：
//   - 数起来只增不减的（结束的执行、发出的告警、处理的请求）记在这个进程的内存里，从进程启动开始数。
//     几份中心各数各的，查的时候加起来就是全部。
//   - 随库走的（有多少任务、多少在排队、多少执行器在线）有人来看的时候现查一遍库，几份中心查到的都一样。
//
// 任务名不带进指标：任务有成千上万个，带进去指标的数量就跟着任务数走了。要按任务看，去控制台的报表页。

// overdueAfter：登记了这么久还没发出去的执行，算「压着没跑」。
const overdueAfter = time.Minute

var (
	durationBuckets = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300, 600, 1800, 3600}
	latencyBuckets  = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
)

// Metrics 攒着要给出的数字。New 建出来，接进各处去数，再 ServeHTTP 给出去。
type Metrics struct {
	version string
	started time.Time
	now     func() time.Time

	mu       sync.Mutex
	runs     map[runKey]uint64     // 结束的执行：应用 × 状态 × 触发方式
	duration map[string]*histogram // 每个应用的执行耗时（秒）
	alerts   map[alertKey]uint64   // 告警：类型 × 状态
	requests map[requestKey]uint64 // 请求：路由模板 × 状态码类别
	latency  map[string]*histogram // 每个路由模板的请求耗时（秒）
	ticks    map[string]uint64     // 调度跑了多少拍：ok / panic
	lastTick time.Time

	db        *gorm.DB
	leader    func() bool
	liveAfter time.Duration // 多久没心跳算离线
}

type runKey struct{ app, status, trigger string }

type alertKey struct{ kind, status string }

type requestKey struct{ route, class string }

// New 建一份指标。version 是中心的版本号，原样放在 job_center_build_info 里。
func New(version string) *Metrics {
	return &Metrics{
		version:  version,
		started:  time.Now(),
		now:      time.Now,
		runs:     map[runKey]uint64{},
		duration: map[string]*histogram{},
		alerts:   map[alertKey]uint64{},
		requests: map[requestKey]uint64{},
		latency:  map[string]*histogram{},
		ticks:    map[string]uint64{},
	}
}

// Attach 接上数据库、判断主实例的函数和「多久没心跳算离线」。随库走的数字从这里查。
func (m *Metrics) Attach(db *gorm.DB, leader func() bool, liveAfter time.Duration) {
	m.db, m.leader, m.liveAfter = db, leader, liveAfter
}

// RunFinished 在一次执行刚结束时数一笔。还会重试的那次失败也数：它就是一次执行。
func (m *Metrics) RunFinished(run *model.JobRun, _ bool) {
	if run == nil {
		return
	}
	m.mu.Lock()
	m.runs[runKey{run.App, run.Status, run.Trigger}]++
	if !run.Started.IsZero() && !run.Finished.IsZero() {
		if d := run.Finished.Sub(run.Started); d >= 0 {
			bucketOf(m.duration, run.App, durationBuckets).observe(d.Seconds())
		}
	}
	m.mu.Unlock()
}

// AlertEvent 在一条告警记下来、或者发完了的时候数一笔。
func (m *Metrics) AlertEvent(kind, status string) {
	m.mu.Lock()
	m.alerts[alertKey{kind, status}]++
	m.mu.Unlock()
}

// Request 在一个请求处理完的时候数一笔：route 是路由模板（/api/v1/runs/:runId），class 是状态码类别（2xx、4xx、5xx）。
func (m *Metrics) Request(route, class string, took time.Duration) {
	m.mu.Lock()
	m.requests[requestKey{route, class}]++
	if took > 0 {
		bucketOf(m.latency, route, latencyBuckets).observe(took.Seconds())
	}
	m.mu.Unlock()
}

// Tick 在调度跑完一拍的时候数一笔。ok 为假是这一拍出了 panic（进程照旧崩，这里只是先记下来）。
func (m *Metrics) Tick(ok bool) {
	result := "ok"
	if !ok {
		result = "panic"
	}
	m.mu.Lock()
	m.ticks[result]++
	m.lastTick = m.now()
	m.mu.Unlock()
}

// ServeHTTP 给出全部指标，Prometheus 的文本格式。
func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	now := m.now()
	var b strings.Builder
	p := &printer{b: &b}

	p.header("job_center_build_info", "gauge", "版本信息。")
	p.value("job_center_build_info", labels("version", m.version, "go", runtime.Version(), "os", runtime.GOOS, "arch", runtime.GOARCH), 1)
	p.header("job_center_uptime_seconds", "gauge", "这个进程启动了多久。")
	p.value("job_center_uptime_seconds", "", now.Sub(m.started).Seconds())
	m.writeProcess(p)
	m.writeMemory(p, now)
	m.writeDB(p, ctx, now)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, b.String())
}

// writeProcess 给出 Go 运行时自己的数字。
func (m *Metrics) writeProcess(p *printer) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	threads, _ := runtime.ThreadCreateProfile(nil)
	p.header("go_goroutines", "gauge", "协程数。")
	p.value("go_goroutines", "", float64(runtime.NumGoroutine()))
	p.header("go_threads", "gauge", "系统线程数。")
	p.value("go_threads", "", float64(threads))
	p.header("go_memstats_alloc_bytes", "gauge", "堆上正在用的字节数。")
	p.value("go_memstats_alloc_bytes", "", float64(ms.Alloc))
	p.header("go_memstats_sys_bytes", "gauge", "从系统那里拿来的字节数。")
	p.value("go_memstats_sys_bytes", "", float64(ms.Sys))
	p.header("go_gc_runs_total", "counter", "垃圾回收跑了几次（这个进程启动以来）。")
	p.value("go_gc_runs_total", "", float64(ms.NumGC))
}

// writeMemory 给出记在内存里的数字和调度器的情况。
func (m *Metrics) writeMemory(p *printer, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p.header("job_center_runs_total", "counter", "这个进程启动以来结束的执行次数，按应用、状态、触发方式。")
	each(m.runs, func(k runKey) string { return k.app + "\x00" + k.status + "\x00" + k.trigger }, func(k runKey, v uint64) {
		p.value("job_center_runs_total", labels("app", k.app, "status", k.status, "trigger", k.trigger), float64(v))
	})
	p.header("job_center_run_duration_seconds", "histogram", "一次执行用了多久（秒），按应用。")
	each(m.duration, same, func(app string, h *histogram) { p.histogram("job_center_run_duration_seconds", "app", app, h) })

	p.header("job_center_alerts_total", "counter", "这个进程启动以来记下来的告警，按类型和状态。记下来的时候数一次 pending，每发完一次再数一次最后的状态。")
	each(m.alerts, func(k alertKey) string { return k.kind + "\x00" + k.status }, func(k alertKey, v uint64) {
		p.value("job_center_alerts_total", labels("kind", k.kind, "status", k.status), float64(v))
	})

	p.header("job_center_http_requests_total", "counter", "这个进程启动以来处理的请求，按路由模板和状态码类别。")
	each(m.requests, func(k requestKey) string { return k.route + "\x00" + k.class }, func(k requestKey, v uint64) {
		p.value("job_center_http_requests_total", labels("route", k.route, "status", k.class), float64(v))
	})
	p.header("job_center_http_request_duration_seconds", "histogram", "一个请求用了多久（秒），按路由模板。")
	each(m.latency, same, func(route string, h *histogram) {
		p.histogram("job_center_http_request_duration_seconds", "route", route, h)
	})

	p.header("job_center_scheduler_leader", "gauge", "这个实例现在是不是调度主实例（1 是）。")
	leader := m.leader != nil && m.leader()
	p.value("job_center_scheduler_leader", "", boolNum(leader))
	p.header("job_center_scheduler_last_tick_seconds", "gauge", "调度主实例最近一拍离现在多久。不是主实例的给 0；这个数一直涨说明调度卡住了。")
	var age float64
	if leader && !m.lastTick.IsZero() {
		age = now.Sub(m.lastTick).Seconds()
	}
	p.value("job_center_scheduler_last_tick_seconds", "", age)
	p.header("job_center_scheduler_ticks_total", "counter", "这个进程启动以来调度跑了多少拍，按结果。")
	each(m.ticks, same, func(result string, v uint64) {
		p.value("job_center_scheduler_ticks_total", labels("result", result), float64(v))
	})
}

// writeDB 现查一遍库，给出任务、在排队和在执行的、执行器、告警的数目。查不到就只给 job_center_db_up 0。
func (m *Metrics) writeDB(p *printer, ctx context.Context, now time.Time) {
	if m.db == nil {
		return
	}
	if sqlDB, err := m.db.DB(); err == nil {
		st := sqlDB.Stats()
		p.header("job_center_db_connections", "gauge", "连着数据库的连接数。")
		p.value("job_center_db_connections", labels("state", "in_use"), float64(st.InUse))
		p.value("job_center_db_connections", labels("state", "idle"), float64(st.Idle))
	}

	db := m.db.WithContext(ctx)
	var jobRows []struct {
		App     string
		Total   int64
		Enabled int64
		Missing int64
	}
	var runRows []struct {
		App     string
		Status  string
		Total   int64
		Overdue int64
	}
	var instRows []struct {
		App   string
		Total int64
		Live  int64
	}
	var alertRows []struct {
		Status string
		Total  int64
	}
	ok := true
	fail := func(err error) {
		if err != nil {
			ok = false
		}
	}
	fail(db.Raw(`SELECT app, COUNT(*) AS total,
		SUM(CASE WHEN enabled AND NOT missing THEN 1 ELSE 0 END) AS enabled,
		SUM(CASE WHEN missing THEN 1 ELSE 0 END) AS missing
		FROM jobs GROUP BY app`).Scan(&jobRows).Error)
	fail(db.Raw(`SELECT app, status, COUNT(*) AS total, SUM(CASE WHEN triggered < ? THEN 1 ELSE 0 END) AS overdue
		FROM job_runs WHERE status IN (?, ?) GROUP BY app, status`, model.FromTime(now.Add(-overdueAfter)), model.RunQueued, model.RunRunning).Scan(&runRows).Error)
	fail(db.Raw(`SELECT app, COUNT(*) AS total, SUM(CASE WHEN last_beat >= ? THEN 1 ELSE 0 END) AS live
		FROM instances GROUP BY app`, model.FromTime(now.Add(-m.liveAfter))).Scan(&instRows).Error)
	fail(db.Raw(`SELECT status, COUNT(*) AS total FROM alert_events WHERE created >= ? GROUP BY status`, model.FromTime(now.Add(-24*time.Hour))).Scan(&alertRows).Error)

	p.header("job_center_db_up", "gauge", "取指标的时候能不能查到库（1 是）。")
	p.value("job_center_db_up", "", boolNum(ok))
	if !ok {
		return
	}

	p.header("job_center_jobs", "gauge", "任务数，按应用和状态。enabled：启用着；disabled：停用了；missing：代码里已经没有了。")
	for _, r := range jobRows {
		p.value("job_center_jobs", labels("app", r.App, "state", "enabled"), float64(r.Enabled))
		p.value("job_center_jobs", labels("app", r.App, "state", "disabled"), float64(r.Total-r.Enabled-r.Missing))
		p.value("job_center_jobs", labels("app", r.App, "state", "missing"), float64(r.Missing))
	}
	p.header("job_center_runs_active", "gauge", "此刻没跑完的执行数，按应用和状态。")
	var pending, failed int64
	overdue := map[string]int64{}
	for _, r := range runRows {
		p.value("job_center_runs_active", labels("app", r.App, "status", r.Status), float64(r.Total))
		if r.Status == model.RunQueued {
			overdue[r.App] = r.Overdue
		}
	}
	p.header("job_center_runs_overdue", "gauge", "登记了超过一分钟还没发出去的执行数，按应用。一直不是 0 说明执行器接不过来了。")
	each(overdue, same, func(app string, n int64) { p.value("job_center_runs_overdue", labels("app", app), float64(n)) })
	p.header("job_center_executors", "gauge", "执行器实例数，按应用。live：最近有心跳；offline：很久没报了。")
	for _, r := range instRows {
		p.value("job_center_executors", labels("app", r.App, "state", "live"), float64(r.Live))
		p.value("job_center_executors", labels("app", r.App, "state", "offline"), float64(r.Total-r.Live))
	}
	for _, r := range alertRows {
		switch r.Status {
		case "pending":
			pending = r.Total
		case "failed":
			failed = r.Total
		}
	}
	p.header("job_center_alerts_pending", "gauge", "还没发出去的告警数。")
	p.value("job_center_alerts_pending", "", float64(pending))
	p.header("job_center_alerts_failed_last_day", "gauge", "最近 24 小时发送失败的告警数。")
	p.value("job_center_alerts_failed_last_day", "", float64(failed))
}

// bucketOf 取某一类的分布，没有就建。
func bucketOf(m map[string]*histogram, key string, buckets []float64) *histogram {
	h, ok := m[key]
	if !ok {
		h = newHistogram(buckets)
		m[key] = h
	}
	return h
}

// each 按顺序遍历一张表：名字（name）小的在前，给出去的指标才是排好序的。
func each[K comparable, V any](m map[K]V, name func(K) string, fn func(K, V)) {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return name(keys[i]) < name(keys[j]) })
	for _, k := range keys {
		fn(k, m[k])
	}
}

func same(s string) string { return s }

func boolNum(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// histogram 是一个分布：每个桶里的累计次数，加上总和和总次数。
type histogram struct {
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

func newHistogram(buckets []float64) *histogram {
	return &histogram{buckets: buckets, counts: make([]uint64, len(buckets))}
}

func (h *histogram) observe(v float64) {
	h.sum += v
	h.count++
	for i, le := range h.buckets {
		if v <= le {
			h.counts[i]++
		}
	}
}

// printer 往一个缓冲里写指标。
type printer struct{ b *strings.Builder }

// header 写一个指标的开头两行：说明和类型。同一个指标的全部取值要挨在一起，中间不能夹别的指标。
func (p *printer) header(name, typ, help string) {
	fmt.Fprintf(p.b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

func (p *printer) value(name, label string, v float64) {
	fmt.Fprintf(p.b, "%s%s %s\n", name, label, strconv.FormatFloat(v, 'g', -1, 64))
}

// histogram 写出一个分布。
func (p *printer) histogram(name, key, val string, h *histogram) {
	base := labels(key, val)
	for i, le := range h.buckets {
		p.value(name+"_bucket", withLabel(base, "le", strconv.FormatFloat(le, 'g', -1, 64)), float64(h.counts[i]))
	}
	p.value(name+"_bucket", withLabel(base, "le", "+Inf"), float64(h.count))
	p.value(name+"_sum", base, h.sum)
	p.value(name+"_count", base, float64(h.count))
}

// labels 拼一组标签，顺序照给的来。
func labels(pairs ...string) string {
	if len(pairs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pairs[i])
		b.WriteString(`="`)
		b.WriteString(escape(pairs[i+1]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// withLabel 在一组标签后面再加一个。
func withLabel(base, key, val string) string {
	if base == "" {
		return labels(key, val)
	}
	return base[:len(base)-1] + `,` + key + `="` + escape(val) + `"}`
}

// escape 转义标签值里的反斜杠、换行和引号。
func escape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

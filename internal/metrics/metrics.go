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

// 指标：/metrics 输出的数据，Prometheus 文本格式，无需登录。
//
// 输出两类数据：
//   - 只增不减的计数（结束的执行、发出的告警、处理的请求）记录在本进程内存中，自进程启动起累计。
//     各中心实例分别计数，查询时求和即为总量。
//   - 随数据库变化的数据（任务数、排队中的执行数、在线执行器数）在每次抓取时查询数据库，
//     各中心实例查询结果相同。
//
// 指标不包含任务名：任务数量可达数千以上，包含任务名会使指标数量随任务数增长。
// 按任务查看须使用控制台的报表页。

// overdueAfter：创建执行记录后超过该时长仍未下发的执行计为积压。
const overdueAfter = time.Minute

var (
	durationBuckets = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300, 600, 1800, 3600}
	latencyBuckets  = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
)

// Metrics 保存待输出的指标数据。由 New 创建，接入各处计数，再由 ServeHTTP 输出。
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
	ticks    map[string]uint64     // 调度拍数：ok / panic
	lastTick time.Time

	db        *gorm.DB
	leader    func() bool
	liveAfter time.Duration // 超过该时长未上报心跳的执行器视为离线
}

type runKey struct{ app, status, trigger string }

type alertKey struct{ kind, status string }

type requestKey struct{ route, class string }

// New 创建指标收集器。version 为中心的版本号，直接写入 job_center_build_info。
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

// Attach 关联数据库、判断主实例的函数和执行器离线判定时长。随数据库变化的指标通过此处关联的数据源查询。
func (m *Metrics) Attach(db *gorm.DB, leader func() bool, liveAfter time.Duration) {
	m.db, m.leader, m.liveAfter = db, leader, liveAfter
}

// RunFinished 在一次执行结束时计数。之后将重试的失败执行同样计数：每次执行均计一次。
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

// AlertEvent 在告警记录创建或发送完成时计数。
func (m *Metrics) AlertEvent(kind, status string) {
	m.mu.Lock()
	m.alerts[alertKey{kind, status}]++
	m.mu.Unlock()
}

// Request 在请求处理完成时计数：route 为路由模板（/api/v1/runs/:runId），class 为状态码类别（2xx、4xx、5xx）。
func (m *Metrics) Request(route, class string, took time.Duration) {
	m.mu.Lock()
	m.requests[requestKey{route, class}]++
	if took > 0 {
		bucketOf(m.latency, route, latencyBuckets).observe(took.Seconds())
	}
	m.mu.Unlock()
}

// Tick 在调度器完成一拍时计数。ok 为假表示该拍发生 panic（进程仍会退出，此处仅先行记录）。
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

// ServeHTTP 以 Prometheus 文本格式输出全部指标。
func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	now := m.now()
	var b strings.Builder
	p := &printer{b: &b}

	p.header("job_center_build_info", "gauge", "版本信息。")
	p.value("job_center_build_info", labels("version", m.version, "go", runtime.Version(), "os", runtime.GOOS, "arch", runtime.GOARCH), 1)
	p.header("job_center_uptime_seconds", "gauge", "进程启动至今的时长。")
	p.value("job_center_uptime_seconds", "", now.Sub(m.started).Seconds())
	m.writeProcess(p)
	m.writeMemory(p, now)
	m.writeDB(p, ctx, now)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, b.String())
}

// writeProcess 输出 Go 运行时指标。
func (m *Metrics) writeProcess(p *printer) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	threads, _ := runtime.ThreadCreateProfile(nil)
	p.header("go_goroutines", "gauge", "协程数。")
	p.value("go_goroutines", "", float64(runtime.NumGoroutine()))
	p.header("go_threads", "gauge", "系统线程数。")
	p.value("go_threads", "", float64(threads))
	p.header("go_memstats_alloc_bytes", "gauge", "堆上正在使用的字节数。")
	p.value("go_memstats_alloc_bytes", "", float64(ms.Alloc))
	p.header("go_memstats_sys_bytes", "gauge", "从系统获取的字节数。")
	p.value("go_memstats_sys_bytes", "", float64(ms.Sys))
	p.header("go_gc_runs_total", "counter", "进程启动以来垃圾回收的次数。")
	p.value("go_gc_runs_total", "", float64(ms.NumGC))
}

// writeMemory 输出内存中记录的指标和调度器状态。
func (m *Metrics) writeMemory(p *printer, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p.header("job_center_runs_total", "counter", "进程启动以来结束的执行次数，按应用、状态、触发方式划分。")
	each(m.runs, func(k runKey) string { return k.app + "\x00" + k.status + "\x00" + k.trigger }, func(k runKey, v uint64) {
		p.value("job_center_runs_total", labels("app", k.app, "status", k.status, "trigger", k.trigger), float64(v))
	})
	p.header("job_center_run_duration_seconds", "histogram", "单次执行的耗时（秒），按应用划分。")
	each(m.duration, same, func(app string, h *histogram) { p.histogram("job_center_run_duration_seconds", "app", app, h) })

	p.header("job_center_alerts_total", "counter", "进程启动以来记录的告警，按类型和状态划分。记录时计一次 pending，每次发送完成后再按最终状态计一次。")
	each(m.alerts, func(k alertKey) string { return k.kind + "\x00" + k.status }, func(k alertKey, v uint64) {
		p.value("job_center_alerts_total", labels("kind", k.kind, "status", k.status), float64(v))
	})

	p.header("job_center_http_requests_total", "counter", "进程启动以来处理的请求，按路由模板和状态码类别划分。")
	each(m.requests, func(k requestKey) string { return k.route + "\x00" + k.class }, func(k requestKey, v uint64) {
		p.value("job_center_http_requests_total", labels("route", k.route, "status", k.class), float64(v))
	})
	p.header("job_center_http_request_duration_seconds", "histogram", "单个请求的耗时（秒），按路由模板划分。")
	each(m.latency, same, func(route string, h *histogram) {
		p.histogram("job_center_http_request_duration_seconds", "route", route, h)
	})

	p.header("job_center_scheduler_leader", "gauge", "当前实例是否为调度主实例（1 表示是）。")
	leader := m.leader != nil && m.leader()
	p.value("job_center_scheduler_leader", "", boolNum(leader))
	p.header("job_center_scheduler_last_tick_seconds", "gauge", "调度主实例最近一拍距当前的时间（秒）。非主实例输出 0；该值持续增长说明调度已阻塞。")
	var age float64
	if leader && !m.lastTick.IsZero() {
		age = now.Sub(m.lastTick).Seconds()
	}
	p.value("job_center_scheduler_last_tick_seconds", "", age)
	p.header("job_center_scheduler_ticks_total", "counter", "进程启动以来调度执行的拍数，按结果划分。")
	each(m.ticks, same, func(result string, v uint64) {
		p.value("job_center_scheduler_ticks_total", labels("result", result), float64(v))
	})
}

// writeDB 查询数据库，输出任务、排队和执行中的执行、执行器、告警的数量。
// 查询失败时仅输出 job_center_db_up 0。
func (m *Metrics) writeDB(p *printer, ctx context.Context, now time.Time) {
	if m.db == nil {
		return
	}
	if sqlDB, err := m.db.DB(); err == nil {
		st := sqlDB.Stats()
		p.header("job_center_db_connections", "gauge", "数据库连接数。")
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

	p.header("job_center_db_up", "gauge", "抓取指标时数据库是否可访问（1 表示可访问）。")
	p.value("job_center_db_up", "", boolNum(ok))
	if !ok {
		return
	}

	p.header("job_center_jobs", "gauge", "任务数，按应用和状态划分。enabled：已启用；disabled：已停用；missing：代码中已不存在。")
	for _, r := range jobRows {
		p.value("job_center_jobs", labels("app", r.App, "state", "enabled"), float64(r.Enabled))
		p.value("job_center_jobs", labels("app", r.App, "state", "disabled"), float64(r.Total-r.Enabled-r.Missing))
		p.value("job_center_jobs", labels("app", r.App, "state", "missing"), float64(r.Missing))
	}
	p.header("job_center_runs_active", "gauge", "尚未结束的执行数，按应用和状态划分。")
	var pending, failed int64
	overdue := map[string]int64{}
	for _, r := range runRows {
		p.value("job_center_runs_active", labels("app", r.App, "status", r.Status), float64(r.Total))
		if r.Status == model.RunQueued {
			overdue[r.App] = r.Overdue
		}
	}
	p.header("job_center_runs_overdue", "gauge", "创建超过一分钟仍未下发的执行数，按应用划分。该值持续不为 0 说明执行器处理能力不足。")
	each(overdue, same, func(app string, n int64) { p.value("job_center_runs_overdue", labels("app", app), float64(n)) })
	p.header("job_center_executors", "gauge", "执行器实例数，按应用划分。live：最近有心跳；offline：长时间未上报心跳。")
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
	p.header("job_center_alerts_pending", "gauge", "尚未发送的告警数。")
	p.value("job_center_alerts_pending", "", float64(pending))
	p.header("job_center_alerts_failed_last_day", "gauge", "最近 24 小时发送失败的告警数。")
	p.value("job_center_alerts_failed_last_day", "", float64(failed))
}

// bucketOf 返回指定键的直方图，不存在时创建。
func bucketOf(m map[string]*histogram, key string, buckets []float64) *histogram {
	h, ok := m[key]
	if !ok {
		h = newHistogram(buckets)
		m[key] = h
	}
	return h
}

// each 按 name 升序遍历映射，保证输出的指标有序。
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

// histogram 表示一个分布：各桶的累计次数，以及总和与总次数。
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

// printer 将指标写入缓冲区。
type printer struct{ b *strings.Builder }

// header 写出指标的开头两行：说明和类型。同一指标的全部取值必须连续，中间不得插入其它指标。
func (p *printer) header(name, typ, help string) {
	fmt.Fprintf(p.b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

func (p *printer) value(name, label string, v float64) {
	fmt.Fprintf(p.b, "%s%s %s\n", name, label, strconv.FormatFloat(v, 'g', -1, 64))
}

// histogram 写出一个直方图。
func (p *printer) histogram(name, key, val string, h *histogram) {
	base := labels(key, val)
	for i, le := range h.buckets {
		p.value(name+"_bucket", withLabel(base, "le", strconv.FormatFloat(le, 'g', -1, 64)), float64(h.counts[i]))
	}
	p.value(name+"_bucket", withLabel(base, "le", "+Inf"), float64(h.count))
	p.value(name+"_sum", base, h.sum)
	p.value(name+"_count", base, float64(h.count))
}

// labels 按给定顺序拼接一组标签。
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

// withLabel 在一组标签末尾追加一个标签。
func withLabel(base, key, val string) string {
	if base == "" {
		return labels(key, val)
	}
	return base[:len(base)-1] + `,` + key + `="` + escape(val) + `"}`
}

// escape 转义标签值中的反斜杠、换行和引号。
func escape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

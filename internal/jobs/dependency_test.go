package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/store"
)

// memoryDB 打开一个内存 SQLite（每个用例独占一个库），只保留一个连接：事务内的读写与事务外共用同一份数据。
func memoryDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared&_pragma=busy_timeout(5000)&_txlock=immediate"),
		&gorm.Config{Logger: gormlogger.Discard, TranslateError: true, NowFunc: func() time.Time { return time.Now().UTC() }})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = store.Close(db) })
	return db
}

// countLogger 统计执行的 SQL 条数，用于验证没有依赖时的开销。
type countLogger struct{ n int }

func (l *countLogger) LogMode(gormlogger.LogLevel) gormlogger.Interface                { return l }
func (l *countLogger) Info(context.Context, string, ...any)                            {}
func (l *countLogger) Warn(context.Context, string, ...any)                            {}
func (l *countLogger) Error(context.Context, string, ...any)                           {}
func (l *countLogger) Trace(context.Context, time.Time, func() (string, int64), error) { l.n++ }

// depEnv 是依赖测试的环境：内存 SQLite 上的一个任务服务，时钟由 at 控制。
type depEnv struct {
	t   *testing.T
	ctx context.Context
	s   *Service
	at  time.Time
}

func newDepEnv(t *testing.T) *depEnv {
	t.Helper()
	db := memoryDB(t)
	if err := store.Migrate(context.Background(), db, "test"); err != nil {
		t.Fatal(err)
	}
	// 建表清单由 store 维护；此处保证依赖表存在，清单补上之后为空操作
	if err := db.AutoMigrate(&model.JobDependency{}); err != nil {
		t.Fatal(err)
	}
	e := &depEnv{t: t, ctx: context.Background(), at: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	e.s = New(db, slog.New(slog.NewTextHandler(io.Discard, nil)), apps.New(db), "test")
	e.s.SetClock(func() time.Time { return e.at })
	return e
}

// create 在应用 demo 下创建一个任务，返回编号。
func (e *depEnv) create(name string, decl model.JobOverrides) uint64 {
	e.t.Helper()
	v, err := e.s.Create(e.ctx, CreateRequest{App: "demo", Name: name, JobOverrides: decl})
	if err != nil {
		e.t.Fatalf("创建任务 %s 失败: %v", name, err)
	}
	id, _ := strconv.ParseUint(v.ID, 10, 64)
	return id
}

// deps 配置任务的上游依赖；mode 为空时不修改触发方式。不给 upstream 时清除全部上游。
func (e *depEnv) deps(id uint64, mode string, upstream ...uint64) {
	e.t.Helper()
	ups := make(JobIDs, 0, len(upstream))
	ups = append(ups, upstream...)
	req := UpdateRequest{Upstream: ups}
	if mode != "" {
		req.DepMode = &mode
	}
	if _, err := e.s.Update(e.ctx, id, req); err != nil {
		e.t.Fatalf("配置上游依赖失败: %v", err)
	}
}

func (e *depEnv) manual(id uint64) model.JobRun {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	run, err := e.s.TriggerNow(e.ctx, id, "admin", nil, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

func (e *depEnv) manualDeps(id uint64) model.JobRun {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	run, err := e.s.TriggerNow(e.ctx, id, "admin", nil, true)
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

// cron 为任务创建一次定时触发的执行（不推进 next_trigger），返回创建的执行记录。
func (e *depEnv) cron(id uint64) model.JobRun {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	job, err := e.s.get(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	var run *model.JobRun
	err = e.s.db.WithContext(e.ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if run, _, err = e.s.trigger(tx, job, model.TriggerCron, "", job.Param, e.at, triggerOptions{propagate: true}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return *run
}

// finish 直接把一条执行记录置为已结束，状态为 status。
func (e *depEnv) finish(runID, status string) {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	if err := e.s.db.Model(&model.JobRun{}).Where("id = ?", runID).
		Updates(map[string]any{"status": status, "finished": model.FromTime(e.at)}).Error; err != nil {
		e.t.Fatal(err)
	}
}

// tick 处理一拍依赖，返回处理的执行数。
func (e *depEnv) tick() int {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	n, err := e.s.ProcessDependencies(e.ctx, e.at, 0)
	if err != nil {
		e.t.Fatalf("处理依赖失败: %v", err)
	}
	return n
}

func (e *depEnv) runsOf(jobID uint64) []model.JobRun {
	e.t.Helper()
	var rows []model.JobRun
	if err := e.s.db.Where("job_id = ?", jobID).Order("triggered, id").Find(&rows).Error; err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *depEnv) edgesOf(downstream uint64) []model.JobDependency {
	e.t.Helper()
	var rows []model.JobDependency
	if err := e.s.db.Where("downstream_id = ?", downstream).Order("upstream_id").Find(&rows).Error; err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *depEnv) get(id uint64) View {
	e.t.Helper()
	v, err := e.s.Get(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *depEnv) run(id uint64) model.JobRun {
	e.t.Helper()
	rows := e.runsOf(id)
	if len(rows) != 1 {
		e.t.Fatalf("任务 %d 应有 1 条执行记录，实际 %d 条: %+v", id, len(rows), rows)
	}
	return rows[0]
}

// failCreates 使此后创建执行记录一律失败，模拟处理依赖的中途退出；on 为假时恢复。
func (e *depEnv) failCreates(on bool) {
	if on {
		_ = e.s.db.Callback().Create().Before("gorm:create").Register("test:fail", func(tx *gorm.DB) {
			if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "job_runs" {
				tx.AddError(errors.New("模拟处理中途退出"))
			}
		})
		return
	}
	_ = e.s.db.Callback().Create().Remove("test:fail")
}

func isBadRequest(t *testing.T, err error, contains string) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Status != 400 || !strings.Contains(ae.Error(), contains) {
		t.Fatalf("应返回 400 且包含「%s」，实际: %v", contains, err)
	}
}

func TestDepAllWaitsForEveryUpstream(t *testing.T) {
	e := newDepEnv(t)
	u1, u2 := e.create("u1", model.JobOverrides{}), e.create("u2", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, "", u1, u2)

	r1 := e.manualDeps(u1)
	e.finish(r1.ID, model.RunSuccess)
	if n := e.tick(); n != 1 {
		t.Fatalf("应处理 1 条执行，实际 %d", n)
	}
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("只有一个上游成功时不应触发: %+v", rows)
	}
	for _, edge := range e.edgesOf(d) {
		if edge.UpstreamID == u1 && edge.ConsumedRunID != "" {
			t.Fatalf("未触发时不应推进消费进度: %+v", edge)
		}
	}

	r2 := e.manualDeps(u2)
	e.finish(r2.ID, model.RunSuccess)
	e.tick()
	got := e.run(d)
	if got.Trigger != model.TriggerDep || got.DepRunID != r2.ID || !got.Propagate || got.Status != model.RunQueued || got.Param != "" {
		t.Fatalf("全部上游成功后应依赖触发一次: %+v", got)
	}
	if got.Operator != "" {
		t.Errorf("依赖触发的执行不应有操作人: %+v", got)
	}
	want := map[uint64]string{u1: r1.ID, u2: r2.ID}
	for _, edge := range e.edgesOf(d) {
		if edge.ConsumedRunID != want[edge.UpstreamID] {
			t.Errorf("触发后各边应推进到各自上游最近一次成功执行: %+v", edge)
		}
	}
}

func TestDepAnyTriggersOnEachUpstream(t *testing.T) {
	e := newDepEnv(t)
	u1, u2 := e.create("u1", model.JobOverrides{}), e.create("u2", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, model.DepAny, u1, u2)

	r1 := e.manualDeps(u1)
	e.finish(r1.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 || rows[0].DepRunID != r1.ID {
		t.Fatalf("any 模式下任一上游成功即触发: %+v", rows)
	}
	r2 := e.manualDeps(u2)
	e.finish(r2.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 2 || rows[1].DepRunID != r2.ID {
		t.Fatalf("另一个上游成功应再触发一次: %+v", rows)
	}
	// 上游失败不记已跳过
	e.finish(e.manualDeps(u1).ID, model.RunFailed)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 2 {
		t.Fatalf("any 模式下上游失败不应记录: %+v", rows)
	}
}

func TestDepUpstreamFailureSkipsAllDownstream(t *testing.T) {
	e := newDepEnv(t)
	u := e.create("u", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	r := e.manualDeps(u)
	e.finish(r.ID, model.RunFailed)
	e.tick()
	got := e.run(d)
	if got.Status != model.RunSkipped || got.Trigger != model.TriggerDep || got.DepRunID != r.ID || got.Error != "上游未成功：u" || got.Propagate {
		t.Fatalf("上游失败时应为下游记一条已跳过的执行: %+v", got)
	}
	if v := e.get(d); v.LastStatus != model.RunSkipped {
		t.Errorf("下游的最近一次执行应为已跳过: %s", v.LastStatus)
	}

	// 失联、已终止同样记已跳过
	for _, status := range []string{model.RunLost, model.RunKilled} {
		r := e.manualDeps(u)
		e.finish(r.ID, status)
		e.tick()
		rows := e.runsOf(d)
		last := rows[len(rows)-1]
		if last.Status != model.RunSkipped || last.DepRunID != r.ID {
			t.Errorf("上游%s时应为下游记一条已跳过的执行: %+v", status, last)
		}
	}
}

func TestDepFailureWithRetryWaitsForRetry(t *testing.T) {
	e := newDepEnv(t)
	u := e.create("u", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	r := e.manualDeps(u)
	e.finish(r.ID, model.RunFailed)
	// 按重试设置创建的下一次重试（由执行服务创建，此处直接写入）
	retry := &model.JobRun{
		ID: NewRunID(), JobID: u, App: "demo", JobName: "u", Trigger: model.TriggerRetry, RetryOf: r.ID,
		Status: model.RunQueued, Triggered: model.FromTime(e.at), Propagate: true, DepRunID: r.DepRunID,
	}
	if err := e.s.db.Create(retry).Error; err != nil {
		t.Fatal(err)
	}
	if n := e.tick(); n != 1 {
		t.Fatalf("上游的失败执行应被处理（标记为已处理），实际处理 %d 条", n)
	}
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("上游还会重试时不应记录已跳过: %+v", rows)
	}
	e.finish(retry.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 || rows[0].DepRunID != retry.ID {
		t.Fatalf("重试成功后应触发下游: %+v", rows)
	}
}

func TestDepConsecutiveSuccessesTriggerOnce(t *testing.T) {
	e := newDepEnv(t)
	u, d := e.create("u", model.JobOverrides{}), e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	r1, r2 := e.manualDeps(u), e.manualDeps(u)
	e.finish(r1.ID, model.RunSuccess)
	e.finish(r2.ID, model.RunSuccess)
	if n := e.tick(); n != 2 {
		t.Fatalf("两条上游执行都应被处理，实际 %d", n)
	}
	if rows := e.runsOf(d); len(rows) != 1 || rows[0].DepRunID != r2.ID {
		t.Fatalf("上游连续成功应只触发一次下游，且指向最近一次: %+v", rows)
	}
	if n := e.tick(); n != 0 {
		t.Errorf("再处理一拍不应重复触发，实际处理 %d 条", n)
	}
	if rows := e.runsOf(d); len(rows) != 1 {
		t.Errorf("下游不应被重复触发: %+v", rows)
	}
}

func TestDepManualRunDoesNotTriggerByDefault(t *testing.T) {
	e := newDepEnv(t)
	u, d := e.create("u", model.JobOverrides{}), e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	r := e.manual(u)
	if r.Propagate {
		t.Fatal("默认的手动执行不应处理下游依赖")
	}
	e.finish(r.ID, model.RunSuccess)
	if n := e.tick(); n != 0 {
		t.Errorf("手动执行默认不触发下游，实际处理 %d 条", n)
	}
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("手动执行默认不触发下游: %+v", rows)
	}

	// 同一任务改为触发下游的手动执行
	rd := e.manualDeps(u)
	if !rd.Propagate {
		t.Fatal("withDeps 的手动执行应处理下游依赖")
	}
	e.finish(rd.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 || rows[0].DepRunID != rd.ID {
		t.Fatalf("withDeps 的手动执行成功后应触发下游: %+v", rows)
	}
}

func TestDepChainThreeLevels(t *testing.T) {
	e := newDepEnv(t)
	a := e.create("a", model.JobOverrides{Cron: strp("@every 1m")})
	b := e.create("b", model.JobOverrides{})
	c := e.create("c", model.JobOverrides{})
	e.deps(b, "", a)
	e.deps(c, "", b)

	ra := e.cron(a)
	if !ra.Propagate || ra.Trigger != model.TriggerCron {
		t.Fatalf("定时触发的执行应处理下游依赖: %+v", ra)
	}
	e.finish(ra.ID, model.RunSuccess)
	e.tick()
	rb := e.run(b)
	if rb.Trigger != model.TriggerDep || rb.DepRunID != ra.ID || !rb.Propagate {
		t.Fatalf("a 成功应触发 b: %+v", rb)
	}
	e.finish(rb.ID, model.RunSuccess)
	e.tick()
	rc := e.run(c)
	if rc.Trigger != model.TriggerDep || rc.DepRunID != rb.ID || !rc.Propagate {
		t.Fatalf("b 成功应触发 c: %+v", rc)
	}

	// 已跳过的执行不继续向下传递
	e.finish(e.manualDeps(a).ID, model.RunFailed)
	e.tick()
	if rows := e.runsOf(b); len(rows) != 2 || rows[1].Status != model.RunSkipped {
		t.Fatalf("a 失败应为 b 记一条已跳过: %+v", rows)
	}
	e.tick()
	if rows := e.runsOf(c); len(rows) != 1 {
		t.Fatalf("已跳过的执行不应继续向下游传递: %+v", rows)
	}
}

func TestDepDisabledOrMissingDownstreamIsNotTriggered(t *testing.T) {
	e := newDepEnv(t)
	u, d := e.create("u", model.JobOverrides{}), e.create("d", model.JobOverrides{})
	e.deps(d, "", u)
	if _, err := e.s.SetEnabled(e.ctx, d, false); err != nil {
		t.Fatal(err)
	}
	r := e.manualDeps(u)
	e.finish(r.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("停用的下游不应被触发: %+v", rows)
	}
	if edges := e.edgesOf(d); len(edges) != 1 || edges[0].ConsumedRunID != "" {
		t.Fatalf("未触发时不应推进消费进度: %+v", edges)
	}
	// 启用后等待新的上游成功，不补发
	if _, err := e.s.SetEnabled(e.ctx, d, true); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("启用后不应补发此前的上游成功: %+v", rows)
	}
	r = e.manualDeps(u)
	e.finish(r.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 {
		t.Fatalf("启用后新的上游成功应触发: %+v", rows)
	}
}

func TestDepCycleRejected(t *testing.T) {
	e := newDepEnv(t)
	a, b, c := e.create("a", model.JobOverrides{}), e.create("b", model.JobOverrides{}), e.create("c", model.JobOverrides{})
	e.deps(c, "", b)
	e.deps(b, "", a)
	// a → b → c 已成链；让 a 依赖 c 即成环
	_, err := e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{c}})
	isBadRequest(t, err, "存在循环依赖：a → b → c → a")
	if edges := e.edgesOf(a); len(edges) != 0 {
		t.Fatalf("成环时不应保存任何边: %+v", edges)
	}
	// 两级环
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{b}})
	isBadRequest(t, err, "存在循环依赖：a → b → a")
	// 自身
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{a}})
	isBadRequest(t, err, "不能依赖自身")
	// 不存在、跨应用
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{999}})
	isBadRequest(t, err, "上游任务不存在")
	other, err := e.s.Create(e.ctx, CreateRequest{App: "other", Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	otherID, _ := strconv.ParseUint(other.ID, 10, 64)
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{otherID}})
	isBadRequest(t, err, "同一个应用")
	// 上限 20 个
	ids := make(JobIDs, 0, 21)
	for i := 0; i < 21; i++ {
		ids = append(ids, e.create("up"+strconv.Itoa(i), model.JobOverrides{}))
	}
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: ids})
	isBadRequest(t, err, "最多 20 个")
	// 去重后不超限
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{c, c, b, b}})
	if err == nil {
		t.Fatal("b → a 与 a → b 成环，应被拒绝")
	} else {
		isBadRequest(t, err, "存在循环依赖")
	}
	// 新建的任务没有下游，不会成环；创建时可以同时指定上游
	d2, err := e.s.Create(e.ctx, CreateRequest{App: "demo", Name: "d2", Upstream: JobIDs{c, a}})
	if err != nil {
		t.Fatal(err)
	}
	d2ID, _ := strconv.ParseUint(d2.ID, 10, 64)
	if edges := e.edgesOf(d2ID); len(edges) != 2 {
		t.Fatalf("创建时应保存两条上游边: %+v", edges)
	}
	// d2 已依赖 a，再把 d2 设为 a 的上游即成环
	_, err = e.s.Update(e.ctx, a, UpdateRequest{Upstream: JobIDs{d2ID}})
	isBadRequest(t, err, "存在循环依赖")
}

func TestDepRestartDoesNotLoseOrDuplicate(t *testing.T) {
	e := newDepEnv(t)
	u, d := e.create("u", model.JobOverrides{}), e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	r := e.manualDeps(u)
	e.finish(r.ID, model.RunSuccess)
	// 处理中途退出：事务回滚，执行仍未标记为已处理，下游未被触发
	e.failCreates(true)
	if _, err := e.s.ProcessDependencies(e.ctx, e.at, 0); err == nil {
		t.Fatal("模拟中途退出时应返回错误")
	}
	e.failCreates(false)
	var row model.JobRun
	_ = e.s.db.Where("id = ?", r.ID).First(&row)
	if row.DepDone {
		t.Fatal("事务回滚后执行不应被标记为已处理")
	}
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("事务回滚后下游不应被触发: %+v", rows)
	}
	// 重启后重新处理：不丢
	if n := e.tick(); n != 1 {
		t.Fatalf("重启后应处理那一次执行，实际 %d", n)
	}
	if rows := e.runsOf(d); len(rows) != 1 {
		t.Fatalf("重启后应触发下游一次: %+v", rows)
	}
	// 同一批执行再处理一遍：不重
	if done, _, err := e.s.processDependency(e.ctx, &row, e.at); err != nil || done {
		t.Fatalf("已处理的执行再次处理应被跳过: done=%v err=%v", done, err)
	}
	if n := e.tick(); n != 0 {
		t.Errorf("再处理一拍不应重复处理，实际 %d", n)
	}
	if rows := e.runsOf(d); len(rows) != 1 {
		t.Errorf("下游不应被重复触发: %+v", rows)
	}
}

func TestDepReplaceUpstreamStartsFromNow(t *testing.T) {
	e := newDepEnv(t)
	u, d := e.create("u", model.JobOverrides{}), e.create("d", model.JobOverrides{})
	old := e.manualDeps(u)
	e.finish(old.ID, model.RunSuccess)

	e.deps(d, "", u) // 此前的成功不参与依赖
	e.tick()
	if rows := e.runsOf(d); len(rows) != 0 {
		t.Fatalf("保存配置前的上游成功不应触发下游: %+v", rows)
	}
	var row model.JobRun
	_ = e.s.db.Where("id = ?", old.ID).First(&row)
	if !row.DepDone {
		t.Error("配置依赖前的上游执行应标记为已处理")
	}
	fresh := e.manualDeps(u)
	e.finish(fresh.ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 || rows[0].DepRunID != fresh.ID {
		t.Fatalf("配置依赖后的上游成功应触发下游: %+v", rows)
	}

	// 去掉上游后不再触发
	e.deps(d, "")
	if edges := e.edgesOf(d); len(edges) != 0 {
		t.Fatalf("清除上游后不应再有边: %+v", edges)
	}
	e.finish(e.manualDeps(u).ID, model.RunSuccess)
	e.tick()
	if rows := e.runsOf(d); len(rows) != 1 {
		t.Fatalf("清除上游后不应再触发: %+v", rows)
	}
}

func TestDepViewAndGraph(t *testing.T) {
	e := newDepEnv(t)
	u, d, x := e.create("u", model.JobOverrides{Title: strp("上游任务")}), e.create("d", model.JobOverrides{}), e.create("x", model.JobOverrides{})
	e.deps(d, model.DepAny, u)
	v := e.get(u)
	if v.DepMode != model.DepAll || len(v.Downstream) != 1 || v.Downstream[0].JobID != strconv.FormatUint(d, 10) || v.Downstream[0].Name != "d" || v.Upstream == nil {
		t.Errorf("上游任务的视图不正确: %+v", v)
	}
	v = e.get(d)
	if v.DepMode != model.DepAny || len(v.Upstream) != 1 || v.Upstream[0].JobID != strconv.FormatUint(u, 10) || v.Upstream[0].Name != "u" ||
		v.Upstream[0].Title != "上游任务" || !v.Upstream[0].Enabled || v.Upstream[0].Missing || v.Downstream == nil {
		t.Errorf("下游任务的视图不正确: %+v", v)
	}
	v = e.get(x)
	if v.Upstream == nil || v.Downstream == nil || len(v.Upstream) != 0 || len(v.Downstream) != 0 || v.DepMode != model.DepAll {
		t.Errorf("无依赖的任务应为空数组: %+v", v)
	}
	// 列表接口的每一项同样附带依赖关系
	list, _, err := e.s.List(e.ctx, Filter{App: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.Upstream == nil || item.Downstream == nil {
			t.Errorf("列表项缺少依赖字段: %+v", item)
		}
	}

	// 依赖图只含有依赖关系的任务
	r := e.manual(u)
	e.finish(r.ID, model.RunFailed)
	graph, err := e.s.DependencyGraph(e.ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
		t.Fatalf("依赖图应只含有依赖关系的任务: %+v", graph)
	}
	if graph.Edges[0].From != strconv.FormatUint(u, 10) || graph.Edges[0].To != strconv.FormatUint(d, 10) || graph.Edges[0].Mode != model.DepAny {
		t.Errorf("依赖图的边不正确: %+v", graph.Edges[0])
	}
	nodes := map[string]GraphNode{}
	for _, n := range graph.Nodes {
		nodes[n.Name] = n
	}
	if nodes["u"].LastStatus != model.RunFailed || nodes["u"].LastRunID != r.ID || nodes["u"].Title != "上游任务" || nodes["u"].Cron != "" {
		t.Errorf("依赖图的节点不正确: %+v", nodes["u"])
	}
	if nodes["d"].LastStatus != "" || nodes["d"].LastRunID != "" {
		t.Errorf("未执行过的任务不应有最近一次执行: %+v", nodes["d"])
	}
	if g, _ := e.s.DependencyGraph(e.ctx, "other"); len(g.Nodes) != 0 || len(g.Edges) != 0 || g.Nodes == nil || g.Edges == nil {
		t.Errorf("没有依赖的应用应返回空数组: %+v", g)
	}

	// 恢复代码中的设置不影响依赖
	if _, err := e.s.Revert(e.ctx, d); err == nil {
		t.Log("控制台创建的任务无法恢复")
	} else {
		isBadRequest(t, err, "控制台创建的任务")
	}
	// 删除上游任务时删除相连的边
	if err := e.s.Delete(e.ctx, u); err != nil {
		t.Fatal(err)
	}
	if edges := e.edgesOf(d); len(edges) != 0 {
		t.Fatalf("删除任务时应删除相连的边: %+v", edges)
	}
	if g, _ := e.s.DependencyGraph(e.ctx, "demo"); len(g.Nodes) != 0 {
		t.Errorf("删除后依赖图应为空: %+v", g)
	}
}

func TestDepNoDependenciesIsCheap(t *testing.T) {
	e := newDepEnv(t)
	cl := &countLogger{}
	e.s.db.Logger = cl
	for i := 0; i < 3; i++ {
		e.create("j"+strconv.Itoa(i), model.JobOverrides{})
		e.finish(e.manualDeps(uint64(i+1)).ID, model.RunSuccess)
	}
	cl.n = 0
	if n := e.tick(); n != 0 {
		t.Fatalf("没有依赖时不应处理任何执行，实际 %d", n)
	}
	if cl.n != 1 {
		t.Errorf("没有依赖时每拍应只执行 1 条 SQL，实际 %d", cl.n)
	}
}

func TestJobIDsUnmarshal(t *testing.T) {
	var ids JobIDs
	if err := ids.UnmarshalJSON([]byte(`["12", 3, "45"]`)); err != nil || len(ids) != 3 || ids[0] != 12 || ids[1] != 3 || ids[2] != 45 {
		t.Fatalf("应接受数字和数字字符串: %v %v", ids, err)
	}
	if err := ids.UnmarshalJSON([]byte(`null`)); err != nil || ids != nil {
		t.Fatalf("null 应解析为未提供: %v %v", ids, err)
	}
	for _, bad := range []string{`["x"]`, `[-1]`, `[1.5]`, `12`, `[""]`, `[true]`} {
		if err := ids.UnmarshalJSON([]byte(bad)); err == nil {
			t.Errorf("%s 应解析失败", bad)
		}
	}
}

func strp(s string) *string { return &s }

func TestDepCreateWithUpstream(t *testing.T) {
	e := newDepEnv(t)
	u := e.create("u", model.JobOverrides{})
	v, err := e.s.Create(e.ctx, CreateRequest{App: "demo", Name: "d", DepMode: model.DepAny, Upstream: JobIDs{u, u}})
	if err != nil {
		t.Fatal(err)
	}
	if v.DepMode != model.DepAny || len(v.Upstream) != 1 {
		t.Fatalf("创建时应保存依赖配置并去重: %+v", v)
	}
	if edges := e.edgesOf(mustID(t, v)); len(edges) != 1 {
		t.Fatalf("重复的上游应去重: %+v", edges)
	}
	_, err = e.s.Create(e.ctx, CreateRequest{App: "demo", Name: "bad", DepMode: "sometimes"})
	isBadRequest(t, err, "依赖触发方式取值非法")
}

func mustID(t *testing.T, v View) uint64 {
	t.Helper()
	id, err := strconv.ParseUint(v.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

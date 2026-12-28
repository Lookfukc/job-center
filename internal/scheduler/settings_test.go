package scheduler

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
)

// nextTrigger 是任务下一次定时触发的时刻。
func (e *env) nextTrigger(name string) time.Time {
	e.t.Helper()
	list, _, err := e.jobs.List(e.ctx, jobs.Filter{App: "demo", Keyword: name})
	if err != nil || len(list) != 1 {
		e.t.Fatalf("找不到任务 %s: %v (%d 个)", name, err, len(list))
	}
	return list[0].NextTrigger.Time
}

func utc(t *testing.T, y int, mo time.Month, d, h int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, 0, 0, 0, time.UTC)
}

// jobSpec 是代码里声明的一个任务：名字加定时表达式。
func jobSpec(name, cron string) model.JobSpec {
	return model.JobSpec{Name: name, JobDecl: model.JobDecl{Cron: cron}}
}

// 时间的时区写在执行器配置里、随心跳报上来：时间表按它算；改了之后再报心跳，没到点的任务重新算。
func TestTimezoneFromHeartbeat(t *testing.T) {
	e := newEnv(t, true)
	spec := jobSpec("report", "0 9 * * *") // 每天 9 点

	// 没写时区按 UTC 算。时钟在 2026-12-01 08:00 UTC，下一次是当天 9 点
	e.heartbeat(spec)
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 1, 9)) {
		t.Fatalf("没写时区应按 UTC 算: %v", got)
	}

	// 北京时间：9 点是 1 点 UTC，已经过了，下一次是第二天的 1 点
	e.setting = apps.Settings{AutoCreate: true, Timezone: "Asia/Shanghai"}
	e.heartbeat(spec)
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 2, 1)) {
		t.Fatalf("时区应按心跳里报的算: %v", got)
	}

	// 表达式自己写了时区的，按表达式里的算
	e.setting = apps.Settings{AutoCreate: true}
	e.heartbeat(jobSpec("report", "CRON_TZ=America/New_York 0 9 * * *"))
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 1, 14)) {
		t.Fatalf("表达式里的 CRON_TZ 应优先: %v", got)
	}

	// 不合法的时区，心跳被拒
	e.setting = apps.Settings{AutoCreate: true, Timezone: "Mars/Olympus"}
	if err := e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{
		Settings: e.settings(), App: "demo", Address: e.exec.addr, Name: "demo-1", Jobs: []model.JobSpec{spec},
	}); err == nil {
		t.Fatal("不合法的时区应让心跳失败")
	}
}

// 执行记录按各个应用自己的保留天数清理：没写的 30 天，写了 -1 的永久保留。
func TestSweepPerApp(t *testing.T) {
	e := newEnv(t, true)
	e.setting = apps.Settings{AutoCreate: true, RetentionDays: 7}
	e.heartbeat(jobSpec("a", "0 3 * * *"))
	// 另一个应用永久保留
	beats := []jobs.HeartbeatRequest{
		{Settings: &apps.Settings{RetentionDays: apps.KeepForever}, App: "forever", Address: "10.0.0.9:9700", Jobs: []model.JobSpec{{Name: "b"}}},
		{App: "default", Address: "10.0.0.10:9700", Jobs: []model.JobSpec{{Name: "c"}}}, // 没报设置：默认 30 天
	}
	for i := range beats {
		if err := e.jobs.Heartbeat(e.ctx, beats[i]); err != nil {
			t.Fatal(err)
		}
	}

	now := e.clock.Now()
	rows := []model.JobRun{
		{ID: "demo-old", App: "demo", JobName: "a", Status: model.RunSuccess, Triggered: model.FromTime(now.Add(-10 * 24 * time.Hour)), Finished: model.FromTime(now.Add(-10 * 24 * time.Hour))},
		{ID: "demo-new", App: "demo", JobName: "a", Status: model.RunSuccess, Triggered: model.FromTime(now.Add(-2 * 24 * time.Hour)), Finished: model.FromTime(now.Add(-2 * 24 * time.Hour))},
		{ID: "forever-old", App: "forever", JobName: "b", Status: model.RunSuccess, Triggered: model.FromTime(now.Add(-400 * 24 * time.Hour)), Finished: model.FromTime(now.Add(-400 * 24 * time.Hour))},
		{ID: "default-old", App: "default", JobName: "c", Status: model.RunSuccess, Triggered: model.FromTime(now.Add(-31 * 24 * time.Hour)), Finished: model.FromTime(now.Add(-31 * 24 * time.Hour))},
		{ID: "default-edge", App: "default", JobName: "c", Status: model.RunSuccess, Triggered: model.FromTime(now.Add(-29 * 24 * time.Hour)), Finished: model.FromTime(now.Add(-29 * 24 * time.Hour))},
		{ID: "demo-running", App: "demo", JobName: "a", Status: model.RunRunning, Triggered: model.FromTime(now.Add(-10 * 24 * time.Hour))}, // 还没结束的不清
	}
	for i := range rows {
		if err := e.db.Create(&rows[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	e.sched.sweep(e.ctx, now)

	var left []string
	if err := e.db.Model(&model.JobRun{}).Order("id").Pluck("id", &left).Error; err != nil {
		t.Fatal(err)
	}
	want := []string{"default-edge", "demo-new", "demo-running", "forever-old"}
	if len(left) != len(want) {
		t.Fatalf("清完剩下的执行记录 = %v, want %v", left, want)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Fatalf("清完剩下的执行记录 = %v, want %v", left, want)
		}
	}
	// 它们的日志也跟着删了
	var logs int64
	_ = e.db.Model(&model.RunLog{}).Where("run_id IN ?", []string{"demo-old", "default-old"}).Count(&logs).Error
	if logs != 0 {
		t.Errorf("删掉的执行记录的日志应一起删掉: %d", logs)
	}

	// 在线的心跳没断的实例还在
	var instances int64
	_ = e.db.Model(&model.Instance{}).Count(&instances).Error
	if instances != 3 {
		t.Errorf("在线的实例不应被清掉: %d", instances)
	}
}

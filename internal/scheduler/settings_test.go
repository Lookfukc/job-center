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
		e.t.Fatalf("未找到任务 %s：%v（共 %d 个）", name, err, len(list))
	}
	return list[0].NextTrigger.Time
}

func utc(t *testing.T, y int, mo time.Month, d, h int) time.Time {
	t.Helper()
	return time.Date(y, mo, d, h, 0, 0, 0, time.UTC)
}

// jobSpec 构造代码中声明的一个任务：名称加定时表达式。
func jobSpec(name, cron string) model.JobSpec {
	return model.JobSpec{Name: name, JobDecl: model.JobDecl{Cron: cron}}
}

// 时区在执行器配置中设置，随心跳上报：定时触发按该时区计算；修改后再次上报心跳时，尚未触发的任务重新计算。
func TestTimezoneFromHeartbeat(t *testing.T) {
	e := newEnv(t, true)
	spec := jobSpec("report", "0 9 * * *") // 每天 9 点

	// 未设置时区时按 UTC 计算。时钟为 2026-12-01 08:00 UTC，下一次为当天 9 点。
	e.heartbeat(spec)
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 1, 9)) {
		t.Fatalf("未设置时区时应按 UTC 计算: %v", got)
	}

	// 北京时间：9 点对应 1 点 UTC，已过，下一次为次日 1 点
	e.setting = apps.Settings{AutoCreate: true, Timezone: "Asia/Shanghai"}
	e.heartbeat(spec)
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 2, 1)) {
		t.Fatalf("时区应按心跳中上报的值计算: %v", got)
	}

	// 表达式自带时区的，按表达式中的时区计算
	e.setting = apps.Settings{AutoCreate: true}
	e.heartbeat(jobSpec("report", "CRON_TZ=America/New_York 0 9 * * *"))
	if got := e.nextTrigger("report"); !got.Equal(utc(t, 2026, 12, 1, 14)) {
		t.Fatalf("表达式中的 CRON_TZ 应优先: %v", got)
	}

	// 时区无效时，心跳被拒绝
	e.setting = apps.Settings{AutoCreate: true, Timezone: "Mars/Olympus"}
	if err := e.jobs.Heartbeat(e.ctx, jobs.HeartbeatRequest{
		Settings: e.settings(), App: "demo", Address: e.exec.addr, Name: "demo-1", Jobs: []model.JobSpec{spec},
	}); err == nil {
		t.Fatal("时区无效时心跳应失败")
	}
}

// 执行记录按各应用的执行记录保留天数清理：未设置的为 30 天，设置为 -1 的永久保留。
func TestSweepPerApp(t *testing.T) {
	e := newEnv(t, true)
	e.setting = apps.Settings{AutoCreate: true, RetentionDays: 7}
	e.heartbeat(jobSpec("a", "0 3 * * *"))
	// 另一个应用永久保留
	beats := []jobs.HeartbeatRequest{
		{Settings: &apps.Settings{RetentionDays: apps.KeepForever}, App: "forever", Address: "10.0.0.9:9700", Jobs: []model.JobSpec{{Name: "b"}}},
		{App: "default", Address: "10.0.0.10:9700", Jobs: []model.JobSpec{{Name: "c"}}}, // 未上报设置：默认 30 天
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
		{ID: "demo-running", App: "demo", JobName: "a", Status: model.RunRunning, Triggered: model.FromTime(now.Add(-10 * 24 * time.Hour))}, // 未结束的执行记录不清理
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
		t.Fatalf("清理后剩余的执行记录 = %v, want %v", left, want)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Fatalf("清理后剩余的执行记录 = %v, want %v", left, want)
		}
	}
	// 对应的日志一并删除
	var logs int64
	_ = e.db.Model(&model.RunLog{}).Where("run_id IN ?", []string{"demo-old", "default-old"}).Count(&logs).Error
	if logs != 0 {
		t.Errorf("已删除执行记录的日志应一并删除: %d", logs)
	}

	// 心跳未中断的在线实例保留
	var instances int64
	_ = e.db.Model(&model.Instance{}).Count(&instances).Error
	if instances != 3 {
		t.Errorf("在线实例不应被清理: %d", instances)
	}
}

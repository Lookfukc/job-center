package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
)

// queuedRun 是一条排队中的执行记录，在 base 的基础上改几个字段。
func queuedRun(id string, job model.Job, triggered model.Time, mods ...func(*model.JobRun)) model.JobRun {
	run := model.JobRun{
		ID: id, JobID: job.ID, App: "demo", JobName: job.Name, Trigger: model.TriggerManual,
		Status: model.RunQueued, Triggered: triggered,
	}
	for _, mod := range mods {
		mod(&run)
	}
	return run
}

// 排队过久要跳过的只有「排队」策略下还没下发的执行：「合并」的、分片的、刚排进来的、已经在执行的和其它任务名下的都不算。
func TestStaleQueued(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if err := s.Heartbeat(ctx, HeartbeatRequest{
		Settings: &apps.Settings{AutoCreate: true}, App: "demo", Address: "127.0.0.1:9700", Name: "demo-1",
		Jobs: []model.JobSpec{
			{Name: "serial", JobDecl: model.JobDecl{Cron: "@every 1m"}},
			{Name: "merge", JobDecl: model.JobDecl{Cron: "@every 1m", BlockStrategy: model.BlockMerge}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var serial, merge model.Job
	if err := s.db.Where("app = ? AND name = ?", "demo", "serial").First(&serial).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Where("app = ? AND name = ?", "demo", "merge").First(&merge).Error; err != nil {
		t.Fatal(err)
	}
	now := s.now()
	running := func(r *model.JobRun) { r.Status = model.RunRunning }
	shard := func(r *model.JobRun) { r.ShardIndex, r.ShardTotal = 1, 3 }
	rows := []model.JobRun{
		queuedRun("stale-serial", serial, model.FromTime(now.Add(-11*time.Minute))),
		queuedRun("stale-serial-2", serial, model.FromTime(now.Add(-30*time.Minute))), // 更早的一条排在前面
		queuedRun("fresh-serial", serial, model.FromTime(now.Add(-9*time.Minute))),
		queuedRun("running-serial", serial, model.FromTime(now.Add(-11*time.Minute)), running),
		queuedRun("stale-merge", merge, model.FromTime(now.Add(-11*time.Minute))),
		queuedRun("stale-shard", serial, model.FromTime(now.Add(-11*time.Minute)), shard),
	}
	if err := s.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	got, err := s.StaleQueued(ctx, now, 100)
	if err != nil || len(got) != 2 || got[0] != "stale-serial-2" || got[1] != "stale-serial" {
		t.Fatalf("应只挑出「排队」任务下排队超过 10 分钟的两条，早的在前: %v, %v", got, err)
	}
	if got, err = s.StaleQueued(ctx, now, 1); err != nil || len(got) != 1 || got[0] != "stale-serial-2" {
		t.Fatalf("应受 limit 限制: %v, %v", got, err)
	}
}

// 同一次到点只建一条执行记录。两个中心都是主实例时，后到的那个读到的是先到的推进之后的任务，
// 它拿着列表里记下的旧时刻再来触发，不应再建一条。
func TestTriggerCronOncePerOccurrence(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if err := s.Heartbeat(ctx, HeartbeatRequest{
		Settings: &apps.Settings{AutoCreate: true}, App: "demo", Address: "127.0.0.1:9700", Name: "demo-1",
		Jobs: []model.JobSpec{{Name: "tick", JobDecl: model.JobDecl{Cron: "@every 1m"}}},
	}); err != nil {
		t.Fatal(err)
	}
	var job model.Job
	if err := s.db.Where("app = ? AND name = ?", "demo", "tick").First(&job).Error; err != nil {
		t.Fatal(err)
	}
	due := job.NextTrigger.Time // 调度循环从列表里读到的到点时刻

	first, err := s.TriggerCron(ctx, job.ID, due)
	if err != nil || first == nil {
		t.Fatalf("第一次应创建执行记录: %+v, %v", first, err)
	}
	second, err := s.TriggerCron(ctx, job.ID, due)
	if err != nil || second != nil {
		t.Fatalf("同一次到点不应再建一条: %+v, %v", second, err)
	}
	if n := countRuns(s, job.ID); n != 1 {
		t.Fatalf("应只有一条执行记录，现有 %d 条", n)
	}

	// 下一次到点照常建
	if err := s.db.First(&job, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	if third, err := s.TriggerCron(ctx, job.ID, job.NextTrigger.Time); err != nil || third == nil {
		t.Fatalf("下一次到点应照常创建: %+v, %v", third, err)
	}
}

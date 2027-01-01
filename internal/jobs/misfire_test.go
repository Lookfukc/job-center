package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
)

// 迟到太久的到点不补跑：停机期间错过的触发只把下一次触发时刻推到当前之后，不创建执行记录；迟到不久的照常执行。
func TestCronSkipsWhenTooLate(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	err := s.Heartbeat(ctx, HeartbeatRequest{
		Settings: &apps.Settings{AutoCreate: true}, App: "demo", Address: "127.0.0.1:9700", Name: "demo-1",
		Jobs: []model.JobSpec{{Name: "tick", JobDecl: model.JobDecl{Cron: "@every 1m"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var job model.Job
	if err := s.db.Where("app = ? AND name = ?", "demo", "tick").First(&job).Error; err != nil {
		t.Fatal(err)
	}
	scheduled := job.NextTrigger.Time

	// 停了 6 个小时：原定 08:01 的那一次到 14:01:20 才被处理
	at := scheduled.Add(6*time.Hour + 20*time.Second)
	s.SetClock(func() time.Time { return at })
	run, err := s.cronOnce(ctx, &job, scheduled)
	if err != nil || run != nil {
		t.Fatalf("迟到太久不应补跑: %v, %v", run, err)
	}
	var fresh model.Job
	if err := s.db.First(&fresh, job.ID).Error; err != nil {
		t.Fatal(err)
	}
	for want := scheduled; ; want = want.Add(time.Minute) {
		if want.After(at) {
			if !fresh.NextTrigger.Time.Equal(want) {
				t.Fatalf("下一次触发时刻应为恢复后的第一次: 得到 %v，应为 %v", fresh.NextTrigger.Time, want)
			}
			break
		}
	}
	if n := countRuns(s, job.ID); n != 0 {
		t.Fatalf("不应创建执行记录，现有 %d 条", n)
	}
	if !fresh.LastTrigger.IsZero() {
		t.Fatalf("没有执行就不应改动最近触发时刻，现为 %v", fresh.LastTrigger)
	}

	// 迟到 2 分钟（中心短暂重启）：照常执行
	scheduled = fresh.NextTrigger.Time
	at = scheduled.Add(2 * time.Minute)
	s.SetClock(func() time.Time { return at })
	run, err = s.cronOnce(ctx, &fresh, scheduled)
	if err != nil || run == nil {
		t.Fatalf("迟到不久应照常执行: %v, %v", run, err)
	}
	if run.Trigger != model.TriggerCron || countRuns(s, job.ID) != 1 {
		t.Fatalf("应创建一条定时执行记录: %+v，共 %d 条", run, countRuns(s, job.ID))
	}
}

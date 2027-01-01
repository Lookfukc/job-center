package runs

import (
	"context"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// SkipQueued 只跳过还在排队的执行，写明原因和结束时刻，并通知「执行结束」；已经在执行或已经结束的不动。
func TestSkipQueued(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	waiting, going := queued("r1"), queued("r2")
	going.Status = model.RunRunning
	if err := s.db.Create(waiting).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(going).Error; err != nil {
		t.Fatal(err)
	}
	var finished []*model.JobRun
	s.OnFinished = func(run *model.JobRun, retried bool) { finished = append(finished, run) }

	ok, err := s.SkipQueued(ctx, "r1", "排队超过 10 分钟，已跳过")
	if err != nil || !ok {
		t.Fatalf("排队中的执行应被跳过: %v, %v", ok, err)
	}
	row, err := s.Get(ctx, "r1")
	if err != nil || row.Status != model.RunSkipped || row.Error != "排队超过 10 分钟，已跳过" || row.Finished.IsZero() || !row.Started.IsZero() {
		t.Fatalf("跳过后应写明原因和结束时刻，开始时刻留空: %+v, %v", row, err)
	}
	if len(finished) != 1 || finished[0].ID != "r1" {
		t.Fatalf("跳过后应通知执行结束: %+v", finished)
	}

	if ok, err = s.SkipQueued(ctx, "r2", "原因"); err != nil || ok {
		t.Fatalf("正在执行的执行不应被跳过: %v, %v", ok, err)
	}
	if ok, err = s.SkipQueued(ctx, "r1", "原因"); err != nil || ok {
		t.Fatalf("已经结束的执行不应再改: %v, %v", ok, err)
	}
	if ok, err = s.SkipQueued(ctx, "nope", "原因"); err != nil || ok {
		t.Fatalf("记录不存在时不算生效: %v, %v", ok, err)
	}
	if len(finished) != 1 {
		t.Fatalf("没生效的调用不应通知执行结束: %+v", finished)
	}
}

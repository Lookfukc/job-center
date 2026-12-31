package runs

import (
	"context"
	"fmt"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// 按触发方式筛选执行记录。trigger 是 MySQL 的保留字：条件里的列名必须由映射给出、由 GORM 加上引号，
// 写成 "trigger = ?" 在 MySQL 上是语法错。
func TestFilterByTrigger(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	for i, trigger := range []string{model.TriggerCron, model.TriggerManual, model.TriggerRetry, model.TriggerRetry} {
		run := queued(fmt.Sprintf("r%d", i))
		run.Trigger, run.Status = trigger, model.RunSuccess
		if err := s.db.Create(run).Error; err != nil {
			t.Fatal(err)
		}
	}

	rows, total, err := s.List(ctx, Filter{Trigger: model.TriggerRetry})
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("按「失败重试」筛选应列出 2 次: %d, %d, %v", total, len(rows), err)
	}
	for _, r := range rows {
		if r.Trigger != model.TriggerRetry {
			t.Errorf("列出了触发方式为 %s 的执行 %s", r.Trigger, r.ID)
		}
	}
	if _, total, err = s.List(ctx, Filter{Trigger: model.TriggerCron, Status: model.RunSuccess}); err != nil || total != 1 {
		t.Fatalf("按「定时触发」筛选应列出 1 次: %d, %v", total, err)
	}
	if n, _, err := s.ExportSize(ctx, Filter{Trigger: model.TriggerManual}); err != nil || n != 1 {
		t.Fatalf("按「手动执行」筛选应有 1 次可导出: %d, %v", n, err)
	}

	// 清空按同样的条件筛选
	deleted, skipped, err := s.Clear(ctx, Filter{Trigger: model.TriggerRetry})
	if err != nil || deleted != 2 || skipped != 0 {
		t.Fatalf("按「失败重试」清空应删除 2 次: %d, %d, %v", deleted, skipped, err)
	}
	if got := runIDs(t, s); got != "r0,r1" {
		t.Fatalf("其余执行应保留: %s", got)
	}
}

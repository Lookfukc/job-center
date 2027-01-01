package store

import (
	"context"
	"strconv"
	"testing"

	"github.com/Lookfukc/job-center/internal/model"
)

// 0.7.0 及以前的告警记录没有记所属的应用：升级时按告警对象补上，补不上的保持为空。
func TestMigrateBackfillsAlertEventApps(t *testing.T) {
	db := emptyDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, db, "test-1"); err != nil {
		t.Fatal(err)
	}
	job := &model.Job{App: "orders", Name: "sync", Decl: "{}", Overrides: "{}", Created: model.Now(), Updated: model.Now()}
	if err := db.Create(job).Error; err != nil {
		t.Fatal(err)
	}
	now := model.Now()
	// 模拟升级前的记录：所属的应用都是空的
	rows := []model.AlertEvent{
		{Kind: "fail", Subject: "job:" + strconv.FormatUint(job.ID, 10), Title: "任务失败：sync", Status: "sent", Created: now},
		{Kind: "offline", Subject: "app:orders", Title: "执行器全部离线：orders", Status: "sent", Created: now},
		{Kind: "fail", Subject: "job:9999", Title: "任务失败：已删除的任务", Status: "sent", Created: now}, // 任务已经删了，补不上
	}
	for i := range rows {
		if err := db.Create(&rows[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, db, "test-2"); err != nil {
		t.Fatalf("升级后再次执行表结构变更失败: %v", err)
	}
	var got []model.AlertEvent
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].App != "orders" || got[1].App != "orders" || got[2].App != "" {
		t.Fatalf("告警记录所属的应用没有按对象补上: %+v", got)
	}
}

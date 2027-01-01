package jobs

import (
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// shardGroup 把一次执行 base 改成分片广播的一次执行：base 是第 0 片，再复制出 total-1 片。返回各片的编号。
func (e *depEnv) shardGroup(base model.JobRun, total int) []string {
	e.t.Helper()
	ids := []string{base.ID}
	group := map[string]any{"shard_total": total, "shard_group": base.ID, "shard_index": 0}
	if err := e.s.db.Model(&model.JobRun{}).Where("id = ?", base.ID).Updates(group).Error; err != nil {
		e.t.Fatal(err)
	}
	for i := 1; i < total; i++ {
		shard := base
		shard.ID, shard.ShardIndex = NewRunID(), i
		shard.ShardTotal, shard.ShardGroup = total, base.ID
		ids = append(ids, shard.ID)
		if err := e.s.db.Create(&shard).Error; err != nil {
			e.t.Fatal(err)
		}
	}
	return ids
}

// 分片广播的一次执行还没结束时，它已结束的那几片不占每拍的名额：后面的执行照常被处理。
func TestDepUnsettledShardGroupDoesNotStarveOthers(t *testing.T) {
	e := newDepEnv(t)
	u := e.create("u", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	group := e.manualDeps(u)
	ids := e.shardGroup(group, 3)
	e.finish(ids[0], model.RunSuccess)
	e.finish(ids[1], model.RunSuccess)
	older := e.manualDeps(u) // 结束得比上面那一次执行晚
	e.finish(older.ID, model.RunSuccess)

	if n := e.tickWithLimit(1); n != 1 {
		t.Fatalf("没结束的分片广播不占名额，应处理后面的那一次执行: %d", n)
	}
	rows := e.runsOf(d)
	if len(rows) != 1 || rows[0].Trigger != model.TriggerDep || rows[0].DepRunID != older.ID {
		t.Fatalf("后面的执行应触发下游一次: %+v", rows)
	}
	for _, id := range ids {
		if row := e.runRow(id); row.DepDone {
			t.Errorf("还有分片没结束，这一次执行不应标记为已处理: %+v", row)
		}
	}

	e.finish(ids[2], model.RunSuccess)
	if n := e.tickWithLimit(1); n != 1 {
		t.Fatalf("各片都结束后应处理这一次执行: %d", n)
	}
	for _, id := range ids {
		if row := e.runRow(id); !row.DepDone {
			t.Errorf("各片都结束后这一次执行应标记为已处理: %+v", row)
		}
	}
	// 它的触发时刻早于已经消费的那次成功：下游不再重复触发，和普通执行先后成功的处理一致
	if n := len(e.runsOf(d)); n != 1 {
		t.Fatalf("比已消费的成功更早的那一次执行不应再触发下游: %d", n)
	}
}

// 分片广播各片都成功、且是最近的一次成功执行时触发下游，依赖来源是第 0 片的原执行。
func TestDepShardGroupSuccessTriggersDownstream(t *testing.T) {
	e := newDepEnv(t)
	u := e.create("u", model.JobOverrides{})
	d := e.create("d", model.JobOverrides{})
	e.deps(d, "", u)

	group := e.manualDeps(u)
	ids := e.shardGroup(group, 3)
	for _, id := range ids {
		e.finish(id, model.RunSuccess)
	}
	if n := e.tickWithLimit(10); n != 1 {
		t.Fatalf("一次分片广播算一次执行，应处理 1 条: %d", n)
	}
	rows := e.runsOf(d)
	if len(rows) != 1 || rows[0].Trigger != model.TriggerDep || rows[0].DepRunID != group.ID {
		t.Fatalf("全片成功后应触发下游一次，依赖来源为第 0 片的原执行: %+v", rows)
	}
}

func (e *depEnv) tickWithLimit(limit int) int {
	e.t.Helper()
	e.at = e.at.Add(time.Second)
	n, err := e.s.ProcessDependencies(e.ctx, e.at, limit)
	if err != nil {
		e.t.Fatalf("处理依赖失败: %v", err)
	}
	return n
}

func (e *depEnv) runRow(id string) model.JobRun {
	e.t.Helper()
	var row model.JobRun
	if err := e.s.db.Where("id = ?", id).First(&row).Error; err != nil {
		e.t.Fatal(err)
	}
	return row
}

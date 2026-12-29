package jobcenter

import (
	"context"
	"log/slog"
	"testing"
)

func TestShard(t *testing.T) {
	// 任务之外：0, 0
	if index, total := Shard(context.Background()); index != 0 || total != 0 {
		t.Fatalf("任务之外应是 0, 0: %d, %d", index, total)
	}

	// 不是分片广播的执行：0, 0
	plain := newRun(context.Background(), runRequest{RunID: "r1", JobName: "a"}, slog.LevelInfo)
	defer plain.cancel()
	if index, total := Shard(plain.ctx); index != 0 || total != 0 {
		t.Fatalf("不是分片广播的执行应是 0, 0: %d, %d", index, total)
	}

	// 分片广播：中心下发时带着分片号；ctx 传给下一层取到的还是同一份
	shard := newRun(context.Background(), runRequest{RunID: "r2", JobName: "a", ShardIndex: 1, ShardTotal: 3}, slog.LevelInfo)
	defer shard.cancel()
	if index, total := Shard(shard.ctx); index != 1 || total != 3 {
		t.Fatalf("应取到下发时的分片号: %d, %d", index, total)
	}
	child, cancel := context.WithCancel(shard.ctx)
	defer cancel()
	if index, total := Shard(child); index != 1 || total != 3 {
		t.Fatalf("下一层用同一个 ctx 取到的应一样: %d, %d", index, total)
	}
}

func TestMergeAndShardStrategies(t *testing.T) {
	quietEnv(t)
	nop := func(context.Context) (string, error) { return "", nil }
	for _, c := range []struct{ block, route string }{
		{BlockMerge, RouteFirst}, {BlockSerial, RouteShard}, {BlockMerge, RouteShard},
	} {
		j := Job{Name: "a", Run: nop, BlockStrategy: c.block, RouteStrategy: c.route}
		if err := j.validate(); err != nil {
			t.Errorf("%s / %s 应是合法的取值: %v", c.block, c.route, err)
		}
		spec := j.spec()
		if spec.BlockStrategy != c.block || spec.RouteStrategy != c.route {
			t.Errorf("应原样报给中心: %+v", spec)
		}
	}
}

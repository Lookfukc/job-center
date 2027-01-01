package runs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
)

// killRecorder 是模拟的执行器：记录中心发来的 /kill 请求中的执行编号。
type killRecorder struct {
	mu     sync.Mutex
	runIDs []string
}

func (k *killRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/kill" {
		http.NotFound(w, r)
		return
	}
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	k.mu.Lock()
	k.runIDs = append(k.runIDs, body["runId"])
	k.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (k *killRecorder) kills() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.runIDs...)
}

// waitKills 等待执行器收到 n 次 /kill；超时则返回已收到的次数。
func (k *killRecorder) waitKills(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := k.kills()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// running 返回一条正在 address 指定的执行器上执行的记录。
func running(id, address string) *model.JobRun {
	run := queued(id)
	run.Status = model.RunRunning
	run.Address = address
	run.Started = run.Triggered
	return run
}

// 同一次执行被终止两次：第一次通知执行器，第二次时执行已结束，不再通知，原因也保持第一次的。
func TestKillNotifiesExecutorOnce(t *testing.T) {
	s := newService(t)
	rec := &killRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	if err := s.db.Create(running("r1", srv.Listener.Addr().String())).Error; err != nil {
		t.Fatal(err)
	}

	got, err := s.Kill(ctx, "r1", "第一次")
	if err != nil || got.Status != model.RunKilled || got.Error != "第一次" {
		t.Fatalf("第一次终止: %v %+v", err, got)
	}
	if kills := rec.waitKills(t, 1); len(kills) != 1 || kills[0] != "r1" {
		t.Fatalf("执行器应收到一次终止: %v", kills)
	}

	again, err := s.Kill(ctx, "r1", "第二次")
	if err != nil || again.Status != model.RunKilled || again.Error != "第一次" {
		t.Fatalf("已终止的执行不应再修改: %v %+v", err, again)
	}
	time.Sleep(100 * time.Millisecond)
	if kills := rec.kills(); len(kills) != 1 {
		t.Fatalf("第二次终止不应再通知执行器: %v", kills)
	}
}

// 读取执行记录之后、修改状态之前，执行被别处终止：本次修改不到记录，不再通知执行器（别处终止时已通知过）。
func TestKillNoNotifyWhenEndedMeanwhile(t *testing.T) {
	s := newService(t)
	rec := &killRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	if err := s.db.Create(running("r1", srv.Listener.Addr().String())).Error; err != nil {
		t.Fatal(err)
	}
	// Kill 在读取之后、更新之前取一次当前时间：此时另一处把执行终止了
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	armed := true
	s.SetClock(func() time.Time {
		if armed {
			armed = false
			ended := map[string]any{"status": model.RunKilled, "error": "别处终止", "finished": model.FromTime(at), "lease": 0}
			if err := s.db.Model(&model.JobRun{}).Where("id = ?", "r1").Updates(ended).Error; err != nil {
				t.Error(err)
			}
		}
		return at
	})

	got, err := s.Kill(ctx, "r1", "本次终止")
	if err != nil || got.Status != model.RunKilled || got.Error != "别处终止" {
		t.Fatalf("已被别处终止的执行不应再修改: %v %+v", err, got)
	}
	time.Sleep(100 * time.Millisecond)
	if kills := rec.kills(); len(kills) != 0 {
		t.Fatalf("本次没有终止到执行，不应通知执行器: %v", kills)
	}
}

// 读取执行记录时还在排队、修改状态之前恰好被下发：修改生效，执行器已在执行，必须通知它终止。
func TestKillNotifiesWhenDispatchedMeanwhile(t *testing.T) {
	s := newService(t)
	rec := &killRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	if err := s.db.Create(queued("r1")).Error; err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	armed := true
	s.SetClock(func() time.Time {
		if armed {
			armed = false
			// 下发：状态改为执行中，写入执行器的地址
			dispatched := map[string]any{"status": model.RunRunning, "address": srv.Listener.Addr().String(), "started": model.FromTime(at)}
			if err := s.db.Model(&model.JobRun{}).Where("id = ?", "r1").Updates(dispatched).Error; err != nil {
				t.Error(err)
			}
		}
		return at
	})

	got, err := s.Kill(ctx, "r1", "")
	if err != nil || got.Status != model.RunKilled || got.Error != "人工终止" {
		t.Fatalf("终止: %v %+v", err, got)
	}
	if kills := rec.waitKills(t, 1); len(kills) != 1 {
		t.Fatalf("已被下发的执行被终止时应通知执行器: %v", kills)
	}
}

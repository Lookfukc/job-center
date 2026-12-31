package jobs

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/model"
)

// 同一应用的多个执行器同时首次上报心跳，且分别上报给两个中心实例：全部须成功，
// 数据库中每个实例一行、设置一行、每个任务一行。默认使用同一个 SQLite 文件；设置了环境变量 JOB_CENTER_TEST_DATABASE 时使用该库。
func TestConcurrentFirstHeartbeats(t *testing.T) {
	database := databaseForTest(t)
	wipeTestDB(t, database)
	a, b := newServiceOn(t, database, "center-a"), newServiceOn(t, database, "center-b")
	ctx := context.Background()
	const n = 30
	errs := make([]error, n)
	var wg sync.WaitGroup
	begin := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := HeartbeatRequest{
				Settings: &apps.Settings{AutoCreate: true}, App: "fresh",
				Address: fmt.Sprintf("127.0.0.1:197%02d", i), Name: "e",
				Jobs: []model.JobSpec{{Name: "a"}, {Name: "b"}},
			}
			svc := a
			if i%2 == 1 {
				svc = b
			}
			<-begin
			errs[i] = svc.Heartbeat(ctx, req)
		}(i)
	}
	close(begin)
	wg.Wait()

	failed := 0
	for i, err := range errs {
		if err != nil {
			failed++
			if failed <= 3 {
				t.Errorf("第 %d 个心跳失败：%v", i, err)
			}
		}
	}
	if failed > 0 {
		t.Fatalf("%d 个心跳中 %d 个失败", n, failed)
	}
	count := func(table string, want int64) {
		t.Helper()
		var got int64
		_ = a.db.Table(table).Where("app = ?", "fresh").Count(&got).Error
		if got != want {
			t.Errorf("%s 应有 %d 行，实际 %d 行", table, want, got)
		}
	}
	count("instances", n)
	count("app_settings", 1)
	count("jobs", 2)
}

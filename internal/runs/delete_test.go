package runs

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// finishedRun 在数据库中创建一条已结束的执行（应用 app、状态 status）及其两行日志。
func finishedRun(t *testing.T, s *Service, id, app, status string, at time.Time) {
	t.Helper()
	run := queued(id)
	run.App, run.Status = app, status
	run.Triggered = model.FromTime(at)
	run.Finished = model.FromTime(at.Add(time.Second))
	if err := s.db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.db.Create(&model.RunLog{RunID: id, At: run.Triggered, Level: "info", Message: "line"}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// counts 返回数据库中的执行次数和日志行数。
func counts(t *testing.T, s *Service) (runs, logs int64) {
	t.Helper()
	if err := s.db.Model(&model.JobRun{}).Count(&runs).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Model(&model.RunLog{}).Count(&logs).Error; err != nil {
		t.Fatal(err)
	}
	return runs, logs
}

// runIDs 返回数据库中全部执行的编号，按编号升序。
func runIDs(t *testing.T, s *Service) string {
	t.Helper()
	var ids []string
	if err := s.db.Model(&model.JobRun{}).Order("id").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	return strings.Join(ids, ",")
}

// Delete 删除所选的已结束的执行及其日志；重复、空、不存在的编号忽略；未选中的执行不受影响。
func TestDeleteRemovesRunsWithLogs(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	finishedRun(t, s, "r1", "demo", model.RunSuccess, at)
	finishedRun(t, s, "r2", "demo", model.RunLost, at)
	finishedRun(t, s, "r3", "demo", model.RunSkipped, at)
	if err := s.db.Create(queued("q1")).Error; err != nil {
		t.Fatal(err)
	}

	deleted, err := s.Delete(ctx, []string{"r3", "", "r1", "r3", "nope", "r2"}, nil)
	if err != nil || deleted != 3 {
		t.Fatalf("应删除 3 次执行: %d, %v", deleted, err)
	}
	if runs, logs := counts(t, s); runs != 1 || logs != 0 {
		t.Fatalf("删除后应剩 1 次执行、0 行日志: %d, %d", runs, logs)
	}
	if got := runIDs(t, s); got != "q1" {
		t.Fatalf("未选中的执行不应删除: %s", got)
	}
	if deleted, err = s.Delete(ctx, []string{"r1"}, nil); err != nil || deleted != 0 {
		t.Fatalf("重复删除应删除 0 次: %d, %v", deleted, err)
	}
	if deleted, err = s.Delete(ctx, nil, nil); err != nil || deleted != 0 {
		t.Fatalf("编号为空时应删除 0 次: %d, %v", deleted, err)
	}
}

// Delete 所选执行中有待执行或执行中的记录时整批不删除，返回 400 并指明该执行；
// 包含未授权应用的执行时整批不删除，返回 403。
func TestDeleteRejectsBatch(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	finishedRun(t, s, "f1", "demo", model.RunFailed, at)
	finishedRun(t, s, "f2", "demo", model.RunKilled, at)
	running := queued("run1")
	running.Status = model.RunRunning
	if err := s.db.Create(running).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(queued("q1")).Error; err != nil {
		t.Fatal(err)
	}

	for _, active := range []string{"run1", "q1"} {
		status, msg := apperr.HTTP(errOf(func() error { _, err := s.Delete(ctx, []string{"f1", active, "f2"}, nil); return err }))
		if status != http.StatusBadRequest || msg != "执行 #"+active+" 进行中，请先终止" {
			t.Errorf("包含未结束的执行 %s 时应整批拒绝: %d, %q", active, status, msg)
		}
		if runs, logs := counts(t, s); runs != 4 || logs != 4 {
			t.Fatalf("整批拒绝时不应删除任何执行: %d, %d", runs, logs)
		}
	}

	finishedRun(t, s, "x1", "other", model.RunSuccess, at)
	for _, apps := range [][]string{{"demo"}, {}} {
		status, msg := apperr.HTTP(errOf(func() error { _, err := s.Delete(ctx, []string{"f1", "x1"}, apps); return err }))
		if status != http.StatusForbidden || !strings.HasPrefix(msg, "没有权限：应用 ") {
			t.Errorf("包含未授权应用的执行时应整批拒绝: %d, %q", status, msg)
		}
	}
	if runs, _ := counts(t, s); runs != 5 {
		t.Fatalf("整批拒绝时不应删除任何执行: %d", runs)
	}
	if deleted, err := s.Delete(ctx, []string{"f1", "f2"}, []string{"demo"}); err != nil || deleted != 2 {
		t.Fatalf("仅包含授权应用的执行时应删除 2 次: %d, %v", deleted, err)
	}
	if deleted, err := s.Delete(ctx, []string{"x1"}, []string{"demo", "other"}); err != nil || deleted != 1 {
		t.Fatalf("应用清单包含该执行的应用时应允许删除: %d, %v", deleted, err)
	}
}

// Clear 按筛选条件删除已结束的执行及其日志，筛选范围与 List 相同；待执行、执行中的执行保留并计入 skipped。
func TestClearKeepsUnfinished(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	for i, status := range []string{model.RunSuccess, model.RunFailed, model.RunKilled, model.RunLost, model.RunSkipped} {
		finishedRun(t, s, "f"+status, "demo", status, at.Add(time.Duration(i)*time.Hour))
	}
	finishedRun(t, s, "other1", "other", model.RunSuccess, at)
	if err := s.db.Create(queued("q1")).Error; err != nil {
		t.Fatal(err)
	}
	running := queued("run1")
	running.Status = model.RunRunning
	if err := s.db.Create(running).Error; err != nil {
		t.Fatal(err)
	}

	deleted, skipped, err := s.Clear(ctx, Filter{Apps: []string{"demo"}})
	if err != nil || deleted != 5 || skipped != 2 {
		t.Fatalf("应用 demo 应删除 5 次、保留 2 次: %d, %d, %v", deleted, skipped, err)
	}
	if got := runIDs(t, s); got != "other1,q1,run1" {
		t.Fatalf("未结束的执行和其他应用的执行不应删除: %s", got)
	}
	if _, logs := counts(t, s); logs != 2 {
		t.Fatalf("未结束的执行的日志不应删除: %d", logs)
	}

	// 无条件时删除全部已结束的执行；尚未结束的保留
	if deleted, skipped, err = s.Clear(ctx, Filter{}); err != nil || deleted != 1 || skipped != 2 {
		t.Fatalf("无条件时应删除 1 次、保留 2 次: %d, %d, %v", deleted, skipped, err)
	}
	if deleted, skipped, err = s.Clear(ctx, Filter{}); err != nil || deleted != 0 || skipped != 2 {
		t.Fatalf("无已结束的执行时应删除 0 次: %d, %d, %v", deleted, skipped, err)
	}
}

// Clear 的筛选范围与 List 一致：按状态、任务名、时间范围筛选的结果与 List 的总数相同。
func TestClearMatchesList(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	for i, status := range []string{model.RunSuccess, model.RunFailed, model.RunSkipped, model.RunSuccess} {
		finishedRun(t, s, fmt.Sprintf("r%d", i), "demo", status, at.Add(time.Duration(i)*time.Hour))
	}
	for _, f := range []Filter{
		{Status: model.RunSuccess},
		{JobName: "calc", From: model.FromTime(at.Add(time.Hour)), To: model.FromTime(at.Add(3 * time.Hour))},
		{JobID: 7, App: "demo", Trigger: model.TriggerManual},
	} {
		_, total, err := s.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		deleted, skipped, err := s.Clear(ctx, f)
		if err != nil || deleted != total || skipped != 0 {
			t.Fatalf("按条件 %+v 应删除与 List 总数相同的 %d 次: %d, %d, %v", f, total, deleted, skipped, err)
		}
	}
	if got := runIDs(t, s); got != "" {
		t.Fatalf("全部已结束的执行应删除: %s", got)
	}
}

// Clear 一次删除超过一批的执行时分批进行，全部删除。
func TestClearBatches(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	rows := make([]model.JobRun, deleteBatch+7)
	for i := range rows {
		rows[i] = *queued(fmt.Sprintf("b%04d", i))
		rows[i].Status = model.RunSuccess
		rows[i].Finished = model.FromTime(at)
	}
	if err := s.db.CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	deleted, skipped, err := s.Clear(ctx, Filter{})
	if err != nil || deleted != deleteBatch+7 || skipped != 0 {
		t.Fatalf("应分批删除全部 %d 次执行: %d, %d, %v", deleteBatch+7, deleted, skipped, err)
	}
	if runs, _ := counts(t, s); runs != 0 {
		t.Fatalf("清空后不应剩余执行: %d", runs)
	}
}

// 删除执行之后，迟到的执行结果和日志不会重新留下记录。
func TestLateResultAfterDelete(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	finishedRun(t, s, "lost1", "demo", model.RunLost, at)
	late := queued("lost1") // 执行器上报结果时中心持有的旧快照
	late.Status = model.RunRunning
	if deleted, err := s.Delete(ctx, []string{"lost1"}, nil); err != nil || deleted != 1 {
		t.Fatalf("应删除 1 次执行: %d, %v", deleted, err)
	}
	if _, err := s.finish(ctx, late, model.RunSuccess, "done", "", model.Time{}, model.Time{}); err == nil {
		t.Fatal("执行已删除时迟到的结果应返回未找到")
	}
	if _, _, err := s.AppendLogs(ctx, "lost1", []LogLine{{At: "2026-12-01 08:00:00", Level: "info", Message: "late"}}); err == nil {
		t.Fatal("执行已删除时迟到的日志应返回未找到")
	}
	if runs, logs := counts(t, s); runs != 0 || logs != 0 {
		t.Fatalf("迟到的结果和日志不应重新留下记录: %d, %d", runs, logs)
	}
}

// FilterParams.Filter 校验查询参数：jobId、from、to 不合法时返回 400，其余条件去除两端空白。
func TestFilterParamsFilter(t *testing.T) {
	f, err := (FilterParams{JobID: " 12 ", App: " demo ", JobName: " calc ", Status: " success ", Trigger: " manual ",
		From: " 2026-12-01T00:00:00Z ", To: "2026-12-02T00:00:00+08:00"}).Filter()
	if err != nil || f.JobID != 12 || f.App != "demo" || f.JobName != "calc" || f.Status != "success" || f.Trigger != "manual" ||
		!f.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || !f.To.Equal(time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("合法的筛选条件解析不正确: %+v, %v", f, err)
	}
	if f, err = (FilterParams{}).Filter(); err != nil || f.JobID != 0 || f.App != "" || f.JobName != "" || f.Status != "" || f.Trigger != "" || !f.From.IsZero() || !f.To.IsZero() {
		t.Fatalf("未提供筛选条件时应为空条件: %+v, %v", f, err)
	}
	for _, bad := range []struct {
		field string
		in    FilterParams
	}{
		{"jobId", FilterParams{JobID: "abc"}},
		{"jobId", FilterParams{JobID: "0"}},
		{"from", FilterParams{From: "2026-12-01"}},
		{"to", FilterParams{To: "now"}},
	} {
		status, msg := apperr.HTTP(errOf(func() error { _, err := bad.in.Filter(); return err }))
		if status != http.StatusBadRequest || !strings.HasPrefix(msg, bad.field+" ") {
			t.Errorf("%s 不合法时应返回 400 并指明字段: %d, %q", bad.field, status, msg)
		}
	}
}

func errOf(fn func() error) error { return fn() }

package api

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/model"
)

// 告警记录、操作日志按应用权限过滤：普通用户只看得到、只删得掉被授权应用的记录。
func TestNormalUserSeesOnlyItsAlertsAndOperationLogs(t *testing.T) {
	a, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	alpha := newJob(t, r, admin, "alpha", "sync")
	beta := newJob(t, r, admin, "beta", "sync")
	aid, _ := strconv.ParseUint(alpha, 10, 64)
	bid, _ := strconv.ParseUint(beta, 10, 64)
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var events []model.AlertEvent
	for i, job := range []uint64{aid, bid, aid} {
		app := "alpha"
		if job == bid {
			app = "beta"
		}
		ev := model.AlertEvent{Kind: alert.KindFail, Subject: fmt.Sprintf("job:%d", job), App: app, Title: "任务失败：sync",
			Status: alert.StatusSent, Created: model.FromTime(at.Add(time.Duration(i) * time.Hour))}
		if err := a.db.Create(&ev).Error; err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	triggerRun(t, r, admin, beta) // 管理员在 beta 上的操作

	createUser(t, r, admin, map[string]any{
		"userName": "ops", "password": "ops-password-1",
		"permissions": []string{model.PermJobsView, model.PermJobsRun, model.PermAlertsView, model.PermAlertsDelete, model.PermAuditView},
		"apps":        []string{"alpha"},
	})
	token := loginAs(t, r, "ops", "ops-password-1")
	triggerRun(t, r, token, alpha)

	// 告警记录：只看得到 alpha 的两条
	if got := listTotal(t, r, token, "/api/v1/alerts/events"); got != 2 {
		t.Fatalf("普通用户应只看到被授权应用的 2 条告警: %v", got)
	}
	status, body := call(t, r, http.MethodGet, "/api/v1/alerts/events", token, nil)
	for _, item := range pageItems(t, body) {
		if item["app"] != "alpha" {
			t.Fatalf("看到了其它应用的告警: %v", item)
		}
	}
	if got := listTotal(t, r, admin, "/api/v1/alerts/events"); got != 3 {
		t.Fatalf("管理员应看到全部 3 条告警: %v", got)
	}

	// 删除所选：其它应用的编号忽略
	status, body = call(t, r, http.MethodPost, "/api/v1/alerts/events/delete", token, map[string]any{"ids": []int64{events[0].ID, events[1].ID}})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 1 {
		t.Fatalf("删除所选时只应删掉被授权应用的 1 条: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/alerts/events"); got != 2 {
		t.Fatalf("其它应用的告警不应被删: %v", got)
	}
	// 清空：只清被授权应用的
	status, body = call(t, r, http.MethodPost, "/api/v1/alerts/events/clear", token, map[string]any{})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 1 {
		t.Fatalf("清空时只应删掉被授权应用剩下的 1 条: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/alerts/events"); got != 1 {
		t.Fatalf("清空后应只剩其它应用的 1 条: %v", got)
	}

	// 操作日志：只看得到 alpha 上的操作，管理员在 beta 上的操作和不涉及应用的登录记录都看不到
	status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs", token, nil)
	items := pageItems(t, body)
	if status != http.StatusOK || len(items) == 0 {
		t.Fatalf("普通用户应看得到自己在被授权应用上的操作: %d %v", status, body)
	}
	for _, item := range items {
		if item["app"] != "alpha" {
			t.Fatalf("看到了其它应用或不涉及应用的操作: %v", item)
		}
	}
	status, body = call(t, r, http.MethodGet, "/api/v1/operation-logs", admin, nil)
	seen := false
	for _, item := range pageItems(t, body) {
		if status == http.StatusOK && item["app"] == "beta" {
			seen = true
		}
	}
	if status != http.StatusOK || !seen {
		t.Fatalf("管理员应看得到 beta 上的操作: %d %v", status, body)
	}
}

// 没有分配应用的普通用户什么都看不到：告警记录、操作日志是空的，按编号删除、按条件清空都不生效。
func TestNormalUserWithoutAppsSeesNothing(t *testing.T) {
	a, r := newTestAPI(t)
	admin := loginAs(t, r, testUser, testPass)
	alpha := newJob(t, r, admin, "alpha", "sync")
	aid, _ := strconv.ParseUint(alpha, 10, 64)
	ev := model.AlertEvent{Kind: alert.KindFail, Subject: fmt.Sprintf("job:%d", aid), App: "alpha", Title: "任务失败：sync", Status: alert.StatusSent}
	if err := a.db.Create(&ev).Error; err != nil {
		t.Fatal(err)
	}
	triggerRun(t, r, admin, alpha) // 管理员在 alpha 上的操作

	createUser(t, r, admin, map[string]any{
		"userName": "none", "password": "none-password-1",
		"permissions": []string{model.PermAlertsView, model.PermAlertsDelete, model.PermAuditView},
		"apps":        []string{},
	})
	token := loginAs(t, r, "none", "none-password-1")

	if got := listTotal(t, r, token, "/api/v1/alerts/events"); got != 0 {
		t.Fatalf("没有分配应用的用户不应看到告警: %v", got)
	}
	if got := listTotal(t, r, token, "/api/v1/operation-logs"); got != 0 {
		t.Fatalf("没有分配应用的用户不应看到操作日志: %v", got)
	}
	status, body := call(t, r, http.MethodPost, "/api/v1/alerts/events/delete", token, map[string]any{"ids": []int64{ev.ID}})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 0 {
		t.Fatalf("没有分配应用的用户按编号删除不应生效: %d %v", status, body)
	}
	status, body = call(t, r, http.MethodPost, "/api/v1/alerts/events/clear", token, map[string]any{})
	if status != http.StatusOK || numberOf(t, body, "deleted") != 0 {
		t.Fatalf("没有分配应用的用户清空不应生效: %d %v", status, body)
	}
	if got := listTotal(t, r, admin, "/api/v1/alerts/events"); got != 1 {
		t.Fatalf("告警应原样保留: %v", got)
	}
}

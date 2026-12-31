package alert

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
)

// DeleteEvents 删除指定编号的告警记录，重复和不存在的编号忽略；待发送的记录删除后不再发送，
// 发送协程更新已删除的记录时不报错。
func TestDeleteEvents(t *testing.T) {
	svc, db, _ := newService(t)
	ctx := context.Background()
	bot := newFakeBot(t, `{"errcode":0,"errmsg":"ok"}`)
	svc.SetHTTPClient(toServer(bot.srv.URL))
	if _, err := svc.Save(ctx, Settings{Enabled: true, WeCom: Bot{Enabled: true, Webhook: wecomHook}}); err != nil {
		t.Fatal(err)
	}
	var removed *model.AlertEvent
	for _, title := range []string{"任务失败：a", "任务失败：b", "任务失败：c"} {
		ev := &model.AlertEvent{Kind: KindFail, Subject: "job:1", Title: title}
		if err := svc.add(ctx, ev); err != nil {
			t.Fatal(err)
		}
		if title == "任务失败：b" {
			removed = ev
		}
	}
	deleted, err := svc.DeleteEvents(ctx, []int64{removed.ID, removed.ID, 9999})
	if err != nil || deleted != 1 {
		t.Fatalf("应删除 1 条告警记录: %d, %v", deleted, err)
	}
	if rows := allEvents(t, db); len(rows) != 2 {
		t.Fatalf("删除后应剩 2 条告警记录: %s", titles(rows))
	}
	// 发送协程仍持有已删除记录的快照：消息照常发出，更新数据库时不报错，也不会重新留下记录
	if err := svc.deliver(ctx, svc.Settings(), removed); err != nil {
		t.Fatalf("更新已删除的告警记录不应报错: %v", err)
	}
	bot.take()
	if rows := allEvents(t, db); len(rows) != 2 {
		t.Fatalf("发送协程结束后不应重新留下已删除的记录: %s", titles(rows))
	}
	svc.flush(ctx)
	if got := len(bot.take()); got != 2 {
		t.Fatalf("已删除的待发送记录不应再发送，其余 2 条应发送: %d 次", got)
	}
	if deleted, err = svc.DeleteEvents(ctx, []int64{removed.ID}); err != nil || deleted != 0 {
		t.Fatalf("重复删除应删除 0 条: %d, %v", deleted, err)
	}
	if deleted, err = svc.DeleteEvents(ctx, nil); err != nil || deleted != 0 {
		t.Fatalf("编号为空时应删除 0 条: %d, %v", deleted, err)
	}
}

// ClearEvents 按筛选条件删除告警记录，筛选范围与 Events 相同；无条件时删除全部，超过一批时分批删除。
func TestClearEvents(t *testing.T) {
	svc, db, now := newService(t)
	ctx := context.Background()
	start := *now
	for i, status := range []string{StatusPending, StatusSent, StatusFailed, StatusPending} {
		kind := KindFail
		if i == 1 {
			kind = KindRecover
		}
		if err := db.Create(&model.AlertEvent{Kind: kind, Subject: "job:1", Title: "任务失败：a", Status: status, Created: model.FromTime(*now)}).Error; err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	// 四条记录各间隔一分钟：从第 1 分钟（含）到第 3 分钟（不含）包含第 2、3 条
	rng := EventFilter{From: model.FromTime(start.Add(time.Minute)), To: model.FromTime(start.Add(3 * time.Minute))}
	if deleted, err := svc.ClearEvents(ctx, rng); err != nil || deleted != 2 {
		t.Fatalf("按时间范围应删除 2 条: %d, %v", deleted, err)
	}
	if rows := allEvents(t, db); len(rows) != 2 || rows[0].Status != StatusPending || rows[1].Status != StatusPending {
		t.Fatalf("范围外的记录不应删除: %s", titles(rows))
	}
	if deleted, err := svc.ClearEvents(ctx, EventFilter{Kind: KindRecover}); err != nil || deleted != 0 {
		t.Fatalf("类型不在范围内时应删除 0 条: %d, %v", deleted, err)
	}
	if deleted, err := svc.ClearEvents(ctx, EventFilter{Status: StatusPending}); err != nil || deleted != 2 {
		t.Fatalf("按状态应删除 2 条: %d, %v", deleted, err)
	}
	if deleted, err := svc.ClearEvents(ctx, EventFilter{}); err != nil || deleted != 0 {
		t.Fatalf("无记录时应删除 0 条: %d, %v", deleted, err)
	}

	// 超过一批时分批删除，全部删除
	rows := make([]model.AlertEvent, deleteBatch+5)
	for i := range rows {
		rows[i] = model.AlertEvent{Kind: KindFail, Subject: "job:2", Title: "任务失败：b", Status: StatusSent, Created: model.FromTime(*now)}
	}
	if err := db.CreateInBatches(&rows, 200).Error; err != nil {
		t.Fatal(err)
	}
	if deleted, err := svc.ClearEvents(ctx, EventFilter{}); err != nil || deleted != deleteBatch+5 {
		t.Fatalf("应分批删除全部 %d 条: %d, %v", deleteBatch+5, deleted, err)
	}
	if rows := allEvents(t, db); len(rows) != 0 {
		t.Fatalf("清空后不应剩余记录: %d", len(rows))
	}
}

// EventFilterParams.Filter 校验筛选条件：status、kind、from、to 不合法时返回 400，两端空白忽略。
func TestEventFilterParamsFilter(t *testing.T) {
	f, err := (EventFilterParams{Status: " sent ", Kind: " fail ", From: " 2026-12-01T00:00:00Z ", To: "2026-12-02T00:00:00+08:00"}).Filter()
	if err != nil || f.Status != StatusSent || f.Kind != KindFail || !f.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) ||
		!f.To.Equal(time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("合法的筛选条件解析不正确: %+v, %v", f, err)
	}
	if f, err = (EventFilterParams{}).Filter(); err != nil || f != (EventFilter{}) {
		t.Fatalf("未提供筛选条件时应为空条件: %+v, %v", f, err)
	}
	for name, in := range map[string]EventFilterParams{
		"status": {Status: "ok"},
		"kind":   {Kind: "warn"},
		"from":   {From: "2026-12-01"},
		"to":     {To: "yesterday"},
	} {
		status, msg := apperr.HTTP(errOf(in))
		if status != http.StatusBadRequest || !strings.Contains(msg, name) {
			t.Errorf("%s 不合法时应返回 400 并指明字段: %d, %q", name, status, msg)
		}
	}
}

func errOf(p EventFilterParams) error {
	_, err := p.Filter()
	return err
}

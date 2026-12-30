package api

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/alerts/settings：告警设置。签名密钥和 SMTP 密码不回传，只用 secretSet、passwordSet 说明库里有没有。
func (a *API) alertSettings(c *gin.Context) {
	respond.OK(c, a.alerts.Settings().View())
}

// PUT /api/v1/alerts/settings：保存告警设置，整份替换。签名密钥和 SMTP 密码留空表示不改，沿用库里原来的。
func (a *API) saveAlertSettings(c *gin.Context) {
	var in alert.Settings
	if !respond.Bind(c, &in) {
		return
	}
	st, err := a.alerts.Save(c.Request.Context(), in)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "保存了告警设置", "enabled", st.Enabled, "channels", strings.Join(st.Channels(), ","))
	respond.OK(c, st.View())
}

// alertTestRequest 是「发送测试」的请求：页面上的整份设置，和要试的那个渠道。
type alertTestRequest struct {
	Settings alert.Settings `json:"settings"`
	Channel  string         `json:"channel"`
}

// POST /api/v1/alerts/test：按给定的设置往 channel 发一条测试消息，看这个渠道通不通。设置不用先保存。
func (a *API) testAlertChannel(c *gin.Context) {
	var in alertTestRequest
	if !respond.Bind(c, &in) {
		return
	}
	if err := a.alerts.Test(c.Request.Context(), in.Settings, in.Channel); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "发了告警测试消息", "channel", in.Channel)
	respond.OK(c, nil)
}

// GET /api/v1/alerts/events?page=&pageSize=&status=&kind=&from=&to=：告警记录，新的在前。
// status 是 pending、sent、failed 之一；kind 是 fail、recover、offline、online 之一；
// from、to（RFC 3339）限定出事时刻的范围：from 含、to 不含。都不给就是全部。
func (a *API) alertEvents(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	f, ok := a.eventsFilter(c)
	if !ok {
		return
	}
	items, total, err := a.alerts.Events(c.Request.Context(), f, page, size)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// eventsFilter 读列告警的筛选条件。不合法的直接回 400。
func (a *API) eventsFilter(c *gin.Context) (alert.EventFilter, bool) {
	f := alert.EventFilter{Status: strings.TrimSpace(c.Query("status")), Kind: strings.TrimSpace(c.Query("kind"))}
	switch f.Status {
	case "", alert.StatusPending, alert.StatusSent, alert.StatusFailed:
	default:
		respond.Fail(c, nil, apperr.BadRequest("status 只能是 %s、%s 或者 %s", alert.StatusPending, alert.StatusSent, alert.StatusFailed))
		return f, false
	}
	switch f.Kind {
	case "", alert.KindFail, alert.KindRecover, alert.KindOffline, alert.KindOnline:
	default:
		respond.Fail(c, nil, apperr.BadRequest("kind 只能是 %s、%s、%s 或者 %s", alert.KindFail, alert.KindRecover, alert.KindOffline, alert.KindOnline))
		return f, false
	}
	for _, pair := range []struct {
		key string
		dst *model.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		v := strings.TrimSpace(c.Query(pair.key))
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			respond.Fail(c, nil, apperr.BadRequest("%s 要写成 RFC 3339 格式的时间（2026-12-01T00:00:00Z 这样）", pair.key))
			return f, false
		}
		*pair.dst = model.FromTime(t)
	}
	return f, true
}

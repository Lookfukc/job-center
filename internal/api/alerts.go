package api

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/alerts/settings：读取告警设置。签名密钥和 SMTP 密码不返回，
// 仅通过 secretSet、passwordSet 标识是否已配置。Webhook 地址只有管理员看到整串，普通用户看到打码后的地址。
func (a *API) alertSettings(c *gin.Context) {
	respond.OK(c, a.settingsFor(c, a.alerts.Settings()).View())
}

// PUT /api/v1/alerts/settings：保存告警设置，整体替换。签名密钥和 SMTP 密码留空表示不修改，沿用已保存的值；
// 普通用户提交打码后的 Webhook 地址同样视为不修改。操作日志所有管理员都能看，其中的 Webhook 地址一律打码。
func (a *API) saveAlertSettings(c *gin.Context) {
	var in alert.Settings
	if !respond.Bind(c, &in) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpUpdate, Description: "保存告警设置", Params: in.MaskedWebhooks().View()})
	st, err := a.alerts.Save(c.Request.Context(), in)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpUpdate, Description: "保存告警设置", Params: st.MaskedWebhooks().View()})
	respond.OK(c, a.settingsFor(c, st).View())
}

// settingsFor 按当前用户返回告警设置：Webhook 地址即凭据，只有管理员看到整串，普通用户只看到打码后的地址。
func (a *API) settingsFor(c *gin.Context, st alert.Settings) alert.Settings {
	if !auth.Admin(c).IsAdmin() {
		return st.MaskedWebhooks()
	}
	return st
}

// alertTestRequest 是「发送测试」的请求：控制台中的完整设置，以及待测试的渠道。
type alertTestRequest struct {
	Settings alert.Settings `json:"settings"`
	Channel  string         `json:"channel"`
}

// POST /api/v1/alerts/test：按给定设置向 channel 发送测试消息，验证渠道是否可用。设置无需事先保存。
func (a *API) testAlertChannel(c *gin.Context) {
	var in alertTestRequest
	if !respond.Bind(c, &in) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpTest, Description: "发送测试消息", Params: map[string]any{"channel": in.Channel}})
	if err := a.alerts.Test(c.Request.Context(), in.Settings, in.Channel); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

// GET /api/v1/alerts/events?page=&pageSize=&status=&kind=&from=&to=：告警记录，按时间倒序；
// status 取 pending、sent、failed 之一；kind 取 fail、recover、offline、online 之一；
// from、to（RFC 3339）限定事件发生时刻的范围：含 from、不含 to。均未指定时返回全部。
func (a *API) alertEvents(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	f, ok := a.eventsFilter(c)
	if !ok {
		return
	}
	f.Apps = auth.Admin(c).Scope() // 普通用户只看被授权应用的告警
	items, total, err := a.alerts.Events(c.Request.Context(), f, page, size)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// eventsFilter 读取告警记录的筛选条件。不合法时直接返回 400。
func (a *API) eventsFilter(c *gin.Context) (alert.EventFilter, bool) {
	f, err := (alert.EventFilterParams{
		Status: c.Query("status"),
		Kind:   c.Query("kind"),
		From:   c.Query("from"),
		To:     c.Query("to"),
	}).Filter()
	if err != nil {
		respond.Fail(c, nil, err)
		return f, false
	}
	return f, true
}

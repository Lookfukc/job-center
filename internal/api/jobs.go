package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// listResponse 是分页列表的响应：这一页的条目、符合条件的总数、页码。
type listResponse struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"pageSize"`
}

// GET /api/v1/apps：应用一览，每个应用在线几个实例、几个任务。普通用户只看到勾给它的应用。
func (a *API) listApps(c *gin.Context) {
	items, err := a.jobs.Apps(c.Request.Context())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, visible(auth.Admin(c), items, func(v jobs.AppView) string { return v.App }))
}

// GET /api/v1/instances?app=&live=：执行器实例，最近有心跳的在前。app 只列那个应用的；live=true 只列在线的。
func (a *API) listInstances(c *gin.Context) {
	live := queryBool(c, "live")
	items, err := a.jobs.Instances(c.Request.Context(), strings.TrimSpace(c.Query("app")), live != nil && *live)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, visible(auth.Admin(c), items, func(v jobs.InstanceView) string { return v.App }))
}

// GET /api/v1/reported?app=：应用在线的执行器上报上来的任务清单，标明哪些已经建档。
func (a *API) listReported(c *gin.Context) {
	app := strings.TrimSpace(c.Query("app"))
	if app == "" {
		respond.Fail(c, nil, apperr.BadRequest("要指定 app"))
		return
	}
	if !ownsApp(c, auth.Admin(c), app) {
		return
	}
	items, err := a.jobs.Reported(c.Request.Context(), app)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, items)
}

// DELETE /api/v1/instances?app=&address=：移除一个离线的实例。在线的实例回 409：它下一次心跳又会回来，要先停掉执行器。
func (a *API) removeInstance(c *gin.Context) {
	app, address := strings.TrimSpace(c.Query("app")), strings.TrimSpace(c.Query("address"))
	if app == "" || address == "" {
		respond.Fail(c, nil, apperr.BadRequest("要指定 app 和 address"))
		return
	}
	if !ownsApp(c, auth.Admin(c), app) {
		return
	}
	if err := a.jobs.RemoveInstance(c.Request.Context(), app, address); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "移除了执行器实例", "app", app, "address", address)
	respond.OK(c, nil)
}

type cleanupRequest struct {
	App string `json:"app"` // 给了只清这个应用的
}

// POST /api/v1/instances/cleanup：移除全部离线的实例，返回 { removed: 移除了几个 }。任务档案和执行记录不受影响。
// 普通用户要指定 app，只能清勾给它的应用。
func (a *API) cleanupInstances(c *gin.Context) {
	var req cleanupRequest
	if !bindOptional(c, &req) {
		return
	}
	app := strings.TrimSpace(req.App)
	me := auth.Admin(c)
	if app == "" && !me.IsAdmin() {
		respond.Fail(c, nil, apperr.BadRequest("要指定 app"))
		return
	}
	if app != "" && !ownsApp(c, me, app) {
		return
	}
	removed, err := a.jobs.CleanupInstances(c.Request.Context(), app)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "清理了离线的执行器实例", "app", app, "removed", removed)
	respond.OK(c, gin.H{"removed": removed})
}

// GET /api/v1/jobs?app=&keyword=&enabled=&page=&pageSize=：任务列表。普通用户只看到勾给它的应用。
func (a *API) listJobs(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	items, total, err := a.jobs.List(c.Request.Context(), jobs.Filter{
		App:      strings.TrimSpace(c.Query("app")),
		Apps:     auth.Admin(c).Scope(),
		Keyword:  strings.TrimSpace(c.Query("keyword")),
		Enabled:  queryBool(c, "enabled"),
		Page:     page,
		PageSize: size,
	})
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// GET /api/v1/jobs/:id：一个任务的详情。
func (a *API) getJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	respond.OK(c, view)
}

// POST /api/v1/jobs：在页面上登记一个任务。
func (a *API) createJob(c *gin.Context) {
	var req jobs.CreateRequest
	if !respond.Bind(c, &req) {
		return
	}
	if !ownsApp(c, auth.Admin(c), req.App) {
		return
	}
	view, err := a.jobs.Create(c.Request.Context(), req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "登记了任务", "app", view.App, "name", view.Name)
	respond.OK(c, view)
}

// PUT /api/v1/jobs/:id：改任务的设置。请求体里给了的项被改成给定的值，没给的不动；
// 给的值和代码里声明的相同，这一项就不算「页面上改过的」。
func (a *API) updateJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req model.JobOverrides
	if !respond.Bind(c, &req) {
		return
	}
	if _, ok := a.ownsJob(c, id); !ok {
		return
	}
	view, err := a.jobs.Update(c.Request.Context(), id, req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "改了任务的设置", "app", view.App, "name", view.Name, "changed", strings.Join(req.Changed(), ","))
	respond.OK(c, view)
}

// DELETE /api/v1/jobs/:id：删除任务。正在执行的那一次不打断。
func (a *API) deleteJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	if err := a.jobs.Delete(c.Request.Context(), id); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "删除了任务", "app", view.App, "name", view.Name)
	respond.OK(c, nil)
}

type enabledRequest struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

// PUT /api/v1/jobs/:id/enabled：启用或停用任务。停用时排着队还没执行的执行作废。
func (a *API) setEnabled(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req enabledRequest
	if !respond.Bind(c, &req) {
		return
	}
	if _, ok := a.ownsJob(c, id); !ok {
		return
	}
	view, err := a.jobs.SetEnabled(c.Request.Context(), id, *req.Enabled)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "改了任务的启停", "app", view.App, "name", view.Name, "enabled", view.Enabled)
	respond.OK(c, view)
}

// POST /api/v1/jobs/:id/revert：撤掉页面上改过的设置，回到代码里声明的设置。
func (a *API) revertJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	if _, ok := a.ownsJob(c, id); !ok {
		return
	}
	view, err := a.jobs.Revert(c.Request.Context(), id)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "任务恢复了代码里的设置", "app", view.App, "name", view.Name)
	respond.OK(c, view)
}

type runRequest struct {
	Param *string `json:"param"` // 只对这一次执行生效的参数；不给就用任务自己的
}

// POST /api/v1/jobs/:id/run：立即执行一次。执行先登记下来，由调度主实例发给执行器；返回登记下的这次执行。
func (a *API) triggerJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req runRequest
	if !bindOptional(c, &req) {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	run, err := a.jobs.TriggerNow(c.Request.Context(), id, auth.Admin(c).Username, req.Param)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "执行了任务", "app", view.App, "name", view.Name, "run", run.ID)
	respond.OK(c, runs.ViewOf(run))
}

// GET /api/v1/runs?jobId=&app=&jobName=&status=&trigger=&from=&to=&page=&pageSize=：执行记录，新的在前。
// from、to 限定触发时刻的范围（RFC 3339：from 含、to 不含），可以只给一个。
func (a *API) listRuns(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	f, ok := a.runsFilter(c)
	if !ok {
		return
	}
	f.Page, f.PageSize = page, size
	items, total, err := a.runs.List(c.Request.Context(), f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// GET /api/v1/runs/:runId：一次执行的详情。
func (a *API) getRun(c *gin.Context) {
	if _, ok := a.ownsRun(c); !ok {
		return
	}
	view, err := a.runs.GetView(c.Request.Context(), c.Param("runId"))
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

type logView struct {
	Seq     uint64     `json:"seq"` // 行号，取「某一行之后的日志」时拿它当游标
	At      model.Time `json:"at"`
	Level   string     `json:"level"`
	Message string     `json:"message"`
}

type logsResponse struct {
	Items []logView `json:"items"`
	Next  uint64    `json:"next"` // 可能还有没取完的：下一批从行号比它大的开始取；0 是已经取完
}

// GET /api/v1/runs/:runId/logs?after=&limit=：一次执行的日志，按写入顺序。after 是上一次取到的最后一行的行号。
func (a *API) runLogs(c *gin.Context) {
	after, err := strconv.ParseUint(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil {
		respond.Fail(c, nil, apperr.BadRequest("after 要是非负整数"))
		return
	}
	limit := 500
	if v := c.Query("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 5000 {
			respond.Fail(c, nil, apperr.BadRequest("limit 要是 1 到 5000 的整数"))
			return
		}
	}
	if _, ok := a.ownsRun(c); !ok {
		return
	}
	rows, err := a.runs.Logs(c.Request.Context(), c.Param("runId"), runs.LogFilter{After: after, Limit: limit})
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	items := make([]logView, 0, len(rows))
	for _, r := range rows {
		items = append(items, logView{Seq: r.Seq, At: r.At, Level: r.Level, Message: r.Message})
	}
	var next uint64
	if len(rows) == limit {
		next = rows[len(rows)-1].Seq
	}
	respond.OK(c, logsResponse{Items: items, Next: next})
}

type killRequest struct {
	Reason string `json:"reason"`
}

// POST /api/v1/runs/:runId/kill：人工终止一次还没结束的执行。已经结束的原样返回。
func (a *API) killRun(c *gin.Context) {
	var req killRequest
	if !bindOptional(c, &req) {
		return
	}
	if _, ok := a.ownsRun(c); !ok {
		return
	}
	admin := auth.Admin(c)
	reason := "管理员 " + admin.Username + " 终止"
	if r := strings.TrimSpace(req.Reason); r != "" {
		reason += "：" + r
	}
	run, err := a.runs.Kill(c.Request.Context(), c.Param("runId"), reason)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	a.audit(c, "终止了执行", "app", run.App, "name", run.JobName, "run", run.ID)
	respond.OK(c, runs.ViewOf(run))
}

// auditLabels 是操作记录里补充说明各栏的名字。
var auditLabels = map[string]string{
	"app": "应用", "name": "任务", "address": "地址", "removed": "移除", "changed": "改了什么", "enabled": "启用",
	"run": "执行编号", "channel": "渠道", "runs": "次数", "lines": "行数", "from": "开始", "to": "结束",
	"jobName": "任务名", "status": "状态", "trigger": "触发方式", "userName": "用户", "role": "角色",
}

// audit 记一条操作：谁、从哪个地址、做了什么、对谁做的。写进应用日志，也写进操作记录（页面上能查到，留 90 天）。
// kv 是成对的补充说明。
func (a *API) audit(c *gin.Context, what string, kv ...any) {
	admin := auth.Admin(c)
	if admin == nil {
		return
	}
	a.log.Info(what, append([]any{"user", admin.Username, "ip", c.ClientIP()}, kv...)...)
	var detail strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		if detail.Len() > 0 {
			detail.WriteString("，")
		}
		key, _ := kv[i].(string)
		fmt.Fprintf(&detail, "%s：%v", auditLabels[key], kv[i+1])
	}
	a.record(admin, what, detail.String(), c.ClientIP())
}

// record 把一条操作写进操作记录：登录这种还没进到接口上下文里的操作直接调它。写不进去不影响操作本身。
func (a *API) record(admin *model.Admin, what, detail, ip string) {
	if a.records != nil {
		a.records.Record(context.Background(), admin.ID, admin.Username, what, detail, ip)
	}
}

// paging 读 page 和 pageSize；不合法的直接回 400。
func paging(c *gin.Context) (page, size int, ok bool) {
	var err error
	if page, err = strconv.Atoi(c.DefaultQuery("page", "1")); err != nil || page < 1 || page > 100000 {
		respond.Fail(c, nil, apperr.BadRequest("page 要是正整数"))
		return 0, 0, false
	}
	if size, err = strconv.Atoi(c.DefaultQuery("pageSize", "20")); err != nil || size < 1 || size > 200 {
		respond.Fail(c, nil, apperr.BadRequest("pageSize 要是 1 到 200 的整数"))
		return 0, 0, false
	}
	return page, size, true
}

// jobIDParam 读地址里的任务编号；不合法的直接回 400。
func jobIDParam(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		respond.Fail(c, nil, apperr.BadRequest("任务编号不合法"))
		return 0, false
	}
	return id, true
}

// bindOptional 读可以没有的 JSON 请求体；请求体是空的就当没给。
func bindOptional(c *gin.Context, v any) bool {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return true
	}
	return respond.Bind(c, v)
}

// queryBool 读 true/false 形式的查询参数；没给或者写得不认识返回 nil（不限）。
func queryBool(c *gin.Context, key string) *bool {
	switch strings.ToLower(strings.TrimSpace(c.Query(key))) {
	case "1", "true", "yes", "on":
		v := true
		return &v
	case "0", "false", "no", "off":
		v := false
		return &v
	}
	return nil
}

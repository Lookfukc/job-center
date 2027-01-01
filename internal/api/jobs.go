package api

import (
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

// listResponse 是分页列表的响应：当前页的条目、符合条件的总数、页码和每页条数。
type listResponse struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"pageSize"`
}

// GET /api/v1/apps：应用列表，包含每个应用的在线实例数和任务数；普通用户只能看到被授权的应用。
func (a *API) listApps(c *gin.Context) {
	items, err := a.jobs.Apps(c.Request.Context())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, visible(auth.Admin(c), items, func(v jobs.AppView) string { return v.App }))
}

// GET /api/v1/instances?app=&live=：执行器实例列表，按最近心跳时间倒序；
// app 指定应用；live=true 只列在线实例。
func (a *API) listInstances(c *gin.Context) {
	live := queryBool(c, "live")
	items, err := a.jobs.Instances(c.Request.Context(), strings.TrimSpace(c.Query("app")), live != nil && *live)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, visible(auth.Admin(c), items, func(v jobs.InstanceView) string { return v.App }))
}

// GET /api/v1/reported?app=：应用在线执行器上报的任务清单，并标明哪些已注册。
func (a *API) listReported(c *gin.Context) {
	app := strings.TrimSpace(c.Query("app"))
	if app == "" {
		respond.Fail(c, nil, apperr.BadRequest("缺少 app"))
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

// DELETE /api/v1/instances?app=&address=：移除一个离线实例。
// 在线实例返回 409：其下一次心跳会重新注册，必须先停止执行器。
func (a *API) removeInstance(c *gin.Context) {
	app, address := strings.TrimSpace(c.Query("app")), strings.TrimSpace(c.Query("address"))
	if app == "" || address == "" {
		respond.Fail(c, nil, apperr.BadRequest("缺少 app 和 address"))
		return
	}
	if !ownsApp(c, auth.Admin(c), app) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleExecutor, Operation: model.OpRemove, Description: "移除执行器实例 " + address, Params: map[string]any{"app": app, "address": address}})
	if err := a.jobs.RemoveInstance(c.Request.Context(), app, address); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

type cleanupRequest struct {
	App string `json:"app"` // 指定时只清理该应用
}

// POST /api/v1/instances/cleanup：移除全部离线实例，返回 { removed: 移除数量 }。任务和执行记录不受影响。
// 普通用户必须指定 app，且只能清理被授权的应用。
func (a *API) cleanupInstances(c *gin.Context) {
	var req cleanupRequest
	if !bindOptional(c, &req) {
		return
	}
	app := strings.TrimSpace(req.App)
	me := auth.Admin(c)
	if app == "" && !me.IsAdmin() {
		respond.Fail(c, nil, apperr.BadRequest("缺少 app"))
		return
	}
	if app != "" && !ownsApp(c, me, app) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleExecutor, Operation: model.OpCleanup, Description: "清理离线实例", Params: map[string]any{"app": app}})
	removed, err := a.jobs.CleanupInstances(c.Request.Context(), app)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, gin.H{"removed": removed})
}

// GET /api/v1/jobs?app=&keyword=&enabled=&page=&pageSize=：任务列表；普通用户只能看到被授权的应用。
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

// GET /api/v1/jobs/:id：任务详情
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

// POST /api/v1/jobs：在控制台创建任务。
func (a *API) createJob(c *gin.Context) {
	var req jobs.CreateRequest
	if !respond.Bind(c, &req) {
		return
	}
	if !ownsApp(c, auth.Admin(c), req.App) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpCreate, Description: "创建任务 " + req.App + "/" + req.Name, Params: req})
	view, err := a.jobs.Create(c.Request.Context(), req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

// PUT /api/v1/jobs/:id：修改任务设置。请求体中提供的项更新为指定值，未提供的项保持不变；
// 给出的值与代码中声明的值相同时，该项不计入「已修改」。depMode、upstream 给出时按给出的值修改：
// 代码中声明的任务提交的依赖与声明不同时，此后不再随代码中的声明变化；revertUpstream 为真时恢复代码中声明的依赖。
func (a *API) updateJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req jobs.UpdateRequest
	if !respond.Bind(c, &req) {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpUpdate, Description: "修改任务 " + view.App + "/" + view.Name, Params: req})
	var err error
	if view, err = a.jobs.Update(c.Request.Context(), id, req); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

// DELETE /api/v1/jobs/:id：删除任务，不影响正在进行的执行。
func (a *API) deleteJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpDelete, Description: "删除任务 " + view.App + "/" + view.Name})
	if err := a.jobs.Delete(c.Request.Context(), id); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, nil)
}

type enabledRequest struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

// PUT /api/v1/jobs/:id/enabled：启用或停用任务。停用时，排队中尚未执行的执行作废。
func (a *API) setEnabled(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req enabledRequest
	if !respond.Bind(c, &req) {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	operation, description := model.OpEnable, "启用任务 "
	if !*req.Enabled {
		operation, description = model.OpDisable, "停用任务 "
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: operation, Description: description + view.App + "/" + view.Name})
	var err error
	if view, err = a.jobs.SetEnabled(c.Request.Context(), id, *req.Enabled); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

// POST /api/v1/jobs/:id/revert：撤销在控制台修改的设置和上游依赖，恢复为代码中声明的值。
func (a *API) revertJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpRevert, Description: "恢复代码中的设置 " + view.App + "/" + view.Name})
	var err error
	if view, err = a.jobs.Revert(c.Request.Context(), id); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

type runRequest struct {
	Param *string `json:"param"` // 仅对本次执行生效的参数；未指定时使用任务的参数
	// WithDeps 为真时，本次执行成功后触发依赖它的下游任务；未提供或为假时不触发。
	WithDeps *bool `json:"withDeps"`
}

// POST /api/v1/jobs/:id/run：手动执行一次。接口创建执行记录，由调度主实例下发到执行器；返回创建的执行记录。
func (a *API) triggerJob(c *gin.Context) {
	id, ok := jobIDParam(c)
	if !ok {
		return
	}
	var req runRequest
	if !bindOptional(c, &req) {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpRun, Description: "手动执行任务", Params: map[string]any{"jobId": id, "param": req.Param, "withDeps": req.WithDeps != nil && *req.WithDeps}})
	view, ok := a.ownsJob(c, id)
	if !ok {
		return
	}
	a.operate(c, Entry{Module: model.ModuleJob, Operation: model.OpRun, Description: "手动执行任务 " + view.App + "/" + view.Name,
		Params: map[string]any{"jobId": id, "app": view.App, "jobName": view.Name, "param": req.Param, "withDeps": req.WithDeps != nil && *req.WithDeps}})
	run, err := a.jobs.TriggerNow(c.Request.Context(), id, auth.Admin(c).Username, req.Param, req.WithDeps != nil && *req.WithDeps)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, runs.ViewOf(run))
}

// GET /api/v1/runs?jobId=&app=&jobName=&status=&trigger=&from=&to=&page=&pageSize=：执行记录，按时间倒序；
// from、to 限定触发时刻的范围（RFC 3339，含 from、不含 to），可以只指定一个。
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

// GET /api/v1/runs/:runId：执行详情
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
	Seq     uint64     `json:"seq"` // 行号，读取某行之后的日志时作为游标
	At      model.Time `json:"at"`
	Level   string     `json:"level"`
	Message string     `json:"message"`
}

type logsResponse struct {
	Items []logView `json:"items"`
	Next  uint64    `json:"next"` // 可能还有未读取的日志：下一批从行号大于它的位置开始；0 表示已全部读取
}

// GET /api/v1/runs/:runId/logs?after=&limit=：一次执行的日志，按写入顺序；
// after 是上一次读取的最后一行的行号。
func (a *API) runLogs(c *gin.Context) {
	after, err := strconv.ParseUint(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil {
		respond.Fail(c, nil, apperr.BadRequest("after 必须是非负整数"))
		return
	}
	limit := 500
	if v := c.Query("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 5000 {
			respond.Fail(c, nil, apperr.BadRequest("limit 必须是 1 到 5000 的整数"))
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

// POST /api/v1/runs/:runId/kill：手动终止尚未结束的执行。已结束的执行按原值返回。
func (a *API) killRun(c *gin.Context) {
	var req killRequest
	if !bindOptional(c, &req) {
		return
	}
	run, ok := a.ownsRun(c)
	if !ok {
		return
	}
	admin := auth.Admin(c)
	reason := "管理员 " + admin.Username + " 终止"
	if r := strings.TrimSpace(req.Reason); r != "" {
		reason += "：" + r
	}
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpKill, Description: fmt.Sprintf("终止执行 #%s（%s/%s）", run.ID, run.App, run.JobName),
		Params: map[string]any{"runId": run.ID, "app": run.App, "jobName": run.JobName, "reason": req.Reason}})
	var err error
	if run, err = a.runs.Kill(c.Request.Context(), c.Param("runId"), reason); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, runs.ViewOf(run))
}

// paging 读取 page 和 pageSize；不合法时直接返回 400。
func paging(c *gin.Context) (page, size int, ok bool) {
	var err error
	if page, err = strconv.Atoi(c.DefaultQuery("page", "1")); err != nil || page < 1 || page > 100000 {
		respond.Fail(c, nil, apperr.BadRequest("page 必须是正整数"))
		return 0, 0, false
	}
	if size, err = strconv.Atoi(c.DefaultQuery("pageSize", "20")); err != nil || size < 1 || size > 200 {
		respond.Fail(c, nil, apperr.BadRequest("pageSize 必须是 1 到 200 的整数"))
		return 0, 0, false
	}
	return page, size, true
}

// jobIDParam 从路径读取任务编号；不合法时直接返回 400。
func jobIDParam(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		respond.Fail(c, nil, apperr.BadRequest("任务编号不合法"))
		return 0, false
	}
	return id, true
}

// bindOptional 读取可选的 JSON 请求体；请求体为空时视为未提供。
func bindOptional(c *gin.Context, v any) bool {
	if c.Request.Body == nil || c.Request.ContentLength == 0 {
		return true
	}
	return respond.Bind(c, v)
}

// queryBool 读取 true/false 形式的查询参数；未提供或无法识别时返回 nil（表示不限制）。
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

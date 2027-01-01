package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// statsRoute 是执行统计接口。概览和报表都调用该接口，因此持有概览或报表任一「查看」权限即可调用。
const statsRoute = "GET /stats/runs"

// permRoutes 记录各接口所需的权限：请求方法加路由模板 → 权限编号。
// 未列出的接口（登录、修改自身密码、系统信息、应用列表）登录后即可调用。
var permRoutes = map[string]string{
	"GET /instances":          model.PermExecutorsView,
	"DELETE /instances":       model.PermExecutorsCleanup,
	"POST /instances/cleanup": model.PermExecutorsCleanup,
	"GET /reported":           model.PermExecutorsView,

	"GET /jobs":             model.PermJobsView,
	"POST /jobs":            model.PermJobsCreate,
	"GET /jobs/:id":         model.PermJobsView,
	"PUT /jobs/:id":         model.PermJobsUpdate,
	"DELETE /jobs/:id":      model.PermJobsDelete,
	"PUT /jobs/:id/enabled": model.PermJobsEnable,
	"POST /jobs/:id/revert": model.PermJobsUpdate,
	"POST /jobs/:id/run":    model.PermJobsRun,

	"GET /runs":                model.PermRunsView,
	"GET /runs/:runId":         model.PermRunsView,
	"GET /runs/:runId/logs":    model.PermRunsView,
	"GET /runs/:runId/log.txt": model.PermRunsDownloadLog,
	"POST /runs/:runId/kill":   model.PermRunsKill,
	"GET /logs/export":         model.PermRunsExport,
	"POST /runs/delete":        model.PermRunsDelete,
	"POST /runs/clear":         model.PermRunsDelete,

	"GET /report/schedule": model.PermReportView,
	"PUT /report/schedule": model.PermReportSchedule,
	"POST /report/send":    model.PermReportSchedule,

	"GET /alerts/settings":       model.PermAlertSettingsView,
	"PUT /alerts/settings":       model.PermAlertSettingsUpdate,
	"POST /alerts/test":          model.PermAlertSettingsTest,
	"GET /alerts/events":         model.PermAlertsView,
	"POST /alerts/events/delete": model.PermAlertsDelete,
	"POST /alerts/events/clear":  model.PermAlertsDelete,

	"GET /apps/:app/dependencies": model.PermDependenciesView,

	"GET /operation-logs": model.PermAuditView,

	// 概览和报表都调用该接口：持有概览或报表任一「查看」权限即可，下方单独判断。
	"GET /stats/runs": model.PermReportView,
}

// requirePerm 按请求的接口检查当前登录用户是否拥有对应权限。控制台的按钮按同一份权限数据显示，
// 本中间件用于拦截直接调用接口的请求。
func (a *API) requirePerm() gin.HandlerFunc {
	return func(c *gin.Context) {
		// FullPath 包含路由组前缀（/api/v1/jobs），表中记录的是组内路径。
		route := c.Request.Method + " " + strings.TrimPrefix(c.FullPath(), "/api/v1")
		perm := permRoutes[route]
		if perm == "" {
			c.Next()
			return
		}
		admin := auth.Admin(c)
		allowed := admin.Can(perm)
		if !allowed && route == statsRoute {
			allowed = admin.Can(model.PermOverviewView)
		}
		if allowed {
			c.Next()
			return
		}
		respond.Fail(c, nil, apperr.New(http.StatusForbidden, "没有权限：%s", model.PermTitle(perm)))
		c.Abort()
	}
}

// requireAdmin 只允许管理员访问。
func requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !auth.Admin(c).IsAdmin() {
			respond.Fail(c, nil, apperr.New(http.StatusForbidden, "仅管理员可管理用户"))
			c.Abort()
			return
		}
		c.Next()
	}
}

// denyApp 在当前用户无权访问该应用时返回 403。
func denyApp(c *gin.Context, admin *model.Admin, app string) {
	respond.Fail(c, nil, apperr.New(http.StatusForbidden, "没有权限：应用 %s", app))
}

// ownsApp 判断当前用户是否有权访问该应用；无权时已返回错误响应。有权时把应用记在请求里，操作日志按它归属到应用。
func ownsApp(c *gin.Context, admin *model.Admin, app string) bool {
	if admin.SeesApp(app) {
		c.Set(appKey, app)
		return true
	}
	denyApp(c, admin, app)
	return false
}

// ownsJob 读取任务并确认当前用户有权访问其所属应用；读取失败或无权时已返回错误响应。
func (a *API) ownsJob(c *gin.Context, id uint64) (jobs.View, bool) {
	view, err := a.jobs.Get(c.Request.Context(), id)
	if err != nil {
		respond.Fail(c, a.log, err)
		return jobs.View{}, false
	}
	if !ownsApp(c, auth.Admin(c), view.App) {
		return jobs.View{}, false
	}
	return view, true
}

// ownsRun 与 ownsJob 相同，针对一次执行。
func (a *API) ownsRun(c *gin.Context) (*model.JobRun, bool) {
	run, err := a.runs.Get(c.Request.Context(), c.Param("runId"))
	if err != nil {
		respond.Fail(c, a.log, err)
		return nil, false
	}
	if !ownsApp(c, auth.Admin(c), run.App) {
		return nil, false
	}
	return run, true
}

// visible 只保留当前用户有权访问的应用的项。
func visible[T any](admin *model.Admin, items []T, appOf func(T) string) []T {
	if admin.IsAdmin() {
		return items
	}
	out := make([]T, 0, len(items))
	for _, it := range items {
		if admin.SeesApp(appOf(it)) {
			out = append(out, it)
		}
	}
	return out
}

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

// statsRoute 是执行统计的接口。概览和报表都调它，所以两个页面的「查看」任有一个就能调。
const statsRoute = "GET /stats/runs"

// permRoutes 是各个接口要哪项功能：请求方法加路由模板 → 功能的编号。没列在这里的接口（登录、改自己的密码、系统信息、应用一览）登录了就能调。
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

	"GET /alerts/settings": model.PermAlertSettingsView,
	"PUT /alerts/settings": model.PermAlertSettingsUpdate,
	"POST /alerts/test":    model.PermAlertSettingsTest,
	"GET /alerts/events":   model.PermAlertsView,

	"GET /audit": model.PermAuditView,

	// 概览和报表都调它：两个页面的「查看」任有一个就行，下面单独判
	"GET /stats/runs": model.PermReportView,
}

// requirePerm 按这次请求的接口，查当前登录的账号有没有对应的功能。页面上的按钮是按同一份勾选显示的，
// 这里是给直接调接口的请求兜底。
func (a *API) requirePerm() gin.HandlerFunc {
	return func(c *gin.Context) {
		// FullPath 带着组的前缀（/api/v1/jobs），表里写的是组里的路径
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

// requireAdmin 只让管理员过去。
func requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !auth.Admin(c).IsAdmin() {
			respond.Fail(c, nil, apperr.New(http.StatusForbidden, "只有管理员能管理用户"))
			c.Abort()
			return
		}
		c.Next()
	}
}

// denyApp 在当前账号看不到这个应用时回 403。
func denyApp(c *gin.Context, admin *model.Admin, app string) {
	respond.Fail(c, nil, apperr.New(http.StatusForbidden, "没有权限看应用 %s", app))
}

// ownsApp 说明当前账号能不能看这个应用；不能时已经回过错了。
func ownsApp(c *gin.Context, admin *model.Admin, app string) bool {
	if admin.SeesApp(app) {
		return true
	}
	denyApp(c, admin, app)
	return false
}

// ownsJob 取出这个任务，并确认当前账号能看它所在的应用；取不到或者不能看时已经回过错了。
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

// ownsRun 同 ownsJob，对一次执行。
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

// visible 只留当前账号能看的应用的那几项。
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

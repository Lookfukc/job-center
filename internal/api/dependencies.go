package api

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/apps/:app/dependencies：应用的依赖图，只返回有依赖关系的任务。
// { nodes: [{ jobId, name, title, enabled, missing, cron, lastStatus, lastRunId }], edges: [{ from, to, mode }] }：
// from 是上游任务编号，to 是下游任务编号，mode 是下游任务的依赖触发方式（all、any）。
// 所需权限由 requirePerm 按路由表检查（与「任务 · 查看」相同），普通用户只能查看被授权的应用。
func (a *API) appDependencies(c *gin.Context) {
	app := strings.TrimSpace(c.Param("app"))
	if !model.ValidJobName(app) {
		respond.Fail(c, nil, apperr.BadRequest("应用名不合法：%s", model.NameRule))
		return
	}
	if !ownsApp(c, auth.Admin(c), app) {
		return
	}
	graph, err := a.jobs.DependencyGraph(c.Request.Context(), app)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, graph)
}

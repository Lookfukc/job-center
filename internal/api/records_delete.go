package api

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// maxDeleteIDs 是「删除所选」一次最多提交的编号数。
const maxDeleteIDs = 500

// runIDsRequest 是删除所选执行记录的请求体。
type runIDsRequest struct {
	IDs []string `json:"ids"`
}

// alertIDsRequest 是删除所选告警记录的请求体。
type alertIDsRequest struct {
	IDs []int64 `json:"ids"`
}

// deleteResult 是删除所选执行记录、删除或清空告警记录的响应：删除的条数。
type deleteResult struct {
	Deleted int64 `json:"deleted"`
}

// clearRunsResult 是清空执行记录的响应：删除的条数和因尚未结束而保留的条数。
type clearRunsResult struct {
	Deleted int64 `json:"deleted"`
	Skipped int64 `json:"skipped"`
}

// POST /api/v1/runs/delete：删除所选的执行及其日志，ids 为 1 到 500 个执行编号，其中任一执行尚未结束时整批不删除。
// 普通用户只能删除被授权应用的执行。
func (a *API) deleteRuns(c *gin.Context) {
	var req runIDsRequest
	if !respond.Bind(c, &req) {
		return
	}
	if n := len(req.IDs); n < 1 || n > maxDeleteIDs {
		respond.Fail(c, nil, apperr.BadRequest("ids 必须是 1 到 %d 个执行编号", maxDeleteIDs))
		return
	}
	ids := map[string]any{"ids": req.IDs}
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpDelete, Description: "删除执行记录", Params: ids})
	deleted, err := a.runs.Delete(c.Request.Context(), req.IDs, auth.Admin(c).Scope())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	ids["deleted"] = deleted
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpDelete, Description: fmt.Sprintf("删除执行记录：%d 条", deleted), Params: ids})
	respond.OK(c, deleteResult{Deleted: deleted})
}

// POST /api/v1/runs/clear：删除符合筛选条件的、已结束的执行及其日志。筛选条件与查询执行记录相同，
// 均可省略。待执行、执行中的执行不删除，其条数计入 skipped。普通用户只能删除被授权应用的执行。
func (a *API) clearRuns(c *gin.Context) {
	var in runs.FilterParams
	if !bindOptional(c, &in) {
		return
	}
	f, err := in.Filter()
	if err != nil {
		respond.Fail(c, nil, err)
		return
	}
	f.Apps = auth.Admin(c).Scope()
	params := specifiedParams(map[string]string{
		"app": in.App, "jobId": in.JobID, "jobName": in.JobName, "status": in.Status, "trigger": in.Trigger, "from": in.From, "to": in.To,
	})
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpCleanup, Description: "清空执行记录", Params: params})
	deleted, skipped, err := a.runs.Clear(c.Request.Context(), f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	params["deleted"], params["skipped"] = deleted, skipped
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpCleanup,
		Description: fmt.Sprintf("清空执行记录：删除 %d 条，保留 %d 条", deleted, skipped), Params: params})
	respond.OK(c, clearRunsResult{Deleted: deleted, Skipped: skipped})
}

// POST /api/v1/alerts/events/delete：删除所选的告警记录，ids 为 1 到 500 个编号。待发送的记录删除后不再发送。
// 普通用户只能删除被授权应用的告警，其它编号忽略。
func (a *API) deleteAlertEvents(c *gin.Context) {
	var req alertIDsRequest
	if !respond.Bind(c, &req) {
		return
	}
	if n := len(req.IDs); n < 1 || n > maxDeleteIDs {
		respond.Fail(c, nil, apperr.BadRequest("ids 必须是 1 到 %d 个编号", maxDeleteIDs))
		return
	}
	ids := map[string]any{"ids": req.IDs}
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpDelete, Description: "删除告警记录", Params: ids})
	deleted, err := a.alerts.DeleteEvents(c.Request.Context(), req.IDs, auth.Admin(c).Scope())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	ids["deleted"] = deleted
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpDelete, Description: fmt.Sprintf("删除告警记录：%d 条", deleted), Params: ids})
	respond.OK(c, deleteResult{Deleted: deleted})
}

// POST /api/v1/alerts/events/clear：删除符合筛选条件的全部告警记录。筛选条件与查询告警记录相同，均可省略。
// 待发送的记录删除后不再发送。普通用户只删除被授权应用的告警。
func (a *API) clearAlertEvents(c *gin.Context) {
	var in alert.EventFilterParams
	if !bindOptional(c, &in) {
		return
	}
	f, err := in.Filter()
	if err != nil {
		respond.Fail(c, nil, err)
		return
	}
	f.Apps = auth.Admin(c).Scope()
	params := specifiedParams(map[string]string{"status": in.Status, "kind": in.Kind, "from": in.From, "to": in.To})
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpCleanup, Description: "清空告警记录", Params: params})
	deleted, err := a.alerts.ClearEvents(c.Request.Context(), f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	params["deleted"] = deleted
	a.operate(c, Entry{Module: model.ModuleAlert, Operation: model.OpCleanup, Description: fmt.Sprintf("清空告警记录：%d 条", deleted), Params: params})
	respond.OK(c, deleteResult{Deleted: deleted})
}

// specifiedParams 返回筛选条件中已指定的项（去除两端空白后非空），供操作日志记录。
func specifiedParams(items map[string]string) map[string]any {
	m := make(map[string]any, len(items))
	for k, v := range items {
		if v = strings.TrimSpace(v); v != "" {
			m[k] = v
		}
	}
	return m
}

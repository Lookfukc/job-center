package api

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

type heartbeatResponse struct {
	// 建议的心跳间隔（秒）；超过三倍间隔未上报时，中心将实例判定为离线。
	HeartbeatSec int        `json:"heartbeatSec"`
	ServerTime   model.Time `json:"serverTime"`
	// 中心的版本号（如 0.7.1；开发构建为 dev），执行器据此判断中心是否支持自己在用的功能，如代码中声明任务依赖（须 0.7.1 及以上）。
	Version string `json:"version"`
}

// POST /api/v1/executor/heartbeat：执行器上报心跳，并附带其承载的任务清单。
// 应用在线执行器上报的任务清单发生变化时（代码中新增、删除任务，修改设置或声明的上游依赖），中心在此同步。
func (a *API) executorHeartbeat(c *gin.Context) {
	var req jobs.HeartbeatRequest
	if !respond.Bind(c, &req) {
		return
	}
	if err := a.jobs.Heartbeat(c.Request.Context(), req); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, heartbeatResponse{HeartbeatSec: int(jobs.LiveAfter / 3 / 1e9), ServerTime: model.Now(), Version: a.version})
}

type reportResponse struct {
	Applied bool   `json:"applied"` // 中心是否采纳本次上报：已结束的执行不采纳
	Status  string `json:"status"`
}

// POST /api/v1/executor/runs/:runId/report：执行器上报一次执行的结果（成功或失败），可附带最后一批日志。
func (a *API) executorReport(c *gin.Context) {
	var req runs.ReportRequest
	if !respond.Bind(c, &req) {
		return
	}
	run, applied, err := a.runs.Report(c.Request.Context(), c.Param("runId"), req)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, reportResponse{Applied: applied, Status: run.Status})
}

type executorLogsRequest struct {
	Lines []runs.LogLine `json:"lines"`
}

type executorLogsResponse struct {
	Accepted int  `json:"accepted"` // 保存的行数
	Dropped  bool `json:"dropped"`  // 有行因超过保存上限而未保存
}

// POST /api/v1/executor/runs/:runId/logs：执行器分批上报一次执行的日志。
func (a *API) executorLogs(c *gin.Context) {
	var req executorLogsRequest
	if !respond.Bind(c, &req) {
		return
	}
	accepted, dropped, err := a.runs.AppendLogs(c.Request.Context(), c.Param("runId"), req.Lines)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, executorLogsResponse{Accepted: accepted, Dropped: dropped})
}

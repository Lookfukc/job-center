package api

import (
	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

type heartbeatResponse struct {
	HeartbeatSec int        `json:"heartbeatSec"` // 建议多久报一次心跳；超过三倍没报，中心就当这个实例下线了
	ServerTime   model.Time `json:"serverTime"`
}

// POST /api/v1/executor/heartbeat：执行器报心跳，带上它承载的任务清单。
// 应用在线的执行器上报的任务清单变了（代码里加了任务、删了任务、改了设置），中心在这里跟上。
func (a *API) executorHeartbeat(c *gin.Context) {
	var req jobs.HeartbeatRequest
	if !respond.Bind(c, &req) {
		return
	}
	if err := a.jobs.Heartbeat(c.Request.Context(), req); err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, heartbeatResponse{HeartbeatSec: int(jobs.LiveAfter / 3 / 1e9), ServerTime: model.Now()})
}

type reportResponse struct {
	Applied bool   `json:"applied"` // 中心有没有采纳这次上报：已经结束的执行不采纳
	Status  string `json:"status"`
}

// POST /api/v1/executor/runs/:runId/report：执行器报一次执行的结果（成功或失败），可以带上最后一批日志。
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
	Accepted int  `json:"accepted"` // 保存了多少行
	Dropped  bool `json:"dropped"`  // 有行因为超过保存上限没有保存
}

// POST /api/v1/executor/runs/:runId/logs：执行器分批推上来一次执行的日志。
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

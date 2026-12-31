package api

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/report"
	"github.com/Lookfukc/job-center/internal/respond"
)

// reportService 按请求创建报表定时发送服务。服务本身不保存状态，设置与发送记录都在数据库中；
// 后台的定时发送由启动时创建的另一个实例负责。
func (a *API) reportService() *report.Service {
	return report.New(a.db, a.log, a.runs, a.alerts)
}

// GET /api/v1/report/schedule：读取报表定时发送的设置与发送状态。
func (a *API) reportSchedule(c *gin.Context) {
	view, err := a.reportService().View(c.Request.Context())
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, view)
}

// PUT /api/v1/report/schedule：保存报表定时发送的设置，整体替换。应用范围中的每个应用须在当前用户的权限之内。
func (a *API) saveReportSchedule(c *gin.Context) {
	var in report.Settings
	if !respond.Bind(c, &in) {
		return
	}
	admin := auth.Admin(c)
	for _, app := range in.Apps {
		// 空项交由校验报错
		if app = strings.TrimSpace(app); app != "" && !admin.SeesApp(app) {
			denyApp(c, admin, app)
			return
		}
	}
	entry := Entry{Module: model.ModuleReport, Operation: model.OpUpdate, Description: "修改报表定时发送", Params: in}
	a.operate(c, entry)
	view, err := a.reportService().Save(c.Request.Context(), in)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	entry.Params = view
	a.operate(c, entry)
	respond.OK(c, view)
}

// reportSendResponse 是「立即发送」的响应：主题、收件人和失败原因。
type reportSendResponse struct {
	Subject    string   `json:"subject"`
	Recipients []string `json:"recipients"`
	Error      string   `json:"error"` // 失败原因；成功时为空
}

// POST /api/v1/report/send：立即发送一封报表邮件，不论设置是否启用。发送失败也返回 200，原因在 error 中。
func (a *API) sendReport(c *gin.Context) {
	entry := Entry{Module: model.ModuleReport, Operation: model.OpSend, Description: "立即发送报表邮件"}
	a.operate(c, entry)
	res := a.reportService().SendNow(c.Request.Context())
	recipients := res.Recipients
	if recipients == nil {
		recipients = []string{}
	}
	entry.Params = map[string]any{"subject": res.Subject, "recipients": recipients}
	if res.Err != nil {
		// 失败原因均为面向使用者的说明（渠道未配置、SMTP 拒绝等），写入响应和操作日志
		c.Set(respond.KeyMsg, res.Err.Error())
		entry.Params = map[string]any{"subject": res.Subject, "recipients": recipients, "error": res.Err.Error()}
	}
	a.operate(c, entry)
	respond.OK(c, reportSendResponse{Subject: res.Subject, Recipients: recipients, Error: errText(res.Err)})
}

// errText 返回错误的说明；err 为空时为空。
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

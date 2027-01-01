package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/audit"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
)

// GET /api/v1/operation-logs?userName=&module=&operation=&status=&keyword=&ip=&from=&to=&page=&pageSize=：
// 操作日志，按时间倒序；
// userName、module、operation、status（响应码）、ip 精确匹配；keyword 匹配说明和请求路径；
// from、to 限定时刻范围（RFC 3339，含 from、不含 to），可以只指定一个。
func (a *API) listOperationLogs(c *gin.Context) {
	page, size, ok := paging(c)
	if !ok {
		return
	}
	f := audit.Filter{
		UserName:  strings.TrimSpace(c.Query("userName")),
		Module:    strings.TrimSpace(c.Query("module")),
		Operation: strings.TrimSpace(c.Query("operation")),
		Keyword:   strings.TrimSpace(c.Query("keyword")),
		IP:        strings.TrimSpace(c.Query("ip")),
		Page:      page,
		PageSize:  size,
	}
	if f.Status, ok = queryInt(c, "status"); !ok {
		return
	}
	if f.From, ok = queryTime(c, "from"); !ok {
		return
	}
	if f.To, ok = queryTime(c, "to"); !ok {
		return
	}
	f.Apps = auth.Admin(c).Scope() // 普通用户只看被授权应用上的操作
	if a.records == nil {
		respond.OK(c, listResponse{})
		return
	}
	items, total, err := a.records.List(c.Request.Context(), f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, listResponse{Items: items, Total: total, Page: page, PageSize: size})
}

// Entry 是接口记录操作日志时提供的内容。操作人、响应码和耗时在请求结束时自动补充。
type Entry struct {
	Module      string
	Operation   string
	Description string // 一句话说明，如「创建用户 ops」
	Params      any    // 请求参数；密码、密钥等字段需预先脱敏

	// 登录接口尚无登录态，操作人从此字段获取。
	UserID   uint64
	UserName string
}

// operKey 是操作日志在请求上下文中的键。
const operKey = "job-center.operation"

// clip 把文本截到最多 n 个字符：写进日志和操作记录的用户输入不能想多长就多长。
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// appKey 是请求所涉及的应用在请求上下文中的键：接口确认了当前用户有权访问某个应用时记下，操作日志按它归属到应用。
const appKey = "job-center.app"

// operate 记录一条操作日志。在执行实际操作前调用：是否成功、耗时在请求结束时补充。
// 同一请求内调用两次时，后一次为准（首次记录概要，成功后补充名称）。
func (a *API) operate(c *gin.Context, e Entry) {
	if a.records == nil {
		return
	}
	row := &model.OperationLog{
		Module: e.Module, Operation: e.Operation, Description: e.Description, App: c.GetString(appKey),
		Method: c.Request.Method, Path: c.Request.URL.Path, IP: c.ClientIP(), Status: http.StatusOK, Created: model.Now(),
	}
	if admin := auth.Admin(c); admin != nil {
		row.UserID, row.UserName = admin.ID, admin.Username
	} else {
		row.UserID, row.UserName = e.UserID, e.UserName
	}
	if e.Params != nil {
		if b, err := json.Marshal(e.Params); err == nil {
			row.Params = string(b)
		}
	}
	c.Set(operKey, row)
}

// operationRoutes 记录哪些接口记录操作日志及其模块、操作：
// 请求方法加路由模板（不带 /api/v1 前缀）→ 模块、操作、默认说明。
// 处理函数会用更具体的说明覆盖默认值（如附带任务名）；
// 未执行到该步骤即被拒绝的请求（参数不合法、无权限）也按此表记录。
// 未列出的接口（查询、执行器接入、刷新令牌）不记录。
var operationRoutes = map[string]struct{ module, operation, description string }{
	"POST /auth/login":   {model.ModuleAuth, model.OpLogin, "登录"},
	"PUT /auth/password": {model.ModuleAuth, model.OpPassword, "修改密码"},

	"POST /users":              {model.ModuleUser, model.OpCreate, "创建用户"},
	"PUT /users/:id":           {model.ModuleUser, model.OpUpdate, "修改用户"},
	"POST /users/:id/password": {model.ModuleUser, model.OpPassword, "重置密码"},
	"DELETE /users/:id":        {model.ModuleUser, model.OpDelete, "删除用户"},

	"POST /jobs":            {model.ModuleJob, model.OpCreate, "创建任务"},
	"PUT /jobs/:id":         {model.ModuleJob, model.OpUpdate, "修改任务"},
	"DELETE /jobs/:id":      {model.ModuleJob, model.OpDelete, "删除任务"},
	"PUT /jobs/:id/enabled": {model.ModuleJob, model.OpEnable, "修改任务的启用状态"},
	"POST /jobs/:id/revert": {model.ModuleJob, model.OpRevert, "恢复代码中的设置"},
	"POST /jobs/:id/run":    {model.ModuleJob, model.OpRun, "手动执行任务"},

	"POST /runs/:runId/kill":   {model.ModuleRun, model.OpKill, "终止执行"},
	"POST /runs/delete":        {model.ModuleRun, model.OpDelete, "删除执行记录"},
	"POST /runs/clear":         {model.ModuleRun, model.OpCleanup, "清空执行记录"},
	"GET /runs/:runId/log.txt": {model.ModuleRun, model.OpDownload, "下载执行日志"},
	"GET /logs/export":         {model.ModuleRun, model.OpExport, "导出执行日志"},

	"DELETE /instances":       {model.ModuleExecutor, model.OpRemove, "移除执行器实例"},
	"POST /instances/cleanup": {model.ModuleExecutor, model.OpCleanup, "清理离线实例"},

	"PUT /alerts/settings":       {model.ModuleAlert, model.OpUpdate, "保存告警设置"},
	"POST /alerts/test":          {model.ModuleAlert, model.OpTest, "发送测试消息"},
	"POST /alerts/events/delete": {model.ModuleAlert, model.OpDelete, "删除告警记录"},
	"POST /alerts/events/clear":  {model.ModuleAlert, model.OpCleanup, "清空告警记录"},

	"PUT /report/schedule": {model.ModuleReport, model.OpUpdate, "保存定时发送设置"},
	"POST /report/send":    {model.ModuleReport, model.OpSend, "立即发送报表"},
}

// operationLog 是路由中间件：请求结束时补全 a.operate 记录的条目（响应码、原因、耗时），
// 写入应用日志和数据库。
func (a *API) operationLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		v, ok := c.Get(operKey)
		if !ok {
			// 处理函数未记录（参数不合法、无权限，未执行到记录步骤）：接口需要记录的，按接口补记一条。
			// 未登录的请求不记录（登录接口自行记录），避免扫描请求大量写入日志。
			def, logged := operationRoutes[c.Request.Method+" "+strings.TrimPrefix(c.FullPath(), "/api/v1")]
			if !logged || auth.Admin(c) == nil {
				return
			}
			a.operate(c, Entry{Module: def.module, Operation: def.operation, Description: def.description})
			if v, ok = c.Get(operKey); !ok {
				return
			}
		}
		row := v.(*model.OperationLog)
		row.CostMs = time.Since(start).Milliseconds()
		if row.Status = c.Writer.Status(); row.Status == 0 {
			row.Status = http.StatusOK
		}
		row.Error = c.GetString(respond.KeyMsg)
		a.log.Info("操作日志", "user", row.UserName, "module", row.Module, "operation", row.Operation, "description", row.Description,
			"status", row.Status, "costMs", row.CostMs, "ip", row.IP)
		a.records.Save(context.Background(), row)
	}
}

// queryInt 读取整数查询参数；未提供时为 0，格式错误时直接返回 400。
func queryInt(c *gin.Context, key string) (int, bool) {
	v := strings.TrimSpace(c.Query(key))
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		respond.Fail(c, nil, apperr.BadRequest("%s 必须是整数", key))
		return 0, false
	}
	return n, true
}

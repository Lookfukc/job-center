// Package api 提供中心的全部 HTTP 接口：健康检查、控制台的登录与管理接口、执行器接入接口，
// 以及控制台静态文件。
//
// 控制台接口位于 /api/v1 下，需要登录；执行器接入接口位于 /api/v1/executor 下，使用执行器令牌鉴权。
// 路径中的 :id 是任务编号（十进制），:runId 是执行编号。
package api

import (
	"context"
	"crypto/subtle"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/audit"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/config"
	consoleui "github.com/Lookfukc/job-center/internal/console"
	"github.com/Lookfukc/job-center/internal/jobs"
	"github.com/Lookfukc/job-center/internal/metrics"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// ExecutorTokenHeader 是执行器令牌所在的请求头。
const ExecutorTokenHeader = "X-Job-Center-Token"

// API 汇集接口处理所需的配置和服务。
type API struct {
	cfg       *config.Config
	log       *slog.Logger
	version   string
	goVersion string
	db        *gorm.DB
	auth      *auth.Service
	jobs      *jobs.Service
	runs      *runs.Service
	settings  *apps.Service
	alerts    *alert.Service
	records   *audit.Service // 操作日志
	// Metrics 是 /metrics 暴露的指标；为 nil 时不注册该路径，也不统计请求。
	Metrics *metrics.Metrics
	started time.Time

	// Leader 报告当前实例是否为调度主实例；为 nil 时视为主实例。由调度器在接入时设置。
	Leader func() bool
}

// New 创建 API 实例。
func New(cfg *config.Config, log *slog.Logger, version string, db *gorm.DB, authSvc *auth.Service, jobSvc *jobs.Service, runSvc *runs.Service, settings *apps.Service, alertSvc *alert.Service, records *audit.Service) *API {
	return &API{
		cfg:       cfg,
		log:       log,
		version:   version,
		goVersion: runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		db:        db,
		auth:      authSvc,
		jobs:      jobSvc,
		runs:      runSvc,
		settings:  settings,
		alerts:    alertSvc,
		records:   records,
		started:   time.Now(),
	}
}

// Router 返回注册了全部路由的 gin 引擎。
func (a *API) Router() *gin.Engine {
	r := gin.New()
	// 接口不因多余或缺失的斜杠做重定向：重定向后的请求可能不再携带访问令牌，调用方会收到难以理解的 401。
	// /api/… 下的路径必须准确，否则返回 404。控制台路由不受影响，仍交给控制台处理。
	r.RedirectTrailingSlash = false
	// 不识别 X-Forwarded-For 等请求头：日志和登录记录中的来源地址一律取直连地址，
	// 部署在反向代理之后时相同。
	_ = r.SetTrustedProxies(nil)
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, rec any) {
		a.log.Error("接口处理异常", "method", c.Request.Method, "path", c.Request.URL.Path, "panic", rec, "stack", string(debug.Stack()))
		c.AbortWithStatusJSON(http.StatusInternalServerError, respond.Body{Code: http.StatusInternalServerError, Msg: "服务内部错误"})
	}))
	if a.log.Enabled(context.Background(), slog.LevelDebug) {
		r.Use(a.requestLog())
	}

	if a.Metrics != nil {
		r.Use(a.countRequests())
		r.GET("/metrics", gin.WrapH(a.Metrics)) // 供 Prometheus 抓取，无需登录
	}
	r.GET("/healthz", a.healthz)

	// operationLog 记录操作日志：调用过 a.operate 的请求在结束时补全字段并写入数据库。
	v1 := r.Group("/api/v1", a.limitBody(), a.operationLog())
	v1.POST("/auth/login", a.login)
	v1.POST("/auth/refresh", a.refresh)

	authed := v1.Group("", a.auth.Middleware(), a.requirePerm())
	authed.POST("/auth/logout", a.logout)
	authed.GET("/auth/profile", a.profile)
	authed.PUT("/auth/password", a.changePassword)
	authed.GET("/system/info", a.systemInfo)

	authed.GET("/apps", a.listApps)
	authed.GET("/instances", a.listInstances)
	authed.DELETE("/instances", a.removeInstance)
	authed.POST("/instances/cleanup", a.cleanupInstances)
	authed.GET("/reported", a.listReported)

	authed.GET("/jobs", a.listJobs)
	authed.POST("/jobs", a.createJob)
	authed.GET("/jobs/:id", a.getJob)
	authed.PUT("/jobs/:id", a.updateJob)
	authed.DELETE("/jobs/:id", a.deleteJob)
	authed.PUT("/jobs/:id/enabled", a.setEnabled)
	authed.POST("/jobs/:id/revert", a.revertJob)
	authed.POST("/jobs/:id/run", a.triggerJob)
	authed.GET("/apps/:app/dependencies", a.appDependencies) // 应用中任务之间的依赖关系

	authed.GET("/runs", a.listRuns)
	authed.GET("/runs/:runId", a.getRun)
	authed.GET("/runs/:runId/logs", a.runLogs)
	authed.GET("/runs/:runId/log.txt", a.downloadRunLog) // 下载一次执行的全部日志（文本文件）
	authed.POST("/runs/:runId/kill", a.killRun)
	authed.POST("/runs/delete", a.deleteRuns) // 删除选中的已结束的执行记录
	authed.POST("/runs/clear", a.clearRuns)   // 按条件清空已结束的执行记录
	authed.GET("/logs/export", a.exportLogs)  // 按条件和时间范围打包下载执行日志
	authed.GET("/stats/runs", a.runStats)     // 一段时间内的执行统计

	authed.GET("/report/schedule", a.reportSchedule)     // 报表定时发送的设置
	authed.PUT("/report/schedule", a.saveReportSchedule) // 保存设置
	authed.POST("/report/send", a.sendReport)            // 按已保存的设置立即发送一次

	authed.GET("/alerts/settings", a.alertSettings)
	authed.PUT("/alerts/settings", a.saveAlertSettings)
	authed.POST("/alerts/test", a.testAlertChannel) // 向指定渠道发送测试消息
	authed.GET("/alerts/events", a.alertEvents)     // 最近的告警
	authed.POST("/alerts/events/delete", a.deleteAlertEvents)
	authed.POST("/alerts/events/clear", a.clearAlertEvents)

	authed.GET("/operation-logs", a.listOperationLogs) // 操作日志

	// 用户管理接口仅管理员可访问。
	admin := authed.Group("/users", requireAdmin())
	admin.GET("", a.listUsers)
	admin.GET("/options", a.userOptions) // 全部用户的用户名和启用状态
	admin.GET("/:id", a.getUser)
	admin.POST("", a.createUser)
	admin.PUT("/:id", a.updateUser)
	admin.POST("/:id/password", a.resetPassword)
	admin.DELETE("/:id", a.deleteUser)

	// 执行器接入接口：使用执行器令牌鉴权，不经过用户登录态。
	exec := v1.Group("/executor", a.executorAuth())
	exec.POST("/heartbeat", a.executorHeartbeat)
	exec.POST("/runs/:runId/report", a.executorReport)
	exec.POST("/runs/:runId/logs", a.executorLogs)

	pages := consoleui.Handler()
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, respond.Body{Code: http.StatusNotFound, Msg: "接口不存在"})
			return
		}
		if pages == nil {
			c.String(http.StatusNotFound, "控制台未构建，接口位于 /api/v1 下，文档见 https://github.com/Lookfukc/job-center")
			return
		}
		// 执行到这里时 gin 已将状态码记为 404，控制台静态文件处理不会修改它，需要先改回 200。
		c.Status(http.StatusOK)
		pages.ServeHTTP(c.Writer, c.Request)
	})
	return r
}

// healthz 是健康检查接口：数据库可连接时返回 200。镜像健康检查和负载均衡使用该接口。
func (a *API) healthz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	pool, err := a.db.DB()
	if err == nil {
		err = pool.PingContext(ctx)
	}
	if err != nil {
		// 原因只写进日志：健康检查谁都能访问，不回显数据库的连接信息。
		a.log.Warn("健康检查：数据库连不上", "err", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "down"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// executorAuth 校验执行器接入接口的凭据：请求头中的执行器令牌必须与配置一致。
func (a *API) executorAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		got := []byte(c.GetHeader(ExecutorTokenHeader))
		if len(got) == 0 || subtle.ConstantTimeCompare(got, []byte(a.cfg.ExecutorToken)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, respond.Body{Code: http.StatusUnauthorized, Msg: "执行器令牌不正确"})
			return
		}
		c.Next()
	}
}

// limitBody 限制请求体大小：控制台接口 1 MB，执行器日志上报接口 16 MB。
// 超限时读取请求体返回错误，按 400 处理。
func (a *API) limitBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		const mb = 1 << 20
		limit := int64(mb)
		if strings.HasPrefix(c.Request.URL.Path, "/api/v1/executor/") {
			limit = 16 * mb
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// requestLog 在 debug 级别记录每个请求的方法、路径、状态码、来源地址和耗时。
func (a *API) requestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if c.Request.URL.Path == "/healthz" {
			return
		}
		a.log.Debug("收到请求", "method", c.Request.Method, "path", c.Request.URL.Path,
			"status", c.Writer.Status(), "ip", c.ClientIP(), "elapsed", time.Since(start).Round(time.Millisecond).String())
	}
}

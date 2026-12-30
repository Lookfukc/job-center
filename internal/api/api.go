// Package api 是中心对外的全部 HTTP 接口：健康检查、控制台的登录与管理接口、执行器接入接口，以及控制台页面。
//
// 控制台接口在 /api/v1 下，登录后才能调；执行器接入接口在 /api/v1/executor 下，凭执行器接入令牌调用。
// 路径里带 :id 的是任务编号（十进制），带 :runId 的是一次执行的编号。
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

// ExecutorTokenHeader 是执行器接入令牌所在的请求头。
const ExecutorTokenHeader = "X-Job-Center-Token"

// API 装着处理接口要用的东西。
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
	records   *audit.Service // 操作记录
	// Metrics 是 /metrics 给出去的指标；没设就没有这个地址，也不数请求。
	Metrics *metrics.Metrics
	started time.Time

	// Leader 说明这个实例现在是不是调度主实例；为空时按「是」算。调度器接进来时设置。
	Leader func() bool
}

// New 建接口集合。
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

// Router 装出全部接口。
func (a *API) Router() *gin.Engine {
	r := gin.New()
	// 接口不做「多了或少了斜杠就重定向」：跟过去的请求可能不再带登录令牌，看到的是莫名其妙的 401。
	// /api/… 的路径必须写对，错了直接 404。页面路由不受影响，一样交回给控制台。
	r.RedirectTrailingSlash = false
	// 不认 X-Forwarded-For 这类请求头：日志和登录记录里的来源地址一律按直连的算，放在反向代理后面也一样。
	_ = r.SetTrustedProxies(nil)
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, rec any) {
		a.log.Error("接口处理出错", "method", c.Request.Method, "path", c.Request.URL.Path, "panic", rec, "stack", string(debug.Stack()))
		c.AbortWithStatusJSON(http.StatusInternalServerError, respond.Body{Code: http.StatusInternalServerError, Msg: "服务内部错误"})
	}))
	if a.log.Enabled(context.Background(), slog.LevelDebug) {
		r.Use(a.requestLog())
	}

	if a.Metrics != nil {
		r.Use(a.countRequests())
		r.GET("/metrics", gin.WrapH(a.Metrics)) // 给 Prometheus 抓的，不用登录
	}
	r.GET("/healthz", a.healthz)

	v1 := r.Group("/api/v1", a.limitBody())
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

	authed.GET("/runs", a.listRuns)
	authed.GET("/runs/:runId", a.getRun)
	authed.GET("/runs/:runId/logs", a.runLogs)
	authed.GET("/runs/:runId/log.txt", a.downloadRunLog) // 这一次执行的全部日志，下载成文本
	authed.POST("/runs/:runId/kill", a.killRun)
	authed.GET("/logs/export", a.exportLogs) // 按条件和时间范围把执行日志打包下载
	authed.GET("/stats/runs", a.runStats)    // 一段时间里的执行统计

	authed.GET("/alerts/settings", a.alertSettings)
	authed.PUT("/alerts/settings", a.saveAlertSettings)
	authed.POST("/alerts/test", a.testAlertChannel) // 往一个渠道发一条测试消息
	authed.GET("/alerts/events", a.alertEvents)     // 最近的告警

	authed.GET("/audit", a.listAudit) // 操作记录

	// 用户管理只有管理员能进
	admin := authed.Group("/users", requireAdmin())
	admin.GET("", a.listUsers)
	admin.POST("", a.createUser)
	admin.PUT("/:id", a.updateUser)
	admin.POST("/:id/password", a.resetPassword)
	admin.DELETE("/:id", a.deleteUser)

	// 执行器接入接口：凭执行器接入令牌，不走管理员的登录。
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
			c.String(http.StatusNotFound, "控制台页面没有构建进来。接口在 /api/v1 下，文档见 https://github.com/Lookfukc/job-center")
			return
		}
		// 走到这里时 gin 已经把状态码记成 404，页面文件自己不会改它，要先改回 200。
		c.Status(http.StatusOK)
		pages.ServeHTTP(c.Writer, c.Request)
	})
	return r
}

// healthz 是健康检查：数据库连得上就返回 200。镜像的健康检查和负载均衡用它。
func (a *API) healthz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	pool, err := a.db.DB()
	if err == nil {
		err = pool.PingContext(ctx)
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "down", "db": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// executorAuth 是执行器接入接口的凭据校验：请求头里的执行器接入令牌要和配置里的一致。
func (a *API) executorAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		got := []byte(c.GetHeader(ExecutorTokenHeader))
		if len(got) == 0 || subtle.ConstantTimeCompare(got, []byte(a.cfg.ExecutorToken)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, respond.Body{Code: http.StatusUnauthorized, Msg: "执行器接入令牌不正确"})
			return
		}
		c.Next()
	}
}

// limitBody 限制请求体的大小：控制台接口 1 MB，执行器推日志的接口 16 MB。超了的读请求体时会出错，按 400 处理。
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

// requestLog 在 debug 级别下记每个请求：方法、路径、状态码、来源地址、耗时。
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

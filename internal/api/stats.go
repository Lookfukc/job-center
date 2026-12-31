package api

import (
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// queryTime 读取 RFC 3339 格式的查询参数（如限定时刻范围的 from、to），未提供时返回零值；
// 格式错误时直接返回 400。
func queryTime(c *gin.Context, key string) (model.Time, bool) {
	v := strings.TrimSpace(c.Query(key))
	if v == "" {
		return model.Time{}, true
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		respond.Fail(c, nil, apperr.BadRequest("%s 必须是 RFC 3339 格式的时间（如 2026-12-01T00:00:00Z）", key))
		return model.Time{}, false
	}
	return model.FromTime(t), true
}

// GET /api/v1/stats/runs?from=&to=&tzOffset=：一段时间内的执行统计，供控制台概览和报表使用。
//
// 含 from、不含 to，均为 RFC 3339，按触发时刻统计；未指定 to 时为当前时刻。
// 单次最多统计 366 天、一百万次执行。
// tzOffset 是浏览器时区相对 UTC 偏移的分钟数（东八区为 480），小时按该偏移归并；未指定时为 0。
// 返回总次数、各状态次数、各小时次数和各任务次数。
func (a *API) runStats(c *gin.Context) {
	ctx := c.Request.Context()
	from, ok := queryTime(c, "from")
	if !ok {
		return
	}
	if from.IsZero() {
		respond.Fail(c, nil, apperr.BadRequest("缺少 from：统计的起始时刻（RFC 3339，如 2026-12-01T00:00:00Z）"))
		return
	}
	to, ok := queryTime(c, "to")
	if !ok {
		return
	}
	if to.IsZero() {
		to = model.Now()
	}
	if !to.After(from) {
		respond.Fail(c, nil, apperr.BadRequest("from 必须早于 to"))
		return
	}
	if to.Sub(from) > runs.MaxStatsSpan {
		respond.Fail(c, nil, apperr.BadRequest("单次最多统计 %d 天，请缩小时间范围", int(runs.MaxStatsSpan/(24*time.Hour))))
		return
	}
	offset := 0
	if v := strings.TrimSpace(c.Query("tzOffset")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < -14*60 || n > 14*60 {
			respond.Fail(c, nil, apperr.BadRequest("tzOffset 必须是时区相对 UTC 偏移的分钟数（东八区为 480）"))
			return
		}
		offset = n
	}
	apps := auth.Admin(c).Scope() // 普通用户只统计被授权的应用
	n, err := a.runs.Count(ctx, from.Time, to.Time, apps)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if n > runs.MaxStatsRuns {
		respond.Fail(c, nil, apperr.BadRequest("时间范围内有 %d 次执行，单次最多统计 %d 次。请缩小时间范围", n, runs.MaxStatsRuns))
		return
	}
	st, err := a.runs.Stats(ctx, from.Time, to.Time, time.Duration(offset)*time.Minute, apps)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, st)
}

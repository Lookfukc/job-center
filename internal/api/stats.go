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

// queryTime 读一个 RFC 3339 的查询参数（from、to 这样限定时刻范围的），没给就是零值；写了但读不出来直接回 400。
func queryTime(c *gin.Context, key string) (model.Time, bool) {
	v := strings.TrimSpace(c.Query(key))
	if v == "" {
		return model.Time{}, true
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		respond.Fail(c, nil, apperr.BadRequest("%s 要写成 RFC 3339 格式的时间（2026-12-01T00:00:00Z 这样）", key))
		return model.Time{}, false
	}
	return model.FromTime(t), true
}

// GET /api/v1/stats/runs?from=&to=&tzOffset=：一段时间里的执行统计，控制台的概览和报表页用它。
//
// from 含、to 不含，都是 RFC 3339，按触发时刻算；to 不写就是现在。一次最长统计 366 天、一百万次执行。
// tzOffset 是浏览器的时区相对 UTC 偏移的分钟数（东八区写 480），小时按它归；不写按 0。
// 返回总共多少次、各种状态多少次、每个小时多少次、每个任务多少次。
func (a *API) runStats(c *gin.Context) {
	ctx := c.Request.Context()
	from, ok := queryTime(c, "from")
	if !ok {
		return
	}
	if from.IsZero() {
		respond.Fail(c, nil, apperr.BadRequest("要给 from：从哪个时刻起统计（RFC 3339，比如 2026-12-01T00:00:00Z）"))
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
		respond.Fail(c, nil, apperr.BadRequest("from 要早于 to"))
		return
	}
	if to.Sub(from) > runs.MaxStatsSpan {
		respond.Fail(c, nil, apperr.BadRequest("一次最多统计 %d 天，请缩小时间范围", int(runs.MaxStatsSpan/(24*time.Hour))))
		return
	}
	offset := 0
	if v := strings.TrimSpace(c.Query("tzOffset")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < -14*60 || n > 14*60 {
			respond.Fail(c, nil, apperr.BadRequest("tzOffset 是时区相对 UTC 偏移的分钟数（东八区是 480）"))
			return
		}
		offset = n
	}
	apps := auth.Admin(c).Scope() // 普通用户只统计勾给它的应用
	n, err := a.runs.Count(ctx, from.Time, to.Time, apps)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if n > runs.MaxStatsRuns {
		respond.Fail(c, nil, apperr.BadRequest("这段时间里有 %d 次执行，一次最多统计 %d 次。请缩小时间范围", n, runs.MaxStatsRuns))
		return
	}
	st, err := a.runs.Stats(ctx, from.Time, to.Time, time.Duration(offset)*time.Minute, apps)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	respond.OK(c, st)
}

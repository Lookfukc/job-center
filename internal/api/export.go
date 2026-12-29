package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// 一次导出的上限。超过就回 400，让人缩小时间范围或者多加些筛选条件：边算边打包的 zip 没法中途报错，
// 所以先把范围挡在能一次打完的大小里。
const (
	maxExportRuns  = 20000
	maxExportLines = 1000000
)

var (
	triggerLabels = map[string]string{model.TriggerCron: "定时触发", model.TriggerManual: "手动执行", model.TriggerRetry: "失败重试"}
	statusLabels  = map[string]string{
		model.RunQueued: "待执行", model.RunRunning: "执行中", model.RunSuccess: "成功", model.RunFailed: "失败",
		model.RunKilled: "已终止", model.RunLost: "失联", model.RunSkipped: "已跳过",
	}
)

func label(labels map[string]string, key string) string {
	if s, ok := labels[key]; ok {
		return s
	}
	return key
}

// fileStamp 是文件名里用的时刻：20261228-090000。
func fileStamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "00000000-000000"
	}
	return t.In(loc).Format("20060102-150405")
}

// stamp 是文本里的时刻：2026-12-28 09:00:00.000。
func stamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(loc).Format("2006-01-02 15:04:05.000")
}

// oneLine 把多行的值写成一行：参数、结果摘要这类文本里可能带换行。
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " ")
}

// attachment 把响应设成「下载一个文件」。文件名只有字母、数字、点、横线，直接放进引号里也安全。
func attachment(c *gin.Context, name, contentType string) {
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, name, url.PathEscape(name)))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
}

// appLocation 返回应用 app 的时区（执行器配置里的 timezone，没写是 UTC）：下载的日志和文件名里的时刻按它写。
func (a *API) appLocation(ctx context.Context, app string) *time.Location {
	st, err := a.settings.Get(ctx, app)
	if err != nil {
		return time.UTC
	}
	loc, err := st.Location()
	if err != nil {
		return time.UTC
	}
	return loc
}

// logText 把一次执行和它的日志写成一段文本：开头几行以 # 开头，是这次执行的信息；接着每行一条日志；最后是结果和错误。
func logText(run *model.JobRun, rows []model.RunLog, loc *time.Location) string {
	var b strings.Builder
	head := func(format string, args ...any) { fmt.Fprintf(&b, "# "+format+"\n", args...) }
	head("执行 %s", run.ID)
	head("任务 %s / %s", run.App, run.JobName)
	head("触发 %s，第 %d 次尝试", label(triggerLabels, run.Trigger), run.Attempt+1)
	if run.Sharded() {
		head("分片 %d / %d", run.ShardIndex+1, run.ShardTotal)
	}
	if run.RetryOf != "" {
		head("重试自 %s", run.RetryOf)
	}
	head("状态 %s", label(statusLabels, run.Status))
	if run.Address != "" {
		head("实例 %s", run.Address)
	}
	if run.Operator != "" {
		head("操作人 %s", run.Operator)
	}
	head("登记 %s", stamp(run.Triggered, loc))
	if !run.Started.IsZero() {
		head("开始 %s", stamp(run.Started, loc))
	}
	if !run.Finished.IsZero() {
		head("结束 %s", stamp(run.Finished, loc))
	}
	if !run.Started.IsZero() && !run.Finished.IsZero() {
		head("耗时 %s", run.Finished.Sub(run.Started).Round(time.Millisecond))
	}
	if run.TimeoutSec > 0 {
		head("限时 %ds", run.TimeoutSec)
	}
	if run.Param != "" {
		head("参数 %s", oneLine(run.Param))
	}
	b.WriteString("\n")
	if len(rows) == 0 {
		b.WriteString("# 没有日志\n")
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "%s %-5s %s\n", stamp(r.At, loc), strings.ToUpper(r.Level), r.Message)
	}
	if run.Result != "" {
		b.WriteString("\n# 结果\n" + run.Result + "\n")
	}
	if run.Error != "" {
		b.WriteString("\n# 错误\n" + run.Error + "\n")
	}
	return b.String()
}

// runsFilter 读列执行记录的筛选条件：jobId、app、jobName、status、trigger；withRange 为真时再读 from、to。
// 不合法的直接回 400。
func (a *API) runsFilter(c *gin.Context, withRange bool) (runs.Filter, bool) {
	f := runs.Filter{
		App:     strings.TrimSpace(c.Query("app")),
		JobName: strings.TrimSpace(c.Query("jobName")),
		Status:  strings.TrimSpace(c.Query("status")),
		Trigger: strings.TrimSpace(c.Query("trigger")),
	}
	if v := strings.TrimSpace(c.Query("jobId")); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil || id == 0 {
			respond.Fail(c, nil, apperr.BadRequest("jobId 不合法"))
			return f, false
		}
		f.JobID = id
	}
	if withRange {
		for _, pair := range []struct {
			key string
			dst *model.Time
		}{{"from", &f.From}, {"to", &f.To}} {
			v := strings.TrimSpace(c.Query(pair.key))
			if v == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				respond.Fail(c, nil, apperr.BadRequest("%s 要写成 RFC 3339 格式的时间（2026-12-01T00:00:00Z 这样）", pair.key))
				return f, false
			}
			*pair.dst = model.FromTime(t)
		}
	}
	return f, true
}

// GET /api/v1/runs/:runId/log.txt：一次执行的全部日志，下载成一个文本文件。
func (a *API) downloadRunLog(c *gin.Context) {
	ctx := c.Request.Context()
	run, err := a.runs.Get(ctx, c.Param("runId"))
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	rows, err := a.runs.AllLogs(ctx, run.ID)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	loc := a.appLocation(ctx, run.App)
	attachment(c, fmt.Sprintf("%s-%s-%s.log", run.App, run.JobName, fileStamp(run.Triggered, loc)), "text/plain; charset=utf-8")
	a.audit(c, "下载了执行的日志", "run", run.ID, "job", run.App+"/"+run.JobName)
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(logText(run, rows, loc)))
}

// addEntry 往 zip 里放一个文件。
func addEntry(zw *zip.Writer, name string, at time.Time, data []byte) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// exportRange 是 from、to 在 manifest 和日志里的样子。
func exportRange(f runs.Filter) (from, to string) {
	from, to = "-", "-"
	if !f.From.IsZero() {
		from = f.From.UTC().Format(time.RFC3339)
	}
	if !f.To.IsZero() {
		to = f.To.UTC().Format(time.RFC3339)
	}
	return from, to
}

// GET /api/v1/logs/export?jobId=&app=&jobName=&status=&trigger=&from=&to=：按条件把执行日志打成一个 zip 下载。
//
// 条件和列执行记录的接口一样，另加 from、to 限定触发时刻的范围（RFC 3339：from 含、to 不含）。
// zip 里每次执行一个文本文件，放在「应用/任务名/触发时刻-执行编号.log」，最外面有一份 manifest.json 说明条件和条数。
// 边算边打包，响应头一发出去就没法再报错，所以先数一遍：超过上限直接回 400。
func (a *API) exportLogs(c *gin.Context) {
	ctx := c.Request.Context()
	f, ok := a.runsFilter(c, true)
	if !ok {
		return
	}
	n, lines, err := a.runs.ExportSize(ctx, f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if n > maxExportRuns || lines > maxExportLines {
		respond.Fail(c, nil, apperr.BadRequest("范围太大了：%d 次执行、%d 行日志，一次最多导出 %d 次执行、%d 行。请缩小时间范围，或者多加些筛选条件",
			n, lines, maxExportRuns, maxExportLines))
		return
	}
	now := model.Now()
	attachment(c, "job-center-logs-"+fileStamp(now, time.Local)+".zip", "application/zip")
	from, to := exportRange(f)
	a.audit(c, "导出了执行日志", "runs", n, "lines", lines, "from", from, "to", to, "app", f.App, "jobName", f.JobName, "status", f.Status, "trigger", f.Trigger)

	zw := zip.NewWriter(c.Writer)
	manifest, _ := json.MarshalIndent(map[string]any{
		"exportedAt": now.UTC().Format(time.RFC3339), "runs": n, "logLines": lines,
		"filter": map[string]any{"app": f.App, "jobId": f.JobID, "jobName": f.JobName, "status": f.Status, "trigger": f.Trigger, "from": from, "to": to},
	}, "", "  ")
	if err := addEntry(zw, "manifest.json", now.Time, append(manifest, '\n')); err != nil {
		a.log.Warn("导出执行日志中断", "err", err)
		return
	}

	locs := map[string]*time.Location{}
	count := 0
	err = a.runs.Each(ctx, f, func(run *model.JobRun, rows []model.RunLog) error {
		loc, ok := locs[run.App]
		if !ok {
			loc = a.appLocation(ctx, run.App)
			locs[run.App] = loc
		}
		name := fmt.Sprintf("%s/%s/%s-%s.log", run.App, run.JobName, fileStamp(run.Triggered, loc), run.ID)
		count++
		return addEntry(zw, name, run.Triggered.Time, []byte(logText(run, rows, loc)))
	})
	if err != nil {
		if ctx.Err() != nil {
			a.log.Info("导出执行日志被取消", "runs", count)
		} else {
			a.log.Warn("导出执行日志中断", "runs", count, "err", err)
		}
		_ = zw.Close()
		return
	}
	if err := zw.Close(); err != nil {
		a.log.Warn("导出执行日志没有写完", "runs", count, "err", err)
	}
}

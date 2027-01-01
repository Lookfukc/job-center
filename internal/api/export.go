package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/auth"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/respond"
	"github.com/Lookfukc/job-center/internal/runs"
)

// 单次导出的上限。超过时返回 400，提示缩小时间范围或增加筛选条件：边生成边打包的 zip 无法中途中断并返回错误，
// 因此需要预先将范围限制在可一次完成的规模内。
const (
	maxExportRuns  = 20000
	maxExportLines = 1000000
)

var (
	triggerLabels = map[string]string{model.TriggerCron: "定时触发", model.TriggerManual: "手动执行", model.TriggerRetry: "失败重试", model.TriggerDep: "依赖触发"}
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

// fileStamp 返回文件名中使用的时刻格式：20261228-090000。
func fileStamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "00000000-000000"
	}
	return t.In(loc).Format("20060102-150405")
}

// stamp 返回文本中使用的时刻格式：2026-12-28 09:00:00.000。
func stamp(t model.Time, loc *time.Location) string {
	if t.IsZero() {
		return "-"
	}
	return t.In(loc).Format("2006-01-02 15:04:05.000")
}

// oneLine 将多行值合并为一行：参数、结果摘要等文本可能包含换行。
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\r", "")), " ")
}

// attachment 将响应设置为文件下载。文件名仅含字母、数字、点、横线，可直接放入引号中。
func attachment(c *gin.Context, name, contentType string) {
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, name, url.PathEscape(name)))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
}

// appLocation 返回应用 app 的时区（执行器配置中的 timezone，未指定时为 UTC）：
// 下载的日志和文件名中的时刻按该时区生成。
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

// logText 将一次执行及其日志生成为一段文本：开头若干行以 # 开头，为执行信息；
// 随后每行一条日志；最后是结果和错误。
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
	head("创建 %s", stamp(run.Triggered, loc))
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

// runsFilter 读取执行记录的筛选条件：jobId、app、jobName、status、trigger，以及 from、to（触发时刻范围，
// RFC 3339，含 from、不含 to，可以只指定一个）。不合法时直接返回 400。
func (a *API) runsFilter(c *gin.Context) (runs.Filter, bool) {
	f, err := (runs.FilterParams{
		JobID:   c.Query("jobId"),
		App:     c.Query("app"),
		JobName: c.Query("jobName"),
		Status:  c.Query("status"),
		Trigger: c.Query("trigger"),
		From:    c.Query("from"),
		To:      c.Query("to"),
	}).Filter()
	if err != nil {
		respond.Fail(c, nil, err)
		return f, false
	}
	f.Apps = auth.Admin(c).Scope() // 普通用户只能导出被授权的应用
	return f, true
}

// GET /api/v1/runs/:runId/log.txt：下载一次执行的全部日志（文本文件）。
func (a *API) downloadRunLog(c *gin.Context) {
	ctx := c.Request.Context()
	run, err := a.runs.Get(ctx, c.Param("runId"))
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if !ownsApp(c, auth.Admin(c), run.App) {
		return
	}
	rows, err := a.runs.AllLogs(ctx, run.ID)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	loc := a.appLocation(ctx, run.App)
	attachment(c, fmt.Sprintf("%s-%s-%s.log", run.App, run.JobName, fileStamp(run.Triggered, loc)), "text/plain; charset=utf-8")
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpDownload, Description: fmt.Sprintf("下载执行日志 #%s（%s/%s）", run.ID, run.App, run.JobName),
		Params: map[string]any{"runId": run.ID, "app": run.App, "jobName": run.JobName}})
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(logText(run, rows, loc)))
}

// addEntry 向 zip 中添加一个文件。
func addEntry(zw *zip.Writer, name string, at time.Time, data []byte) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// exportRange 返回 from、to 在 manifest 和日志中的文本形式。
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

// GET /api/v1/logs/export?jobId=&app=&jobName=&status=&trigger=&from=&to=：按条件将执行日志打包为 zip 下载。
//
// 筛选条件与执行记录列表接口相同，另加 from、to 限定触发时刻范围（RFC 3339，含 from、不含 to）。
// zip 中每次执行一个文本文件，路径为「应用/任务名/触发时刻-执行编号.log」，
// 根目录下的 manifest.json 记录筛选条件和条数。
// 响应在生成的同时打包，响应头发出后无法再返回错误，因此先统计数量：超过上限直接返回 400。
func (a *API) exportLogs(c *gin.Context) {
	ctx := c.Request.Context()
	f, ok := a.runsFilter(c)
	if !ok {
		return
	}
	n, lines, err := a.runs.ExportSize(ctx, f)
	if err != nil {
		respond.Fail(c, a.log, err)
		return
	}
	if n > maxExportRuns || lines > maxExportLines {
		respond.Fail(c, nil, apperr.BadRequest("导出范围过大：%d 次执行、%d 行日志，单次最多导出 %d 次执行、%d 行，请缩小时间范围或增加筛选条件",
			n, lines, maxExportRuns, maxExportLines))
		return
	}
	now := model.Now()
	attachment(c, "job-center-logs-"+fileStamp(now, time.Local)+".zip", "application/zip")
	from, to := exportRange(f)
	a.operate(c, Entry{Module: model.ModuleRun, Operation: model.OpExport, Description: "导出执行日志",
		Params: map[string]any{"from": from, "to": to, "app": f.App, "jobName": f.JobName, "status": f.Status, "trigger": f.Trigger}})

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
			a.log.Info("导出执行日志已取消", "runs", count)
		} else {
			a.log.Warn("导出执行日志中断", "runs", count, "err", err)
		}
		_ = zw.Close()
		return
	}
	if err := zw.Close(); err != nil {
		a.log.Warn("导出执行日志未写完", "runs", count, "err", err)
	}
}

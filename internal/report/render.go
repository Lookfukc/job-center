package report

import (
	"context"
	"fmt"
	"html"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/xlsx"
)

// maxFailureRows 是「失败最多的任务」列出的任务数上限。
const maxFailureRows = 5

// maxReason 是失败原因的最大长度（字符数），超出部分截断。
const maxReason = 120

// statusGroups 是趋势表和汇总表的状态分组，顺序与控制台的报表一致。
var statusGroups = [][]string{
	{model.RunSuccess}, {model.RunQueued, model.RunRunning}, {model.RunKilled}, {model.RunSkipped}, {model.RunFailed}, {model.RunLost},
}

// groupNames 是各状态分组的名称。
var groupNames = []string{"成功", "进行中", "已终止", "已跳过", "失败", "失联"}

// trendHeader 和 jobHeader 是趋势表、按任务表的表头，列与控制台报表的「导出数据」一致。
var (
	trendHeader = append([]string{"时间"}, append(append([]string{}, groupNames...), "合计")...)
	jobHeader   = []string{"应用", "任务", "次数", "成功", "失败", "进行中", "成功率（%）", "平均耗时（秒）", "最长耗时（秒）"}
)

// 样式均内联，表格带边框，宽度不超过 720 像素，以适应常见的邮件客户端。
const (
	cssWrap  = "max-width:720px;font-family:Arial,'Microsoft YaHei',sans-serif;font-size:14px;color:#1f2329;line-height:1.6;"
	cssTable = "border-collapse:collapse;width:100%;max-width:720px;font-size:14px;"
	cssCell  = "border:1px solid #d0d3d6;padding:6px 10px;word-break:break-word;"
	cssHead  = cssCell + "background:#f1f4f9;text-align:left;"
	cssTitle = "font-size:16px;font-weight:600;margin:16px 0 8px 0;"
	cssNote  = "color:#646a73;font-size:12px;margin-top:24px;"
)

// failure 是「失败最多的任务」中的一项。
type failure struct {
	App    string
	Name   string
	Failed int64
	Reason string // 该范围内最近一次失败的原因：单行，截断到 120 字
}

// 成功率与耗时在附件中写为数值（成功率、秒），没有数据时为「—」；正文中的文字由 cellText 转换。
type summary struct {
	Total  int64
	Groups [6]int64 // 各状态分组的数量，顺序同 statusGroups
	Rate   any      // 成功率（%）：已结束的执行中成功的百分比，整数
	Avg    any      // 平均耗时（秒），保留一位小数
	Max    any      // 最长耗时（秒）
}

// trendRow 是趋势表的一行：时间和各分组的数量，最后一格为合计。
type trendRow struct {
	Label string
	Cells [7]int64
}

// report 是一封报表邮件的内容：HTML 正文、纯文本正文和 Excel 附件。
type report struct {
	html string
	text string
	xlsx []byte
}

// build 统计 [from, to) 内的执行并生成邮件正文与附件。at 为本次发送对应的发送时刻，决定时区偏移；
// now 为生成时刻，写入附件的导出时间。统计只读取执行记录，最多读取 runs.MaxStatsRuns 条。
func (s *Service) build(ctx context.Context, st Settings, at, from, to, now time.Time) (*report, error) {
	loc := st.location()
	_, offset := at.In(loc).Zone()
	apps := st.Apps
	if len(apps) == 0 {
		apps = nil // runs 以 nil 表示全部应用，空切片表示不查询任何应用
	}
	if n, err := s.stats.Count(ctx, from, to, apps); err != nil {
		return nil, err
	} else if n > runs.MaxStatsRuns {
		return nil, fmt.Errorf("时间范围内的执行次数超过上限：%d 次（上限 %d 次）", n, runs.MaxStatsRuns)
	}
	stats, err := s.stats.Stats(ctx, from, to, time.Duration(offset)*time.Second, apps)
	if err != nil {
		return nil, err
	}
	failures, err := s.failures(ctx, stats, from, to)
	if err != nil {
		return nil, err
	}
	sum := summarize(stats)
	hourly := st.Frequency == FrequencyHourly || st.Frequency == FrequencyDaily || st.Frequency == FrequencyWorkday
	trend := trendRows(stats, hourly, loc)
	period := periodText(from, to, loc)
	book, err := xlsx.Build([]xlsx.Sheet{
		{Name: "汇总", Widths: []int{20, 32}, Rows: summaryRows(period, now.In(loc), sum)},
		{Name: "趋势", Widths: []int{20, 10, 10, 10, 10, 10, 10, 10}, Header: trendHeader, Rows: trendCells(trend)},
		{Name: "按任务", Widths: []int{18, 28, 10, 10, 10, 10, 14, 18, 18}, Header: jobHeader, Rows: jobCells(stats.Jobs)},
	})
	if err != nil {
		return nil, fmt.Errorf("生成报表附件失败：%w", err)
	}
	return &report{
		html: htmlBody(period, scopeText(st.Apps), sum, failures),
		text: textBody(period, scopeText(st.Apps), sum, failures),
		xlsx: book,
	}, nil
}

// failures 返回失败次数最多的任务（最多 5 个）及各自在该范围内最近一次失败的原因，按失败次数从多到少排列。
func (s *Service) failures(ctx context.Context, stats *runs.Stats, from, to time.Time) ([]failure, error) {
	var jobs []runs.JobStats
	for _, j := range stats.Jobs {
		if j.Failed > 0 {
			jobs = append(jobs, j)
		}
	}
	sort.SliceStable(jobs, func(i, k int) bool { return jobs[i].Failed > jobs[k].Failed })
	if len(jobs) > maxFailureRows {
		jobs = jobs[:maxFailureRows]
	}
	out := make([]failure, 0, len(jobs))
	for _, j := range jobs {
		reason, err := s.lastFailure(ctx, j.JobID, from, to)
		if err != nil {
			return nil, err
		}
		out = append(out, failure{App: j.App, Name: j.Name, Failed: j.Failed, Reason: reason})
	}
	return out, nil
}

// lastFailure 返回某任务在 [from, to) 内最近一次失败的原因，压成一行并截断到 120 字；没有记录时为空。
func (s *Service) lastFailure(ctx context.Context, jobID uint64, from, to time.Time) (string, error) {
	var rows []struct{ Error string }
	err := s.db.WithContext(ctx).Model(&model.JobRun{}).Select("error").
		Where("job_id = ? AND status = ? AND triggered >= ? AND triggered < ?", jobID, model.RunFailed, model.FromTime(from), model.FromTime(to)).
		Order("triggered DESC").Limit(1).Find(&rows).Error
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	return truncate(strings.Join(strings.Fields(rows[0].Error), " "), maxReason), nil
}

// summarize 汇总全部执行的数量、成功率与耗时。
func summarize(st *runs.Stats) summary {
	s := summary{Total: st.Total}
	for i, group := range statusGroups {
		for _, status := range group {
			s.Groups[i] += st.ByStatus[status]
		}
	}
	s.Rate = successRate(s.Groups[0], s.Groups[1], s.Total)
	s.Avg, s.Max = seconds(st.AvgMs), seconds(st.MaxMs)
	return s
}

// trendRows 把按小时的统计合并为趋势表：hourly 为真时每小时一行，否则每天一行。行按时间先后排列。
func trendRows(st *runs.Stats, hourly bool, loc *time.Location) []trendRow {
	index := map[string]int{}
	var rows []trendRow
	for _, h := range st.Hours {
		at := h.At.Time.In(loc)
		label := at.Format("2006-01-02")
		if hourly {
			label = at.Format("2006-01-02 15:04")
		}
		i, ok := index[label]
		if !ok {
			i = len(rows)
			index[label] = i
			rows = append(rows, trendRow{Label: label})
		}
		for g, group := range statusGroups {
			n := int64(0)
			for _, status := range group {
				n += h.ByStatus[status]
			}
			rows[i].Cells[g] += n
			rows[i].Cells[6] += n
		}
	}
	return rows
}

// successRate 返回成功率（已结束的执行中成功的百分比，四舍五入到整数）；没有已结束的执行时为「—」。
func successRate(success, running, total int64) any {
	done := total - running
	if done <= 0 {
		return "—"
	}
	return (success*100 + done/2) / done
}

// seconds 返回以秒计的耗时（四舍五入到一位小数）；没有计时数据时为「—」。
func seconds(ms int64) any {
	if ms <= 0 {
		return "—"
	}
	return float64((ms+50)/100) / 10
}

// cellText 将成功率或耗时的数值转为文本；「—」按原值返回。
func cellText(v any) string {
	switch x := v.(type) {
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', 1, 64)
	}
	return v.(string)
}

// scopeText 返回应用范围的文字：为空时为「全部应用」。
func scopeText(apps []string) string {
	if len(apps) == 0 {
		return "全部应用"
	}
	return strings.Join(apps, "、")
}

// periodText 返回统计范围的文字，如「2026-12-29 00:00 至 2026-12-30 00:00」。
func periodText(from, to time.Time, loc *time.Location) string {
	return from.In(loc).Format("2006-01-02 15:04") + " 至 " + to.In(loc).Format("2006-01-02 15:04")
}

// summaryRows 生成「汇总」工作表的行：时间段、导出时间、各项指标。
func summaryRows(period string, now time.Time, s summary) [][]any {
	rows := [][]any{{"时间段", period}, {"导出时间", now.Format("2006-01-02 15:04:05")}, {}, {"指标", "数值"}, {"执行次数", s.Total}}
	for i, name := range groupNames {
		rows = append(rows, []any{name, s.Groups[i]})
	}
	return append(rows, []any{"成功率（%）", s.Rate}, []any{"平均耗时（秒）", s.Avg}, []any{"最长耗时（秒）", s.Max})
}

// trendCells 把趋势表的行转为工作表的单元格。
func trendCells(rows []trendRow) [][]any {
	out := make([][]any, len(rows))
	for i, r := range rows {
		row := make([]any, 0, len(r.Cells)+1)
		row = append(row, r.Label)
		for _, n := range r.Cells {
			row = append(row, n)
		}
		out[i] = row
	}
	return out
}

// jobCells 把按任务的统计转为工作表的单元格。
func jobCells(jobs []runs.JobStats) [][]any {
	out := make([][]any, len(jobs))
	for i, j := range jobs {
		out[i] = []any{j.App, j.Name, j.Total, j.Success, j.Failed, j.Running,
			successRate(j.Success, j.Running, j.Total), seconds(j.AvgMs), seconds(j.MaxMs)}
	}
	return out
}

// htmlBody 生成 HTML 正文：范围说明、汇总表、「失败最多的任务」表（没有失败的执行时说明）、结尾一行。
func htmlBody(period, scope string, sum summary, failures []failure) string {
	var b strings.Builder
	b.WriteString(`<div style="` + cssWrap + `">`)
	fmt.Fprintf(&b, `<p style="margin:0 0 12px 0;">统计范围：%s，应用范围：%s。</p>`, period, html.EscapeString(scope))
	header := func(names ...string) {
		b.WriteString(`<tr>`)
		for _, n := range names {
			fmt.Fprintf(&b, `<th style="%s">%s</th>`, cssHead, html.EscapeString(n))
		}
		b.WriteString(`</tr>`)
	}
	row := func(cells ...string) {
		b.WriteString(`<tr>`)
		for _, c := range cells {
			fmt.Fprintf(&b, `<td style="%s">%s</td>`, cssCell, html.EscapeString(c))
		}
		b.WriteString(`</tr>`)
	}
	count := func(n int64) string { return strconv.FormatInt(n, 10) }

	fmt.Fprintf(&b, `<div style="%s">汇总</div><table style="%s">`, cssTitle, cssTable)
	header("指标", "数值")
	row("执行次数", count(sum.Total))
	for i, name := range groupNames {
		row(name, count(sum.Groups[i]))
	}
	if sum.Rate != "—" {
		row("成功率", cellText(sum.Rate)+"%")
	} else {
		row("成功率", cellText(sum.Rate))
	}
	row("平均耗时（秒）", cellText(sum.Avg))
	row("最长耗时（秒）", cellText(sum.Max))
	b.WriteString(`</table>`)

	fmt.Fprintf(&b, `<div style="%s">失败最多的任务</div>`, cssTitle)
	if len(failures) == 0 {
		b.WriteString(`<p style="margin:0;">该时间段内没有失败的执行</p>`)
	} else {
		fmt.Fprintf(&b, `<table style="%s">`, cssTable)
		header("任务", "失败次数", "最近一次失败原因")
		for _, f := range failures {
			row(f.App+" / "+f.Name, count(f.Failed), f.Reason)
		}
		b.WriteString(`</table>`)
	}
	fmt.Fprintf(&b, `<p style="%s">本邮件由 job-center 自动发送</p></div>`, cssNote)
	return b.String()
}

// textBody 生成纯文本正文，内容与 HTML 正文相同的最简版本，供不支持 HTML 的邮件客户端显示。
func textBody(period, scope string, sum summary, failures []failure) string {
	var b strings.Builder
	b.WriteString("调度报表\n")
	b.WriteString("统计范围：" + period + "\n")
	b.WriteString("应用范围：" + scope + "\n\n")
	b.WriteString("汇总\n")
	fmt.Fprintf(&b, "执行次数：%d\n", sum.Total)
	for i, name := range groupNames {
		fmt.Fprintf(&b, "%s：%d\n", name, sum.Groups[i])
	}
	rate := cellText(sum.Rate)
	if rate != "—" {
		rate += "%"
	}
	fmt.Fprintf(&b, "成功率：%s\n平均耗时（秒）：%s\n最长耗时（秒）：%s\n\n", rate, cellText(sum.Avg), cellText(sum.Max))
	b.WriteString("失败最多的任务\n")
	if len(failures) == 0 {
		b.WriteString("该时间段内没有失败的执行\n")
	}
	for _, f := range failures {
		fmt.Fprintf(&b, "%s / %s：%d 次", f.App, f.Name, f.Failed)
		if f.Reason != "" {
			fmt.Fprintf(&b, "，最近一次失败原因：%s", f.Reason)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n本邮件由 job-center 自动发送\n")
	return b.String()
}

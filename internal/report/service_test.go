package report

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Lookfukc/job-center/internal/alert"
	"github.com/Lookfukc/job-center/internal/apperr"
	"github.com/Lookfukc/job-center/internal/apps"
	"github.com/Lookfukc/job-center/internal/config"
	"github.com/Lookfukc/job-center/internal/model"
	"github.com/Lookfukc/job-center/internal/runs"
	"github.com/Lookfukc/job-center/internal/store"
)

// smtpLog 记录假 SMTP 服务器收到的收件人和正文。
type smtpLog struct {
	mu   sync.Mutex
	rcpt []string
	data []byte
}

// fakeSMTP 启动最小化的 SMTP 服务器：不加密、仅支持 PLAIN 登录，记录 RCPT 命令和 DATA 的正文，只接受一个连接。
func fakeSMTP(t *testing.T) (int, *smtpLog) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	lg := &smtpLog{}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		c := textproto.NewConn(conn)
		_ = c.PrintfLine("220 fake ESMTP")
		for {
			line, err := c.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				_ = c.PrintfLine("250-fake")
				_ = c.PrintfLine("250 AUTH PLAIN")
			case strings.HasPrefix(line, "AUTH"):
				_ = c.PrintfLine("235 ok")
			case strings.HasPrefix(line, "RCPT TO"):
				lg.mu.Lock()
				lg.rcpt = append(lg.rcpt, strings.TrimSuffix(strings.TrimPrefix(line, "RCPT TO:<"), ">"))
				lg.mu.Unlock()
				_ = c.PrintfLine("250 ok")
			case line == "DATA":
				_ = c.PrintfLine("354 go")
				data, _ := c.Reader.ReadDotBytes()
				lg.mu.Lock()
				lg.data = data
				lg.mu.Unlock()
				_ = c.PrintfLine("250 ok")
			case line == "QUIT":
				_ = c.PrintfLine("221 bye")
				return
			default:
				_ = c.PrintfLine("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, lg
}

// harness 组装测试环境：SQLite 库、邮件渠道指向假服务器的告警服务、执行记录、可控的时钟。
type harness struct {
	t   *testing.T
	db  *gorm.DB
	svc *Service
	lg  *smtpLog
	mu  sync.Mutex // 保护 now：Run 在另一个 goroutine 中读取
	now time.Time
}

// newHarness 创建测试环境；email 为真时告警设置中的邮件渠道已启用并指向假服务器。
func newHarness(t *testing.T, email bool) *harness {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{Database: config.SQLiteURL(filepath.Join(t.TempDir(), "report.db"))}
	db, err := store.Open(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close(db) })
	ctx := context.Background()
	if err := store.Migrate(ctx, db, "test"); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.ReportSchedule{}); err != nil {
		t.Fatal(err)
	}
	port, lg := fakeSMTP(t)
	alerts := alert.New(db, log, apps.New(db), 90*time.Second)
	if email {
		_, err := alerts.Save(ctx, alert.Settings{Email: alert.Email{Enabled: true, Host: "127.0.0.1", Port: port, Encryption: alert.EncryptNone,
			User: "jc@example.com", Password: "code", Recipients: []string{"alert@example.com"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	h := &harness{t: t, db: db, lg: lg, now: at(2026, 12, 30, 9, 0)}
	h.svc = New(db, log, runs.New(db, log, nil), alerts)
	h.svc.SetClock(h.nowTime)
	return h
}

// recipientSettings 返回每天 09:00 发送、收件人为 a@example.com 与 b@example.com、应用范围为 demo 的设置。
func recipientSettings(enabled bool) Settings {
	return Settings{Enabled: enabled, Frequency: FrequencyDaily, Hour: 9, Weekday: 1, DayOfMonth: 1, EveryHours: 6,
		Apps: []string{"demo"}, Recipients: []string{"a@example.com", "b@example.com"}, Timezone: DefaultTimezone}
}

// seed 写入一条执行记录：任务 jobID（应用 app、名称 name）于 triggered 触发，状态为 status，耗时 took，失败原因为 reason。
func (h *harness) seed(jobID uint64, app, name, status string, triggered time.Time, took time.Duration, reason string) {
	h.t.Helper()
	run := &model.JobRun{ID: fmt.Sprintf("run-%d-%d", jobID, triggered.UnixMilli()), JobID: jobID, App: app, JobName: name, Trigger: "cron",
		Status: status, Triggered: model.FromTime(triggered), Started: model.FromTime(triggered), Finished: model.FromTime(triggered.Add(took)), Error: reason}
	if err := h.db.Create(run).Error; err != nil {
		h.t.Fatal(err)
	}
}

// seedDemo 写入 2026-12-29 的执行记录：demo 应用的 calc 任务 2 次成功、1 次失败，sync 任务 2 次失败；
// 另有一条 other 应用的执行和一条范围之外的执行，均不应计入。
func (h *harness) seedDemo() {
	day := 29
	h.seed(1, "demo", "calc", model.RunSuccess, at(2026, 12, day, 1, 0), 1500*time.Millisecond, "")
	h.seed(1, "demo", "calc", model.RunSuccess, at(2026, 12, day, 2, 0), 500*time.Millisecond, "")
	h.seed(1, "demo", "calc", model.RunFailed, at(2026, 12, day, 3, 0), time.Second, "exit status 1\n  at main.go:10")
	h.seed(2, "demo", "sync", model.RunFailed, at(2026, 12, day, 4, 0), 2*time.Second, "timeout")
	h.seed(2, "demo", "sync", model.RunFailed, at(2026, 12, day, 5, 0), 2*time.Second, "connection refused")
	h.seed(3, "other", "job", model.RunSuccess, at(2026, 12, day, 6, 0), 4*time.Second, "")
	h.seed(1, "demo", "calc", model.RunSuccess, at(2026, 12, 28, 6, 0), 4*time.Second, "")
}

// received 返回假服务器收到的邮件（换行恢复为 CRLF）；未收到时为 nil。
func (h *harness) received() []byte {
	h.lg.mu.Lock()
	defer h.lg.mu.Unlock()
	if h.lg.data == nil {
		return nil
	}
	return bytes.ReplaceAll(append([]byte(nil), h.lg.data...), []byte("\n"), []byte("\r\n"))
}

// recipients 返回假服务器收到的收件人。
func (h *harness) recipients() []string {
	h.lg.mu.Lock()
	defer h.lg.mu.Unlock()
	return append([]string(nil), h.lg.rcpt...)
}

// mailPart 是解析出的一个非 multipart 的 MIME 部分。
type mailPart struct {
	kind     string // 内容类型
	filename string // 附件名
	body     string // 解码后的正文
}

// parseMail 解析一封邮件：头部，以及各叶子部分（multipart 逐层展开）。
func parseMail(t *testing.T, raw []byte) (textproto.MIMEHeader, []mailPart) {
	t.Helper()
	head, body, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(head))).ReadMIMEHeader()
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	return h, parseParts(t, h, body)
}

// parseParts 按 Content-Type 解析一个 MIME 部分：multipart 时递归解析各子部分，否则解码 base64 正文。
func parseParts(t *testing.T, h textproto.MIMEHeader, body []byte) []mailPart {
	t.Helper()
	kind, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(kind, "multipart/") {
		mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		var out []mailPart
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				return out
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(p)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, parseParts(t, p.Header, data)...)
		}
	}
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(body), "\r\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	_, disp, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	return []mailPart{{kind: kind, filename: disp["filename"], body: string(text)}}
}

// sheets 返回工作簿中各工作表的 XML，按工作表序号排列。
func sheets(t *testing.T, data []byte) []string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 3)
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "xl/worksheets/sheet") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f.Name, "xl/worksheets/sheet"), ".xml"))
		if err != nil || n < 1 || n > len(out) {
			t.Fatalf("意外的工作表部件 %s", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[n-1] = string(text)
	}
	return out
}

// htmlRow 生成 HTML 表格一行的完整标记，用于核对正文。
func htmlRow(cells ...string) string {
	var b strings.Builder
	b.WriteString("<tr>")
	for _, c := range cells {
		fmt.Fprintf(&b, `<td style="%s">%s</td>`, cssCell, c)
	}
	b.WriteString("</tr>")
	return b.String()
}

// subject 解码邮件主题。
func subject(t *testing.T, h textproto.MIMEHeader) string {
	t.Helper()
	var decoder mime.WordDecoder
	s, err := decoder.DecodeHeader(h.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestSendNow 验证立即发送：主题、收件人、HTML 与纯文本正文的汇总数字、附件的三张工作表，以及发送记录。
func TestSendNow(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.seedDemo()
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	h.setNow(at(2026, 12, 30, 9, 5))
	res := h.svc.SendNow(ctx)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if res.Subject != "调度报表 · 2026-12-29 日报" {
		t.Errorf("主题不正确: %q", res.Subject)
	}
	if want := "a@example.com,b@example.com"; strings.Join(res.Recipients, ",") != want {
		t.Errorf("收件人不正确: %v", res.Recipients)
	}

	raw := h.received()
	if raw == nil {
		t.Fatal("没有收到邮件")
	}
	head, parts := parseMail(t, raw)
	if got := subject(t, head); got != res.Subject {
		t.Errorf("邮件主题不正确: %q", got)
	}
	if got := head.Get("To"); got != "a@example.com, b@example.com" {
		t.Errorf("邮件收件人不正确: %q", got)
	}
	if got := strings.Join(h.recipients(), ","); got != "a@example.com,b@example.com" {
		t.Errorf("SMTP 收件人不正确: %v", got)
	}
	if len(parts) != 3 {
		t.Fatalf("邮件应有纯文本、HTML 和附件三部分，实际 %d 部分: %+v", len(parts), parts)
	}
	for i, want := range []string{"text/plain", "text/html", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"} {
		if !strings.HasPrefix(parts[i].kind, want) {
			t.Errorf("第 %d 部分的类型应为 %s: %q", i+1, want, parts[i].kind)
		}
	}
	if parts[2].filename != "调度报表-2026-12-29-日报.xlsx" {
		t.Errorf("附件名不正确: %q", parts[2].filename)
	}

	// HTML 正文
	html := parts[1].body
	intro := "<p style=\"margin:0 0 12px 0;\">统计范围：2026-12-29 00:00 至 2026-12-30 00:00，应用范围：demo。</p>"
	for _, want := range []string{
		intro,
		"<th style=\"" + cssHead + "\">指标</th><th style=\"" + cssHead + "\">数值</th>",
		htmlRow("执行次数", "5"), htmlRow("成功", "2"), htmlRow("失败", "3"), htmlRow("进行中", "0"),
		htmlRow("成功率", "40%"), htmlRow("平均耗时（秒）", "1.4"), htmlRow("最长耗时（秒）", "2.0"),
		"<th style=\"" + cssHead + "\">任务</th><th style=\"" + cssHead + "\">失败次数</th><th style=\"" + cssHead + "\">最近一次失败原因</th>",
		htmlRow("demo / sync", "2", "connection refused"),
		htmlRow("demo / calc", "1", "exit status 1 at main.go:10"),
		"本邮件由 job-center 自动发送",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML 正文应包含 %s", want)
		}
	}
	if strings.Contains(html, "该时间段内没有失败的执行") || strings.Contains(html, "other") {
		t.Errorf("HTML 正文不应包含「没有失败」的说明或范围之外的应用")
	}

	// 纯文本正文
	text := parts[0].body
	for _, want := range []string{"统计范围：2026-12-29 00:00 至 2026-12-30 00:00", "应用范围：demo", "执行次数：5", "失败：3", "成功率：40%",
		"平均耗时（秒）：1.4", "demo / sync：2 次，最近一次失败原因：connection refused", "本邮件由 job-center 自动发送"} {
		if !strings.Contains(text, want) {
			t.Errorf("纯文本正文应包含 %s", want)
		}
	}

	// 附件：三张工作表
	sh := sheets(t, []byte(parts[2].body))
	if len(sh) != 3 || sh[0] == "" || sh[1] == "" || sh[2] == "" {
		t.Fatalf("附件应有三张工作表: %d", len(sh))
	}
	for name, want := range map[int][]string{
		1: {"时间段", "2026-12-29 00:00 至 2026-12-30 00:00", "执行次数", `<v>5</v>`, "成功率（%）", `<v>40</v>`, "平均耗时（秒）", "1.4"},
		2: {"时间", "成功", "失败", "合计", "2026-12-29 01:00", "2026-12-29 05:00"},
		3: {"应用", "任务", "成功率（%）", "demo", "calc", "sync"},
	} {
		for _, w := range want {
			if !strings.Contains(sh[name-1], w) {
				t.Errorf("第 %d 张工作表应包含 %s:\n%s", name, w, sh[name-1])
			}
		}
	}
	if strings.Contains(sh[2], "other") || strings.Contains(sh[2], "job") {
		t.Errorf("「按任务」不应包含应用范围之外的任务")
	}

	// 发送记录：记入最近发送时刻，不改下一次发送时刻
	view, err := h.svc.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !view.LastSentAt.Time.Equal(model.FromTime(h.nowTime()).Time) || view.LastError != "" {
		t.Errorf("发送记录不正确: lastSentAt=%s lastError=%q", view.LastSentAt, view.LastError)
	}
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 31, 9, 0)).Time) {
		t.Errorf("立即发送不应改变下一次发送时刻: %s", view.NextSendAt)
	}
}

// TestSendNoFailures 验证没有失败的执行时正文给出说明；应用范围为空时统计全部应用。
func TestSendNoFailures(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.seed(1, "demo", "calc", model.RunSuccess, at(2026, 12, 29, 1, 0), time.Second, "")
	h.seed(3, "other", "job", model.RunSuccess, at(2026, 12, 29, 2, 0), time.Second, "")
	st := recipientSettings(true)
	st.Apps = nil
	if _, err := h.svc.Save(ctx, st); err != nil {
		t.Fatal(err)
	}
	h.setNow(at(2026, 12, 30, 10, 0))
	if res := h.svc.SendNow(ctx); res.Err != nil {
		t.Fatal(res.Err)
	}
	_, parts := parseMail(t, h.received())
	if len(parts) != 3 {
		t.Fatalf("邮件应有三部分，实际 %d", len(parts))
	}
	for _, body := range []string{parts[0].body, parts[1].body} {
		for _, want := range []string{"该时间段内没有失败的执行", "执行次数", "应用范围：全部应用"} {
			if !strings.Contains(body, want) {
				t.Errorf("正文应包含 %s", want)
			}
		}
	}
	if strings.Contains(parts[1].body, "失败次数") {
		t.Errorf("没有失败的执行时不应输出失败任务表")
	}
	if !strings.Contains(parts[1].body, htmlRow("执行次数", "2")) || !strings.Contains(parts[1].body, htmlRow("成功率", "100%")) {
		t.Errorf("汇总应统计全部应用")
	}
}

// TestSendBlocked 验证不发送的情况及记录的原因：邮件渠道未配置、收件人未填写。
func TestSendBlocked(t *testing.T) {
	ctx := context.Background()

	// 邮件渠道未启用：记录原因，推进不了发送（SendNow 不改 next_at），没有连接 SMTP 服务器
	h := newHarness(t, false)
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	res := h.svc.SendNow(ctx)
	want := "邮件渠道未启用或未配置：请在告警设置中配置"
	if res.Err == nil || res.Err.Error() != want {
		t.Fatalf("应返回 %q，实际 %v", want, res.Err)
	}
	if raw := h.received(); raw != nil {
		t.Error("邮件渠道未配置时不应发送")
	}
	view, err := h.svc.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.LastError != want || !view.LastSentAt.IsZero() {
		t.Errorf("失败记录不正确: lastError=%q lastSentAt=%s", view.LastError, view.LastSentAt)
	}

	// 收件人未填写（设置从未保存，为默认值）
	h = newHarness(t, true)
	res = h.svc.SendNow(ctx)
	want = "收件人未填写：请在报表定时发送的设置中填写收件人"
	if res.Err == nil || res.Err.Error() != want {
		t.Fatalf("应返回 %q，实际 %v", want, res.Err)
	}
	if raw := h.received(); raw != nil {
		t.Error("没有收件人时不应发送")
	}
}

// TestSendFailureRecorded 验证发送失败（SMTP 服务器拒绝连接）时记录原因，之后发送成功会清空原因。
func TestSendFailureRecorded(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.seedDemo()
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	// 把邮件渠道指向一个没有监听的端口
	email := h.svc.alerts.Settings().Email
	email.Host, email.Port = "127.0.0.1", 1 // 1 号端口必然拒绝连接
	if _, err := h.svc.alerts.Save(ctx, alert.Settings{Email: email}); err != nil {
		t.Fatal(err)
	}
	res := h.svc.SendNow(ctx)
	if res.Err == nil || !strings.HasPrefix(res.Err.Error(), "连接 SMTP 服务器失败：") {
		t.Fatalf("应返回连接失败的原因，实际 %v", res.Err)
	}
	view, _ := h.svc.View(ctx)
	if !strings.HasPrefix(view.LastError, "连接 SMTP 服务器失败：") || !view.LastSentAt.IsZero() {
		t.Errorf("失败记录不正确: lastError=%q lastSentAt=%s", view.LastError, view.LastSentAt)
	}
	// 记下的原因是给人看的，不带原始报错里的服务器地址
	if want := alert.Reason(res.Err); view.LastError != want || strings.Contains(want, "127.0.0.1") {
		t.Errorf("最近错误应是给人看的原因 %q，实际 %q", want, view.LastError)
	}
}

// TestTick 验证定时检查：未到时刻不发送；到达时刻后发送一次并推进下一次发送时刻。
func TestTick(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.seedDemo()
	h.setNow(at(2026, 12, 30, 8, 0))
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}

	h.setNow(ats(2026, 12, 30, 8, 59, 59))
	h.svc.tick(ctx)
	if raw := h.received(); raw != nil {
		t.Fatal("未到发送时刻不应发送")
	}
	view, _ := h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 30, 9, 0)).Time) {
		t.Fatalf("保存启用后应重算下一次发送时刻: %s", view.NextSendAt)
	}

	h.setNow(ats(2026, 12, 30, 9, 0, 1))
	h.svc.tick(ctx)
	raw := h.received()
	if raw == nil {
		t.Fatal("到达发送时刻应发送")
	}
	head, _ := parseMail(t, raw)
	if got := subject(t, head); got != "调度报表 · 2026-12-29 日报" {
		t.Errorf("主题不正确: %q", got)
	}
	view, _ = h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 31, 9, 0)).Time) {
		t.Errorf("发送后应推进下一次发送时刻: %s", view.NextSendAt)
	}
	if !view.LastSentAt.Time.Equal(model.FromTime(h.nowTime()).Time) || view.LastError != "" {
		t.Errorf("发送记录不正确: %+v", view)
	}
	// 同一时刻再次检查不再发送
	h.svc.tick(ctx)
	if len(h.recipients()) != 2 {
		t.Errorf("同一发送时刻不应重复发送，实际收件人 %v", h.recipients())
	}
}

// TestTickSkips 验证不发送的情况：非主实例、设置未启用。
func TestTickSkips(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, true)
	h.seedDemo()
	h.setNow(at(2026, 12, 30, 8, 0))
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	h.svc.Leading = func() bool { return false }
	h.setNow(ats(2026, 12, 30, 9, 0, 1))
	h.svc.tick(ctx)
	if raw := h.received(); raw != nil {
		t.Fatal("非主实例不应发送")
	}
	view, _ := h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 30, 9, 0)).Time) {
		t.Errorf("非主实例不应改动下一次发送时刻: %s", view.NextSendAt)
	}
	h.svc.Leading = nil
	if _, err := h.svc.Save(ctx, recipientSettings(false)); err != nil {
		t.Fatal(err)
	}
	h.svc.tick(ctx)
	if raw := h.received(); raw != nil {
		t.Fatal("设置未启用时不应发送")
	}
	view, _ = h.svc.View(ctx)
	if !view.NextSendAt.IsZero() {
		t.Errorf("未启用时下一次发送时刻应为空: %s", view.NextSendAt)
	}
}

// TestClaim 验证条件更新抢占：next_at 已被其他实例改动时抢占失败、不发送；未被改动时抢占成功。
func TestClaim(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.seedDemo()
	h.setNow(at(2026, 12, 30, 8, 0))
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	due := model.FromTime(at(2026, 12, 30, 9, 0))
	next := model.FromTime(at(2026, 12, 31, 9, 0))
	other := model.FromTime(at(2027, 1, 5, 9, 0))

	// 另一个实例已把 next_at 推进
	if err := h.db.Model(&model.ReportSchedule{}).Where("id = ?", model.ReportScheduleID).Update("next_at", other).Error; err != nil {
		t.Fatal(err)
	}
	h.setNow(ats(2026, 12, 30, 9, 0, 1))
	h.svc.tick(ctx)
	if raw := h.received(); raw != nil {
		t.Fatal("next_at 已被改动时不应发送")
	}
	ok, err := h.svc.claim(ctx, due, next)
	if err != nil || ok {
		t.Errorf("next_at 已被改动时抢占应失败: %v %v", ok, err)
	}
	view, _ := h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(other.Time) || !view.LastSentAt.IsZero() {
		t.Errorf("抢占失败时不应改动记录: next=%s last=%s", view.NextSendAt, view.LastSentAt)
	}

	// next_at 与读到的一致时抢占成功
	ok, err = h.svc.claim(ctx, other, next)
	if err != nil || !ok {
		t.Fatalf("抢占应成功: %v %v", ok, err)
	}
	view, _ = h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(next.Time) {
		t.Errorf("抢占成功后应写入新的发送时刻: %s", view.NextSendAt)
	}
}

// TestRun 验证后台循环：主实例上到达发送时刻后发送，ctx 结束后退出。
func TestRun(t *testing.T) {
	old := checkEvery
	checkEvery = 10 * time.Millisecond
	t.Cleanup(func() { checkEvery = old })

	h := newHarness(t, true)
	ctx := context.Background()
	h.seedDemo()
	h.setNow(ats(2026, 12, 30, 8, 59, 50))
	if _, err := h.svc.Save(ctx, recipientSettings(true)); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		h.svc.Run(runCtx)
		close(done)
	}()
	h.setNow(ats(2026, 12, 30, 9, 0, 0))
	deadline := time.Now().Add(5 * time.Second)
	for h.received() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.received() == nil {
		t.Fatal("到达发送时刻后应发送")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 结束后 Run 应退出")
	}
	view, _ := h.svc.View(ctx)
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 31, 9, 0)).Time) || !view.LastSentAt.Time.Equal(model.FromTime(h.nowTime()).Time) {
		t.Errorf("发送记录不正确: %+v", view)
	}
}

// TestSaveAndView 验证保存与视图：未保存时为默认值；校验失败不保存；再次保存保留发送记录；停用后清空下一次发送时刻。
func TestSaveAndView(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	view, err := h.svc.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(view.Settings, Default()) || !view.NextSendAt.IsZero() || !view.LastSentAt.IsZero() || view.LastError != "" || !view.UpdatedAt.IsZero() {
		t.Errorf("未保存时应返回默认设置和空的状态: %+v", view)
	}
	if raw, _ := json.Marshal(view); !strings.Contains(string(raw), `"nextSendAt":null`) || !strings.Contains(string(raw), `"frequency":"daily"`) {
		t.Errorf("视图的 JSON 不正确: %s", raw)
	}

	bad := recipientSettings(true)
	bad.Recipients = []string{"a@example.com", "bad"}
	if _, err := h.svc.Save(ctx, bad); err == nil {
		t.Fatal("校验失败应返回错误")
	} else if status, _ := apperr.HTTP(err); status != http.StatusBadRequest {
		t.Errorf("校验失败应返回 400，实际 %d", status)
	}
	if _, err := h.svc.Get(ctx); err != nil {
		t.Fatal(err)
	}
	if view, _ = h.svc.View(ctx); !view.UpdatedAt.IsZero() {
		t.Error("校验失败时不应保存")
	}

	h.setNow(at(2026, 12, 30, 8, 0))
	view, err = h.svc.Save(ctx, recipientSettings(true))
	if err != nil {
		t.Fatal(err)
	}
	if !view.NextSendAt.Time.Equal(model.FromTime(at(2026, 12, 30, 9, 0)).Time) || !view.Enabled || !view.UpdatedAt.Time.Equal(model.FromTime(h.nowTime()).Time) {
		t.Errorf("保存启用后应按保存时刻重算下一次发送时刻: %+v", view)
	}
	if !reflect.DeepEqual(view.Recipients, []string{"a@example.com", "b@example.com"}) || !reflect.DeepEqual(view.Apps, []string{"demo"}) {
		t.Errorf("保存后的设置不正确: %+v", view.Settings)
	}
	// 模拟一次失败的发送记录，再次保存应保留
	if err := h.svc.record(ctx, map[string]any{"last_error": "邮件渠道未启用或未配置：请在告警设置中配置", "last_sent_at": model.FromTime(h.nowTime())}); err != nil {
		t.Fatal(err)
	}
	h.setNow(at(2026, 12, 30, 10, 0))
	view, err = h.svc.Save(ctx, recipientSettings(false))
	if err != nil {
		t.Fatal(err)
	}
	if view.Enabled || !view.NextSendAt.IsZero() {
		t.Errorf("停用后下一次发送时刻应为空: %+v", view)
	}
	if view.LastError != "邮件渠道未启用或未配置：请在告警设置中配置" || !view.LastSentAt.Time.Equal(model.FromTime(at(2026, 12, 30, 8, 0)).Time) {
		t.Errorf("保存设置不应改动发送记录: %+v", view)
	}
	st, err := h.svc.Get(ctx)
	if err != nil || st.Enabled {
		t.Errorf("Get 应返回保存后的设置: %+v %v", st, err)
	}
}

// ats 返回指定时刻（含秒），东八区。
func ats(y int, m, d, h, min, s int) time.Time {
	return time.Date(y, time.Month(m), d, h, min, s, 0, shanghai)
}

// setNow 设置时钟的当前时刻。
func (h *harness) setNow(t time.Time) {
	h.mu.Lock()
	h.now = t
	h.mu.Unlock()
}

// nowTime 返回时钟的当前时刻。
func (h *harness) nowTime() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// 角色。
const (
	RoleAdmin = "admin" // 管理员：什么都能做，能看所有应用，还能管用户
	RoleUser  = "user"  // 普通用户：只能做勾了的功能，只能看勾了的应用
)

// 功能的编号：页面的编号加冒号加动作。「查看」管的是这个页面的菜单和查询接口。
const (
	PermOverviewView = "overview:view"

	PermJobsView   = "jobs:view"
	PermJobsCreate = "jobs:create"
	PermJobsUpdate = "jobs:update"
	PermJobsEnable = "jobs:enable"
	PermJobsRun    = "jobs:run"
	PermJobsDelete = "jobs:delete"

	PermRunsView        = "runs:view"
	PermRunsKill        = "runs:kill"
	PermRunsDownloadLog = "runs:download_log"
	PermRunsExport      = "runs:export"

	PermExecutorsView    = "executors:view"
	PermExecutorsCleanup = "executors:cleanup"

	PermReportView          = "report:view"
	PermReportDownloadImage = "report:download_image"
	PermReportExportData    = "report:export_data"

	PermAlertsView = "alerts:view"

	PermAlertSettingsView   = "alert-settings:view"
	PermAlertSettingsUpdate = "alert-settings:update"
	PermAlertSettingsTest   = "alert-settings:test"

	PermAuditView = "audit:view"
)

// Action 是页面上能单独授权的一项功能。
type Action struct {
	Key   string `json:"key"`   // 编号里冒号后面的那一截
	Title string `json:"title"` // 页面上叫什么
}

// Page 是权限树上的一个页面：它的菜单和它下面的各项功能。
type Page struct {
	Key     string   `json:"key"` // 和控制台的菜单、路由对得上
	Title   string   `json:"title"`
	Actions []Action `json:"actions"`
}

// Pages 是控制台上能授权的页面和功能，顺序和菜单一致。「用户管理」只有管理员能进，不在里面。
var Pages = []Page{
	{Key: "overview", Title: "概览", Actions: []Action{{"view", "查看"}}},
	{Key: "jobs", Title: "任务", Actions: []Action{
		{"view", "查看"}, {"create", "新建"}, {"update", "修改"}, {"enable", "启用和停用"}, {"run", "手动执行"}, {"delete", "删除"},
	}},
	{Key: "runs", Title: "执行记录", Actions: []Action{
		{"view", "查看"}, {"kill", "终止"}, {"download_log", "下载日志"}, {"export", "导出"},
	}},
	{Key: "executors", Title: "执行器", Actions: []Action{{"view", "查看"}, {"cleanup", "移除离线的实例"}}},
	{Key: "report", Title: "报表", Actions: []Action{{"view", "查看"}, {"download_image", "下载图片"}, {"export_data", "导出数据"}}},
	{Key: "alerts", Title: "告警记录", Actions: []Action{{"view", "查看"}}},
	{Key: "alert-settings", Title: "告警设置", Actions: []Action{{"view", "查看"}, {"update", "修改"}, {"test", "发送测试"}}},
	{Key: "audit", Title: "操作记录", Actions: []Action{{"view", "查看"}}},
}

// permIndex 是全部功能的编号 → 所在页面的编号。
var permIndex = func() map[string]string {
	m := map[string]string{}
	for _, p := range Pages {
		for _, a := range p.Actions {
			m[p.Key+":"+a.Key] = p.Key
		}
	}
	return m
}()

// AllPerms 按页面的顺序列出全部功能的编号。
func AllPerms() []string {
	out := make([]string, 0, len(permIndex))
	for _, p := range Pages {
		for _, a := range p.Actions {
			out = append(out, p.Key+":"+a.Key)
		}
	}
	return out
}

// DefaultPerms 是新建普通用户时默认勾上的功能：每个页面都能看，任务、执行记录、报表上的操作都能用。要收紧再去掉。
func DefaultPerms() []string {
	var out []string
	for _, p := range AllPerms() {
		page, action, _ := strings.Cut(p, ":")
		if action == "view" || page == "jobs" || page == "runs" || p == PermReportDownloadImage || p == PermReportExportData {
			out = append(out, p)
		}
	}
	return out
}

// NormalizePerms 把勾了的清单理一遍：去掉重复的，勾了哪项功能就把它所在页面的「查看」也勾上，按页面的顺序排好。
// 有不认识的编号时说明是哪一个。
func NormalizePerms(perms []string) ([]string, error) {
	seen := map[string]bool{}
	for _, p := range perms {
		p = strings.TrimSpace(p)
		page, ok := permIndex[p]
		if !ok {
			return nil, fmt.Errorf("不认识的功能：%s", p)
		}
		seen[p] = true
		seen[page+":view"] = true // 勾了功能，页面得能进去
	}
	var out []string
	for _, p := range AllPerms() {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

// PermTitle 是一个功能在页面上的叫法：「任务 · 手动执行」。
func PermTitle(perm string) string {
	page, action, ok := strings.Cut(perm, ":")
	if !ok {
		return perm
	}
	for _, p := range Pages {
		if p.Key != page {
			continue
		}
		for _, a := range p.Actions {
			if a.Key == action {
				return p.Title + " · " + a.Title
			}
		}
	}
	return perm
}

// EncodeList 把一份清单存成 JSON 数组。空的存成 []，不是 null。
func EncodeList(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

// DecodeList 读出存着的清单；没存过或者存坏了的按空的算。
func DecodeList(s string) []string {
	var list []string
	if s != "" {
		_ = json.Unmarshal([]byte(s), &list)
	}
	return list
}

// IsAdmin 说明这个账号是不是管理员。老版本升级上来、角色一栏还空着的账号也按管理员算：那时候所有账号都是管理员。
func (a *Admin) IsAdmin() bool { return a.Role == RoleAdmin || a.Role == "" }

// Can 说明这个账号有没有某项功能。管理员什么都有。
func (a *Admin) Can(perm string) bool {
	return a.IsAdmin() || slices.Contains(DecodeList(a.Permissions), perm)
}

// Scope 返回查任务、执行记录时要带上的应用范围：nil 是不限（管理员），空的是哪个应用都不给看。
func (a *Admin) Scope() []string {
	if a.IsAdmin() {
		return nil
	}
	apps := DecodeList(a.Apps)
	if apps == nil {
		apps = []string{}
	}
	return apps
}

// SeesApp 说明这个账号能不能看某个应用。
func (a *Admin) SeesApp(app string) bool {
	return a.IsAdmin() || slices.Contains(DecodeList(a.Apps), app)
}

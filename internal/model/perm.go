package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// 角色。
const (
	RoleAdmin = "admin" // 管理员：拥有全部功能，可查看所有应用，可管理用户
	RoleUser  = "user"  // 普通用户：仅可使用选中的功能，仅可查看选中的应用
)

// 功能的编号：页面编号加冒号加动作。「查看」控制该页面的菜单和查询接口。
const (
	PermOverviewView = "overview:view"

	PermJobsView   = "jobs:view"
	PermJobsCreate = "jobs:create"
	PermJobsUpdate = "jobs:update"
	PermJobsEnable = "jobs:enable"
	PermJobsRun    = "jobs:run"
	PermJobsDelete = "jobs:delete"

	PermDependenciesView = "dependencies:view"

	PermRunsView        = "runs:view"
	PermRunsKill        = "runs:kill"
	PermRunsDownloadLog = "runs:download_log"
	PermRunsExport      = "runs:export"
	PermRunsDelete      = "runs:delete"

	PermExecutorsView    = "executors:view"
	PermExecutorsCleanup = "executors:cleanup"

	PermReportView          = "report:view"
	PermReportDownloadImage = "report:download_image"
	PermReportExportData    = "report:export_data"
	PermReportSchedule      = "report:schedule"

	PermAlertsView   = "alerts:view"
	PermAlertsDelete = "alerts:delete"

	PermAlertSettingsView   = "alert-settings:view"
	PermAlertSettingsUpdate = "alert-settings:update"
	PermAlertSettingsTest   = "alert-settings:test"

	PermAuditView = "audit:view"
)

// Action 是控制台上可单独授权的一项功能。
type Action struct {
	Key   string `json:"key"`   // 编号中冒号后面的部分
	Title string `json:"title"` // 控制台上的显示名称
}

// Page 是权限树上的一个页面：包含该页面的菜单及其下的各项功能。
type Page struct {
	Key     string   `json:"key"` // 与控制台的菜单、路由一致
	Title   string   `json:"title"`
	Actions []Action `json:"actions"`
}

// Pages 是控制台上可授权的页面和功能，顺序与菜单一致。「用户管理」仅管理员可访问，不在其中。
var Pages = []Page{
	{Key: "overview", Title: "概览", Actions: []Action{{"view", "查看"}}},
	{Key: "jobs", Title: "任务", Actions: []Action{
		{"view", "查看"}, {"create", "新建"}, {"update", "修改"}, {"enable", "启用停用"}, {"run", "手动执行"}, {"delete", "删除"},
	}},
	{Key: "dependencies", Title: "依赖关系", Actions: []Action{{"view", "查看"}}},
	{Key: "runs", Title: "执行记录", Actions: []Action{
		{"view", "查看"}, {"kill", "终止"}, {"download_log", "下载日志"}, {"export", "导出"}, {"delete", "删除"},
	}},
	{Key: "executors", Title: "执行器", Actions: []Action{{"view", "查看"}, {"cleanup", "移除离线实例"}}},
	{Key: "report", Title: "报表", Actions: []Action{{"view", "查看"}, {"download_image", "下载图片"}, {"export_data", "导出数据"}, {"schedule", "定时发送"}}},
	{Key: "alerts", Title: "告警记录", Actions: []Action{{"view", "查看"}, {"delete", "删除"}}},
	{Key: "alert-settings", Title: "告警设置", Actions: []Action{{"view", "查看"}, {"update", "修改"}, {"test", "发送测试消息"}}},
	{Key: "audit", Title: "操作日志", Actions: []Action{{"view", "查看"}}},
}

// permIndex 是全部功能编号到所在页面编号的映射。
var permIndex = func() map[string]string {
	m := map[string]string{}
	for _, p := range Pages {
		for _, a := range p.Actions {
			m[p.Key+":"+a.Key] = p.Key
		}
	}
	return m
}()

// AllPerms 按页面顺序列出全部功能的编号。
func AllPerms() []string {
	out := make([]string, 0, len(permIndex))
	for _, p := range Pages {
		for _, a := range p.Actions {
			out = append(out, p.Key+":"+a.Key)
		}
	}
	return out
}

// DefaultPerms 是新建普通用户时默认选中的功能：每个页面均可查看，任务、执行记录、报表下的功能均可使用，执行记录的删除除外。可按需调整。
func DefaultPerms() []string {
	var out []string
	for _, p := range AllPerms() {
		page, action, _ := strings.Cut(p, ":")
		if action == "view" || page == "jobs" || (page == "runs" && p != PermRunsDelete) ||
			p == PermReportDownloadImage || p == PermReportExportData {
			out = append(out, p)
		}
	}
	return out
}

// NormalizePerms 整理选中的功能清单：去重，选中某项功能时自动选中其所在页面的「查看」，按页面顺序排序。
// 存在无法识别的编号时返回该编号。
func NormalizePerms(perms []string) ([]string, error) {
	seen := map[string]bool{}
	for _, p := range perms {
		p = strings.TrimSpace(p)
		page, ok := permIndex[p]
		if !ok {
			return nil, fmt.Errorf("无法识别的功能：%s", p)
		}
		seen[p] = true
		seen[page+":view"] = true // 选中功能后须能访问其页面
	}
	var out []string
	for _, p := range AllPerms() {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

// PermTitle 返回功能在控制台上的显示名称：「任务 · 手动执行」。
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

// EncodeList 将清单编码为 JSON 数组。空清单编码为 []，而非 null。
func EncodeList(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

// DecodeList 解析存储的清单；未存储或解析失败时视为空。
func DecodeList(s string) []string {
	var list []string
	if s != "" {
		_ = json.Unmarshal([]byte(s), &list)
	}
	return list
}

// IsAdmin 判断用户是否为管理员。由旧版本升级、角色列为空的用户视为管理员：旧版本中所有用户均为管理员。
func (a *Admin) IsAdmin() bool { return a.Role == RoleAdmin || a.Role == "" }

// Can 判断用户是否拥有某项功能。管理员拥有全部功能。
func (a *Admin) Can(perm string) bool {
	return a.IsAdmin() || slices.Contains(DecodeList(a.Permissions), perm)
}

// Scope 返回查询任务、执行记录时的应用范围：nil 表示不限（管理员），空表示不可查看任何应用。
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

// SeesApp 判断用户是否可查看某个应用。
func (a *Admin) SeesApp(app string) bool {
	return a.IsAdmin() || slices.Contains(DecodeList(a.Apps), app)
}

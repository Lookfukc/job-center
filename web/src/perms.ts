// 控制台的功能编号：页面标识加冒号加动作。与中心 internal/model/perm.go 一一对应，
// 页面按钮按该值显示，接口按同一份勾选结果允许访问。
import type { AdminProfile } from "@/types/auth";

export const P = {
  overviewView: "overview:view",

  jobsView: "jobs:view",
  jobsCreate: "jobs:create",
  jobsUpdate: "jobs:update",
  jobsEnable: "jobs:enable",
  jobsRun: "jobs:run",
  jobsDelete: "jobs:delete",

  dependenciesView: "dependencies:view",

  runsView: "runs:view",
  runsKill: "runs:kill",
  runsDownloadLog: "runs:download_log",
  runsExport: "runs:export",
  runsDelete: "runs:delete",

  executorsView: "executors:view",
  executorsCleanup: "executors:cleanup",

  reportView: "report:view",
  reportDownloadImage: "report:download_image",
  reportExportData: "report:export_data",
  reportSchedule: "report:schedule",

  alertsView: "alerts:view",
  alertsDelete: "alerts:delete",

  alertSettingsView: "alert-settings:view",
  alertSettingsUpdate: "alert-settings:update",
  alertSettingsTest: "alert-settings:test",

  auditView: "audit:view",
} as const;

export interface PageAction {
  /** 编号中冒号后的其余部分 */
  key: string;
  title: string;
}

export interface PermPage {
  key: string;
  /** 页面地址，同时作为菜单项的编号 */
  path: string;
  title: string;
  /** 该页面下可单独授权的功能。首项固定为「查看」：控制菜单和查询接口。 */
  actions: PageAction[];
}

// 可授权的页面，顺序与菜单一致。「用户管理」仅管理员可访问，不在此列。
export const PERM_PAGES: PermPage[] = [
  { key: "overview", path: "/overview", title: "概览", actions: [{ key: "view", title: "查看" }] },
  {
    key: "jobs",
    path: "/jobs",
    title: "任务",
    actions: [
      { key: "view", title: "查看" },
      { key: "create", title: "新建" },
      { key: "update", title: "修改" },
      { key: "enable", title: "启用停用" },
      { key: "run", title: "手动执行" },
      { key: "delete", title: "删除" },
    ],
  },
  { key: "dependencies", path: "/dependencies", title: "依赖关系", actions: [{ key: "view", title: "查看" }] },
  {
    key: "runs",
    path: "/runs",
    title: "执行记录",
    actions: [
      { key: "view", title: "查看" },
      { key: "kill", title: "终止" },
      { key: "download_log", title: "下载日志" },
      { key: "export", title: "导出" },
      { key: "delete", title: "删除" },
    ],
  },
  {
    key: "executors",
    path: "/executors",
    title: "执行器",
    actions: [
      { key: "view", title: "查看" },
      { key: "cleanup", title: "移除离线实例" },
    ],
  },
  {
    key: "alerts",
    path: "/alerts",
    title: "告警记录",
    actions: [
      { key: "view", title: "查看" },
      { key: "delete", title: "删除" },
    ],
  },
  {
    key: "alert-settings",
    path: "/alert-settings",
    title: "告警设置",
    actions: [
      { key: "view", title: "查看" },
      { key: "update", title: "修改" },
      { key: "test", title: "发送测试消息" },
    ],
  },
  {
    key: "report",
    path: "/report",
    title: "报表",
    actions: [
      { key: "view", title: "查看" },
      { key: "download_image", title: "下载图片" },
      { key: "export_data", title: "导出数据" },
      { key: "schedule", title: "定时发送" },
    ],
  },
  { key: "audit", path: "/audit", title: "操作日志", actions: [{ key: "view", title: "查看" }] },
];

export const perm = (page: string, action: string) => `${page}:${action}`;

/** 功能在页面上的名称：「任务 · 手动执行」 */
export function permTitle(id: string): string {
  const i = id.indexOf(":");
  const page = PERM_PAGES.find((p) => p.key === id.slice(0, i));
  const action = page?.actions.find((a) => a.key === id.slice(i + 1));
  return action && page ? `${page.title} · ${action.title}` : id;
}

/** 新建普通用户默认勾选的功能：每个页面的查看，任务和执行记录下的全部功能（执行记录的删除除外），报表的下载图片、导出数据。与中心计算的默认值一致。 */
export const DEFAULT_PERMS: string[] = PERM_PAGES.flatMap((p) =>
  p.actions
    .filter(
      (a) => a.key === "view" || p.key === "jobs" || (p.key === "runs" && a.key !== "delete") || (p.key === "report" && (a.key === "download_image" || a.key === "export_data")),
    )
    .map((a) => perm(p.key, a.key)),
);

export function isAdminUser(user: AdminProfile | null | undefined): boolean {
  return !!user && (user.role === "admin" || user.role === "");
}

export function canUser(user: AdminProfile | null | undefined, id: string): boolean {
  return isAdminUser(user) || !!user?.permissions?.includes(id);
}

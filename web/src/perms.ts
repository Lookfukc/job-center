// 控制台的功能编号：页面的编号加冒号加动作。和中心里的 internal/model/perm.go 一一对应，
// 页面上的按钮按它显示，接口那边按同一份勾选放行。
import type { AdminProfile } from "@/types/auth";

export const P = {
  overviewView: "overview:view",

  jobsView: "jobs:view",
  jobsCreate: "jobs:create",
  jobsUpdate: "jobs:update",
  jobsEnable: "jobs:enable",
  jobsRun: "jobs:run",
  jobsDelete: "jobs:delete",

  runsView: "runs:view",
  runsKill: "runs:kill",
  runsDownloadLog: "runs:download_log",
  runsExport: "runs:export",

  executorsView: "executors:view",
  executorsCleanup: "executors:cleanup",

  reportView: "report:view",
  reportDownloadImage: "report:download_image",
  reportExportData: "report:export_data",

  alertsView: "alerts:view",

  alertSettingsView: "alert-settings:view",
  alertSettingsUpdate: "alert-settings:update",
  alertSettingsTest: "alert-settings:test",

  auditView: "audit:view",
} as const;

export interface PageAction {
  /** 编号里冒号后面的那一截 */
  key: string;
  title: string;
}

export interface PermPage {
  key: string;
  /** 这个页面的地址，也是菜单项的编号 */
  path: string;
  title: string;
  /** 这个页面下面能单独授权的功能。第一项固定是「查看」：它管菜单和查询接口 */
  actions: PageAction[];
}

// 能授权的页面，顺序和菜单一致。「用户管理」只有管理员能进，不在这里。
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
      { key: "enable", title: "启用和停用" },
      { key: "run", title: "手动执行" },
      { key: "delete", title: "删除" },
    ],
  },
  {
    key: "runs",
    path: "/runs",
    title: "执行记录",
    actions: [
      { key: "view", title: "查看" },
      { key: "kill", title: "终止" },
      { key: "download_log", title: "下载日志" },
      { key: "export", title: "导出" },
    ],
  },
  {
    key: "executors",
    path: "/executors",
    title: "执行器",
    actions: [
      { key: "view", title: "查看" },
      { key: "cleanup", title: "移除离线的实例" },
    ],
  },
  { key: "alerts", path: "/alerts", title: "告警记录", actions: [{ key: "view", title: "查看" }] },
  {
    key: "alert-settings",
    path: "/alert-settings",
    title: "告警设置",
    actions: [
      { key: "view", title: "查看" },
      { key: "update", title: "修改" },
      { key: "test", title: "发送测试" },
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
    ],
  },
  { key: "audit", path: "/audit", title: "操作记录", actions: [{ key: "view", title: "查看" }] },
];

export const perm = (page: string, action: string) => `${page}:${action}`;

/** 功能在页面上的名字：「任务 · 手动执行」 */
export function permTitle(id: string): string {
  const i = id.indexOf(":");
  const page = PERM_PAGES.find((p) => p.key === id.slice(0, i));
  const action = page?.actions.find((a) => a.key === id.slice(i + 1));
  return action && page ? `${page.title} · ${action.title}` : id;
}

/** 新建的普通用户默认勾上的功能：每个页面的查看，任务和执行记录下的全部功能，报表的下载图片、导出数据。和中心算的默认值一致。 */
export const DEFAULT_PERMS: string[] = PERM_PAGES.flatMap((p) =>
  p.actions
    .filter((a) => a.key === "view" || p.key === "jobs" || p.key === "runs" || (p.key === "report" && a.key !== "view"))
    .map((a) => perm(p.key, a.key)),
);

export function isAdminUser(user: AdminProfile | null | undefined): boolean {
  return !!user && (user.role === "admin" || user.role === "");
}

export function canUser(user: AdminProfile | null | undefined, id: string): boolean {
  return isAdminUser(user) || !!user?.permissions?.includes(id);
}

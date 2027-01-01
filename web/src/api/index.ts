import { del, download, get, post, put } from "./request";
import type { AdminProfile, LoginPayload, Tokens, UserInput } from "@/types/auth";
import type { OperationLog, OperationLogParams } from "@/types/audit";
import type { PageData } from "@/types/common";
import type {
  AlertEvent,
  AlertSettings,
  AppView,
  DependencyGraph,
  InstanceView,
  JobCreatePayload,
  JobListParams,
  JobOverrides,
  JobView,
  LogsPage,
  ReportedJob,
  ReportScheduleSettings,
  ReportScheduleView,
  ReportSendResult,
  RunListParams,
  RunStats,
  RunView,
  SystemInfo,
} from "@/types";

// 调度中心的全部管理接口。每个函数直接返回响应中的 data。

export const authApi = {
  login: (payload: LoginPayload) => post<Tokens>("/auth/login", payload),
  logout: () => post<null>("/auth/logout", {}),
  profile: () => get<AdminProfile>("/auth/profile"),
  changePassword: (oldPassword: string, newPassword: string) =>
    put<null>("/auth/password", { oldPassword, newPassword }),
};

export const systemApi = {
  info: () => get<SystemInfo>("/system/info"),
};

export const appsApi = {
  list: () => get<AppView[]>("/apps"),
  instances: (params?: { app?: string; live?: boolean }) => get<InstanceView[]>("/instances", params),
  reported: (app: string) => get<ReportedJob[]>("/reported", { app }),
  // 移除一个离线实例。实例仍在线时中心会拒绝：下次心跳后会重新出现。
  removeInstance: (app: string, address: string) => del<null>("/instances", { params: { app, address } }),
  // 移除全部离线实例；指定 app 时仅移除该应用的实例
  cleanupInstances: (app?: string) => post<{ removed: number }>("/instances/cleanup", app ? { app } : {}),
};

export const jobsApi = {
  list: (params: JobListParams) => get<PageData<JobView>>("/jobs", params),
  get: (id: string) => get<JobView>(`/jobs/${id}`),
  create: (payload: JobCreatePayload) => post<JobView>("/jobs", payload),
  // 只包含修改的项；某项为 null 表示清空
  update: (id: string, overrides: JobOverrides) => put<JobView>(`/jobs/${id}`, overrides),
  remove: (id: string) => del<null>(`/jobs/${id}`),
  setEnabled: (id: string, enabled: boolean) => put<JobView>(`/jobs/${id}/enabled`, { enabled }),
  revert: (id: string) => post<JobView>(`/jobs/${id}/revert`, {}),
  // 手动执行一次。param 仅对本次执行生效，未指定时使用任务自身的参数；withDeps 为 true 时执行成功后触发下游任务。
  run: (id: string, param?: string, withDeps = false) =>
    post<RunView>(`/jobs/${id}/run`, { ...(param !== undefined ? { param } : {}), ...(withDeps ? { withDeps: true } : {}) }),
  // 某个应用的任务依赖图
  dependencies: (app: string) => get<DependencyGraph>(`/apps/${encodeURIComponent(app)}/dependencies`),
};

export const runsApi = {
  list: (params: RunListParams) => get<PageData<RunView>>("/runs", params),
  get: (runId: string) => get<RunView>(`/runs/${runId}`),
  // after 为上一次取到的最后一行的行号；为 0 时从头读取。
  logs: (runId: string, after = 0, limit?: number, signal?: AbortSignal) =>
    get<LogsPage>(`/runs/${runId}/logs`, { after, limit }, { signal }),
  // 本次执行的全部日志，下载为文本文件
  logText: (runId: string) => download(`/runs/${runId}/log.txt`),
  // 按筛选条件和触发时刻范围，将执行日志打包为 zip 下载
  exportLogs: (params: RunListParams) => download("/logs/export", params, 180000),
  // 一段时间内的执行统计（包含 from、不包含 to）。小时按浏览器时区归类：东八区为 480。
  stats: (params: { from: string; to?: string }) =>
    get<RunStats>("/stats/runs", { ...params, tzOffset: -new Date().getTimezoneOffset() }),
  kill: (runId: string, reason?: string) => post<RunView>(`/runs/${runId}/kill`, { reason }),
  // 删除指定的执行记录。包含未结束的执行时整批拒绝。
  delete: (ids: string[]) => post<{ deleted: number }>("/runs/delete", { ids }),
  // 删除符合筛选条件的已结束的执行记录；未结束的执行保留，计入 skipped
  clear: (params: RunListParams) => post<{ deleted: number; skipped: number }>("/runs/clear", params),
};

export type AlertChannel = "wecom" | "feishu" | "dingtalk" | "email";

export interface AlertEventParams {
  page?: number;
  pageSize?: number;
  status?: string;
  kind?: string;
  from?: string;
  to?: string;
}

export const alertsApi = {
  settings: () => get<AlertSettings>("/alerts/settings"),
  // 密钥和密码留空表示不修改
  saveSettings: (settings: AlertSettings) => put<AlertSettings>("/alerts/settings", settings),
  // 按表单中填写的设置向指定渠道发送一条测试消息，不保存
  test: (settings: AlertSettings, channel: AlertChannel) => post<null>("/alerts/test", { settings, channel }),
  events: (params: AlertEventParams) => get<PageData<AlertEvent>>("/alerts/events", params),
  deleteEvents: (ids: number[]) => post<{ deleted: number }>("/alerts/events/delete", { ids }),
  clearEvents: (params: AlertEventParams) => post<{ deleted: number }>("/alerts/events/clear", params),
};

// 报表定时发送邮件
export const reportApi = {
  schedule: () => get<ReportScheduleView>("/report/schedule"),
  saveSchedule: (settings: ReportScheduleSettings) => put<ReportScheduleView>("/report/schedule", settings),
  // 按已保存的设置立即发送一次
  send: () => post<ReportSendResult>("/report/send", {}),
};

// 用户管理接口：仅管理员可调用
export const usersApi = {
  // 分页返回；keyword 在用户名中搜索
  list: (params: { page?: number; pageSize?: number; keyword?: string }) => get<PageData<AdminProfile>>("/users", params),
  // 全部用户的用户名和启用状态，用于下拉框
  options: () => get<{ userName: string; enabled: boolean }[]>("/users/options"),
  create: (payload: UserInput) => post<AdminProfile>("/users", payload),
  // 只包含修改的项
  update: (id: string, payload: UserInput) => put<AdminProfile>(`/users/${id}`, payload),
  // 修改后该用户的所有登录失效
  resetPassword: (id: string, newPassword: string) => post<null>(`/users/${id}/password`, { newPassword }),
  remove: (id: string) => del<null>(`/users/${id}`),
};

export const operationLogApi = {
  // userName、module、operation、status、ip 精确匹配；keyword 在说明和请求路径中搜索；from、to 为时刻（RFC 3339，不包含 to）
  list: (params: OperationLogParams) => get<PageData<OperationLog>>("/operation-logs", params),
};

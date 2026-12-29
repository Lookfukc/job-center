import { del, download, get, post, put } from "./request";
import type { AdminProfile, LoginPayload, Tokens } from "@/types/auth";
import type { PageData } from "@/types/common";
import type {
  AppView,
  InstanceView,
  JobCreatePayload,
  JobListParams,
  JobOverrides,
  JobView,
  LogsPage,
  ReportedJob,
  RunListParams,
  RunStats,
  RunView,
  SystemInfo,
} from "@/types";

// 调度中心的全部管理接口。每个函数直接返回响应里的 data。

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
  // 移除一个离线的实例。实例还在线时中心会拒绝：它下一次心跳又会回来。
  removeInstance: (app: string, address: string) => del<null>("/instances", { params: { app, address } }),
  // 移除全部离线的实例；给了 app 只移除这个应用的
  cleanupInstances: (app?: string) => post<{ removed: number }>("/instances/cleanup", app ? { app } : {}),
};

export const jobsApi = {
  list: (params: JobListParams) => get<PageData<JobView>>("/jobs", params),
  get: (id: string) => get<JobView>(`/jobs/${id}`),
  create: (payload: JobCreatePayload) => post<JobView>("/jobs", payload),
  // 只带改过的项；某一项给 null 表示清空
  update: (id: string, overrides: JobOverrides) => put<JobView>(`/jobs/${id}`, overrides),
  remove: (id: string) => del<null>(`/jobs/${id}`),
  setEnabled: (id: string, enabled: boolean) => put<JobView>(`/jobs/${id}/enabled`, { enabled }),
  revert: (id: string) => post<JobView>(`/jobs/${id}/revert`, {}),
  // 立即执行一次。param 只对这一次生效；不给就用任务自己的参数。
  run: (id: string, param?: string) => post<RunView>(`/jobs/${id}/run`, param === undefined ? {} : { param }),
};

export const runsApi = {
  list: (params: RunListParams) => get<PageData<RunView>>("/runs", params),
  get: (runId: string) => get<RunView>(`/runs/${runId}`),
  // after 是上一次取到的最后一行的行号；从 0 开始取就是从头取。
  logs: (runId: string, after = 0, limit?: number, signal?: AbortSignal) =>
    get<LogsPage>(`/runs/${runId}/logs`, { after, limit }, { signal }),
  // 这一次执行的全部日志，下载成一个文本文件
  logText: (runId: string) => download(`/runs/${runId}/log.txt`),
  // 按筛选条件和触发时刻的范围，把执行日志打成一个 zip 下载
  exportLogs: (params: RunListParams) => download("/logs/export", params, 180000),
  // 一段时间里的执行统计（from 含、to 不含）。小时按浏览器自己的时区归：东八区传 480
  stats: (params: { from: string; to?: string }) =>
    get<RunStats>("/stats/runs", { ...params, tzOffset: -new Date().getTimezoneOffset() }),
  kill: (runId: string, reason?: string) => post<RunView>(`/runs/${runId}/kill`, { reason }),
};

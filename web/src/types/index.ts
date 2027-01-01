// 任务中代码和控制台均可设置的项：空串和 0 表示「未指定」，按默认值处理。
export interface JobDecl {
  title?: string;
  description?: string;
  cron?: string;
  param?: string;
  timeoutSec?: number;
  blockStrategy?: string;
  routeStrategy?: string;
  retryCount?: number;
  retryIntervalSec?: number;
  // 在代码中声明的任务依赖（在线执行器上报的任务清单里带回来）：上游任务名、触发条件
  upstream?: string[];
  depMode?: DepMode;
}

// 在控制台修改过的设置项：提交时只包含修改的项，null 表示清空该项。
// depMode、upstream 为任务依赖设置：来自代码的任务也可以在代码中声明上游，没在控制台改过时跟代码走，改过后以控制台为准；
// revertUpstream 为 true 时恢复为代码中声明的值，此时不提交 depMode、upstream。
export type JobOverrides = { [K in keyof JobDecl]?: JobDecl[K] | null } & {
  depMode?: DepMode | null;
  upstream?: string[] | null;
  revertUpstream?: boolean;
};

export type BlockStrategy = "serial" | "discard" | "cover" | "merge";
export type RouteStrategy = "first" | "round" | "failover" | "shard";

export const BLOCK_STRATEGIES: { value: BlockStrategy; label: string; hint: string }[] = [
  { value: "serial", label: "排队", hint: "等待上一次执行完成后再执行" },
  { value: "discard", label: "丢弃", hint: "丢弃本次，不执行" },
  { value: "cover", label: "覆盖", hint: "终止上一次，立即执行本次" },
  { value: "merge", label: "合并", hint: "最多保留一次等待中的执行，以最新一次为准" },
];

export const ROUTE_STRATEGIES: { value: RouteStrategy; label: string; hint: string }[] = [
  { value: "first", label: "固定第一个", hint: "每次均下发给排在最前的实例" },
  { value: "round", label: "轮询", hint: "在线的实例轮流执行" },
  { value: "failover", label: "故障转移", hint: "优先下发给上一次执行成功的实例" },
  { value: "shard", label: "分片广播", hint: "每个在线实例执行一次，各携带一个分片号" },
];

// 任务依赖：上游任务与触发条件
export type DepMode = "all" | "any";

export const DEP_MODES: { value: DepMode; label: string; hint: string }[] = [
  { value: "all", label: "全部成功", hint: "全部上游任务都执行成功后才触发" },
  { value: "any", label: "任一成功", hint: "任一上游任务执行成功即触发" },
];

export interface JobDependency {
  jobId: string;
  name: string;
  title: string;
  enabled: boolean;
  missing: boolean;
}

export interface JobDownstream {
  jobId: string;
  name: string;
}

/** 代码中声明、尚未生效的上游任务 */
export interface UnresolvedUpstream {
  /** 声明的上游任务名 */
  name: string;
  /** missing：上游任务尚未注册，注册后自动生效；cycle：会形成循环依赖，不生效 */
  reason: "missing" | "cycle";
}

// 任务列表中的一行：任务信息及最近一次执行的结果
export interface JobView {
  id: string;
  app: string;
  name: string;
  title: string;
  description: string;
  cron: string;
  param: string;
  timeoutSec: number;
  blockStrategy: string;
  routeStrategy: string;
  retryCount: number;
  retryIntervalSec: number;
  enabled: boolean;
  /** 代码中已删除该任务（在线的执行器均不再上报） */
  missing: boolean;
  fromCode: boolean;
  /** 在控制台修改过的项：设置项的名称，以及 upstream、depMode；没有修改过的不带该字段 */
  changed?: string[];
  /** 触发条件：全部上游成功或任一上游成功 */
  depMode: DepMode;
  /** 上游任务 */
  upstream: JobDependency[];
  /** 下游任务 */
  downstream: JobDownstream[];
  /** 代码中声明的上游任务名；非空时才有 */
  declaredUpstream?: string[];
  /** 代码中声明、尚未生效的上游：只有来自代码、且没在控制台修改过依赖的任务才有；没有时不带该字段 */
  unresolved?: UnresolvedUpstream[];
  nextTrigger: string | null;
  lastTrigger: string | null;
  /** 最近一次执行的状态；无执行记录时为空串 */
  lastStatus: string;
  lastFinished: string | null;
  created: string | null;
  updated: string | null;
}

export interface JobListParams {
  app?: string;
  keyword?: string;
  enabled?: boolean;
  page?: number;
  pageSize?: number;
}

export interface JobCreatePayload extends JobOverrides {
  app: string;
  name: string;
}

// 依赖图：节点是任务，边从上游指向下游
export interface DependencyNode {
  jobId: string;
  name: string;
  title: string;
  enabled: boolean;
  missing: boolean;
  cron: string;
  /** 最近一次执行的状态；无执行记录时为空串 */
  lastStatus: string;
  /** 最近一次执行的编号；没有执行记录时不带该字段 */
  lastRunId?: string;
  /** 未注册的上游是占位节点：jobId 为合成编号，name 为声明的任务名，其余字段为空；不可跳转 */
  unregistered?: true;
}

export interface DependencyEdge {
  from: string;
  to: string;
  mode: DepMode;
  /** 代码中声明、尚未生效的依赖；missing：上游未注册，自占位节点指出；cycle：会形成循环依赖，不生效，两端都是真实任务 */
  pending?: "missing" | "cycle";
}

export interface DependencyGraph {
  nodes: DependencyNode[];
  edges: DependencyEdge[];
}

export type RunTrigger = "cron" | "manual" | "retry" | "dep";

export type RunStatus = "queued" | "running" | "success" | "failed" | "killed" | "lost" | "skipped";

export const RUN_STATUSES: { value: RunStatus; label: string }[] = [
  { value: "queued", label: "待执行" },
  { value: "running", label: "执行中" },
  { value: "success", label: "成功" },
  { value: "failed", label: "失败" },
  { value: "killed", label: "已终止" },
  { value: "lost", label: "失联" },
  { value: "skipped", label: "已跳过" },
];

export const TRIGGERS: { value: RunTrigger; label: string }[] = [
  { value: "cron", label: "定时触发" },
  { value: "manual", label: "手动执行" },
  { value: "retry", label: "失败重试" },
  { value: "dep", label: "依赖触发" },
];

// 一次执行
export interface RunView {
  id: string;
  jobId: string;
  app: string;
  jobName: string;
  trigger: RunTrigger;
  /** 尝试序号：第一次为 0，每重试一次加 1 */
  attempt: number;
  /** 重试的执行指向其重试的原执行 */
  retryOf?: string;
  /** 分片广播时的分片序号（从 0 起）和总分片数；非分片广播的执行 total 为 0 */
  shardIndex?: number;
  shardTotal?: number;
  /** 本次触发合并到已在等待的执行（阻塞策略为「合并」时出现） */
  merged?: boolean;
  /** 依赖触发时，触发本次执行的上游执行 */
  depRunId?: string;
  status: RunStatus;
  /** 执行该任务的实例 */
  address?: string;
  param: string;
  timeoutSec: number;
  /** 手动执行时的操作人 */
  operator?: string;
  triggered: string | null;
  started: string | null;
  finished: string | null;
  result?: string;
  error?: string;
  logLines: number;
}

export interface RunListParams {
  jobId?: string;
  app?: string;
  jobName?: string;
  status?: string;
  trigger?: string;
  page?: number;
  pageSize?: number;
  /** 触发时刻的范围（RFC 3339）：包含 from、不包含 to，可只指定其一 */
  from?: string;
  to?: string;
}

/** 单个任务在一段时间内的执行情况 */
export interface RunJobStats {
  jobId: string;
  app: string;
  name: string;
  total: number;
  success: number;
  failed: number;
  /** 未结束的次数：待执行、执行中 */
  running: number;
  /** 平均、最长耗时（毫秒），只统计有开始和结束时刻的执行；无此类执行时为 0 */
  avgMs: number;
  maxMs: number;
}

/** 一段时间内的执行统计，按触发时刻计算，每次重试各计一次 */
export interface RunStats {
  total: number;
  byStatus: Partial<Record<RunStatus, number>>;
  /** 平均、最长耗时（毫秒），只统计有开始和结束时刻的执行 */
  avgMs: number;
  maxMs: number;
  /** 计入耗时的执行次数 */
  timed: number;
  /** 每小时一项，at 为该小时的起始时刻，已按浏览器时区归类 */
  hours: { at: string; byStatus: Partial<Record<RunStatus, number>> }[];
  /** 每个任务一行，次数多的在前 */
  jobs: RunJobStats[];
}

export interface LogLine {
  seq: number;
  at: string | null;
  level: string;
  message: string;
}

export interface LogsPage {
  items: LogLine[];
  /** 可能尚有未读取完的日志：下一批从行号大于它的位置开始读取；0 表示已读取完 */
  next: number;
}

// 应用列表中的一行：后四项为执行器配置中随心跳上报的应用设置，记录在应用名下
export interface AppView {
  app: string;
  instances: number;
  jobs: number;
  reported: number;
  registered: number;
  latestBeat: string | null;
  autoCreate: boolean;
  /** 时区名；执行器未指定时为 UTC */
  timezone: string;
  retentionDays: number;
}

// 执行器实例
export interface InstanceView {
  app: string;
  address: string;
  name: string;
  version: string;
  jobs: number;
  live: boolean;
  registered: string | null;
  lastBeat: string | null;
}

// 在线执行器上报的一个任务，标明中心是否已存在其记录
export interface ReportedJob extends JobDecl {
  name: string;
  registered: boolean;
  jobId?: string;
  /** 上报该任务的实例 */
  from: string[];
}

export interface SystemInfo {
  version: string;
  goVersion: string;
  startedAt: string | null;
  serverTime: string | null;
  dbDriver: string;
  leader: boolean;
}

/** 一个群机器人渠道：企业微信、飞书、钉钉 */
export interface AlertBot {
  enabled: boolean;
  webhook: string;
  /** 签名密钥；不返回实际值：secret 为空，secretSet 表示是否已保存 */
  secret: string;
  secretSet: boolean;
}

export interface AlertEmail {
  enabled: boolean;
  host: string;
  port: number;
  /** ssl：连接即使用 TLS（通常为 465）；starttls：连接后再升级（通常为 587）；none：不加密 */
  encryption: string;
  user: string;
  /** 密码或授权码；不返回实际值：password 为空，passwordSet 表示是否已保存 */
  password: string;
  passwordSet: boolean;
  /** 发件人地址，未指定时为登录账号 */
  from: string;
  recipients: string[];
}

export interface AlertSettings {
  /** 总开关 */
  enabled: boolean;
  /** 任务连续失败次数达到阈值时通知：1 表示第一次失败即通知，0 表示任务失败不通知 */
  failStreak: number;
  /** 应用的执行器全部离线时通知 */
  executorOffline: boolean;
  /** 同一事件通知后，N 分钟内不重复通知 */
  silenceMinutes: number;
  wecom: AlertBot;
  feishu: AlertBot;
  dingtalk: AlertBot;
  email: AlertEmail;
  /** 最近一次保存的时刻 */
  updatedAt?: string | null;
}

export interface AlertEvent {
  id: number;
  /** fail：任务失败；recover：任务恢复；offline：执行器全部离线；online：执行器恢复在线 */
  kind: string;
  /** 告警对象所属的应用；升级前留下、又补不上所属应用的旧记录为空 */
  app?: string;
  title: string;
  /** 正文，多行文本 */
  text: string;
  /** pending：待发送；sent：已发送；failed：发送失败 */
  status: string;
  /** 最近一次发送失败的原因 */
  error: string;
  attempts: number;
  created: string | null;
  sent: string | null;
}

/** 报表定时发送的频率 */
export type ReportFrequency = "daily" | "workday" | "weekly" | "monthly" | "hourly";

export const REPORT_FREQUENCIES: { value: ReportFrequency; label: string; hint: string }[] = [
  { value: "daily", label: "每天", hint: "发送前一天的报表" },
  { value: "workday", label: "工作日", hint: "周一至周五发送前一天的报表" },
  { value: "weekly", label: "每周", hint: "发送上周一至周日的报表" },
  { value: "monthly", label: "每月", hint: "发送上个月 1 日至月末的报表" },
  { value: "hourly", label: "每隔几小时", hint: "发送最近几小时的报表" },
];

/** 报表定时发送的设置 */
export interface ReportScheduleSettings {
  enabled: boolean;
  frequency: ReportFrequency;
  /** 发送时刻：时、分 */
  hour: number;
  minute: number;
  /** 每周发送时的星期（1–7，1 为周一） */
  weekday: number;
  /** 每月发送时的日期（1–31）；当月没有该日期时取月末 */
  dayOfMonth: number;
  /** 每隔几小时发送（1–72），按整点对齐 */
  everyHours: number;
  /** 应用范围；为空表示全部应用 */
  apps: string[];
  recipients: string[];
  /** 统计范围的时区（IANA 名称） */
  timezone: string;
}

export interface ReportScheduleView extends ReportScheduleSettings {
  /** 下一次发送的时刻 */
  nextSendAt: string | null;
  lastSentAt: string | null;
  /** 最近一次发送失败的原因 */
  lastError: string;
}

export interface ReportSendResult {
  subject: string;
  recipients: string[];
  /** 发送失败时的原因；成功时为空 */
  error: string;
}

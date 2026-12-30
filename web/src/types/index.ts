// 任务里代码和页面都能设置的那些项。空串和 0 表示「没有指定」，按默认值处理。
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
}

// 页面上改过的设置项：提交时只带改过的项，带 null 表示把这一项清空。
export type JobOverrides = { [K in keyof JobDecl]?: JobDecl[K] | null };

export type BlockStrategy = "serial" | "discard" | "cover" | "merge";
export type RouteStrategy = "first" | "round" | "failover" | "shard";

export const BLOCK_STRATEGIES: { value: BlockStrategy; label: string; hint: string }[] = [
  { value: "serial", label: "排队", hint: "等上一次跑完再跑这一次" },
  { value: "discard", label: "丢弃", hint: "丢掉这一次，不执行" },
  { value: "cover", label: "覆盖", hint: "终止上一次，马上跑这一次" },
  { value: "merge", label: "合并", hint: "最多留一次在等，已经在等的按最新的一次算" },
];

export const ROUTE_STRATEGIES: { value: RouteStrategy; label: string; hint: string }[] = [
  { value: "first", label: "固定第一个", hint: "每次都发给排在最前面的实例" },
  { value: "round", label: "轮询", hint: "在线的实例轮流执行" },
  { value: "failover", label: "故障转移", hint: "优先发给上一次执行成功的实例" },
  { value: "shard", label: "分片广播", hint: "每个在线实例跑一份，各带一个分片号" },
];

// 任务列表里的一行：任务档案，加上最近一次执行的结果。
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
  /** 代码里已经没有这个任务了（在线的执行器都没有再上报它） */
  missing: boolean;
  fromCode: boolean;
  /** 页面上改过的项 */
  changed: string[];
  nextTrigger: string | null;
  lastTrigger: string | null;
  /** 最近一次执行的状态；没执行过是空串 */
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

export type RunTrigger = "cron" | "manual" | "retry";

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
];

// 一次执行
export interface RunView {
  id: string;
  jobId: string;
  app: string;
  jobName: string;
  trigger: RunTrigger;
  /** 第几次尝试：第一次是 0，重试一次加一 */
  attempt: number;
  /** 重试的那一次指向它重试的执行 */
  retryOf?: string;
  /** 分片广播时是第几片（从 0 起）、这次分成几片；不是分片广播的执行 total 是 0 */
  shardIndex?: number;
  shardTotal?: number;
  /** 这一次触发并进了已经在等的那一次执行（阻塞策略是「合并」时会出现） */
  merged?: boolean;
  status: RunStatus;
  /** 执行它的实例 */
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
  /** 触发时刻的范围（RFC 3339）：from 含、to 不含，可以只给一个 */
  from?: string;
  to?: string;
}

/** 一个任务在一段时间里的执行情况 */
export interface RunJobStats {
  jobId: string;
  app: string;
  name: string;
  total: number;
  success: number;
  failed: number;
  /** 还没结束的：待执行、执行中 */
  running: number;
  /** 平均、最长耗时（毫秒），只算有开始和结束时刻的；一次都没有是 0 */
  avgMs: number;
  maxMs: number;
}

/** 一段时间里的执行统计，按触发时刻算，重试的每次各算一次 */
export interface RunStats {
  total: number;
  byStatus: Partial<Record<RunStatus, number>>;
  /** 平均、最长耗时（毫秒），只算有开始和结束时刻的 */
  avgMs: number;
  maxMs: number;
  /** 算进耗时的执行次数 */
  timed: number;
  /** 每个小时一格，at 是这个小时开始的时刻，已经按浏览器自己的时区归好 */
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
  /** 可能还有没取完的：下一批从行号比它大的开始取；0 是已经取完 */
  next: number;
}

// 应用一览里的一行。后四项是执行器配置里跟着心跳报上来的应用设置，记在应用名下
export interface AppView {
  app: string;
  instances: number;
  jobs: number;
  reported: number;
  registered: number;
  latestBeat: string | null;
  autoCreate: boolean;
  /** 时区名；执行器没写就是 UTC */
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

// 在线的执行器上报上来的一个任务，标明库里有没有它的档案
export interface ReportedJob extends JobDecl {
  name: string;
  registered: boolean;
  jobId?: string;
  /** 哪些实例上报了它 */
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
  /** 签名密钥。接口不回真值：secret 是空的，secretSet 说明库里有没有存 */
  secret: string;
  secretSet: boolean;
}

export interface AlertEmail {
  enabled: boolean;
  host: string;
  port: number;
  /** ssl：一连上就是 TLS（一般是 465）；starttls：连上之后再升级（一般是 587）；none：不加密 */
  encryption: string;
  user: string;
  /** 密码或者授权码。接口不回真值：password 是空的，passwordSet 说明库里有没有存 */
  password: string;
  passwordSet: boolean;
  /** 发件人地址，不写就是登录账号 */
  from: string;
  recipients: string[];
}

export interface AlertSettings {
  /** 总开关 */
  enabled: boolean;
  /** 任务连续失败几次才通知：1 是第一次失败就通知，0 是任务失败不通知 */
  failStreak: number;
  /** 应用的执行器全部掉线时通知 */
  executorOffline: boolean;
  /** 同一件事通知过之后，多少分钟内不再重复通知 */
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
  title: string;
  /** 正文，几行文字 */
  text: string;
  /** pending：待发送；sent：已发送；failed：发送失败 */
  status: string;
  /** 最近一次发送失败的原因 */
  error: string;
  attempts: number;
  created: string | null;
  sent: string | null;
}

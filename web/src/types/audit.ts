// 操作日志的模块和操作类型，与中心 internal/model/audit.go 中的常量一一对应
export const MODULES: Record<string, string> = {
  auth: "登录认证",
  user: "用户管理",
  job: "任务",
  run: "执行记录",
  executor: "执行器",
  alert: "告警设置",
};

export const OPERATIONS: Record<string, string> = {
  login: "登录",
  password: "修改密码",
  create: "新建",
  update: "修改",
  delete: "删除",
  enable: "启用",
  disable: "停用",
  run: "手动执行",
  kill: "终止",
  download: "下载",
  export: "导出",
  revert: "恢复代码中的设置",
  remove: "移除",
  cleanup: "移除实例",
  test: "发送测试消息",
};

/** 每个模块下的操作类型：筛选项随模块变化 */
export const MODULE_OPERATIONS: Record<string, string[]> = {
  auth: ["login", "password"],
  user: ["create", "update", "delete", "password"],
  job: ["create", "update", "delete", "enable", "disable", "run", "revert"],
  run: ["kill", "download", "export"],
  executor: ["remove", "cleanup"],
  alert: ["update", "test"],
};

/** 操作日志的一条记录：操作人、时间、来源地址、调用的接口、请求参数和结果 */
export interface OperationLog {
  id: number;
  /** 操作人的编号；登录失败时为 0 */
  userId: number;
  userName: string;
  module: keyof typeof MODULES | string;
  operation: keyof typeof OPERATIONS | string;
  /** 一句话描述，如「新建用户 ops」 */
  description: string;
  /** 操作涉及的应用；登录、用户管理这类不涉及具体应用的操作为空 */
  app?: string;
  /** 请求方法，如 GET、POST */
  method: string;
  path: string;
  /** 请求参数；密码、密钥已在服务端脱敏 */
  params: unknown;
  /** 响应码 */
  status: number;
  /** 失败原因 */
  errorMsg: string;
  ip: string;
  /** 耗时（毫秒） */
  costMs: number;
  createdAt: string;
}

export interface OperationLogParams {
  /** 精确匹配 */
  userName?: string;
  module?: string;
  operation?: string;
  /** 响应码，精确匹配 */
  status?: string | number;
  /** 在说明和请求路径中搜索 */
  keyword?: string;
  ip?: string;
  /** 时刻（RFC 3339，from 含、to 不含） */
  from?: string;
  to?: string;
  page?: number;
  pageSize?: number;
}

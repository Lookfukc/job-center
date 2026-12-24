// 接口统一的响应体：成功时 code 是 200，数据在 data；失败时 code 是 HTTP 状态码，msg 是说明。
export interface Result<T = unknown> {
  code: number;
  msg: string;
  data: T;
  details?: unknown;
}

// 分页列表的响应：这一页的条目、符合条件的总数、页码。
export interface PageData<T> {
  items: T[];
  total: number;
  page: number;
  pageSize: number;
}

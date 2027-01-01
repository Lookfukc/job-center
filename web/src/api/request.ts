import axios from "axios";
import type { AxiosError, AxiosRequestConfig, AxiosResponse } from "axios";
import { useAuthStore } from "@/stores";
import type { Tokens } from "@/types/auth";
import type { Result } from "@/types/common";

// 调度中心的接口位于 /api/v1 下。此处负责：附带访问令牌、解析统一响应体、访问令牌失效时自动刷新。

/** 接口返回的错误：message 为中心给出的说明，status 为 HTTP 状态码（0 表示无法连接）。 */
export class ApiError extends Error {
  status: number;
  code: number;

  constructor(message: string, status = 0, code = 0) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

const STATUS_TEXT: Record<number, string> = {
  400: "请求不合法",
  401: "登录已失效，请重新登录",
  403: "没有权限",
  404: "资源不存在",
  409: "与当前状态冲突",
  429: "请求过于频繁，请稍后重试",
  500: "调度中心内部错误",
  502: "网关错误",
  503: "调度中心暂时不可用",
  504: "网关超时",
};

// 已重试的请求带有标记，同一请求不会重复刷新令牌
type Retried = AxiosRequestConfig & { __retried?: boolean };

const http = axios.create({ baseURL: "/api/v1", timeout: 20000 });

// 登录和刷新令牌这两个接口不携带令牌，失败后也不再刷新令牌，避免循环刷新
const AUTH_FREE = ["/auth/login", "/auth/refresh"];

function isAuthFree(config?: AxiosRequestConfig | Retried) {
  const url = (config?.url ?? "").replace(/^\/?api\/v1\//, "/");
  return AUTH_FREE.some((p) => url.startsWith(p));
}

function toLogin() {
  useAuthStore.getState().setLogout();
  if (window.location.pathname !== "/login") {
    const from = window.location.pathname + window.location.search;
    window.location.replace(`/login?from=${encodeURIComponent(from)}`);
  }
}

let refreshing: Promise<Tokens> | null = null;

// 用刷新令牌换取新令牌。同一时刻只刷新一次，其他请求等待本次结果。
function refreshToken(): Promise<Tokens> {
  if (refreshing) return refreshing;
  const { refresh_token } = useAuthStore.getState();
  const attempt: Promise<Tokens> = http
    .post<Tokens, Tokens>("/auth/refresh", { refresh_token }, { timeout: 10000 })
    .then((tokens) => {
      useAuthStore.getState().setTokens(tokens);
      return tokens;
    })
    .catch((err) => {
      toLogin();
      throw err;
    })
    .finally(() => {
      if (refreshing === attempt) refreshing = null;
    });
  refreshing = attempt;
  return attempt;
}

http.interceptors.request.use((config) => {
  const token = useAuthStore.getState().access_token;
  if (token) config.headers.Authorization = `Bearer ${token}`;
  return config;
});

// 成功的响应体为 { code, msg, data }，只将 data 返回给调用方。下载的文件不含该结构，整个响应直接返回（文件名在响应头中）。
const unwrap = ((res: AxiosResponse<Result>) => {
  const body = res.data;
  if (res.config.responseType === "blob") return res;
  if (res.status === 200 && body && body.code === 200) return body.data;
  throw new ApiError(body?.msg || "接口返回了无法识别的内容", res.status, body?.code);
}) as (res: AxiosResponse) => AxiosResponse;

http.interceptors.response.use(unwrap, async (error: AxiosError<Result>) => {
  const { response, config } = error;
  if (axios.isCancel(error)) throw error;
  // 无响应：网络断开或无法连接中心
  if (!response) {
    const timeout = error.code === "ECONNABORTED";
    throw new ApiError(timeout ? "请求超时，调度中心未响应" : "无法连接调度中心", 0);
  }
  // 下载失败时中心返回的同样是 { code, msg }，但被当作文件接收：读出其中的说明
  if (response.data instanceof Blob) {
    try {
      response.data = JSON.parse(await response.data.text()) as Result;
    } catch {
      response.data = undefined as unknown as Result;
    }
  }
  const status = response.status;
  const cfg = config as Retried | undefined;
  // 访问令牌过期：刷新令牌后重发原请求；刷新失败则跳转登录页。
  if (status === 401 && !isAuthFree(cfg) && !cfg?.__retried) {
    try {
      await refreshToken();
      const retry: Retried = { ...cfg, __retried: true };
      return http.request<any, any>(retry);
    } catch {
      throw new ApiError("登录已失效，请重新登录", 401, 401);
    }
  }
  const msg = response.data?.msg || STATUS_TEXT[status] || `请求失败（HTTP ${status}）`;
  throw new ApiError(msg, status, response.data?.code ?? status);
});

// 空串、null、undefined 的查询参数不发送
function cleanParams(params?: object): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  Object.entries(params ?? {}).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== "") out[k] = v;
  });
  return out;
}

export function get<T>(url: string, params?: object, config?: AxiosRequestConfig): Promise<T> {
  return http.get<T, T>(url, { ...config, params: cleanParams(params) });
}

export function post<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
  return http.post<T, T>(url, data, config);
}

export function put<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
  return http.put<T, T>(url, data, config);
}

export function del<T>(url: string, config?: AxiosRequestConfig): Promise<T> {
  return http.delete<T, T>(url, config);
}

/** 将请求抛出的错误转换为可显示的提示文字。 */
export function errorMessage(err: unknown, fallback = "操作失败"): string {
  if (err instanceof ApiError) return err.message || fallback;
  if (err instanceof Error && err.message) return err.message;
  if (typeof err === "string" && err) return err;
  return fallback;
}

/** 下载得到的文件。 */
export interface Downloaded {
  blob: Blob;
  /** 中心返回的文件名；未返回时为 download */
  name: string;
}

/** 携带访问令牌下载文件（登录过期时同样先刷新令牌）。 */
export async function download(url: string, params?: object, timeout = 60000): Promise<Downloaded> {
  const res = await http.get<Blob, AxiosResponse<Blob>>(url, { params: cleanParams(params), responseType: "blob", timeout });
  const disposition = String(res.headers["content-disposition"] ?? "");
  const utf8 = /filename\*=UTF-8''([^;]+)/i.exec(disposition);
  const plain = /filename="?([^";]+)"?/i.exec(disposition);
  let name = plain?.[1] ?? "download";
  if (utf8?.[1]) {
    try {
      name = decodeURIComponent(utf8[1]);
    } catch {
      // 解码失败时使用此前解析到的文件名
    }
  }
  return { blob: res.data, name };
}

/** 交由浏览器保存到本地。 */
export function saveFile(file: Downloaded): void {
  const url = URL.createObjectURL(file.blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = file.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  // 浏览器开始保存后再释放该 URL
  window.setTimeout(() => URL.revokeObjectURL(url), 10000);
}

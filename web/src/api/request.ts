import axios from "axios";
import type { AxiosError, AxiosRequestConfig, AxiosResponse } from "axios";
import { useAuthStore } from "@/stores";
import type { Tokens } from "@/types/auth";
import type { Result } from "@/types/common";

// 调度中心的接口都在 /api/v1 下。这里做三件事：带上访问令牌、把统一的响应体拆开、访问令牌失效时自动换新的。

/** 接口返回的错误：message 是中心给的说明，status 是 HTTP 状态码（0 表示连不上）。 */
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
  404: "要找的东西不存在",
  409: "和当前的状态冲突",
  429: "请求太频繁，稍后再试",
  500: "调度中心内部出错",
  502: "网关出错",
  503: "调度中心暂时不可用",
  504: "网关超时",
};

// 发过一遍的请求打上记号，同一个请求不会反复去换令牌
type Retried = AxiosRequestConfig & { __retried?: boolean };

const http = axios.create({ baseURL: "/api/v1", timeout: 20000 });

// 登录和换令牌这两个接口不带令牌，失败了也不去换令牌（否则会绕圈）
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

// 用刷新令牌换一对新的。同一时刻只换一次，别的请求等这一次的结果。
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

// 成功的响应体是 { code, msg, data }，只把 data 交给调用方。下载的文件没有这层包装，整个响应原样交回去（文件名在响应头里）
const unwrap = ((res: AxiosResponse<Result>) => {
  const body = res.data;
  if (res.config.responseType === "blob") return res;
  if (res.status === 200 && body && body.code === 200) return body.data;
  throw new ApiError(body?.msg || "接口返回了意料之外的内容", res.status, body?.code);
}) as (res: AxiosResponse) => AxiosResponse;

http.interceptors.response.use(unwrap, async (error: AxiosError<Result>) => {
  const { response, config } = error;
  if (axios.isCancel(error)) throw error;
  // 没有响应：断网，或者中心连不上
  if (!response) {
    const timeout = error.code === "ECONNABORTED";
    throw new ApiError(timeout ? "请求超时，调度中心没有回应" : "连不上调度中心", 0);
  }
  // 下载没成时中心回的也是 { code, msg }，只是被当成文件收了下来：把里面的说明读出来
  if (response.data instanceof Blob) {
    try {
      response.data = JSON.parse(await response.data.text()) as Result;
    } catch {
      response.data = undefined as unknown as Result;
    }
  }
  const status = response.status;
  const cfg = config as Retried | undefined;
  // 访问令牌过期：换一对新的，把原来的请求再发一遍。换不到就去登录页。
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

// 空串、null、undefined 的查询参数不带出去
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

/** 把请求抛出来的东西变成一句给人看的话。 */
export function errorMessage(err: unknown, fallback = "操作失败"): string {
  if (err instanceof ApiError) return err.message || fallback;
  if (err instanceof Error && err.message) return err.message;
  if (typeof err === "string" && err) return err;
  return fallback;
}

/** 下载下来的一份文件。 */
export interface Downloaded {
  blob: Blob;
  /** 中心给的文件名；没给就是 download */
  name: string;
}

/** 带上访问令牌去取一个文件（登录过期时照样先换令牌）。 */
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
      // 解不开就用前面那个名字
    }
  }
  return { blob: res.data, name };
}

/** 交给浏览器存到本地。 */
export function saveFile(file: Downloaded): void {
  const url = URL.createObjectURL(file.blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = file.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  // 等浏览器开始存了再放掉这个地址
  window.setTimeout(() => URL.revokeObjectURL(url), 10000);
}

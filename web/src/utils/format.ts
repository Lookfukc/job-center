import dayjs from "dayjs";
import type { RunView } from "@/types";

// 页面上时间和数字的显示格式。中心返回的时间为带时区的 RFC 3339 格式，此处统一转换为浏览器本地时间。

const NONE = "—";

function parse(v?: string | null) {
  if (!v) return null;
  const d = dayjs(v);
  return d.isValid() ? d : null;
}

/** 2026-12-24 14:32:07 */
export function fmtTime(v?: string | null, seconds = true): string {
  const d = parse(v);
  return d ? d.format(seconds ? "YYYY-MM-DD HH:mm:ss" : "YYYY-MM-DD HH:mm") : NONE;
}

/** 今天的时间只显示时分秒，其他日期显示月日：节省表格空间 */
export function fmtShortTime(v?: string | null): string {
  const d = parse(v);
  if (!d) return NONE;
  return d.isSame(dayjs(), "day") ? d.format("HH:mm:ss") : d.format("MM-DD HH:mm:ss");
}

/** 相对时间：刚刚、3 分钟前、2 小时前；超过一周显示日期 */
export function fmtAgo(v?: string | null): string {
  const d = parse(v);
  if (!d) return NONE;
  const diff = dayjs().diff(d);
  if (diff < 0) return fmtTime(v, false);
  if (diff < 60_000) return "刚刚";
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时前`;
  if (diff < 7 * 86_400_000) return `${Math.floor(diff / 86_400_000)} 天前`;
  return d.format("MM-DD HH:mm");
}

/** 距现在的剩余时间：3 分钟后、2 小时后 */
export function fmtUntil(v?: string | null): string {
  const d = parse(v);
  if (!d) return NONE;
  const diff = d.diff(dayjs());
  if (diff <= 0) return "即将触发";
  if (diff < 60_000) return `${Math.ceil(diff / 1000)} 秒后`;
  if (diff < 3_600_000) return `${Math.ceil(diff / 60_000)} 分钟后`;
  if (diff < 86_400_000) return `${Math.floor(diff / 3_600_000)} 小时 ${Math.ceil((diff % 3_600_000) / 60_000)} 分后`;
  return `${Math.floor(diff / 86_400_000)} 天后`;
}

/** 时长：1.2 秒、5 分钟、2 分 05 秒、1 小时、1 小时 03 分 */
export function fmtDuration(ms?: number | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms) || ms < 0) return NONE;
  if (ms < 1) return "<1 毫秒";
  if (ms < 1000) return `${Math.round(ms)} 毫秒`;
  if (ms < 60_000) {
    const s = ms / 1000;
    return `${Number.isInteger(s) ? s : s.toFixed(1)} 秒`;
  }
  if (ms < 3_600_000) {
    const m = Math.floor(ms / 60_000);
    const s = Math.floor((ms % 60_000) / 1000);
    return s ? `${m} 分 ${String(s).padStart(2, "0")} 秒` : `${m} 分钟`;
  }
  const h = Math.floor(ms / 3_600_000);
  const m = Math.floor((ms % 3_600_000) / 60_000);
  return m ? `${h} 小时 ${String(m).padStart(2, "0")} 分` : `${h} 小时`;
}

/** 一次执行的耗时。执行中的按当前时刻计算，外部可每秒调用一次。 */
export function runElapsed(run: Pick<RunView, "started" | "finished" | "status">, now?: number): string {
  const start = parse(run.started);
  if (!start) return NONE;
  const end = parse(run.finished) ?? (run.status === "running" ? dayjs(now) : null);
  if (!end) return NONE;
  return fmtDuration(end.diff(start));
}

/** 超时时间的显示：300 → 5 分钟；0 → 不限时 */
export function fmtTimeout(sec?: number | null): string {
  if (!sec) return "不限时";
  return fmtDuration(sec * 1000);
}

export function fmtCount(n?: number | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return NONE;
  return n.toLocaleString("zh-CN");
}

/** 截短过长的字符串，完整内容置于 title 中 */
export function clip(s: string | undefined | null, max = 32): string {
  if (!s) return "";
  return s.length > max ? `${s.slice(0, max)}…` : s;
}

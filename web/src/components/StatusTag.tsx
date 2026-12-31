import type { ReactNode } from "react";
import { Tooltip } from "antd";
import type { RunStatus, RunTrigger } from "@/types";

// 状态、触发方式等标签的显示文字。样式定义在 console.scss 的「状态标签」中。

/** 颜色档位：绿、红、黄、蓝、紫、灰。 */
export type Tone = "ok" | "err" | "warn" | "info" | "lost" | "neutral";

const cx = (...parts: (string | false | null | undefined)[]) => parts.filter(Boolean).join(" ");

// 执行状态
export const RUN_STATUS_META: Record<RunStatus, { label: string; tone: Tone }> = {
  queued: { label: "待执行", tone: "neutral" },
  running: { label: "执行中", tone: "info" },
  success: { label: "成功", tone: "ok" },
  failed: { label: "失败", tone: "err" },
  killed: { label: "已终止", tone: "warn" },
  lost: { label: "失联", tone: "lost" },
  skipped: { label: "已跳过", tone: "neutral" },
};

export const RUN_STATUS_LABELS: Record<RunStatus, string> = {
  queued: "待执行",
  running: "执行中",
  success: "成功",
  failed: "失败",
  killed: "已终止",
  lost: "失联",
  skipped: "已跳过",
};

export const TRIGGER_LABEL: Record<RunTrigger, string> = {
  cron: "定时触发",
  manual: "手动执行",
  retry: "失败重试",
  dep: "依赖触发",
};

/** 触发方式在表格中的简称 */
export const TRIGGER_SHORT: Record<RunTrigger, string> = {
  cron: "定时",
  manual: "手动",
  retry: "重试",
  dep: "依赖",
};

export function runStatusLabel(status?: string | null): string {
  if (!status) return "—";
  return RUN_STATUS_LABELS[status as RunStatus] ?? status;
}

/** 状态标签：圆点加文字。pulse 使圆点闪烁（执行中时使用）。 */
export function Badge({ tone = "neutral", pulse, className, children }: { tone?: Tone; pulse?: boolean; className?: string; children: ReactNode }) {
  return (
    <span className={cx("state", `tone-${tone}`, pulse && "is-pulse", className)}>
      <i aria-hidden="true" />
      {children}
    </span>
  );
}

/** 执行状态标签。无执行记录时显示浅色破折号。 */
export function RunStatusTag({ status }: { status?: string | null }) {
  if (!status) return <span className="faint">—</span>;
  const meta = RUN_STATUS_META[status as RunStatus];
  return (
    <Badge tone={meta?.tone ?? "neutral"} pulse={status === "running"}>
      {meta?.label ?? status}
    </Badge>
  );
}

/** 触发方式标签：细边框。表格中使用简称，鼠标悬停时显示全称。 */
export function TriggerTag({ trigger, short = true }: { trigger?: RunTrigger | null; short?: boolean }) {
  if (!trigger) return <span className="faint">—</span>;
  const full = TRIGGER_LABEL[trigger] ?? trigger;
  const text = short ? (TRIGGER_SHORT[trigger] ?? full) : full;
  return (
    <Tooltip title={short && text !== full ? full : undefined}>
      <span className={cx("kind", `is-${trigger}`)}>{text}</span>
    </Tooltip>
  );
}

/** 小圆点加文字：用于在线、停用等二态显示 */
export function Dot({ on, children, tone = "ok" }: { on: boolean; children: ReactNode; tone?: "ok" | "info" | "warn" }) {
  return (
    <span className={cx("dot-state", on ? "is-on" : "is-off", `tone-${tone}`)}>
      <i aria-hidden="true" />
      {children}
    </span>
  );
}

/** 灰底（或彩色底）的短标签：如表格中的「已修改 2 项」「代码中已删除」。 */
export function Chip({ tone, className, children }: { tone?: Tone; className?: string; children: ReactNode }) {
  return <span className={cx("chip", tone && `tone-${tone}`, className)}>{children}</span>;
}

import { Tag } from "antd";
import type { ReactNode } from "react";
import type { RunStatus, RunTrigger } from "@/types";

// 一次执行的状态在页面上的写法
export const RUN_STATUS_META: Record<RunStatus, { label: string; color: string }> = {
  queued: { label: "待执行", color: "default" },
  running: { label: "执行中", color: "processing" },
  success: { label: "成功", color: "success" },
  failed: { label: "失败", color: "error" },
  killed: { label: "已终止", color: "warning" },
  lost: { label: "失联", color: "purple" },
  skipped: { label: "已跳过", color: "default" },
};

export const RUN_STATUS_LABELS = Object.fromEntries(
  Object.entries(RUN_STATUS_META).map(([k, v]) => [k, v.label]),
) as Record<RunStatus, string>;

export const TRIGGER_LABEL: Record<RunTrigger, string> = {
  cron: "定时触发",
  manual: "手动执行",
  retry: "失败重试",
};

export const TRIGGER_COLOR: Record<RunTrigger, string> = {
  cron: "blue",
  manual: "geekblue",
  retry: "volcano",
};

export function runStatusLabel(status?: string | null): string {
  if (!status) return "—";
  return RUN_STATUS_META[status as RunStatus]?.label ?? status;
}

/** 执行状态的标签。没执行过时显示一个淡的破折号。 */
export function RunStatusTag({ status }: { status?: string | null }) {
  if (!status) return <span className="faint">—</span>;
  const meta = RUN_STATUS_META[status as RunStatus];
  return (
    <Tag bordered={false} color={meta?.color ?? "default"} className="status-tag">
      {meta?.label ?? status}
    </Tag>
  );
}

/** 触发方式的标签 */
export function TriggerTag({ trigger }: { trigger?: RunTrigger | null }) {
  if (!trigger) return <span className="faint">—</span>;
  const label = TRIGGER_LABEL[trigger] ?? trigger;
  if (!TRIGGER_COLOR[trigger]) return <span>{label}</span>;
  return (
    <Tag bordered={false} color={TRIGGER_COLOR[trigger]} className="status-tag">
      {label}
    </Tag>
  );
}

/** 一个小圆点加文字：在线、停用这类两种状态的东西 */
export function Dot({ on, children, tone = "ok" }: { on: boolean; children: ReactNode; tone?: "ok" | "info" | "warn" }) {
  return (
    <span className={`dot-state ${on ? "is-on" : "is-off"} tone-${tone}`}>
      <i aria-hidden="true" />
      {children}
    </span>
  );
}

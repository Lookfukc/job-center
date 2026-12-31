import dayjs from "dayjs";
import type { ChartOption, ChartTheme } from "@/components/Chart";
import type { RunStatus, RunStats } from "@/types";

/** 柱状图中自下而上堆叠的几段 */
export const STACK: { label: string; tone: keyof ChartTheme; statuses: RunStatus[] }[] = [
  { label: "成功", tone: "ok", statuses: ["success"] },
  { label: "进行中", tone: "info", statuses: ["queued", "running"] },
  { label: "已终止", tone: "warn", statuses: ["killed"] },
  { label: "已跳过", tone: "neutral", statuses: ["skipped"] },
  { label: "失败", tone: "err", statuses: ["failed"] },
  { label: "失联", tone: "lost", statuses: ["lost"] },
];

interface TooltipItem {
  axisValue?: string;
  seriesName: string;
  value: number | { value: number };
  marker: string;
}

const num = (v: TooltipItem["value"]) => (typeof v === "number" ? v : v.value);

/**
 * 按状态分段的柱状图：每个柱形对应一个刻度（一小时或一天），自下而上按状态堆叠。
 * labels 为横轴每个刻度的文字，counts[段][刻度] 为次数；head 将刻度转为提示框的标题（「09 点」「12-23」）。
 * every 为横轴每隔几个刻度显示一个标签（按小时为 2，按天为 0）。
 */
export function barChart(labels: string[], counts: number[][], head: (label: string) => string, every = 2): (t: ChartTheme) => ChartOption {
  return (t) => ({
    animationDuration: 300,
    grid: { left: 8, right: 12, top: 36, bottom: 4, containLabel: true },
    legend: { top: 0, right: 0, icon: "circle", itemWidth: 8, itemHeight: 8, itemGap: 16, textStyle: { color: t.sub, fontSize: 12 } },
    tooltip: {
      className: "chart-tooltip",
      trigger: "axis",
      axisPointer: { type: "shadow", shadowStyle: { color: t.sub, opacity: 0.08 } },
      backgroundColor: t.card,
      borderColor: t.line,
      padding: [8, 12],
      textStyle: { color: t.text, fontSize: 12 },
      formatter: (params) => {
        const list = (Array.isArray(params) ? params : [params]) as unknown as TooltipItem[];
        const rows = list.filter((p) => num(p.value) > 0);
        const title = head(list[0]?.axisValue ?? "");
        if (rows.length === 0) return `${title} 暂无执行`;
        const total = rows.reduce((s, p) => s + num(p.value), 0);
        return [`${title} · 共 ${total} 次`, ...rows.map((p) => `${p.marker}${p.seriesName} ${num(p.value)}`)].join("<br/>");
      },
    },
    xAxis: {
      type: "category",
      data: labels,
      axisLine: { lineStyle: { color: t.line } },
      axisTick: { show: false },
      // 刻度较多（几十天）时由图表自动选择显示的标签，避免重叠
      axisLabel:
        labels.length > 31
          ? { color: t.sub, fontSize: 12, interval: "auto" as const, hideOverlap: true }
          : { color: t.sub, fontSize: 12, interval: every },
    },
    yAxis: {
      type: "value",
      minInterval: 1,
      axisLabel: { color: t.sub, fontSize: 12 },
      splitLine: { lineStyle: { color: t.line, type: "dashed" } },
    },
    series: STACK.map((grp, gi) => ({
      type: "bar",
      name: grp.label,
      stack: "runs",
      barMaxWidth: 28,
      itemStyle: { color: t[grp.tone] },
      // 只有堆叠在最顶部的段使用圆角
      data: counts[gi].map((n, h) =>
        n === 0 || counts.slice(gi + 1).some((c) => c[h] > 0) ? n : { value: n, itemStyle: { borderRadius: [3, 3, 0, 0] } },
      ),
    })),
  });
}

/**
 * 将统计接口返回的小时数据归入刻度，返回值可直接传递给 barChart。
 *
 * 接口已按浏览器时区按小时分组，此处只判断每个小时所在的日期和时刻。
 * byDay 为真时一刻度为一天，keys 为每天的「YYYY-MM-DD」；否则一刻度为一小时，keys 为「00」到「23」，
 * 此时只统计 onDay 当天（不指定则不限制日期）。
 */
export function stackCounts(stats: RunStats | null | undefined, byDay: boolean, keys: string[], onDay?: dayjs.Dayjs): number[][] {
  const index = new Map(keys.map((k, i) => [k, i]));
  const counts = STACK.map(() => keys.map(() => 0));
  (stats?.hours ?? []).forEach((h) => {
    const at = dayjs(h.at);
    if (!at.isValid()) return;
    if (!byDay && onDay && !at.isSame(onDay, "day")) return;
    const i = index.get(byDay ? at.format("YYYY-MM-DD") : String(at.hour()).padStart(2, "0"));
    if (i === undefined) return;
    STACK.forEach((grp, g) => {
      grp.statuses.forEach((s) => {
        counts[g][i] += h.byStatus[s] ?? 0;
      });
    });
  });
  return counts;
}

/** 成功率（百分数取整）：成功 ÷ 已结束的次数，待执行、执行中的不计入；无已结束的执行时返回 null */
export function successRate(success: number, running: number, total: number): number | null {
  const done = total - running;
  return done > 0 ? Math.round((success / done) * 100) : null;
}

/** 一段时间内的成功率；running 为未结束的次数 */
export function statsRate(stats: RunStats | null | undefined): number | null {
  if (!stats) return null;
  return successRate(stats.byStatus.success ?? 0, (stats.byStatus.queued ?? 0) + (stats.byStatus.running ?? 0), stats.total);
}

import dayjs from "dayjs";
import { STACK } from "@/components/runBars";
import { exportExcel, headRow } from "@/utils/excel";
import type { RunStats } from "@/types";

/** 趋势中的一行：一个刻度（一小时或一天）内各状态的次数 */
export interface TrendRow {
  label: string;
  /** 按分段的顺序：成功、进行中、已终止、已跳过、失败、失联 */
  counts: number[];
}

/** 成功率为整数百分数；无已结束的执行时显示「—」 */
function successRate(success: number, running: number, total: number): number | string {
  const done = total - running;
  return done > 0 ? Math.round((success / done) * 100) : "—";
}

/** 毫秒转换为秒，保留一位小数；无值时显示「—」 */
function seconds(ms: number): number | string {
  return ms > 0 ? Math.round(ms / 100) / 10 : "—";
}

/** 将报表数据保存为 Excel：汇总、趋势、按任务三张表，与页面显示的数据一致；按任务超过单个工作表的行数上限时自动拆分。 */
export async function exportReportExcel(stats: RunStats, period: string, trend: TrendRow[], fileName: string): Promise<void> {
  const count = (status: keyof RunStats["byStatus"]) => stats.byStatus[status] ?? 0;
  const summary = [
    ["时间段", period],
    ["导出时间", dayjs().format("YYYY-MM-DD HH:mm:ss")],
    [],
    headRow(["指标", "数值"]),
    ["执行次数", stats.total],
    ...STACK.map((grp) => [grp.label, grp.statuses.reduce((n, s) => n + count(s), 0)] as (string | number)[]),
    ["成功率（%）", successRate(count("success"), count("queued") + count("running"), stats.total)],
    ["平均耗时（秒）", seconds(stats.avgMs)],
    ["最长耗时（秒）", seconds(stats.maxMs)],
  ];
  await exportExcel(fileName, [
    // 汇总的行列不规则：不写表头，表头行（指标、数值）包含在数据中
    { name: "汇总", rows: summary, widths: [20, 32] },
    {
      name: "趋势",
      head: ["时间", ...STACK.map((grp) => grp.label), "合计"],
      rows: trend.map((row) => [row.label, ...row.counts, row.counts.reduce((n, c) => n + c, 0)]),
      widths: [20, ...STACK.map(() => 10), 10],
    },
    {
      name: "按任务",
      head: ["应用", "任务", "次数", "成功", "失败", "进行中", "成功率（%）", "平均耗时（秒）", "最长耗时（秒）"],
      rows: stats.jobs.map((j) => [
        j.app, j.name, j.total, j.success, j.failed, j.running,
        successRate(j.success, j.running, j.total), seconds(j.avgMs), seconds(j.maxMs),
      ]),
      widths: [18, 28, 10, 10, 10, 10, 14, 18, 18],
    },
  ]);
}

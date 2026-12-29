import dayjs from "dayjs";
import { saveFile } from "@/api/request";
import { STACK } from "@/components/runBars";
import type { RunStats } from "@/types";

/** 趋势里的一行：一个刻度（一个小时或者一天）里各种状态各有几次 */
export interface TrendRow {
  label: string;
  /** 按分段的顺序：成功、进行中、已终止、已跳过、失败、失联 */
  counts: number[];
}

const HEAD_FILL = "#f1f4f9";

/** 表头那一行：加粗、淡底色 */
const head = (cells: string[]) => cells.map((value) => ({ value, type: String, fontWeight: "bold" as const, backgroundColor: HEAD_FILL }));

/** 成功率是整数百分数；一次都没结束过时写「—」 */
function successRate(success: number, running: number, total: number): number | string {
  const done = total - running;
  return done > 0 ? Math.round((success / done) * 100) : "—";
}

/** 毫秒写成秒，留一位小数；没有值写「—」 */
function seconds(ms: number): number | string {
  return ms > 0 ? Math.round(ms / 100) / 10 : "—";
}

/** 把报表的数据存成 Excel：三张表，汇总、趋势、按任务，和页面上看到的是同一份数。 */
export async function exportReportExcel(stats: RunStats, period: string, trend: TrendRow[], fileName: string): Promise<void> {
  const count = (status: keyof RunStats["byStatus"]) => stats.byStatus[status] ?? 0;
  const summary = [
    ["时间段", period],
    ["导出时间", dayjs().format("YYYY-MM-DD HH:mm:ss")],
    [],
    head(["指标", "数值"]),
    ["执行次数", stats.total],
    ...STACK.map((grp) => [grp.label, grp.statuses.reduce((n, s) => n + count(s), 0)] as (string | number)[]),
    ["成功率（%）", successRate(count("success"), count("queued") + count("running"), stats.total)],
    ["平均耗时（秒）", seconds(stats.avgMs)],
    ["最长耗时（秒）", seconds(stats.maxMs)],
  ];
  const trendSheet = [
    head(["时间", ...STACK.map((grp) => grp.label), "合计"]),
    ...trend.map((row) => [row.label, ...row.counts, row.counts.reduce((n, c) => n + c, 0)]),
  ];
  const jobsSheet = [
    head(["应用", "任务", "次数", "成功", "失败", "执行中", "成功率（%）", "平均耗时（秒）", "最长耗时（秒）"]),
    ...stats.jobs.map((j) => [
      j.app, j.name, j.total, j.success, j.failed, j.running,
      successRate(j.success, j.running, j.total), seconds(j.avgMs), seconds(j.maxMs),
    ]),
  ];
  // 这个库只在导出时用：进页面时不加载，点「导出数据」才取
  const { default: writeXlsxFile } = await import("write-excel-file/browser");
  const blob = await writeXlsxFile(
    [
      { sheet: "汇总", data: summary, columns: [{ width: 20 }, { width: 32 }] },
      { sheet: "趋势", data: trendSheet, columns: [{ width: 20 }, ...STACK.map(() => ({ width: 10 })), { width: 10 }] },
      { sheet: "按任务", data: jobsSheet, columns: [18, 28, 10, 10, 10, 10, 14, 18, 18].map((width) => ({ width })) },
    ],
    { fontFamily: "Microsoft YaHei", fontSize: 11 },
  ).toBlob();
  saveFile({ blob, name: fileName });
}

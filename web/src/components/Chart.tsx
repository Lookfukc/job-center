import { useEffect, useRef } from "react";
import * as echarts from "echarts/core";
import type { EChartsType } from "echarts/core";
import { BarChart, GraphChart, ScatterChart } from "echarts/charts";
import type { BarSeriesOption, GraphSeriesOption, ScatterSeriesOption } from "echarts/charts";
import { GridComponent, LegendComponent, TooltipComponent } from "echarts/components";
import type { GridComponentOption, LegendComponentOption, TooltipComponentOption } from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import { useTheme } from "@/hooks/useTheme";

// 只注册用到的模块，不将整个图表库打包
echarts.use([BarChart, ScatterChart, GraphChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer]);

/** 图表配置。只包含项目用到的配置项，类型错误会被类型检查拦截。 */
export type ChartOption = echarts.ComposeOption<
  BarSeriesOption | ScatterSeriesOption | GraphSeriesOption | GridComponentOption | LegendComponentOption | TooltipComponentOption
>;

/** 绘图颜色，取自页面的配色变量（container.scss 中的 --tl-*）。 */
export interface ChartTheme {
  /** 主要文字 */
  text: string;
  /** 次要文字、坐标轴刻度 */
  sub: string;
  /** 网格线、坐标轴线 */
  line: string;
  /** 提示框底色、数据点边框 */
  card: string;
  ok: string;
  err: string;
  warn: string;
  info: string;
  lost: string;
  neutral: string;
}

/** 按页面当前主题读取颜色。dark 为 ThemeProvider 中的 isDark，仅用于选择默认值。 */
export function chartTheme(dark: boolean): ChartTheme {
  const read = (name: string, fallback: string) =>
    getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback;
  return {
    text: read("--tl-text-1", dark ? "#e8eefb" : "#1c2534"),
    sub: read("--tl-text-2", dark ? "#93a4c0" : "#5b6b82"),
    line: read("--tl-border", dark ? "rgba(148, 163, 184, 0.14)" : "#e6eaf0"),
    card: read("--tl-elevated-bg", dark ? "#13223a" : "#ffffff"),
    ok: read("--tl-ok", dark ? "#4ade80" : "#15803d"),
    err: read("--tl-err", dark ? "#f87171" : "#d42222"),
    warn: read("--tl-warn", dark ? "#fbbf24" : "#b45309"),
    info: read("--tl-info", dark ? "#8ea2ff" : "#2457f5"),
    lost: read("--tl-lost", dark ? "#c4b5fd" : "#6d28d9"),
    neutral: read("--tl-text-3", dark ? "#6d80a0" : "#9aa6b8"),
  };
}

interface Props {
  /** 按给定配色生成图表配置。数据变化时才传入新函数，图表才重新绘制。 */
  build: (t: ChartTheme) => ChartOption;
  height?: number;
  /** 点击图表中的数据项时调用。data 为该数据项携带的数据。 */
  onClick?: (data: unknown) => void;
}

/** 页面中的图表：随容器尺寸变化，主题切换后按新配色重新绘制。 */
export function Chart({ build, height = 240, onClick }: Props) {
  const ref = useRef<HTMLDivElement>(null);
  const { isDark } = useTheme();
  const chart = useRef<EChartsType | null>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const c = echarts.init(el, undefined, { renderer: "canvas" });
    chart.current = c;
    const observer = new ResizeObserver(() => c.resize());
    observer.observe(el);
    return () => {
      observer.disconnect();
      c.dispose();
      chart.current = null;
    };
  }, []);

  useEffect(() => {
    // 配色变量挂载于 <html> 的主题类上，该类由 ThemeProvider 在其自身的 effect 中切换；
    // 父组件的 effect 晚于子组件执行，因此等待下一帧读取颜色，得到的才是新主题的值。
    const frame = requestAnimationFrame(() => chart.current?.setOption(build(chartTheme(isDark)), true));
    return () => cancelAnimationFrame(frame);
  }, [build, isDark]);

  useEffect(() => {
    const c = chart.current;
    if (!c || !onClick) return;
    const handler = (p: { data?: unknown }) => onClick(p.data);
    c.on("click", handler);
    return () => {
      c.off("click", handler);
    };
  }, [onClick]);

  return <div ref={ref} className="chart" style={{ height }} />;
}

// 图表库体积较大，按需加载：打开使用图表的页面时才下载
export default Chart;

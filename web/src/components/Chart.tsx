import { useEffect, useRef } from "react";
import * as echarts from "echarts/core";
import type { EChartsType } from "echarts/core";
import { BarChart, ScatterChart } from "echarts/charts";
import type { BarSeriesOption, ScatterSeriesOption } from "echarts/charts";
import { GridComponent, LegendComponent, TooltipComponent } from "echarts/components";
import type { GridComponentOption, LegendComponentOption, TooltipComponentOption } from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import { useTheme } from "@/hooks/useTheme";

// 只装用到的这几块，不把整套图表库都打进包里
echarts.use([BarChart, ScatterChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer]);

/** 一张图的配置。只列项目里用到的配置项，写错了类型检查会拦下。 */
export type ChartOption = echarts.ComposeOption<
  BarSeriesOption | ScatterSeriesOption | GridComponentOption | LegendComponentOption | TooltipComponentOption
>;

/** 画图用的颜色，取自页面的配色变量（container.scss 里的 --tl-*）。 */
export interface ChartTheme {
  /** 主要的文字 */
  text: string;
  /** 次要的文字、坐标轴的刻度 */
  sub: string;
  /** 网格线、坐标轴线 */
  line: string;
  /** 提示框的底色、点周围的一圈边 */
  card: string;
  ok: string;
  err: string;
  warn: string;
  info: string;
  lost: string;
  neutral: string;
}

/** 按页面此刻的主题取颜色。dark 是 ThemeProvider 里的 isDark，只用来挑兜底值。 */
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
  /** 按给定的配色生成这张图的配置。数据变了才换一个新的函数，图才会重画。 */
  build: (t: ChartTheme) => ChartOption;
  height?: number;
  /** 点到图上的某个数据上。data 是那个点带的数据。 */
  onClick?: (data: unknown) => void;
}

/** 页面里的一张图：跟着容器变宽变窄，换了主题按新配色重画。 */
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
    // 配色变量挂在 <html> 的主题类上，那个类由 ThemeProvider 在它自己的 effect 里换；
    // 父组件的 effect 晚于子组件执行，所以等下一帧再取颜色，拿到的才是新主题的。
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

// 图表库比较大，概览页按需加载：用到图的页面打开时才下载它
export default Chart;

import { lazy, Suspense, useCallback, useMemo, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Alert, Button, Empty, Spin } from "antd";
import { CheckCircleOutlined, CloseCircleOutlined, HistoryOutlined, ReloadOutlined, SyncOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import type { ScatterSeriesOption } from "echarts/charts";
import { appsApi, jobsApi, runsApi } from "@/api";
import type { ChartOption, ChartTheme } from "@/components/Chart";
import { barChart, STACK, stackCounts } from "@/components/runBars";
import { RUN_STATUS_LABELS, RUN_STATUS_META, TRIGGER_LABEL } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtCount, fmtDuration, fmtTime, runElapsed } from "@/utils/format";
import type { RunStatus, RunView } from "@/types";
import "./charts.scss";

// 图表库单独打包，进入该页面时才加载
const Chart = lazy(() => import("@/components/Chart"));

const REFRESH = 15_000;
const HOUR_LABELS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, "0"));
/** 时间线最多显示的任务数：最近有执行的排在前面 */
const MAX_ROWS = 8;
const DAY = 24 * 60 * 60 * 1000;

// 各状态的当前数量：pageSize 设为 1 以减少数据量，只使用 total。
const countRuns = (status?: string) => runsApi.list({ pageSize: 1, status });

// 当日 00:00 至次日 00:00：概览的数字和柱状图只统计当天
const dayStart = () => dayjs().startOf("day");
const todayRange = () => ({ from: dayStart().toISOString(), to: dayStart().add(1, "day").toISOString() });

/** 时间线上图例的顺序 */
const ORDER: RunStatus[] = ["success", "failed", "lost", "killed", "skipped", "running", "queued"];

/** 时间线上的一个点：横坐标为开始时刻（毫秒），纵坐标为所在行 */
interface Point {
  value: [number, number];
  run: RunView;
}

const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);

/** 点的大小随耗时变化：最小 7 像素，耗时越长越大，最大 14 */
function dotSize(run?: RunView): number {
  const ms = run?.started && run.finished ? dayjs(run.finished).diff(dayjs(run.started)) : 0;
  return Math.min(14, 7 + Math.sqrt(Math.max(0, ms) / 1000) / 1.6);
}

/** 最近一批执行的时间线：每个任务一行，一个点表示一次执行 */
function timeline(runs: RunView[]) {
  // 最近有执行的任务排在前面
  const rows: { key: string; name: string }[] = [];
  const index = new Map<string, number>();
  runs.forEach((r) => {
    const key = `${r.app}/${r.jobName}`;
    if (index.has(key) || rows.length >= MAX_ROWS) return;
    index.set(key, rows.length);
    rows.push({ key, name: r.jobName });
  });
  // 同名任务出现在多个应用中时，行首显示「应用 / 任务」以区分
  const names = new Set<string>();
  const dup = new Set<string>();
  rows.forEach((row) => (names.has(row.name) ? dup.add(row.name) : names.add(row.name)));
  const labels = rows.map((row) => (dup.has(row.name) ? row.key : row.name));

  const points: Record<RunStatus, Point[]> = { queued: [], running: [], success: [], failed: [], killed: [], lost: [], skipped: [] };
  let hidden = 0;
  runs.forEach((r) => {
    const row = index.get(`${r.app}/${r.jobName}`);
    if (row === undefined) {
      hidden += 1;
      return;
    }
    points[r.status].push({ value: [dayjs(r.started ?? r.triggered).valueOf(), row], run: r });
  });

  // 跨度小于两天时只显示时刻，否则附带日期
  const times = runs.map((r) => dayjs(r.started ?? r.triggered).valueOf()).filter(Number.isFinite);
  const span = times.length > 1 ? Math.max(...times) - Math.min(...times) : 0;
  const clock = (v: number) => dayjs(v).format(span > 2 * DAY ? "MM-DD HH:mm" : "HH:mm");

  const build = (t: ChartTheme): ChartOption => ({
    animationDuration: 300,
    grid: { left: 8, right: 20, top: 36, bottom: 4, containLabel: true },
    legend: { top: 0, right: 0, icon: "circle", itemWidth: 8, itemHeight: 8, itemGap: 14, textStyle: { color: t.sub, fontSize: 12 } },
    tooltip: {
      trigger: "item",
      backgroundColor: t.card,
      borderColor: t.line,
      padding: [8, 12],
      textStyle: { color: t.text, fontSize: 12 },
      formatter: (p) => {
        const run = (p as unknown as { data?: Point }).data?.run;
        if (!run) return "";
        const meta = RUN_STATUS_META[run.status];
        return [
          `${esc(run.app)} / <b>${esc(run.jobName)}</b> <span style="color:${t[meta.tone]}">●</span> ${meta.label}`,
          `<span style="color:${t.sub}">${TRIGGER_LABEL[run.trigger]}${run.attempt > 0 ? `，第 ${run.attempt + 1} 次` : ""} · ${fmtTime(run.started ?? run.triggered)} · ${runElapsed(run)}</span>`,
          `<span style="color:${t.sub}">点击查看详情</span>`,
        ].join("<br/>");
      },
    },
    xAxis: {
      type: "time",
      axisLine: { lineStyle: { color: t.line } },
      axisTick: { show: false },
      splitLine: { show: false },
      axisLabel: { color: t.sub, fontSize: 12, hideOverlap: true, formatter: (v: number) => clock(v) },
    },
    yAxis: {
      type: "category",
      data: labels,
      inverse: true,
      axisLine: { show: false },
      axisTick: { show: false },
      splitLine: { lineStyle: { color: t.line, type: "dashed" } },
      axisLabel: { color: t.text, fontSize: 12, fontFamily: "Menlo, Consolas, monospace", width: 240, overflow: "truncate" },
    },
    series: ORDER.filter((s) => points[s].length > 0).map((s) => ({
      type: "scatter",
      name: RUN_STATUS_LABELS[s],
      data: points[s] as unknown as ScatterSeriesOption["data"],
      symbolSize: (_: number[], p: unknown) => dotSize((p as { data?: Point }).data?.run),
      itemStyle: { color: t[RUN_STATUS_META[s].tone], opacity: 0.9, borderColor: t.card, borderWidth: 1.5 },
      emphasis: { scale: 1.6 },
    })),
  });
  return { build, rows: rows.length, hidden };
}

function Overview() {
  const navigate = useNavigate();
  // 当日 00:00 至今的执行：上方的数字和按小时的柱状图均来自此处
  const today = useFetch(() => runsApi.stats(todayRange()), [], { interval: REFRESH });
  const active = useFetch(() => Promise.all([countRuns("running"), countRuns("queued")]), [], { interval: REFRESH });
  // 时间线显示最近 200 次执行
  const sample = useFetch(() => runsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const jobs = useFetch(() => jobsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const instances = useFetch(() => appsApi.instances(), [], { interval: REFRESH });

  const refreshAll = () => {
    today.refresh();
    active.refresh();
    sample.refresh();
    jobs.refresh();
    instances.refresh();
  };

  const error = today.error || active.error || sample.error || jobs.error || instances.error;
  const [running, queued] = active.data ?? [];
  const stats = today.data;
  const by = stats?.byStatus ?? {};
  // 两张图以它为依赖，未读取到数据时返回同一个空数组，避免每次渲染均生成新引用
  const runs = useMemo(() => sample.data?.items ?? [], [sample.data]);
  const instanceList = instances.data ?? [];

  const total = stats?.total ?? 0;
  const activeToday = (by.queued ?? 0) + (by.running ?? 0);
  // 成功率按已结束的执行计算，待执行、执行中的不计入
  const rate = total > activeToday ? Math.round(((by.success ?? 0) / (total - activeToday)) * 100) : null;

  // 点击数字后查看的时间范围即为今天
  const start = dayStart();
  const todayRuns = `/runs?from=${encodeURIComponent(start.toISOString())}&to=${encodeURIComponent(start.add(1, "day").toISOString())}`;

  // 数据变化时才重新计算图表配置；配色由 Chart 在绘制时按当前主题读取
  const hours = useMemo(
    () => barChart(HOUR_LABELS, stackCounts(stats, false, HOUR_LABELS, dayjs()), (h) => `${h} 点`),
    [stats],
  );
  const runsChart = useMemo(() => timeline(runs), [runs]);
  const openRun = useCallback(
    (data: unknown) => {
      const id = (data as { run?: RunView } | undefined)?.run?.id;
      if (id) navigate(`/runs/${id}`);
    },
    [navigate],
  );

  // 图表外框：加载时显示加载状态，无数据时显示空状态
  const frame = (chart: ReactNode, has: boolean, loading: boolean, loadingText: string, emptyText: string) => {
    if (has) return chart;
    if (loading) {
      return (
        <div className="state-box">
          <Spin />
          <p>{loadingText}</p>
        </div>
      );
    }
    return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={emptyText} />;
  };

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">概览</h1>
          <p className="page-sub">今日概况，每 15 秒自动刷新</p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>
            刷新
          </Button>
        </div>
      </div>

      {error && <Alert className="notice" type="error" showIcon message={error} />}

      <Spin spinning={today.loading}>
        <div className="kpi-grid">
          <Link to={todayRuns} className="kpi is-link">
            <div className="kpi-label">
              <HistoryOutlined />
              执行次数
            </div>
            <div className="kpi-value">{fmtCount(total)}</div>
            <div className="kpi-foot">今日 00:00 至今</div>
          </Link>
          <Link to={`${todayRuns}&status=success`} className="kpi is-link">
            <div className="kpi-label">
              <CheckCircleOutlined />
              成功
            </div>
            <div className="kpi-value">
              {fmtCount(by.success)}
              {rate !== null && <small>成功率 {rate}%</small>}
            </div>
            <div className="kpi-foot">按执行次数计算，每次重试各计一次</div>
          </Link>
          <Link to={`${todayRuns}&status=failed`} className="kpi is-link">
            <div className="kpi-label">
              <CloseCircleOutlined />
              失败
            </div>
            <div className="kpi-value">{fmtCount(by.failed)}</div>
            <div className="kpi-foot">今日失败的执行，点击查看</div>
          </Link>
          <Link to="/runs?status=running" className="kpi is-link">
            <div className="kpi-label">
              <SyncOutlined />
              执行中
            </div>
            <div className="kpi-value">
              {fmtCount(running?.total)}
              {(queued?.total ?? 0) > 0 && <small>另有 {queued?.total} 次待执行</small>}
            </div>
            <div className="kpi-foot">
              在线实例 {instanceList.filter((i) => i.live).length} / {instanceList.length} · 任务 {jobs.data?.total ?? 0}
            </div>
          </Link>
        </div>
      </Spin>

      <section className="panel gap-top">
        <div className="panel-head">
          <div>
            <span className="panel-title">今天的执行</span>
            <span className="panel-sub">按小时分布，00:00 至今</span>
          </div>
          <div className="panel-extra">
            <Link to="/report">查看更多日期</Link>
          </div>
        </div>
        <div className="panel-body">
          {frame(
            <Suspense fallback={<div className="chart-pending" style={{ height: 240 }}><Spin /></div>}>
              <Chart build={hours} height={240} />
            </Suspense>,
            total > 0,
            today.loading,
            "正在加载今日执行",
            "今日暂无执行",
          )}
        </div>
      </section>

      <section className="panel gap-top">
        <div className="panel-head">
          <div>
            <span className="panel-title">最近执行</span>
            <span className="panel-sub">
              每个点表示一次执行，点击查看详情
              {runsChart.hidden > 0 ? ` · 任务较多，仅显示最近活跃的 ${runsChart.rows} 个` : ""}
            </span>
          </div>
          <div className="panel-extra">
            <Link to="/runs">全部</Link>
          </div>
        </div>
        <div className="panel-body">
          {frame(
            <Suspense fallback={<div className="chart-pending" style={{ height: Math.max(150, 44 + runsChart.rows * 36) }}><Spin /></div>}>
              <Chart build={runsChart.build} height={Math.max(150, 44 + runsChart.rows * 36)} onClick={openRun} />
            </Suspense>,
            runs.length > 0,
            sample.loading,
            "正在加载执行记录",
            "暂无执行记录",
          )}
        </div>
      </section>
    </div>
  );
}

export default Overview;

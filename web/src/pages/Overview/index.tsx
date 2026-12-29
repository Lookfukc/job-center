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

// 图表库单独打包，进这个页面时才加载
const Chart = lazy(() => import("@/components/Chart"));

const REFRESH = 15_000;
const HOUR_LABELS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, "0"));
/** 时间线上最多画几个任务：最近有执行的排前面 */
const MAX_ROWS = 8;
const DAY = 24 * 60 * 60 * 1000;

// 此刻各有多少次。pageSize 给 1 是为了少取点东西，只要 total。
const countRuns = (status?: string) => runsApi.list({ pageSize: 1, status });

// 今天 0 点到明天 0 点：概览上的数字和柱状图都只算今天
const dayStart = () => dayjs().startOf("day");
const todayRange = () => ({ from: dayStart().toISOString(), to: dayStart().add(1, "day").toISOString() });

/** 时间线上图例的顺序 */
const ORDER: RunStatus[] = ["success", "failed", "lost", "killed", "skipped", "running", "queued"];

/** 时间线上的一个点：横坐标是开始的时刻（毫秒），纵坐标是第几行 */
interface Point {
  value: [number, number];
  run: RunView;
}

const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);

/** 点的大小跟着耗时走：一眨眼的 7 像素，跑得越久越大，最大 14 */
function dotSize(run?: RunView): number {
  const ms = run?.started && run.finished ? dayjs(run.finished).diff(dayjs(run.started)) : 0;
  return Math.min(14, 7 + Math.sqrt(Math.max(0, ms) / 1000) / 1.6);
}

/** 最近这批执行的时间线：每个任务一行，一个点是一次执行 */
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
  // 同名的任务出现在几个应用里时，行首写「应用 / 任务」才分得清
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

  // 跨度不到两天只写时刻，再长就带上日期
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
          `<span style="color:${t.sub}">点击看详情</span>`,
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
  // 今天 0 点到现在的执行：上面的数字和按小时的柱状图都从这里来
  const today = useFetch(() => runsApi.stats(todayRange()), [], { interval: REFRESH });
  const active = useFetch(() => Promise.all([countRuns("running"), countRuns("queued")]), [], { interval: REFRESH });
  // 时间线画的是最近 200 次执行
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
  // 两张图拿它当依赖，取不到时也给同一个空数组，别每次都换新的
  const runs = useMemo(() => sample.data?.items ?? [], [sample.data]);
  const instanceList = instances.data ?? [];

  const total = stats?.total ?? 0;
  const activeToday = (by.queued ?? 0) + (by.running ?? 0);
  // 成功率按已经结束的算，待执行、执行中的不算
  const rate = total > activeToday ? Math.round(((by.success ?? 0) / (total - activeToday)) * 100) : null;

  // 点数字进去看的就是今天这一段
  const start = dayStart();
  const todayRuns = `/runs?from=${encodeURIComponent(start.toISOString())}&to=${encodeURIComponent(start.add(1, "day").toISOString())}`;

  // 数据变了才重算图的配置；配色由 Chart 在画的时候按当前主题取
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

  // 图外面那一格：取的时候转圈，一条都没有就直说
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
          <p className="page-sub">今天的情况，每 15 秒自动刷新</p>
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
              执行记录
            </div>
            <div className="kpi-value">{fmtCount(total)}</div>
            <div className="kpi-foot">今天 0 点到现在</div>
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
            <div className="kpi-foot">按执行次数算，重试的每次各算一次</div>
          </Link>
          <Link to={`${todayRuns}&status=failed`} className="kpi is-link">
            <div className="kpi-label">
              <CloseCircleOutlined />
              失败
            </div>
            <div className="kpi-value">{fmtCount(by.failed)}</div>
            <div className="kpi-foot">今天失败的，点进去看是哪几次</div>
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
            <span className="panel-sub">按小时分布，0 点到现在</span>
          </div>
          <div className="panel-extra">
            <Link to="/report">看更多天</Link>
          </div>
        </div>
        <div className="panel-body">
          {frame(
            <Suspense fallback={<Spin />}>
              <Chart build={hours} height={240} />
            </Suspense>,
            total > 0,
            today.loading,
            "正在取今天的执行",
            "今天还没有执行",
          )}
        </div>
      </section>

      <section className="panel gap-top">
        <div className="panel-head">
          <div>
            <span className="panel-title">最近执行</span>
            <span className="panel-sub">
              每个点是一次执行，点开看详情
              {runsChart.hidden > 0 ? ` · 任务多，只画了最近活跃的 ${runsChart.rows} 个` : ""}
            </span>
          </div>
          <div className="panel-extra">
            <Link to="/runs">全部</Link>
          </div>
        </div>
        <div className="panel-body">
          {frame(
            <Suspense fallback={<Spin />}>
              <Chart build={runsChart.build} height={Math.max(150, 44 + runsChart.rows * 36)} onClick={openRun} />
            </Suspense>,
            runs.length > 0,
            sample.loading,
            "正在取执行记录",
            "还没有执行记录",
          )}
        </div>
      </section>
    </div>
  );
}

export default Overview;

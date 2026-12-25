import { lazy, Suspense, useCallback, useMemo, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Alert, Button, Empty, Spin } from "antd";
import { CheckCircleOutlined, CloseCircleOutlined, HistoryOutlined, ReloadOutlined, SyncOutlined } from "@ant-design/icons";
import dayjs from "dayjs";
import type { ScatterSeriesOption } from "echarts/charts";
import { appsApi, jobsApi, runsApi, systemApi } from "@/api";
import type { ChartOption, ChartTheme } from "@/components/Chart";
import { RUN_STATUS_LABELS, RUN_STATUS_META, TRIGGER_LABEL } from "@/components/StatusTag";
import { useFetch } from "@/hooks/useFetch";
import { fmtCount, fmtDuration, fmtTime, runElapsed } from "@/utils/format";
import type { RunStatus, RunView } from "@/types";
import "./charts.scss";

// 图表库单独打包，进这个页面时才加载
const Chart = lazy(() => import("@/components/Chart"));

const REFRESH = 15_000;
const HOURS = Array.from({ length: 24 }, (_, h) => h);
/** 时间线上最多画几个任务：最近有执行的排前面 */
const MAX_ROWS = 8;
const DAY = 24 * 60 * 60 * 1000;

// 各状态一共有多少次。pageSize 给 1 是为了少取点东西，只要 total。
const countRuns = (status?: string) => runsApi.list({ pageSize: 1, status });

/** 分布图里从下往上摞的几段 */
const STACK: { label: string; tone: keyof ChartTheme; statuses: RunStatus[] }[] = [
  { label: "成功", tone: "ok", statuses: ["success"] },
  { label: "进行中", tone: "info", statuses: ["queued", "running"] },
  { label: "已终止", tone: "warn", statuses: ["killed"] },
  { label: "已跳过", tone: "neutral", statuses: ["skipped"] },
  { label: "失败", tone: "err", statuses: ["failed"] },
  { label: "失联", tone: "lost", statuses: ["lost"] },
];

/** 时间线上图例的顺序 */
const ORDER: RunStatus[] = ["success", "failed", "lost", "killed", "skipped", "running", "queued"];

/** 时间线上的一个点：横坐标是开始的时刻（毫秒），纵坐标是第几行 */
interface Point {
  value: [number, number];
  run: RunView;
}

interface TooltipItem {
  axisValue?: string;
  seriesName: string;
  value: number | { value: number };
  marker: string;
}

const num = (v: TooltipItem["value"]) => (typeof v === "number" ? v : v.value);
const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);

/** 每种状态在各个小时里有多少次 */
function hourCounts(runs: RunView[]): number[][] {
  const counts = STACK.map(() => HOURS.map(() => 0));
  runs.forEach((r) => {
    const at = dayjs(r.triggered);
    if (!at.isValid()) return;
    const g = STACK.findIndex((grp) => grp.statuses.includes(r.status));
    if (g >= 0) counts[g][at.hour()] += 1;
  });
  return counts;
}

/** 按触发的小时分布：一根柱子是一个小时，按状态分段摞起来 */
function hourChart(counts: number[][]): (t: ChartTheme) => ChartOption {
  return (t) => ({
    animationDuration: 300,
    grid: { left: 8, right: 12, top: 36, bottom: 4, containLabel: true },
    legend: { top: 0, right: 0, icon: "circle", itemWidth: 8, itemHeight: 8, itemGap: 16, textStyle: { color: t.sub, fontSize: 12 } },
    tooltip: {
      trigger: "axis",
      axisPointer: { type: "shadow", shadowStyle: { color: t.sub, opacity: 0.08 } },
      backgroundColor: t.card,
      borderColor: t.line,
      padding: [8, 12],
      textStyle: { color: t.text, fontSize: 12 },
      formatter: (params) => {
        const list = (Array.isArray(params) ? params : [params]) as unknown as TooltipItem[];
        const rows = list.filter((p) => num(p.value) > 0);
        const head = `${list[0]?.axisValue ?? ""} 点`;
        if (rows.length === 0) return `${head}没有执行`;
        const total = rows.reduce((s, p) => s + num(p.value), 0);
        return [`${head} · 共 ${total} 次`, ...rows.map((p) => `${p.marker}${p.seriesName} ${num(p.value)}`)].join("<br/>");
      },
    },
    xAxis: {
      type: "category",
      data: HOURS.map((h) => String(h).padStart(2, "0")),
      axisLine: { lineStyle: { color: t.line } },
      axisTick: { show: false },
      axisLabel: { color: t.sub, fontSize: 12, interval: 2 },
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
      // 只有摞在最上面的那一段圆角
      data: counts[gi].map((n, h) =>
        n === 0 || counts.slice(gi + 1).some((c) => c[h] > 0) ? n : { value: n, itemStyle: { borderRadius: [3, 3, 0, 0] } },
      ),
    })),
  });
}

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
  const counts = useFetch(
    () =>
      Promise.all([countRuns(), countRuns("success"), countRuns("failed"), countRuns("running"), countRuns("queued")]),
    [],
    { interval: REFRESH },
  );
  // 两张图画的是同一批：最近 200 次执行
  const sample = useFetch(() => runsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const jobs = useFetch(() => jobsApi.list({ pageSize: 200 }), [], { interval: REFRESH });
  const instances = useFetch(() => appsApi.instances(), [], { interval: REFRESH });
  const info = useFetch(() => systemApi.info(), [], { interval: 60_000 });

  const refreshAll = () => {
    counts.refresh();
    sample.refresh();
    jobs.refresh();
    instances.refresh();
    info.refresh();
  };

  const error = counts.error || sample.error || jobs.error || instances.error;
  const [total, success, failed, running, queued] = counts.data ?? [];
  // 两张图拿它当依赖，取不到时也给同一个空数组，别每次都换新的
  const runs = useMemo(() => sample.data?.items ?? [], [sample.data]);
  const instanceList = instances.data ?? [];

  // 数据变了才重算图的配置；配色由 Chart 在画的时候按当前主题取
  const hours = useMemo(() => hourChart(hourCounts(runs)), [runs]);
  const runsChart = useMemo(() => timeline(runs), [runs]);
  const openRun = useCallback(
    (data: unknown) => {
      const id = (data as { run?: RunView } | undefined)?.run?.id;
      if (id) navigate(`/runs/${id}`);
    },
    [navigate],
  );

  // 图外面那一格：取的时候转圈，一条都没有就直说
  const frame = (chart: ReactNode) => {
    if (runs.length > 0) return chart;
    if (sample.loading) {
      return (
        <div className="state-box">
          <Spin />
          <p>正在取执行记录</p>
        </div>
      );
    }
    return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有执行记录" />;
  };

  const sys = info.data;
  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">概览</h1>
          <p className="page-sub">
            每 15 秒自动刷新
            {sys && <> · 执行记录保留 {sys.retentionDays} 天</>}
          </p>
        </div>
        <div className="page-actions">
          <Button icon={<ReloadOutlined />} onClick={refreshAll}>
            刷新
          </Button>
        </div>
      </div>

      {error && <Alert className="notice" type="error" showIcon message={error} />}

      <Spin spinning={counts.loading}>
        <div className="kpi-grid">
          <Link to="/runs" className="kpi is-link">
            <div className="kpi-label">
              <HistoryOutlined />
              执行记录
            </div>
            <div className="kpi-value">{fmtCount(total?.total)}</div>
            <div className="kpi-foot">保留期内的全部执行</div>
          </Link>
          <Link to="/runs?status=success" className="kpi is-link">
            <div className="kpi-label">
              <CheckCircleOutlined />
              成功
            </div>
            <div className="kpi-value">
              {fmtCount(success?.total)}
              {total?.total ? <small>成功率 {Math.round(((success?.total ?? 0) / total.total) * 100)}%</small> : null}
            </div>
            <div className="kpi-foot">按执行次数算，重试的每次各算一次</div>
          </Link>
          <Link to="/runs?status=failed" className="kpi is-link">
            <div className="kpi-label">
              <CloseCircleOutlined />
              失败
            </div>
            <div className="kpi-value">{fmtCount(failed?.total)}</div>
            <div className="kpi-foot">点进去看是哪几次</div>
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
            <span className="panel-title">最近 {runs.length} 次执行</span>
            <span className="panel-sub">按触发的小时分布</span>
          </div>
        </div>
        <div className="panel-body">
          {frame(
            runs.length > 0 ? (
              <Suspense fallback={<Spin />}>
                <Chart build={hours} height={240} />
              </Suspense>
            ) : null,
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
            runs.length > 0 ? (
              <Suspense fallback={<Spin />}>
                <Chart build={runsChart.build} height={Math.max(150, 44 + runsChart.rows * 36)} onClick={openRun} />
              </Suspense>
            ) : null,
          )}
        </div>
      </section>
    </div>
  );
}

export default Overview;

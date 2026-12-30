import { lazy, Suspense, useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Alert, App as AntdApp, Button, DatePicker, Empty, Segmented, Spin, Table, type TableColumnsType } from "antd";
import {
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  DownloadOutlined,
  FileExcelOutlined,
  HistoryOutlined,
  ReloadOutlined,
  StopOutlined,
} from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { runsApi } from "@/api";
import { useCan } from "@/hooks/useCan";
import { P } from "@/perms";
import { errorMessage } from "@/api/request";
import { barChart, stackCounts, statsRate } from "@/components/runBars";
import { useFetch } from "@/hooks/useFetch";
import { fmtCount, fmtDuration } from "@/utils/format";
import type { RunJobStats } from "@/types";
import { exportReportExcel } from "./exportExcel";
import { exportNodeImage } from "./exportImage";
import "../Overview/charts.scss";

// 图表库单独打包，进这个页面时才加载
const Chart = lazy(() => import("@/components/Chart"));

const MODES = [
  { label: "今天", value: "today" },
  { label: "近 7 天", value: "week" },
  { label: "自定义", value: "custom" },
];
const HOUR_LABELS = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, "0"));

const pct = (n: number | null) => (n === null ? "—" : `${n}%`);
/** 耗时：一次都没跑完过时写「—」 */
const took = (ms: number) => (ms > 0 ? fmtDuration(ms) : "—");
/** 一个任务的成功率：成功 ÷ 已经结束的次数，待执行、执行中的不算 */
const jobRate = (j: RunJobStats) => (j.total > j.running ? Math.round((j.success / (j.total - j.running)) * 100) : null);

function Report() {
  const [params, setParams] = useSearchParams();
  const { message } = AntdApp.useApp();
  const { can } = useCan();
  // 图表那一块：下载图片时画的是它
  const captureRef = useRef<HTMLDivElement>(null);
  const [busy, setBusy] = useState<"image" | "excel" | null>(null);

  const raw = params.get("range") ?? "today";
  const mode = MODES.some((m) => m.value === raw) ? raw : "today";
  const today = dayjs().startOf("day");

  // 统计的时间段：两头都是当地一天的起点，from 含、to 不含
  let from = today;
  let to = today.add(1, "day");
  if (mode === "week") {
    from = today.subtract(6, "day");
  } else if (mode === "custom") {
    const f = dayjs(params.get("from") ?? "");
    const t = dayjs(params.get("to") ?? "");
    if (f.isValid()) from = f.startOf("day");
    if (t.isValid()) to = t.startOf("day");
    if (!to.isAfter(from)) {
      from = today.subtract(6, "day");
      to = today.add(1, "day");
    }
  }
  const fromIso = from.toISOString();
  const toIso = to.toISOString();
  // 下载的文件名里的日期：一天写一个，多天写「起到止」
  const stamp =
    from.isSame(to.subtract(1, "day"), "day") ? from.format("YYYY-MM-DD") : `${from.format("YYYY-MM-DD")}到${to.subtract(1, "day").format("YYYY-MM-DD")}`;

  const stats = useFetch(() => runsApi.stats({ from: fromIso, to: toIso }), [fromIso, toIso], {});
  const s = stats.data;
  const by = s?.byStatus ?? {};
  const rate = statsRate(s);

  // 点数字、点任务进去，看的就是同一段时间里的执行记录
  const runsLink = (extra = "") => `/runs?from=${encodeURIComponent(fromIso)}&to=${encodeURIComponent(toIso)}${extra}`;
  const jobRuns = (j: RunJobStats) => runsLink(`&jobId=${encodeURIComponent(j.jobId)}`);

  // 一天按小时画，多天按天画；trend 是导出 Excel 用的同一份数
  const { chart, period, byDay, trend } = useMemo(() => {
    const start = dayjs(fromIso);
    const end = dayjs(toIso).subtract(1, "day");
    const days: Dayjs[] = [];
    for (let d = start; d.isBefore(end) || d.isSame(end, "day"); d = d.add(1, "day")) days.push(d);
    const span = days.length > 1 ? `${start.format("M月D日")} 到 ${end.format("M月D日")}` : start.format("M月D日");
    if (days.length === 1) {
      const counts = stackCounts(s, false, HOUR_LABELS, start);
      return {
        period: span,
        byDay: false,
        chart: barChart(HOUR_LABELS, counts, (h) => `${h} 点`),
        trend: HOUR_LABELS.map((h, i) => ({ label: `${start.format("M月D日")} ${h}:00`, counts: counts.map((c) => c[i]) })),
      };
    }
    const withYear = start.year() !== end.year();
    const keys = days.map((d) => d.format("YYYY-MM-DD"));
    const counts = stackCounts(s, true, keys);
    return {
      period: span,
      byDay: true,
      chart: barChart(days.map((d) => d.format(withYear ? "YY-MM-DD" : "MM-DD")), counts, (d) => d, 0),
      trend: days.map((d, i) => ({ label: d.format("YYYY-MM-DD"), counts: counts.map((c) => c[i]) })),
    };
  }, [s, fromIso, toIso]);

  const pick = (value: string) => {
    const next = new URLSearchParams(params);
    next.delete("from");
    next.delete("to");
    if (value === "today") next.delete("range");
    else next.set("range", value);
    setParams(next);
  };
  const pickDays = (v: [Dayjs | null, Dayjs | null] | null) => {
    if (!v?.[0] || !v?.[1]) return;
    setParams({
      range: "custom",
      from: v[0].startOf("day").toISOString(),
      to: v[1].startOf("day").add(1, "day").toISOString(),
    });
  };

  const run = async (kind: "image" | "excel", fn: () => Promise<void>, fail: string) => {
    setBusy(kind);
    try {
      await fn();
    } catch (err) {
      message.error(errorMessage(err, fail));
    } finally {
      setBusy(null);
    }
  };
  const download = () => {
    const node = captureRef.current;
    if (node) run("image", () => exportNodeImage(node, `报表-${stamp}.png`), "下载失败");
  };
  const exportExcel = () => {
    if (s) run("excel", () => exportReportExcel(s, period, trend, `报表-${stamp}.xlsx`), "导出失败");
  };

  const columns: TableColumnsType<RunJobStats> = [
    {
      title: "任务",
      key: "job",
      sorter: (a, b) => a.app.localeCompare(b.app) || a.name.localeCompare(b.name),
      render: (_, j) => (
        <Link className="cell-2" to={jobRuns(j)}>
          <span className="cell-main">{j.name}</span>
          <span className="cell-sub">{j.app}</span>
        </Link>
      ),
    },
    {
      title: "次数",
      dataIndex: "total",
      defaultSortOrder: "descend",
      sorter: (a, b) => a.total - b.total,
      render: (v: number) => <span className="num">{fmtCount(v)}</span>,
    },
    {
      title: "成功",
      dataIndex: "success",
      sorter: (a, b) => a.success - b.success,
      render: (v: number) => <span className="num">{fmtCount(v)}</span>,
    },
    {
      title: "失败",
      dataIndex: "failed",
      sorter: (a, b) => a.failed - b.failed,
      render: (v: number) => <span className="num" style={v > 0 ? { color: "var(--tl-err)", fontWeight: 600 } : undefined}>{fmtCount(v)}</span>,
    },
    {
      title: "成功率",
      key: "rate",
      sorter: (a, b) => (jobRate(a) ?? -1) - (jobRate(b) ?? -1),
      render: (_, j) => <span className="num">{pct(jobRate(j))}</span>,
    },
    {
      title: "平均耗时",
      dataIndex: "avgMs",
      sorter: (a, b) => a.avgMs - b.avgMs,
      render: (v: number) => <span className="num">{took(v)}</span>,
    },
    {
      title: "最长耗时",
      dataIndex: "maxMs",
      sorter: (a, b) => a.maxMs - b.maxMs,
      render: (v: number) => <span className="num">{took(v)}</span>,
    },
  ];

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">报表</h1>
          <p className="page-sub">按触发时刻统计，重试的每次各算一次</p>
        </div>
        <div className="page-actions">
          <Segmented options={MODES} value={mode} onChange={(v) => pick(String(v))} />
          {mode === "custom" && (
            <DatePicker.RangePicker
              allowClear={false}
              variant="outlined"
              value={[dayjs(fromIso), dayjs(toIso).subtract(1, "day")]}
              disabledDate={(d) => d.isAfter(today, "day")}
              onChange={pickDays}
            />
          )}
          {can(P.reportExportData) && (
            <Button icon={<FileExcelOutlined />} loading={busy === "excel"} disabled={stats.loading || !s} onClick={exportExcel}>
              导出数据
            </Button>
          )}
          <Button icon={<ReloadOutlined />} onClick={() => stats.refresh()} />
        </div>
      </div>

      {stats.error && <Alert className="notice" type="error" showIcon message={errorMessage(stats.error, "统计没取到")} />}

      <>
        <Spin spinning={stats.loading}>
          <div className="kpi-grid kpi-grid-5">
            <Link to={runsLink()} className="kpi is-link">
              <div className="kpi-label">
                <HistoryOutlined />
                执行次数
              </div>
              <div className="kpi-value">{fmtCount(s?.total)}</div>
              <div className="kpi-foot">{mode === "today" ? "今天 0 点到现在" : period}</div>
            </Link>
            <Link to={runsLink("&status=success")} className="kpi is-link">
              <div className="kpi-label">
                <CheckCircleOutlined />
                成功
              </div>
              <div className="kpi-value">
                {fmtCount(by.success)}
                {rate !== null && <small>成功率 {rate}%</small>}
              </div>
              <div className="kpi-foot">成功率按已经结束的次数算</div>
            </Link>
            <Link to={runsLink("&status=failed")} className="kpi is-link">
              <div className="kpi-label">
                <CloseCircleOutlined />
                失败
              </div>
              <div className="kpi-value">{fmtCount(by.failed)}</div>
              <div className="kpi-foot">点进去看是哪几次</div>
            </Link>
            <Link to={runsLink("&status=killed")} className="kpi is-link">
              <div className="kpi-label">
                <StopOutlined />
                已终止
              </div>
              <div className="kpi-value">
                {fmtCount(by.killed)}
                {(by.lost ?? 0) > 0 && <small>另有 {fmtCount(by.lost)} 次失联</small>}
              </div>
              <div className="kpi-foot">手动终止的，或者被覆盖的</div>
            </Link>
            <div className="kpi">
              <div className="kpi-label">
                <ClockCircleOutlined />
                平均耗时
              </div>
              <div className="kpi-value">{took(s?.avgMs ?? 0)}</div>
              <div className="kpi-foot">
                最长 {took(s?.maxMs ?? 0)} · 跑完 {fmtCount(s?.timed)} 次
              </div>
            </div>
          </div>
        </Spin>

        <section ref={captureRef} className="panel gap-top">
          <div className="panel-head">
            <div>
              <h3 className="panel-title">{period}</h3>
              <span className="panel-sub">{byDay ? "每天一根柱子" : "每小时一根柱子"}，按状态分段</span>
            </div>
            <div className="panel-extra">
                {can(P.reportDownloadImage) && (
                  <Button className="capture-skip" size="small" icon={<DownloadOutlined />} loading={busy === "image"} disabled={stats.loading || !s} onClick={download}>
                    下载
                  </Button>
                )}
            </div>
          </div>
          <div className="panel-body">
            {(s?.total ?? 0) > 0 ? (
              <Suspense fallback={<Spin />}>
                <Chart build={chart} height={260} />
              </Suspense>
            ) : stats.loading ? (
              <div className="state-box">
                <Spin />
                <p>正在统计</p>
              </div>
            ) : (
              <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="这段时间里没有执行" />
            )}
          </div>
        </section>

        <section className="panel gap-top">
          <div className="panel-head">
            <div>
              <h3 className="panel-title">按任务</h3>
              <span className="panel-sub">点任务名看它在这段时间里的执行记录</span>
            </div>
          </div>
          <Table<RunJobStats>
            className="table-noborder"
            rowKey="jobId"
            size="middle"
            loading={stats.loading}
            dataSource={s?.jobs ?? []}
            columns={columns}
            pagination={{ defaultPageSize: 10, showSizeChanger: true, pageSizeOptions: [10, 20, 50], showTotal: (n) => `共 ${n} 个任务` }}
            locale={{ emptyText: "这段时间里没有执行" }}
          />
        </section>
      </>
    </div>
  );
}

export default Report;

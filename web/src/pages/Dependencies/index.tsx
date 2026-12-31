import { Fragment, lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { App, Button, Drawer, Empty, Select, Spin } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import type { GraphSeriesOption } from "echarts/charts";
import { appsApi, jobsApi } from "@/api";
import { errorMessage } from "@/api/request";
import type { ChartOption, ChartTheme } from "@/components/Chart";
import { Chip, RunStatusTag, runStatusLabel } from "@/components/StatusTag";
import { useCan } from "@/hooks/useCan";
import { useFetch } from "@/hooks/useFetch";
import { useQueryState } from "@/hooks/useQueryState";
import { P } from "@/perms";
import { DEP_MODES, type AppView, type DepMode, type DependencyNode } from "@/types";
import { COL, layoutGraph, nodeState, nodeTitle, type LaidEdge, type LaidGraph, type NodeState } from "./layout";
import "./dependencies.scss";

const Chart = lazy(() => import("@/components/Chart"));

// 依赖关系页面：选择应用后以图形展示任务之间的上游与下游关系，点击节点查看详情

const NO_APPS: AppView[] = [];
const CHART_HEIGHT = 600;
const MAX_CHART_HEIGHT = 960;
// 图表四周留出的空白，与图表配置中的 left、right、top、bottom 一致
const PAD_X = 24;
const PAD_Y = 40;
/** 箭头与节点中心的距离（像素） */
const ARROW_GAP = 14;
const EMPTY_OPTION: ChartOption = {};

/** 提示框中的文字经 HTML 转义 */
const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);

const modeLabel = (mode: DepMode) => DEP_MODES.find((m) => m.value === mode)?.label ?? mode;

/** 图表数据项携带的信息 */
interface NodeItem {
  kind: "node";
  node: DependencyNode;
  isolated: boolean;
}
interface EdgeItem {
  kind: "edge";
  from: string;
  to: string;
  mode: DepMode;
}
type ItemData = NodeItem | EdgeItem;

const stateColor = (state: NodeState, t: ChartTheme) => {
  switch (state) {
    case "success":
      return t.ok;
    case "failed":
      return t.err;
    case "disabled":
      return t.neutral;
    default:
      return t.info;
  }
};

function buildOption(t: ChartTheme, laid: LaidGraph, selected: string | null, rectW: number, rectH: number): ChartOption {
  const boxW = laid.box.maxX - laid.box.minX;
  const boxH = laid.box.maxY - laid.box.minY;
  // 图表将包围盒等比缩放并居中到绘图区，据此把像素距离换算为布局坐标
  const pull = ARROW_GAP / Math.max(0.05, Math.min(rectW / boxW, rectH / boxH));
  const byId = new Map(laid.nodes.map((n) => [n.node.jobId, n.node]));

  // 选中节点后，与其没有直接依赖关系的节点和连线淡化
  const related = new Set<string>();
  if (selected) {
    related.add(selected);
    for (const e of laid.edges) {
      if (e.edge.from === selected) related.add(e.edge.to);
      if (e.edge.to === selected) related.add(e.edge.from);
    }
  }
  const dimNode = (id: string) => !!selected && !related.has(id);
  const dimEdge = (e: LaidEdge) => !!selected && e.edge.from !== selected && e.edge.to !== selected;

  // 两个系列放置相同的两个定位点，使包围盒一致、坐标换算一致；定位点不绘制图形
  const anchors = [
    { name: "__anchor_a", x: laid.box.minX, y: laid.box.minY, symbol: "none" },
    { name: "__anchor_b", x: laid.box.maxX, y: laid.box.maxY, symbol: "none" },
  ];
  const frame = {
    type: "graph" as const,
    layout: "none" as const,
    preserveAspect: true as const,
    left: PAD_X,
    right: PAD_X,
    top: PAD_Y,
    bottom: PAD_Y,
  };

  // 连线从上游中心指向下游，终点沿连线方向回缩，使箭头停在下游节点边缘
  const ends = laid.edges.flatMap((e, i) => {
    const dx = e.x2 - e.x1;
    const dy = e.y2 - e.y1;
    const d = Math.hypot(dx, dy) || 1;
    return [
      { name: `__from_${i}`, x: e.x1, y: e.y1, symbol: "none" },
      { name: `__to_${i}`, x: e.x2 - (dx / d) * pull, y: e.y2 - (dy / d) * pull, symbol: "none" },
    ];
  });
  const links = laid.edges.map((e, i) => ({
    source: `__from_${i}`,
    target: `__to_${i}`,
    kind: "edge",
    from: e.edge.from,
    to: e.edge.to,
    mode: e.edge.mode,
    lineStyle: {
      color: t.sub,
      width: 1.5,
      opacity: dimEdge(e) ? 0.08 : 0.75,
      // 跨越多层的连线经过中间层的节点，改为弧线
      curveness: Math.abs(e.x2 - e.x1) > COL * 1.5 ? 0.25 : 0,
      type: (e.edge.mode === "any" ? "dashed" : "solid") as "dashed" | "solid",
    },
  }));

  const nodes = laid.nodes.map(({ node, x, y, isolated }) => {
    const isCurrent = node.jobId === selected;
    const dim = dimNode(node.jobId);
    const color = stateColor(nodeState(node), t);
    return {
      kind: "node",
      name: node.jobId,
      node,
      isolated,
      x,
      y,
      symbolSize: isCurrent ? 18 : 14,
      cursor: "pointer",
      itemStyle: isolated
        ? { color: t.card, borderColor: color, borderWidth: 2, opacity: dim ? 0.3 : 1 }
        : { color, borderColor: isCurrent ? t.text : t.card, borderWidth: isCurrent ? 3 : 2, opacity: dim ? 0.3 : 1 },
      label: {
        show: true,
        position: "bottom",
        distance: 6,
        color: t.text,
        fontSize: 12,
        width: 120,
        overflow: "truncate",
        opacity: dim ? 0.3 : 1,
        formatter: () => nodeTitle(node),
      },
    };
  });
  // 说明文字挂在透明的节点上，不参与交互
  const caption = laid.caption
    ? [
        {
          name: "__caption",
          x: laid.caption.x,
          y: laid.caption.y,
          symbol: "rect",
          symbolSize: 1,
          itemStyle: { color: "transparent", borderWidth: 0 },
          label: { show: true, position: "bottom", distance: 0, color: t.sub, fontSize: 12, formatter: () => "无依赖的任务" },
        },
      ]
    : [];

  const line = (label: string, value: string) =>
    `<div style="margin-top:4px;color:${t.sub}"><span style="display:inline-block;min-width:72px">${label}</span>${value}</div>`;

  return {
    tooltip: {
      trigger: "item",
      className: "chart-tooltip",
      backgroundColor: t.card,
      borderColor: t.line,
      textStyle: { color: t.text },
      formatter: (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        const d = (p as { data?: unknown } | undefined)?.data as ItemData | undefined;
        if (d?.kind === "edge") {
          const from = byId.get(d.from);
          const to = byId.get(d.to);
          return `<div style="font-weight:600">${esc(nodeTitle(from!))} → ${esc(nodeTitle(to!))}</div>${line("触发条件", modeLabel(d.mode))}`;
        }
        if (d?.kind === "node") {
          const n = d.node;
          const state = !n.enabled ? "已停用" : n.missing ? "代码中已删除" : "已启用";
          return (
            `<div style="font-weight:600">${esc(nodeTitle(n))}</div>` +
            line("任务名", esc(n.name)) +
            line("定时表达式", n.cron ? `<span style="font-family:monospace">${esc(n.cron)}</span>` : "仅支持手动执行") +
            line("最近一次执行", n.lastStatus ? esc(runStatusLabel(n.lastStatus)) : "暂无执行记录") +
            line("状态", state)
          );
        }
        return "";
      },
    },
    series: [
      { ...frame, z: 2, data: [...anchors, ...ends], links, edgeSymbol: ["none", "arrow"], edgeSymbolSize: 7 },
      { ...frame, z: 3, data: [...anchors, ...caption, ...nodes] },
    ] as GraphSeriesOption[],
  };
}

export default function Dependencies() {
  const navigate = useNavigate();
  const [params, patch] = useQueryState();
  const picked = params.get("app") ?? "";
  const { can } = useCan();
  const [selected, setSelected] = useState<string | null>(null);

  const apps = useFetch(() => appsApi.list(), [], {});
  const list = apps.data ?? NO_APPS;
  // 未选择应用时不展示依赖图；所选应用已不存在时按未选择处理
  const app = useMemo(() => (list.some((a) => a.app === picked) ? picked : ""), [list, picked]);
  // 切换应用后关闭已打开的任务说明
  useEffect(() => setSelected(null), [app]);

  const graph = useFetch(() => (app ? jobsApi.dependencies(app) : Promise.resolve(null)), [app]);
  const laid = useMemo(() => (graph.data ? layoutGraph(graph.data) : null), [graph.data]);
  const byId = useMemo(() => new Map((laid?.nodes ?? []).map((n) => [n.node.jobId, n.node])), [laid]);

  // 绘图区宽度随窗口变化，缩放比例据此计算。依赖图在选择应用后才渲染，绘图区此时才存在，因此应用变化时重新测量
  const bodyRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const el = bodyRef.current;
    if (!el) return;
    const update = () => setWidth(el.clientWidth);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, [app]);

  const rectW = Math.max(200, width - 2 * PAD_X);
  // 图高大于宽时增加绘图区高度，避免缩放比例过小；最小 600，最大 960
  const boxW = laid ? Math.max(1, laid.box.maxX - laid.box.minX) : 1;
  const boxH = laid ? laid.box.maxY - laid.box.minY : 0;
  const chartH = Math.round(Math.min(MAX_CHART_HEIGHT, Math.max(CHART_HEIGHT, boxH * Math.min(1, rectW / boxW) + 2 * PAD_Y)));
  const rectH = chartH - 2 * PAD_Y;
  const build = useCallback(
    (t: ChartTheme) => (laid ? buildOption(t, laid, selected, rectW, rectH) : EMPTY_OPTION),
    [laid, selected, rectW, rectH],
  );
  const onChartClick = useCallback((data: unknown) => {
    const d = data as { kind?: string; name?: string } | undefined;
    if (d?.kind === "node" && d.name) setSelected(d.name);
  }, []);

  const node = selected ? (byId.get(selected) ?? null) : null;
  const upstream = useMemo(() => laid?.edges.filter((e) => e.edge.to === selected) ?? [], [laid, selected]);
  const downstream = useMemo(() => laid?.edges.filter((e) => e.edge.from === selected) ?? [], [laid, selected]);

  const refresh = () => {
    apps.refresh();
    graph.refresh();
  };

  const relatedList = (edges: LaidEdge[]) =>
    edges.length ? (
      <ul className="deps-rel">
        {edges.map((e) => {
          const other = e.edge.from === selected ? byId.get(e.edge.to) : byId.get(e.edge.from);
          return (
            <li key={`${e.edge.from}-${e.edge.to}`}>
              <a onClick={() => setSelected(other?.jobId ?? null)}>{other ? nodeTitle(other) : e.edge.from === selected ? e.edge.to : e.edge.from}</a>
              {other && !other.enabled && <span className="faint"> · 已停用</span>}
              {other?.missing && <span className="faint"> · 代码中已删除</span>}
            </li>
          );
        })}
      </ul>
    ) : (
      <span className="faint">无</span>
    );

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1 className="page-title">依赖关系</h1>
          <p className="page-sub">任务之间的上游与下游关系，连线由上游指向下游</p>
        </div>
        <div className="page-actions">
          <Select
            value={app || undefined}
            onChange={(v) => {
              setSelected(null);
              patch({ app: v ?? null });
            }}
            options={list.map((a) => ({ value: a.app, label: a.app }))}
            showSearch
            allowClear
            optionFilterProp="label"
            placeholder="选择应用"
            aria-label="应用"
            style={{ width: 220 }}
          />
          <Button icon={<ReloadOutlined />} onClick={refresh}>
            刷新
          </Button>
        </div>
      </div>

      {apps.error && !apps.loading && (
        <section className="panel">
          <div className="panel-body state-box">
            <h3>应用列表加载失败</h3>
            <p>{errorMessage(apps.error, "加载失败")}</p>
            <div className="state-actions">
              <Button onClick={() => apps.refresh()}>重试</Button>
            </div>
          </div>
        </section>
      )}

      {!apps.loading && list.length === 0 && !apps.error && (
        <section className="panel">
          <div className="panel-body state-box">
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无应用" />
          </div>
        </section>
      )}

      {list.length > 0 && !app && (
        <section className="panel">
          <div className="panel-body state-box">
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="选择应用后显示任务之间的依赖关系" />
          </div>
        </section>
      )}

      {app && (
        <section className="panel">
          <div className="panel-head">
            <h3 className="panel-title">
              依赖图
              {laid && (
                <span className="panel-sub">
                  共 {laid.nodes.length} 个任务 · {laid.edges.length} 条依赖
                </span>
              )}
            </h3>
            <div className="panel-extra">
              <div className="deps-legend" aria-label="图例">
                <span className="deps-legend-item">
                  <i className="deps-dot is-ok" />
                  成功
                </span>
                <span className="deps-legend-item">
                  <i className="deps-dot is-err" />
                  失败
                </span>
                <span className="deps-legend-item">
                  <i className="deps-dot is-off" />
                  停用
                </span>
                <span className="deps-legend-item">
                  <i className="deps-dot is-other" />
                  其他状态
                </span>
              </div>
            </div>
          </div>
          <div className="panel-body">
            <div ref={bodyRef} className="deps-chart">
              {graph.loading ? (
                <div className="state-box">
                  <Spin />
                </div>
              ) : graph.error && !laid ? (
                <div className="state-box">
                  <h3>依赖关系加载失败</h3>
                  <p>{errorMessage(graph.error, "加载失败")}</p>
                  <div className="state-actions">
                    <Button onClick={() => graph.refresh()}>重试</Button>
                  </div>
                </div>
              ) : !laid || laid.nodes.length === 0 ? (
                <div className="state-box">
                  <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="该应用暂无任务" />
                </div>
              ) : (
                <Suspense fallback={<div className="state-box"><Spin /></div>}>
                  <Chart build={build} height={chartH} onClick={onChartClick} />
                </Suspense>
              )}
            </div>
          </div>
        </section>
      )}

      <Drawer
        title={node ? nodeTitle(node) : ""}
        open={!!node}
        onClose={() => setSelected(null)}
        width={420}
        destroyOnHidden
        extra={
          node && (
            <span className="chip-row">
              {!node.enabled && <Chip>已停用</Chip>}
              {node.missing && <Chip tone="warn">代码中已删除</Chip>}
            </span>
          )
        }
        footer={
          node && (
            <div className="drawer-foot">
              <Button onClick={() => setSelected(null)}>关闭</Button>
              {can(P.jobsUpdate) && (
                <Button
                  type="primary"
                  onClick={() => {
                    setSelected(null);
                    navigate(`/jobs?app=${encodeURIComponent(app)}&keyword=${encodeURIComponent(node.name)}`);
                  }}
                >
                  修改
                </Button>
              )}
            </div>
          )
        }
      >
        {node && (
          <dl className="facts deps-facts">
            <dt>任务名</dt>
            <dd className="mono">{node.name}</dd>
            <dt>标题</dt>
            <dd>{node.title || "—"}</dd>
            <dt>应用</dt>
            <dd>{app}</dd>
            <dt>定时表达式</dt>
            <dd>{node.cron ? <span className="mono">{node.cron}</span> : <span className="faint">仅支持手动执行</span>}</dd>
            <dt>最近一次执行</dt>
            <dd className="deps-run">
              <RunStatusTag status={node.lastStatus} />
              {node.lastRunId && <Link to={`/runs/${node.lastRunId}`}>执行详情</Link>}
            </dd>
            <dt>触发条件</dt>
            <dd>{upstream.length ? modeLabel(upstream[0].edge.mode) : "—"}</dd>
            <Fragment>
              <dt className="deps-wide">上游任务</dt>
              <dd className="deps-wide">{relatedList(upstream)}</dd>
            </Fragment>
            <Fragment>
              <dt className="deps-wide">下游任务</dt>
              <dd className="deps-wide">{relatedList(downstream)}</dd>
            </Fragment>
          </dl>
        )}
      </Drawer>
    </div>
  );
}

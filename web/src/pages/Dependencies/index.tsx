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
import type { DependencyEdge } from "@/types";
import { DEP_MODES, type AppView, type DepMode, type DependencyNode } from "@/types";
import { expandRoute, layoutGraph, nodeState, nodeTitle, routeBox, routeEdges, unionBox, type Box, type LaidEdge, type LaidGraph, type NodeState, type RoutedEdge } from "./layout";
import "./dependencies.scss";

const Chart = lazy(() => import("@/components/Chart"));

// 依赖关系页面：选择应用后以图形展示任务之间的上游与下游关系，点击节点查看详情

const NO_APPS: AppView[] = [];
const CHART_HEIGHT = 600;
const MAX_CHART_HEIGHT = 960;
// 图表四周留出的空白，与图表配置中的 left、right、top、bottom 一致
const PAD_X = 24;
const PAD_Y = 40;
/** 连线末端与节点中心的距离（像素）：echarts 还会让箭头再退回半个定位点的大小（5 像素），所以箭头离节点比这个数更远 */
const ARROW_GAP = 14;
/** 连线拐角处圆弧的半径（像素） */
const CORNER = 10;
/** 图表最小的缩放比例（像素 / 布局单位）；列间距是 170，任务名最宽 104：比例再小，相邻两列的名字之间就没有连线走的通道了 */
const MIN_SCALE = 0.64;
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
  /** 代码中声明、尚未生效的依赖 */
  pending?: "missing" | "cycle";
}
type ItemData = NodeItem | EdgeItem;

/** 未生效的声明在提示中的说明 */
const PENDING_TEXT = {
  missing: "代码中声明的上游尚未注册，注册后自动生效",
  cycle: "代码中声明的上游会形成循环依赖，不生效",
} as const;
/** 循环依赖的弧的弯曲程度 */
const CYCLE_CURVE = 0.3;
/** 弧离两点连线最远不超过这么多布局单位：留在图形四周的空白内，不改变包围盒 */
const CYCLE_BULGE = 32;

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

/** 包围盒缩放到绘图区的比例（像素 / 布局单位）：图表把包围盒等比缩放并居中到绘图区 */
const fitScale = (box: Box, rectW: number, rectH: number) =>
  Math.max(0.05, Math.min(rectW / (box.maxX - box.minX), rectH / (box.maxY - box.minY)));

/** 算出每条连线的走向：绕行的连线可能超出原来的包围盒，包围盒变了缩放比例也跟着变，
 *  所以先按原来的包围盒算一遍，超出时按新的比例再算一遍 */
function route(laid: LaidGraph, rectW: number, rectH: number): { routes: RoutedEdge[]; box: Box; scale: number } {
  let scale = fitScale(laid.box, rectW, rectH);
  let routes = routeEdges(laid, scale);
  let box = unionBox(laid.box, routeBox(routes, scale));
  if (box.minX !== laid.box.minX || box.minY !== laid.box.minY || box.maxX !== laid.box.maxX || box.maxY !== laid.box.maxY) {
    scale = fitScale(box, rectW, rectH);
    routes = routeEdges(laid, scale);
    box = unionBox(box, routeBox(routes, scale));
  }
  return { routes, box, scale };
}

function buildOption(t: ChartTheme, laid: LaidGraph, selected: string | null, rectW: number, rectH: number): ChartOption {
  const byId = new Map(laid.nodes.map((n) => [n.node.jobId, n.node]));

  // 选中节点后，与其没有直接依赖关系的节点和连线淡化；未生效的声明也算有关系
  const related = new Set<string>();
  if (selected) {
    related.add(selected);
    for (const e of [...laid.edges, ...laid.cycles]) {
      if (e.edge.from === selected) related.add(e.edge.to);
      if (e.edge.to === selected) related.add(e.edge.from);
    }
  }
  const dimNode = (id: string) => !!selected && !related.has(id);
  const dimEdge = (e: Pick<DependencyEdge, "from" | "to">) => !!selected && e.from !== selected && e.to !== selected;

  const { routes, box, scale } = route(laid, rectW, rectH);
  // 两个系列放置相同的两个定位点，使包围盒一致、坐标换算一致；定位点不绘制图形
  const anchors = [
    { name: "__anchor_a", x: box.minX, y: box.minY, symbol: "none" },
    { name: "__anchor_b", x: box.maxX, y: box.maxY, symbol: "none" },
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

  // 每条连线拆成几段画：从上游节点中心出发，箭头停在下游节点边上；中间各段两头都不带箭头
  // 代码中声明的上游尚未注册时连线为虚线
  const stops: { name: string; x: number; y: number; symbol: "none" }[] = [];
  const links: Record<string, unknown>[] = [];
  routes.forEach((r, i) => {
    const lineStyle = {
      color: r.edge.pending ? t.warn : t.sub,
      width: 1.5,
      opacity: dimEdge(r.edge) ? 0.08 : 0.75,
      type: r.edge.pending || r.edge.mode === "any" ? "dashed" : "solid",
      cap: "round" as const,
    };
    const segs = expandRoute(r.pts, CORNER, ARROW_GAP);
    segs.forEach((sg, k) => {
      const from = `__e_${i}_${k}`;
      const to = `__e_${i}_${k + 1}`;
      if (k === 0) stops.push({ name: from, x: sg.a.x / scale, y: sg.a.y / scale, symbol: "none" });
      stops.push({ name: to, x: sg.b.x / scale, y: sg.b.y / scale, symbol: "none" });
      links.push({
        source: from,
        target: to,
        kind: "edge",
        from: r.edge.from,
        to: r.edge.to,
        mode: r.edge.mode,
        pending: r.edge.pending,
        lineStyle: { ...lineStyle, curveness: sg.curveness },
        ...(k < segs.length - 1 ? { symbol: ["none", "none"] } : {}),
      });
    });
  });

  // 形成循环依赖的声明：两端都是真实任务，上游不一定在下游的左边，不参与连线走向，画成两点之间的虚线弧并在线旁标注。
  // 弧向上凸出；两个任务互相声明时两条弧的弯曲程度不同，不叠在一起。
  const marks: Record<string, unknown>[] = [];
  const pairs = new Map<string, number>();
  laid.cycles.forEach((c, i) => {
    const a = { x: c.x1 * scale, y: c.y1 * scale };
    const b = { x: c.x2 * scale, y: c.y2 * scale };
    const len = Math.hypot(b.x - a.x, b.y - a.y) || 1;
    // 箭头停在下游节点边上
    const end = { x: b.x - ((b.x - a.x) / len) * ARROW_GAP, y: b.y - ((b.y - a.y) / len) * ARROW_GAP };
    const key = [c.edge.from, c.edge.to].sort().join(":");
    const order = pairs.get(key) ?? 0;
    pairs.set(key, order + 1);
    // 图表里曲线的控制点 = 中点 + curveness × (Δy, −Δx)：向右的弧 curveness 为正时向上凸出，向左的弧要取负
    const curve = Math.min(CYCLE_CURVE + order * 0.2, (2 * CYCLE_BULGE * scale) / len) * (Math.sign(end.x - a.x) || 1);
    const from = `__c_${i}`;
    const to = `__c_${i}_1`;
    const dimmed = dimEdge(c.edge);
    stops.push({ name: from, x: a.x / scale, y: a.y / scale, symbol: "none" }, { name: to, x: end.x / scale, y: end.y / scale, symbol: "none" });
    links.push({
      source: from,
      target: to,
      kind: "edge",
      from: c.edge.from,
      to: c.edge.to,
      mode: c.edge.mode,
      pending: "cycle",
      lineStyle: { color: t.warn, width: 1.5, type: "dashed", opacity: dimmed ? 0.08 : 0.9, curveness: curve },
    });
    // 弧的中点：中点 + curveness / 2 × (Δy, −Δx)；标注挂在透明的节点上，不参与交互
    marks.push({
      name: `__c_${i}_label`,
      x: ((a.x + end.x) / 2 - ((a.y - end.y) * curve) / 2) / scale,
      y: ((a.y + end.y) / 2 - ((end.x - a.x) * curve) / 2) / scale,
      symbol: "rect",
      symbolSize: 1,
      silent: true,
      itemStyle: { color: "transparent", borderWidth: 0 },
      label: { show: true, position: "top", distance: 3, color: t.warn, fontSize: 11, opacity: dimmed ? 0.08 : 1, formatter: () => "循环依赖" },
    });
  });

  const nodes = laid.nodes.map(({ node, x, y, isolated }) => {
    const isCurrent = node.jobId === selected;
    const dim = dimNode(node.jobId);
    const color = stateColor(nodeState(node), t);
    const label = {
      show: true,
      position: "bottom" as const,
      distance: 6,
      color: t.text,
      fontSize: 12,
      // 最宽 104 像素：两列之间留得出连线走的通道
      width: 104,
      overflow: "truncate" as const,
      opacity: dim ? 0.3 : 1,
    };
    // 未注册的上游：灰色的占位节点，虚线边框，任务名后带「未注册」标记，不可点击
    if (node.unregistered) {
      return {
        kind: "node",
        name: node.jobId,
        node,
        unregistered: true,
        isolated,
        x,
        y,
        symbolSize: 14,
        cursor: "default",
        itemStyle: { color: t.neutral, borderColor: t.sub, borderWidth: 2, borderType: "dashed", opacity: dim ? 0.3 : 1 },
        label: { ...label, formatter: () => `${node.name} {u|未注册}`, rich: { u: { color: t.warn } } },
      };
    }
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
      label: { ...label, formatter: () => nodeTitle(node) },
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
  const warn = (text: string) => `<div style="margin-top:4px;color:${t.warn}">${text}</div>`;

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
          const title = `<div style="font-weight:600">${esc(nodeTitle(from!))} → ${esc(nodeTitle(to!))}</div>`;
          if (d.pending) return title + warn(PENDING_TEXT[d.pending]);
          return title + line("触发条件：", modeLabel(d.mode));
        }
        if (d?.kind === "node") {
          const n = d.node;
          if (n.unregistered) {
            return `<div style="font-weight:600">${esc(n.name)}</div>${line("状态：", "未注册")}${warn(PENDING_TEXT.missing)}`;
          }
          const state = !n.enabled ? "已停用" : n.missing ? "代码中已删除" : "已启用";
          return (
            `<div style="font-weight:600">${esc(nodeTitle(n))}</div>` +
            line("任务名：", esc(n.name)) +
            line("定时表达式：", n.cron ? `<span style="font-family:monospace">${esc(n.cron)}</span>` : "仅支持手动执行") +
            line("最近一次执行：", n.lastStatus ? esc(runStatusLabel(n.lastStatus)) : "暂无执行记录") +
            line("状态：", state)
          );
        }
        return "";
      },
    },
    series: [
      { ...frame, z: 2, data: [...anchors, ...stops], links, edgeSymbol: ["none", "arrow"], edgeSymbolSize: 7 },
      { ...frame, z: 3, data: [...anchors, ...caption, ...marks, ...nodes] },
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
  // 切换应用后新数据还没回来时不算图：上一次的图不能留在页面上
  const laid = useMemo(() => (graph.data && !graph.stale ? layoutGraph(graph.data) : null), [graph.data, graph.stale]);
  const byId = useMemo(() => new Map((laid?.nodes ?? []).map((n) => [n.node.jobId, n.node])), [laid]);

  // 绘图区宽度随窗口变化，缩放比例据此计算；依赖图在选择应用后才渲染，绘图区此时才存在，因此应用变化时重新测量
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

  const boxW = laid ? Math.max(1, laid.box.maxX - laid.box.minX) : 1;
  const boxH = laid ? laid.box.maxY - laid.box.minY : 0;
  // 缩放比例随绘图区宽度变化，但不小于 MIN_SCALE：再小的话相邻两列的任务名会叠在一起，列间也留不出连线走的通道。
  // 这时图表比绘图区宽，横向滚动查看。
  // 图很高时按宽度算出的比例放不进最大图高，再按高度缩小，缩到 MIN_SCALE 为止：
  // 否则图高被最大图高截住，图表自己再把整张图缩小去适配，节点和文字都被压扁。
  const maxBodyH = MAX_CHART_HEIGHT - 2 * PAD_Y;
  const scale = laid
    ? Math.max(MIN_SCALE, Math.min(1, Math.max(200, width - 2 * PAD_X) / boxW, boxH > 0 ? maxBodyH / boxH : 1))
    : 1;
  // 图高大于宽时增加绘图区高度，避免缩放比例过小：最小 600，通常不超过 960；
  // 图特别高、比例已经缩到 MIN_SCALE 时，高度跟着图走，由页面滚动查看
  const chartW = Math.ceil(boxW * scale) + 2 * PAD_X;
  const chartH = Math.round(Math.max(CHART_HEIGHT, boxH * scale + 2 * PAD_Y));
  const rectW = chartW - 2 * PAD_X;
  const rectH = chartH - 2 * PAD_Y;
  const build = useCallback(
    (t: ChartTheme) => (laid ? buildOption(t, laid, selected, rectW, rectH) : EMPTY_OPTION),
    [laid, selected, rectW, rectH],
  );
  const onChartClick = useCallback((data: unknown) => {
    const d = data as { kind?: string; name?: string; unregistered?: boolean } | undefined;
    // 未注册的占位节点没有任务可跳转
    if (d?.kind === "node" && d.name && !d.unregistered) setSelected(d.name);
  }, []);

  const node = selected ? (byId.get(selected) ?? null) : null;
  // 生效的依赖和未生效的声明（上游未注册、会成环）都列出，和图上一致
  const related = useMemo(() => (laid ? [...laid.edges, ...laid.cycles] : []), [laid]);
  const upstream = useMemo(() => related.filter((e) => e.edge.to === selected), [related, selected]);
  const downstream = useMemo(() => related.filter((e) => e.edge.from === selected), [related, selected]);
  // 未注册的上游尚未生效，触发条件只看生效的依赖
  const activeUp = upstream.filter((e) => !e.edge.pending);
  // 占位节点不算任务；未生效的声明（上游未注册、循环依赖）不算依赖
  const jobCount = laid?.nodes.filter((n) => !n.node.unregistered).length ?? 0;
  const depCount = laid?.edges.filter((e) => !e.edge.pending).length ?? 0;
  const pendingCount = (laid?.edges.length ?? 0) - depCount + (laid?.cycles.length ?? 0);

  const refresh = () => {
    apps.refresh();
    graph.refresh();
  };

  const relatedList = (edges: LaidEdge[]) =>
    edges.length ? (
      <ul className="deps-rel">
        {edges.map((e) => {
          const other = e.edge.from === selected ? byId.get(e.edge.to) : byId.get(e.edge.from);
          // 未注册的上游是占位节点，不能点开
          if (other?.unregistered) {
            return (
              <li key={`${e.edge.from}-${e.edge.to}`}>
                {other.name}
                <span className="faint"> · 未注册</span>
              </li>
            );
          }
          return (
            <li key={`${e.edge.from}-${e.edge.to}`}>
              <a onClick={() => setSelected(other?.jobId ?? null)}>{other ? nodeTitle(other) : e.edge.from === selected ? e.edge.to : e.edge.from}</a>
              {e.edge.pending === "cycle" && <span className="faint"> · 循环依赖，不生效</span>}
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
                  共 {jobCount} 个任务 · {depCount} 条依赖
                  {pendingCount > 0 && ` · ${pendingCount} 个未生效的声明`}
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
                <span className="deps-legend-item">
                  <i className="deps-line is-pending" />
                  未生效的声明
                </span>
              </div>
            </div>
          </div>
          <div className="panel-body">
            <div ref={bodyRef} className="deps-chart">
              {graph.loading || graph.stale ? (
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
                  <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="该应用暂无任务依赖" />
                </div>
              ) : (
                <Suspense fallback={<div className="state-box"><Spin /></div>}>
                  <div className="deps-chart-inner" style={{ width: chartW }}>
                    <Chart build={build} height={chartH} onClick={onChartClick} />
                  </div>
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
            <dd>{activeUp.length ? modeLabel(activeUp[0].edge.mode) : "—"}</dd>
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

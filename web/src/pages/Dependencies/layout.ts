import type { DependencyEdge, DependencyGraph, DependencyNode } from "@/types";

// 依赖图的分层布局：上游在左、下游在右，互相连通的任务为一组；几组左右并排，同一根竖条里的几组上下排列。
// 坐标为布局坐标，图表绘制时整体等比缩放到绘图区。

/** 相邻两层之间的水平间距 */
export const COL = 170;
/** 同一层内相邻两个任务之间的垂直间距 */
const ROW = 64;
/** 无依赖任务之间的水平间距 */
const ICOL = 140;
/** 依赖区域与无依赖任务区域之间的垂直间距 */
const BAND_GAP = 80;
/** 竖条之间的水平间距 */
const STRIP_GAP = 160;
/** 任务文字的最大宽度，布局时在左右各留出同样的空间 */
const LABEL = 120;
/** 布局区域的最小宽度和高度，任务很少时避免节点之间相距过远 */
const MIN_WIDTH = 900;
const MIN_HEIGHT = 400;
/** 图形四周预留的空白 */
const PAD = 40;
/** 挑选竖条数时参照的绘图区尺寸 */
const VIEW_W = 1000;
const VIEW_H = 520;

export type NodeState = "success" | "failed" | "disabled" | "other";

export interface LaidNode {
  node: DependencyNode;
  x: number;
  y: number;
  /** 没有上游也没有下游的任务 */
  isolated: boolean;
}

export interface LaidEdge {
  edge: DependencyEdge;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
}

export interface LaidGraph {
  nodes: LaidNode[];
  /** 生效的依赖，以及上游未注册的声明（自占位节点指出）；都按有向无环图布局 */
  edges: LaidEdge[];
  /** 形成循环依赖的声明：两端都是真实任务，不参与分层和连线走向，由调用方单独画成弧 */
  cycles: LaidEdge[];
  /** 无依赖任务区域的说明文字位置；没有此类任务时为 null */
  caption: { x: number; y: number } | null;
  /** 整个布局的包围盒，含预留空白；图表以此为准缩放 */
  box: { minX: number; minY: number; maxX: number; maxY: number };
}

/** 任务节点对应的着色类别，停用优先于执行结果 */
export function nodeState(node: DependencyNode): NodeState {
  if (!node.enabled) return "disabled";
  // 已终止的执行同样没有成功，下游不会触发：按失败着色
  if (node.lastStatus === "failed" || node.lastStatus === "lost" || node.lastStatus === "killed") return "failed";
  if (node.lastStatus === "success") return "success";
  return "other";
}

/** 节点上显示的文字：有标题时用标题，否则用任务名 */
export function nodeTitle(node: Pick<DependencyNode, "name" | "title">): string {
  return node.title || node.name;
}

const byTitle = (a: DependencyNode, b: DependencyNode) => nodeTitle(a).localeCompare(nodeTitle(b));

/** 一组互相连通的任务：层号 → 这一层里的任务（自上而下的次序） */
interface Group {
  columns: Map<number, DependencyNode[]>;
  /** 最宽的一层有几个任务 */
  rows: number;
  width: number;
  height: number;
  title: string;
}

export function layoutGraph(graph: DependencyGraph): LaidGraph {
  const nodes = [...graph.nodes].sort(byTitle);
  const known = new Set(nodes.map((n) => n.jobId));
  // 占位节点（未注册的上游）和 missing 的边按普通节点、普通边参与分层；
  // 形成循环依赖的声明按有向无环图算不了（分层会算错），这里一律排除，最后单独返回
  const active = graph.edges.filter((e) => e.pending !== "cycle");
  const upstream = new Map<string, string[]>();
  const downstream = new Map<string, string[]>();
  // 并查集：互相有依赖关系的任务归为一组
  const parent = new Map<string, string>();
  nodes.forEach((n) => {
    upstream.set(n.jobId, []);
    downstream.set(n.jobId, []);
    parent.set(n.jobId, n.jobId);
  });
  const find = (id: string): string => {
    let root = id;
    while (parent.get(root) !== root) root = parent.get(root)!;
    parent.set(id, root);
    return root;
  };
  for (const e of active) {
    if (!known.has(e.from) || !known.has(e.to) || e.from === e.to) continue;
    downstream.get(e.from)!.push(e.to);
    upstream.get(e.to)!.push(e.from);
    const a = find(e.from);
    const b = find(e.to);
    if (a !== b) parent.set(a, b);
  }

  // 层号取最长上游路径的长度，按入度依次推进
  const level = new Map<string, number>(nodes.map((n) => [n.jobId, 0]));
  const indegree = new Map<string, number>(nodes.map((n) => [n.jobId, upstream.get(n.jobId)!.length]));
  const queue = nodes.filter((n) => indegree.get(n.jobId) === 0).map((n) => n.jobId);
  while (queue.length) {
    const id = queue.shift()!;
    for (const next of downstream.get(id)!) {
      level.set(next, Math.max(level.get(next)!, level.get(id)! + 1));
      indegree.set(next, indegree.get(next)! - 1);
      if (indegree.get(next) === 0) queue.push(next);
    }
  }

  const linked = nodes.filter((n) => upstream.get(n.jobId)!.length + downstream.get(n.jobId)!.length > 0);
  const linkedIds = new Set(linked.map((n) => n.jobId));
  const isolated = nodes.filter((n) => !linkedIds.has(n.jobId));

  // 组内每一层的任务先按名称排序，再按上游任务在上一层中的次序排序，减少连线交叉
  const byGroup = new Map<string, DependencyNode[]>();
  for (const n of linked) {
    const root = find(n.jobId);
    const members = byGroup.get(root);
    if (members) members.push(n);
    else byGroup.set(root, [n]);
  }
  const groups: Group[] = [];
  for (const members of byGroup.values()) {
    const columns = new Map<number, DependencyNode[]>();
    let maxLevel = 0;
    for (const n of members) {
      const l = level.get(n.jobId)!;
      maxLevel = Math.max(maxLevel, l);
      const col = columns.get(l);
      if (col) col.push(n);
      else columns.set(l, [n]);
    }
    // 按层号从小到大处理，处理当前层时上一层已排好序
    for (const l of [...columns.keys()].sort((a, b) => a - b)) {
      const col = columns.get(l)!;
      col.sort(byTitle);
      const prev = columns.get(l - 1);
      if (!prev) continue;
      const order = new Map(prev.map((n, i) => [n.jobId, i]));
      const bary = (n: DependencyNode) => {
        const ups = upstream.get(n.jobId)!.filter((u) => order.has(u));
        if (ups.length === 0) return prev.length;
        return ups.reduce((sum, u) => sum + order.get(u)!, 0) / ups.length;
      };
      col.sort((a, b) => bary(a) - bary(b));
    }
    const rows = Math.max(...[...columns.values()].map((c) => c.length));
    groups.push({ columns, rows, width: maxLevel * COL, height: rows * ROW, title: nodeTitle([...members].sort(byTitle)[0]) });
  }

  // 分组按高度从大到小依次放入当前最矮的竖条。全部纵向堆叠时布局高而窄，缩放后节点过小，
  // 因此竖条数从 1 到组数逐个尝试，取图在参照绘图区内缩放比例最大的方案。
  const ordered = [...groups].sort((a, b) => b.height - a.height || a.title.localeCompare(b.title));
  interface Packing {
    strip: number[];
    widths: number[];
    heights: number[];
    width: number;
    height: number;
    scale: number;
  }
  const none: Packing = { strip: [], widths: [0], heights: [0], width: 0, height: 0, scale: 1 };
  let best: Packing | null = null;
  for (let k = 1; k <= ordered.length; k++) {
    const heights = new Array<number>(k).fill(0);
    const widths = new Array<number>(k).fill(0);
    const strip: number[] = [];
    ordered.forEach((g, i) => {
      let to = 0;
      for (let s = 1; s < k; s++) if ((heights[s] ?? 0) < (heights[to] ?? 0)) to = s;
      strip[i] = to;
      heights[to] = (heights[to] ?? 0) + g.height + ((heights[to] ?? 0) > 0 ? ROW : 0);
      widths[to] = Math.max(widths[to] ?? 0, g.width);
    });
    const width = widths.reduce((sum, w) => sum + w, 0) + STRIP_GAP * (k - 1);
    const height = Math.max(...heights);
    const scale = Math.min(VIEW_W / width, VIEW_H / height);
    if (!best || scale > best.scale * 1.001) best = { strip, widths, heights, width, height, scale };
  }
  const packed = best ?? none;
  // 每根竖条的左边界：前面几根的宽度加上间距
  const lefts: number[] = [];
  packed.widths.forEach((_w, s) => {
    lefts.push(s ? lefts[s - 1] + packed.widths[s - 1] + STRIP_GAP : 0);
  });
  const packedWidth = packed.width;
  const packedHeight = packed.height;
  const center = packedWidth / 2;

  const pos = new Map<string, { x: number; y: number }>();
  // 竖条内容整体垂直居中；组内自上而下排列，层号决定横坐标
  const filled = new Array<number>(packed.widths.length).fill(0);
  ordered.forEach((g, i) => {
    const s = packed.strip[i] ?? 0;
    const centerY = (packedHeight - (packed.heights[s] ?? 0)) / 2 + (filled[s] ?? 0) + (g.rows * ROW) / 2 - packedHeight / 2;
    filled[s] = (filled[s] ?? 0) + g.height + ROW;
    for (const [l, col] of g.columns) {
      col.forEach((n, idx) => pos.set(n.jobId, { x: (lefts[s] ?? 0) + l * COL, y: centerY + (idx - (col.length - 1) / 2) * ROW }));
    }
  });

  // 没有依赖的任务排在下方，按行居中
  const bandTop = linked.length ? packedHeight / 2 + BAND_GAP : 0;
  const perRow = Math.max(1, Math.ceil(Math.sqrt(isolated.length * 1.6)));
  const rowCounts: number[] = [];
  isolated.forEach((n, i) => {
    const row = Math.floor(i / perRow);
    const index = i % perRow;
    const count = Math.min(perRow, isolated.length - row * perRow);
    rowCounts[row] = count;
    pos.set(n.jobId, { x: center + (index - (count - 1) / 2) * ICOL, y: bandTop + row * ROW });
  });
  const bottom = isolated.length ? bandTop + (rowCounts.length - 1) * ROW : packedHeight / 2;
  const halfWidth = Math.max(packedWidth, LABEL) / 2;

  // 四周留出空白；任务很少时扩展到最小尺寸
  let box = { minX: center - halfWidth - PAD, maxX: center + halfWidth + PAD, minY: (linked.length ? -packedHeight / 2 : -ROW / 2) - PAD, maxY: bottom + ROW / 2 + PAD };
  if (box.maxX - box.minX < MIN_WIDTH) {
    box = { ...box, minX: center - MIN_WIDTH / 2, maxX: center + MIN_WIDTH / 2 };
  }
  if (box.maxY - box.minY < MIN_HEIGHT) {
    const cy = (box.minY + box.maxY) / 2;
    box = { ...box, minY: cy - MIN_HEIGHT / 2, maxY: cy + MIN_HEIGHT / 2 };
  }

  const placed = (e: DependencyEdge): LaidEdge => {
    const a = pos.get(e.from)!;
    const b = pos.get(e.to)!;
    return { edge: e, x1: a.x, y1: a.y, x2: b.x, y2: b.y };
  };
  const valid = (e: DependencyEdge) => known.has(e.from) && known.has(e.to) && e.from !== e.to;
  const edges = active.filter(valid).map(placed);
  const cycles = graph.edges.filter((e) => e.pending === "cycle" && valid(e)).map(placed);

  return {
    nodes: nodes.map((n) => ({ node: n, ...pos.get(n.jobId)!, isolated: !linkedIds.has(n.jobId) })),
    edges,
    cycles,
    caption: isolated.length ? { x: center, y: bandTop - 30 } : null,
    box,
  };
}

// ---- 连线的走向 ----
// 节点、文字的大小是固定的像素，不随图缩放，所以连线先按像素算走向：调用方给出缩放比例，返回的坐标是像素。
// 直线不压字、不穿节点时直接连；否则拐一个弯，从两列之间的空当里走；
// 隔了一列以上的连线从中间这几列的任务上方或下方绕过去。

export interface Point {
  x: number;
  y: number;
}

export interface Box {
  minX: number;
  minY: number;
  maxX: number;
  maxY: number;
}

/** 一条连线在图上的路径（像素）：从上游节点的中心到下游节点的中心，依次经过各拐点 */
export interface RoutedEdge {
  edge: DependencyEdge;
  pts: Point[];
}

/** 路径中的一段：直线，或者一段二次曲线 */
export interface RouteSegment {
  a: Point;
  b: Point;
  curveness: number;
}

/** 节点半径（像素） */
const NODE_R = 7;
/** 文字的上沿、下沿到节点中心的距离：半径 7、间距 6、字高 12 */
const LABEL_TOP = 11.5;
const LABEL_BOTTOM = 25;
/** 连线与文字、节点之间留的空隙 */
const CLEARANCE = 5;
/** 同一条通道里相邻两条连线的间距 */
const LANE = 6;
/** 文字的最大宽度 */
const LABEL_MAX = 104;
/** 通道里各条连线的排列次序：先居中，再向两侧错开 */
const LANE_ORDER = [0, 1, -1, 2, -2];

/** 节点文字的宽度（像素）：汉字按 12、其它字符按 6.6 估算，不超过最大宽度；未注册的占位节点在任务名后带「未注册」标记 */
export function labelWidth(node: Pick<DependencyNode, "name" | "title" | "unregistered">): number {
  let w = 0;
  const text = node.unregistered ? `${node.name} 未注册` : nodeTitle(node);
  for (const ch of text) w += (ch.codePointAt(0) ?? 0) >= 0x2e80 ? 12 : 6.6;
  return Math.min(LABEL_MAX, w);
}

/** 把几个方框并成一个 */
export function unionBox(...boxes: Box[]): Box {
  return {
    minX: Math.min(...boxes.map((b) => b.minX)),
    minY: Math.min(...boxes.map((b) => b.minY)),
    maxX: Math.max(...boxes.map((b) => b.maxX)),
    maxY: Math.max(...boxes.map((b) => b.maxY)),
  };
}

/** 全部连线经过的范围（布局坐标） */
export function routeBox(routes: RoutedEdge[], scale: number): Box {
  let box: Box = { minX: Infinity, minY: Infinity, maxX: -Infinity, maxY: -Infinity };
  for (const r of routes) {
    for (const p of r.pts) {
      box = unionBox(box, { minX: p.x / scale, minY: p.y / scale, maxX: p.x / scale, maxY: p.y / scale });
    }
  }
  return box;
}

/** 线段（像素）是否穿过一批方框：沿着线每 3 像素取一点 */
function hitsBox(a: Point, b: Point, boxes: Box[], pad: number): boolean {
  const steps = Math.max(1, Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / 3));
  for (let i = 0; i <= steps; i++) {
    const t = i / steps;
    const x = a.x + (b.x - a.x) * t;
    const y = a.y + (b.y - a.y) * t;
    for (const box of boxes) {
      if (x >= box.minX - pad && x <= box.maxX + pad && y >= box.minY - pad && y <= box.maxY + pad) return true;
    }
  }
  return false;
}

/** 按缩放比例 scale（像素 / 布局单位）算出每条连线的走向；形成循环依赖的声明不在这里连线：上游不一定在下游的左边 */
export function routeEdges(laid: LaidGraph, scale: number): RoutedEdge[] {
  const s = scale;
  const linked = laid.nodes.filter((n) => !n.isolated);
  const byId = new Map(linked.map((n) => [n.node.jobId, n]));
  // 同一列（横坐标相同）的任务，以及每个任务的文字方框（像素）：在节点正下方
  const columns = new Map<number, LaidNode[]>();
  const labelBoxes = new Map<LaidNode, Box>();
  for (const n of linked) {
    const col = columns.get(n.x);
    if (col) col.push(n);
    else columns.set(n.x, [n]);
    const half = labelWidth(n.node) / 2 + 0.75;
    labelBoxes.set(n, {
      minX: n.x * s - half,
      maxX: n.x * s + half,
      minY: n.y * s + LABEL_TOP - 0.75,
      maxY: n.y * s + LABEL_BOTTOM + 0.75,
    });
  }
  const xs = [...columns.keys()].sort((p, q) => p - q);
  const indexOf = new Map(xs.map((x, i) => [x, i] as const));
  const column = (i: number): LaidNode[] => columns.get(xs[i]) ?? [];
  // 第 from 列到第 to 列里的文字方框、节点方框
  const labelsBetween = (from: number, to: number) => {
    const out: Box[] = [];
    for (let i = from; i <= to; i++) for (const n of column(i)) out.push(labelBoxes.get(n)!);
    return out;
  };
  const nodesBetween = (from: number, to: number) => {
    const out: Box[] = [];
    const r = NODE_R + CLEARANCE;
    for (let i = from; i <= to; i++) {
      for (const n of column(i)) out.push({ minX: n.x * s - r, maxX: n.x * s + r, minY: n.y * s - r, maxY: n.y * s + r });
    }
    return out;
  };

  // 每条竖向通道（相邻两列之间）里已经排了几条线：后来的依次向两侧错开，但不压到两列任务的文字
  const lanes = new Map<string, number>();
  const laneX = (left: number, right: number) => {
    const n = lanes.get(`${left}:${right}`) ?? 0;
    lanes.set(`${left}:${right}`, n + 1);
    let widest = 0;
    for (const m of column(left)) widest = Math.max(widest, labelBoxes.get(m)!.maxX - m.x * s);
    for (const m of column(right)) widest = Math.max(widest, m.x * s - labelBoxes.get(m)!.minX);
    const room = Math.max(0, ((xs[right] - xs[left]) * s) / 2 - widest - CLEARANCE);
    const order = LANE_ORDER[n % LANE_ORDER.length];
    return ((xs[left] + xs[right]) / 2) * s + Math.sign(order) * Math.min(Math.abs(order) * LANE, room);
  };
  // 从上方、从下方绕行的连线各排第几条：并排的依次再往外挪
  let above = 0;
  let below = 0;

  return laid.edges
    .filter(({ edge }) => edge.pending !== "cycle")
    .map(({ edge }) => {
    const a = byId.get(edge.from)!;
    const b = byId.get(edge.to)!;
    const ia = indexOf.get(a.x)!;
    const ib = indexOf.get(b.x)!;
    const start = { x: a.x * s, y: a.y * s };
    const end = { x: b.x * s, y: b.y * s };
    // 上游总在下游的左边；直线不压字、不穿中间的节点时直接连
    if (ib <= ia || (!hitsBox(start, end, labelsBetween(ia, ib), 0) && !hitsBox(start, end, nodesBetween(ia + 1, ib - 1), 0))) {
      return { edge, pts: [start, end] };
    }
    // 相邻两列：先横着走到两列之间，竖着过去，再横着进入下游
    if (ib === ia + 1) {
      const x = laneX(ia, ib);
      return { edge, pts: [start, { x, y: start.y }, { x, y: end.y }, end] };
    }
    // 隔了一列以上：从中间这几列的任务上方或下方绕过去，哪边离两头近走哪边
    let top = Infinity;
    let bottom = -Infinity;
    for (let i = ia + 1; i < ib; i++) {
      for (const n of column(i)) {
        top = Math.min(top, n.y * s);
        bottom = Math.max(bottom, n.y * s);
      }
    }
    const up = top - NODE_R - CLEARANCE - above * LANE;
    const down = bottom + LABEL_BOTTOM + CLEARANCE + below * LANE;
    const goUp = Math.abs(start.y - up) + Math.abs(end.y - up) <= Math.abs(start.y - down) + Math.abs(end.y - down);
    if (goUp) above++;
    else below++;
    const y = goUp ? up : down;
    const x1 = laneX(ia, ia + 1);
    const x2 = laneX(ib - 1, ib);
    return { edge, pts: [start, { x: x1, y: start.y }, { x: x1, y }, { x: x2, y }, { x: x2, y: end.y }, end] };
  });
}

/**
 * 把路径拆成能画出来的小段：直线，或者一段二次曲线。拐角不画成尖角，拐角前后各留 arc 像素（不超过相邻两段长度的一半）画成圆弧；
 * 末端沿最后一段的方向回缩 gap 像素，让箭头停在节点边上。
 */
export function expandRoute(pts: Point[], arc: number, gap: number): RouteSegment[] {
  const knots = pts.slice();
  const last = knots[knots.length - 1];
  const before = knots[knots.length - 2];
  const len = Math.hypot(last.x - before.x, last.y - before.y) || 1;
  knots[knots.length - 1] = { x: last.x - ((last.x - before.x) / len) * gap, y: last.y - ((last.y - before.y) / len) * gap };

  const out: RouteSegment[] = [];
  let cur = knots[0];
  for (let i = 1; i < knots.length - 1; i++) {
    const k = knots[i];
    const next = knots[i + 1];
    const lin = Math.hypot(k.x - cur.x, k.y - cur.y) || 1;
    const lout = Math.hypot(next.x - k.x, next.y - k.y) || 1;
    const vin = { x: (k.x - cur.x) / lin, y: (k.y - cur.y) / lin };
    const vout = { x: (next.x - k.x) / lout, y: (next.y - k.y) / lout };
    // 没有拐弯
    if (Math.abs(vin.x * vout.y - vin.y * vout.x) < 1e-6) continue;
    const r = Math.min(arc, lin / 2, lout / 2);
    const p1 = { x: k.x - vin.x * r, y: k.y - vin.y * r };
    const p2 = { x: k.x + vout.x * r, y: k.y + vout.y * r };
    out.push({ a: cur, b: p1, curveness: 0 });
    // 圆弧用一段二次曲线画，控制点取拐角处；图表里曲线的控制点 = 中点 + curveness × (Δy, −Δx)，据此反算 curveness
    const dx = p2.x - p1.x;
    const dy = p2.y - p1.y;
    const mx = (p1.x + p2.x) / 2;
    const my = (p1.y + p2.y) / 2;
    const curveness = ((k.x - mx) * dy - (k.y - my) * dx) / (dx * dx + dy * dy);
    out.push({ a: p1, b: p2, curveness });
    cur = p2;
  }
  out.push({ a: cur, b: knots[knots.length - 1], curveness: 0 });
  return out;
}

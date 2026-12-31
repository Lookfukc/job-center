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
  edges: LaidEdge[];
  /** 无依赖任务区域的说明文字位置；没有此类任务时为 null */
  caption: { x: number; y: number } | null;
  /** 整个布局的包围盒，含预留空白；图表以此为准缩放 */
  box: { minX: number; minY: number; maxX: number; maxY: number };
}

/** 任务节点对应的着色类别，停用优先于执行结果 */
export function nodeState(node: DependencyNode): NodeState {
  if (!node.enabled) return "disabled";
  if (node.lastStatus === "failed" || node.lastStatus === "lost") return "failed";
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
  for (const e of graph.edges) {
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
  // 因此竖条数从 1 到组数逐个尝试，取图在参照绘图区内缩放比例最大的方案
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

  const edges = graph.edges
    .filter((e) => known.has(e.from) && known.has(e.to) && e.from !== e.to)
    .map((e) => {
      const a = pos.get(e.from)!;
      const b = pos.get(e.to)!;
      return { edge: e, x1: a.x, y1: a.y, x2: b.x, y2: b.y };
    });

  return {
    nodes: nodes.map((n) => ({ node: n, ...pos.get(n.jobId)!, isolated: !linkedIds.has(n.jobId) })),
    edges,
    caption: isolated.length ? { x: center, y: bandTop - 30 } : null,
    box,
  };
}

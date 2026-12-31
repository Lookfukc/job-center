import { saveFile } from "@/api/request";

/** 查找节点自身及其祖先中第一个不透明的背景色，作为图片底色 */
function pageBackground(node: HTMLElement): string {
  for (let el: HTMLElement | null = node; el; el = el.parentElement) {
    const color = getComputedStyle(el).backgroundColor;
    if (color && !color.endsWith(", 0)") && color !== "transparent") return color;
  }
  return "#ffffff";
}

/**
 * 主题色等为 CSS 变量，定义在页面外层。单独渲染报表时外层不存在，须先提取变量：
 * 从样式表中收集变量名，再读取它们在该节点上生效的值。
 */
function cssVariables(node: HTMLElement): Map<string, string> {
  const names = new Set<string>();
  for (let el: HTMLElement | null = node; el; el = el.parentElement) {
    for (let i = 0; i < el.style.length; i++) {
      const name = el.style[i];
      if (name.startsWith("--")) names.add(name);
    }
  }
  const collect = (rules: CSSRuleList) => {
    for (const rule of Array.from(rules)) {
      if (rule instanceof CSSStyleRule) {
        for (const m of rule.cssText.matchAll(/(--[\w-]+)\s*:/g)) names.add(m[1]);
      } else if ("cssRules" in rule) {
        collect((rule as CSSGroupingRule).cssRules);
      }
    }
  };
  for (const sheet of Array.from(document.styleSheets)) {
    try {
      collect(sheet.cssRules);
    } catch {
      // 跨域样式表无法读取规则，跳过
    }
  }
  const computed = getComputedStyle(node);
  const vars = new Map<string, string>();
  names.forEach((name) => {
    const value = computed.getPropertyValue(name).trim();
    if (value) vars.set(name, value);
  });
  return vars;
}

/** 将页面中的一个区域保存为图片（PNG，两倍分辨率）。分页器、图表提示框和标记 capture-skip 的按钮不包含在内。 */
export async function exportNodeImage(node: HTMLElement, fileName: string): Promise<void> {
  const { toBlob } = await import("html-to-image");
  // 鼠标悬停在图表上时提示框处于显示状态：下载前隐藏图表提示，再等待其完成
  node.querySelectorAll("canvas").forEach((c) => c.dispatchEvent(new PointerEvent("pointerout", { relatedTarget: null })));
  await new Promise((resolve) => setTimeout(resolve, 200));
  const vars = cssVariables(node);
  const blob = await toBlob(node, {
    backgroundColor: pageBackground(node),
    pixelRatio: 2,
    skipFonts: true,
    // 文本节点等没有 classList 的元素保持不变
    filter: (el) => !(el.classList?.contains("ant-pagination") || el.classList?.contains("chart-tooltip") || el.classList?.contains("capture-skip")),
    // 图片为矩形，不带卡片自身的圆角和投影
    style: { borderRadius: "0", boxShadow: "none" },
    onClone: ({ root }) => {
      if (root instanceof HTMLElement) vars.forEach((value, name) => root.style.setProperty(name, value));
    },
  });
  if (!blob) throw new Error("图片生成失败");
  saveFile({ blob, name: fileName });
}

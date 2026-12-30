import { saveFile } from "@/api/request";

/** 找到节点底下第一层不透明的背景色（从它自己往上找），图片铺这个底 */
function pageBackground(node: HTMLElement): string {
  for (let el: HTMLElement | null = node; el; el = el.parentElement) {
    const color = getComputedStyle(el).backgroundColor;
    if (color && !color.endsWith(", 0)") && color !== "transparent") return color;
  }
  return "#ffffff";
}

/**
 * 主题色这些是 CSS 变量，挂在页面的外层上。把报表单独拿出去画图时外层不在了，变量得先收出来：
 * 从样式表里数出有哪些变量名，再读它们在这个节点上生效的值。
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
      // 别的站上的样式表读不到规则，跳过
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

/** 把页面上的一块内容存成图片（PNG，两倍清晰度）。页面上的分页器、图表的提示框、标了 capture-skip 的按钮不画进去。 */
export async function exportNodeImage(node: HTMLElement, fileName: string): Promise<void> {
  const { toBlob } = await import("html-to-image");
  // 鼠标正停在图上时提示框是开着的：先让图表收起提示，再等它收完
  node.querySelectorAll("canvas").forEach((c) => c.dispatchEvent(new PointerEvent("pointerout", { relatedTarget: null })));
  await new Promise((resolve) => setTimeout(resolve, 200));
  const vars = cssVariables(node);
  const blob = await toBlob(node, {
    backgroundColor: pageBackground(node),
    pixelRatio: 2,
    skipFonts: true,
    // 文字节点这类没有 classList 的原样保留
    filter: (el) => !(el.classList?.contains("ant-pagination") || el.classList?.contains("chart-tooltip") || el.classList?.contains("capture-skip")),
    // 图片是方的，卡片自己的圆角和投影不带进去
    style: { borderRadius: "0", boxShadow: "none" },
    onClone: ({ root }) => {
      if (root instanceof HTMLElement) vars.forEach((value, name) => root.style.setProperty(name, value));
    },
  });
  if (!blob) throw new Error("图片没有生成出来");
  saveFile({ blob, name: fileName });
}

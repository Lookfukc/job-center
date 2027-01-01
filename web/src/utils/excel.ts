import { saveFile } from "@/api/request";
import type { CellObject } from "write-excel-file/browser";

const HEAD_FILL = "#f1f4f9";
const DEFAULT_WIDTH = 20;
// 单个工作表最多容纳的数据行数：超出部分写入下一个工作表
const SHEET_ROW_LIMIT = 5000;

/** 单元格的值：空值写为空串；对象形式可附带样式（见 headRow） */
export type Cell = string | number | boolean | null | undefined | CellObject;

/** 导出的一个表 */
export interface ExcelSheet {
  /** 工作表名；拆分为多个工作表时，后续表名依次附加「（2）」「（3）」 */
  name: string;
  /** 表头各列的名称；省略时不写表头，行数也不拆分，供行列不规则的表使用 */
  head?: string[];
  rows: Cell[][];
  /** 各列宽度；省略时各列均为默认宽度 */
  widths?: number[];
}

/** 表头行：加粗、浅色底。行列不规则的表（如汇总）在 rows 中直接放置该行。 */
export const headRow = (cells: string[]): Cell[] =>
  cells.map((value) => ({ value, type: String, fontWeight: "bold", backgroundColor: HEAD_FILL }));

// 空单元格统一写为空串：该库不识别 null
const toRow = (row: Cell[]) => row.map((cell) => cell ?? "");

/** 第 index 个工作表（从 0 起）的名称：首个沿用表名，后续附加序号 */
const sheetName = (name: string, index: number) => (index === 0 ? name : `${name}（${index + 1}）`);

/** 将一个表转换为工作表：每个工作表均带表头和列宽；无表头的表按原样写入 */
function toSheets(sheet: ExcelSheet) {
  const { name, head, rows, widths } = sheet;
  const columns = (widths ?? head?.map(() => DEFAULT_WIDTH) ?? []).map((width) => ({ width }));
  if (!head) return [{ sheet: name, data: rows.map(toRow), columns }];
  const count = Math.max(1, Math.ceil(rows.length / SHEET_ROW_LIMIT));
  return Array.from({ length: count }, (_, i) => ({
    sheet: sheetName(name, i),
    data: [headRow(head), ...rows.slice(i * SHEET_ROW_LIMIT, (i + 1) * SHEET_ROW_LIMIT).map(toRow)],
    columns,
  }));
}

/** 将多个表保存为一个 Excel 文件：每个表第一行为表头（加粗、浅色底），数据行超过 5000 行时自动拆分为后续工作表。 */
export async function exportExcel(fileName: string, sheets: ExcelSheet[]): Promise<void> {
  // 该库仅在导出时使用：进入页面时不加载，点击「导出」时才加载
  const { default: writeXlsxFile } = await import("write-excel-file/browser");
  const blob = await writeXlsxFile(sheets.flatMap(toSheets), { fontFamily: "Microsoft YaHei", fontSize: 11 }).toBlob();
  saveFile({ blob, name: fileName });
}

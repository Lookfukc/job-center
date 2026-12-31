package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func build(t *testing.T) []byte {
	t.Helper()
	data, err := Build([]Sheet{
		{Name: "汇总", Widths: []int{20, 32}, Rows: [][]any{
			{"时间段", "12月29日"},
			{"执行次数", 42},
			{},
			{"成功率（%）", 95},
			{"平均耗时（秒）", 1.5},
			{"失败原因", "a<b>&\"c\"\x01d"},
		}},
		{Name: "趋势", Widths: []int{20, 10}, Header: []string{"时间", "成功"}, Rows: [][]any{
			{"2026-12-29 08:00", 3},
			{"2026-12-29 09:00", nil},
		}},
		{Name: "按任务", Header: []string{"应用", "任务"}, Rows: [][]any{{"demo", "calc"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parts(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(body, []byte(xmlHeader)) {
			t.Errorf("%s 应以 XML 声明开头", f.Name)
		}
		if err := xml.Unmarshal(body, new(any)); err != nil {
			t.Errorf("%s 不是合法的 XML：%v", f.Name, err)
		}
		out[f.Name] = string(body)
	}
	return out
}

// TestBuild 验证工作簿的各个部件齐全、可解析、内容正确。
func TestBuild(t *testing.T) {
	got := parts(t, build(t))
	want := []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml",
		"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml", "xl/worksheets/sheet3.xml"}
	if len(got) != len(want) {
		t.Errorf("部件数量不正确: %d %v", len(got), got)
	}
	for _, name := range want {
		if got[name] == "" {
			t.Errorf("缺少部件 %s", name)
		}
	}

	ct := got["[Content_Types].xml"]
	for _, want := range []string{`Extension="rels"`, `Extension="xml"`, `PartName="/xl/workbook.xml"`, `PartName="/xl/worksheets/sheet1.xml"`,
		`PartName="/xl/worksheets/sheet3.xml"`, `PartName="/xl/styles.xml"`} {
		if !strings.Contains(ct, want) {
			t.Errorf("[Content_Types].xml 应包含 %s", want)
		}
	}
	if !strings.Contains(got["_rels/.rels"], `Target="xl/workbook.xml"`) {
		t.Errorf("_rels/.rels 不正确: %s", got["_rels/.rels"])
	}
	wb := got["xl/workbook.xml"]
	for _, want := range []string{`<sheet name="汇总" sheetId="1" r:id="rId1"/>`, `<sheet name="趋势" sheetId="2" r:id="rId2"/>`, `<sheet name="按任务" sheetId="3" r:id="rId3"/>`} {
		if !strings.Contains(wb, want) {
			t.Errorf("workbook.xml 应包含 %s", want)
		}
	}
	rels := got["xl/_rels/workbook.xml.rels"]
	for _, want := range []string{`Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"`,
		`Target="worksheets/sheet3.xml"`, `Target="styles.xml"`} {
		if !strings.Contains(rels, want) {
			t.Errorf("workbook.xml.rels 应包含 %s", want)
		}
	}
	if !strings.Contains(got["xl/styles.xml"], "<b/>") {
		t.Errorf("styles.xml 应包含加粗字体")
	}

	// 汇总：无表头，字符串为内联字符串，整数为数值，空行保留，特殊字符转义、控制字符去除
	s1 := got["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`<col min="1" max="1" width="20" customWidth="1"/><col min="2" max="2" width="32" customWidth="1"/>`,
		`<row r="1"><c r="A1" t="inlineStr"><is><t xml:space="preserve">时间段</t></is></c><c r="B1" t="inlineStr"><is><t xml:space="preserve">12月29日</t></is></c></row>`,
		`<c r="B2"><v>42</v></c>`,
		`<row r="3"/>`,
		`<c r="B4"><v>95</v></c>`,
		`<c r="B5"><v>1.5</v></c>`,
		`a&lt;b&gt;&amp;&quot;c&quot;d`,
	} {
		if !strings.Contains(s1, want) {
			t.Errorf("sheet1.xml 应包含 %s:\n%s", want, s1)
		}
	}
	if strings.Contains(s1, "sheetViews") {
		t.Errorf("无表头的工作表不应冻结首行")
	}

	// 趋势：表头加粗并冻结，nil 单元格留空
	s2 := got["xl/worksheets/sheet2.xml"]
	for _, want := range []string{
		`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>`,
		`<c r="A1" s="1" t="inlineStr"><is><t xml:space="preserve">时间</t></is></c>`,
		`<c r="B1" s="1" t="inlineStr"><is><t xml:space="preserve">成功</t></is></c>`,
		`<row r="2"><c r="A2" t="inlineStr"><is><t xml:space="preserve">2026-12-29 08:00</t></is></c><c r="B2"><v>3</v></c></row>`,
		`<row r="3"><c r="A3" t="inlineStr"><is><t xml:space="preserve">2026-12-29 09:00</t></is></c></row>`,
	} {
		if !strings.Contains(s2, want) {
			t.Errorf("sheet2.xml 应包含 %s:\n%s", want, s2)
		}
	}

	// 解码工作表，核对结构与单元格内容
	var ws struct {
		SheetData struct {
			Row []struct {
				R    int `xml:"r,attr"`
				Cell []struct {
					R  string `xml:"r,attr"`
					S  string `xml:"s,attr"`
					T  string `xml:"t,attr"`
					V  string `xml:"v"`
					Is struct {
						T string `xml:"t"`
					} `xml:"is"`
				} `xml:"c"`
			} `xml:"row"`
		} `xml:"sheetData"`
	}
	if err := xml.Unmarshal([]byte(s2), &ws); err != nil {
		t.Fatal(err)
	}
	rows := ws.SheetData.Row
	if len(rows) != 3 {
		t.Fatalf("行数不正确: %d", len(rows))
	}
	if rows[0].Cell[0].S != "1" || rows[0].Cell[0].Is.T != "时间" || rows[0].Cell[0].T != "inlineStr" {
		t.Errorf("表头单元格不正确: %+v", rows[0].Cell[0])
	}
	if rows[1].Cell[1].T != "" || rows[1].Cell[1].V != "3" {
		t.Errorf("数值单元格不正确: %+v", rows[1].Cell[1])
	}
	if len(rows[2].Cell) != 1 {
		t.Errorf("nil 单元格应留空: %+v", rows[2].Cell)
	}
}

// TestNames 验证工作表名称的校验与重复检查。
func TestNames(t *testing.T) {
	long := strings.Repeat("表", 32)
	cases := []struct {
		name string
		ok   bool
	}{
		{"汇总", true},
		{"2026 报表 (1)", true},
		{strings.Repeat("a", 31), true},
		{long, false},
		{"", false},
		{" a", false},
		{"a:b", false}, {"a\\b", false}, {"a/b", false}, {"a?b", false}, {"a*b", false}, {"a[b", false}, {"a]b", false},
		{"'abc", false},
	}
	for _, c := range cases {
		err := CheckName(c.name)
		if (err == nil) != c.ok {
			t.Errorf("CheckName(%q) = %v, 期望合法=%v", c.name, err, c.ok)
		}
		if err != nil && c.name != "" && !strings.Contains(err.Error(), "工作表名称") {
			t.Errorf("错误信息应说明是工作表名称：%v", err)
		}
	}
	if _, err := Build(nil); err == nil {
		t.Error("没有工作表时应返回错误")
	}
	if _, err := Build([]Sheet{{Name: "a"}, {Name: "A"}}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Errorf("名称重复（不区分大小写）时应返回错误: %v", err)
	}
	if _, err := Build([]Sheet{{Name: "ok"}, {Name: "a:b"}}); err == nil || !strings.Contains(err.Error(), "第 2 张") {
		t.Errorf("错误应指出第几张工作表: %v", err)
	}
}

// TestCellRef 验证单元格地址。
func TestCellRef(t *testing.T) {
	cases := map[string]string{"0,1": "A1", "25,2": "Z2", "26,3": "AA3", "27,4": "AB4", "51,5": "AZ5", "52,6": "BA6", "701,7": "ZZ7", "702,8": "AAA8"}
	for in, want := range cases {
		var col, row int
		_, _ = sscanf(in, &col, &row)
		if got := cellRef(col, row); got != want {
			t.Errorf("cellRef(%s) = %s, 期望 %s", in, got, want)
		}
	}
}

// sscanf 解析「列,行」形式的单元格地址。
func sscanf(s string, a, b *int) (int, error) {
	return fmt.Sscanf(s, "%d,%d", a, b)
}

// sheetDump 是解码工作表所需的部分结构：各行及其单元格的属性、内联字符串和数值。
type sheetDump struct {
	SheetData struct {
		Row []struct {
			R    int `xml:"r,attr"`
			Cell []struct {
				R  string `xml:"r,attr"`
				S  string `xml:"s,attr"`
				T  string `xml:"t,attr"`
				V  string `xml:"v"`
				Is struct {
					T string `xml:"t"`
				} `xml:"is"`
			} `xml:"c"`
		} `xml:"row"`
	} `xml:"sheetData"`
}

// TestBuildFile 验证工作簿以含中文的文件名写入磁盘后可由标准库重新打开：部件齐全，
// 各工作表的行数与输入一致，表头单元格的样式编号为 1，其余单元格不带样式。
func TestBuildFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "调度报表-2026-12-29-日报.xlsx")
	if err := os.WriteFile(path, build(t), 0o644); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	// 工作表名称对应的行数；无表头的工作表标记为 false
	sheets := map[string]struct {
		rows    int
		header  bool
		headers int // 表头单元格数量
	}{
		"xl/worksheets/sheet1.xml": {rows: 6},
		"xl/worksheets/sheet2.xml": {rows: 3, header: true, headers: 2},
		"xl/worksheets/sheet3.xml": {rows: 2, header: true, headers: 2},
	}
	seen := map[string]bool{}
	for _, f := range zr.File {
		switch f.Name {
		case "[Content_Types].xml", "xl/workbook.xml":
			seen[f.Name] = true
		}
		want, ok := sheets[f.Name]
		if !ok {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		var ws sheetDump
		if err := xml.Unmarshal(body, &ws); err != nil {
			t.Fatalf("%s 不是合法的工作表：%v", f.Name, err)
		}
		rows := ws.SheetData.Row
		if len(rows) != want.rows {
			t.Errorf("%s 应有 %d 行，实际 %d 行", f.Name, want.rows, len(rows))
		}
		for i, row := range rows {
			if row.R != i+1 {
				t.Errorf("%s 第 %d 行的行号应为 %d，实际 %d", f.Name, i+1, i+1, row.R)
			}
			for _, c := range row.Cell {
				if !want.header || i > 0 {
					if c.S != "" {
						t.Errorf("%s 单元格 %s 不应带样式，实际 s=%q", f.Name, c.R, c.S)
					}
					continue
				}
				if c.S != "1" || c.T != "inlineStr" || c.Is.T == "" {
					t.Errorf("%s 表头单元格 %s 不正确：s=%q t=%q text=%q", f.Name, c.R, c.S, c.T, c.Is.T)
				}
			}
		}
		if want.header && len(rows) > 0 && len(rows[0].Cell) != want.headers {
			t.Errorf("%s 表头应有 %d 个单元格，实际 %d 个", f.Name, want.headers, len(rows[0].Cell))
		}
		seen[f.Name] = true
	}
	for name := range sheets {
		if !seen[name] {
			t.Errorf("缺少部件 %s", name)
		}
	}
	if !seen["[Content_Types].xml"] || !seen["xl/workbook.xml"] {
		t.Errorf("缺少 [Content_Types].xml 或 xl/workbook.xml")
	}
}

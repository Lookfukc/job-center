// Package xlsx 生成最简的 xlsx 工作簿：若干张工作表，每张表有表头和数据行。
// 单元格仅支持字符串（内联字符串）和数值，不包含公式、合并单元格等特性；表头加粗。
// 供报表邮件生成附件，不依赖第三方库。
package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Sheet 是一张工作表。Header 为表头（加粗、冻结在首行），可为空；Widths 为各列宽度（字符数），可省略；
// Rows 为数据行，单元格为字符串或数值，nil 表示空单元格。
type Sheet struct {
	Name   string
	Widths []int
	Header []string
	Rows   [][]any
}

// maxNameLen 是工作表名称的长度上限（字符数）。
const maxNameLen = 31

const nsSpreadsheet = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
const nsOfficeRel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
const nsPackageRel = "http://schemas.openxmlformats.org/package/2006/relationships"

// CheckName 检查工作表名称是否合法：非空、不超过 31 个字符、不含 : \ / ? * [ ]、首尾不为撇号。
func CheckName(name string) error {
	if name == "" {
		return errors.New("工作表名称不能为空")
	}
	if strings.TrimSpace(name) != name {
		return errors.New("工作表名称首尾不能有空白字符")
	}
	if n := len([]rune(name)); n > maxNameLen {
		return fmt.Errorf("工作表名称不能超过 %d 个字符：%s", maxNameLen, name)
	}
	if strings.ContainsAny(name, `:\/?*[]`) {
		return fmt.Errorf("工作表名称不能包含 : \\ / ? * [ ]：%s", name)
	}
	if strings.HasPrefix(name, "'") || strings.HasSuffix(name, "'") {
		return fmt.Errorf("工作表名称首尾不能为撇号：%s", name)
	}
	return nil
}

// Build 生成工作簿的 xlsx 字节。工作表名称不合法或重复时返回错误。
func Build(sheets []Sheet) ([]byte, error) {
	if len(sheets) == 0 {
		return nil, errors.New("工作簿至少包含一张工作表")
	}
	seen := map[string]bool{}
	for i := range sheets {
		if err := CheckName(sheets[i].Name); err != nil {
			return nil, fmt.Errorf("第 %d 张工作表：%w", i+1, err)
		}
		key := strings.ToLower(sheets[i].Name)
		if seen[key] {
			return nil, fmt.Errorf("工作表名称重复：%s", sheets[i].Name)
		}
		seen[key] = true
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, xmlHeader+body); err != nil {
			return err
		}
		return nil
	}

	var ct strings.Builder
	ct.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	ct.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	ct.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	ct.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	for i := range sheets {
		fmt.Fprintf(&ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	ct.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	ct.WriteString(`</Types>`)

	var wb strings.Builder
	wb.WriteString(`<workbook xmlns="` + nsSpreadsheet + `" xmlns:r="` + nsOfficeRel + `"><sheets>`)
	var rels strings.Builder
	rels.WriteString(`<Relationships xmlns="` + nsPackageRel + `">`)
	for i := range sheets {
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escape(sheets[i].Name), i+1, i+1)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="`+nsOfficeRel+`/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	wb.WriteString(`</sheets></workbook>`)
	fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="`+nsOfficeRel+`/styles" Target="styles.xml"/>`, len(sheets)+1)
	rels.WriteString(`</Relationships>`)

	parts := []struct{ name, body string }{
		{"[Content_Types].xml", ct.String()},
		{"_rels/.rels", `<Relationships xmlns="` + nsPackageRel + `"><Relationship Id="rId1" Type="` + nsOfficeRel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", wb.String()},
		{"xl/_rels/workbook.xml.rels", rels.String()},
		{"xl/styles.xml", stylesXML},
	}
	for _, p := range parts {
		if err := write(p.name, p.body); err != nil {
			return nil, err
		}
	}
	for i := range sheets {
		if err := write(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), sheetXML(sheets[i])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// stylesXML 定义两种单元格样式：表头加粗并带底色，其余为默认样式。
const stylesXML = `<styleSheet xmlns="` + nsSpreadsheet + `">` +
	`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
	`<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFF1F4F9"/><bgColor indexed="64"/></patternFill></fill></fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/></cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`

const styleHeader = ` s="1"`

// sheetXML 生成一张工作表：表头行（样式 1，加粗）、数据行、列宽；有表头时冻结首行。
func sheetXML(sh Sheet) string {
	var b strings.Builder
	b.WriteString(`<worksheet xmlns="` + nsSpreadsheet + `">`)
	if len(sh.Header) > 0 {
		b.WriteString(`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	}
	if len(sh.Widths) > 0 {
		b.WriteString(`<cols>`)
		for i, w := range sh.Widths {
			if w <= 0 {
				w = 10
			}
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, w)
		}
		b.WriteString(`</cols>`)
	}
	b.WriteString(`<sheetData>`)
	row := 1
	if len(sh.Header) > 0 {
		writeRow(&b, row, toAny(sh.Header), true)
		row++
	}
	for _, r := range sh.Rows {
		writeRow(&b, row, r, false)
		row++
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// writeRow 写入一行。header 为真时单元格使用表头样式。
func writeRow(b *strings.Builder, r int, cells []any, header bool) {
	if len(cells) == 0 {
		// 空行仍写出，保持行号与数据行一致
		fmt.Fprintf(b, `<row r="%d"/>`, r)
		return
	}
	fmt.Fprintf(b, `<row r="%d">`, r)
	for i, v := range cells {
		writeCell(b, cellRef(i, r), v, header)
	}
	b.WriteString(`</row>`)
}

// writeCell 写入一个单元格：字符串用内联字符串，整数和浮点数用数值，nil 留空，其他类型转为字符串。
func writeCell(b *strings.Builder, ref string, v any, header bool) {
	switch x := v.(type) {
	case nil:
		return
	case string:
		if header {
			fmt.Fprintf(b, `<c r="%s"%s t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, styleHeader, escape(x))
		} else {
			fmt.Fprintf(b, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escape(x))
		}
		return
	}
	var num string
	switch x := v.(type) {
	case int:
		num = strconv.FormatInt(int64(x), 10)
	case int8:
		num = strconv.FormatInt(int64(x), 10)
	case int16:
		num = strconv.FormatInt(int64(x), 10)
	case int32:
		num = strconv.FormatInt(int64(x), 10)
	case int64:
		num = strconv.FormatInt(x, 10)
	case uint:
		num = strconv.FormatUint(uint64(x), 10)
	case uint8:
		num = strconv.FormatUint(uint64(x), 10)
	case uint16:
		num = strconv.FormatUint(uint64(x), 10)
	case uint32:
		num = strconv.FormatUint(uint64(x), 10)
	case uint64:
		num = strconv.FormatUint(x, 10)
	case float32:
		num = formatFloat(float64(x))
	case float64:
		num = formatFloat(x)
	}
	if num == "" {
		fmt.Fprintf(b, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escape(fmt.Sprint(v)))
		return
	}
	fmt.Fprintf(b, `<c r="%s"><v>%s</v></c>`, ref, num)
}

func formatFloat(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// cellRef 返回单元格地址，如 B3。
func cellRef(col, row int) string {
	var name [4]byte
	n := len(name)
	for c := col + 1; c > 0; c = (c - 1) / 26 {
		n--
		name[n] = byte('A' + (c-1)%26)
	}
	return string(name[n:]) + strconv.Itoa(row)
}

// escape 转义 XML 特殊字符，并去除 XML 1.0 不允许的控制字符。
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		default:
			if !validXMLRune(r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// validXMLRune 报告字符是否可写入 XML 1.0 文档。
func validXMLRune(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return true
	case r < 0x20:
		return false
	case r >= 0xD800 && r <= 0xDFFF:
		return false
	case r > 0x10FFFF || r == 0xFFFE || r == 0xFFFF:
		return false
	}
	return true
}

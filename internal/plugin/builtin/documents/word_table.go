// word_table.go 实现 Word OOXML 表格的两遍解析与渲染，还原 gridSpan/vMerge 合并单元格、列宽、边框与底纹。
package documents

import (
	"encoding/xml"
	"fmt"
	"strings"
)

const (
	maxWordTableDepth = 6
	maxWordTableCols  = 128
)

type wordCellMargin struct {
	topSet, bottomSet, leftSet, rightSet bool
	topPt, bottomPt, leftPt, rightPt     float64
}

func mergeOptFloat(dstSet *bool, dstVal *float64, srcSet bool, srcVal float64) {
	if srcSet {
		*dstSet, *dstVal = true, srcVal
	}
}

func (m wordCellMargin) mergeOver(base wordCellMargin) wordCellMargin {
	out := base
	mergeOptFloat(&out.topSet, &out.topPt, m.topSet, m.topPt)
	mergeOptFloat(&out.bottomSet, &out.bottomPt, m.bottomSet, m.bottomPt)
	mergeOptFloat(&out.leftSet, &out.leftPt, m.leftSet, m.leftPt)
	mergeOptFloat(&out.rightSet, &out.rightPt, m.rightSet, m.rightPt)
	return out
}

func applyWordCellMarginSide(m *wordCellMargin, local string, attrs []xml.Attr) {
	w, ok := parseIntAttr(attrs, "w")
	if !ok || w < 0 {
		return
	}
	pt := clampFloat(float64(w)/20.0, 0, 36)
	switch local {
	case "top":
		m.topSet, m.topPt = true, pt
	case "bottom":
		m.bottomSet, m.bottomPt = true, pt
	case "left", "start":
		m.leftSet, m.leftPt = true, pt
	case "right", "end":
		m.rightSet, m.rightPt = true, pt
	}
}

type wordTableCell struct {
	gridSpan int
	vMerge   string // "" | "restart" | "continue"
	rowSpan  int
	skip     bool
	widthDxa int
	fill     string
	vAlign   string
	borders  wordBorders
	margin   wordCellMargin
	bodyHTML string
}

type wordTableRow struct {
	isHeader bool
	heightPt float64
	cells    []*wordTableCell
}

type wordTableModel struct {
	styleID  string
	align    string
	borders  wordBorders
	cellMar  wordCellMargin
	gridCols []int
	rows     []*wordTableRow
}

func parseAndRenderWordTable(dec *xml.Decoder, st *htmlRenderState, sheet *wordStyleSheet, depth int) (string, error) {
	if depth > maxWordTableDepth {
		if err := skipXMLElement(dec, "tbl"); err != nil {
			return "", err
		}
		return "", nil
	}
	tbl, err := collectWordTable(dec, st, sheet, depth)
	if err != nil {
		return "", err
	}
	return renderWordTableHTML(tbl, sheet), nil
}

func collectWordTable(dec *xml.Decoder, st *htmlRenderState, sheet *wordStyleSheet, depth int) (*wordTableModel, error) {
	tbl := &wordTableModel{}
	var (
		inTblPr  bool
		inTblBdr bool
		inTblMar bool
		tokCnt   int
	)
	for {
		tokCnt++
		if tokCnt&1023 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return nil, err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tblPr":
				inTblPr = true
			case "tblStyle":
				if inTblPr {
					tbl.styleID = attrVal(t.Attr, "val")
				}
			case "jc":
				if inTblPr {
					tbl.align = mapWordAlignCSS(attrVal(t.Attr, "val"))
				}
			case "tblBorders":
				if inTblPr {
					inTblBdr = true
				}
			case "tblCellMar":
				if inTblPr {
					inTblMar = true
				}
			case "gridCol":
				if w, ok := parseIntAttr(t.Attr, "w"); ok && w > 0 && len(tbl.gridCols) < maxWordTableCols {
					tbl.gridCols = append(tbl.gridCols, w)
				}
			case "tr":
				row, err := collectWordTableRow(dec, st, sheet, depth)
				if err != nil {
					return nil, err
				}
				if len(tbl.rows) < MaxRows {
					tbl.rows = append(tbl.rows, row)
				}
			default:
				if inTblBdr {
					applyWordBorderSide(&tbl.borders, t.Name.Local, t.Attr, wordThemeOf(sheet))
				} else if inTblMar {
					applyWordCellMarginSide(&tbl.cellMar, t.Name.Local, t.Attr)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "tblBorders":
				inTblBdr = false
			case "tblCellMar":
				inTblMar = false
			case "tblPr":
				inTblPr = false
			case "tbl":
				return tbl, nil
			}
		}
	}
	return tbl, nil
}

func collectWordTableRow(dec *xml.Decoder, st *htmlRenderState, sheet *wordStyleSheet, depth int) (*wordTableRow, error) {
	row := &wordTableRow{}
	inTrPr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "trPr":
				inTrPr = true
			case "tblHeader":
				if inTrPr && !isOOXMLOff(t.Attr) {
					row.isHeader = true
				}
			case "trHeight":
				if inTrPr {
					if v, ok := parseIntAttr(t.Attr, "val"); ok && v > 0 {
						row.heightPt = clampFloat(float64(v)/20.0, 8, 400)
					}
				}
			case "tc":
				cell, err := collectWordTableCell(dec, st, sheet, depth)
				if err != nil {
					return nil, err
				}
				if len(row.cells) < maxWordTableCols {
					row.cells = append(row.cells, cell)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "trPr":
				inTrPr = false
			case "tr":
				return row, nil
			}
		}
	}
	return row, nil
}

func collectWordTableCell(dec *xml.Decoder, st *htmlRenderState, sheet *wordStyleSheet, depth int) (*wordTableCell, error) {
	cell := &wordTableCell{gridSpan: 1, rowSpan: 1}
	var (
		inTcPr  bool
		inTcBdr bool
		inTcMar bool
		body    strings.Builder
		tokCnt  int
	)
	for {
		tokCnt++
		if tokCnt&1023 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return nil, err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tcPr":
				inTcPr = true
			case "tcBorders":
				if inTcPr {
					inTcBdr = true
				}
			case "tcMar":
				if inTcPr {
					inTcMar = true
				}
			case "gridSpan":
				if inTcPr {
					if n, ok := parseIntAttr(t.Attr, "val"); ok && n >= 1 {
						cell.gridSpan = min(n, maxWordTableCols)
					}
				}
			case "vMerge":
				if inTcPr {
					v := strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val")))
					if v == "restart" {
						cell.vMerge = "restart"
					} else {
						cell.vMerge = "continue"
					}
				}
			case "tcW":
				if inTcPr && strings.EqualFold(attrVal(t.Attr, "type"), "dxa") {
					if w, ok := parseIntAttr(t.Attr, "w"); ok && w > 0 {
						cell.widthDxa = w
					}
				}
			case "shd":
				if inTcPr {
					if fill := parseWordShading(t.Attr, wordThemeOf(sheet)); fill != "" {
						cell.fill = fill
					}
				}
			case "vAlign":
				if inTcPr {
					switch strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val"))) {
					case "center":
						cell.vAlign = "middle"
					case "bottom":
						cell.vAlign = "bottom"
					case "top":
						cell.vAlign = "top"
					}
				}
			case "p":
				pHTML, _, _, err := parseWordParagraph(dec, st, sheet, true)
				if err != nil {
					return nil, err
				}
				if st.out.Len()+body.Len()+len(pHTML) > st.outputLimit {
					return nil, ErrOutputTooLarge
				}
				body.WriteString(pHTML)
			case "tbl":
				nested, err := parseAndRenderWordTable(dec, st, sheet, depth+1)
				if err != nil {
					return nil, err
				}
				if st.out.Len()+body.Len()+len(nested) > st.outputLimit {
					return nil, ErrOutputTooLarge
				}
				body.WriteString(nested)
			default:
				if inTcBdr {
					applyWordBorderSide(&cell.borders, t.Name.Local, t.Attr, wordThemeOf(sheet))
				} else if inTcMar {
					applyWordCellMarginSide(&cell.margin, t.Name.Local, t.Attr)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "tcBorders":
				inTcBdr = false
			case "tcMar":
				inTcMar = false
			case "tcPr":
				inTcPr = false
			case "tc":
				cell.bodyHTML = body.String()
				return cell, nil
			}
		}
	}
	cell.bodyHTML = body.String()
	return cell, nil
}

func renderWordTableHTML(tbl *wordTableModel, sheet *wordStyleSheet) string {
	if tbl == nil || len(tbl.rows) == 0 {
		return "<table><tbody></tbody></table>"
	}
	baseStyle := sheet.resolveTableStyle(tbl.styleID)
	effBorders := tbl.borders.mergeOver(baseStyle.borders)
	effCellMar := tbl.cellMar.mergeOver(baseStyle.cellMar)
	hasExplicitBorders := effBorders.hasAny()
	if !hasExplicitBorders {
		for _, r := range tbl.rows {
			for _, c := range r.cells {
				if c.borders.hasAny() {
					hasExplicitBorders = true
					break
				}
			}
			if hasExplicitBorders {
				break
			}
		}
	}

	// 计算垂直合并 rowspan 并记录每个单元格起始列号，用于判断外边界和内网格线。
	totalCols := len(tbl.gridCols)
	rowColStarts := make([][]int, len(tbl.rows))
	activeVMerge := map[int]*wordTableCell{}
	for rIdx, row := range tbl.rows {
		col := 0
		rowColStarts[rIdx] = make([]int, len(row.cells))
		bumped := map[*wordTableCell]bool{}
		for cIdx, cell := range row.cells {
			rowColStarts[rIdx][cIdx] = col
			span := max(1, cell.gridSpan)
			switch cell.vMerge {
			case "restart":
				cell.rowSpan = 1
				for k := col; k < col+span; k++ {
					activeVMerge[k] = cell
				}
			case "continue":
				if anchor := activeVMerge[col]; anchor != nil {
					if !bumped[anchor] {
						anchor.rowSpan++
						bumped[anchor] = true
					}
					cell.skip = true
				}
			default:
				for k := col; k < col+span; k++ {
					delete(activeVMerge, k)
				}
			}
			col += span
		}
		if col > totalCols {
			totalCols = col
		}
	}

	var out strings.Builder
	tblCls := ""
	if hasExplicitBorders {
		tblCls = ` class="doc-tbl-styled"`
	}
	tblStyle := ""
	switch tbl.align {
	case "center":
		tblStyle = ` style="margin-left:auto;margin-right:auto"`
	case "right":
		tblStyle = ` style="margin-left:auto;margin-right:0"`
	}
	out.WriteString("<table" + tblCls + tblStyle + ">")
	writeWordTableColGroup(&out, tbl.gridCols)
	out.WriteString("<tbody>")

	rowCount := len(tbl.rows)
	for rIdx, row := range tbl.rows {
		if row.heightPt > 0 {
			fmt.Fprintf(&out, `<tr style="height:%.1fpt">`, row.heightPt)
		} else {
			out.WriteString("<tr>")
		}
		for cIdx, cell := range row.cells {
			if cell.skip {
				continue
			}
			tag := "td"
			if row.isHeader {
				tag = "th"
			}
			startCol := rowColStarts[rIdx][cIdx]
			endCol := startCol + max(1, cell.gridSpan)
			endRow := rIdx + max(1, cell.rowSpan)
			styleStr := buildWordCellStyle(cell, effBorders, effCellMar, baseStyle.cellFill, hasExplicitBorders, rIdx == 0, endRow >= rowCount, startCol == 0, endCol >= totalCols)
			out.WriteByte('<')
			out.WriteString(tag)
			if cell.gridSpan > 1 {
				fmt.Fprintf(&out, ` colspan="%d"`, cell.gridSpan)
			}
			if cell.rowSpan > 1 {
				fmt.Fprintf(&out, ` rowspan="%d"`, cell.rowSpan)
			}
			if styleStr != "" {
				out.WriteString(` style="`)
				out.WriteString(styleStr)
				out.WriteByte('"')
			}
			out.WriteByte('>')
			out.WriteString(cell.bodyHTML)
			out.WriteString("</")
			out.WriteString(tag)
			out.WriteByte('>')
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table>")
	return out.String()
}

func writeWordTableColGroup(out *strings.Builder, gridCols []int) {
	if len(gridCols) == 0 {
		return
	}
	total := 0
	for _, w := range gridCols {
		total += w
	}
	if total <= 0 {
		return
	}
	out.WriteString("<colgroup>")
	for _, w := range gridCols {
		pct := float64(w) * 100.0 / float64(total)
		fmt.Fprintf(out, `<col style="width:%.2f%%">`, pct)
	}
	out.WriteString("</colgroup>")
}

func buildWordCellStyle(
	cell *wordTableCell,
	tblBorders wordBorders,
	tblMar wordCellMargin,
	defaultFill string,
	hasExplicitBorders bool,
	isTopRow, isBottomRow, isLeftCol, isRightCol bool,
) string {
	var parts []string
	fill := cell.fill
	if fill == "" {
		fill = defaultFill
	}
	if fill != "" {
		parts = append(parts, "background-color:"+fill)
	}
	if cell.vAlign != "" && cell.vAlign != "top" {
		parts = append(parts, "vertical-align:"+cell.vAlign)
	}
	mar := cell.margin.mergeOver(tblMar)
	if mar.topSet || mar.bottomSet || mar.leftSet || mar.rightSet {
		tPt, rPt, bPt, lPt := 4.5, 7.5, 4.5, 7.5
		if mar.topSet {
			tPt = mar.topPt
		}
		if mar.rightSet {
			rPt = mar.rightPt
		}
		if mar.bottomSet {
			bPt = mar.bottomPt
		}
		if mar.leftSet {
			lPt = mar.leftPt
		}
		parts = append(parts, fmt.Sprintf("padding:%.1fpt %.1fpt %.1fpt %.1fpt", tPt, rPt, bPt, lPt))
	}
	if hasExplicitBorders {
		topB := resolveCellEdgeBorder(cell.borders.top, tblBorders.top, tblBorders.insideH, isTopRow)
		botB := resolveCellEdgeBorder(cell.borders.bottom, tblBorders.bottom, tblBorders.insideH, isBottomRow)
		leftB := resolveCellEdgeBorder(cell.borders.left, tblBorders.left, tblBorders.insideV, isLeftCol)
		rightB := resolveCellEdgeBorder(cell.borders.right, tblBorders.right, tblBorders.insideV, isRightCol)
		if v := topB.cssValue(); v != "" {
			parts = append(parts, "border-top:"+v)
		}
		if v := botB.cssValue(); v != "" {
			parts = append(parts, "border-bottom:"+v)
		}
		if v := leftB.cssValue(); v != "" {
			parts = append(parts, "border-left:"+v)
		}
		if v := rightB.cssValue(); v != "" {
			parts = append(parts, "border-right:"+v)
		}
	}
	return strings.Join(parts, ";")
}

func resolveCellEdgeBorder(cellEdge, outerEdge, innerEdge wordBorder, isOuter bool) wordBorder {
	if cellEdge.set {
		return cellEdge
	}
	if isOuter && outerEdge.set {
		return outerEdge
	}
	if !isOuter && innerEdge.set {
		return innerEdge
	}
	return wordBorder{}
}

func skipXMLElement(dec *xml.Decoder, localName string) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == localName {
				depth++
			}
		case xml.EndElement:
			if t.Name.Local == localName {
				depth--
			}
		}
	}
	return nil
}

func wordThemeOf(sheet *wordStyleSheet) ooxmlThemeColors {
	if sheet == nil {
		return newDefaultThemeColors()
	}
	return sheet.theme
}

// ppt_drawing.go 解析 DrawingML 坐标变换、填充、描边、颜色修饰、富文本段落与表格数据结构。
package documents

import (
	"encoding/xml"
	"fmt"
	"strings"
)

const (
	maxPPTTableRows = 128
	maxPPTTableCols = 32
)

type pptParseEnv struct {
	theme   ooxmlThemeColors
	clrMap  map[string]string
	baseDir string
	rels    map[string]ooxmlRel
}

type pptRect struct {
	valid        bool
	x, y, cx, cy float64
	rotDeg       float64
	flipH, flipV bool
}

type pptGradStop struct {
	posPct float64
	color  string
}

type pptFill struct {
	kind       string // "" | "unset" | "none" | "solid" | "grad" | "image"
	color      string
	gradient   string
	imgBaseDir string
	imgRels    map[string]ooxmlRel
	imgEmbed   string
}

type pptStroke struct {
	none    bool
	widthPt float64
	color   string
	dash    string
}

type pptTextRun struct {
	text                            string
	bold, italic, underline, strike bool
	fontSizePt                      float64
	color, fontFamily, href         string
	isBreak                         bool
}

type pptTextPara struct {
	align                       string
	level                       int
	bullet                      string
	autoNumType                 string
	autoNumStart                int
	noBullet                    bool
	spaceBeforePt, spaceAfterPt float64
	runs                        []pptTextRun
}

type pptTableCell struct {
	gridSpan, rowSpan          int
	hMerge, vMerge             bool
	fill, vAlign               string
	bTop, bBottom, bLeft, bRgt string
	paras                      []pptTextPara
}

type pptTable struct {
	colWidths []float64
	rows      [][]pptTableCell
}

func (st pptStroke) cssBorder() string {
	if st.none {
		return "none"
	}
	if st.color == "" {
		return ""
	}
	w := max(st.widthPt, 1.0)
	dash := st.dash
	if dash == "" {
		dash = "solid"
	}
	return fmt.Sprintf("%.1fpx %s %s", clampFloat(w*1.333, 1.0, 8.0), dash, st.color)
}

func parseDrawingParagraph(dec *xml.Decoder, env pptParseEnv) pptTextPara {
	var p pptTextPara
	inPPr, inSpcBef, inSpcAft := false, false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "pPr":
				inPPr = true
				if al := mapDrawingAlignCSS(attrVal(t.Attr, "algn")); al != "" {
					p.align = al
				}
				if lv, ok := parseIntAttr(t.Attr, "lvl"); ok && lv >= 0 && lv <= 8 {
					p.level = lv
				}
			case "buNone":
				if inPPr {
					p.noBullet = true
				}
			case "buChar":
				if inPPr {
					p.bullet = attrVal(t.Attr, "char")
				}
			case "buAutoNum":
				if inPPr {
					p.autoNumType = attrVal(t.Attr, "type")
					if p.autoNumType == "" {
						p.autoNumType = "arabicPeriod"
					}
					if st, ok := parseIntAttr(t.Attr, "startAt"); ok && st > 0 {
						p.autoNumStart = st
					}
				}
			case "spcBef":
				inSpcBef = inPPr
			case "spcAft":
				inSpcAft = inPPr
			case "spcPts":
				if v, ok := parseIntAttr(t.Attr, "val"); ok && v >= 0 {
					if inSpcBef {
						p.spaceBeforePt = float64(v) / 100.0
					} else if inSpcAft {
						p.spaceAfterPt = float64(v) / 100.0
					}
				}
			case "r", "fld":
				p.runs = append(p.runs, parseDrawingRun(dec, t.Name.Local, env))
			case "br":
				p.runs = append(p.runs, pptTextRun{isBreak: true})
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "spcBef":
				inSpcBef = false
			case "spcAft":
				inSpcAft = false
			case "pPr":
				inPPr = false
			case "p":
				return p
			}
		}
	}
	return p
}

func parseDrawingRun(dec *xml.Decoder, endTag string, env pptParseEnv) pptTextRun {
	var r pptTextRun
	inRPr, inT := false, false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = true
				applyDrawingRunProps(&r, t.Attr)
			case "solidFill":
				if inRPr {
					if f := parseDrawingSolidFill(dec, env); f.kind == "solid" {
						r.color = f.color
					}
				}
			case "latin", "ea":
				if inRPr && r.fontFamily == "" {
					if name := sanitizeCSSFontName(attrVal(t.Attr, "typeface")); name != "" {
						r.fontFamily = name
					}
				}
			case "hlinkClick":
				if inRPr {
					if rel, ok := env.rels[attrVal(t.Attr, "id")]; ok {
						r.href = safeHyperlink(rel.Target)
					}
				}
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPr":
				inRPr = false
			case "t":
				inT = false
			case endTag:
				r.text = buf.String()
				return r
			}
		case xml.CharData:
			if inT {
				buf.Write(t)
			}
		}
	}
	r.text = buf.String()
	return r
}

func applyDrawingRunProps(r *pptTextRun, attrs []xml.Attr) {
	if b := attrVal(attrs, "b"); b == "1" || strings.EqualFold(b, "true") {
		r.bold = true
	}
	if it := attrVal(attrs, "i"); it == "1" || strings.EqualFold(it, "true") {
		r.italic = true
	}
	if u := strings.ToLower(attrVal(attrs, "u")); u != "" && u != "none" {
		r.underline = true
	}
	if st := strings.ToLower(attrVal(attrs, "strike")); st != "" && st != "nostrike" {
		r.strike = true
	}
	if sz, ok := parseIntAttr(attrs, "sz"); ok && sz > 0 {
		r.fontSizePt = float64(sz) / 100.0
	}
}

func parsePPTTable(dec *xml.Decoder, env pptParseEnv) *pptTable {
	tbl := &pptTable{}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "gridCol":
				if w, ok := parseInt64Attr(t.Attr, "w"); ok && w > 0 && len(tbl.colWidths) < maxPPTTableCols {
					tbl.colWidths = append(tbl.colWidths, float64(w))
				}
			case "tr":
				if len(tbl.rows) < maxPPTTableRows {
					tbl.rows = append(tbl.rows, parsePPTTableRow(dec, env))
				} else {
					_ = skipXMLElement(dec, "tr") // 超过幻灯片表格行数上限，跳过尾部行防膨胀
				}
			}
		case xml.EndElement:
			if t.Name.Local == "tbl" {
				return tbl
			}
		}
	}
	return tbl
}

func parsePPTTableRow(dec *xml.Decoder, env pptParseEnv) []pptTableCell {
	var cells []pptTableCell
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "tc" && len(cells) < maxPPTTableCols {
				cells = append(cells, parsePPTTableCell(dec, t.Attr, env))
			}
		case xml.EndElement:
			if t.Name.Local == "tr" {
				return cells
			}
		}
	}
	return cells
}

func parsePPTTableCell(dec *xml.Decoder, attrs []xml.Attr, env pptParseEnv) pptTableCell {
	cell := pptTableCell{gridSpan: 1, rowSpan: 1}
	if gs, ok := parseIntAttr(attrs, "gridSpan"); ok && gs > 1 {
		cell.gridSpan = min(gs, maxPPTTableCols)
	}
	if rs, ok := parseIntAttr(attrs, "rowSpan"); ok && rs > 1 {
		cell.rowSpan = min(rs, maxPPTTableRows)
	}
	if hm := attrVal(attrs, "hMerge"); hm == "1" || strings.EqualFold(hm, "true") {
		cell.hMerge = true
	}
	if vm := attrVal(attrs, "vMerge"); vm == "1" || strings.EqualFold(vm, "true") {
		cell.vMerge = true
	}
	inTcPr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tcPr":
				inTcPr = true
				switch strings.ToLower(attrVal(t.Attr, "anchor")) {
				case "ctr":
					cell.vAlign = "middle"
				case "b":
					cell.vAlign = "bottom"
				}
			case "solidFill":
				if inTcPr {
					if f := parseDrawingSolidFill(dec, env); f.kind == "solid" {
						cell.fill = f.color
					}
				}
			case "lnT", "lnB", "lnL", "lnR":
				if inTcPr {
					css := parseDrawingLineNamed(dec, t.Name.Local, t.Attr, env).cssBorder()
					switch t.Name.Local {
					case "lnT":
						cell.bTop = css
					case "lnB":
						cell.bBottom = css
					case "lnL":
						cell.bLeft = css
					case "lnR":
						cell.bRgt = css
					}
				}
			case "p":
				cell.paras = append(cell.paras, parseDrawingParagraph(dec, env))
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "tcPr":
				inTcPr = false
			case "tc":
				return cell
			}
		}
	}
	return cell
}

func parseDrawingXfrm(dec *xml.Decoder, attrs []xml.Attr) pptRect {
	var r pptRect
	r.rotDeg, r.flipH, r.flipV = parseXfrmTransformAttrs(attrs)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "off":
				if x, ok := parseInt64Attr(t.Attr, "x"); ok {
					r.x = float64(x)
				}
				if y, ok := parseInt64Attr(t.Attr, "y"); ok {
					r.y = float64(y)
				}
			case "ext":
				if cx, ok := parseInt64Attr(t.Attr, "cx"); ok && cx >= 0 {
					r.cx = float64(cx)
				}
				if cy, ok := parseInt64Attr(t.Attr, "cy"); ok && cy >= 0 {
					r.cy = float64(cy)
				}
				r.valid = r.cx > 0 || r.cy > 0
			}
		case xml.EndElement:
			if t.Name.Local == "xfrm" {
				return r
			}
		}
	}
	return r
}

func parseXfrmTransformAttrs(attrs []xml.Attr) (rotDeg float64, flipH, flipV bool) {
	if rot, ok := parseInt64Attr(attrs, "rot"); ok && rot != 0 {
		rotDeg = float64(rot) / 60000.0
	}
	if v := attrVal(attrs, "flipH"); v == "1" || strings.EqualFold(v, "true") {
		flipH = true
	}
	if v := attrVal(attrs, "flipV"); v == "1" || strings.EqualFold(v, "true") {
		flipV = true
	}
	return rotDeg, flipH, flipV
}

func parseDrawingSolidFill(dec *xml.Decoder, env pptParseEnv) pptFill {
	var f pptFill
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "srgbClr" || t.Name.Local == "schemeClr" || t.Name.Local == "sysClr" {
				if col := parseDrawingColorElement(dec, t, env.theme, env.clrMap); col != "" {
					f = pptFill{kind: "solid", color: col}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "solidFill" {
				return f
			}
		}
	}
	return f
}

func parseDrawingGradFill(dec *xml.Decoder, env pptParseEnv) (pptFill, string) {
	var (
		stops    []pptGradStop
		ang      int64 = 5400000 // 默认 90deg（自上而下）
		curPos   float64
		inGS     bool
		firstHex string
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "gs":
				inGS, curPos = true, 0
				if p, ok := parseDrawingPercent(attrVal(t.Attr, "pos")); ok {
					curPos = p * 100.0
				}
			case "lin":
				if a, ok := parseInt64Attr(t.Attr, "ang"); ok {
					ang = a
				}
			case "srgbClr", "schemeClr", "sysClr":
				if inGS {
					if col := parseDrawingColorElement(dec, t, env.theme, env.clrMap); col != "" {
						if firstHex == "" {
							firstHex = col
						}
						stops = append(stops, pptGradStop{posPct: curPos, color: col})
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "gs":
				inGS = false
			case "gradFill":
				grad := buildCSSLinearGradient(ang, stops)
				if grad == "" {
					return pptFill{}, ""
				}
				return pptFill{kind: "grad", gradient: grad}, firstHex
			}
		}
	}
	return pptFill{}, ""
}

func parseDrawingBlipFill(dec *xml.Decoder) string {
	embed := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "blip" && embed == "" {
				embed = attrVal(t.Attr, "embed")
			}
		case xml.EndElement:
			if t.Name.Local == "blipFill" {
				return embed
			}
		}
	}
	return embed
}

func parseDrawingLine(dec *xml.Decoder, attrs []xml.Attr, env pptParseEnv) pptStroke {
	return parseDrawingLineNamed(dec, "ln", attrs, env)
}

func parseDrawingLineNamed(dec *xml.Decoder, endTag string, attrs []xml.Attr, env pptParseEnv) pptStroke {
	st := pptStroke{widthPt: 1.0, dash: "solid"}
	if w, ok := parseInt64Attr(attrs, "w"); ok && w > 0 {
		st.widthPt = clampFloat(float64(w)/12700.0, 0.75, 8.0)
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "noFill":
				st.none = true
			case "solidFill":
				if f := parseDrawingSolidFill(dec, env); f.kind == "solid" {
					st.color = f.color
				}
			case "prstDash":
				v := strings.ToLower(attrVal(t.Attr, "val"))
				if strings.Contains(v, "dot") && !strings.Contains(v, "dash") {
					st.dash = "dotted"
				} else if strings.Contains(v, "dash") {
					st.dash = "dashed"
				}
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return st
			}
		}
	}
	return st
}

func parseDrawingFirstColorIn(dec *xml.Decoder, endTag string, env pptParseEnv) string {
	col := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if col == "" && (t.Name.Local == "srgbClr" || t.Name.Local == "schemeClr" || t.Name.Local == "sysClr") {
				col = parseDrawingColorElement(dec, t, env.theme, env.clrMap)
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return col
			}
		}
	}
	return col
}

func parseDrawingColorElement(dec *xml.Decoder, start xml.StartElement, th ooxmlThemeColors, clrMap map[string]string) string {
	var baseHex string
	switch start.Name.Local {
	case "srgbClr":
		baseHex = normalizeHexRGB(attrVal(start.Attr, "val"))
	case "schemeClr":
		baseHex = th.resolve(attrVal(start.Attr, "val"), clrMap)
	case "sysClr":
		baseHex = normalizeHexRGB(attrVal(start.Attr, "lastClr"))
	}
	var mod colorModSpec
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if p, ok := parseDrawingPercent(attrVal(t.Attr, "val")); ok {
				switch t.Name.Local {
				case "tint":
					mod.hasTint, mod.tint = true, p
				case "shade":
					mod.hasShade, mod.shade = true, p
				case "lumMod":
					mod.hasLumMod, mod.lumMod = true, p
				case "lumOff":
					mod.hasLumOff, mod.lumOff = true, p
				case "alpha":
					mod.hasAlpha, mod.alpha = true, p
				}
			}
		case xml.EndElement:
			if t.Name.Local == start.Name.Local {
				if baseHex == "" {
					return ""
				}
				return formatDrawingColor(baseHex, mod)
			}
		}
	}
	if baseHex == "" {
		return ""
	}
	return formatDrawingColor(baseHex, mod)
}

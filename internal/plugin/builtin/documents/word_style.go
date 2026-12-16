// word_style.go 解析 DOCX 的 theme1.xml、styles.xml 样式继承链与 numbering.xml 列表定义，提供安全的段落/字符/边框样式求值。
package documents

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
)

type wordBorder struct {
	set     bool
	none    bool
	style   string
	widthPx float64
	color   string
}

type wordBorders struct {
	top     wordBorder
	bottom  wordBorder
	left    wordBorder
	right   wordBorder
	insideH wordBorder
	insideV wordBorder
}

func (b wordBorders) hasAny() bool {
	return b.top.set || b.bottom.set || b.left.set || b.right.set || b.insideH.set || b.insideV.set
}

func mergeWordBorder(dst *wordBorder, src wordBorder) {
	if src.set {
		*dst = src
	}
}

func (b wordBorders) mergeOver(base wordBorders) wordBorders {
	out := base
	mergeWordBorder(&out.top, b.top)
	mergeWordBorder(&out.bottom, b.bottom)
	mergeWordBorder(&out.left, b.left)
	mergeWordBorder(&out.right, b.right)
	mergeWordBorder(&out.insideH, b.insideH)
	mergeWordBorder(&out.insideV, b.insideV)
	return out
}

func (b wordBorder) cssValue() string {
	if !b.set {
		return ""
	}
	if b.none {
		return "none"
	}
	style := b.style
	if style == "" {
		style = "solid"
	}
	w := max(b.widthPx, 1.0)
	if style == "double" && w < 3 {
		w = 3
	}
	col := b.color
	if col == "" {
		col = "#9AA3B2"
	}
	return fmt.Sprintf("%.1fpx %s %s", w, style, col)
}

type wordRunStyle struct {
	bold, boldSet           bool
	italic, italicSet       bool
	underline, underlineSet bool
	strike, strikeSet       bool
	color                   string
	bgColor                 string
	fontSizePt              float64
	fontFamily              string
	vertAlign               string // "superscript" | "subscript"
}

func mergeOptBool(dstSet, dstVal *bool, srcSet, srcVal bool) {
	if srcSet {
		*dstSet, *dstVal = true, srcVal
	}
}

func (r wordRunStyle) mergeOver(base wordRunStyle) wordRunStyle {
	out := base
	mergeOptBool(&out.boldSet, &out.bold, r.boldSet, r.bold)
	mergeOptBool(&out.italicSet, &out.italic, r.italicSet, r.italic)
	mergeOptBool(&out.underlineSet, &out.underline, r.underlineSet, r.underline)
	mergeOptBool(&out.strikeSet, &out.strike, r.strikeSet, r.strike)
	if r.color != "" {
		out.color = r.color
	}
	if r.bgColor != "" {
		out.bgColor = r.bgColor
	}
	if r.fontSizePt > 0 {
		out.fontSizePt = r.fontSizePt
	}
	if r.fontFamily != "" {
		out.fontFamily = r.fontFamily
	}
	if r.vertAlign != "" {
		out.vertAlign = r.vertAlign
	}
	return out
}

func (r wordRunStyle) cssStyle() string {
	var parts []string
	if r.color != "" {
		parts = append(parts, "color:"+r.color)
	}
	if r.bgColor != "" {
		parts = append(parts, "background-color:"+r.bgColor)
	}
	if r.fontSizePt > 0 {
		parts = append(parts, fmt.Sprintf("font-size:%.1fpt", clampFloat(r.fontSizePt, 6, 72)))
	}
	if r.fontFamily != "" {
		parts = append(parts, "font-family:'"+r.fontFamily+"',-apple-system,BlinkMacSystemFont,\"PingFang SC\",\"Microsoft YaHei\",sans-serif")
	}
	return strings.Join(parts, ";")
}

type wordParaStyle struct {
	align           string
	spaceBeforeSet  bool
	spaceBeforePt   float64
	spaceAfterSet   bool
	spaceAfterPt    float64
	lineHeight      float64
	indentLeftSet   bool
	indentLeftPt    float64
	indentRightSet  bool
	indentRightPt   float64
	firstLineSet    bool
	firstLinePt     float64
	bgColor         string
	borders         wordBorders
	pageBreakBefore bool
	headingTag      string
	hasList         bool
	listNumID       string
	listLevel       int
	run             wordRunStyle
}

func (p wordParaStyle) mergeOver(base wordParaStyle) wordParaStyle {
	out := base
	if p.align != "" {
		out.align = p.align
	}
	mergeOptFloat(&out.spaceBeforeSet, &out.spaceBeforePt, p.spaceBeforeSet, p.spaceBeforePt)
	mergeOptFloat(&out.spaceAfterSet, &out.spaceAfterPt, p.spaceAfterSet, p.spaceAfterPt)
	mergeOptFloat(&out.indentLeftSet, &out.indentLeftPt, p.indentLeftSet, p.indentLeftPt)
	mergeOptFloat(&out.indentRightSet, &out.indentRightPt, p.indentRightSet, p.indentRightPt)
	mergeOptFloat(&out.firstLineSet, &out.firstLinePt, p.firstLineSet, p.firstLinePt)
	if p.lineHeight > 0 {
		out.lineHeight = p.lineHeight
	}
	if p.bgColor != "" {
		out.bgColor = p.bgColor
	}
	out.borders = p.borders.mergeOver(out.borders)
	if p.pageBreakBefore {
		out.pageBreakBefore = true
	}
	if p.headingTag != "" {
		out.headingTag = p.headingTag
	}
	if p.hasList {
		out.hasList = true
		if p.listNumID != "" {
			out.listNumID = p.listNumID
		}
		out.listLevel = p.listLevel
	}
	out.run = p.run.mergeOver(out.run)
	return out
}

func (p wordParaStyle) cssStyle(skipDocDefaultSpacing bool) string {
	var parts []string
	if p.align != "" && p.align != "left" {
		parts = append(parts, "text-align:"+p.align)
	}
	if !skipDocDefaultSpacing {
		if p.spaceBeforeSet && p.spaceBeforePt >= 0 {
			parts = append(parts, fmt.Sprintf("margin-top:%.1fpt", clampFloat(p.spaceBeforePt, 0, 72)))
		}
		if p.spaceAfterSet && p.spaceAfterPt >= 0 {
			parts = append(parts, fmt.Sprintf("margin-bottom:%.1fpt", clampFloat(p.spaceAfterPt, 0, 72)))
		}
		if p.lineHeight > 0 {
			parts = append(parts, fmt.Sprintf("line-height:%.2f", clampFloat(p.lineHeight, 1.0, 3.0)))
		}
	}
	if p.indentLeftSet && p.indentLeftPt > 0 {
		parts = append(parts, fmt.Sprintf("margin-left:%.1fpt", clampFloat(p.indentLeftPt, 0, 240)))
	}
	if p.indentRightSet && p.indentRightPt > 0 {
		parts = append(parts, fmt.Sprintf("margin-right:%.1fpt", clampFloat(p.indentRightPt, 0, 240)))
	}
	if p.firstLineSet && p.firstLinePt != 0 {
		parts = append(parts, fmt.Sprintf("text-indent:%.1fpt", clampFloat(p.firstLinePt, -72, 120)))
	}
	if p.bgColor != "" {
		parts = append(parts, "background-color:"+p.bgColor, "padding:4px 8px", "border-radius:3px")
	}
	appendBorderProp := func(prop, padProp, padVal string, b wordBorder) {
		if v := b.cssValue(); v != "" {
			parts = append(parts, prop+":"+v, padProp+":"+padVal)
		}
	}
	appendBorderProp("border-top", "padding-top", "4px", p.borders.top)
	appendBorderProp("border-bottom", "padding-bottom", "4px", p.borders.bottom)
	appendBorderProp("border-left", "padding-left", "8px", p.borders.left)
	appendBorderProp("border-right", "padding-right", "8px", p.borders.right)
	return strings.Join(parts, ";")
}

type wordTableStyle struct {
	borders  wordBorders
	cellFill string
	cellMar  wordCellMargin
}

type wordStyleDef struct {
	id, kind, name, basedOn string
	para                    wordParaStyle
	run                     wordRunStyle
	tbl                     wordTableStyle
}

type wordListLevel struct {
	numFmt  string
	lvlText string
	start   int
}

type wordStyleSheet struct {
	theme       ooxmlThemeColors
	defaultRun  wordRunStyle
	styles      map[string]*wordStyleDef
	listFormats map[string]map[int]wordListLevel
	listCounter map[string]int
}

func loadWordStyleSheet(za *zipArchive) *wordStyleSheet {
	sheet := &wordStyleSheet{
		theme:       parseOOXMLThemeColors(za, "word/theme/theme1.xml"),
		styles:      make(map[string]*wordStyleDef),
		listFormats: make(map[string]map[int]wordListLevel),
		listCounter: make(map[string]int),
	}
	if za == nil {
		return sheet
	}
	if data, err := za.readEntry("word/styles.xml", 4*1024*1024); err == nil {
		sheet.parseStylesXML(data)
	}
	if data, err := za.readEntry("word/numbering.xml", 2*1024*1024); err == nil {
		sheet.parseNumberingXML(data)
	}
	return sheet
}

func (s *wordStyleSheet) parseStylesXML(data []byte) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		cur                                     *wordStyleDef
		inDefRun, inPPr, inRPr, inTblPr, inTcPr bool
		inTblBdr, inPBdr, inTblMar              bool
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "rPrDefault":
				inDefRun = true
			case "style":
				if id := attrVal(t.Attr, "styleId"); id != "" {
					cur = &wordStyleDef{id: id, kind: strings.ToLower(attrVal(t.Attr, "type"))}
				}
			case "name":
				if cur != nil {
					cur.name = attrVal(t.Attr, "val")
					if tag := headingTagFromWordStyle(cur.name); tag != "" && cur.para.headingTag == "" {
						cur.para.headingTag = tag
					}
				}
			case "basedOn":
				if cur != nil {
					cur.basedOn = attrVal(t.Attr, "val")
				}
			case "pPr":
				inPPr = cur != nil
			case "rPr":
				inRPr = cur != nil || inDefRun
			case "tblPr":
				inTblPr = cur != nil
			case "tcPr":
				inTcPr = cur != nil
			case "tblBorders":
				inTblBdr = cur != nil && inTblPr
			case "pBdr":
				inPBdr = cur != nil && inPPr
			case "tblCellMar":
				inTblMar = cur != nil && inTblPr
			default:
				s.applyStyleToken(cur, t, inDefRun, inPPr, inRPr, inPBdr, inTblBdr, inTblMar, inTcPr)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPrDefault":
				inDefRun = false
			case "pPr":
				inPPr = false
			case "rPr":
				inRPr = false
			case "tblPr":
				inTblPr = false
			case "tcPr":
				inTcPr = false
			case "tblBorders":
				inTblBdr = false
			case "pBdr":
				inPBdr = false
			case "tblCellMar":
				inTblMar = false
			case "style":
				if cur != nil {
					if tag := headingTagFromWordStyle(cur.id); tag != "" && cur.para.headingTag == "" {
						cur.para.headingTag = tag
					}
					s.styles[cur.id] = cur
					cur = nil
				}
			}
		}
	}
}

func (s *wordStyleSheet) applyStyleToken(
	cur *wordStyleDef,
	t xml.StartElement,
	inDefRun, inPPr, inRPr, inPBdr, inTblBdr, inTblMar, inTcPr bool,
) {
	switch {
	case inRPr && cur != nil:
		applyWordRunPropToken(&cur.run, t, s.theme)
		cur.para.run = cur.run
	case inRPr && inDefRun:
		applyWordRunPropToken(&s.defaultRun, t, s.theme)
	case cur != nil && inPBdr:
		applyWordBorderSide(&cur.para.borders, t.Name.Local, t.Attr, s.theme)
	case cur != nil && inPPr:
		applyWordParaPropToken(&cur.para, t, s.theme)
	case cur != nil && inTblBdr:
		applyWordBorderSide(&cur.tbl.borders, t.Name.Local, t.Attr, s.theme)
	case cur != nil && inTblMar:
		applyWordCellMarginSide(&cur.tbl.cellMar, t.Name.Local, t.Attr)
	case cur != nil && inTcPr && t.Name.Local == "shd":
		if fill := parseWordShading(t.Attr, s.theme); fill != "" {
			cur.tbl.cellFill = fill
		}
	}
}

func (s *wordStyleSheet) resolveParaStyle(styleID string) wordParaStyle {
	chain := s.styleChain(styleID)
	var out wordParaStyle
	for i := len(chain) - 1; i >= 0; i-- {
		out = chain[i].para.mergeOver(out)
	}
	return out
}

func (s *wordStyleSheet) resolveRunStyle(styleID string) wordRunStyle {
	chain := s.styleChain(styleID)
	var out wordRunStyle
	for i := len(chain) - 1; i >= 0; i-- {
		out = chain[i].run.mergeOver(out)
	}
	return out
}

func (s *wordStyleSheet) resolveTableStyle(styleID string) wordTableStyle {
	chain := s.styleChain(styleID)
	var out wordTableStyle
	for i := len(chain) - 1; i >= 0; i-- {
		def := chain[i].tbl
		out.borders = def.borders.mergeOver(out.borders)
		if def.cellFill != "" {
			out.cellFill = def.cellFill
		}
		out.cellMar = def.cellMar.mergeOver(out.cellMar)
	}
	return out
}

func (s *wordStyleSheet) styleChain(styleID string) []*wordStyleDef {
	if s == nil || styleID == "" {
		return nil
	}
	var chain []*wordStyleDef
	visited := map[string]bool{}
	curID := styleID
	for len(chain) < 12 && curID != "" && !visited[curID] {
		visited[curID] = true
		def := s.styles[curID]
		if def == nil {
			break
		}
		chain = append(chain, def)
		curID = def.basedOn
	}
	return chain
}

func applyWordParaPropToken(p *wordParaStyle, t xml.StartElement, th ooxmlThemeColors) {
	switch t.Name.Local {
	case "jc":
		if al := mapWordAlignCSS(attrVal(t.Attr, "val")); al != "" {
			p.align = al
		}
	case "spacing":
		if v, ok := parseIntAttr(t.Attr, "before"); ok && v >= 0 {
			p.spaceBeforeSet, p.spaceBeforePt = true, float64(v)/20.0
		}
		if v, ok := parseIntAttr(t.Attr, "after"); ok && v >= 0 {
			p.spaceAfterSet, p.spaceAfterPt = true, float64(v)/20.0
		}
		if v, ok := parseIntAttr(t.Attr, "line"); ok && v > 0 {
			rule := strings.ToLower(attrVal(t.Attr, "lineRule"))
			if rule == "" || rule == "auto" {
				p.lineHeight = float64(v) / 240.0
			}
		}
	case "ind":
		if v, ok := parseIntAttr(t.Attr, "left"); ok {
			p.indentLeftSet, p.indentLeftPt = true, float64(v)/20.0
		} else if v, ok := parseIntAttr(t.Attr, "start"); ok {
			p.indentLeftSet, p.indentLeftPt = true, float64(v)/20.0
		}
		if v, ok := parseIntAttr(t.Attr, "right"); ok {
			p.indentRightSet, p.indentRightPt = true, float64(v)/20.0
		} else if v, ok := parseIntAttr(t.Attr, "end"); ok {
			p.indentRightSet, p.indentRightPt = true, float64(v)/20.0
		}
		if v, ok := parseIntAttr(t.Attr, "firstLine"); ok {
			p.firstLineSet, p.firstLinePt = true, float64(v)/20.0
		} else if v, ok := parseIntAttr(t.Attr, "hanging"); ok && v > 0 {
			p.firstLineSet, p.firstLinePt = true, -float64(v)/20.0
		}
	case "shd":
		if fill := parseWordShading(t.Attr, th); fill != "" {
			p.bgColor = fill
		}
	case "pageBreakBefore":
		if !isOOXMLOff(t.Attr) {
			p.pageBreakBefore = true
		}
	case "outlineLvl":
		if lv, ok := parseIntAttr(t.Attr, "val"); ok && lv >= 0 && lv <= 3 && p.headingTag == "" {
			p.headingTag = fmt.Sprintf("h%d", lv+1)
		}
	}
}

func applyWordRunPropToken(r *wordRunStyle, t xml.StartElement, th ooxmlThemeColors) {
	switch t.Name.Local {
	case "b":
		r.boldSet, r.bold = true, !isOOXMLOff(t.Attr)
	case "i":
		r.italicSet, r.italic = true, !isOOXMLOff(t.Attr)
	case "u":
		r.underlineSet, r.underline = true, !isOOXMLNone(t.Attr) && !isOOXMLOff(t.Attr)
	case "strike", "dstrike":
		r.strikeSet, r.strike = true, !isOOXMLOff(t.Attr)
	case "color":
		if col := parseWordColor(t.Attr, th); col != "" {
			r.color = col
		}
	case "highlight":
		if bg := mapWordHighlightCSS(attrVal(t.Attr, "val")); bg != "" {
			r.bgColor = bg
		}
	case "shd":
		if bg := parseWordShading(t.Attr, th); bg != "" {
			r.bgColor = bg
		}
	case "sz":
		if halfPt, ok := parseIntAttr(t.Attr, "val"); ok && halfPt > 0 {
			r.fontSizePt = float64(halfPt) / 2.0
		}
	case "rFonts":
		for _, k := range []string{"eastAsia", "ascii", "hAnsi"} {
			if name := sanitizeCSSFontName(attrVal(t.Attr, k)); name != "" {
				r.fontFamily = name
				break
			}
		}
	case "vertAlign":
		switch strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val"))) {
		case "superscript":
			r.vertAlign = "superscript"
		case "subscript":
			r.vertAlign = "subscript"
		}
	}
}

func parseWordColor(attrs []xml.Attr, th ooxmlThemeColors) string {
	if hex := normalizeHexRGB(attrVal(attrs, "val")); hex != "" {
		return "#" + hex
	}
	if themeName := strings.TrimSpace(attrVal(attrs, "themeColor")); themeName != "" {
		if base := th.resolve(themeName, nil); base != "" {
			return applyWordTintShade(base, attrVal(attrs, "themeTint"), attrVal(attrs, "themeShade"))
		}
	}
	return ""
}

func parseWordShading(attrs []xml.Attr, th ooxmlThemeColors) string {
	val := strings.ToLower(strings.TrimSpace(attrVal(attrs, "val")))
	if val == "nil" {
		return ""
	}
	if hex := normalizeHexRGB(attrVal(attrs, "fill")); hex != "" {
		return "#" + hex
	}
	if tf := strings.TrimSpace(attrVal(attrs, "themeFill")); tf != "" {
		if base := th.resolve(tf, nil); base != "" {
			return applyWordTintShade(base, attrVal(attrs, "themeFillTint"), attrVal(attrs, "themeFillShade"))
		}
	}
	if val == "solid" {
		if hex := normalizeHexRGB(attrVal(attrs, "color")); hex != "" {
			return "#" + hex
		}
	}
	return ""
}

func applyWordBorderSide(b *wordBorders, local string, attrs []xml.Attr, th ooxmlThemeColors) {
	side := parseWordBorder(attrs, th)
	if !side.set {
		return
	}
	switch local {
	case "top":
		b.top = side
	case "bottom":
		b.bottom = side
	case "left", "start":
		b.left = side
	case "right", "end":
		b.right = side
	case "insideH":
		b.insideH = side
	case "insideV":
		b.insideV = side
	}
}

func parseWordBorder(attrs []xml.Attr, th ooxmlThemeColors) wordBorder {
	val := strings.ToLower(strings.TrimSpace(attrVal(attrs, "val")))
	if val == "" {
		return wordBorder{}
	}
	if val == "none" || val == "nil" {
		return wordBorder{set: true, none: true}
	}
	cssStyle := "solid"
	switch {
	case strings.Contains(val, "dash"):
		cssStyle = "dashed"
	case strings.Contains(val, "dot"):
		cssStyle = "dotted"
	case val == "double" || val == "triple":
		cssStyle = "double"
	}
	widthPx := 1.0
	if sz, ok := parseIntAttr(attrs, "sz"); ok && sz > 0 {
		// WordprocessingML 边框 sz 单位为 1/8 pt（约 0.167 px）。
		widthPx = clampFloat(float64(sz)/6.0, 1.0, 6.0)
	}
	col := ""
	if hex := normalizeHexRGB(attrVal(attrs, "color")); hex != "" {
		col = "#" + hex
	} else if tc := attrVal(attrs, "themeColor"); tc != "" {
		if base := th.resolve(tc, nil); base != "" {
			col = applyWordTintShade(base, attrVal(attrs, "themeTint"), attrVal(attrs, "themeShade"))
		}
	}
	return wordBorder{set: true, style: cssStyle, widthPx: widthPx, color: col}
}

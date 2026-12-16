// ppt_render.go 将解析后的 PPT 形状、图片、连接线、文本段落与表格渲染为响应式百分比定位与 cqw 缩放的安全 HTML。
package documents

import (
	"fmt"
	"html"
	"strings"
)

// renderPPTShapeHTML 将单个幻灯片元素渲染为绝对定位或流式安全 HTML，必要时继承版式/母版占位符坐标。
func renderPPTShapeHTML(st *htmlRenderState, deck *pptDeckContext, layout *pptLayoutInfo, sh pptShape, lazyImg, darkBG bool) string {
	if !sh.rect.valid && (sh.phType != "" || sh.phIdx != "") {
		if ph, ok := layout.lookupPlaceholder(sh.phType, sh.phIdx); ok {
			if ph.rect.valid {
				sh.rect = ph.rect
			}
			if sh.fill.kind == "" && ph.fill.kind != "" {
				sh.fill = ph.fill
			}
			if sh.stroke.color == "" && !sh.stroke.none && ph.stroke.color != "" {
				sh.stroke = ph.stroke
			}
			if sh.vAlign == "" && ph.vAlign != "" {
				sh.vAlign = ph.vAlign
			}
		}
	}
	switch sh.kind {
	case "pic":
		return renderPPTPicHTML(st, deck, sh, lazyImg)
	case "table":
		return renderPPTTableHTML(deck, sh, darkBG)
	case "line":
		return renderPPTLineHTML(deck, sh)
	default:
		return renderPPTTextShapeHTML(st, deck, layout, sh, lazyImg, darkBG)
	}
}

func renderPPTPicHTML(st *htmlRenderState, deck *pptDeckContext, sh pptShape, lazyImg bool) string {
	uri := resolveSafeEmbeddedImageFrom(st, sh.imgBaseDir, sh.imgRels, sh.imgEmbed)
	if uri == "" {
		return ""
	}
	imgAttrs := `decoding="async"`
	if lazyImg {
		imgAttrs = `loading="lazy" decoding="async"`
	}
	if !sh.rect.valid {
		return `<img class="slide-img" ` + imgAttrs + ` src="` + uri + `" alt="">`
	}
	boxStyle := pptBoxPositionCSS(deck, sh.rect)
	if b := sh.stroke.cssBorder(); b != "" && b != "none" {
		boxStyle += ";border:" + b
	}
	if radius := pptGeomRadiusCSS(sh.geom); radius != "" {
		boxStyle += ";border-radius:" + radius
	}
	return `<div class="slide-el slide-pic" style="` + boxStyle + `"><img ` + imgAttrs + ` src="` + uri + `" alt=""></div>`
}

func renderPPTLineHTML(deck *pptDeckContext, sh pptShape) string {
	if !sh.rect.valid || sh.stroke.none {
		return ""
	}
	col := sh.stroke.color
	if col == "" {
		col = sh.styleLine
	}
	if col == "" {
		col = "#94A3B8"
	}
	wPx := clampFloat(sh.stroke.widthPt*1.333, 1.0, 8.0)
	dash := sh.stroke.dash
	if dash == "" {
		dash = "solid"
	}
	pos := pptBoxPositionCSS(deck, sh.rect)
	if sh.rect.cy <= sh.rect.cx {
		return fmt.Sprintf(`<div class="slide-el slide-line" style="%s;height:0;border-top:%.1fpx %s %s"></div>`, pos, wPx, dash, col)
	}
	return fmt.Sprintf(`<div class="slide-el slide-line" style="%s;width:0;border-left:%.1fpx %s %s"></div>`, pos, wPx, dash, col)
}

func renderPPTTextShapeHTML(st *htmlRenderState, deck *pptDeckContext, layout *pptLayoutInfo, sh pptShape, lazyImg, darkBG bool) string {
	defStyle := layout.defaultTextStyleFor(sh.phType)
	if ph, ok := layout.lookupPlaceholder(sh.phType, sh.phIdx); ok {
		if ph.fontSizePt > 0 {
			defStyle.fontSizePt = ph.fontSizePt
		}
		if ph.color != "" {
			defStyle.color = ph.color
		}
		if ph.bold {
			defStyle.bold = true
		}
		if ph.align != "" {
			defStyle.align = ph.align
		}
	}
	if sh.styleFont != "" && defStyle.color == "" {
		defStyle.color = sh.styleFont
	}

	fallbackFill := sh.styleFill
	if sh.isTextBox {
		// PowerPoint 文本框（txBox="1"）默认透明，不回落主题 fillRef。
		fallbackFill = ""
	}
	fillCSS, fillImgURI, shapeDark := resolvePPTFillStyle(st, sh.fill, fallbackFill)
	effectiveDark := darkBG
	if fillCSS != "" {
		effectiveDark = shapeDark
	}
	textHTML := renderPPTParagraphsHTML(deck, sh.paras, defStyle, effectiveDark)
	hasVisualBox := fillCSS != "" || fillImgURI != "" || (!sh.stroke.none && (sh.stroke.color != "" || (!sh.isTextBox && sh.styleLine != "")))
	if textHTML == "" && !hasVisualBox {
		return ""
	}
	if !sh.rect.valid {
		return `<div class="slide-flow-block">` + textHTML + `</div>`
	}

	var styles []string
	styles = append(styles, pptBoxPositionCSS(deck, sh.rect))
	if fillCSS != "" {
		styles = append(styles, "background:"+fillCSS)
	}
	stroke := sh.stroke
	if !stroke.none && stroke.color == "" && !sh.isTextBox && sh.styleLine != "" {
		stroke.color = sh.styleLine
	}
	if b := stroke.cssBorder(); b != "" && b != "none" {
		styles = append(styles, "border:"+b)
	}
	if radius := pptGeomRadiusCSS(sh.geom); radius != "" {
		styles = append(styles, "border-radius:"+radius)
	}
	if sh.vAlign != "" {
		styles = append(styles, "justify-content:"+sh.vAlign)
	}
	if sh.padSet {
		sw := max(deck.slideWidthPt(), 320.0)
		styles = append(styles, fmt.Sprintf(
			"padding:%.2fcqw %.2fcqw %.2fcqw %.2fcqw",
			sh.padT/sw*100.0, sh.padR/sw*100.0, sh.padB/sw*100.0, sh.padL/sw*100.0,
		))
	}
	if effectiveDark {
		styles = append(styles, "color:#F8FAFC")
	}

	var inner strings.Builder
	if fillImgURI != "" {
		attrs := `decoding="async"`
		if lazyImg {
			attrs = `loading="lazy" decoding="async"`
		}
		inner.WriteString(`<img class="slide-shape-bg" ` + attrs + ` src="` + fillImgURI + `" alt="">`)
	}
	if textHTML != "" {
		inner.WriteString(`<div class="slide-tx">` + textHTML + `</div>`)
	}
	return `<div class="slide-el slide-shape" style="` + strings.Join(styles, ";") + `">` + inner.String() + `</div>`
}

func renderPPTParagraphsHTML(deck *pptDeckContext, paras []pptTextPara, def pptTextLevelStyle, darkSurface bool) string {
	var out strings.Builder
	sw := max(deck.slideWidthPt(), 320.0)
	autoSeq := map[int]int{}
	for _, p := range paras {
		line, hasText := renderPPTRunsHTML(p.runs, sw, def, darkSurface)
		if !hasText {
			continue
		}
		var pStyles []string
		align := p.align
		if align == "" {
			align = def.align
		}
		if align != "" && align != "left" {
			pStyles = append(pStyles, "text-align:"+align)
		}
		if p.level > 0 {
			pStyles = append(pStyles, fmt.Sprintf("padding-left:%.2fcqw", float64(min(p.level, 5))*1.8))
		}
		if p.spaceBeforePt > 0 {
			pStyles = append(pStyles, fmt.Sprintf("margin-top:%.2fcqw", clampFloat(p.spaceBeforePt/sw*100.0, 0, 5)))
		}
		if p.spaceAfterPt > 0 {
			pStyles = append(pStyles, fmt.Sprintf("margin-bottom:%.2fcqw", clampFloat(p.spaceAfterPt/sw*100.0, 0, 5)))
		}
		prefix := ""
		if !p.noBullet {
			if p.autoNumType != "" {
				n := autoSeq[p.level]
				if n == 0 {
					n = max(1, p.autoNumStart)
				} else {
					n++
				}
				autoSeq[p.level] = n
				prefix = `<span class="slide-bullet">` + html.EscapeString(formatListOrdinal(p.autoNumType, n)+".") + `</span>`
			} else if p.bullet != "" {
				prefix = `<span class="slide-bullet">` + html.EscapeString(p.bullet) + `</span>`
			}
		}
		if len(pStyles) > 0 {
			out.WriteString(`<p class="slide-p" style="` + strings.Join(pStyles, ";") + `">` + prefix + line + `</p>`)
		} else {
			out.WriteString(`<p class="slide-p">` + prefix + line + `</p>`)
		}
	}
	return out.String()
}

func renderPPTRunsHTML(runs []pptTextRun, sw float64, def pptTextLevelStyle, darkSurface bool) (string, bool) {
	var line strings.Builder
	hasText := false
	for _, r := range runs {
		if r.isBreak {
			line.WriteString("<br>")
			continue
		}
		if r.text == "" {
			continue
		}
		hasText = true
		chunk := html.EscapeString(r.text)
		if r.bold || (def.bold && r.fontSizePt == 0) {
			chunk = "<strong>" + chunk + "</strong>"
		}
		if r.italic {
			chunk = "<em>" + chunk + "</em>"
		}
		if r.underline {
			chunk = "<u>" + chunk + "</u>"
		}
		if r.strike {
			chunk = "<s>" + chunk + "</s>"
		}
		var rStyles []string
		szPt := r.fontSizePt
		if szPt <= 0 {
			szPt = def.fontSizePt
		}
		if szPt > 0 {
			cqw := clampFloat(szPt/sw*100.0, 0.85, 14.0)
			fbPx := clampFloat(szPt*0.85, 10, 44)
			rStyles = append(rStyles, fmt.Sprintf("font-size:%.0fpx;font-size:clamp(8px,%.2fcqw,64px)", fbPx, cqw))
		}
		col := r.color
		if col == "" {
			col = def.color
		}
		if col != "" && !(darkSurface && isColorDark(col) && r.color == "") {
			rStyles = append(rStyles, "color:"+col)
		}
		if r.fontFamily != "" {
			rStyles = append(rStyles, "font-family:'"+r.fontFamily+"',-apple-system,BlinkMacSystemFont,\"PingFang SC\",\"Microsoft YaHei\",sans-serif")
		}
		if len(rStyles) > 0 {
			chunk = `<span style="` + strings.Join(rStyles, ";") + `">` + chunk + `</span>`
		}
		if r.href != "" {
			chunk = `<a href="` + html.EscapeString(r.href) + `">` + chunk + `</a>`
		}
		line.WriteString(chunk)
	}
	return line.String(), hasText
}

func renderPPTTableHTML(deck *pptDeckContext, sh pptShape, darkBG bool) string {
	if sh.table == nil || len(sh.table.rows) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString(`<table class="slide-tbl">`)
	if len(sh.table.colWidths) > 0 {
		total := 0.0
		for _, w := range sh.table.colWidths {
			total += w
		}
		if total > 0 {
			out.WriteString("<colgroup>")
			for _, w := range sh.table.colWidths {
				fmt.Fprintf(&out, `<col style="width:%.2f%%">`, w*100.0/total)
			}
			out.WriteString("</colgroup>")
		}
	}
	out.WriteString("<tbody>")
	defText := pptTextLevelStyle{fontSizePt: 13}
	for _, row := range sh.table.rows {
		out.WriteString("<tr>")
		for _, cell := range row {
			if cell.hMerge || cell.vMerge {
				continue
			}
			var cs []string
			cellDark := darkBG
			if cell.fill != "" {
				cs = append(cs, "background-color:"+cell.fill)
				cellDark = isColorDark(cell.fill)
				if cellDark {
					cs = append(cs, "color:#F8FAFC")
				}
			}
			if cell.vAlign != "" {
				cs = append(cs, "vertical-align:"+cell.vAlign)
			}
			if cell.bTop != "" {
				cs = append(cs, "border-top:"+cell.bTop)
			}
			if cell.bBottom != "" {
				cs = append(cs, "border-bottom:"+cell.bBottom)
			}
			if cell.bLeft != "" {
				cs = append(cs, "border-left:"+cell.bLeft)
			}
			if cell.bRgt != "" {
				cs = append(cs, "border-right:"+cell.bRgt)
			}
			out.WriteString("<td")
			if cell.gridSpan > 1 {
				fmt.Fprintf(&out, ` colspan="%d"`, cell.gridSpan)
			}
			if cell.rowSpan > 1 {
				fmt.Fprintf(&out, ` rowspan="%d"`, cell.rowSpan)
			}
			if len(cs) > 0 {
				out.WriteString(` style="` + strings.Join(cs, ";") + `"`)
			}
			out.WriteByte('>')
			out.WriteString(renderPPTParagraphsHTML(deck, cell.paras, defText, cellDark))
			out.WriteString("</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table>")
	if !sh.rect.valid {
		return `<div class="slide-flow-block">` + out.String() + `</div>`
	}
	return `<div class="slide-el slide-tbl-wrap" style="` + pptBoxPositionCSS(deck, sh.rect) + `">` + out.String() + `</div>`
}

func resolvePPTFillStyle(st *htmlRenderState, fill pptFill, fallbackSolid string) (css, imgURI string, isDark bool) {
	switch fill.kind {
	case "none":
		return "", "", false
	case "solid":
		return fill.color, "", isColorDark(fill.color)
	case "grad":
		return fill.gradient, "", false
	case "image":
		uri := resolveSafeEmbeddedImageFrom(st, fill.imgBaseDir, fill.imgRels, fill.imgEmbed)
		return "", uri, false
	default:
		if fallbackSolid != "" {
			return fallbackSolid, "", isColorDark(fallbackSolid)
		}
		return "", "", false
	}
}

func pptBoxPositionCSS(deck *pptDeckContext, r pptRect) string {
	left := clampFloat(r.x/deck.slideW*100.0, -25, 125)
	top := clampFloat(r.y/deck.slideH*100.0, -25, 125)
	width := clampFloat(r.cx/deck.slideW*100.0, 0.2, 140)
	height := clampFloat(r.cy/deck.slideH*100.0, 0.2, 140)
	base := fmt.Sprintf("left:%.3f%%;top:%.3f%%;width:%.3f%%;height:%.3f%%", left, top, width, height)
	var xforms []string
	if r.rotDeg != 0 {
		xforms = append(xforms, fmt.Sprintf("rotate(%.1fdeg)", r.rotDeg))
	}
	if r.flipH {
		xforms = append(xforms, "scaleX(-1)")
	}
	if r.flipV {
		xforms = append(xforms, "scaleY(-1)")
	}
	if len(xforms) > 0 {
		base += ";transform:" + strings.Join(xforms, " ")
	}
	return base
}

func pptGeomRadiusCSS(geom string) string {
	switch strings.ToLower(strings.TrimSpace(geom)) {
	case "ellipse", "oval":
		return "50%"
	case "roundrect", "round1rect", "round2samerec", "round2diagrect", "sniproundrect":
		return "1.2cqw"
	case "flowchartterminator":
		return "999px"
	default:
		return ""
	}
}

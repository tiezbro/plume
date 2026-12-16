// word_html.go 实现纯 Go DOCX / DOCM / DOTX / DOTM 静态安全 HTML 渲染（含分页纸张、页眉页脚、脚注尾注、样式继承、合并表格与白名单内嵌图）。
package documents

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"strings"
)

const (
	wordPageLazyThreshold     = 3
	wordInlinePageBreakMarker = "\x00PLUME_PAGE_BREAK\x00"
)

func parseWordHTML(ctx context.Context, name string, raw []byte) (*Preview, error) {
	za, err := openZipSafe(ctx, raw)
	if err != nil {
		return nil, err
	}
	docXML, err := za.readEntry("word/document.xml", 16*1024*1024)
	if err != nil {
		return nil, errors.New("未在 Word 文档中找到 word/document.xml")
	}

	sheet := loadWordStyleSheet(za)
	st := &htmlRenderState{
		ctx:         ctx,
		za:          za,
		baseDir:     "word",
		rels:        parseOOXMLRels(za, "word/_rels/document.xml.rels"),
		outputLimit: MaxOutputBytes - 4096,
	}

	if err := appendWordHFSectionWithSheet(ctx, st, sheet, "word/header", "header"); err != nil {
		return nil, err
	}
	mainClass := "doc-body"
	if detectWordLandscape(docXML) {
		mainClass = "doc-body doc-landscape"
	}
	mainStyle := ""
	if defCSS := sheet.defaultRun.cssStyle(); defCSS != "" {
		mainStyle = ` style="` + defCSS + `"`
	}
	if err := st.write(`<main class="` + mainClass + `"` + mainStyle + `>`); err != nil {
		return nil, err
	}
	if err := renderWordDocumentBody(st, sheet, docXML); err != nil {
		return nil, err
	}
	if err := st.write(`</main>`); err != nil {
		return nil, err
	}
	if err := appendWordNotesSection(st, "word/footnotes.xml", "footnote", "脚注"); err != nil {
		return nil, err
	}
	if err := appendWordNotesSection(st, "word/endnotes.xml", "endnote", "尾注"); err != nil {
		return nil, err
	}
	if err := appendWordHFSectionWithSheet(ctx, st, sheet, "word/footer", "footer"); err != nil {
		return nil, err
	}

	full := wrapSafeDocumentHTML(name, wordBaseCSS, st.out.String())
	if len(full) > MaxOutputBytes {
		return nil, ErrOutputTooLarge
	}
	return &Preview{Kind: KindHTML, HTML: full}, nil
}

func renderWordFragmentWithSheet(st *htmlRenderState, sheet *wordStyleSheet, data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for tokCnt := 1; ; tokCnt++ {
		if tokCnt&4095 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Fallback", "del":
			_ = skipXMLElement(dec, se.Name.Local) // 跳过 AlternateContent 兼容回退分支与已删除修订，防内容重复
		case "tbl":
			tblHTML, err := parseAndRenderWordTable(dec, st, sheet, 0)
			if err != nil {
				return err
			}
			if err := st.write(tblHTML); err != nil {
				return err
			}
		case "p":
			pHTML, _, _, err := parseWordParagraph(dec, st, sheet, false)
			if err != nil {
				return err
			}
			if pHTML != "" {
				if err := st.write(pHTML); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func renderWordDocumentBody(st *htmlRenderState, sheet *wordStyleSheet, data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	pageNum := 1
	pageHasContent := false
	openPage := func() error {
		cls := "doc-page"
		if pageNum > wordPageLazyThreshold {
			cls = "doc-page doc-page-lazy"
		}
		return st.write(fmt.Sprintf(`<section class="%s" data-page="%d">`, cls, pageNum))
	}
	turnPage := func() error {
		if err := st.write(fmt.Sprintf(`<div class="doc-page-no">%d</div></section>`, pageNum)); err != nil {
			return err
		}
		pageNum++
		pageHasContent = false
		return openPage()
	}

	if err := openPage(); err != nil {
		return err
	}
	for tokCnt := 1; ; tokCnt++ {
		if tokCnt&4095 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Fallback", "del":
			_ = skipXMLElement(dec, se.Name.Local) // 跳过 AlternateContent 回退分支与修订删除段
		case "tbl":
			tblHTML, err := parseAndRenderWordTable(dec, st, sheet, 0)
			if err != nil {
				return err
			}
			if err := st.write(tblHTML); err != nil {
				return err
			}
			pageHasContent = true
		case "p":
			pHTML, breakBefore, breakAfter, err := parseWordParagraph(dec, st, sheet, false)
			if err != nil {
				return err
			}
			if breakBefore && pageHasContent {
				if err := turnPage(); err != nil {
					return err
				}
			}
			if pHTML != "" {
				for idx, seg := range strings.Split(pHTML, wordInlinePageBreakMarker) {
					if idx > 0 {
						if err := turnPage(); err != nil {
							return err
						}
					}
					if seg != "" {
						if err := st.write(seg); err != nil {
							return err
						}
						pageHasContent = true
					}
				}
			}
			if breakAfter && pageHasContent {
				if err := turnPage(); err != nil {
					return err
				}
			}
		}
	}
	if pageNum > 1 {
		return st.write(fmt.Sprintf(`<div class="doc-page-no">%d</div></section>`, pageNum))
	}
	return st.write(`</section>`)
}

// parseWordParagraph 从 <w:p> 后读取直到 </w:p>，返回段落 HTML 及段前/段后分页标记。
func parseWordParagraph(dec *xml.Decoder, st *htmlRenderState, sheet *wordStyleSheet, inCell bool) (string, bool, bool, error) {
	var (
		inPPr, inPBdr, inNumPr, inSectPr bool
		inRun, inRPr, inT, inLink        bool
		sectBreakAfter, sectContinuous   bool
		paraStyleID, runStyleID          string
		directPara                       wordParaStyle
		directRun                        wordRunStyle
		imgWidthPx                       int
		runBuf, curParaBuf               strings.Builder
		segments                         []string
	)
	themeColors := wordThemeOf(sheet)
	effParaStyle := func() wordParaStyle { return directPara.mergeOver(sheet.resolveParaStyle(paraStyleID)) }

	flushRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		chunk := formatWordRunChunk(runBuf.String(), directRun.mergeOver(sheet.resolveRunStyle(runStyleID).mergeOver(effParaStyle().run)))
		runBuf.Reset()
		curParaBuf.WriteString(chunk)
	}

	for tokCnt := 1; ; tokCnt++ {
		if tokCnt&4095 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return "", false, false, err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback", "del":
				_ = skipXMLElement(dec, t.Name.Local) // 防止 mc:AlternateContent 双份插图与修订删文串入正文
			case "pPr":
				inPPr = true
			case "pBdr":
				inPBdr = inPPr
			case "numPr":
				if inPPr {
					inNumPr, directPara.hasList = true, true
				}
			case "ilvl":
				if inNumPr {
					if lv, ok := parseIntAttr(t.Attr, "val"); ok && lv >= 0 {
						directPara.listLevel = lv
					}
				}
			case "numId":
				if inNumPr {
					directPara.listNumID = attrVal(t.Attr, "val")
				}
			case "pStyle":
				if inPPr {
					paraStyleID = attrVal(t.Attr, "val")
					if tag := headingTagFromWordStyle(paraStyleID); tag != "" {
						directPara.headingTag = tag
					}
				}
			case "sectPr":
				if inPPr {
					inSectPr, sectBreakAfter = true, true
				}
			case "type":
				if inSectPr && strings.EqualFold(attrVal(t.Attr, "val"), "continuous") {
					sectContinuous = true
				}
			case "hyperlink":
				if rel, ok := st.rels[attrVal(t.Attr, "id")]; ok {
					if href := safeHyperlink(rel.Target); href != "" {
						inLink = true
						curParaBuf.WriteString(`<a href="` + html.EscapeString(href) + `">`)
					}
				}
			case "r":
				inRun, runStyleID, directRun, imgWidthPx = true, "", wordRunStyle{}, 0
				runBuf.Reset()
			case "rPr":
				inRPr = inRun
			case "rStyle":
				if inRPr {
					runStyleID = attrVal(t.Attr, "val")
				}
			case "t":
				inT = inRun
			case "tab":
				if inRun {
					runBuf.WriteString("&emsp;")
				}
			case "br":
				if inRun {
					if !inCell && strings.EqualFold(attrVal(t.Attr, "type"), "page") {
						flushRun()
						segments = append(segments, curParaBuf.String())
						curParaBuf.Reset()
					} else {
						runBuf.WriteString("<br>")
					}
				}
			case "extent":
				if inRun {
					if cx, ok := parseInt64Attr(t.Attr, "cx"); ok && cx > 0 {
						if px := int(cx / 9525); px > 16 && px < 2400 {
							imgWidthPx = px
						}
					}
				}
			case "blip", "imagedata":
				relID := attrVal(t.Attr, "embed")
				if relID == "" {
					relID = attrVal(t.Attr, "id")
				}
				if uri := resolveSafeEmbeddedImage(st, relID); uri != "" {
					styleAttr := ""
					if imgWidthPx > 0 {
						styleAttr = fmt.Sprintf(` style="width:%dpx"`, imgWidthPx)
					}
					curParaBuf.WriteString(`<img class="doc-img" loading="lazy" decoding="async"` + styleAttr + ` src="` + uri + `" alt="">`)
				}
			default:
				if inRPr {
					applyWordRunPropToken(&directRun, t, themeColors)
				} else if inPBdr {
					applyWordBorderSide(&directPara.borders, t.Name.Local, t.Attr, themeColors)
				} else if inPPr && !inSectPr {
					applyWordParaPropToken(&directPara, t, themeColors)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "rPr":
				inRPr = false
			case "r":
				if inRun {
					flushRun()
					inRun = false
				}
			case "hyperlink":
				if inLink {
					curParaBuf.WriteString("</a>")
					inLink = false
				}
			case "pBdr":
				inPBdr = false
			case "numPr":
				inNumPr = false
			case "sectPr":
				inSectPr = false
			case "pPr":
				inPPr = false
			case "p":
				pSt := effParaStyle()
				segments = append(segments, curParaBuf.String())
				rendered := formatWordParagraphSegments(segments, pSt, sheet, inCell)
				return rendered, !inCell && pSt.pageBreakBefore, !inCell && sectBreakAfter && !sectContinuous, nil
			}
		case xml.CharData:
			if inRun && inT {
				runBuf.WriteString(html.EscapeString(string(t)))
			}
		}
	}
	return "", false, false, nil
}

func formatWordRunChunk(chunk string, rSt wordRunStyle) string {
	if rSt.bold {
		chunk = "<strong>" + chunk + "</strong>"
	}
	if rSt.italic {
		chunk = "<em>" + chunk + "</em>"
	}
	if rSt.underline {
		chunk = "<u>" + chunk + "</u>"
	}
	if rSt.strike {
		chunk = "<s>" + chunk + "</s>"
	}
	if rSt.vertAlign == "superscript" {
		chunk = "<sup>" + chunk + "</sup>"
	} else if rSt.vertAlign == "subscript" {
		chunk = "<sub>" + chunk + "</sub>"
	}
	if css := rSt.cssStyle(); css != "" {
		chunk = `<span style="` + css + `">` + chunk + `</span>`
	}
	return chunk
}

func formatWordParagraphSegments(segments []string, pSt wordParaStyle, sheet *wordStyleSheet, inCell bool) string {
	tag := pSt.headingTag
	if tag == "" {
		tag = "p"
	}
	css := pSt.cssStyle(inCell)
	if pSt.hasList && tag == "p" && pSt.listLevel > 0 && !pSt.indentLeftSet {
		pad := fmt.Sprintf("padding-left:%dpx", min(pSt.listLevel, 6)*18)
		if css != "" {
			css += ";" + pad
		} else {
			css = pad
		}
	}
	openTag := "<" + tag + ">"
	if css != "" {
		openTag = `<` + tag + ` style="` + css + `">`
	}
	closeTag := "</" + tag + ">"

	var parts []string
	for idx, seg := range segments {
		content := strings.TrimSpace(seg)
		if content == "" {
			if len(segments) > 1 {
				parts = append(parts, "")
			}
			continue
		}
		prefix := ""
		if idx == 0 && pSt.hasList && tag == "p" {
			if marker := sheet.nextListMarker(pSt.listNumID, pSt.listLevel); marker != "" {
				prefix = `<span class="doc-bullet">` + html.EscapeString(marker) + `</span>`
			}
		}
		parts = append(parts, openTag+prefix+content+closeTag)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, wordInlinePageBreakMarker)
}

func headingTagFromWordStyle(style string) string {
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "title", "heading1", "heading 1", "标题 1", "标题1", "1":
		return "h1"
	case "subtitle", "heading2", "heading 2", "标题 2", "标题2", "2":
		return "h2"
	case "heading3", "heading 3", "标题 3", "标题3", "3":
		return "h3"
	case "heading4", "heading 4", "标题 4", "标题4", "4":
		return "h4"
	default:
		return ""
	}
}

const wordBaseCSS = `
:root{color-scheme:light dark;--canvas:#eff1f5;--paper:#ffffff;--paper-ink:#1b1d21;--paper-line:#dde1e8;--muted:#60656f;--line:#d8dde6;--accent:#2563eb;--shadow:0 2px 10px rgba(15,23,42,0.06);}
@media(prefers-color-scheme:dark){:root{--canvas:#131519;--paper:#f8f9fb;--paper-ink:#1b1d21;--paper-line:#d8dde6;--muted:#98a0ad;--line:#2b2e36;--accent:#2563eb;--shadow:0 4px 18px rgba(0,0,0,0.36);}}
*{box-sizing:border-box;}
body{margin:0;padding:20px 24px;background:var(--canvas);color:var(--paper-ink);font:14px/1.68 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;word-break:break-word;}
.doc-body{max-width:820px;margin:0 auto;display:flex;flex-direction:column;gap:18px;}
.doc-body.doc-landscape{max-width:1040px;}
.doc-page{position:relative;background:var(--paper);color:var(--paper-ink);border:1px solid var(--paper-line);border-radius:6px;padding:36px 44px 40px;box-shadow:var(--shadow);contain:layout style;}
.doc-page-lazy{content-visibility:auto;contain-intrinsic-size:auto 920px;}
.doc-page-no{position:absolute;right:18px;bottom:12px;font-size:11px;color:#8a92a0;font-variant-numeric:tabular-nums;}
.doc-hf{max-width:820px;margin:0 auto 12px;padding:8px 14px;border-bottom:1px solid var(--line);color:var(--muted);font-size:12px;}
footer.doc-hf{margin:16px auto 0;border-bottom:none;border-top:1px solid var(--line);}
h1,h2,h3,h4{margin:1.1em 0 0.45em;line-height:1.35;font-weight:600;}
h1{font-size:1.5em;}h2{font-size:1.28em;}h3{font-size:1.12em;}
p{margin:0.4em 0;}
.doc-bullet{display:inline-block;min-width:1.25em;padding-right:4px;color:#646a74;}
a{color:var(--accent);text-decoration:underline;}
table{width:100%;border-collapse:collapse;margin:14px 0;font-size:13px;table-layout:auto;}
td,th{padding:6px 10px;border-bottom:1px solid var(--paper-line);vertical-align:top;text-align:left;}
th{font-weight:600;}
table.doc-tbl-styled td,table.doc-tbl-styled th{border-bottom:none;}
td p:first-child,th p:first-child{margin-top:0;}
td p:last-child,th p:last-child{margin-bottom:0;}
.doc-img{max-width:100%;height:auto;display:block;margin:10px 0;border-radius:4px;}
.doc-notes{max-width:820px;margin:18px auto 0;padding:12px 16px;border-top:1px solid var(--line);font-size:12.5px;color:var(--muted);}
.doc-notes ol{padding-left:18px;margin:6px 0;}
`

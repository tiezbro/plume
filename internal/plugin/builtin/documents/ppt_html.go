// ppt_html.go 实现纯 Go PPTX / PPTM / PPSX / PPSM / POTX / POTM 静态安全 HTML 渲染：还原版式背景、定位图形与按视口懒渲染。
package documents

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
)

const (
	maxPreviewSlides = 120
	pptEagerSlides   = 3
)

func parsePPTHTML(ctx context.Context, name string, raw []byte) (*Preview, error) {
	za, err := openZipSafe(ctx, raw)
	if err != nil {
		return nil, err
	}
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}

	aspectW, aspectH, slideWEMU, slideHEMU, slidePaths := parsePPTPresentation(za)
	if len(slidePaths) == 0 {
		slidePaths = collectMatchingEntries(za, "ppt/slides/slide", ".xml")
	}
	if len(slidePaths) == 0 {
		return nil, errors.New("未在演示文稿中找到有效幻灯片")
	}
	truncatedSlides := false
	totalSlides := len(slidePaths)
	if len(slidePaths) > maxPreviewSlides {
		slidePaths = slidePaths[:maxPreviewSlides]
		truncatedSlides = true
	}

	deck := newPPTDeckContext(za, slideWEMU, slideHEMU)
	st := &htmlRenderState{
		ctx:         ctx,
		za:          za,
		baseDir:     "ppt/slides",
		outputLimit: MaxOutputBytes - 4096,
	}

	ratioCSS := fmt.Sprintf("%.4f / %.4f", aspectW, aspectH)
	intrinsicH := int(math.Round(820.0*aspectH/max(aspectW, 0.4))) + 30
	if err := st.write(`<div class="deck">`); err != nil {
		return nil, err
	}

	for idx, sp := range slidePaths {
		if err := renderSlideSection(ctx, st, deck, sp, idx+1, totalSlides, ratioCSS, intrinsicH); err != nil {
			return nil, err
		}
	}

	if truncatedSlides {
		if err := st.write(fmt.Sprintf(`<div class="deck-note">仅展示前 %d 页（共 %d 页）</div>`, maxPreviewSlides, totalSlides)); err != nil {
			return nil, err
		}
	}
	if err := st.write(`</div>`); err != nil {
		return nil, err
	}

	full := wrapSafeDocumentHTML(name, pptBaseCSS, st.out.String())
	if len(full) > MaxOutputBytes {
		return nil, ErrOutputTooLarge
	}
	return &Preview{
		Kind:       KindHTML,
		HTML:       full,
		SlideCount: totalSlides,
	}, nil
}

func renderSlideSection(
	ctx context.Context,
	st *htmlRenderState,
	deck *pptDeckContext,
	slidePath string,
	slideNo, totalSlides int,
	ratioCSS string,
	intrinsicH int,
) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	data, err := st.za.readEntry(slidePath, 8*1024*1024)
	if err != nil {
		return nil
	}
	slideRels := parseOOXMLRels(st.za, relPathForEntry(slidePath))
	st.rels = slideRels
	layout := deck.layoutForSlide(slideRels)
	env := pptParseEnv{
		theme:   layout.effectiveTheme(deck.defaultTheme),
		clrMap:  layout.effectiveClrMap(),
		baseDir: "ppt/slides",
		rels:    slideRels,
	}
	parsed := parsePPTSlideXML(data, env)
	if len(parsed.clrMap) > 0 {
		env.clrMap = parsed.clrMap
	}
	bg := layout.resolveBackground(parsed.bg)
	lazySlide := slideNo > pptEagerSlides

	slideStyle, bgImgHTML, darkBG := buildSlideArticleSurface(st, ratioCSS, bg, lazySlide)
	var (
		canvasBuf strings.Builder
		flowBuf   strings.Builder
	)
	if bgImgHTML != "" {
		canvasBuf.WriteString(bgImgHTML)
	}
	// 先绘制母版与版式的非占位符装饰背景层，再绘制当前页元素，还原真实层叠顺序。
	if layout != nil && layout.master != nil {
		for _, sh := range layout.master.decorShapes {
			if htmlFrag := renderPPTShapeHTML(st, deck, layout, sh, lazySlide, darkBG); htmlFrag != "" {
				canvasBuf.WriteString(htmlFrag)
			}
		}
	}
	if layout != nil {
		for _, sh := range layout.decorShapes {
			if htmlFrag := renderPPTShapeHTML(st, deck, layout, sh, lazySlide, darkBG); htmlFrag != "" {
				canvasBuf.WriteString(htmlFrag)
			}
		}
	}
	for _, sh := range parsed.shapes {
		positioned := sh.rect.valid
		if !positioned && (sh.phType != "" || sh.phIdx != "") {
			if ph, ok := layout.lookupPlaceholder(sh.phType, sh.phIdx); ok && ph.rect.valid {
				positioned = true
			}
		}
		htmlFrag := renderPPTShapeHTML(st, deck, layout, sh, lazySlide, darkBG)
		if htmlFrag == "" {
			continue
		}
		if positioned {
			canvasBuf.WriteString(htmlFrag)
		} else {
			flowBuf.WriteString(htmlFrag)
		}
	}

	var body strings.Builder
	if canvasBuf.Len() > 0 {
		body.WriteString(`<div class="slide-canvas">` + canvasBuf.String() + `</div>`)
	}
	if flowBuf.Len() > 0 {
		body.WriteString(`<div class="slide-flow">` + flowBuf.String() + `</div>`)
	}
	if body.Len() == 0 {
		body.WriteString(`<div class="slide-empty">（空白页）</div>`)
	}

	notesText := extractSlideNotes(st.za, slideRels)
	wrapAttr := `class="slide-wrap"`
	if lazySlide {
		estH := intrinsicH
		if notesText != "" {
			estH += 44
		}
		wrapAttr = fmt.Sprintf(`class="slide-wrap slide-lazy" style="contain-intrinsic-size:auto 820px %dpx"`, estH)
	}

	card := fmt.Sprintf(
		`<section %s data-slide="%d"><div class="slide-meta">%d / %d</div><article class="slide" style="%s">%s</article>`,
		wrapAttr, slideNo, slideNo, totalSlides, slideStyle, body.String(),
	)
	if notesText != "" {
		card += `<div class="slide-notes"><strong>备注：</strong>` + html.EscapeString(notesText) + `</div>`
	}
	card += `</section>`
	return st.write(card)
}

func buildSlideArticleSurface(st *htmlRenderState, ratioCSS string, bg pptBackground, lazyImg bool) (styleAttr, bgImgHTML string, darkBG bool) {
	styleAttr = "aspect-ratio:" + ratioCSS
	if !bg.hasFill() {
		return styleAttr, "", false
	}
	switch bg.fill.kind {
	case "solid":
		styleAttr += ";background:" + bg.fill.color
		if bg.darkHint {
			styleAttr += ";color:#F8FAFC"
		}
		return styleAttr, "", bg.darkHint
	case "grad":
		styleAttr += ";background:" + bg.fill.gradient
		if bg.darkHint {
			styleAttr += ";color:#F8FAFC"
		}
		return styleAttr, "", bg.darkHint
	case "image":
		uri := resolveSafeEmbeddedImageFrom(st, bg.fill.imgBaseDir, bg.fill.imgRels, bg.fill.imgEmbed)
		if uri != "" {
			attrs := `decoding="async"`
			if lazyImg {
				attrs = `loading="lazy" decoding="async"`
			}
			bgImgHTML = `<img class="slide-bg-img" ` + attrs + ` src="` + uri + `" alt="">`
		}
		return styleAttr, bgImgHTML, bg.darkHint
	default:
		return styleAttr, "", false
	}
}

func parsePPTPresentation(za *zipArchive) (aspectW, aspectH, slideW, slideH float64, slides []string) {
	aspectW, aspectH = 16, 9
	slideW, slideH = defaultPPTSlideWEMU, defaultPPTSlideHEMU
	rels := parseOOXMLRels(za, "ppt/_rels/presentation.xml.rels")
	data, err := za.readEntry("ppt/presentation.xml", 4*1024*1024)
	if err != nil {
		return aspectW, aspectH, slideW, slideH, nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "sldSz":
			if w, h, cx, cy, ok := parseSlideSizeAndAspect(se.Attr); ok {
				aspectW, aspectH, slideW, slideH = w, h, cx, cy
			}
		case "sldId":
			if target, ok := resolveSlideRelTarget(se.Attr, rels); ok {
				slides = append(slides, target)
			}
		}
	}
	return aspectW, aspectH, slideW, slideH, slides
}

func parseSlideSizeAndAspect(attrs []xml.Attr) (aspectW, aspectH, cx, cy float64, ok bool) {
	for _, a := range attrs {
		switch a.Name.Local {
		case "cx":
			cx, _ = strconv.ParseFloat(a.Value, 64)
		case "cy":
			cy, _ = strconv.ParseFloat(a.Value, 64)
		}
	}
	if cx <= 0 || cy <= 0 {
		return 0, 0, 0, 0, false
	}
	// 归一化宽高比，防止异常极端尺寸撑破布局。
	r := cx / cy
	if r < 0.4 || r > 4.0 {
		return 0, 0, 0, 0, false
	}
	return r, 1, cx, cy, true
}

func resolveSlideRelTarget(attrs []xml.Attr, rels map[string]ooxmlRel) (string, bool) {
	for _, a := range attrs {
		if a.Name.Local != "id" || a.Name.Space == "" {
			continue
		}
		if rel, ok := rels[a.Value]; ok && !rel.External {
			return resolveOOXMLTarget("ppt", rel.Target), true
		}
	}
	return "", false
}

func extractSlideNotes(za *zipArchive, rels map[string]ooxmlRel) string {
	for _, rel := range rels {
		if rel.External || !strings.Contains(rel.Target, "notesSlide") {
			continue
		}
		target := resolveOOXMLTarget("ppt/slides", rel.Target)
		data, err := za.readEntry(target, 1024*1024)
		if err != nil {
			continue
		}
		return extractNotesSlideXML(data)
	}
	return ""
}

func extractNotesSlideXML(data []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var sb strings.Builder
	inT := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inT = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == "p" && sb.Len() > 0 {
				sb.WriteByte(' ')
			}
		case xml.CharData:
			if inT {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

const pptBaseCSS = `
:root{color-scheme:light dark;--bg:#eceff4;--slide-bg:#ffffff;--slide-ink:#1b1d21;--muted:#646a74;--line:#d8dde6;--accent:#2563eb;--shadow:0 3px 14px rgba(15,23,42,0.08);}
@media(prefers-color-scheme:dark){:root{--bg:#121316;--slide-bg:#ffffff;--slide-ink:#1b1d21;--muted:#98a0ad;--line:#2d3039;--accent:#60a5fa;--shadow:0 4px 18px rgba(0,0,0,0.42);}}
*{box-sizing:border-box;}
body{margin:0;padding:20px;background:var(--bg);color:var(--slide-ink);font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;}
.deck{max-width:860px;margin:0 auto;display:flex;flex-direction:column;gap:22px;}
.slide-wrap{display:flex;flex-direction:column;gap:6px;contain:layout style;}
.slide-lazy{content-visibility:auto;}
.slide-meta{font-size:11.5px;color:var(--muted);font-variant-numeric:tabular-nums;}
.slide{position:relative;width:100%;background:var(--slide-bg);color:var(--slide-ink);border:1px solid var(--line);border-radius:8px;overflow:hidden;box-shadow:var(--shadow);container-type:inline-size;contain:layout style paint;}
.slide-canvas{position:absolute;inset:0;overflow:hidden;}
.slide-bg-img{position:absolute;inset:0;width:100%;height:100%;object-fit:cover;pointer-events:none;}
.slide-el{position:absolute;overflow:hidden;}
.slide-shape{display:flex;flex-direction:column;justify-content:flex-start;padding:0.6cqw 0.9cqw;}
.slide-shape-bg{position:absolute;inset:0;width:100%;height:100%;object-fit:cover;pointer-events:none;}
.slide-tx{position:relative;z-index:1;width:100%;word-break:break-word;}
.slide-pic img{display:block;width:100%;height:100%;object-fit:contain;}
.slide-line{pointer-events:none;transform-origin:center;}
.slide-flow{position:relative;z-index:2;padding:4% 5%;display:flex;flex-direction:column;gap:8px;height:100%;overflow:auto;}
.slide-flow-block{width:100%;}
.slide-p{margin:0.15em 0;line-height:1.35;}
.slide-bullet{display:inline-block;margin-right:0.35em;}
.slide-img{max-width:100%;max-height:360px;object-fit:contain;border-radius:4px;margin:8px 0;display:block;}
.slide-tbl-wrap{overflow:auto;}
.slide-tbl{width:100%;height:100%;border-collapse:collapse;font-size:12px;font-size:clamp(8px,1.4cqw,22px);}
.slide-tbl td,.slide-tbl th{padding:0.45cqw 0.65cqw;border:1px solid rgba(148,163,184,0.35);vertical-align:middle;text-align:left;}
.slide-notes{font-size:12px;color:var(--muted);padding:6px 10px;border-left:2px solid var(--line);}
.slide-empty{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;color:var(--muted);}
.deck-note{text-align:center;font-size:12px;color:var(--muted);padding:8px 0;}
a{color:var(--accent);text-decoration:underline;}
`

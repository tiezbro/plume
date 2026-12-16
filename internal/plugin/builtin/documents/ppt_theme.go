// ppt_theme.go 解析并缓存 PPTX 的 theme、slideMaster 与 slideLayout（含主题色映射、背景继承、占位符坐标与非占位符装饰元素）。
package documents

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"path"
	"strings"
)

const (
	defaultPPTSlideWEMU = 12192000.0 // 16:9 宽屏（13.333 in = 960 pt）
	defaultPPTSlideHEMU = 6858000.0  // 7.5 in = 540 pt
	maxPPTDecorShapes   = 32
)

type pptBackground struct {
	fill     pptFill
	darkHint bool
}

func (b pptBackground) hasFill() bool {
	return b.fill.kind != "" && b.fill.kind != "unset" && b.fill.kind != "none"
}

type pptPlaceholderDef struct {
	rect       pptRect
	fill       pptFill
	stroke     pptStroke
	vAlign     string
	fontSizePt float64
	color      string
	bold       bool
	align      string
}

type pptTextLevelStyle struct {
	fontSizePt float64
	color      string
	bold       bool
	align      string
}

type pptMasterInfo struct {
	baseDir      string
	rels         map[string]ooxmlRel
	theme        ooxmlThemeColors
	clrMap       map[string]string
	bg           pptBackground
	placeholders map[string]pptPlaceholderDef
	titleStyle   pptTextLevelStyle
	bodyStyle    pptTextLevelStyle
	decorShapes  []pptShape
}

type pptLayoutInfo struct {
	baseDir      string
	rels         map[string]ooxmlRel
	master       *pptMasterInfo
	clrMap       map[string]string
	bg           pptBackground
	placeholders map[string]pptPlaceholderDef
	decorShapes  []pptShape
}

type pptDeckContext struct {
	za           *zipArchive
	slideW       float64
	slideH       float64
	defaultTheme ooxmlThemeColors
	themes       map[string]ooxmlThemeColors
	masters      map[string]*pptMasterInfo
	layouts      map[string]*pptLayoutInfo
}

func newPPTDeckContext(za *zipArchive, slideW, slideH float64) *pptDeckContext {
	if slideW <= 0 || slideH <= 0 {
		slideW, slideH = defaultPPTSlideWEMU, defaultPPTSlideHEMU
	}
	return &pptDeckContext{
		za:           za,
		slideW:       slideW,
		slideH:       slideH,
		defaultTheme: parseOOXMLThemeColors(za, "ppt/theme/theme1.xml"),
		themes:       map[string]ooxmlThemeColors{},
		masters:      map[string]*pptMasterInfo{},
		layouts:      map[string]*pptLayoutInfo{},
	}
}

func (d *pptDeckContext) slideWidthPt() float64 {
	return d.slideW / 12700.0
}

func (d *pptDeckContext) themeFor(themePath string) ooxmlThemeColors {
	if themePath == "" {
		return d.defaultTheme
	}
	if cached, ok := d.themes[themePath]; ok {
		return cached
	}
	th := parseOOXMLThemeColors(d.za, themePath)
	d.themes[themePath] = th
	return th
}

func (d *pptDeckContext) layoutForSlide(slideRels map[string]ooxmlRel) *pptLayoutInfo {
	for _, rel := range slideRels {
		if rel.External || !strings.Contains(strings.ToLower(rel.Target), "slidelayout") {
			continue
		}
		layoutPath := resolveOOXMLTarget("ppt/slides", rel.Target)
		return d.loadLayout(layoutPath)
	}
	return nil
}

func (d *pptDeckContext) loadLayout(layoutPath string) *pptLayoutInfo {
	if layoutPath == "" {
		return nil
	}
	if cached, ok := d.layouts[layoutPath]; ok {
		return cached
	}
	info := &pptLayoutInfo{
		baseDir:      path.Dir(layoutPath),
		placeholders: map[string]pptPlaceholderDef{},
	}
	// 先写入缓存防止循环引用或重复读取失败条目。
	d.layouts[layoutPath] = info
	data, err := d.za.readEntry(layoutPath, 4*1024*1024)
	if err != nil {
		return info
	}
	info.rels = parseOOXMLRels(d.za, relPathForEntry(layoutPath))
	for _, rel := range info.rels {
		if rel.External || !strings.Contains(strings.ToLower(rel.Target), "slidemaster") {
			continue
		}
		masterPath := resolveOOXMLTarget(info.baseDir, rel.Target)
		info.master = d.loadMaster(masterPath)
		break
	}
	th := d.defaultTheme
	clrMap := map[string]string(nil)
	if info.master != nil {
		th = info.master.theme
		clrMap = info.master.clrMap
	}
	parsed := parsePPTSlideXML(data, pptParseEnv{
		theme:   th,
		clrMap:  clrMap,
		baseDir: info.baseDir,
		rels:    info.rels,
	})
	if len(parsed.clrMap) > 0 {
		info.clrMap = parsed.clrMap
	}
	info.bg = parsed.bg
	for _, sh := range parsed.shapes {
		if sh.phType != "" || sh.phIdx != "" {
			registerPlaceholderDef(info.placeholders, sh)
		} else if len(info.decorShapes) < maxPPTDecorShapes && shapeHasVisuals(sh) {
			info.decorShapes = append(info.decorShapes, sh)
		}
	}
	return info
}

func (d *pptDeckContext) loadMaster(masterPath string) *pptMasterInfo {
	if masterPath == "" {
		return nil
	}
	if cached, ok := d.masters[masterPath]; ok {
		return cached
	}
	info := &pptMasterInfo{
		baseDir:      path.Dir(masterPath),
		theme:        d.defaultTheme,
		placeholders: map[string]pptPlaceholderDef{},
	}
	d.masters[masterPath] = info
	data, err := d.za.readEntry(masterPath, 4*1024*1024)
	if err != nil {
		return info
	}
	info.rels = parseOOXMLRels(d.za, relPathForEntry(masterPath))
	for _, rel := range info.rels {
		if rel.External || !strings.Contains(strings.ToLower(rel.Target), "theme") {
			continue
		}
		info.theme = d.themeFor(resolveOOXMLTarget(info.baseDir, rel.Target))
		break
	}
	info.clrMap = extractPPTClrMap(data)
	info.titleStyle, info.bodyStyle = extractPPTMasterTextStyles(data, info.theme, info.clrMap)
	parsed := parsePPTSlideXML(data, pptParseEnv{
		theme:   info.theme,
		clrMap:  info.clrMap,
		baseDir: info.baseDir,
		rels:    info.rels,
	})
	info.bg = parsed.bg
	for _, sh := range parsed.shapes {
		if sh.phType != "" || sh.phIdx != "" {
			registerPlaceholderDef(info.placeholders, sh)
		} else if len(info.decorShapes) < maxPPTDecorShapes && shapeHasVisuals(sh) {
			info.decorShapes = append(info.decorShapes, sh)
		}
	}
	return info
}

func (l *pptLayoutInfo) effectiveTheme(fallback ooxmlThemeColors) ooxmlThemeColors {
	if l != nil && l.master != nil {
		return l.master.theme
	}
	return fallback
}

func (l *pptLayoutInfo) effectiveClrMap() map[string]string {
	if l == nil {
		return nil
	}
	if len(l.clrMap) > 0 {
		return l.clrMap
	}
	if l.master != nil {
		return l.master.clrMap
	}
	return nil
}

func (l *pptLayoutInfo) resolveBackground(slideBG pptBackground) pptBackground {
	if slideBG.hasFill() {
		return slideBG
	}
	if l != nil && l.bg.hasFill() {
		return l.bg
	}
	if l != nil && l.master != nil && l.master.bg.hasFill() {
		return l.master.bg
	}
	return pptBackground{}
}

func (l *pptLayoutInfo) lookupPlaceholder(phType, phIdx string) (pptPlaceholderDef, bool) {
	keys := placeholderLookupKeys(phType, phIdx)
	if l != nil {
		for _, k := range keys {
			if def, ok := l.placeholders[k]; ok {
				return def, true
			}
		}
		if l.master != nil {
			for _, k := range keys {
				if def, ok := l.master.placeholders[k]; ok {
					return def, true
				}
			}
		}
	}
	return pptPlaceholderDef{}, false
}

func (l *pptLayoutInfo) defaultTextStyleFor(phType string) pptTextLevelStyle {
	low := strings.ToLower(strings.TrimSpace(phType))
	var base pptTextLevelStyle
	if l != nil && l.master != nil {
		if low == "title" || low == "ctrtitle" {
			base = l.master.titleStyle
		} else {
			base = l.master.bodyStyle
		}
	}
	if base.fontSizePt <= 0 {
		switch low {
		case "title", "ctrtitle":
			base.fontSizePt = 34
			base.bold = true
		case "subtitle":
			base.fontSizePt = 20
		case "sldnum", "dt", "ftr":
			base.fontSizePt = 11
		default:
			base.fontSizePt = 18
		}
	}
	return base
}

func registerPlaceholderDef(dst map[string]pptPlaceholderDef, sh pptShape) {
	def := pptPlaceholderDef{
		rect:   sh.rect,
		fill:   sh.fill,
		stroke: sh.stroke,
		vAlign: sh.vAlign,
	}
	if len(sh.paras) > 0 {
		def.align = sh.paras[0].align
		if len(sh.paras[0].runs) > 0 {
			r := sh.paras[0].runs[0]
			def.fontSizePt = r.fontSizePt
			def.color = r.color
			def.bold = r.bold
		}
	}
	for _, k := range placeholderLookupKeys(sh.phType, sh.phIdx) {
		if _, exists := dst[k]; !exists {
			dst[k] = def
		}
	}
}

func placeholderLookupKeys(phType, phIdx string) []string {
	t := strings.ToLower(strings.TrimSpace(phType))
	i := strings.TrimSpace(phIdx)
	var keys []string
	if t != "" && i != "" {
		keys = append(keys, t+":"+i)
	}
	if i != "" {
		keys = append(keys, "idx:"+i)
	}
	if t != "" {
		keys = append(keys, "type:"+t)
		if t == "ctrtitle" {
			keys = append(keys, "type:title")
		}
	}
	return keys
}

func shapeHasVisuals(sh pptShape) bool {
	if sh.kind == "pic" && sh.imgEmbed != "" {
		return true
	}
	if sh.fill.kind == "solid" || sh.fill.kind == "grad" || sh.fill.kind == "image" {
		return true
	}
	if !sh.stroke.none && sh.stroke.color != "" && sh.stroke.widthPt > 0 {
		return true
	}
	return sh.kind == "line"
}

func extractPPTClrMap(data []byte) map[string]string {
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
		if se.Name.Local == "clrMap" || se.Name.Local == "overrideClrMapping" {
			m := make(map[string]string, len(se.Attr))
			for _, a := range se.Attr {
				if a.Name.Local != "" && a.Value != "" {
					m[strings.ToLower(a.Name.Local)] = strings.ToLower(a.Value)
				}
			}
			return m
		}
	}
	return nil
}

func extractPPTMasterTextStyles(data []byte, th ooxmlThemeColors, clrMap map[string]string) (title, body pptTextLevelStyle) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		section string // "title" | "body"
		inLvl1  bool
		inDefR  bool
		inFill  bool
	)
	target := func() *pptTextLevelStyle {
		if section == "title" {
			return &title
		}
		if section == "body" {
			return &body
		}
		return nil
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "titleStyle":
				section = "title"
			case "bodyStyle":
				section = "body"
			case "lvl1pPr":
				if section != "" {
					inLvl1 = true
					if al := mapDrawingAlignCSS(attrVal(t.Attr, "algn")); al != "" {
						target().align = al
					}
				}
			case "defRPr":
				if inLvl1 {
					inDefR = true
					if sz, ok := parseIntAttr(t.Attr, "sz"); ok && sz > 0 {
						target().fontSizePt = float64(sz) / 100.0
					}
					if b := attrVal(t.Attr, "b"); b == "1" || strings.EqualFold(b, "true") {
						target().bold = true
					}
				}
			case "solidFill":
				if inDefR {
					inFill = true
				}
			case "srgbClr", "schemeClr":
				if inFill && target() != nil && target().color == "" {
					col := parseDrawingColorElement(dec, t, th, clrMap)
					if col != "" {
						target().color = col
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "solidFill":
				inFill = false
			case "defRPr":
				inDefR = false
			case "lvl1pPr":
				inLvl1 = false
			case "titleStyle", "bodyStyle":
				section = ""
			}
		}
	}
	return title, body
}

// buildCSSLinearGradient 将 DrawingML 角度（1/60000 度）与色标转为安全 CSS linear-gradient。
func buildCSSLinearGradient(angUnits int64, stops []pptGradStop) string {
	if len(stops) == 0 {
		return ""
	}
	if len(stops) == 1 {
		return stops[0].color
	}
	deg := math.Mod(float64(angUnits)/60000.0+90.0, 360.0)
	if deg < 0 {
		deg += 360.0
	}
	parts := make([]string, 0, len(stops))
	for _, st := range stops {
		parts = append(parts, fmt.Sprintf("%s %.1f%%", st.color, clampFloat(st.posPct, 0, 100)))
	}
	return fmt.Sprintf("linear-gradient(%.0fdeg,%s)", deg, strings.Join(parts, ","))
}

// ppt_shape.go 解析 PPTX 幻灯片/版式 XML 结构树（背景、形状、图片、连接线、表格与嵌套组合坐标投影）。
package documents

import (
	"bytes"
	"encoding/xml"
	"strings"
)

const (
	maxPPTGroupDepth = 8
	maxPPTPageShapes = 256
)

type pptShape struct {
	kind       string // "shape" | "pic" | "table" | "line"
	isTextBox  bool
	phType     string
	phIdx      string
	rect       pptRect
	geom       string
	fill       pptFill
	stroke     pptStroke
	styleFill  string
	styleLine  string
	styleFont  string
	imgBaseDir string
	imgRels    map[string]ooxmlRel
	imgEmbed   string
	vAlign     string
	padSet     bool
	padL, padT float64
	padR, padB float64
	paras      []pptTextPara
	table      *pptTable
}

type pptParsedSlide struct {
	clrMap map[string]string
	bg     pptBackground
	shapes []pptShape
}

func parsePPTSlideXML(data []byte, env pptParseEnv) pptParsedSlide {
	var out pptParsedSlide
	// OOXML 中 clrMapOvr 位于 cSld 之后，需预提取覆盖色表再解析整页形状颜色。
	if ovr := extractPPTClrMap(data); len(ovr) > 0 {
		out.clrMap = ovr
		env.clrMap = ovr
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
		case "bg":
			out.bg = parsePPTBackground(dec, env)
		case "spTree":
			out.shapes = parsePPTShapeContainer(dec, "spTree", env, 0)
		}
	}
	return out
}

func parsePPTBackground(dec *xml.Decoder, env pptParseEnv) pptBackground {
	var bg pptBackground
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "extLst", "Fallback":
				_ = skipXMLElement(dec, t.Name.Local) // 跳过非标准扩展与回退子树，防背景被误覆盖
			case "solidFill":
				if f := parseDrawingSolidFill(dec, env); f.kind == "solid" {
					bg.fill = f
					bg.darkHint = isColorDark(f.color)
				}
			case "gradFill":
				if f, firstHex := parseDrawingGradFill(dec, env); f.kind == "grad" {
					bg.fill = f
					bg.darkHint = isColorDark(firstHex)
				}
			case "blipFill":
				if embed := parseDrawingBlipFill(dec); embed != "" {
					bg.fill = pptFill{
						kind:       "image",
						imgBaseDir: env.baseDir,
						imgRels:    env.rels,
						imgEmbed:   embed,
					}
				}
			case "bgRef":
				if col := parseDrawingFirstColorIn(dec, "bgRef", env); col != "" && !bg.hasFill() {
					bg.fill = pptFill{kind: "solid", color: col}
					bg.darkHint = isColorDark(col)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "bg" {
				return bg
			}
		}
	}
	return bg
}

func parsePPTShapeContainer(dec *xml.Decoder, endTag string, env pptParseEnv, depth int) []pptShape {
	if depth > maxPPTGroupDepth {
		_ = skipXMLElement(dec, endTag) // 超出安全嵌套深度后跳过整棵子树防栈溢出
		return nil
	}
	var shapes []pptShape
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "Fallback" || t.Name.Local == "extLst" {
				_ = skipXMLElement(dec, t.Name.Local) // 跳过 AlternateContent 兼容回退分支与扩展块
				continue
			}
			if len(shapes) >= maxPPTPageShapes {
				_ = skipXMLElement(dec, t.Name.Local) // 超出单页形状上限，截断后续图形保障性能
				continue
			}
			switch t.Name.Local {
			case "sp":
				shapes = append(shapes, parsePPTShapeElement(dec, "sp", env, false))
			case "cxnSp":
				shapes = append(shapes, parsePPTShapeElement(dec, "cxnSp", env, true))
			case "pic":
				shapes = append(shapes, parsePPTPicElement(dec, env))
			case "graphicFrame":
				if sh, ok := parsePPTGraphicFrame(dec, env); ok {
					shapes = append(shapes, sh)
				}
			case "grpSp":
				for _, ch := range parsePPTGroupShape(dec, env, depth+1) {
					if len(shapes) >= maxPPTPageShapes {
						break
					}
					shapes = append(shapes, ch)
				}
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return shapes
			}
		}
	}
	return shapes
}

func parsePPTGroupShape(dec *xml.Decoder, env pptParseEnv, depth int) []pptShape {
	if depth > maxPPTGroupDepth {
		_ = skipXMLElement(dec, "grpSp") // 超过组合嵌套上限，直接跳过子树
		return nil
	}
	var (
		grpRect, chRect pptRect
		children        []pptShape
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback", "extLst":
				_ = skipXMLElement(dec, t.Name.Local) // 跳过组内回退与扩展节点
			case "grpSpPr":
				grpRect, chRect = parsePPTGroupXfrm(dec)
			case "sp":
				children = append(children, parsePPTShapeElement(dec, "sp", env, false))
			case "cxnSp":
				children = append(children, parsePPTShapeElement(dec, "cxnSp", env, true))
			case "pic":
				children = append(children, parsePPTPicElement(dec, env))
			case "graphicFrame":
				if sh, ok := parsePPTGraphicFrame(dec, env); ok {
					children = append(children, sh)
				}
			case "grpSp":
				children = append(children, parsePPTGroupShape(dec, env, depth+1)...)
			}
		case xml.EndElement:
			if t.Name.Local == "grpSp" {
				projectGroupChildren(children, grpRect, chRect)
				return children
			}
		}
	}
	return children
}

func projectGroupChildren(children []pptShape, grpRect, chRect pptRect) {
	if !grpRect.valid || !chRect.valid || chRect.cx <= 0 || chRect.cy <= 0 {
		return
	}
	sx := grpRect.cx / chRect.cx
	sy := grpRect.cy / chRect.cy
	for i := range children {
		if !children[i].rect.valid {
			continue
		}
		children[i].rect.x = grpRect.x + (children[i].rect.x-chRect.x)*sx
		children[i].rect.y = grpRect.y + (children[i].rect.y-chRect.y)*sy
		children[i].rect.cx *= sx
		children[i].rect.cy *= sy
		children[i].rect.rotDeg += grpRect.rotDeg
	}
}

func parsePPTGroupXfrm(dec *xml.Decoder) (grpRect, chRect pptRect) {
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "xfrm":
				grpRect.rotDeg, grpRect.flipH, grpRect.flipV = parseXfrmTransformAttrs(t.Attr)
			case "off":
				if x, ok := parseInt64Attr(t.Attr, "x"); ok {
					grpRect.x = float64(x)
				}
				if y, ok := parseInt64Attr(t.Attr, "y"); ok {
					grpRect.y = float64(y)
				}
			case "ext":
				if cx, ok := parseInt64Attr(t.Attr, "cx"); ok && cx > 0 {
					grpRect.cx = float64(cx)
				}
				if cy, ok := parseInt64Attr(t.Attr, "cy"); ok && cy > 0 {
					grpRect.cy = float64(cy)
				}
				grpRect.valid = grpRect.cx > 0 && grpRect.cy > 0
			case "chOff":
				if x, ok := parseInt64Attr(t.Attr, "x"); ok {
					chRect.x = float64(x)
				}
				if y, ok := parseInt64Attr(t.Attr, "y"); ok {
					chRect.y = float64(y)
				}
			case "chExt":
				if cx, ok := parseInt64Attr(t.Attr, "cx"); ok && cx > 0 {
					chRect.cx = float64(cx)
				}
				if cy, ok := parseInt64Attr(t.Attr, "cy"); ok && cy > 0 {
					chRect.cy = float64(cy)
				}
				chRect.valid = chRect.cx > 0 && chRect.cy > 0
			}
		case xml.EndElement:
			if t.Name.Local == "grpSpPr" {
				return grpRect, chRect
			}
		}
	}
	return grpRect, chRect
}

func parsePPTShapeElement(dec *xml.Decoder, endTag string, env pptParseEnv, isLine bool) pptShape {
	sh := pptShape{kind: "shape"}
	if isLine {
		sh.kind, sh.geom = "line", "line"
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "extLst", "Fallback":
				_ = skipXMLElement(dec, t.Name.Local) // 跳过形状扩展与兼容回退块
			case "cNvSpPr":
				if v := attrVal(t.Attr, "txBox"); v == "1" || strings.EqualFold(v, "true") {
					sh.isTextBox = true
				}
			case "ph":
				sh.phType = attrVal(t.Attr, "type")
				sh.phIdx = attrVal(t.Attr, "idx")
			case "spPr":
				parsePPTShapeProps(dec, &sh, env)
			case "style":
				parsePPTShapeStyleRefs(dec, &sh, env)
			case "txBody":
				parsePPTTxBody(dec, &sh, env)
			}
		case xml.EndElement:
			if t.Name.Local == endTag {
				return sh
			}
		}
	}
	return sh
}

func parsePPTPicElement(dec *xml.Decoder, env pptParseEnv) pptShape {
	sh := pptShape{
		kind:       "pic",
		imgBaseDir: env.baseDir,
		imgRels:    env.rels,
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "extLst", "Fallback":
				_ = skipXMLElement(dec, t.Name.Local) // 跳过图片扩展元数据
			case "ph":
				sh.phType = attrVal(t.Attr, "type")
				sh.phIdx = attrVal(t.Attr, "idx")
			case "blipFill":
				if embed := parseDrawingBlipFill(dec); embed != "" {
					sh.imgEmbed = embed
				}
			case "spPr":
				parsePPTShapeProps(dec, &sh, env)
			}
		case xml.EndElement:
			if t.Name.Local == "pic" {
				return sh
			}
		}
	}
	return sh
}

func parsePPTGraphicFrame(dec *xml.Decoder, env pptParseEnv) (pptShape, bool) {
	sh := pptShape{kind: "table"}
	hasTable := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "ph":
				sh.phType = attrVal(t.Attr, "type")
				sh.phIdx = attrVal(t.Attr, "idx")
			case "xfrm":
				sh.rect = parseDrawingXfrm(dec, t.Attr)
			case "tbl":
				sh.table = parsePPTTable(dec, env)
				hasTable = true
			}
		case xml.EndElement:
			if t.Name.Local == "graphicFrame" {
				return sh, hasTable
			}
		}
	}
	return sh, hasTable
}

func parsePPTShapeProps(dec *xml.Decoder, sh *pptShape, env pptParseEnv) {
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "extLst", "effectLst":
				_ = skipXMLElement(dec, t.Name.Local) // 忽略特效和扩展节点，避免内部颜色干扰形状填充
			case "xfrm":
				sh.rect = parseDrawingXfrm(dec, t.Attr)
			case "prstGeom":
				sh.geom = attrVal(t.Attr, "prst")
			case "noFill":
				sh.fill = pptFill{kind: "none"}
			case "solidFill":
				sh.fill = parseDrawingSolidFill(dec, env)
			case "gradFill":
				f, _ := parseDrawingGradFill(dec, env)
				sh.fill = f
			case "blipFill":
				if embed := parseDrawingBlipFill(dec); embed != "" {
					sh.fill = pptFill{
						kind:       "image",
						imgBaseDir: env.baseDir,
						imgRels:    env.rels,
						imgEmbed:   embed,
					}
				}
			case "ln":
				sh.stroke = parseDrawingLine(dec, t.Attr, env)
			}
		case xml.EndElement:
			if t.Name.Local == "spPr" {
				return
			}
		}
	}
}

func parsePPTShapeStyleRefs(dec *xml.Decoder, sh *pptShape, env pptParseEnv) {
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "fillRef":
				idx, _ := parseIntAttr(t.Attr, "idx")
				if col := parseDrawingFirstColorIn(dec, "fillRef", env); idx > 0 && col != "" {
					sh.styleFill = col
				}
			case "lnRef":
				idx, _ := parseIntAttr(t.Attr, "idx")
				if col := parseDrawingFirstColorIn(dec, "lnRef", env); idx > 0 && col != "" {
					sh.styleLine = col
				}
			case "fontRef":
				if col := parseDrawingFirstColorIn(dec, "fontRef", env); col != "" {
					sh.styleFont = col
				}
			}
		case xml.EndElement:
			if t.Name.Local == "style" {
				return
			}
		}
	}
}

func parsePPTTxBody(dec *xml.Decoder, sh *pptShape, env pptParseEnv) {
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "bodyPr":
				switch strings.ToLower(attrVal(t.Attr, "anchor")) {
				case "ctr":
					sh.vAlign = "center"
				case "b":
					sh.vAlign = "flex-end"
				case "t":
					sh.vAlign = "flex-start"
				}
				if v, ok := parseInt64Attr(t.Attr, "lIns"); ok && v >= 0 {
					sh.padSet, sh.padL = true, clampFloat(float64(v)/12700.0, 0, 48)
				}
				if v, ok := parseInt64Attr(t.Attr, "tIns"); ok && v >= 0 {
					sh.padSet, sh.padT = true, clampFloat(float64(v)/12700.0, 0, 48)
				}
				if v, ok := parseInt64Attr(t.Attr, "rIns"); ok && v >= 0 {
					sh.padSet, sh.padR = true, clampFloat(float64(v)/12700.0, 0, 48)
				}
				if v, ok := parseInt64Attr(t.Attr, "bIns"); ok && v >= 0 {
					sh.padSet, sh.padB = true, clampFloat(float64(v)/12700.0, 0, 48)
				}
			case "p":
				sh.paras = append(sh.paras, parseDrawingParagraph(dec, env))
			}
		case xml.EndElement:
			if t.Name.Local == "txBody" {
				return
			}
		}
	}
}

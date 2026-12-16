// stream_overlay.go 实现 Markdown 段落的 Decode 彩色替身闪烁叠加层与 Pixel trail GPU 像素化+实心粒子飘散叠加层。
package markdown

import (
	"math"
	"time"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/ui/engines/markdown/syntax"
)

const (
	pixelParticleDuration = 240 * time.Millisecond
	pixelAlphaThreshold   = float32(105.0 / 255.0)
)

// pixelTrailShader 对画布上光栅化的真实字形按设备像素块做 2×2 降采样并硬阈值为纯实心硬边像素格，零灰边虚影。
// 实例数据 6 浮点：0,1=canvas 像素起点 (srcX,srcY)，2=cellPx，3=toneAlpha，4=threshold，5=保留位。
var pixelTrailShader = shader.MustCompile(`package main

var InkColor vec4

func Fragment(dst vec4, pos vec2) vec4 {
	sc := pixelScale()
	srcOrigin := vec2(instanceData(0), instanceData(1))
	cell := max(2.0, instanceData(2))
	tone := instanceData(3)
	thresh := instanceData(4)

	p := srcOrigin + pos*sc
	grid := floor(p/cell) * cell
	c0 := image0Sample(grid + vec2(cell*0.25, cell*0.25)).a
	c1 := image0Sample(grid + vec2(cell*0.75, cell*0.25)).a
	c2 := image0Sample(grid + vec2(cell*0.25, cell*0.75)).a
	c3 := image0Sample(grid + vec2(cell*0.75, cell*0.75)).a
	avg := (c0 + c1 + c2 + c3) * 0.25
	if avg <= thresh {
		return vec4(0.0)
	}
	outA := InkColor.a * tone
	return vec4(InkColor.rgb*outA, outA)
}
`)

var pixelTrailInkUniform = pixelTrailShader.Uniform("InkColor")

type streamOverlayState struct {
	active    bool
	cfg       syntax.StreamTextConfig
	darkMix   float32
	ink       style.Color
	front     float64
	fontFam   string
	fontSize  float32
	weight    int
	docSrc    string
	spans     []ui.Span
	paraStyle style.Attr
	align     style.Alignment
	noWrap    bool

	canvas      *ui.Canvas
	canvasW     int
	canvasH     int
	shaderVals  *shader.Values
	decodeCache map[decodeGlyphKey][]ui.Glyph
}

type decodeGlyphKey struct {
	ch     rune
	sizeQ  int
	weight int
}

type pixelGlyphEntry struct {
	ch      rune
	x, y    float32
	advance float32
	lineY   float32
	lineH   float32
	size    float32
	fine    bool
}

type particleGlyphEntry struct {
	globalIdx int
	x         float32
	baseline  float32
	advance   float32
	size      float32
	age       time.Duration
}

func textColorDarkMix(c style.Color) float32 {
	luma := (0.299*float32(c.R) + 0.587*float32(c.G) + 0.114*float32(c.B)) / 255.0
	t := (luma - 0.15) / 0.70
	if t < 0 {
		return 0
	}
	if t > 1 {
		return 1
	}
	return t
}

// buildStaticOverlayTypography 仅从纯值主题与块元数据拼装常量排版样式供 ui.ShapeRichTextWith 使用，
// 从类型上杜绝携带动态主题闭包的 style.Attr 流入常量样式解析器触发主线程 panic。
func (st *viewState) buildStaticOverlayTypography(r *blockRow) (paraStyle style.Attr, align style.Alignment, noWrap bool, ink style.Color, fontSize float32, weight int) {
	th := &st.th
	ink = th.Text
	if r.base.Color.A > 0 {
		ink = r.base.Color
	}
	fontSize = th.FontSize
	if r.base.Size > 0 {
		fontSize = r.base.Size
	}
	weight = r.base.Weight
	baseStyle := style.Of(
		style.FontSize(th.FontSize),
		style.LineHeight(th.LineHeight),
		optAttr(th.Font != "", style.Font(th.Font)),
		optAttr(th.LetterSpacing != 0, style.LetterSpacing(th.Em(th.LetterSpacing))),
	)
	if r.key.kind == parser.Heading {
		lvl := r.key.level - 1
		if lvl >= 0 && lvl < len(th.Headings) {
			h := th.Headings[lvl]
			if r.base.Color.A == 0 && h.Color.A > 0 {
				ink = h.Color
			}
			if r.key.listDepth > 0 {
				weight = 600
				return style.Of(baseStyle, style.FontWeight(style.Weight(600))), 0, false, ink, fontSize, weight
			}
			size := th.Em(h.Size)
			fontSize = size
			if h.Weight > 0 {
				weight = h.Weight
			}
			headingStyle := style.Of(
				baseStyle,
				style.FontSize(size),
				optAttr(h.Weight > 0, style.FontWeight(style.Weight(h.Weight))),
				optAttr(h.LineHeight != 0, style.LineHeight(h.LineHeight)),
				optAttr(h.LetterSpacing != 0, style.LetterSpacing(size*h.LetterSpacing)),
			)
			return headingStyle, 0, false, ink, fontSize, weight
		}
	}
	if r.cellStyle.isCell {
		align = r.cellStyle.align
		noWrap = r.cellStyle.noWrap
		if r.cellStyle.header && weight == 0 {
			weight = th.StrongWeight
		}
		cellStyle := style.Of(
			baseStyle,
			style.FontFeatures("tnum"),
			optAttr(r.cellStyle.header && th.StrongWeight > 0, style.FontWeight(style.Weight(th.StrongWeight))),
		)
		return cellStyle, align, noWrap, ink, fontSize, weight
	}
	return baseStyle, 0, false, ink, fontSize, weight
}

func (st *viewState) syncParagraphStreamOverlay(r *blockRow, hasOverlay bool, cfg syntax.StreamTextConfig, darkMix float32) {
	if !hasOverlay {
		if r.overlay != nil && r.overlay.active {
			r.overlay.active = false
			if r.textEl.Valid() {
				r.textEl.Repaint()
			}
		}
		return
	}
	if r.overlay == nil {
		r.overlay = &streamOverlayState{}
	}
	ov := r.overlay
	ov.active = true
	ov.cfg = cfg
	ov.darkMix = darkMix
	ov.front = st.reveal.FrontRunes()
	ov.fontFam = st.th.Font
	ov.docSrc = st.doc.Source()
	ov.spans = flattenParaSpans(&r.para, ov.spans[:0])
	ov.paraStyle, ov.align, ov.noWrap, ov.ink, ov.fontSize, ov.weight = st.buildStaticOverlayTypography(r)
	if r.textEl.Valid() {
		r.textEl.Repaint()
	}
}

func flattenParaSpans(p *para, dst []ui.Span) []ui.Span {
	out := dst[:0]
	for i := range p.Pieces {
		out = append(out, p.Pieces[i].Spans...)
	}
	return out
}

func paintPixelGlyphBatch(ov *streamOverlayState, painter *ui.Painter, rect ui.Rect, pixGlyphs []pixelGlyphEntry, minX, minY, maxX, maxY, scale, tone float32) {
	bandW := max(float32(4), maxX-minX)
	bandH := max(float32(4), maxY-minY)
	needW := max(64, min(((int(math.Ceil(float64(bandW*scale)))+63)/64)*64, 4096))
	needH := max(64, min(((int(math.Ceil(float64(bandH*scale)))+63)/64)*64, 4096))
	if ov.canvas == nil || ov.canvasW < needW || ov.canvasH < needH {
		ov.canvas = ui.NewCanvas(needW, needH)
		ov.canvasW, ov.canvasH = needW, needH
	}
	ov.canvas.Draw(painter, func(cp *ui.Painter) {
		for _, pg := range pixGlyphs {
			gs := ui.Shape(string(pg.ch), ui.Font{Family: ov.fontFam, Size: pg.size * scale, Weight: ov.weight})
			cp.Glyphs(gs, (pg.x-minX)*scale, (pg.y-minY)*scale, style.RGB(255, 255, 255))
		}
	})
	if ov.shaderVals == nil {
		ov.shaderVals = pixelTrailShader.NewValues()
	}
	ov.shaderVals.Color(pixelTrailInkUniform, ov.ink)
	quads := make([]ui.Rect, 0, len(pixGlyphs))
	data := make([]float32, 0, len(pixGlyphs)*6)
	for _, pg := range pixGlyphs {
		cellDIP := max(2.0/scale, float32(ov.cfg.PixelTrail.Pixel)/16.0*pg.size)
		if pg.fine {
			cellDIP = max(2.0/scale, cellDIP*0.5)
		}
		cellPx := max(float32(2.0), float32(math.Round(float64(cellDIP*scale))))
		q := ui.Rect{X: rect.X + pg.x - 1, Y: rect.Y + pg.lineY, W: pg.advance + 2, H: pg.lineH}
		srcX := (pg.x - 1 - minX) * scale
		srcY := (pg.lineY - minY) * scale
		quads = append(quads, q)
		data = append(data, srcX, srcY, cellPx, tone, pixelAlphaThreshold, 0)
	}
	pixelTrailShader.DrawInstances(painter, shader.Instances{
		Rects:  quads,
		Data:   data,
		Stride: 6,
	}, shader.Options{
		Values: ov.shaderVals,
		Images: [4]*ui.Bitmap{ov.canvas.Bitmap()},
	})
}

func paintPixelParticles(ov *streamOverlayState, painter *ui.Painter, rect ui.Rect, partGlyphs []particleGlyphEntry, scale, tone float32) {
	partCol := ov.ink.Alpha(tone)
	for _, pg := range partGlyphs {
		t := float64(pg.age) / float64(pixelParticleDuration)
		e := syntax.StreamEaseOut(t)
		cellDIP := max(2.0/scale, float32(ov.cfg.PixelTrail.Pixel)/16.0*pg.size)
		blockSize := cellDIP
		if t >= 0.5 {
			blockSize = max(1.0/scale, cellDIP*0.5)
		}
		for k := 0; k < ov.cfg.PixelTrail.Particles; k++ {
			h := syntax.StreamHash32(uint32(pg.globalIdx*13+k*37+5), 0x517cc1b7)
			ox := rect.X + pg.x + pg.advance*(0.15+0.68*float32(h&0xff)/255.0)
			oy := rect.Y + pg.baseline - pg.size*(0.10+0.38*float32((h>>8)&0xff)/255.0)
			driftX := float32((1.5 + 2.3*float64((h>>16)&0xff)/255.0) * float64(cellDIP) * e)
			driftY := float32((0.4 + 1.1*float64((h>>24)&0xff)/255.0) * float64(cellDIP) * e)
			px := float32(math.Round(float64((ox-driftX)*scale))) / scale
			py := float32(math.Round(float64((oy-driftY)*scale))) / scale
			painter.Fill(ui.Rect{X: px, Y: py, W: blockSize, H: blockSize}, partCol, 0)
		}
	}
}

func (st *viewState) attachParagraphStreamOverlay(r *blockRow, el ui.Element) {
	el.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		if r == nil || r.overlay == nil || !r.overlay.active || rect.W <= 0 || rect.H <= 0 {
			return
		}
		ov := r.overlay
		if len(ov.spans) == 0 {
			return
		}
		shapeW := rect.W
		if ov.noWrap {
			shapeW = 0
		}
		lay := ui.ShapeRichTextWith(ov.spans, ov.paraStyle, ui.TextShape{Width: shapeW, Align: ov.align})
		if lay == nil || len(lay.Lines) == 0 {
			return
		}
		now := painter.Now()
		switch ov.cfg.Effect {
		case syntax.StreamEffectDecode:
			flickerMs := max(int64(20), int64(ov.cfg.Decode.Flicker))
			tick := int(now.UnixMilli() / flickerMs)
			tail := float64(ov.cfg.Decode.Tail)
			if ov.decodeCache == nil {
				ov.decodeCache = make(map[decodeGlyphKey][]ui.Glyph, 64)
			}
			for li := range lay.Lines {
				line := &lay.Lines[li]
				for _, g := range line.Glyphs {
					if g.Cluster < 0 || g.Cluster >= len(lay.Runes) {
						continue
					}
					orig := lay.Runes[g.Cluster]
					if unicode.IsSpace(orig) {
						continue
					}
					srcOff := r.para.SourceAt(ov.docSrc, g.Cluster, false)
					globalIdx := st.reveal.RuneIndexAt(srcOff)
					dist := ov.front - float64(globalIdx)
					if dist < 0 || dist >= tail {
						continue
					}
					standIn := syntax.DecodeStandInRune(orig, globalIdx, tick)
					gSize := g.Size
					if gSize <= 0 {
						gSize = ov.fontSize
					}
					key := decodeGlyphKey{ch: standIn, sizeQ: int(math.Round(float64(gSize * 4))), weight: ov.weight}
					glyphs, ok := ov.decodeCache[key]
					if !ok {
						glyphs = ui.Shape(string(standIn), ui.Font{Family: ov.fontFam, Size: gSize, Weight: ov.weight})
						ov.decodeCache[key] = glyphs
					}
					if len(glyphs) == 0 {
						continue
					}
					var standAdv float32
					for _, sg := range glyphs {
						standAdv += sg.Advance
					}
					drawX := rect.X + g.X + (g.Advance-standAdv)*0.5
					drawY := rect.Y + g.Y
					col := syntax.DecodeColor(dist, ov.darkMix, ov.cfg.Decode)
					painter.Glyphs(glyphs, drawX, drawY, col)
				}
			}

		case syntax.StreamEffectPixelTrail:
			coarse := ov.cfg.PixelTrail.Width
			fine := (coarse + 1) / 2
			totalTail := float64(coarse + fine)
			scale := painter.Scale()
			if scale <= 0 {
				scale = 1
			}
			tone := float32(ov.cfg.PixelTrail.Tone) / 100.0
			var pixGlyphs []pixelGlyphEntry
			var partGlyphs []particleGlyphEntry
			var minX, minY, maxX, maxY float32
			hasBand := false

			for li := range lay.Lines {
				line := &lay.Lines[li]
				for _, g := range line.Glyphs {
					if g.Cluster < 0 || g.Cluster >= len(lay.Runes) {
						continue
					}
					orig := lay.Runes[g.Cluster]
					if unicode.IsSpace(orig) {
						continue
					}
					srcOff := r.para.SourceAt(ov.docSrc, g.Cluster, false)
					globalIdx := st.reveal.RuneIndexAt(srcOff)
					dist := ov.front - float64(globalIdx)
					gSize := g.Size
					if gSize <= 0 {
						gSize = ov.fontSize
					}
					if dist >= 0 && dist < totalTail {
						pixGlyphs = append(pixGlyphs, pixelGlyphEntry{
							ch: orig, x: g.X, y: g.Y, advance: g.Advance,
							lineY: line.Y, lineH: line.Height, size: gSize,
							fine: dist >= float64(coarse),
						})
						gx0, gy0 := g.X-2, line.Y-2
						gx1, gy1 := g.X+g.Advance+2, line.Y+line.Height+2
						if !hasBand {
							minX, minY, maxX, maxY, hasBand = gx0, gy0, gx1, gy1, true
						} else {
							minX, minY = min(minX, gx0), min(minY, gy0)
							maxX, maxY = max(maxX, gx1), max(maxY, gy1)
						}
					}
					if ov.cfg.PixelTrail.Particles > 0 {
						if birth := st.reveal.BirthAt(srcOff); !birth.IsZero() {
							age := now.Sub(birth)
							if age >= 0 && age < pixelParticleDuration {
								partGlyphs = append(partGlyphs, particleGlyphEntry{
									globalIdx: globalIdx, x: g.X, baseline: g.Y,
									advance: g.Advance, size: gSize, age: age,
								})
							}
						}
					}
				}
			}

			if len(pixGlyphs) > 0 && hasBand {
				paintPixelGlyphBatch(ov, painter, rect, pixGlyphs, minX, minY, maxX, maxY, scale, tone)
			}
			if len(partGlyphs) > 0 {
				paintPixelParticles(ov, painter, rect, partGlyphs, scale, tone)
			}
		}
	})
}

// motion_scroll_text.go 实现纯 GPU 边缘渐隐与悬停跑马灯文字（零 CPU ClipMask），软件后端走无解释器逐字透明渲染。
package anim

import (
	"math"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// plumeEdgeFadeTextShader 在 GPU 片段阶段按水平位置柔化字形透明度：
// 左缘 [0, LeftFade] 线性淡入，右缘 [FadeStart, FadeEnd] 线性淡出，[FadeEnd, 1] 彻底清空供悬停按钮让位。
var plumeEdgeFadeTextShader = shader.MustCompile(`package main

var TextColor vec4
var BoxWidth float
var LeftFade float
var FadeStart float
var FadeEnd float

func Fragment(dst vec4, pos vec2) vec4 {
	u := pos.x / max(BoxWidth, 1.0)
	a := 1.0
	if LeftFade > 0.002 {
		a = min(a, clamp(u/LeftFade, 0.0, 1.0))
	}
	if FadeEnd < 0.999 && u >= FadeEnd {
		a = 0.0
	} else if FadeEnd > FadeStart+0.0005 {
		a = min(a, clamp((FadeEnd-u)/(FadeEnd-FadeStart), 0.0, 1.0))
	}
	col := TextColor
	col.a *= a
	return vec4(col.rgb*col.a, col.a)
}
`)

var (
	plumeEdgeFadeTextColor = plumeEdgeFadeTextShader.Uniform("TextColor")
	plumeEdgeFadeBoxWidth  = plumeEdgeFadeTextShader.Uniform("BoxWidth")
	plumeEdgeFadeLeft      = plumeEdgeFadeTextShader.Uniform("LeftFade")
	plumeEdgeFadeStart     = plumeEdgeFadeTextShader.Uniform("FadeStart")
	plumeEdgeFadeEnd       = plumeEdgeFadeTextShader.Uniform("FadeEnd")
)

// PlumeScrollText 画一行可能装不下的名字：装不下时右缘 22px 柔化渐隐（不画省略号）；
// active（所在行悬停）时停 300ms，再以 46px/s 向左滚两遍（间隔 44px），滚动期间左边补 13px 渐隐。
func PlumeScrollText[T ui.StringValue, C ColorValue, A ui.BoolValue](key string, text T, fontSize float32, weight s.Weight, col C, active A, reduced bool) ui.Element {
	return plumeScrollTextCore(key, text, fontSize, weight, col, active, active, 0, reduced, false, s.Color{})
}

// PlumeScrollTextWithClear 在 PlumeScrollText 基础上支持悬停控件让位：
// reveal 为真时把右端 hoverClear 像素整段清空再向左 22px 柔化渐隐，使按钮下方不透出残字。
func PlumeScrollTextWithClear[T ui.StringValue, C ColorValue, A, R ui.BoolValue](
	key string,
	text T,
	fontSize float32,
	weight s.Weight,
	col C,
	active A,
	reveal R,
	hoverClear float32,
	reduced bool,
) ui.Element {
	return plumeScrollTextCore(key, text, fontSize, weight, col, active, reveal, hoverClear, reduced, false, s.Color{})
}

func plumeScrollTextCore[T ui.StringValue, C ColorValue, A, R ui.BoolValue, SC ColorValue](
	key string,
	text T,
	fontSize float32,
	weight s.Weight,
	colVal C,
	active A,
	reveal R,
	hoverClear float32,
	reduced, strike bool,
	strikeColVal SC,
) ui.Element {
	const gap float32 = 44
	const speed = 46.0
	const startDelay = 300 * time.Millisecond
	const leftFadeDur = 150 * time.Millisecond

	readText, _, textStatic := stringValueReader(text)
	readCol, _, _ := colorValueReader(colVal)
	readStrikeCol, _, _ := colorValueReader(strikeColVal)
	readActive, _, _ := motion.BoolValueReader(active)
	readReveal, _, _ := motion.BoolValueReader(reveal)
	readRed := reducedReader(reduced)

	c := ui.Current()
	initCol, initStrikeCol := ui.Untrack(readCol), ui.Untrack(readStrikeCol)
	textStyle := s.Of(s.FontSize(fontSize), s.FontWeight(weight), s.LineHeight(1.2))
	if strike && !(initStrikeCol.A > 0 && initStrikeCol != initCol) {
		textStyle = s.Of(textStyle, s.Strikethrough(true))
	}
	clearPx := max(float32(0), hoverClear)

	curText := ui.Untrack(readText)
	cachedLayout := c.ShapeText(curText, textStyle, 0)
	cachedStr := curText
	cachedFont := ""
	if th := ui.Untrack(c.Theme); th != nil {
		cachedFont = th.Font
	}
	textWSig := ui.NewSignal(cachedLayout.Width)

	boxH := max(fontSize*1.2, cachedLayout.Height)
	wrap := ui.Box().Key(key).Style(
		s.Grow(1), s.MinWidth(0), s.Height(boxH), s.Justify(s.Center), s.Overflow(s.Clip),
	).Role(ui.RoleText).Label(text)
	wrapSize := wrap.Size()
	theme.RepaintOnTheme(wrap)

	if !textStatic {
		ui.Watch(readText, func(next, _ string) {
			curText = next
			l := c.ShapeText(next, textStyle, 0)
			cachedLayout, cachedStr = l, next
			textWSig.Set(l.Width)
			wrap.Repaint()
		})
	}

	clearAnim := theme.AnimateToOrJump(func() float32 {
		boxW := wrapSize.Get().Width
		tw := textWSig.Get()
		unread := boxW > 10 && tw > max(float32(0), boxW-clearPx)+1
		if readReveal() && clearPx > 0.5 && unread {
			return min(boxW*0.80, clearPx)
		}
		return 0
	}, HoverFadeAnimation(), func() bool {
		// 退出悬停时行尾时间标签已瞬间回归占宽，清空区必须当帧立即归零，避免与时间标签叠加出大片空洞。
		return readRed() || !readReveal()
	})

	scrollingMemo := ui.NewMemo(func() bool {
		if readRed() || !readActive() {
			return false
		}
		boxW := wrapSize.Get().Width
		tw := textWSig.Get()
		return boxW > 10 && tw > max(float32(0), boxW-clearPx)+1
	})

	var scrollStart time.Time
	isScrolling := ui.Untrack(scrollingMemo.Get)
	if isScrolling {
		scrollStart = c.Now()
	}
	ui.Watch(scrollingMemo.Get, func(nowScroll, _ bool) {
		isScrolling = nowScroll
		if nowScroll {
			scrollStart = c.Now()
		} else {
			scrollStart = time.Time{}
		}
		wrap.Repaint()
	})
	ui.Watch(clearAnim.Get, func(_, _ float32) {
		wrap.Repaint()
	})

	runs := &textGlyphRunCache{}
	values := plumeEdgeFadeTextShader.NewValues()

	wrap.Draw(func(painter *ui.Painter, r ui.Rect) {
		str := curText
		if str == "" || r.W <= 0 {
			return
		}
		col, strikeCol := ui.Untrack(readCol), ui.Untrack(readStrikeCol)
		separateStrike := strike && strikeCol.A > 0 && strikeCol != col
		font := ""
		if th := painter.Theme(); th != nil {
			font = th.Font
		}
		if cachedLayout == nil || cachedStr != str || cachedFont != font {
			cachedLayout = painter.ShapeText(str, textStyle, 0)
			cachedStr, cachedFont = str, font
		}
		textW, textH := cachedLayout.Width, cachedLayout.Height
		drawY := r.Y + (r.H-textH)/2
		clearAnimPx := clearAnim.Peek()
		clipped := r.W > 10 && textW > r.W+1
		needRightFade := clipped || clearAnimPx > 0.5

		if !(r.W > 10 && (needRightFade || isScrolling)) {
			painter.Text(cachedLayout, r.X, drawY, col)
			if separateStrike {
				painter.Fill(ui.Rect{X: r.X, Y: drawY + textH*0.54, W: textW, H: 1}, strikeCol, 0)
			}
			return
		}

		clearFrac := min(float32(0.85), clearAnimPx/r.W)
		fadeEnd := max(float32(0), 1-clearFrac)
		rightFadeW := float32(28.0)
		if !clipped && clearAnimPx > 0 {
			rightFadeW = min(rightFadeW, clearAnimPx+12)
		}
		rightFrac := min(fadeEnd*0.65, rightFadeW/r.W)
		fadeStart := max(float32(0), fadeEnd-rightFrac)

		distance := textW + gap
		cycle := time.Duration(max(2.2, float64(distance)/speed) * float64(time.Second))

		var shift, leftFrac float32
		if isScrolling && !scrollStart.IsZero() {
			elapsed := painter.Now().Sub(scrollStart)
			totalMove := 2 * cycle
			maxLeft := min(float32(0.25), 13.0/max(r.W, 1))
			if elapsed < startDelay+totalMove+leftFadeDur {
				painter.AnimationFrameRate(DecorativeFrameRate)
			}
			switch {
			case elapsed <= startDelay:
				shift, leftFrac = 0, 0
			case elapsed < startDelay+totalMove:
				moved := elapsed - startDelay
				shift = float32(math.Mod(float64(moved)/float64(cycle)*float64(distance), float64(distance)))
				if moved < leftFadeDur {
					leftFrac = maxLeft * float32(moved) / float32(leftFadeDur)
				} else {
					leftFrac = maxLeft
				}
			case elapsed < startDelay+totalMove+leftFadeDur:
				rem := elapsed - (startDelay + totalMove)
				leftFrac = maxLeft * (1 - float32(rem)/float32(leftFadeDur))
			}
		}

		if painter.Accelerated() {
			values.
				Color(plumeEdgeFadeTextColor, col).
				Float(plumeEdgeFadeBoxWidth, max(r.W, 1)).
				Float(plumeEdgeFadeLeft, leftFrac).
				Float(plumeEdgeFadeStart, fadeStart).
				Float(plumeEdgeFadeEnd, fadeEnd)
			plumeEdgeFadeTextShader.Fill(painter, r, shader.Options{Values: values}, func() {
				x1 := r.X - shift
				if x1+textW > r.X {
					painter.Text(cachedLayout, x1, drawY, col)
				}
				if x2 := x1 + distance; shift > 0.5 && x2 < r.X+r.W {
					painter.Text(cachedLayout, x2, drawY, col)
				}
			})
			if separateStrike {
				values.Color(plumeEdgeFadeTextColor, strikeCol)
				strikeY := drawY + textH*0.54
				plumeEdgeFadeTextShader.Fill(painter, r, shader.Options{Values: values}, func() {
					x1 := r.X - shift
					if x1+textW > r.X {
						painter.Fill(ui.Rect{X: x1, Y: strikeY, W: textW, H: 1}, strikeCol, 0)
					}
					if x2 := x1 + distance; shift > 0.5 && x2 < r.X+r.W {
						painter.Fill(ui.Rect{X: x2, Y: strikeY, W: textW, H: 1}, strikeCol, 0)
					}
				})
			}
			return
		}

		clipW := r.W * fadeEnd
		if clipW <= 0.5 {
			return
		}
		runs.ensureRuneMids(painter, str, fontSize, weight)
		invBoxW := float32(1.0) / max(r.W, float32(1))
		baseAlpha := float32(col.A) / 255.0
		drawCopy := func(originX float32) {
			painter.TextColored(cachedLayout, originX, drawY, col, func(runeIdx int) (s.Color, bool) {
				if runeIdx < 0 || runeIdx >= len(runs.midX) {
					return col, false
				}
				u := (originX + runs.midX[runeIdx] - r.X) * invBoxW
				a := edgeFadeAlphaAt(u, leftFrac, fadeStart, fadeEnd)
				if a < 0.999 {
					return col.Alpha(baseAlpha * a), true
				}
				return col, true
			})
			if separateStrike {
				painter.Fill(ui.Rect{X: originX, Y: drawY + textH*0.54, W: textW, H: 1}, strikeCol, 0)
			}
		}
		painter.Clip(ui.Rect{X: r.X, Y: r.Y, W: clipW, H: r.H}, 0, func() {
			x1 := r.X - shift
			if x1+textW > r.X {
				drawCopy(x1)
			}
			if x2 := x1 + distance; shift > 0.5 && x2 < r.X+clipW {
				drawCopy(x2)
			}
		})
	})
	return wrap
}

func edgeFadeAlphaAt(u, leftFade, fadeStart, fadeEnd float32) float32 {
	a := float32(1.0)
	if leftFade > 0.002 {
		if v := u / leftFade; v < a {
			a = max(float32(0), v)
		}
	}
	if fadeEnd < 0.999 && u >= fadeEnd {
		return 0
	}
	if fadeEnd > fadeStart+0.0005 {
		if v := (fadeEnd - u) / (fadeEnd - fadeStart); v < a {
			a = max(float32(0), v)
		}
	}
	return a
}

type textGlyphRunCache struct {
	text     string
	font     string
	fontSize float32
	weight   s.Weight
	midX     []float32
}

func (gc *textGlyphRunCache) ensureRuneMids(painter *ui.Painter, text string, fontSize float32, weight s.Weight) {
	font := ""
	if th := painter.Theme(); th != nil {
		font = th.Font
	}
	if gc.text == text && gc.font == font && gc.fontSize == fontSize && gc.weight == weight && len(gc.midX) > 0 {
		return
	}
	gc.text, gc.font, gc.fontSize, gc.weight = text, font, fontSize, weight
	gc.midX = gc.midX[:0]
	if text == "" {
		return
	}
	st := s.Of(s.FontSize(fontSize), s.FontWeight(weight), s.LineHeight(1.2))
	prevX := float32(0)
	for i := 0; i < len(text); {
		_, sz := utf8.DecodeRuneInString(text[i:])
		next := i + sz
		w := painter.ShapeText(text[:next], st, 0).Width
		gc.midX = append(gc.midX, (prevX+w)*0.5)
		prevX = w
		i = next
	}
}

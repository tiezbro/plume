// tuning_stage.go 提供明暗自适应的一体化清透圆角渐变大舞台（TuningStage），
// 复用于「设置 › 流式对话」与「设置 › 交互动效」，统一上方实时体验舞台与下方参数控制台的视觉容器。
package form

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/ui/tokens/theme"
)

// tuningStageBackdropShader 绘制一体化清透氛围舞台：
// 浅色模式采用晨雾珍珠乳白底座配上方极淡冰川晴空蓝与暖晨曦柔光，自然融于纯白调参台；
// 深色模式通过 DarkMix 丝滑过渡为静谧深炭玻璃底配冷蓝暖琥珀氛围光。
var tuningStageBackdropShader = shader.MustCompile(`package main

var DarkMix float

func smooth01(t float) float {
	c := clamp(t, 0.0, 1.0)
	return c * c * (3.0 - 2.0*c)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	u := pos.x / max(sz.x, 1.0)
	v := pos.y / max(sz.y, 1.0)

	dLeft := length(vec2((u-0.08)/0.52, (v-0.18)/0.38))
	dRight := length(vec2((u-0.92)/0.52, (v-0.18)/0.38))
	dWarm := length(vec2((u-0.48)/0.48, (v-0.02)/0.28))

	wLeft := smooth01(1.0 - dLeft)
	wRight := smooth01(1.0 - dRight)
	wWarm := smooth01(1.0 - dWarm)
	topFade := smooth01((0.64 - v) / 0.28)

	lightCol := vec3(1.0, 1.0, 1.0)
	lightCol = mix(lightCol, vec3(0.915, 0.955, 0.996), wLeft*0.72*topFade)
	lightCol = mix(lightCol, vec3(0.918, 0.948, 0.996), wRight*0.66*topFade)
	lightCol = mix(lightCol, vec3(0.996, 0.946, 0.918), wWarm*0.58*topFade)

	darkCol := vec3(0.112, 0.116, 0.128)
	darkCol += vec3(0.19, 0.34, 0.50) * wLeft * topFade * 0.72
	darkCol += vec3(0.18, 0.31, 0.48) * wRight * topFade * 0.68
	darkCol = mix(darkCol, vec3(0.32, 0.16, 0.095), wWarm*0.65*topFade)

	col := clamp(mix(lightCol, darkCol, clamp(DarkMix, 0.0, 1.0)), vec3(0.0), vec3(1.0))
	return vec4(col, 1.0)
}
`)

var tuningStageDarkMixUniform = tuningStageBackdropShader.Uniform("DarkMix")

// TuningStageSpec 描述一体化渐变大舞台的键值、上方预览区与下方调参控制区构造器。
type TuningStageSpec struct {
	Key      string
	Preview  func()
	Controls func()
}

// TuningStage 渲染圆角 16 DIP 的一体化清透渐变舞台卡片，随 DarkMix 自适应明暗光晕且稳态 0fps。
func TuningStage(spec TuningStageSpec) ui.Element {
	r := theme.Reader()
	vals := tuningStageBackdropShader.NewValues()
	stageCard := ui.Column().Key(spec.Key).Style(
		s.Width(s.Fill), s.Radius(16), s.Overflow(s.Clip),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)
			bd := s.RGBA(15, 23, 42, 0.06).Mix(cur.LineSoft, cur.DarkMix)
			return s.Of(s.Background(bg), s.BorderColor(bd), theme.CardShadowAttr(cur.DarkMix))
		}),
	)
	theme.RepaintOn(stageCard, r)
	stageCard.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		cur := r.Peek()
		vals.Float(tuningStageDarkMixUniform, cur.DarkMix)
		tuningStageBackdropShader.Draw(painter, rect, shader.Options{Values: vals, Radius: 16})
	})
	stageCard.Children(func() {
		if spec.Preview != nil {
			spec.Preview()
		}
		if spec.Controls != nil {
			spec.Controls()
		}
	})
	return stageCard
}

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
// 以当前色板的 SettingsCard 为底座，按 DarkMix 与 Accent 在顶部叠加轻柔冷暖氛围光，
// 既保留默认浅/深色的通透光晕，也让浅色/深色皮肤与自定义基底色自然承接。
var tuningStageBackdropShader = shader.MustCompile(`package main

var DarkMix float
var BaseBg vec4
var Accent vec4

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

	dm := clamp(DarkMix, 0.0, 1.0)
	baseCol := BaseBg.rgb
	coolGlow := mix(baseCol, Accent.rgb, mix(0.11, 0.24, dm))
	warmTarget := mix(vec3(0.996, 0.946, 0.918), vec3(0.32, 0.16, 0.095), dm)
	warmGlow := mix(baseCol, warmTarget, mix(0.24, 0.30, dm))

	col := baseCol
	col = mix(col, coolGlow, wLeft*0.72*topFade)
	col = mix(col, coolGlow, wRight*0.62*topFade)
	col = mix(col, warmGlow, wWarm*0.52*topFade)
	return vec4(clamp(col, vec3(0.0), vec3(1.0)), 1.0)
}
`)

var (
	tuningStageDarkMixUniform = tuningStageBackdropShader.Uniform("DarkMix")
	tuningStageBaseBgUniform  = tuningStageBackdropShader.Uniform("BaseBg")
	tuningStageAccentUniform  = tuningStageBackdropShader.Uniform("Accent")
)

// TuningStageSpec 描述一体化渐变大舞台的键值、上方预览区与下方调参控制区构造器。
type TuningStageSpec struct {
	Key      string
	Preview  func()
	Controls func()
}

// TuningStage 渲染圆角 16 DIP 的一体化清透渐变舞台卡片，随色板底座与 DarkMix 自适应明暗光晕且稳态 0fps。
func TuningStage(spec TuningStageSpec) ui.Element {
	r := theme.Reader()
	vals := tuningStageBackdropShader.NewValues()
	stageCard := ui.Column().Key(spec.Key).Style(
		s.Width(s.Fill), s.Radius(16), s.Overflow(s.Clip),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.SettingsCard), s.BorderColor(cur.SettingsCardBorder), theme.CardShadowAttr(cur.DarkMix))
		}),
	)
	theme.RepaintOn(stageCard, r)
	stageCard.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		cur := r.Peek()
		baseBg := cur.SettingsBg.Mix(cur.SettingsCard, float32(cur.SettingsCard.A)/255)
		vals.Float(tuningStageDarkMixUniform, cur.DarkMix)
		vals.Color(tuningStageBaseBgUniform, baseBg)
		vals.Color(tuningStageAccentUniform, cur.Accent.Alpha(1))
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

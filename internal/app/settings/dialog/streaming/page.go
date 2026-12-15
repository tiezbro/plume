// page.go 装配「设置 › 流式对话」完整页面：顶部概述、一体化渐变预览与调参舞台以及真实对话等待态联动分组。
package streaming

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildPage 渲染「设置 › 流式对话」完整页面并自动启动首轮预览重播。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	myGen := st.mount(host, m)

	// 挂载后在下一帧启动首轮预览播放，避免构建阶段触发响应式写信号；若已离页则跳过。
	c.Post(func() {
		if st.mountGen != myGen {
			return
		}
		st.StartReplay(c, m, true)
	})

	ui.Column().Key("settings-streaming-page").Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
		// 1. 全站统一设置页头（图标徽章 + 标题/说明 + 右侧「恢复默认」轻按钮）。
		kit.SettingsPageHeader(table.PageHeaderSpec{
			Key:      "streaming-header",
			Icon:     icons.Activity,
			Title:    func() string { return m.SettingsStreamingTitle() },
			Subtitle: func() string { return m.SettingsStreamingSubtitle() },
			Actions: func() {
				action.Button(action.ButtonSpec{
					Key:     "stream-reset-all-btn",
					Label:   func() string { return m.SettingsStreamingResetAllShort() },
					Tooltip: func() string { return m.SettingsStreamingResetAllDetail() },
					Icon:    icons.RotateCcw,
					Tone:    action.ToneOutline,
					Size:    action.SizeMD,
					OnClick: func() {
						st.ResetAllEffects(c, m)
					},
				})
			},
		})

		// 2. 一体化圆角清透大舞台（浅色晨雾珍珠柔光 / 深色静谧暗调，随 DarkMix 自适应）：上方实时预览卡片 + 下方调参控制台。
		vals := stageBackdropShader.NewValues()
		stageCard := ui.Column().Key("stream-studio-card").Style(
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
			vals.Float(stageDarkMixUniform, cur.DarkMix)
			stageBackdropShader.Draw(painter, rect, shader.Options{Values: vals, Radius: 16})
		})
		stageCard.Children(func() {
			buildPreviewStage(m, st, host)
			buildTuningPanel(m, st)
		})

		// 3. 真实对话联动分组：5 款实时可视化流式等待指示器卡片选择器。
		buildWaitIndicatorSection(c, m, st, host)
	})
}

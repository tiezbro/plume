// page.go 装配「设置 › 交互动效」完整页面：统一页头、一体化清透渐变舞台（微型工作台 + 方案调参）与辅助功能分组。
package motion

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
)

// BuildPage 渲染「设置 › 交互动效」完整页面。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	st.mount(host)

	reduceLabels := []string{
		m.SettingsReduceMotionSystem(),
		m.SettingsReduceMotionOn(),
		m.SettingsReduceMotionOff(),
	}

	ui.Column().Key("settings-motion-page").Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
		// 1. 全站统一设置页头（Zap 图标徽章 + 标题/说明 + 右侧唯一「恢复默认」按钮）。
		kit.SettingsPageHeader(table.PageHeaderSpec{
			Key:      "motion-header",
			Icon:     icons.Zap,
			Title:    func() string { return m.SettingsMotionTitle() },
			Subtitle: func() string { return m.SettingsMotionSubtitle() },
			Actions: func() {
				action.Button(action.ButtonSpec{
					Key:     "motion-reset-all-btn",
					Label:   func() string { return m.SettingsMotionResetShort() },
					Tooltip: func() string { return m.SettingsMotionResetDetail() },
					Icon:    icons.RotateCcw,
					Tone:    action.ToneOutline,
					Size:    action.SizeMD,
					OnClick: func() {
						st.ResetAll(m)
					},
				})
			},
		})

		// 2. 复用 L2 一体化圆角清透渐变大舞台：上方实时可交互微型工作台 + 下方 5 方案与丝滑调参台。
		form.TuningStage(form.TuningStageSpec{
			Key:      "motion-studio-card",
			Preview:  func() { buildPreviewStage(m, st) },
			Controls: func() { buildMotionControlsPanel(m, st) },
		})

		// 3. 辅助功能分组：承接从「外观」迁入的「减少动态效果」三态控制。
		kit.SettingsSectionBlock(m.SettingsMotionAccessibilityGroup(), func() {
			kit.SettingsRowIcon(icons.Sparkles, m.SettingsReduceMotionTitle(), m.SettingsReduceMotionDetail(), func() {
				rmSig := ui.NewSignal(reduceModeIndex(st.reduceModeSig.Peek()))
				ui.Watch(st.reduceModeSig.Get, func(mode, _ string) {
					idx := reduceModeIndex(mode)
					if rmSig.Peek() != idx {
						rmSig.Set(idx)
					}
				})
				anim.PlumeSegmented("set-reducemotion", rmSig, reduceLabels, false, func(idx int) {
					if idx >= 0 && idx < len(kit.ReduceMotionValues) {
						st.SetReduceMotion(kit.ReduceMotionValues[idx])
					}
				})
			})
		})
	})
}

func reduceModeIndex(mode string) int {
	for i, v := range kit.ReduceMotionValues {
		if v == mode {
			return i
		}
	}
	return 0
}

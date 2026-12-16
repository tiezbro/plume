// page.go 装配「设置 › 阅读排版」完整页面：统一页头与一体化清透渐变舞台（实时预览卡 + 方案调参）。
package reading

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
)

// BuildPage 渲染「设置 › 阅读排版」完整页面。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	st.mount(host)

	ui.Column().Key("settings-reading-page").Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
		kit.SettingsPageHeader(table.PageHeaderSpec{
			Key:      "reading-header",
			Icon:     icons.BookOpen,
			Title:    func() string { return m.SettingsReadingTitle() },
			Subtitle: func() string { return m.SettingsReadingSubtitle() },
			Actions: func() {
				action.Button(action.ButtonSpec{
					Key:     "reading-reset-all-btn",
					Label:   func() string { return m.SettingsReadingResetShort() },
					Tooltip: func() string { return m.SettingsReadingResetDetail() },
					Icon:    icons.RotateCcw,
					Tone:    action.ToneOutline,
					Size:    action.SizeMD,
					OnClick: func() { st.ResetAll(m) },
				})
			},
		})

		form.TuningStage(form.TuningStageSpec{
			Key:      "reading-studio-card",
			Preview:  func() { buildPreviewStage(m, st) },
			Controls: func() { buildControlsPanel(m, st) },
		})
	})
}

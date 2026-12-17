// section.go 提供带分组标题与行分隔线的设置分组块（SectionBlock）与设置行（SettingRow）分子组件。
package table

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

var (
	sectionOuterStyle       = s.Of(s.Width(s.Fill), s.Gap(theme.Space8))
	sectionHeadRowStyle     = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space4), s.Gap(theme.Space8))
	sectionTitleBaseStyle   = s.Of(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.LetterSpacing(0.32), s.Grow(1), s.MinWidth(0))
	sectionActionWrapStyle  = s.NoShrink(true)
	sectionCardBaseStyle    = s.Of(s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space4, 0), s.Gap(theme.Space2), s.Overflow(s.Clip))
	settingRowStyle         = s.Of(s.Width(s.Fill), s.Wrap(true), s.Padding(12, theme.Space16), s.GapX(theme.Space16), s.GapY(theme.Space8), s.Align(s.Center))
	settingLeadStyle        = s.Of(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Start), s.Gap(theme.Space12))
	settingRowIconWrapStyle = s.Of(s.Width(18), s.Height(18), s.Margin(2, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	settingMetaStyle        = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(3))
	settingTitleBaseStyle   = s.Of(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.LineHeight(1.35))
	settingDetailBaseStyle  = s.Of(s.FontSize(theme.FontCaption), s.LineHeight(1.48))
	settingControlWrapStyle = s.Of(s.NoShrink(true), s.MaxWidth(s.Percent(100)))
)

// SectionBlock 渲染带分组标题的清透设置列表容器（浅色纯白浮卡、无内部冗余间隔线）。
func SectionBlock(title string, rows func()) {
	SectionBlockWithAction(title, nil, rows)
}

// SectionBlockWithAction 渲染带分组标题与可选右侧头部操作（如独立「恢复默认」）的设置分组容器。
func SectionBlockWithAction(title string, headerAction func(), rows func()) {
	var titleFn func() string
	if title != "" {
		titleFn = func() string { return title }
	}
	ReactiveSectionBlock(titleFn, headerAction, rows)
}

// SectionHeader 渲染设置分组标准顶栏：左侧浅灰小号响应式分组标题，右侧可选头部操作槽。
func SectionHeader(titleFn func() string, headerAction func()) {
	if titleFn == nil && headerAction == nil {
		return
	}
	r := theme.Reader()
	ui.Row().Style(sectionHeadRowStyle).Children(func() {
		if titleFn != nil {
			ui.Text(titleFn).Style(sectionTitleBaseStyle, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		} else {
			ui.Spacer()
		}
		if headerAction != nil {
			ui.Box().Style(sectionActionWrapStyle).Children(headerAction)
		}
	})
}

// ReactiveSectionBlock 渲染支持响应式分组标题与右侧头部操作的设置分组容器：
// 浅色模式下以纯净雪白浮卡配空气微影悬浮于珍珠白画布上，去掉内部贯穿横线以保持整洁呼吸感。
func ReactiveSectionBlock(titleFn func() string, headerAction func(), rows func()) {
	r := theme.Reader()
	ui.Column().Style(sectionOuterStyle).Children(func() {
		SectionHeader(titleFn, headerAction)
		ui.Column().Style(
			sectionCardBaseStyle,
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RCard),
					s.Background(cur.SettingsCard),
					s.BorderColor(cur.SettingsCardBorder),
					theme.CardShadowAttr(cur.DarkMix),
				)
			}),
		).Children(rows)
	})
}

// SettingRow 渲染设置分组中的标准项：左侧标题+可选可复制说明，右侧紧凑控件槽。
// 容器过窄时保留左侧最低可读宽度，右侧控件自动换至下一行，避免正文被压成竖条或顶出卡片。
func SettingRow(title, detail string, control func()) {
	SettingRowWithIcon(nil, title, detail, control)
}

// SettingRowWithIcon 渲染带行首纯净 Lucide 图标的标准设置项，以无框线性图标增强扫视锚点。
func SettingRowWithIcon(icon *ui.SVG, title, detail string, control func()) {
	var detailFn func() string
	if detail != "" {
		detailFn = func() string { return detail }
	}
	ReactiveSettingRowWithIcon(icon, func() string { return title }, detailFn, control)
}

// ReactiveSettingRow 渲染支持响应式标题与说明文案的标准设置行。
func ReactiveSettingRow(titleFn, detailFn func() string, control func()) {
	ReactiveSettingRowWithIcon(nil, titleFn, detailFn, control)
}

// ReactiveSettingRowWithIcon 渲染带行首 Lucide 图标的响应式设置标准行。
func ReactiveSettingRowWithIcon(icon *ui.SVG, titleFn, detailFn func() string, control func()) {
	r := theme.Reader()
	ui.Row().Style(settingRowStyle).Children(func() {
		ui.Row().Style(settingLeadStyle).Children(func() {
			if icon != nil {
				ui.Box().Style(settingRowIconWrapStyle).Children(func() {
					ui.Icon(icon).Style(
						s.Width(16), s.Height(16),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.IconMuted })),
					)
				})
			}
			ui.Column().Style(settingMetaStyle).Children(func() {
				if titleFn != nil {
					ui.Text(titleFn).Style(settingTitleBaseStyle, s.TextColor(s.Palette.Text))
				}
				if detailFn != nil {
					ui.Text(detailFn).Style(settingDetailBaseStyle, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }))).Selectable()
				}
			})
		})
		if control != nil {
			ui.Box().Style(settingControlWrapStyle).Children(control)
		}
	})
}

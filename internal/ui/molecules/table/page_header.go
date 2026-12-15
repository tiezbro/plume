// page_header.go 提供全站设置子页共享的统一页头分子组件（图标徽章 + 主副标题 + 右侧操作槽 + 细腻底线）。
package table

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

// PageHeaderSpec 描述设置子页统一页头的图标、标题、副标题与右侧可选操作区。
type PageHeaderSpec struct {
	Key      string
	Icon     *ui.SVG
	Title    func() string
	Subtitle func() string
	Actions  func()
	NoBorder bool
}

var (
	pageHeaderWrapStyle   = s.Of(s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Center), s.Wrap(true), s.Padding(0, 0, theme.Space4, 0))
	pageHeaderLeadStyle   = s.Of(s.Grow(1), s.MinWidth(220), s.Gap(theme.Space4))
	pageHeaderTitleRow    = s.Of(s.Align(s.Center), s.Gap(theme.Space10))
	pageHeaderTitleStyle  = s.Of(s.FontSize(20), s.FontWeight(theme.WeightSemibold), s.LetterSpacing(-0.32), s.LineHeight(1.25))
	pageHeaderSubStyle    = s.Of(s.FontSize(theme.FontControl), s.LineHeight(1.5))
	pageHeaderActionStyle = s.Of(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true))
)

// PageHeader 渲染极简无框设置页头：左侧干净利落的 Lucide 图标同行标题与温润副标题，右侧可选操作区，靠自然留白取代分割线。
func PageHeader(spec PageHeaderSpec) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	iconCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })

	wrap := ui.Row()
	if spec.Key != "" {
		wrap.Key(spec.Key)
	}
	wrap.Style(pageHeaderWrapStyle).Children(func() {
		ui.Column().Style(pageHeaderLeadStyle).Children(func() {
			ui.Row().Style(pageHeaderTitleRow).Children(func() {
				if spec.Icon != nil {
					ui.Icon(spec.Icon).Style(s.Width(19), s.Height(19), s.TextColor(iconCol), s.NoShrink(true))
				}
				if spec.Title != nil {
					ui.Text(spec.Title).Style(pageHeaderTitleStyle, s.TextColor(ink))
				}
			})
			if spec.Subtitle != nil {
				ui.Show(func() bool { return spec.Subtitle() != "" }, func() {
					ui.Text(spec.Subtitle).Style(pageHeaderSubStyle, s.TextColor(inkMuted))
				})
			}
		})
		if spec.Actions != nil {
			ui.Row().Style(pageHeaderActionStyle).Children(spec.Actions)
		}
	})
}

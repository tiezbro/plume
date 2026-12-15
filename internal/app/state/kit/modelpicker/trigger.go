// trigger.go 渲染共享模型选择器的触发按钮与独立厂商矢量图标。
package modelpicker

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// BuildBrandIcon 按模型 ID 与展示名渲染对应的厂商矢量图标（彩色或单色），供外部紧凑触发器复用。
func BuildBrandIcon(modelID, name string, size float32) ui.Element {
	return kit.BuildModelBrandIcon(kit.BrandOfModel(modelID, name), size)
}

// BuildTrigger 渲染标准设置行模型选择触发按钮：选中具体模型时附带对应品牌图标，跟随默认时简洁展示文案。
func BuildTrigger(st *State, spec TriggerSpec) ui.Element {
	if st == nil {
		return ui.Element{}
	}
	st.ensureSignals()
	w := spec.Width
	if w <= 0 {
		w = 220
	}
	readSelected := func() string {
		if spec.SelectedID != nil {
			return spec.SelectedID()
		}
		return ""
	}
	readOptions := func() []Option {
		if spec.Options != nil {
			return spec.Options()
		}
		return nil
	}
	readDisabled := func() bool {
		if spec.Disabled != nil {
			return spec.Disabled()
		}
		return false
	}

	r := theme.Reader()
	readFollowLabel := func() string {
		if spec.FollowDefaultLabel != nil {
			return spec.FollowDefaultLabel()
		}
		return ""
	}
	displayMemo := ui.NewMemo(func() string {
		return DisplayLabel(readSelected(), readOptions(), readFollowLabel())
	})
	type brandSnap struct {
		brand kit.ModelBrand
		ok    bool
	}
	brandMemo := ui.NewMemo(func() brandSnap {
		b, ok := SelectedBrand(readSelected(), readOptions())
		return brandSnap{brand: b, ok: ok}
	})
	labelFn := func() string {
		if spec.Label != nil {
			if lbl := spec.Label(); lbl != "" {
				return lbl
			}
		}
		return displayMemo.Get()
	}

	openSig := st.openSig
	return primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      spec.Key,
		Label:    labelFn,
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightDefault,
		Width:    w,
		Padding:  s.Padding(0, theme.Space8, 0, theme.Space10),
		Align:    s.Center,
		Expanded: openSig.Get,
		Disabled: readDisabled,
		Ref:      &st.Anchor,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				lightBg := s.RGB(247, 248, 250)
				darkBg := cur.Card.Mix(cur.Ink, 0.055)
				bg := lightBg.Mix(darkBg, cur.DarkMix)
				lightBd := s.RGBA(15, 23, 42, 0.085)
				darkBd := cur.Line.Mix(cur.Ink, 0.08)
				bd := lightBd.Mix(darkBd, cur.DarkMix)
				return s.Of(
					s.BorderWidth(1), s.Radius(cur.RBtn), s.BorderColor(bd), s.Background(bg),
					s.Hover(s.Background(cur.CardHover)),
					s.Pressed(s.Background(cur.Elevated)),
					s.When(openSig,
						s.Background(cur.CardHover),
						s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))),
					),
					s.Disabled(s.Opacity(0.45), s.Background(bg), s.BorderColor(bd), s.Cursor(s.CursorDefault)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if spec.OnClick != nil {
				spec.OnClick()
				return
			}
			st.Toggle()
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
				ui.DynamicOn(brandMemo.Get, func(bs brandSnap) {
					if bs.ok {
						ui.Box().Style(s.Width(15), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							kit.BuildModelBrandIcon(bs.brand, 13.5)
						})
					}
				})
				ui.Text(displayMemo).Style(
					s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				kit.DropdownChevron(spec.Key+"-chev", openSig, 14, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }))
			})
		},
	})
}

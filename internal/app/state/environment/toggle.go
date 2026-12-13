// toggle.go 渲染对话顶栏右侧的环境卡片开关按钮，并在卡片收起且存在提醒时展示强调色圆点与拼接提示。
package environment

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	toggleIconSize float32 = 15
	toggleDotSize  float32 = 6
	toggleDotTop   float32 = 4
	toggleDotRight float32 = 3
)

// BuildToggle 渲染 28×28 的环境卡片开关按钮：
// 卡片收起且存在未隐藏分区提醒时，将提醒短语以「 · 」拼接到无障碍标签与悬停提示，并在图标右上角叠加 6×6 强调色圆点。
func BuildToggle(m locales.Messages, st *State, host Host, sections []SectionSnapshot) {
	BuildToggleScoped(m, st, host, sections, "", true)
}

// BuildToggleScoped 按指定键前缀渲染环境卡片开关按钮，支持双分屏左右顶栏并行渲染而不发生键碰撞。
func BuildToggleScoped(m locales.Messages, st *State, host Host, sections []SectionSnapshot, keyPrefix string, bindHandle bool) {
	if st == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	wrap := ui.Box().Key(keyPrefix+"env-toggle-wrap").Style(s.Width(theme.HeightMD), s.Height(theme.HeightMD), s.NoShrink(true))
	if bindHandle {
		// 捕获阶段记录按下态，确保点击顶栏开关关闭窄屏悬浮卡片时不被卡片 OnPressOutside 抢关重开。
		wrap.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputPointerDown:
				st.TogglePressedInside = true
			case ui.InputPointerUp:
				st.TogglePressedInside = false
			}
		})
	}
	wrap.Children(func() {
		type toggleState struct {
			open   bool
			label  string
			hasDot bool
		}
		stateMemo := ui.NewMemo(func() toggleState {
			_ = st.Version()
			prefs := host.currentPrefs()
			mode := host.Mode
			if st.LastStageWidth > 0 {
				mode = ResolveCardMode(st.LastStageWidth)
			}
			effectiveOpen := st.IsEffectiveOpen(mode, prefs)
			var noted []string
			if !effectiveOpen {
				noted = CollectAttention(prefs, sections)
			}
			baseLabel := m.EnvToggleLabel()
			if loc := c.Locale(); loc != "" {
				baseLabel = locales.In(loc).EnvToggleLabel()
			}
			return toggleState{
				open:   effectiveOpen,
				label:  buildToggleLabel(baseLabel, noted),
				hasDot: len(noted) > 0,
			}
		})

		btnKey := keyPrefix + "env-toggle"
		btnSpec := primitive.ClickableBoxSpec{
			Key:              btnKey,
			Label:            func() string { return stateMemo.Get().label },
			Tooltip:          func() string { return stateMemo.Get().label },
			TooltipPlacement: theme.TooltipTop,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusBtn,
			Width:            theme.HeightMD,
			Height:           theme.HeightMD,
			ShrinkZero:       true,
			Align:            s.Center,
			Justify:          s.Center,
			Expanded:         func() bool { return stateMemo.Get().open },
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg, fg := s.Transparent, cur.Icon
					if stateMemo.Get().open {
						bg, fg = cur.Elevated, cur.Ink
					}
					return s.Of(
						s.Radius(cur.RBtn), s.Background(bg), s.TextColor(fg),
						s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
						s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: func() {
				st.TogglePressedInside = false
				curMode := host.Mode
				if st.LastStageWidth > 0 {
					curMode = ResolveCardMode(st.LastStageWidth)
				}
				if curMode == ModeOverlay {
					st.OverlayOpen = !st.OverlayOpen
					if !st.OverlayOpen {
						st.CloseMenus()
						if host.OnCloseSubMenus != nil {
							host.OnCloseSubMenus()
						}
					}
					st.Touch()
					return
				}
				next := host.currentPrefs().Normalized()
				next.Open = !next.Open
				if !next.Open {
					st.CloseMenus()
					if host.OnCloseSubMenus != nil {
						host.OnCloseSubMenus()
					}
				}
				if host.OnSavePrefs != nil {
					host.OnSavePrefs(next)
				}
				st.Touch()
			},
			Children: func(primitive.InteractiveState) {
				action.AnimatedIconGroup(btnKey+"-anim", icons.SquareMenu, toggleIconSize, s.Color{})
			},
		}
		if bindHandle {
			btnSpec.Ref = &st.ToggleBtn
		}
		primitive.ClickableBox(btnSpec)
		ui.Show(func() bool { return stateMemo.Get().hasDot }, func() {
			ui.Box().Key(keyPrefix+"env-toggle-dot").Style(
				s.Position(s.Absolute), s.Top(toggleDotTop), s.Right(toggleDotRight),
				s.Width(toggleDotSize), s.Height(toggleDotSize), s.Radius(toggleDotSize/2),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			).IgnoreInput(true)
		})
	})
}

func buildToggleLabel(base string, noted []string) string {
	if len(noted) == 0 {
		return base
	}
	parts := make([]string, 0, len(noted)+1)
	parts = append(parts, base)
	parts = append(parts, noted...)
	return strings.Join(parts, " · ")
}

func buildEmptySectionsPrompt(m locales.Messages, st *State) {
	c := ui.Current()
	r := theme.Reader()
	labelFn := func() string {
		if loc := c.Locale(); loc != "" {
			return locales.In(loc).EnvChooseSections()
		}
		return m.EnvChooseSections()
	}
	ui.Column().Key("env-card-empty").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space6)).Children(func() {
		action.RowSurface(primitive.ClickableBoxSpec{
			Key:       "env-card-choose-sections",
			Label:     labelFn,
			Tone:      primitive.ToneBare,
			Radius:    primitive.RadiusBtn,
			MinHeight: theme.HeightForm,
			Padding:   s.Padding(0, theme.Space10),
			Ref:       &st.SectionsAnchor,
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RBtn),
						s.Hover(s.Background(cur.CardHover), s.TextColor(cur.InkMuted)),
						s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.InkMuted)),
						s.TextColor(cur.InkFaint), theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: func() {
				wasOpen := st.SectionsMenu && !st.UsePointAnchor
				st.CloseMenus()
				if !wasOpen {
					st.SectionsMenu = true
					st.UsePointAnchor = false
					st.Touch()
				}
			},
			Children: func(primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.MinHeight(theme.HeightForm), s.Gap(theme.Space10), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.Settings2).Style(s.Width(14), s.Height(14), s.NoShrink(true))
					ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.SingleLine(true))
				})
			},
		})
	})
}

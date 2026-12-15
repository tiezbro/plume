// inspect_card.go 实现浏览器视口底部居中悬浮控制胶囊：
// Agent 独占操作期间的极简红色「停止」胶囊，以及元素检视提示条与已捕获元素单行摘要浮囊（零杂乱 outerHTML）。
package browser

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type browserBottomDockKey struct {
	locked        bool
	inspectActive bool
	hasCard       bool
	cardTabID     string
	cardSelector  string
	cardTag       string
	cardDims      string
}

// buildBottomActionDock 在视口底部正中渲染克制的悬浮控制胶囊：
// Agent 独占操作期间仅展示极简红色「停止」胶囊（无顶部笨重横幅），非锁定态按需展示元素检视浮囊。
func (st *browserPanelState) buildBottomActionDock(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	dockMemo := ui.NewMemo(func() browserBottomDockKey {
		snap := stateMemo.Get()
		locked := snap.activeTabLock.Locked || (snap.activeTab == nil && snap.agentLock.Locked)
		_ = st.inspectRev.Get()
		if locked {
			return browserBottomDockKey{locked: true}
		}
		card := st.surfaceState.Inspect
		dk := browserBottomDockKey{
			inspectActive: st.surfaceState.InspectActive,
			hasCard:       card != nil,
		}
		if card != nil {
			dk.cardTabID = card.TabID
			dk.cardSelector = card.Selector
			dk.cardTag = card.Tag
			dk.cardDims = panelFormatInspectDimensions(card.Styles)
		}
		return dk
	})

	ui.DynamicOn(dockMemo.Get, func(dk browserBottomDockKey) {
		if !dk.locked && !dk.inspectActive && !dk.hasCard {
			return
		}
		ui.Row().Key(st.kp+"-bottom-dock").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Justify(s.Center), s.Align(s.Center),
			s.Padding(theme.Space8, theme.Space12, theme.Space16, theme.Space12),
			s.Background(panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			if dk.locked {
				pillWrap := ui.Box().Key(st.kp + "-agent-stop-wrap").Style(
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), theme.DialogShadowAttr(cur.DarkMix))
					}),
				)
				theme.ApplyMotion(pillWrap, motion.ToastSpec())
				pillWrap.Children(func() {
					action.Button(action.ButtonSpec{
						Key:      st.kp + "-agent-stop",
						Label:    panelLocFn(locales.Messages.CommonStop),
						Tooltip:  panelLocFn(locales.Messages.BrowserAgentStopTakeover),
						Icon:     icons.Stop,
						IconSize: 15,
						Tone:     action.ToneDanger,
						Size:     action.SizeLG,
						Pill:     true,
						OnClick:  func() { st.stopTakeover() },
					})
				})
				return
			}
			st.buildInspectDockPill(dk.inspectActive, st.surfaceState.Inspect)
		})
	})
}

// buildInspectDockPill 在浏览器视口底部正中渲染 1:1 复刻 origin/main 的圆角选取浮囊。
func (st *browserPanelState) buildInspectDockPill(active bool, card *pluginapi.BrowserInspectCaptureView) {
	r := st.r
	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accent := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	pillStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(
			s.Radius(cur.RPill), s.Background(cur.Elevated),
			s.BorderWidth(1), s.BorderColor(cur.Line),
			theme.DialogShadowAttr(cur.DarkMix),
		)
	})

	if active {
		pill := ui.Row().Key(st.kp+"-inspect-banner").Style(
			s.Height(34), s.MaxWidth(s.Percent(92)),
			s.Padding(0, theme.Space6, 0, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center), pillStyle,
		)
		theme.ApplyMotion(pill, motion.ToastSpec())
		pill.Children(func() {
			ui.Icon(icons.Telescope).Style(s.Width(13.5), s.Height(13.5), s.TextColor(accent), s.NoShrink(true))
			ui.Text(panelLocFn(locales.Messages.BrowserInspectActive)).Style(
				s.FontSize(theme.FontCaption), s.TextColor(ink),
				s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0),
			)
			action.IconButton(action.IconSpec{
				Key:        st.kp + "-inspect-cancel",
				Icon:       icons.Close,
				Label:      panelLocFn(locales.Messages.BrowserInspectCancel),
				Tooltip:    panelLocFn(locales.Messages.BrowserInspectCancel),
				Size:       24,
				IconSize:   13,
				ShrinkZero: true,
				OnClick:    func() { st.toggleInspect("false") },
			})
		})
		return
	}

	if card == nil {
		return
	}

	dimText := panelFormatInspectDimensions(card.Styles)
	pill := ui.Row().Key(st.kp+"-inspect-card").Style(
		s.Height(36), s.MaxWidth(s.Percent(94)),
		s.Padding(0, theme.Space8, 0, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center), pillStyle,
	)
	theme.ApplyMotion(pill, motion.ToastSpec())
	pill.Children(func() {
		ui.Icon(icons.Telescope).Style(s.Width(13), s.Height(13), s.TextColor(accent), s.NoShrink(true))
		ui.Text(panelFirstNonEmpty(card.Selector, card.Tag)).Style(
			s.Font("monospace"), s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
			s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
		)
		if dimText != "" {
			ui.Text(dimText).Style(
				s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.NoShrink(true),
			)
		}
		action.Button(action.ButtonSpec{
			Key:      st.kp + "-inspect-send",
			Label:    panelLocFn(locales.Messages.BrowserInspectSendToAgent),
			Icon:     icons.Send,
			IconSize: 11.5,
			Tone:     action.ToneAccent,
			Size:     action.SizeSM,
			Pill:     true,
			OnClick:  func() { st.sendInspectToAgent() },
		})
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-inspect-dismiss",
			Icon:       icons.Close,
			Label:      panelLocFn(locales.Messages.BrowserInspectCancel),
			Tooltip:    panelLocFn(locales.Messages.BrowserInspectCancel),
			Size:       24,
			IconSize:   13,
			ShrinkZero: true,
			OnClick:    func() { st.dismissInspect() },
		})
	})
}

func panelFormatInspectDimensions(styles map[string]string) string {
	if len(styles) == 0 {
		return ""
	}
	w := strings.TrimSuffix(strings.TrimSpace(styles["width"]), "px")
	h := strings.TrimSuffix(strings.TrimSpace(styles["height"]), "px")
	if w == "" || h == "" || w == "0" || h == "0" {
		return ""
	}
	return w + "×" + h
}

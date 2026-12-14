// panel_overlays.go 实现侧边聊天单面板视图的错误横幅、顶部提示横幅
// 与不破坏宿主 panel.beforeClose 守卫的关闭确认弹窗。
package sidechat

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (c *panelController) buildErrorBanner() {
	ui.Show(func() bool { return strings.TrimSpace(c.errTextSig.Get()) != "" }, func() {
		ui.Box().Key(c.viewKey+"-err-wrap").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space6, theme.Space8, 0, theme.Space8),
		).Children(func() {
			feedback.Banner(feedback.BannerSpec{
				Key:    c.viewKey + "-err-banner",
				Tone:   feedback.BannerDanger,
				Icon:   icons.TriangleAlert,
				Detail: c.errTextSig.Get,
				Actions: func() {
					action.IconButton(action.IconSpec{
						Key:        c.viewKey + "-err-close",
						Icon:       icons.Close,
						Label:      locales.CommonDismissToast,
						Size:       20,
						IconSize:   11,
						ShrinkZero: true,
						OnClick:    func() { c.errTextSig.Set("") },
					})
				},
			})
		})
	})
}

func (c *panelController) buildTopNoticeBanners() {
	sigMemo := ui.NewMemo(func() string {
		var nonConfirm []pluginapi.ChildSessionBanner
		for _, b := range c.stateSig.Get().TopBanners {
			if !strings.HasPrefix(strings.TrimSpace(b.ID), closeConfirmBannerPrefix) {
				nonConfirm = append(nonConfirm, b)
			}
		}
		if len(nonConfirm) == 0 {
			return ""
		}
		return string(marshalJSON(nonConfirm))
	})
	ui.DynamicOn(sigMemo.Get, func(sig string) {
		if sig == "" {
			return
		}
		st := c.stateSig.Peek()
		ui.Column().Key(c.viewKey+"-top-notices").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(theme.Space6, theme.Space8, 0, theme.Space8), s.Gap(theme.Space4),
		).Children(func() {
			for idx, item := range st.TopBanners {
				if strings.HasPrefix(strings.TrimSpace(item.ID), closeConfirmBannerPrefix) {
					continue
				}
				b := item
				bKey := fmt.Sprintf("%s-notice-%d-%s", c.viewKey, idx, sanitizeKey(b.ID))
				feedback.Banner(feedback.BannerSpec{
					Key:    bKey,
					Tone:   bannerToneFromString(b.Tone),
					Icon:   resolveIcon(b.Icon),
					Title:  func() string { return strings.TrimSpace(b.Title) },
					Detail: func() string { return strings.TrimSpace(b.Text) },
				})
			}
		})
	})
}

func (c *panelController) buildCloseConfirmOverlay() {
	ui.DynamicOn(c.pendingCloseSig.Get, func(dlg pendingCloseDialog) {
		if !dlg.Open {
			return
		}
		dontAskSig := ui.NewSignal(false)
		inkCol := theme.ColorOf(c.r, palInk)
		mutedCol := theme.ColorOf(c.r, palMuted)
		dangerCol := theme.ColorOf(c.r, palDanger)
		titleFn := func() string {
			if strings.TrimSpace(dlg.Title) != "" {
				return dlg.Title
			}
			return textCloseConfirmTitle()
		}
		detailFn := func() string {
			if strings.TrimSpace(dlg.Detail) != "" {
				return dlg.Detail
			}
			return textCloseConfirmDetail()
		}

		overlay.ModalDialog(overlay.ModalDialogSpec{
			DialogKey: c.viewKey + "-close-confirm",
			Label:     titleFn,
			Width:     380,
			OnClose:   c.cancelCloseConfirm,
			Body: func() {
				ui.Column().Style(
					s.Width(s.Fill), s.Padding(theme.Space20, theme.Space20, 0, theme.Space20), s.Gap(theme.Space12),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.Trash2).Style(
							s.Width(18), s.Height(18), s.TextColor(dangerCol), s.NoShrink(true),
						)
						ui.Text(titleFn).Style(
							s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
						)
					})
					ui.Text(detailFn).Style(
						s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextColor(mutedCol),
					)
					ui.Row().Key(c.viewKey+"-close-dontask-row").Style(
						s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(theme.Space4, 0, 0, 0),
					).Children(func() {
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:        c.viewKey + "-close-dontask-lbl",
							Label:      textCloseConfirmDontAsk,
							Tone:       primitive.ToneBare,
							Align:      s.Center,
							ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
							OnClick:    func() { dontAskSig.Set(!dontAskSig.Peek()) },
							Children: func(_ primitive.InteractiveState) {
								ui.Row().Style(s.Width(s.Fill)).Children(func() {
									ui.Text(textCloseConfirmDontAsk).Style(
										s.FontSize(theme.FontSmall), s.TextColor(mutedCol),
									)
								})
							},
						})
						form.Switch(c.viewKey+"-close-dontask-sw", textCloseConfirmDontAsk, dontAskSig, func(next bool) {
							dontAskSig.Set(next)
						})
					})
				})
				ui.Row().Style(
					s.Width(s.Fill), s.Wrap(true), s.Justify(s.End),
					s.Padding(theme.Space20), s.Gap(theme.Space8), s.Align(s.Center),
				).Children(func() {
					action.Button(action.ButtonSpec{
						Key:     c.viewKey + "-close-cancel",
						Label:   textCancel,
						Tone:    action.ToneSecondary,
						Size:    action.SizeXL,
						OnClick: c.cancelCloseConfirm,
					})
					action.Button(action.ButtonSpec{
						Key:   c.viewKey + "-close-ok",
						Label: textCloseAndDelete,
						Tone:  action.ToneDanger,
						Size:  action.SizeXL,
						OnClick: func() {
							c.confirmClosePending(dlg, dontAskSig.Peek())
						},
					})
				})
			},
		})
	})
}

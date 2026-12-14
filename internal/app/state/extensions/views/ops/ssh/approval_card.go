// approval_card.go 1:1 复刻 c9e681b7 的 ssh_run 强制人工审批卡（支持改写命令后批准或拒绝）
// 与 TOFU 首次连接主机公钥指纹确认弹窗。
package ssh

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildRunApprovalCards(ctrl *pageCtrl) {
	c := ui.Current()
	r := theme.Reader()

	pendingMapMemo := ui.NewMemo(func() *map[string]pluginapi.SSHApprovalView {
		list := ctrl.ws.ApprovalsSnapshot()
		out := make(map[string]pluginapi.SSHApprovalView, len(list))
		for _, item := range list {
			out[item.ApprovalID] = item
		}
		return &out
	})
	pendingIDsMemo := ui.NewMemoFunc(func() []string {
		list := ctrl.ws.ApprovalsSnapshot()
		ids := make([]string, len(list))
		for i, item := range list {
			ids[i] = item.ApprovalID
		}
		return ids
	}, slices.Equal)

	ui.Show(func() bool { return len(pendingIDsMemo.Get()) > 0 }, func() {
		ui.Column().Key("ssh-approval-stack").Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space8),
			s.BorderWidth(1, 0, 0, 0), s.NoShrink(true),
			s.BorderColor(themeLineSoft(r)),
		).Children(func() {
			ui.For(pendingIDsMemo, func(id string) string { return id }, func(reqID string) {
				req, ok := (*ui.Untrack(pendingMapMemo.Get))[reqID]
				if !ok {
					return
				}
				draftSig := ctrl.approvalDrafts[reqID]
				if draftSig == nil {
					draftSig = ui.NewSignal(req.Command)
					ctrl.approvalDrafts[reqID] = draftSig
				}
				isBusy := func() bool {
					_ = ctrl.approvalRev.Get()
					return ctrl.approvalBusy[reqID]
				}

				ui.Column().Key("ssh-apr-card-"+reqID).Style(
					s.Width(s.Fill), s.Padding(theme.Space10), s.Gap(theme.Space6), s.BorderWidth(1),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.Warning))
					}),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Icon(icons.ShieldAlert).Style(
							s.Width(15), s.Height(15), s.NoShrink(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
						)
						ui.Text(locales.SshApprovalTitle).Style(
							s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
							s.TextColor(themeInk(r)),
							s.Grow(1), s.MinWidth(0), s.SingleLine(true),
						)
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Text(func() string {
							cur := (*pendingMapMemo.Get())[reqID]
							return fmt.Sprintf("%s (%s@%s) · %s", cur.HostName, cur.User, cur.Addr, clipRunes(cur.Fingerprint, 28))
						}).Style(
							s.FontSize(theme.FontMicro), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
							s.TextColor(themeMuted(r)),
						)
						if ctrl.deps.CopyText != nil && req.Fingerprint != "" {
							fp := req.Fingerprint
							action.IconButton(action.IconSpec{
								Key:      "ssh-apr-copy-fp-" + reqID,
								Icon:     icons.Copy,
								Label:    func() string { return liveMessages(c).CommonCopy() },
								Size:     18,
								IconSize: 11,
								OnClick:  func() { ctrl.copyText(fp) },
							})
						}
					})
					ui.Text(locales.SshApprovalNotice).Style(
						s.FontSize(theme.FontMicro), s.LineHeight(1.4),
						s.TextColor(themeFaint(r)),
					)

					form.TextField(form.TextFieldSpec{
						InputKey:    "ssh-apr-cmd-" + reqID,
						Value:       draftSig,
						Label:       locales.SshApprovalCommandLabel,
						Placeholder: func() string { return req.Command },
						Height:      theme.HeightMD,
						FontSize:    theme.FontCaption,
					})

					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space6)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:      "ssh-apr-deny-" + reqID,
							Label:    locales.SshApprovalReject,
							Tone:     action.ToneDangerOutline,
							Size:     action.SizeSM,
							Disabled: isBusy,
							OnClick: func() {
								ctrl.resolveApproval(reqID, false, "", rejectByOpText)
							},
						})
						action.Button(action.ButtonSpec{
							Key:      "ssh-apr-ok-" + reqID,
							Label:    locales.SshApprovalApprove,
							Icon:     icons.Check,
							Tone:     action.TonePrimary,
							Size:     action.SizeSM,
							Disabled: isBusy,
							OnClick: func() {
								ctrl.resolveApproval(reqID, true, draftSig.Peek(), "")
							},
						})
					})
				})
			})
		})
	})
}

func buildTofuModal(ctrl *pageCtrl) {
	c := ui.Current()
	r := theme.Reader()

	type tofuModalKey struct {
		hostID      string
		addr        string
		keyType     string
		fingerprint string
		busy        bool
		loc         string
	}

	ui.DynamicOn(func() tofuModalKey {
		req := ctrl.ws.PendingTofu()
		if req == nil {
			return tofuModalKey{}
		}
		loc := "zh-Hans"
		if c != nil {
			loc = c.Locale()
		}
		return tofuModalKey{
			hostID:      req.HostID,
			addr:        req.Addr,
			keyType:     req.KeyType,
			fingerprint: req.Fingerprint,
			busy:        ctrl.tofuBusySig.Get(),
			loc:         loc,
		}
	}, func(k tofuModalKey) {
		if k.addr == "" && k.fingerprint == "" {
			return
		}
		lm := locales.In(k.loc)
		req := pluginapi.SSHTrustHostKeyRequest{
			HostID:      k.hostID,
			Addr:        k.addr,
			KeyType:     k.keyType,
			Fingerprint: k.fingerprint,
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:       "ssh-tofu-dialog",
			Label:           lm.SshTofuTitle(),
			Icon:            icons.ShieldCheck,
			IconColor:       r.Peek().Accent,
			Title:           lm.SshTofuTitle(),
			Detail:          lm.SshTofuDetail(),
			BlockClose:      ctrl.tofuBusySig.Get,
			CancelKey:       "ssh-tofu-cancel",
			CancelLabel:     func() string { return lm.CommonCancel() },
			CancelDisabled:  k.busy,
			ConfirmKey:      "ssh-tofu-trust",
			ConfirmLabel:    lm.SshTofuTrust(),
			ConfirmTone:     overlay.DialogTonePrimary,
			ConfirmDisabled: k.busy,
			Body: func() {
				ui.Column().Key("ssh-tofu-fp-box").Style(
					s.Width(s.Fill), s.Padding(theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
					}),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Text(fmt.Sprintf("%s (%s)", k.addr, k.keyType)).Style(
							s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
							s.Grow(1), s.MinWidth(0), s.SingleLine(true),
							s.TextColor(themeInk(r)),
						)
						if ctrl.deps.CopyText != nil && k.fingerprint != "" {
							action.IconButton(action.IconSpec{
								Key:      "ssh-tofu-copy-fp",
								Icon:     icons.Copy,
								Label:    func() string { return lm.CommonCopy() },
								Size:     20,
								IconSize: 12,
								OnClick:  func() { ctrl.copyText(k.fingerprint) },
							})
						}
					})
					ui.Text(k.fingerprint).Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
					)
				})
			},
			OnCancel: func() {
				if !ctrl.tofuBusySig.Peek() {
					ctrl.ws.SetPendingTofu(nil)
				}
			},
			OnConfirm: func() {
				ctrl.trustAndConnect(req)
			},
		})
	})
}

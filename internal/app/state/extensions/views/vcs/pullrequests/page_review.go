// page_review.go 实现拉取请求底部的审查条、确认弹窗与提交快照冻结：
// 按 PR 严格隔离草稿、提交期间禁用输入并冻结原目标坐标、失败保留草稿且提交飞行期新改草稿不丢失。
package pullrequests

import (
	"encoding/json"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// buildSubtlePillButton 渲染详情顶栏摘要/代码切换按钮（常驻响应激活态、主题与多语言）。
func buildSubtlePillButton(
	r ui.Reader[theme.Palette],
	key string,
	labelFn func() string,
	activeFn func() bool,
	onClick func(),
) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tone:       primitive.ToneGhost,
		Radius:     primitive.RadiusBtn,
		Height:     26,
		Padding:    s.Padding(0, theme.Space10),
		Align:      s.Center,
		Justify:    s.Center,
		ShrinkZero: true,
		Active:     activeFn,
		OnClick:    onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightRegular), s.SingleLine(true),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					fg := cur.InkMuted
					if activeFn() {
						fg = cur.Ink
					}
					return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)))
				}),
			)
		},
	})
}

func buildReviewComposerBar(
	r ui.Reader[theme.Palette],
	_ *ui.Context,
	ws *prWorkspaceState,
	prKey string,
	detailMemo *ui.Memo[*prDetailSnap],
) {
	d := ws.reviewDraft(prKey)
	submittingFn := func() bool {
		_ = ws.revSig.Get()
		return d.submitting
	}
	errTextFn := func() string {
		_ = ws.revSig.Get()
		return d.errText
	}
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	// 对齐 c9e681b7：融合在 pal.Shell 底部，无厚重灰底与顶横线（常驻挂载，报错/提交态不重建失焦）。
	ui.Column().Key("pr-review-bar-"+prKey).Style(
		s.NoShrink(true), s.Width(s.Fill),
		s.Padding(theme.Space4, theme.Space16, theme.Space12, theme.Space16), s.Gap(theme.Space6),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.DynamicOn(errTextFn, func(errText string) {
			if errText == "" {
				return
			}
			ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.LineHeight(1.4))
		})

		box := ui.Box().Key("pr-review-ta-box-"+prKey).Style(
			s.Width(s.Fill), s.Height(66), s.Padding(theme.Space8, theme.Space12),
			s.Overflow(s.Clip), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft),
					s.Hover(s.BorderColor(cur.Line)), s.FocusWithin(s.BorderColor(cur.Line)),
					theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
				)
			}),
		)
		box.Children(func() {
			ta := ui.TextAreaBase(d.ensureBodySig()).
				Placeholder(locales.PrReviewPlaceholder).
				ReadOnly(submittingFn).
				OnChange(func() {
					d.body = d.bodySig.Peek()
					d.editSeq++
				}).
				OnTextKey(func(key ui.TextKey) bool {
					if key.Key == ui.KeyEnter && (key.Mods == ui.Cmd || key.Mods == ui.Ctrl) {
						ws.requestReviewConfirm(detailMemo.Peek().summary, prReviewComment)
						return true
					}
					return false
				})
			ta.Key("pr-review-ta-"+prKey).
				Style(
					s.Width(s.Fill), s.Height(s.Fill), s.FontSize(theme.FontSmall),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.TextColor(cur.Ink), s.CaretColor(cur.Ink), s.PlaceholderColor(cur.InkFaint))
					}),
				).
				Label(prWSLocFn(locales.Messages.PrReviewPlaceholder)).
				Disabled(submittingFn).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		})

		// 按钮层级对齐 c9e681b7：左「批准」「请求修改」（克制无框 ghost），右唯一主按钮「发表评论」。
		ui.Row().Key("pr-review-actions-"+prKey).Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6),
		).Children(func() {
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-approve-" + prKey,
				Label:    prWSLocFn(locales.Messages.PrActionApprove),
				Icon:     icons.Check,
				IconSize: 13,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { ws.requestReviewConfirm(detailMemo.Peek().summary, prReviewApprove) },
			})
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-reqchanges-" + prKey,
				Label:    prWSLocFn(locales.Messages.PrActionRequestChanges),
				Tooltip:  locales.PrRequestChangesTip,
				Icon:     icons.Close,
				IconSize: 13,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { ws.requestReviewConfirm(detailMemo.Peek().summary, prReviewRequestChanges) },
			})
			ui.Spacer()
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-comment-" + prKey,
				Label:    prWSLocFn(locales.Messages.PrActionPostComment),
				Icon:     icons.SendPlane,
				IconSize: 13,
				Tone:     action.TonePrimary,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { ws.requestReviewConfirm(detailMemo.Peek().summary, prReviewComment) },
			})
		})
	})
}

func (ws *prWorkspaceState) resolveAccountLabel(item pluginapi.DiffWorkspaceItem) string {
	if ent := ws.details[item.ID]; ent != nil && ent.meta != nil {
		if lbl := strings.TrimSpace(ent.meta.AccountLabel); lbl != "" {
			return lbl
		}
	}
	if lbl := strings.TrimSpace(item.Meta["accountLabel"]); lbl != "" {
		return lbl
	}
	aid := strings.TrimSpace(item.Meta["accountId"])
	if aid != "" {
		for _, a := range ws.accounts {
			if a.ID == aid {
				return a.displayTitle()
			}
		}
		return aid
	}
	return prWSPlatformDisplayName(item.Meta["platform"])
}

func (ws *prWorkspaceState) requestReviewConfirm(item pluginapi.DiffWorkspaceItem, act prWSReviewAction) {
	prKey := strings.TrimSpace(item.ID)
	if prKey == "" {
		return
	}
	m := prWSLocNow()
	d := ws.reviewDraft(prKey)
	if d.submitting {
		return
	}
	trimmed := strings.TrimSpace(d.body)
	switch act {
	case prReviewRequestChanges:
		if trimmed == "" {
			d.errText = m.PrReviewReasonRequired()
			ws.bump()
			return
		}
	case prReviewComment:
		if trimmed == "" {
			d.errText = m.PrReviewCommentRequired()
			ws.bump()
			return
		}
	case prReviewApprove:
		// 批准允许留空正文或附带评审意见。
	}
	d.errText = ""
	// 冻结本次确认弹窗绑定的完整目标坐标与正文快照，防止弹框期间切换 PR 导致串发。
	ws.pendingConfirm = &prWSReviewSnapshot{
		itemID:       prKey,
		accountID:    strings.TrimSpace(item.Meta["accountId"]),
		accountLabel: ws.resolveAccountLabel(item),
		repo:         item.Repo,
		number:       item.Number,
		action:       act,
		body:         d.body,
		editSeq:      d.editSeq,
	}
	ws.bump()
}

func buildReviewConfirmDialog(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
) {
	pending := ws.pendingConfirm
	if pending == nil {
		return
	}
	curM := prWSLocNow()
	sub := *pending

	title := curM.PrConfirmTitleComment()
	tone := overlay.DialogTonePrimary
	switch sub.action {
	case prReviewApprove:
		title = curM.PrConfirmTitleApprove()
	case prReviewRequestChanges:
		title = curM.PrConfirmTitleRequestChanges()
		tone = overlay.DialogToneDanger
	}
	acctLabel := strings.TrimSpace(sub.accountLabel)
	if acctLabel == "" {
		acctLabel = sub.accountID
	}
	meta := curM.PrConfirmMeta(acctLabel, sub.repo, sub.number)
	bodyPreview := strings.TrimSpace(sub.body)
	if bodyPreview == "" {
		bodyPreview = curM.PrConfirmBodyEmpty()
	}

	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "pr-confirm-backdrop",
		DialogKey:    "pr-confirm-dialog",
		Label:        title,
		Width:        460,
		Title:        title,
		Detail:       meta,
		CancelKey:    "pr-confirm-cancel",
		CancelLabel:  func() string { return curM.PrConfirmCancel() },
		ConfirmKey:   "pr-confirm-ok",
		ConfirmLabel: curM.PrConfirmSubmit(),
		ConfirmTone:  tone,
		Body: func() {
			ui.Box().Key("pr-confirm-body-box").Style(
				s.Width(s.Fill), s.MaxHeight(180), s.Padding(theme.Space10, theme.Space12),
				s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Text(bodyPreview).Style(
					s.FontSize(theme.FontSmall), s.LineHeight(1.5),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
			})
		},
		OnCancel: func() {
			ws.pendingConfirm = nil
			ws.bump()
		},
		OnConfirm: func() {
			ws.executeReviewSubmission(sub, prWSWallNow(c), callFn, isDisposed)
		},
	})
}

func (ws *prWorkspaceState) executeReviewSubmission(
	sub prWSReviewSnapshot,
	now time.Time,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
) {
	ws.pendingConfirm = nil
	d := ws.reviewDraft(sub.itemID)
	if d.submitting || callFn == nil {
		ws.bump()
		return
	}
	d.submitting = true
	d.errText = ""
	ws.bump()

	req := pluginapi.DiffWorkspaceActionRequest{
		ItemID:   sub.itemID,
		ActionID: string(sub.action),
		Body:     sub.body,
	}
	callFn(pluginapi.DiffWorkspaceRPCAction, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if isDisposed != nil && isDisposed() {
			return
		}
		m := prWSLocNow()
		draft := ws.reviewDraft(sub.itemID)
		draft.submitting = false

		var resp pluginapi.DiffWorkspaceActionResponse
		if err == nil {
			var decErr error
			resp, decErr = prWSDecodeJSON[pluginapi.DiffWorkspaceActionResponse](raw)
			if decErr != nil {
				err = decErr
			} else if !resp.OK {
				errMsg := strings.TrimSpace(resp.Message)
				if errMsg == "" {
					errMsg = "review submission rejected"
				}
				draft.errText = m.PrSubmitFailed(errMsg)
				ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{
					OK:      false,
					Message: draft.errText,
				})
				ws.bump()
				return
			}
		}

		if err != nil {
			// 提交失败时严禁清空草稿，完整保留正文并在目标 PR 内联报错。
			draft.errText = m.PrSubmitFailed(err.Error())
			ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{
				OK:      false,
				Message: draft.errText,
			})
			ws.bump()
			return
		}

		// 仅当提交飞行期间草稿未被用户继续改写时才清空，避免抹掉提交期新输入内容。
		if draft.body == sub.body && draft.editSeq == sub.editSeq {
			draft.body = ""
			if draft.bodySig != nil {
				draft.bodySig.Set("")
			}
		}
		draft.errText = ""
		delete(ws.details, sub.itemID)
		ws.invalidatePRDiffState(sub.itemID)

		ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{
			OK:      true,
			Message: m.PrSubmitSuccess(sub.number),
		})
		if resp.RefreshList {
			ws.loadList(true, now, callFn, isDisposed)
		}
		if resp.RefreshDetail || ws.selectedID == sub.itemID {
			ws.loadDetail(sub.itemID, true, callFn, isDisposed)
		}
		ws.bump()
	})
}

func (ws *prWorkspaceState) reviewDraft(prID string) *prWSReviewDraft {
	d, ok := ws.draftsByPR[prID]
	if !ok {
		d = &prWSReviewDraft{}
		ws.draftsByPR[prID] = d
	}
	return d
}

func (ws *prWorkspaceState) draftBodyFor(prKey string) string {
	if d, ok := ws.draftsByPR[prKey]; ok {
		return d.body
	}
	return ""
}

func (ws *prWorkspaceState) setDraftBodyFor(prKey, text string) {
	d := ws.reviewDraft(prKey)
	d.body = text
	d.editSeq++
	d.errText = ""
	if d.bodySig != nil && d.bodySig.Peek() != text {
		d.bodySig.Set(text)
	}
	ws.bump()
}

func prWSVerdictColor(pal theme.Palette, st string) s.Color {
	switch strings.ToUpper(strings.TrimSpace(st)) {
	case "APPROVED":
		return pal.Ok
	case "CHANGES_REQUESTED":
		return pal.Danger
	default:
		return pal.InkFaint
	}
}

func prWSVerdictLabel(m locales.Messages, st string) string {
	switch strings.ToUpper(strings.TrimSpace(st)) {
	case "APPROVED":
		return m.PrVerdictApproved()
	case "CHANGES_REQUESTED":
		return m.PrActionRequestChanges()
	case "REQUESTED":
		return m.PrVerdictRequested()
	case "DISMISSED":
		return m.PrVerdictDismissed()
	default:
		return m.PrVerdictCommented()
	}
}

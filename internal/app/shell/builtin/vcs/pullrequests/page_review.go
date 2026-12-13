// page_review.go 实现拉取请求底部的审查条与确认弹窗：对齐旧版通透底色、左轻操作（批准/请求修改）右主操作（发表评论）与按 PR 隔离草稿。
package pullrequests

import (
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func prLocFn(fn func(locales.Messages) string) func() string {
	return func() string { return fn(locales.In(locales.ActiveLocale())) }
}

func prLocNow() locales.Messages { return locales.In(ui.Untrack(locales.ActiveLocale)) }

func (p *Plugin) prReducedFn(r ui.Reader[theme.Palette], force bool) func() bool {
	tr := theme.ReducedOf(r)
	return func() bool {
		return force || tr() || (p.app != nil && p.app.WatchReduceMotion())
	}
}

func prPressAttr(_ ui.Reader[theme.Palette], _ func() bool) s.Attr {
	return theme.LivePressMotion()
}

// buildSubtlePillButton 渲染详情顶栏摘要/代码切换按钮（常驻响应激活态、主题与多语言）。
func buildSubtlePillButton(r ui.Reader[theme.Palette], key string, labelFn func() string, activeFn func() bool, onClick func()) {
	btn := ui.ButtonBase().Key(key).Group().Style(
		s.Height(26), s.Padding(0, theme.Space10), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(theme.ControlCursor()), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			cur, bg := r.Get(), s.Transparent
			if activeFn() {
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
		}),
	).Label(labelFn)
	btn.Children(func() {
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
	})
	if onClick != nil {
		btn.OnClick(onClick)
	}
}

func (p *Plugin) pageRevFn() [2]uint64 {
	var pv uint64
	if p.app != nil {
		pv = p.app.Signals.Watch(kit.DomainPlugins)
	}
	return [2]uint64{p.pageRev.Get(), pv}
}

func (p *Plugin) pageBool(read func() bool) func() bool {
	return func() bool {
		_ = p.pageRev.Get()
		return read()
	}
}

func (p *Plugin) pageBoolMemo(read func() bool) *ui.Memo[bool] {
	return ui.NewMemo(p.pageBool(read))
}

func (p *Plugin) pageStr(read func() string) func() string {
	return func() string {
		_ = p.pageRev.Get()
		return read()
	}
}

func (p *Plugin) pageRevBool(read func() bool) func() bool {
	return func() bool {
		_ = p.pageRevFn()
		return read()
	}
}

func (p *Plugin) pageRevBoolMemo(read func() bool) *ui.Memo[bool] {
	return ui.NewMemo(p.pageRevBool(read))
}

func (p *Plugin) settingsBool(read func() bool) func() bool {
	return func() bool {
		_ = p.settingsRev.Get()
		return read()
	}
}

func (p *Plugin) settingsStr(read func() string) func() string {
	return func() string {
		_ = p.settingsRev.Get()
		return read()
	}
}

func (p *Plugin) reviewDraft(prKey string) *prReviewDraft {
	if p.draftsByPR == nil {
		p.draftsByPR = map[string]*prReviewDraft{}
	}
	d, ok := p.draftsByPR[prKey]
	if !ok {
		d = &prReviewDraft{}
		p.draftsByPR[prKey] = d
	}
	return d
}

func (d *prReviewDraft) ensureBodySig() *ui.Signal[string] {
	if d.bodySig == nil {
		d.bodySig = ui.NewSignal(d.body)
	}
	return d.bodySig
}

// DraftBodyFor 返回指定 PR 键对应的当前未提交草稿正文（供状态查验与隔离回归测试使用）。
func (p *Plugin) DraftBodyFor(prKey string) string {
	if d, ok := p.draftsByPR[prKey]; ok {
		return d.body
	}
	return ""
}

// SetDraftBodyFor 为指定 PR 键写入草稿正文（按 PR 严格隔离）。
func (p *Plugin) SetDraftBodyFor(prKey, text string) {
	d := p.reviewDraft(prKey)
	d.body = text
	d.errText = ""
	if d.bodySig != nil && !p.inBuild {
		d.bodySig.Set(text)
	}
}

func (p *Plugin) buildReviewComposerBar(_ locales.Messages, pr forge.PRSummary) {
	r := theme.Reader()
	prKey := pr.Key()
	d := p.reviewDraft(prKey)
	submittingFn := p.pageBool(func() bool { return d.submitting })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	// 对齐旧版 .plume-pr-review：融合在 pal.Shell 底部，无厚重灰底与顶横线（常驻挂载，报错/提交态不重建失焦）。
	ui.Column().Key("pr-review-bar-"+prKey).Style(
		s.NoShrink(true), s.Width(s.Fill),
		s.Padding(theme.Space4, theme.Space16, theme.Space12, theme.Space16), s.Gap(theme.Space6),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.DynamicOn(p.pageStr(func() string { return d.errText }), func(errText string) {
			if errText == "" {
				return
			}
			ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.LineHeight(1.4))
		})

		// 多行评论输入框（key 带 prKey 确保切 PR 时独立绑定草稿槽）。
		box := ui.Box().Key("pr-review-ta-box-"+prKey).Style(
			s.Width(s.Fill), s.Height(66), s.Padding(theme.Space8, theme.Space12), s.Overflow(s.Clip), s.BorderWidth(1),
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
				OnChange(func() { d.body = d.bodySig.Peek() }).
				OnTextKey(func(key ui.TextKey) bool {
					if key.Key == ui.KeyEnter && (key.Mods == ui.Cmd || key.Mods == ui.Ctrl) {
						p.requestReviewConfirm(prLocNow(), pr, forge.ActionComment)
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
				Label(prLocFn(locales.Messages.PrReviewPlaceholder)).
				Disabled(submittingFn).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		})

		// 按钮层级对齐旧版 ReviewBar：左「批准」「请求修改」（克制无框 ghost），右唯一主按钮「发表评论」。
		ui.Row().Key("pr-review-actions-"+prKey).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-approve-" + prKey,
				Label:    prLocFn(locales.Messages.PrActionApprove),
				Icon:     icons.Check,
				IconSize: 13,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { p.requestReviewConfirm(prLocNow(), pr, forge.ActionApprove) },
			})
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-reqchanges-" + prKey,
				Label:    prLocFn(locales.Messages.PrActionRequestChanges),
				Tooltip:  locales.PrRequestChangesTip,
				Icon:     icons.Close,
				IconSize: 13,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { p.requestReviewConfirm(prLocNow(), pr, forge.ActionRequestChanges) },
			})
			ui.Spacer()
			action.Button(action.ButtonSpec{
				Key:      "pr-btn-comment-" + prKey,
				Label:    prLocFn(locales.Messages.PrActionPostComment),
				Icon:     icons.SendPlane,
				IconSize: 13,
				Tone:     action.TonePrimary,
				Size:     action.SizeSM,
				Disabled: submittingFn,
				OnClick:  func() { p.requestReviewConfirm(prLocNow(), pr, forge.ActionComment) },
			})
		})
	})
}

func (p *Plugin) requestReviewConfirm(m locales.Messages, pr forge.PRSummary, act forge.ReviewAction) {
	prKey := pr.Key()
	d := p.reviewDraft(prKey)
	sub := domain.ReviewSubmission{
		AccountID: pr.AccountID, AccountLabel: pr.AccountLabel,
		RepoFullName: pr.RepoFullName, Number: pr.Number, Action: act, Body: d.body,
	}
	if err := domain.ValidateReviewSubmission(sub); err != nil {
		switch {
		case errors.Is(err, domain.ErrReasonRequired):
			d.errText = m.PrReviewReasonRequired()
		case errors.Is(err, domain.ErrCommentRequired):
			d.errText = m.PrReviewCommentRequired()
		default:
			d.errText = err.Error()
		}
		p.bumpPage()
		return
	}
	d.errText = ""
	p.pendingConfirm = &sub
	p.bumpPage()
}

func (p *Plugin) buildReviewConfirmDialog(r ui.Reader[theme.Palette]) {
	pending := p.pendingConfirm
	if pending == nil {
		return
	}
	curM := prLocNow()
	sub := *pending
	title, tone := curM.PrConfirmTitleComment(), overlay.DialogTonePrimary
	switch sub.Action {
	case forge.ActionApprove:
		title = curM.PrConfirmTitleApprove()
	case forge.ActionRequestChanges:
		title, tone = curM.PrConfirmTitleRequestChanges(), overlay.DialogToneDanger
	}
	acctLabel := strings.TrimSpace(sub.AccountLabel)
	if acctLabel == "" {
		acctLabel = sub.AccountID
	}
	meta := curM.PrConfirmMeta(acctLabel, sub.RepoFullName, sub.Number)
	bodyPreview := strings.TrimSpace(sub.Body)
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
			p.pendingConfirm = nil
			p.bumpPage()
		},
		OnConfirm: func() { p.executeReviewSubmission(prLocNow(), sub) },
	})
}

func (p *Plugin) executeReviewSubmission(m locales.Messages, sub domain.ReviewSubmission) {
	svc := p.Service()
	if svc == nil {
		return
	}
	prKey := sub.PRKey()
	p.pendingConfirm = nil
	d := p.reviewDraft(prKey)
	if d.submitting {
		return
	}
	d.submitting, d.errText = true, ""
	p.bumpPage()

	submittedBody := sub.Body
	run := func() {
		err := svc.SubmitReview(p.activeCtx(), sub)
		p.dispatchUI(func() {
			draft := p.reviewDraft(prKey)
			draft.submitting = false
			if err != nil {
				// 失败时严禁清空草稿，完整保留正文并在该 PR 下内联提示失败原因。
				draft.errText = m.PrSubmitFailed(err.Error())
			} else {
				// 仅当提交飞行期间草稿未被改写时才清空，避免抹掉用户新敲内容。
				if draft.body == submittedBody {
					draft.body = ""
					if draft.bodySig != nil {
						draft.bodySig.Set("")
					}
				}
				draft.errText = ""
				delete(p.details, prKey)
			}

			if err != nil {
				p.notifyToast(m.PrSubmitFailed(err.Error()), true)
			} else {
				p.notifyToast(m.PrSubmitSuccess(sub.Number), false)
				for _, item := range svc.Snapshot().Items {
					if item.Key() == prKey {
						p.loadPRDetailAsync(item, true)
						break
					}
				}
			}
			p.requestRepaint()
		})
	}

	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		go run()
		return
	}
	run()
}

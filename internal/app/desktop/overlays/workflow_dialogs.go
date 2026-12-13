// workflow_dialogs.go 渲染 Phase 4 连文件撤回/编辑重发双按钮确认框与交付卡单文件/整轮撤销确认框。
package overlays

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildRevertWithFilesDialog 渲染「撤回消息 / 编辑重发」时的文件变更预演与双按钮确认弹窗。
func (a *view) buildRevertWithFilesDialog() {
	r := theme.Reader()
	ovSig := a.OverlaySignals()
	ui.DynamicOn(ovSig.WorkflowRevertKey.Get, func(key uint64) {
		if key == 0 || a.AgentRuntime.Workflow.RevertModal == nil {
			return
		}
		a.renderRevertWithFilesDialog(r)
	})
}

func (a *view) renderRevertWithFilesDialog(r ui.Reader[theme.Palette]) {
	st := a.AgentRuntime.Workflow.RevertModal
	if st == nil {
		return
	}
	initP := r.Peek()
	title := ui.Untrack(locales.RevertFilesTitle)
	onlyChatLabel := ui.Untrack(locales.RevertOnlyChatButton)
	withFilesLabel := ui.Untrack(locales.RevertWithFilesButton)
	if st.IsEditResend {
		title = ui.Untrack(locales.RevertFilesEditTitle)
		onlyChatLabel = ui.Untrack(locales.RevertOnlyChatResendButton)
		withFilesLabel = ui.Untrack(locales.RevertWithFilesResendButton)
	}

	allSafe := !st.Checking && len(st.Plan.Files) > 0 && st.Plan.AllSafe()
	detail := ui.Untrack(func() string { return locales.RevertFilesDetail(len(st.Plan.Files)) })
	if st.Checking {
		detail = ui.Untrack(locales.RevertFilesChecking)
	} else if !allSafe && (len(st.Plan.Files) > 0 || st.Plan.Unrecorded) {
		detail = ui.Untrack(locales.RevertFilesBlockedDetail)
	}

	spec := kit.ConfirmDialogSpec{
		BackdropKey:    "revert-files-backdrop",
		DialogKey:      "revert-files-dialog",
		Width:          460,
		EstHeight:      280,
		BlockClose:     func() bool { return st.Submitting },
		Icon:           icons.TriangleAlert,
		IconSize:       18,
		IconColor:      initP.Warning,
		Title:          title,
		Detail:         detail,
		CancelKey:      "revert-files-cancel",
		CancelLabel:    func() string { return ui.Untrack(locales.CommonCancel) },
		CancelDisabled: st.Submitting,
		OnCancel: func() {
			if !st.Submitting {
				a.AgentRuntime.Workflow.RevertModal = nil
				a.ClearConfirmTarget()
				a.SyncConfirmDialogSignals()
			}
		},
		Body: func() {
			buildRevertPlanBody(st.Checking, st.Plan, r)
		},
	}

	if allSafe {
		spec.AlternateKey = "revert-files-only-chat"
		spec.AlternateLabel = onlyChatLabel
		spec.AlternateTone = kit.DialogToneSecondary
		spec.AlternateDisabled = st.Checking || st.Submitting
		spec.OnAlternate = func() {
			if !st.Submitting && a.host.ExecuteRevertWithFiles != nil {
				a.ClearConfirmTarget()
				a.SyncConfirmDialogSignals()
				a.host.ExecuteRevertWithFiles(false)
			}
		}
		spec.ConfirmKey = "revert-files-with-disk"
		spec.ConfirmLabel = withFilesLabel
		spec.ConfirmTone = kit.DialogToneDanger
		spec.ConfirmDisabled = st.Checking || st.Submitting
		spec.OnConfirm = func() {
			if !st.Submitting && a.host.ExecuteRevertWithFiles != nil {
				a.ClearConfirmTarget()
				a.SyncConfirmDialogSignals()
				a.host.ExecuteRevertWithFiles(true)
			}
		}
	} else {
		spec.ConfirmKey = "revert-files-only-chat"
		spec.ConfirmLabel = onlyChatLabel
		spec.ConfirmTone = kit.DialogToneDanger
		spec.ConfirmDisabled = st.Checking || st.Submitting
		spec.OnConfirm = func() {
			if !st.Checking && !st.Submitting && a.host.ExecuteRevertWithFiles != nil {
				a.ClearConfirmTarget()
				a.SyncConfirmDialogSignals()
				a.host.ExecuteRevertWithFiles(false)
			}
		}
	}

	kit.ConfirmDialog(spec)
}

func buildRevertPlanBody(checking bool, plan filechanges.RevertPlan, r ui.Reader[theme.Palette]) {
	if checking {
		return
	}
	if len(plan.Files) > 0 {
		layout.NativeScroll("revert-files-list", nil, layout.NativeScrollOptions{
			MaxHeight:   200,
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0)).Children(func() {
				for idx, f := range plan.Files {
					buildRevertPlanFileRow(idx, f, r)
				}
			})
		}).Style(
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		)
	}
	if plan.Unrecorded || len(plan.Warnings) > 0 {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Align(s.Center), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Radius(cur.RBtn), s.Background(cur.Warning.Alpha(0.10)),
					s.BorderColor(cur.Warning.Alpha(0.30)),
				)
			}),
		).Children(func() {
			ui.Icon(icons.TriangleAlert).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
			)
			ui.Text(func() string {
				if len(plan.Warnings) > 0 {
					return strings.Join(plan.Warnings, "；")
				}
				return locales.RevertFilesUnrecordedHint()
			}).Style(
				s.FontSize(12), s.Grow(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
		})
	}
}

func buildRevertPlanFileRow(idx int, f filechanges.RevertFile, r ui.Reader[theme.Palette]) {
	slash := filepath.ToSlash(f.DisplayPath)
	dir, name := "", slash
	if cut := strings.LastIndex(slash, "/"); cut >= 0 {
		dir, name = slash[:cut], slash[cut+1:]
	}
	ui.Column().Key(fmt.Sprintf("revert-file-row-%d", idx)).Style(
		s.Width(s.Fill), s.Padding(5, 10), s.Gap(2),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(name).Style(
				s.FontSize(12.5), s.FontWeight(500),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true), s.NoShrink(true),
			)
			if dir != "" {
				ui.Text(dir).Style(
					s.FontSize(11.5),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
			} else {
				ui.Spacer().Style(s.MinWidth(4))
			}
			diffstream.StatRow(f.Added, f.Removed, false)
		})
		if f.Problem != filechanges.ProblemNone && f.Reason != "" {
			ui.Text(f.Reason).Style(
				s.FontSize(11.5), s.LineHeight(1.35),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		}
	})
}

// buildDeliveryUndoConfirmDialog 渲染交付卡单文件或整轮原子撤销的二次确认弹窗。
func (a *view) buildDeliveryUndoConfirmDialog() {
	req := a.AgentRuntime.Workflow.UndoConfirm
	if req == nil {
		return
	}
	initP := theme.Reader().Peek()
	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey:  "delivery-undo-backdrop",
		DialogKey:    "delivery-undo-dialog",
		Width:        420,
		EstHeight:    180,
		Icon:         icons.Undo,
		IconSize:     18,
		IconColor:    initP.Danger,
		Title:        req.Title,
		Detail:       req.Detail,
		CancelKey:    "delivery-undo-cancel",
		CancelLabel:  func() string { return ui.Untrack(locales.CommonCancel) },
		ConfirmKey:   "delivery-undo-ok",
		ConfirmLabel: ui.Untrack(locales.DeliveryUndoConfirmButton),
		ConfirmTone:  kit.DialogToneDanger,
		OnCancel: func() {
			a.AgentRuntime.Workflow.UndoConfirm = nil
			a.ClearConfirmTarget()
			a.SyncConfirmDialogSignals()
		},
		OnConfirm: func() {
			a.ClearConfirmTarget()
			a.SyncConfirmDialogSignals()
			if a.host.ExecuteDeliveryUndo != nil {
				a.host.ExecuteDeliveryUndo()
			}
		},
	})
}

func (a *view) buildRevertConfirmDialog() {
	if a.Overlays.Confirms.Revert == nil {
		return
	}
	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey: "revert-backdrop", DialogKey: "revert-dialog", Width: 400, EstHeight: 168,
		Title: ui.Untrack(locales.RevertConfirmTitle), Detail: ui.Untrack(locales.RevertConfirmDetail),
		CancelKey: "revert-cancel", ConfirmKey: "revert-ok", ConfirmLabel: ui.Untrack(locales.RevertConfirmButton), ConfirmTone: kit.DialogToneDanger,
		OnCancel: func() {
			a.Overlays.Confirms.Revert = nil
			a.ClearConfirmTarget()
			a.SyncConfirmDialogSignals()
		},
		OnConfirm: func() {
			a.ClearConfirmTarget()
			a.SyncConfirmDialogSignals()
			if a.host.ConfirmRevertMessage != nil {
				a.host.ConfirmRevertMessage()
			}
		},
	})
}

// buildRetryConfirmDialog 对齐旧 Plume ResumeRow.tsx 的「重新生成这次回答？」确认框，避免误丢长回合工作。
func (a *view) buildRetryConfirmDialog() {
	if a.Overlays.Confirms.Retry == nil {
		return
	}
	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey: "retry-backdrop", DialogKey: "retry-dialog", Width: 420, EstHeight: 190,
		Title: ui.Untrack(locales.RetryConfirmTitle), Detail: ui.Untrack(locales.RetryConfirmDetail),
		CancelKey: "retry-cancel", ConfirmKey: "retry-ok", ConfirmLabel: ui.Untrack(locales.RetryConfirmButton), ConfirmTone: kit.DialogToneDanger,
		OnCancel: a.CloseRetryConfirmation,
		OnConfirm: func() {
			request := a.Overlays.Confirms.Retry
			if request == nil {
				return
			}
			targetSID := request.SessionID
			a.CloseRetryConfirmation()
			if a.host.RetryLastTurn != nil {
				a.host.RetryLastTurn(targetSID)
			}
		},
	})
}

func (a *view) buildArchivedClearDialog() {
	if !a.Settings.ArchivedClearConfirm {
		return
	}
	kit.ConfirmDialog(kit.ConfirmDialogSpec{
		BackdropKey: "arch-clear-backdrop", DialogKey: "arch-clear-dialog", Width: 400, EstHeight: 168,
		Title: ui.Untrack(locales.ArchivedClearConfirmTitle), Detail: ui.Untrack(locales.ArchivedClearConfirmDetail),
		CancelKey: "arch-clear-cancel", ConfirmKey: "arch-clear-ok", ConfirmLabel: ui.Untrack(locales.ArchivedClearConfirmButton), ConfirmTone: kit.DialogToneDanger,
		OnCancel: func() {
			a.Settings.ArchivedClearConfirm = false
			a.Signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		},
		OnConfirm: func() {
			a.Settings.ArchivedClearConfirm = false
			a.Signals.Notify(kit.DomainOverlays, kit.DomainSettings)
			if a.host.DeleteAllArchivedSessions != nil {
				a.host.DeleteAllArchivedSessions()
			}
		},
	})
}

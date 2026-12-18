// panel_plan_detail_draft.go 实现统一计划草案态（PhaseDraft/PhaseReviewing）选中节点详情与
// 实时双向编辑视图：标题、完整 Markdown 设计说明、目标文件增删、节点级批注约束与底部快捷动作。
package plan

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type draftStepSnap struct {
	found, reviewing bool
	step             corewf.PlanStep
	index, total     int
	phase            corewf.PlanPhase
	docDir           string
}

func draftSnapEqual(a, b draftStepSnap) bool {
	return a.found == b.found && a.index == b.index && a.total == b.total &&
		a.phase == b.phase && a.reviewing == b.reviewing && a.docDir == b.docDir &&
		a.step.ID == b.step.ID && a.step.Title == b.step.Title &&
		a.step.DetailMarkdown == b.step.DetailMarkdown && a.step.Suggested == b.step.Suggested &&
		a.step.UserEdited == b.step.UserEdited && slices.Equal(a.step.Files, b.step.Files) &&
		slices.Equal(a.step.Comments, b.step.Comments)
}

type draftDetailCtx struct {
	a               *view
	sid             string
	stepID          string
	keyPrefix       string
	docDir          string
	rc              planReactiveColors
	msgsFn          func() locales.Messages
	snapMemo        *ui.Memo[draftStepSnap]
	isReviewing     func() bool
	titleSig        *ui.Signal[string]
	detailSig       *ui.Signal[string]
	fileInputSig    *ui.Signal[string]
	commentInputSig *ui.Signal[string]
	previewMode     *ui.Signal[bool]
	undoTitle       string
	lastSelfTitle   string
}

func (a *view) readDraftStepSnap(sid, stepID string, planRev func() uint64) draftStepSnap {
	_ = planRev()
	plans := a.app.AgentRuntime.Workflow.Plans
	if plans == nil {
		return draftStepSnap{}
	}
	st := plans.Get(sid)
	if st == nil || st.Plan == nil {
		return draftStepSnap{}
	}
	up, docDir := st.Plan, ""
	if strings.TrimSpace(up.PlanFile) != "" {
		docDir = filepath.Dir(up.PlanFile)
	}
	for i, step := range up.Steps {
		if step.ID == stepID {
			return draftStepSnap{
				found: true, step: corewf.ClonePlanStep(step), index: i, total: len(up.Steps),
				phase: up.Phase, reviewing: up.Phase == corewf.PhaseReviewing, docDir: docDir,
			}
		}
	}
	return draftStepSnap{total: len(up.Steps), phase: up.Phase, reviewing: up.Phase == corewf.PhaseReviewing, docDir: docDir}
}

func (dc *draftDetailCtx) canMutate() (corewf.PlanStep, bool) {
	sn := dc.snapMemo.Peek()
	return sn.step, !sn.reviewing && dc.a.app.AgentRuntime.Workflow.Plans != nil
}

func (dc *draftDetailCtx) addTargetFile() {
	if cur, ok := dc.canMutate(); ok {
		if path := strings.TrimSpace(dc.fileInputSig.Peek()); path != "" {
			dc.a.app.AgentRuntime.Workflow.Plans.UpdateStepDetail(dc.sid, dc.stepID, cur.DetailMarkdown, append(slices.Clone(cur.Files), path), "")
			dc.fileInputSig.Set("")
		}
	}
}

func (dc *draftDetailCtx) removeTargetFile(target string) {
	if cur, ok := dc.canMutate(); ok {
		next := make([]string, 0, len(cur.Files))
		for _, f := range cur.Files {
			if f != target {
				next = append(next, f)
			}
		}
		dc.a.app.AgentRuntime.Workflow.Plans.UpdateStepDetail(dc.sid, dc.stepID, cur.DetailMarkdown, next, "")
	}
}

func (dc *draftDetailCtx) addStepComment() {
	if cur, ok := dc.canMutate(); ok {
		if note := strings.TrimSpace(dc.commentInputSig.Peek()); note != "" {
			dc.a.app.AgentRuntime.Workflow.Plans.UpdateStepComments(dc.sid, dc.stepID, append(slices.Clone(cur.Comments), note))
			dc.commentInputSig.Set("")
		}
	}
}

func (dc *draftDetailCtx) removeStepComment(idx int) {
	if cur, ok := dc.canMutate(); ok && idx >= 0 && idx < len(cur.Comments) {
		dc.a.app.AgentRuntime.Workflow.Plans.UpdateStepComments(dc.sid, dc.stepID, append(slices.Clone(cur.Comments[:idx]), cur.Comments[idx+1:]...))
	}
}

func (dc *draftDetailCtx) buildHeaderBadges() {
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(6)).Children(func() {
		planPillBadge(dc.keyPrefix+"-pos", func() string {
			sn := dc.snapMemo.Get()
			return dc.msgsFn().PlanDetailStepCounter(sn.index+1, sn.total)
		}, false, planInkBadgeColors)
		planPillBadge(dc.keyPrefix+"-phase", func() string { return planPhaseLabel(dc.snapMemo.Get().phase, dc.msgsFn()) }, true,
			func(cur theme.Palette) planBadgeColors { return planPhaseColors(dc.snapMemo.Get().phase, cur) })
		ui.Show(func() bool { return dc.snapMemo.Get().step.Suggested }, func() {
			planPillBadge(dc.keyPrefix+"-sug", func() string { return dc.msgsFn().PlanNodeSuggestedBadge() }, true, planVioletBadgeColors)
		})
		ui.Show(func() bool { return dc.snapMemo.Get().step.UserEdited }, func() {
			planPillBadge(dc.keyPrefix+"-edited", func() string { return dc.msgsFn().PlanNodeEditedBadge() }, false, planAccentBadgeColors)
		})
	})

	ui.Show(dc.isReviewing, func() {
		ui.Row().Key(dc.keyPrefix+"-rev-hint").Style(
			s.Width(s.Fill), s.Padding(8, 10), s.Gap(7), s.BorderWidth(1), s.Align(s.Center),
			theme.StyleOf(dc.rc.pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.Violet.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))), s.BorderColor(cur.Violet.Alpha(0.28)))
			}),
		).Children(func() {
			ui.Icon(icons.Sparkles).Style(s.Width(13), s.Height(13), s.TextColor(dc.rc.violet), s.NoShrink(true))
			ui.Text(func() string { return dc.msgsFn().PlanNodeReviewingLockHint() }).Style(s.FontSize(theme.FontCaption), s.TextColor(dc.rc.ink), s.Grow(1), s.MinWidth(0))
		})
	})
}

func (dc *draftDetailCtx) buildTitleCard() {
	planSectionCard(dc.keyPrefix+"-title-card", func() {
		planSectionHeading(func() string { return dc.msgsFn().PlanNodeTitleLabel() }, "", nil)
		buildDraftInputShell(dc.rc.pal, 7, 10, func() {
			titlePH := func() string { return dc.msgsFn().PlanNodeTitlePlaceholder() }
			ti := ui.TextInputBase(dc.titleSig).Placeholder(titlePH).
				OnChange(func() {
					if plans := dc.a.app.AgentRuntime.Workflow.Plans; plans != nil && !dc.snapMemo.Peek().reviewing {
						dc.lastSelfTitle = strings.TrimSpace(dc.titleSig.Peek())
						plans.RenameStep(dc.sid, dc.stepID, dc.titleSig.Peek())
					}
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						if !dc.snapMemo.Peek().reviewing {
							dc.titleSig.Set(dc.undoTitle)
							dc.lastSelfTitle = dc.undoTitle
							if plans := dc.a.app.AgentRuntime.Workflow.Plans; plans != nil {
								plans.RenameStep(dc.sid, dc.stepID, dc.undoTitle)
							}
						}
						return true
					}
					return false
				})
			ti.OnFocus(func(focused bool) {
				if focused {
					dc.undoTitle = dc.snapMemo.Peek().step.Title
					dc.lastSelfTitle = dc.undoTitle
				}
			})
			ti.Key(dc.keyPrefix+"-title-in").Label(titlePH).Disabled(dc.isReviewing).
				Style(s.Width(s.Fill), s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(dc.rc.ink), s.PlaceholderColor(dc.rc.inkFaint)).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		})
	})
}

func (a *view) buildDraftDesignCard(dc *draftDetailCtx) {
	planSectionCard(dc.keyPrefix+"-detail-card", func() {
		planSectionHeading(func() string { return dc.msgsFn().PlanNodeDesignHeading() }, "", func() {
			ui.Row().Style(
				s.Align(s.Center), s.Gap(2), s.Padding(2, 2), s.BorderWidth(1), s.NoShrink(true),
				theme.StyleOf(dc.rc.pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RXS), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				buildDraftModeTab(
					dc.keyPrefix+"-mode-edit",
					func() string { return dc.msgsFn().PlanNodeModeEdit() },
					func() bool { return !dc.previewMode.Get() },
					func() { dc.previewMode.Set(false) },
				)
				buildDraftModeTab(
					dc.keyPrefix+"-mode-prev",
					func() string { return dc.msgsFn().PlanNodeModePreview() },
					dc.previewMode.Get,
					func() { dc.previewMode.Set(true) },
				)
			})
		})

		ui.DynamicOn(dc.previewMode.Get, func(isPreview bool) {
			if isPreview {
				ui.DynamicOn(func() bool { return strings.TrimSpace(dc.detailSig.Get()) == "" }, func(empty bool) {
					if empty {
						ui.Text(func() string { return dc.msgsFn().PlanNodeDesignEmpty() }).Style(s.FontSize(theme.FontCaption), s.TextColor(dc.rc.inkFaint), s.Padding(4, 2))
						return
					}
					ui.Box().Style(s.Width(s.Fill), s.Padding(6, 4)).Children(func() {
						a.buildPlanMarkdownBlock(dc.keyPrefix+"-detail-md", dc.detailSig, dc.docDir)
					})
				})
				return
			}
			ui.Column().Style(
				s.Width(s.Fill), s.MinHeight(112), s.Padding(8, 10), s.BorderWidth(1),
				theme.StyleOf(dc.rc.pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Input), s.BorderColor(cur.Line), s.FocusWithin(s.BorderColor(cur.Accent)), theme.HoverAttr(cur.Animating))
				}),
			).Children(func() {
				designPH := func() string { return dc.msgsFn().PlanNodeDesignPlaceholder() }
				ta := ui.TextAreaBase(dc.detailSig).Lines(5, 14).Placeholder(designPH).
					OnChange(func() {
						if cur, ok := dc.canMutate(); ok {
							dc.a.app.AgentRuntime.Workflow.Plans.UpdateStepDetail(dc.sid, dc.stepID, dc.detailSig.Peek(), cur.Files, "")
						}
					})
				ta.Key(dc.keyPrefix+"-detail-ta").Label(designPH).Disabled(dc.isReviewing).
					Style(s.Width(s.Fill), s.MinHeight(94), s.FontSize(theme.FontSmall), s.LineHeight(1.5), s.TextColor(dc.rc.ink), s.PlaceholderColor(dc.rc.inkFaint)).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			})
		})
	})
}

func (a *view) buildDraftFilesCard(dc *draftDetailCtx, filesKeyMemo *ui.Memo[string]) {
	planSectionCard(dc.keyPrefix+"-files-card", func() {
		ui.DynamicOn(filesKeyMemo.Get, func(_ string) {
			sn := ui.Untrack(dc.snapMemo.Get)
			cnt := ""
			if len(sn.step.Files) > 0 {
				cnt = fmt.Sprintf("%d", len(sn.step.Files))
			}
			planSectionHeading(func() string { return dc.msgsFn().PlanNodeFilesHeading() }, cnt, nil)
			if len(sn.step.Files) == 0 {
				ui.Text(func() string { return dc.msgsFn().PlanNodeFilesEmpty() }).Style(s.FontSize(theme.FontCaption), s.TextColor(dc.rc.inkFaint))
			} else {
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					for idx, f := range sn.step.Files {
						if idx > 0 {
							planLineDivider()
						}
						fp := f
						var rmFn func()
						if !sn.reviewing {
							rmFn = func() { dc.removeTargetFile(fp) }
						}
						planFileRow(fmt.Sprintf("%s-file-%d", dc.keyPrefix, idx), fp, a.host.OnOpenFile, rmFn)
					}
				})
			}
		})
		a.buildDraftInlineAddRow(dc.keyPrefix+"-file", dc.fileInputSig,
			func() string { return dc.msgsFn().PlanNodeAddFilePlaceholder() },
			func() string { return dc.msgsFn().PlanNodeAddFileButton() },
			icons.Plus, action.ToneOutline, dc.isReviewing, dc.addTargetFile)
	})
}

func (a *view) buildDraftCommentsCard(dc *draftDetailCtx, commentsKeyMemo *ui.Memo[string]) {
	planSectionCard(dc.keyPrefix+"-comments-card", func() {
		ui.DynamicOn(commentsKeyMemo.Get, func(_ string) {
			sn := ui.Untrack(dc.snapMemo.Get)
			cnt := ""
			if len(sn.step.Comments) > 0 {
				cnt = fmt.Sprintf("%d", len(sn.step.Comments))
			}
			planSectionHeading(func() string { return dc.msgsFn().PlanNodeCommentsHeading() }, cnt, nil)
			if len(sn.step.Comments) == 0 {
				ui.Text(func() string { return dc.msgsFn().PlanNodeCommentsEmpty() }).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(dc.rc.inkFaint))
			} else {
				rmTip := func() string { return dc.msgsFn().PlanNodeRemoveCommentTip() }
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					for idx, cm := range sn.step.Comments {
						if idx > 0 {
							planLineDivider()
						}
						cIdx := idx
						ui.Row().Key(fmt.Sprintf("%s-cm-%d", dc.keyPrefix, cIdx)).Style(
							s.Width(s.Fill), s.Padding(7, 4), s.Gap(7), s.Align(s.Start),
						).Children(func() {
							ui.Box().Style(
								s.Width(18), s.Height(18), s.Radius(9),
								s.Margin(1, 0, 0, 0), s.Background(dc.rc.accentDim),
								s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							).Children(func() {
								ui.Text(fmt.Sprintf("%d", cIdx+1)).Style(
									s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightSemibold),
									s.FontFeatures("tnum"), s.TextColor(dc.rc.accent), s.SingleLine(true),
								)
							})
							ui.Text(cm).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(dc.rc.ink), s.Grow(1), s.MinWidth(0))
							if !sn.reviewing {
								action.IconButton(action.IconSpec{
									Key: fmt.Sprintf("%s-cm-rm-%d", dc.keyPrefix, cIdx), Icon: icons.Close,
									Label: rmTip, Tooltip: rmTip, Size: 20, IconSize: 10.5, ShrinkZero: true,
									OnClick: func() { dc.removeStepComment(cIdx) },
								}).Style(planRadiusXSStyle(dc.rc.pal))
							}
						})
					}
				})
			}
		})
		a.buildDraftInlineAddRow(dc.keyPrefix+"-cm", dc.commentInputSig,
			func() string { return dc.msgsFn().PlanNodeAddCommentPlaceholder() },
			func() string { return dc.msgsFn().PlanNodeAddCommentButton() },
			nil, action.ToneSecondary, dc.isReviewing, dc.addStepComment)
	})
}

func (a *view) buildDraftFooterActions(dc *draftDetailCtx) {
	if a.host.OnKeepPlanning == nil && a.host.OnApprovePlan == nil {
		return
	}
	ui.Row().Key(dc.keyPrefix+"-footer").Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Align(s.Center), s.Justify(s.End), s.BorderWidth(1, 0, 0, 0),
		s.Background(theme.ColorOf(dc.rc.pal, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.BorderColor(theme.ColorOf(dc.rc.pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		if a.host.OnKeepPlanning != nil {
			action.Button(action.ButtonSpec{
				Key: dc.keyPrefix + "-keep-planning", Icon: icons.Sparkles,
				Label: func() string {
					if dc.isReviewing() {
						return dc.msgsFn().PlanDetailReviewingBtn()
					}
					return dc.msgsFn().PlanDetailKeepPlanning()
				},
				Tone: action.ToneSecondary, Size: action.SizeMD, IconSize: 12.5,
				Disabled: dc.isReviewing, OnClick: a.host.OnKeepPlanning,
			})
		}
		if a.host.OnApprovePlan != nil {
			action.Button(action.ButtonSpec{
				Key: dc.keyPrefix + "-approve-plan", Icon: icons.Check,
				Label: func() string { return dc.msgsFn().PlanDetailApprovePlan() },
				Tone:  action.TonePrimary, Size: action.SizeMD, IconSize: 12.5,
				Disabled: dc.isReviewing, OnClick: a.host.OnApprovePlan,
			})
		}
	})
}

func (a *view) buildDraftNodeDetail(tabID int, sid, stepID string, planRev func() uint64, scrollSt *ui.ScrollState) {
	c := ui.Current()
	rc := newPlanReactiveColors()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	readSnap := func() draftStepSnap { return a.readDraftStepSnap(sid, stepID, planRev) }

	initSnap := ui.Untrack(readSnap)
	if !initSnap.found {
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key: fmt.Sprintf("plan-draft-empty-%d", tabID), Icon: icons.ListTodo, IconSize: 26,
			Title: locales.PlanDetailNoStepSelected, PadBottom: 20,
		})
		return
	}

	snapMemo := ui.NewMemoFunc(readSnap, draftSnapEqual)
	dc := &draftDetailCtx{
		a: a, sid: sid, stepID: stepID, keyPrefix: fmt.Sprintf("plan-draft-%d-%s", tabID, stepID),
		docDir: initSnap.docDir, rc: rc, msgsFn: msgsFn,
		snapMemo:        snapMemo,
		isReviewing:     func() bool { return snapMemo.Get().reviewing },
		titleSig:        ui.NewSignal(initSnap.step.Title),
		detailSig:       ui.NewSignal(initSnap.step.DetailMarkdown),
		fileInputSig:    ui.NewSignal(""),
		commentInputSig: ui.NewSignal(""),
		previewMode:     ui.NewSignal(false),
		undoTitle:       initSnap.step.Title,
		lastSelfTitle:   initSnap.step.Title,
	}

	// 双向同步：外部改动实时回填输入框，并避免裁掉用户正在键入的尾随空白（跳过首帧零 OwnedWrites）。
	// 仅在真正外部改动（非本输入框 OnChange 刚刚写出的值）时刷新 undoTitle，保证 Esc 撤销有效。
	firstTitle, firstDetail := true, true
	ui.Watch(func() string { return snapMemo.Get().step.Title }, func(ext, _ string) {
		if firstTitle {
			firstTitle = false
			return
		}
		if ext != dc.lastSelfTitle {
			dc.undoTitle = ext
			dc.lastSelfTitle = ext
		}
		if strings.TrimSpace(dc.titleSig.Peek()) != ext {
			dc.titleSig.Set(ext)
		}
	})
	ui.Watch(func() string { return snapMemo.Get().step.DetailMarkdown }, func(ext, _ string) {
		if firstDetail {
			firstDetail = false
			return
		}
		if strings.TrimSpace(dc.detailSig.Peek()) != ext {
			dc.detailSig.Set(ext)
		}
	})

	filesKeyMemo := ui.NewMemo(func() string {
		sn := snapMemo.Get()
		return fmt.Sprintf("%v\x1f%s", sn.reviewing, strings.Join(sn.step.Files, "\x00"))
	})
	commentsKeyMemo := ui.NewMemo(func() string {
		sn := snapMemo.Get()
		return fmt.Sprintf("%v\x1f%s", sn.reviewing, strings.Join(sn.step.Comments, "\x00"))
	})

	ui.Column().Key(dc.keyPrefix+"-root").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		a.buildPlanDetailScrollBody(dc.keyPrefix+"-scroll", scrollSt, func() {
			dc.buildHeaderBadges()
			dc.buildTitleCard()
			a.buildDraftDesignCard(dc)
			planLineDivider()
			a.buildDraftFilesCard(dc, filesKeyMemo)
			planLineDivider()
			a.buildDraftCommentsCard(dc, commentsKeyMemo)
		})
		a.buildDraftFooterActions(dc)
	})
}

func (a *view) buildDraftInlineAddRow(
	key string, sig *ui.Signal[string], placeholderFn, btnLabelFn func() string,
	btnIcon *ui.SVG, tone action.ButtonTone, isReviewing func() bool, onSubmit func(),
) {
	rc := newPlanReactiveColors()
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		buildDraftInputShell(rc.pal, 5, 8, func() {
			ti := ui.TextInputBase(sig).Placeholder(placeholderFn).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					onSubmit()
					return true
				}
				return false
			})
			ti.Key(key+"-in").Label(placeholderFn).Disabled(isReviewing).
				Style(s.Width(s.Fill), s.FontSize(theme.FontCaption), s.TextColor(rc.ink), s.PlaceholderColor(rc.inkFaint))
		})
		action.Button(action.ButtonSpec{
			Key:      key + "-add",
			Icon:     btnIcon,
			Label:    btnLabelFn,
			Tone:     tone,
			Size:     action.SizeMD,
			IconSize: 12,
			Disabled: func() bool { return isReviewing() || strings.TrimSpace(sig.Get()) == "" },
			OnClick:  onSubmit,
		})
	})
}

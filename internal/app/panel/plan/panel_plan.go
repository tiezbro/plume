// panel_plan.go 管理右侧「计划面板」的打开/复用/异步加载入口以及统一计划与历史只读 Markdown 的
// 常驻壳分流，确保外层面板在切换节点或视图时零重建闪烁。
package plan

import (
	"fmt"
	"log"
	"os"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type planPaneMode uint8

const (
	planPaneEmpty planPaneMode = iota
	planPaneUnified
	planPaneMarkdown
)

func (a *view) openPlanPanel(sessionID, reqID, title, filePath, md string) {
	a.closePanelAddMenu()
	plans := collectApprovedPlansCached(a.agentRuntime, a.viewFor(sessionID))
	st := &statewf.PlanPanelState{
		SessionID: sessionID,
		RequestID: reqID,
		Title:     title,
		FilePath:  filePath,
		Markdown:  md,
		Plans:     plans,
	}
	a.loadPlanContentIfNeeded(st)
	a.attachOrFocusPlanTab(sessionID, st)
}

func (a *view) attachOrFocusPlanTab(sessionID string, st *statewf.PlanPanelState) {
	// 仅复用归属同一会话的已弹出独立计划窗，防止跨会话覆写 OwnerSessionID 导致收回错切或误删关窗。
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Kind == state.PanelPlan && pw.OwnerSessionID == sessionID {
			pw.Tab.Plan = st
			if pw.Win != nil {
				pw.Win.Update(func() {})
				pw.Win.Focus()
			}
			a.signals.Notify(kit.DomainPanel)
			return
		}
	}
	a.panels.PanelOpen = true
	if existing := a.findPanelTabByKind(state.PanelPlan); existing != nil {
		a.dropActiveStartTab()
		existing.Plan = st
		a.panels.ActivePanelTabID = existing.Id
		if a.host.WindowSyncer != nil {
			a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		}
		a.signals.Notify(kit.DomainPanel)
		return
	}
	a.panels.NextPanelTabID++
	tab := &state.PanelTab{
		Id:   a.panels.NextPanelTabID,
		Kind: state.PanelPlan,
		Plan: st,
	}
	a.insertPanelTab(tab)
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
	a.signals.Notify(kit.DomainPanel)
}

func (a *view) loadPlanContentIfNeeded(st *statewf.PlanPanelState) {
	if st == nil || st.Markdown != "" || st.FilePath == "" {
		return
	}
	path := st.FilePath
	if a.rt == nil || !a.rt.HasDispatch() {
		if raw, err := os.ReadFile(path); err == nil {
			st.Markdown = string(raw)
		} else {
			log.Printf("plume: read plan file %q failed: %v", path, err)
		}
		return
	}
	st.Loading = true
	rt := a.rt
	rt.Spawn(func() {
		raw, err := os.ReadFile(path)
		rt.Dispatch(func() {
			if st.FilePath != path {
				return
			}
			st.Loading = false
			if err != nil {
				log.Printf("plume: async read plan file %q failed: %v", path, err)
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				a.signals.Notify(kit.DomainPanel)
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.NotifyPopoutWindows()
				}
				return
			}
			st.Markdown = string(raw)
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	})
}

func (a *view) buildPlanPane(tab *state.PanelTab) {
	if tab == nil {
		return
	}
	pal := theme.Reader()
	a.agentRuntime.Workflow.EnsureInit()
	plans := a.agentRuntime.Workflow.Plans
	panelRev := a.signals.Signal(kit.DomainPanel)
	chatRev := a.signals.Signal(kit.DomainChat)
	localRev := ui.NewSignal[uint64](0)
	bump := func() {
		localRev.Set(localRev.Peek() + 1)
		a.signals.Notify(kit.DomainPanel)
	}
	msgCountMemo := ui.NewMemo(func() int {
		_ = chatRev.Get()
		sid := ""
		if tab.Plan != nil {
			sid = strings.TrimSpace(tab.Plan.SessionID)
		}
		if sid == "" {
			sid = strings.TrimSpace(a.activeSessionID())
		}
		if v := a.viewFor(sid); v != nil {
			return len(v.Messages)
		}
		return 0
	})
	revTick := func() uint64 { return panelRev.Get() + localRev.Get() + uint64(msgCountMemo.Get()) }

	sidMemo := ui.NewMemo(func() string {
		_ = revTick()
		if tab.Plan != nil && strings.TrimSpace(tab.Plan.SessionID) != "" {
			return strings.TrimSpace(tab.Plan.SessionID)
		}
		return strings.TrimSpace(a.activeSessionID())
	})
	planRev := func() uint64 {
		sid := sidMemo.Get()
		if plans == nil || sid == "" {
			return 0
		}
		return plans.SessionSignal(sid).Get()
	}

	markdownDocMode := ui.NewSignal(false)
	type navFocus struct {
		sid    string
		stepID string
	}
	// 当切换选中节点时，自动从历史原文模式切回统一计划详情。
	firstNav := true
	ui.Watch(func() navFocus {
		sid := sidMemo.Get()
		_ = planRev()
		if plans == nil || sid == "" {
			return navFocus{sid: sid}
		}
		st := plans.Get(sid)
		if st == nil || st.Plan == nil {
			return navFocus{sid: sid}
		}
		return navFocus{sid: sid, stepID: st.SelectedStepID}
	}, func(next, prev navFocus) {
		if firstNav {
			firstNav = false
			return
		}
		if markdownDocMode.Peek() && (next.sid != prev.sid || next.stepID != prev.stepID) {
			markdownDocMode.Set(false)
		}
	})

	initMD := ""
	if tab.Plan != nil {
		initMD = tab.Plan.Markdown
	}
	mdOpts := &markdown.Options{}
	mdTextSig := ui.NewSignal(initMD)
	quoteInput := ui.NewSignal("")
	selectedQuote := ui.NewSignal("")
	noteInput := ui.NewSignal("")
	extMenuOpen := ui.NewSignal(false)
	var extMenuEl ui.Element
	var lastAutoQuote string

	firstRev := true
	ui.Watch(revTick, func(_, _ uint64) {
		if firstRev {
			firstRev = false
			return
		}
		if tab.Plan != nil && tab.Plan.Markdown != mdTextSig.Peek() {
			mdTextSig.Set(tab.Plan.Markdown)
		}
	})

	openRawMarkdown := func() {
		sid := sidMemo.Peek()
		up := plans.ActivePlan(sid)
		if tab.Plan == nil {
			tab.Plan = &statewf.PlanPanelState{SessionID: sid}
		}
		if up != nil {
			if strings.TrimSpace(tab.Plan.Title) == "" {
				tab.Plan.Title = up.DisplayGoal()
			}
			if strings.TrimSpace(tab.Plan.FilePath) == "" {
				tab.Plan.FilePath = up.PlanFile
			}
			if rendered := up.RenderMarkdown(); rendered != "" && (strings.TrimSpace(tab.Plan.Markdown) == "" || tab.Plan.RequestID == "") {
				tab.Plan.Markdown = rendered
			} else if strings.TrimSpace(tab.Plan.Markdown) == "" && up.MarkdownFallback != "" {
				tab.Plan.Markdown = up.MarkdownFallback
			}
			mdTextSig.Set(tab.Plan.Markdown)
		}
		markdownDocMode.Set(true)
		bump()
	}

	hasUnified := func() bool {
		sid := sidMemo.Get()
		_ = planRev()
		if plans == nil || sid == "" {
			return false
		}
		st := plans.Get(sid)
		return st != nil && st.Plan != nil
	}

	modeMemo := ui.NewMemo(func() planPaneMode {
		_ = revTick()
		if hasUnified() && !markdownDocMode.Get() {
			return planPaneUnified
		}
		st := tab.Plan
		if st == nil || (!st.Loading && strings.TrimSpace(st.Markdown) == "" && strings.TrimSpace(st.FilePath) == "") {
			return planPaneEmpty
		}
		return planPaneMarkdown
	})

	ui.Column().Key(fmt.Sprintf("plan-pane-%d", tab.Id)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(modeMemo.Get, func(mode planPaneMode) {
			switch mode {
			case planPaneUnified:
				a.buildUnifiedPlanPane(tab, sidMemo, planRev, openRawMarkdown)
			case planPaneMarkdown:
				var onBackUnified func()
				if ui.Untrack(hasUnified) {
					onBackUnified = func() {
						markdownDocMode.Set(false)
						bump()
					}
				}
				a.buildMarkdownPlanPane(tab, revTick, extMenuOpen, &extMenuEl, mdOpts, mdTextSig, selectedQuote, quoteInput, noteInput, &lastAutoQuote, bump, onBackUnified)
			default:
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("plan-empty-%d", tab.Id),
					Icon:      icons.FileText,
					IconSize:  28,
					IconColor: pal.Peek().InkFaint,
					Title:     func() string { return locales.PlanPanelEmpty() },
					PadBottom: 20,
				})
			}
		})
	})

	overlay.PopoverHost(func() bool {
		_ = revTick()
		st := tab.Plan
		if st == nil || !st.PickerOpen || modeMemo.Get() != planPaneMarkdown {
			return false
		}
		_, _, totalChoices := a.syncPlanMetadata(st)
		return totalChoices > 0
	}, overlay.PopoverHostOptions{}, func() {
		a.buildPlanPickerPopover(tab, revTick, bump)
	})

	overlay.PopoverHost(func() bool {
		_ = revTick()
		return modeMemo.Get() == planPaneMarkdown && extMenuOpen.Get() && tab.Plan != nil && tab.Plan.FilePath != ""
	}, overlay.PopoverHostOptions{}, func() {
		a.buildPlanExternalAppMenu(tab.Id, tab.Plan.FilePath, &extMenuEl, extMenuOpen)
	})
}

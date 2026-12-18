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
	if a.host.ClosePanelAddMenu != nil {
		a.host.ClosePanelAddMenu()
	}
	sid := strings.TrimSpace(sessionID)
	var plans []statewf.ApprovedPlanEntry
	if a.viewFor != nil {
		plans = collectApprovedPlansCached(a.agentRuntime, a.viewFor(sid))
	}

	var (
		ref       statewf.PanelTabRef
		poppedOut bool
	)
	if a.host.EnsurePlanTab != nil {
		ref, poppedOut = a.host.EnsurePlanTab(sid)
	}
	if ref.ID <= 0 {
		ref = a.host.ensureLocalPlanTabRef(sid)
	}

	owner := ref.Owner.Normalized()
	if owner.SessionID == "" && sid != "" {
		owner = owner.WithSession(sid)
	}
	nextGen := 0
	if prev := a.host.tabState(ref.ID); prev != nil {
		// 递增旧运行态世代号，防止旧在途异步读盘回写新打开的计划内容。
		prev.LoadGen++
		nextGen = prev.LoadGen
	}
	if strings.TrimSpace(title) == "" && sid != "" && a.agentRuntime != nil && a.agentRuntime.Workflow.Plans != nil {
		if pst := a.agentRuntime.Workflow.Plans.Get(sid); pst != nil && pst.Plan != nil {
			title = strings.TrimSpace(pst.Plan.DisplayGoal())
		}
	}
	st := &TabState{
		Owner:     owner,
		Visible:   true,
		LoadGen:   nextGen,
		SessionID: sid,
		RequestID: reqID,
		Title:     title,
		FilePath:  filePath,
		Markdown:  md,
		Plans:     plans,
	}
	if st.SessionID == "" {
		st.SessionID = owner.SessionID
	}
	a.host.setTabState(ref.ID, st)
	a.loadPlanContentIfNeeded(ref.ID, st)

	if poppedOut {
		a.notifyPopoutWindows()
	} else {
		a.notifyPersistNeeded(ref.ID)
	}
	if a.signals != nil {
		a.signals.Notify(kit.DomainPanel)
	}
}

func (a *view) loadPlanContentIfNeeded(tabID int, st *TabState) {
	if st == nil || st.Markdown != "" || st.FilePath == "" {
		return
	}
	path := st.FilePath
	var dispatch func(func())
	if a.rt != nil {
		dispatch = a.rt.DispatchFn()
	}
	if dispatch == nil {
		if raw, err := os.ReadFile(path); err == nil {
			st.Markdown = string(raw)
		} else {
			log.Printf("plume: read plan file %q failed: %v", path, err)
		}
		return
	}

	st.LoadGen++
	gen := st.LoadGen
	st.Loading = true
	rt := a.rt
	rt.Spawn(func() {
		raw, err := os.ReadFile(path)
		dispatch(func() {
			// 校验 tab 仍存活、指向同一实例且世代号/路径未变，确保 Dispose 或切计划后在途回调安全丢弃。
			if tabID > 0 && a.host.tabState(tabID) != st {
				return
			}
			if st.LoadGen != gen || st.FilePath != path {
				return
			}
			st.Loading = false
			if err != nil {
				log.Printf("plume: async read plan file %q failed: %v", path, err)
				if a.pushToast != nil {
					a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				}
				if a.signals != nil {
					a.signals.Notify(kit.DomainPanel)
				}
				a.notifyPopoutWindows()
				return
			}
			st.Markdown = string(raw)
			if a.signals != nil {
				a.signals.Notify(kit.DomainPanel)
			}
			a.notifyPopoutWindows()
		})
	})
}

func (a *view) buildPlanPane(ref statewf.PanelTabRef) {
	if !ref.Valid() {
		return
	}
	tabID := ref.ID
	a.host.ensureTabState(ref)
	pal := theme.Reader()
	if a.agentRuntime != nil {
		a.agentRuntime.Workflow.EnsureInit()
	}
	var plans *statewf.UnifiedPlanManager
	if a.agentRuntime != nil {
		plans = a.agentRuntime.Workflow.Plans
	}
	panelRev := a.signals.Signal(kit.DomainPanel)
	chatRev := a.signals.Signal(kit.DomainChat)
	localRev := ui.NewSignal[uint64](0)
	bump := func() {
		localRev.Set(localRev.Peek() + 1)
		a.signals.Notify(kit.DomainPanel)
	}
	resolveTabSessionID := func() string {
		if sid := tabSessionID(a.host.tabState(tabID)); sid != "" {
			return sid
		}
		if sid := strings.TrimSpace(ref.Owner.SessionID); sid != "" {
			return sid
		}
		if a.activeSessionID != nil {
			return strings.TrimSpace(a.activeSessionID())
		}
		return ""
	}
	msgCountMemo := ui.NewMemo(func() int {
		_ = chatRev.Get()
		sid := resolveTabSessionID()
		if a.viewFor != nil {
			if v := a.viewFor(sid); v != nil {
				return len(v.Messages)
			}
		}
		return 0
	})
	revTick := func() uint64 { return panelRev.Get() + localRev.Get() + uint64(msgCountMemo.Get()) }

	sidMemo := ui.NewMemo(func() string {
		_ = revTick()
		return resolveTabSessionID()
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

	c := ui.Current()
	firstTitleSync := true
	syncTabTitle := func(goal string) {
		if goal == "" {
			return
		}
		if st := a.host.tabState(tabID); st != nil && strings.TrimSpace(st.Title) != goal {
			st.Title = goal
			if a.signals != nil {
				a.signals.Notify(kit.DomainPanel)
			}
		}
	}
	ui.Watch(func() string {
		sid := sidMemo.Get()
		_ = planRev()
		if plans == nil || sid == "" {
			return ""
		}
		if pst := plans.Get(sid); pst != nil && pst.Plan != nil {
			return strings.TrimSpace(pst.Plan.DisplayGoal())
		}
		return ""
	}, func(goal, _ string) {
		if firstTitleSync {
			firstTitleSync = false
			if goal != "" && c != nil {
				c.Post(func() { syncTabTitle(goal) })
			}
			return
		}
		syncTabTitle(goal)
	})

	initMD := ""
	if st := a.host.tabState(tabID); st != nil {
		initMD = st.Markdown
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
		if st := a.host.tabState(tabID); st != nil && st.Markdown != mdTextSig.Peek() {
			mdTextSig.Set(st.Markdown)
		}
	})

	openRawMarkdown := func() {
		sid := sidMemo.Peek()
		st := a.host.ensureTabState(ref)
		if st == nil {
			return
		}
		if strings.TrimSpace(st.SessionID) == "" {
			st.SessionID = sid
		}
		if plans != nil {
			if up := plans.ActivePlan(sid); up != nil {
				if strings.TrimSpace(st.Title) == "" {
					st.Title = up.DisplayGoal()
				}
				if strings.TrimSpace(st.FilePath) == "" {
					st.FilePath = up.PlanFile
				}
				if rendered := up.RenderMarkdown(); rendered != "" && (strings.TrimSpace(st.Markdown) == "" || st.RequestID == "") {
					st.Markdown = rendered
				} else if strings.TrimSpace(st.Markdown) == "" && up.MarkdownFallback != "" {
					st.Markdown = up.MarkdownFallback
				}
				mdTextSig.Set(st.Markdown)
			}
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
		st := a.host.tabState(tabID)
		if st == nil || (!st.Loading && strings.TrimSpace(st.Markdown) == "" && strings.TrimSpace(st.FilePath) == "") {
			return planPaneEmpty
		}
		return planPaneMarkdown
	})

	ui.Column().Key(fmt.Sprintf("plan-pane-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(modeMemo.Get, func(mode planPaneMode) {
			switch mode {
			case planPaneUnified:
				a.buildUnifiedPlanPane(tabID, sidMemo, planRev, openRawMarkdown)
			case planPaneMarkdown:
				var onBackUnified func()
				if ui.Untrack(hasUnified) {
					onBackUnified = func() {
						markdownDocMode.Set(false)
						bump()
					}
				}
				a.buildMarkdownPlanPane(tabID, revTick, extMenuOpen, &extMenuEl, mdOpts, mdTextSig, selectedQuote, quoteInput, noteInput, &lastAutoQuote, bump, onBackUnified)
			default:
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("plan-empty-%d", tabID),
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
		st := a.host.tabState(tabID)
		if st == nil || !st.PickerOpen || modeMemo.Get() != planPaneMarkdown {
			return false
		}
		_, _, totalChoices := a.syncPlanMetadata(st)
		return totalChoices > 0
	}, overlay.PopoverHostOptions{}, func() {
		a.buildPlanPickerPopover(tabID, revTick, bump)
	})

	overlay.PopoverHost(func() bool {
		_ = revTick()
		st := a.host.tabState(tabID)
		return modeMemo.Get() == planPaneMarkdown && extMenuOpen.Get() && st != nil && st.FilePath != ""
	}, overlay.PopoverHostOptions{}, func() {
		if st := a.host.tabState(tabID); st != nil {
			a.buildPlanExternalAppMenu(tabID, st.FilePath, &extMenuEl, extMenuOpen)
		}
	})
}

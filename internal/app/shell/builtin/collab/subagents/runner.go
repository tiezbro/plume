// runner.go 实现 L1 domain.Runner 与 *state.App 的宿主桥接（CreateWithOptions / StartTurn / StopSession）、
// 面板定位打开以及「仅写入父会话主输入框草稿、绝不自动发送」的续跑草稿辅助。
package subagents

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
)

type appRunner struct{ plugin *Plugin }

var _ domain.Runner = (*appRunner)(nil)

func (r *appRunner) CreateChildSession(ctx context.Context, req domain.CreateChildReq) (string, error) {
	a := r.plugin.app
	if a == nil {
		return "", errors.New("subagents: app state unavailable")
	}
	projectID, cwd, parentHarness := "", strings.TrimSpace(req.CWD), ""
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		if parent, err := a.RT.Data.Store.Get(ctx, req.ParentID); err == nil {
			projectID, cwd, parentHarness = parent.ProjectID, cmp.Or(cwd, parent.CWD), strings.TrimSpace(parent.HarnessID)
		}
	} else if a.RT == nil || !a.RT.HasDispatch() {
		if parent, ok := a.FindSession(req.ParentID); ok {
			projectID, cwd, parentHarness = parent.ProjectID, cmp.Or(cwd, parent.CWD), strings.TrimSpace(parent.HarnessID)
		}
	}
	// 严格校验固定外部引擎/模型绑定：外部插件已卸载或缺失时立刻报错，严禁创建子会话或静默回退到其他收费模型。
	resolvedModel, modelErr := state.ComposerModel{}, error(nil)
	if a.RT != nil && a.RT.HasDispatch() {
		a.RT.CallUI(ctx, func() { resolvedModel, modelErr = r.resolveChildModel(req.Model, req.ParentID, parentHarness) })
	} else {
		resolvedModel, modelErr = r.resolveChildModel(req.Model, req.ParentID, parentHarness)
	}
	if modelErr != nil && (strings.TrimSpace(req.Model) != "" || parentHarness != "") {
		return "", modelErr
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return "", nil
	}
	summary, err := a.RT.Data.Store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: projectID, CWD: cwd, ParentID: req.ParentID, Owner: domain.PluginID,
		Title: req.Title, TitleEdited: true, Model: cmp.Or(resolvedModel.Id, req.Model),
		HarnessID: childModelHarnessID(resolvedModel), ThinkingEffort: req.Thinking, PinModel: true,
	})
	if err != nil {
		return "", err
	}
	r.plugin.dispatchUI(func() {
		r.ensureChildView(summary.ID)
		a.Sessions = append(a.Sessions, summary)
	})
	return summary.ID, nil
}

func (r *appRunner) StartChildTurn(_ context.Context, req domain.StartChildTurnReq) error {
	a := r.plugin.app
	if a == nil || r.plugin.shellHost.StartTurn == nil {
		return nil
	}
	async := a.RT != nil && a.RT.HasDispatch()
	var syncErr error
	r.plugin.dispatchUI(func() {
		model, err := r.resolveChildModel(req.Model, req.ParentID, "")
		if err != nil {
			if async {
				if reg := r.plugin.Registry(); reg != nil {
					reg.OnChildTurnFinished(req.SessionID, "failed", err.Error())
				}
			} else {
				syncErr = err
			}
			return
		}
		view := r.ensureChildView(req.SessionID)
		r.plugin.shellHost.StartTurn(view, req.Prompt, nil, req.IsContinue && strings.TrimSpace(req.Prompt) == "", model)
	})
	return syncErr
}

func (r *appRunner) StopChildSession(sessionID string) {
	a := r.plugin.app
	if a == nil || strings.TrimSpace(sessionID) == "" || r.plugin.shellHost.StopSession == nil {
		return
	}
	r.plugin.dispatchUI(func() { r.plugin.shellHost.StopSession(sessionID) })
}

func (r *appRunner) ensureChildView(sid string) *state.SessionView {
	a := r.plugin.app
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	if a.Views[sid] == nil {
		a.Views[sid] = &state.SessionView{Id: sid}
	}
	return a.Views[sid]
}

func (r *appRunner) LatestChildOutput(sessionID string) (string, guard.TodoProgress) {
	a := r.plugin.app
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return "", guard.TodoProgress{}
	}
	var msgs []llm.Message
	if a.RT.Data.Store != nil {
		msgs, _ = a.RT.Data.Store.Messages(context.Background(), sessionID)
	}
	var replyText string
	for i := len(msgs) - 1; i >= 0 && replyText == ""; i-- {
		if msgs[i].Role == llm.RoleAssistant {
			replyText = strings.TrimSpace(msgs[i].Text())
		}
	}
	if replyText == "" && a.RT.Data.Store == nil {
		if v := a.Views[sessionID]; v != nil {
			for i := len(v.Messages) - 1; i >= 0 && replyText == ""; i-- {
				if v.Messages[i] != nil && !v.Messages[i].Mine {
					replyText = strings.TrimSpace(v.Messages[i].Text)
				}
			}
		}
	}
	todos := workflow.LatestTodoList(msgs)
	prog := guard.TodoProgress{HasList: len(todos) > 0, Total: len(todos)}
	for _, it := range todos {
		if it.Status == workflow.TodoCompleted {
			prog.Completed++
		}
	}
	return replyText, prog
}

func childModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}

func (r *appRunner) resolveChildModel(pinnedID, parentID, parentHarness string) (state.ComposerModel, error) {
	a := r.plugin.app
	if a == nil {
		return state.ComposerModel{}, errors.New("subagents: no model configured to run subagent")
	}
	if id := strings.TrimSpace(pinnedID); id != "" {
		if idx := a.ModelIndexByID(id); idx >= 0 {
			return a.Models[idx], nil
		}
		for _, m := range a.Models {
			if m.ModelID == id {
				return m, nil
			}
		}
		return state.ComposerModel{}, fmt.Errorf("subagents: bound model/engine %q is unavailable; refusing silent fallback", id)
	}
	wantHarness, parentModel := strings.TrimSpace(parentHarness), ""
	if parentID != "" {
		if parent, ok := a.FindSession(parentID); ok {
			wantHarness, parentModel = cmp.Or(wantHarness, strings.TrimSpace(parent.HarnessID)), strings.TrimSpace(parent.Model)
		}
	}
	if wantHarness != "" {
		if parentModel != "" {
			for _, m := range a.Models {
				if childModelHarnessID(m) == wantHarness && (m.Id == parentModel || m.ModelID == parentModel) {
					return m, nil
				}
			}
		}
		for _, m := range a.Models {
			if childModelHarnessID(m) == wantHarness {
				return m, nil
			}
		}
		return state.ComposerModel{}, fmt.Errorf("subagents: parent external engine %q is unavailable; refusing silent fallback", wantHarness)
	}
	if r.plugin.shellHost.ModelForSession != nil && parentID != "" {
		if m, ok := r.plugin.shellHost.ModelForSession(parentID); ok {
			return m, nil
		}
	}
	if m, ok := a.ActiveModel(); ok {
		return m, nil
	}
	return state.ComposerModel{}, errors.New("subagents: no model configured to run subagent")
}

// OpenPanelForTask 选中目标任务并在右侧打开或聚焦该子智能体专属的顶层面板标签页（标题为对应任务标题）。
func (p *Plugin) OpenPanelForTask(sessionID, taskID string) {
	p.openPanelForTask(sessionID, taskID, false)
}

func (p *Plugin) openPanelForTask(sessionID, taskID string, deferNotify bool) {
	if p == nil || !p.enabled.Load() {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && p.app != nil {
		sid = strings.TrimSpace(p.app.ActiveSessionID())
	}
	tid := strings.TrimSpace(taskID)
	if sid != "" && tid != "" {
		p.selectedTask[sid] = tid
		delete(p.manualClosed, sid)
	}
	a := p.app
	if a == nil {
		return
	}
	defer func() {
		if deferNotify {
			if c := currentUIContext(); c != nil {
				c.Post(func() { p.bumpUI(kit.DomainPanel, kit.DomainPlugins) })
			} else {
				p.notifyMounts(false)
			}
			return
		}
		p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
	}()

	kind := state.PanelTabKind(domain.PanelKind)
	tasks := p.listTasksForSession(sid)
	if tid == "" && len(tasks) > 0 {
		tid = p.resolveSelectedTask(sid, tasks).ID
		if sid != "" && tid != "" {
			p.selectedTask[sid] = tid
		}
	}

	if tid != "" {
		if existing := p.findPanelTabForTask(tid); existing != nil {
			p.activatePanelTab(existing, sid, tid, tasks)
			return
		}
		if emptyTab := p.findUnboundSubagentTab(tasks); emptyTab != nil {
			p.panelTabTasks[emptyTab.Id] = tid
			p.activatePanelTab(emptyTab, sid, tid, tasks)
			return
		}
	} else if existing := p.findPreferredSubagentTab(sid); existing != nil {
		p.activatePanelTab(existing, sid, p.panelTabTasks[existing.Id], tasks)
		return
	}

	a.Panels.NextPanelTabID++
	tab := &state.PanelTab{
		Id:    a.Panels.NextPanelTabID,
		Kind:  kind,
		Title: p.initialTabTitleForTask(tid, tasks),
		Icon:  icons.Bot,
	}
	if tid != "" {
		p.panelTabTasks[tab.Id] = tid
	}
	a.Panels.PanelOpen = true
	a.InsertPanelTab(tab)
	if p.shellHost.SyncCurrentSessionPanelPersistence != nil {
		p.shellHost.SyncCurrentSessionPanelPersistence()
	}
}

// TogglePanel 开关右侧子智能体面板（供 ⌥⌘U 与 Cmd+K 调用）：
// 当前激活页已是子智能体标签时收起面板；已有未聚焦的子智能体标签时优先激活而不重复新建。
func (p *Plugin) TogglePanel() {
	if p == nil || !p.enabled.Load() || p.app == nil {
		return
	}
	a := p.app
	kind := state.PanelTabKind(domain.PanelKind)
	sid := strings.TrimSpace(a.ActiveSessionID())
	if a.Panels.PanelOpen {
		if cur := a.ActivePanelTab(); cur != nil && cur.Kind == kind {
			if p.shellHost.TogglePanelKindShortcut != nil {
				p.shellHost.TogglePanelKindShortcut(kind)
			} else {
				a.Panels.PanelOpen = false
			}
			p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
			return
		}
	}
	if existing := p.findPreferredSubagentTab(sid); existing != nil {
		tasks := p.listTasksForSession(sid)
		tid := p.panelTabTasks[existing.Id]
		if tid == "" && len(tasks) > 0 {
			if resolved, ok := p.resolveTaskForPanelTab(existing.Id, sid, tasks); ok {
				tid = resolved.ID
			}
		}
		p.activatePanelTab(existing, sid, tid, tasks)
		p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
		return
	}
	if p.shellHost.TogglePanelKindShortcut != nil {
		p.shellHost.TogglePanelKindShortcut(kind)
		if opened := a.FindPanelTabByKind(kind); opened != nil {
			tasks := p.listTasksForSession(sid)
			if len(tasks) > 0 {
				if resolved, ok := p.resolveTaskForPanelTab(opened.Id, sid, tasks); ok {
					opened.Title = p.initialTabTitleForTask(resolved.ID, tasks)
				}
			}
		}
		p.bumpUI(kit.DomainPanel, kit.DomainPlugins)
		return
	}
	p.OpenPanelForTask(sid, "")
}

// DraftInParentComposer 将续跑或重新派发提示词严格写入父会话主输入框草稿，绝不自动发送。
func (p *Plugin) DraftInParentComposer(parentID, text, toast string) {
	if p == nil || p.app == nil || strings.TrimSpace(text) == "" {
		return
	}
	a := p.app
	targetID := cmp.Or(strings.TrimSpace(parentID), a.ActiveSessionID())
	draft := a.SnapshotSessionDraft(targetID)
	draft.Text = text
	a.UpdateSessionDraft(targetID, draft)
	if toast != "" {
		p.notifyToast(toast, false)
	}
	p.bumpUI(kit.DomainPanel)
}

func (p *Plugin) hookStoreTruncation() {
	if p == nil || p.app == nil || p.app.RT.Data.Store == nil || p.cancelTruncation != nil {
		return
	}
	store := p.app.RT.Data.Store
	cancel := store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
		reg := p.Registry()
		if !p.enabled.Load() || strings.TrimSpace(sessionID) == "" || reg == nil {
			return
		}
		keptCount, cutoffMs := 0, int64(0)
		if recs, err := store.Records(context.Background(), sessionID); err == nil && len(recs) > 0 {
			keptCount, cutoffMs = len(recs), recs[len(recs)-1].Message.Timestamp
		}
		if stopped := reg.StopTruncatedTasks(sessionID, removedToolCallIDs, keptCount, cutoffMs); len(stopped) > 0 {
			p.requestRepaint()
		}
	})
	unregister := p.app.RT.OnClose(cancel)
	p.cancelTruncation = func() {
		unregister()
		cancel()
	}
}

func (p *Plugin) lookupTaskForCard(parentID, callID, taskID string) (domain.TaskRecord, bool) {
	return p.lookupTaskByRef(parentID, "", callID, taskID)
}
func (p *Plugin) lookupTaskForDelivery(req stateplugins.DeliveryRowReq, taskID string) (domain.TaskRecord, bool) {
	return p.lookupTaskByRef(req.SessionID, req.SourceSession, req.ToolCallID, taskID)
}

func (p *Plugin) lookupTaskByRef(parentID, sourceSess, callID, taskID string) (domain.TaskRecord, bool) {
	st := p.Registry().Store()
	if taskID != "" {
		if t, ok := st.GetTask(taskID); ok {
			return t, true
		}
	}
	if sourceSess != "" {
		if t, ok := st.FindBySession(sourceSess); ok {
			return t, true
		}
	}
	for _, t := range st.ListTasks(parentID) {
		if callID != "" && t.ToolCallID == callID {
			return t, true
		}
	}
	return domain.TaskRecord{}, false
}

func (p *Plugin) sessionCWD(sessionID string) string {
	if p.app == nil {
		return ""
	}
	return p.app.SessionCWD(sessionID)
}

func (p *Plugin) resolveDeliveryEntries(req stateplugins.DeliveryRowReq) []domain.SubagentDeliveryEntry {
	entries := domain.ParseSubagentDeliveryEntries(req.Details)
	if len(entries) > 0 {
		for i := range entries {
			if t, ok := p.lookupTaskForDelivery(req, entries[i].TaskID); ok {
				e := &entries[i]
				e.TaskID, e.Agent = chooseStr(e.TaskID != "", e.TaskID, t.ID), chooseStr(e.Agent != "", e.Agent, t.Agent)
				e.Description, e.Status = chooseStr(e.Description != "", e.Description, t.Description), chooseStr(e.Status != "", e.Status, string(t.State))
				e.StopReason = chooseStr(e.StopReason != "", e.StopReason, string(t.StopReason))
			}
			entries[i].Agent = chooseStr(entries[i].Agent != "", entries[i].Agent, "general")
		}
		return entries
	}
	if t, ok := p.lookupTaskForDelivery(req, ""); ok {
		return []domain.SubagentDeliveryEntry{{
			TaskID:      t.ID,
			SessionID:   t.SessionID,
			Agent:       t.Agent,
			Description: t.Description,
			Status:      string(t.State),
			StopReason:  string(t.StopReason),
		}}
	}
	return []domain.SubagentDeliveryEntry{{SessionID: req.SourceSession, Agent: "general", Description: strings.TrimSpace(req.Summary), Status: req.Status}}
}

var taskMoodByState = map[domain.TaskState]display.AvatarMood{
	domain.TaskRunning: display.AvatarMoodWorking, domain.TaskDone: display.AvatarMoodDone,
	domain.TaskFailed: display.AvatarMoodFailed, domain.TaskStopped: display.AvatarMoodStopped,
}

func taskAvatarMood(st domain.TaskState, waiting bool) display.AvatarMood {
	if waiting || st == domain.TaskQueued {
		return display.AvatarMoodWaiting
	}
	return cmp.Or(taskMoodByState[st], display.AvatarMoodIdle)
}

func (p *Plugin) taskAvatar(parentID, taskID, agent string, avatars map[string]display.Avatar) display.Avatar {
	base := avatarFor(avatars, agent)
	if taskID == "" || parentID == "" || p.Registry() == nil {
		return base
	}
	return display.DistinctAvatarVariant(base, domain.TaskAgentSlot(p.Registry().Store().ListTasks(parentID), taskID, agent))
}

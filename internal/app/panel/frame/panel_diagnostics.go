// panel_diagnostics.go 桥接右侧「后台任务（⌘J）」与「调用轨迹（⌘L）」单实例面板及其按需端口发现、轨迹读取与导出浮层。
package frame

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	diagpanel "plume/internal/app/panel/frame/diagnostics"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	corediag "plume/internal/core/agent/runtime/diagnostics"
)

func (a *view) openSingletonDiagTab(kind state.PanelTabKind) {
	a.ClosePanelAddMenu()
	a.DropActiveStartTab()
	a.Panels.PanelOpen = true
	if existing := a.FindPanelTabByKind(kind); existing != nil {
		a.Panels.ActivePanelTabID = existing.Id
	} else {
		a.Panels.NextPanelTabID++
		a.InsertPanelTab(&state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: kind})
	}
	a.syncPanelPersistence()
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainOverlays)
}
func (a *view) openTasksPanel(locateJobID string) {
	if id := strings.TrimSpace(locateJobID); id != "" {
		a.AgentRuntime.JobsPanel.RequestLocate(id)
	}
	a.openSingletonDiagTab(state.PanelTasks)
}
func (a *view) openTracePanel(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = a.CurrentID
	}
	if sid != "" {
		a.AgentRuntime.TracePanel.SwitchSession(sid)
		a.refreshTraceEntriesAsync(sid)
	}
	a.openSingletonDiagTab(state.PanelTrace)
}
func (a *view) copyDiagText(text string) {
	if c := currentUIContext(); c != nil {
		c.WriteClipboard(text)
	} else if a.Host.WriteClipboardText != nil {
		a.Host.WriteClipboardText(text)
	}
}
func (a *view) dispatchDiagUI(fn func()) {
	if a != nil && a.RT != nil && a.RT.HasDispatch() {
		a.RT.Dispatch(fn)
		return
	}
	fn()
}
func (a *view) livePanelBoundsW() float32 {
	if a.Panels.PanelHandle.Valid() {
		if w := a.Panels.PanelHandle.Bounds().W; w > 0 {
			return w
		}
	}
	return a.Panels.PanelLastBodyW
}

func (a *view) tasksHost(shown bool) diagpanel.TasksHost {
	scratchRoot := ""
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.ScratchMgr != nil {
		scratchRoot = a.RT.Data.ScratchMgr.Root()
	}
	curSID := func() string { return a.CurrentID }
	listJobs := func() []bgjobs.JobSnapshot {
		if sid := curSID(); a.RT != nil && a.RT.Ext != nil && a.RT.Ext.BgJobs != nil && sid != "" {
			return a.RT.Ext.BgJobs.List(sid)
		}
		return nil
	}
	openFile := a.Host.OpenLocalPathChecked
	return diagpanel.TasksHost{
		SessionID:           curSID,
		Shown:               shown,
		Reduced:             a.ReduceMotion(),
		ScratchRoot:         scratchRoot,
		Jobs:                listJobs,
		Subagents:           func() []diagpanel.SubagentItem { return a.collectSubagentItems(curSID()) },
		Revision:            a.Signals.Signal(kit.DomainPanel),
		OnDiscoverEndpoints: a.discoverJobEndpointsAsync,
		OnStopJob: func(_, jobID string, force bool) error {
			if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.BgJobs == nil {
				return nil
			}
			err := a.RT.Ext.BgJobs.Kill(jobID, force)
			a.dispatchDiagUI(func() { a.Signals.Notify(kit.DomainPanel) })
			return err
		},
		OnOpenSubagent: a.openSubagentFromTasks, OnStopSubagent: a.stopSubagentFromTasks,
		OnOpenExternal: func(rawURL string) {
			if err := mygo.Shell.OpenExternal(rawURL); err != nil {
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
		},
		OnOpenFile: openFile, OnCopyText: a.copyDiagText,
	}
}

func (a *view) collectSubagentItems(parentID string) []diagpanel.SubagentItem {
	sid := strings.TrimSpace(parentID)
	if sid == "" {
		return nil
	}
	var tasks []diagpanel.ChildTaskSnapshot
	if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.ChildTasks() != nil {
		for _, tk := range a.RT.Collab.ChildTasks().ListForParent(sid) {
			tasks = append(tasks, diagpanel.ChildTaskSnapshot{
				ID: tk.ID, ChildID: tk.ChildID, Title: tk.Title,
				Instruction: tk.Instruction, Status: string(tk.Status), UpdatedAt: tk.UpdatedAt,
			})
		}
	}
	var hist []diagpanel.SubagentSessionSnapshot
	for _, s := range a.Sessions {
		if s.ID == "" || (s.ParentSessionID != sid && s.ParentID() != sid) || strings.TrimSpace(s.Owner) != "plume.subagents" {
			continue
		}
		v := a.Views[s.ID]
		hist = append(hist, diagpanel.SubagentSessionSnapshot{
			ID: s.ID, Title: s.Title, Running: v != nil && v.Cancel != nil, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		})
	}
	return diagpanel.BuildSubagentItems(tasks, hist)
}

func (a *view) openSubagentFromTasks(sessionID, taskID string) {
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		if plug, ok := a.RT.Ext.Plugins.Plugin("plume.subagents"); ok {
			if opener, ok := plug.(interface{ OpenPanelForTask(string, string) }); ok {
				opener.OpenPanelForTask(sessionID, taskID)
				return
			}
		}
	}
	a.launchPluginPanelKind(state.PanelTabKind("subagents"))
}

func (a *view) stopSubagentFromTasks(taskID string) error {
	id := strings.TrimSpace(taskID)
	if id == "" {
		return nil
	}
	var childID string
	if a.RT != nil && a.RT.Collab != nil && a.RT.Collab.ChildTasks() != nil {
		if tk, ok := a.RT.Collab.ChildTasks().Get(id); ok {
			childID = tk.ChildID
		}
		a.RT.Collab.ChildTasks().Cancel(id, "user_stop")
	}
	if a.host.StopSession != nil {
		if childID != "" {
			a.host.StopSession(childID)
		} else if a.Views != nil && a.Views[id] != nil {
			a.host.StopSession(id)
		}
	}
	a.dispatchDiagUI(func() { a.Signals.Notify(kit.DomainPanel) })
	return nil
}

func (a *view) lifeCtx() context.Context {
	if a != nil && a.RT != nil && a.RT.LifeCtx != nil {
		return a.RT.LifeCtx
	}
	return context.Background()
}

func (a *view) discoverJobEndpointsAsync(sessionID string, jobs []bgjobs.JobSnapshot) {
	if len(jobs) == 0 {
		a.AgentRuntime.JobsPanel.SetEndpoints(sessionID, map[string][]bgjobs.ServiceEndpoint{}, "", time.Now())
		if c := currentUIContext(); c != nil {
			c.Post(func() { a.Signals.Notify(kit.DomainPanel) })
			return
		}
		a.Signals.Notify(kit.DomainPanel)
		return
	}
	baseCtx := a.lifeCtx()
	if baseCtx.Err() != nil {
		return
	}
	copied := append([]bgjobs.JobSnapshot(nil), jobs...)
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		defer cancel()
		found := bgjobs.DiscoverEndpoints(ctx, copied)
		if baseCtx.Err() == nil {
			a.dispatchDiagUI(func() {
				a.AgentRuntime.JobsPanel.SetEndpoints(sessionID, found, "", time.Now())
				a.Signals.Notify(kit.DomainPanel)
			})
		}
	}()
}

func (a *view) traceSessionID() string {
	if sid := strings.TrimSpace(a.AgentRuntime.TracePanel.ActiveSessionID); sid != "" {
		return sid
	}
	return a.CurrentID
}

func (a *view) traceCacheVersion(sessionID string) string {
	diagVer := "history"
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Diagnostics != nil {
		diagVer = a.RT.Data.Diagnostics.SessionVersion(sessionID)
	}
	if s, ok := a.FindSession(sessionID); ok {
		return fmt.Sprintf("%s|m:%d:%d", diagVer, s.MessageCount, s.UpdatedAt)
	}
	return diagVer
}

func (a *view) loadHistoryTraceObservations(ctx context.Context, sessionID string) ([]corediag.Observation, error) {
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return nil, nil
	}
	msgs, err := a.RT.Data.Store.Messages(ctx, sessionID)
	if err != nil || len(msgs) == 0 {
		return nil, err
	}
	hist := make([]diagpanel.HistoryMessage, 0, len(msgs))
	for _, msg := range msgs {
		hm := diagpanel.HistoryMessage{
			Role: msg.Role, SpokenText: msg.SpokenText(), Text: msg.Text(), ThinkingText: msg.ThinkingText(),
			Synthetic: msg.Synthetic, ToolResultOnly: msg.IsToolResultOnly(),
			Timestamp: msg.Timestamp, StartedAt: msg.StartedAt, FinishedAt: msg.FinishedAt,
			Provider: msg.Provider, Model: msg.Model, StopReason: msg.StopReason, ErrorMessage: msg.ErrorMessage,
		}
		if msg.Usage != nil {
			hm.Usage = &diagpanel.HistoryUsage{
				Input: msg.Usage.Input, Output: msg.Usage.Output,
				CacheRead: msg.Usage.CacheRead, CacheWrite: msg.Usage.CacheWrite,
			}
		}
		for _, blk := range msg.Content {
			if blk.Type != "tool_use" && blk.Type != "tool_result" {
				continue
			}
			rawIn := string(blk.Input)
			if rawIn == "" {
				rawIn = blk.RawInput
			}
			hm.Blocks = append(hm.Blocks, diagpanel.HistoryBlock{
				Type: blk.Type, ID: blk.ID, Name: blk.Name, Input: rawIn,
				ToolUseID: blk.ToolUseID, Result: blk.Result, Summary: blk.Summary,
				Status: blk.Status, IsError: blk.IsError, DurationMs: blk.DurationMs,
			})
		}
		hist = append(hist, hm)
	}
	return diagpanel.BuildHistoryObservations(sessionID, hist), nil
}

func (a *view) refreshTraceEntriesAsync(sessionID string) {
	if a.RT == nil || (a.RT.Data.Diagnostics == nil && a.RT.Data.Store == nil) || strings.TrimSpace(sessionID) == "" {
		return
	}
	store := a.RT.Data.Diagnostics
	baseCtx := a.lifeCtx()
	if baseCtx.Err() != nil {
		return
	}
	cache := a.AgentRuntime.TracePanel.SessionCache(sessionID)
	ver := a.traceCacheVersion(sessionID)
	if cache.Version == ver && !cache.Loading {
		return
	}
	cache.Loading = true
	go func() {
		if baseCtx.Err() != nil {
			return
		}
		var (
			obs []corediag.Observation
			err error
		)
		if store != nil {
			obs, err = store.List(sessionID)
		}
		if err == nil && len(obs) == 0 && a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
			obs, err = a.loadHistoryTraceObservations(baseCtx, sessionID)
		}
		if baseCtx.Err() != nil {
			return
		}
		var entries []corediag.Entry
		errText := ""
		if err != nil {
			errText = err.Error()
		} else {
			entries = corediag.BuildEntries(obs)
		}
		a.dispatchDiagUI(func() {
			a.AgentRuntime.TracePanel.SetSessionEntries(sessionID, ver, entries, errText)
			if a.traceSessionID() == sessionID {
				a.Signals.Notify(kit.DomainPanel)
				if a.traceCacheVersion(sessionID) != ver {
					a.refreshTraceEntriesAsync(sessionID)
				}
			}
		})
	}()
}

func (a *view) traceHost(shown bool, panelW float32) diagpanel.TraceHost {
	curSID := func() string { return a.traceSessionID() }
	sid := curSID()
	if shown && sid != "" && a.RT != nil && (a.RT.Data.Diagnostics != nil || a.RT.Data.Store != nil) {
		if cache := a.AgentRuntime.TracePanel.SessionCache(sid); !cache.Loading && cache.Version != a.traceCacheVersion(sid) {
			a.refreshTraceEntriesAsync(sid)
		}
	}
	titleFor := func(id string) string {
		if id != "" && a.host.SessionTitleByID != nil {
			return a.host.SessionTitleByID(id)
		}
		return ""
	}
	cache := a.AgentRuntime.TracePanel.SessionCache(sid)
	panelWidthFn := func() float32 {
		if panelW > 0 {
			return panelW
		}
		return a.livePanelBoundsW()
	}
	return diagpanel.TraceHost{
		SessionID:    curSID,
		SessionTitle: func() string { return titleFor(curSID()) },
		Shown:        shown,
		Reduced:      a.ReduceMotion(),
		Version:      cache.Version,
		Entries:      func() []corediag.Entry { return a.AgentRuntime.TracePanel.SessionCache(curSID()).Entries },
		Loading:      func() bool { return a.AgentRuntime.TracePanel.SessionCache(curSID()).Loading },
		LoadError:    func() string { return a.AgentRuntime.TracePanel.SessionCache(curSID()).Error },
		PanelWidth:   panelWidthFn,
		Revision:     a.Signals.Signal(kit.DomainPanel),
		OnRefresh: func(targetSID string) {
			if targetSID == "" {
				targetSID = curSID()
			}
			if targetSID != "" {
				a.AgentRuntime.TracePanel.SessionCache(targetSID).Version = ""
				a.refreshTraceEntriesAsync(targetSID)
			}
		},
		OnReadRequest: func(targetSID, requestID string) (*corediag.RequestPayload, error) {
			if a.RT == nil || a.RT.Data == nil || a.RT.Data.Diagnostics == nil {
				return nil, nil
			}
			if targetSID == "" {
				targetSID = curSID()
			}
			return a.RT.Data.Diagnostics.ReadRequest(targetSID, requestID)
		},
		OnExport: func(format, filename string, data []byte) error {
			return diagpanel.SaveTraceExport(a.Host.SaveFileDialog, format, filename, data)
		},
		OnCopyText: a.copyDiagText,
	}
}

func (a *view) buildTasksPane() {
	diagpanel.BuildTasksPanel(&a.AgentRuntime.JobsPanel, a.tasksHost(true))
}
func (a *view) buildTracePane(bodyW func() float32) {
	w := float32(0)
	if bodyW != nil {
		w = ui.Untrack(bodyW)
	}
	host := a.traceHost(true, w)
	if bodyW != nil {
		host.PanelWidth = func() float32 { return max(bodyW(), a.livePanelBoundsW()) }
	}
	diagpanel.BuildTracePanel(&a.AgentRuntime.TracePanel, host)
}

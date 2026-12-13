// launch_host.go 将 L1 spawnsession.Host 适配到 *state.App：建会话视图、调 StartTurn、执行 RunWorktreeInit、
// 归档会话、解析模型与思考档位选项及汇总派生顶层会话实时状态与耗时。
package spawnsession

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	corescripts "plume/internal/core/workspace/project/scripts"
	domain "plume/internal/plugin/builtin/collab/spawnsession"
)

type hostAdapter struct {
	p *Plugin
}

func (h *hostAdapter) Store() *session.Store {
	if h.p == nil || h.p.app == nil {
		return nil
	}
	return h.p.app.RT.Data.Store
}

func (h *hostAdapter) TurnCauses() *delivery.CauseTracker {
	if h.p == nil || h.p.app == nil {
		return nil
	}
	return h.p.app.RT.Collab.Causes()
}

func (h *hostAdapter) SpawnedReports() *delivery.SpawnedReportTracker {
	if h.p == nil || h.p.app == nil {
		return nil
	}
	return h.p.app.RT.Collab.SpawnedReports()
}

func (h *hostAdapter) CollabHub() *delivery.CollabHub {
	if h.p == nil || h.p.app == nil {
		return nil
	}
	return h.p.app.RT.Collab.Hub()
}

func (h *hostAdapter) WorktreeRootDir(_ session.Summary) string {
	if h.p != nil && h.p.app != nil && strings.TrimSpace(h.p.app.DataDir) != "" {
		return filepath.Join(h.p.app.DataDir, "worktrees")
	}
	return ""
}

func (h *hostAdapter) OffersEnabled() bool {
	return h.p != nil && h.p.OffersEnabled()
}

func (h *hostAdapter) SetOffersEnabled(on bool) {
	if h.p != nil {
		h.p.SetOffersEnabled(on)
	}
}

func (h *hostAdapter) OnStateChanged() {
	if h.p != nil {
		h.p.requestRepaint()
	}
}

func (h *hostAdapter) Now() time.Time {
	if h.p == nil {
		return time.Now()
	}
	h.p.mu.RLock()
	fn := h.p.clock
	h.p.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (h *hostAdapter) RunWorktreeInit(ctx context.Context, sessionID, projectID, projectRoot, worktreePath string) error {
	if h.p == nil || h.p.app == nil || h.p.shellHost.RunWorktreeInit == nil {
		return nil
	}
	_, err := h.p.shellHost.RunWorktreeInit(ctx, corescripts.WorktreeInitRequest{
		SessionID:    sessionID,
		ProjectID:    projectID,
		ProjectRoot:  projectRoot,
		WorktreePath: worktreePath,
	})
	return err
}

func (h *hostAdapter) ArchiveSession(ctx context.Context, sessionID string) error {
	a := h.p.app
	if a == nil {
		return domain.ErrHostUnavailable
	}
	if h.p.shellHost.SetSessionArchived != nil {
		// 非阻塞投递到 UI 主线程，避免在 EventTurnFinished（已处于主线程回调内）触发自死锁。
		h.p.dispatchUI(func() {
			h.p.shellHost.SetSessionArchived(sessionID, true)
		})
		return nil
	}
	if a.RT.Data.Store != nil {
		updated, err := a.RT.Data.Store.SetArchived(ctx, sessionID, true)
		if err != nil {
			return err
		}
		h.p.dispatchUI(func() {
			for i := range a.Sessions {
				if a.Sessions[i].ID == sessionID {
					a.Sessions[i] = updated
					break
				}
			}
		})
	}
	return nil
}

func (h *hostAdapter) StartSessionTurn(ctx context.Context, sum session.Summary, prompt, modelID, _ string) error {
	a := h.p.app
	if a == nil {
		return domain.ErrHostUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var startErr error
	if !a.RT.CallUI(ctx, func() {
		if ctx.Err() != nil {
			startErr = ctx.Err()
			return
		}
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		view := a.Views[sum.ID]
		if view == nil {
			view = &state.SessionView{
				Id:            sum.ID,
				GroupExpanded: map[string]bool{},
				QnavHovered:   -1,
			}
			a.Views[sum.ID] = view
		}
		upsertSessionSummary(a, sum)
		if h.p.shellHost.StartTurn != nil {
			model, ok := resolveComposerModel(a, h.p.shellHost, sum.ID, modelID)
			if !ok {
				startErr = fmt.Errorf("no available model for spawned session")
				return
			}
			h.p.shellHost.StartTurn(view, prompt, nil, false, model)
		}
	}) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return domain.ErrHostUnavailable
	}
	return startErr
}

func (p *Plugin) dispatchUI(fn func()) {
	if fn == nil {
		return
	}
	if p.app != nil {
		p.app.RT.PostUI(fn)
		return
	}
	fn()
}

func upsertSessionSummary(a *state.App, sum session.Summary) {
	if a == nil {
		return
	}
	for i := range a.Sessions {
		if a.Sessions[i].ID == sum.ID {
			a.Sessions[i] = sum
			return
		}
	}
	a.Sessions = append([]session.Summary{sum}, a.Sessions...)
}

func resolveComposerModel(a *state.App, h *Host, sessionID, want string) (state.ComposerModel, bool) {
	if a == nil {
		return state.ComposerModel{}, false
	}
	want = strings.TrimSpace(want)
	if want != "" {
		if idx := a.ModelIndexByID(want); idx >= 0 {
			return a.Models[idx], true
		}
		for _, m := range a.Models {
			if m.ModelID == want || m.Name == want {
				return m, true
			}
		}
	}
	if h != nil && h.ModelForSession != nil && sessionID != "" {
		if m, ok := h.ModelForSession(sessionID); ok {
			return m, true
		}
	}
	return a.ActiveModel()
}

func (p *Plugin) defaultModelAndEffort() (string, string) {
	if p.app == nil {
		return "", string(llm.ThinkingMedium)
	}
	// 对齐 Electron PluginModelControls：未选择时展示默认模型与默认思考档位，不跟随父会话覆盖。
	modelID := strings.TrimSpace(p.app.Prefs.Model)
	if modelID != "" && p.app.ModelIndexByID(modelID) < 0 {
		modelID = ""
	}
	if modelID == "" {
		if mdl, ok := p.app.ActiveModel(); ok {
			modelID = mdl.Id
		}
	}
	effort := string(p.app.Prefs.ResolvedThinkingEffort())
	if effort == "" {
		effort = string(llm.ThinkingOff)
	}
	return modelID, effort
}

func (p *Plugin) resolveComposerModelInfo(modelID string) (state.ComposerModel, bool) {
	if p.app == nil {
		return state.ComposerModel{}, false
	}
	if id := strings.TrimSpace(modelID); id != "" {
		if idx := p.app.ModelIndexByID(id); idx >= 0 {
			return p.app.Models[idx], true
		}
		for _, m := range p.app.Models {
			if m.ModelID == id {
				return m, true
			}
		}
	}
	return p.app.ActiveModel()
}

func (p *Plugin) modelDisplayName(modelID string, txt uiStrings) string {
	if p.app != nil && strings.TrimSpace(modelID) != "" {
		if idx := p.app.ModelIndexByID(modelID); idx >= 0 {
			if name := strings.TrimSpace(p.app.Models[idx].Name); name != "" {
				return name
			}
			return p.app.Models[idx].ModelID
		}
		for _, m := range p.app.Models {
			if m.ModelID == modelID {
				if name := strings.TrimSpace(m.Name); name != "" {
					return name
				}
				return m.ModelID
			}
		}
		return modelID
	}
	if p.app != nil {
		if m, ok := p.app.ActiveModel(); ok && strings.TrimSpace(m.Name) != "" {
			return m.Name
		}
	}
	return txt.modelDefault
}

func (p *Plugin) spawnedChildrenOf(originID string) []session.Summary {
	if p.app == nil || strings.TrimSpace(originID) == "" {
		return nil
	}
	oid := strings.TrimSpace(originID)
	var out []session.Summary
	for _, s := range p.app.Sessions {
		if s.IsChild() || s.IsSubsession() {
			continue
		}
		if s.SpawnOriginID() == oid || strings.TrimSpace(s.ForkedFrom) == oid {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b session.Summary) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

type linkedSessionState struct {
	summary      session.Summary
	running      bool
	waiting      bool
	stopped      bool
	failed       bool
	done         bool
	currentStep  string
	waitingTitle string
	elapsed      string
}

func (p *Plugin) inspectLinkedSession(sum session.Summary, now time.Time) linkedSessionState {
	st := linkedSessionState{summary: sum}
	if p.app == nil {
		return st
	}
	for _, pa := range p.app.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID == sum.ID {
			st.waiting = true
			st.waitingTitle = strings.TrimSpace(pa.Req.Title)
			break
		}
	}
	if view := p.app.Views[sum.ID]; view != nil {
		if view.Cancel != nil {
			st.running = true
		}
		st.currentStep = strings.TrimSpace(view.LastToolSummary)
		if !st.running && len(view.Messages) > 0 {
			last := view.Messages[len(view.Messages)-1]
			if last != nil && strings.TrimSpace(last.Failed) != "" {
				st.failed = true
			}
		}
	}
	if !st.running && p.hasSessionBackgroundWork(sum.ID) {
		st.running = true
	}
	if !st.running && sum.Stop != nil {
		switch strings.ToLower(strings.TrimSpace(string(sum.Stop.Reason))) {
		case "aborted", "cancelled", "canceled", "interrupted":
			st.stopped = true
		case "error", "max_turns", "stalled":
			st.failed = true
		case "done", "completed":
			st.done = true
		}
	}
	if !st.running && !st.stopped && !st.failed && !st.done {
		switch p.app.SessionActivity(sum.ID) {
		case state.ActivityFailed:
			st.failed = true
		case state.ActivityDone:
			st.done = true
		}
	}
	st.elapsed = formatLinkedDuration(sum, st.running, now)
	return st
}

func formatLinkedDuration(sum session.Summary, running bool, now time.Time) string {
	if sum.CreatedAt <= 0 {
		return ""
	}
	start := time.UnixMilli(sum.CreatedAt)
	end := now
	if !running && sum.UpdatedAt > sum.CreatedAt {
		end = time.UnixMilli(sum.UpdatedAt)
	}
	secs := max(0, int(end.Sub(start)/time.Second))
	mins := secs / 60
	if mins < 60 {
		return fmt.Sprintf("%d:%02d", mins, secs%60)
	}
	return fmt.Sprintf("%d:%02d", mins/60, mins%60)
}

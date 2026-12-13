// parent_ops.go 实现 L1 ParentController 的宿主状态适配与会话/偏好基础查询辅助。
package sidechat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
)

func (p *Plugin) toolDeps() sidechatdomain.ToolDeps {
	a := p.app
	var store *session.Store
	if a != nil {
		store = a.RT.Data.Store
	}
	deps := sidechatdomain.ToolDeps{
		Store: store,
		SessionLookup: func(_ context.Context, sid string) (session.Summary, bool) {
			return p.lookupSessionBg(sid)
		},
		ListSessions: func(ctx context.Context) ([]session.Summary, error) {
			return p.allSessions(ctx), nil
		},
		Parent: &appParentController{plugin: p},
	}
	if a != nil {
		deps.ChildTasks = a.RT.Collab.ChildTasks()
		deps.LetterLedger = a.RT.Collab.Ledger()
		deps.CollabHub = a.RT.Collab.Hub()
		deps.PeerPacer = a.RT.Collab.PeerPacer
	}
	return deps
}

func (p *Plugin) allSessions(ctx context.Context) []session.Summary {
	if p.app == nil {
		return nil
	}
	if p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil {
		if listed, err := p.app.RT.Data.Store.List(ctx); err == nil && len(listed) > 0 {
			return listed
		}
	}
	if p.app.RT != nil && p.app.RT.HasDispatch() {
		return nil
	}
	out := make([]session.Summary, len(p.app.Sessions))
	copy(out, p.app.Sessions)
	return out
}

// lookupSessionBg 优先查并发安全 SQLite Store，绝不在后台无锁遍历 a.Sessions。
func (p *Plugin) lookupSessionBg(sessionID string) (session.Summary, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || p.app == nil {
		return session.Summary{}, false
	}
	if p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil {
		if s, err := p.app.RT.Data.Store.Get(context.Background(), sid); err == nil {
			return s, true
		}
	}
	if p.app.RT == nil || !p.app.RT.HasDispatch() {
		return p.app.FindSession(sid)
	}
	return session.Summary{}, false
}

func (p *Plugin) isSessionPlanMode(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if p.app == nil || sid == "" {
		return false
	}
	inMem := false
	if p.app.RT.CallUI(context.Background(), func() {
		inMem = p.app.AgentRuntime.Workflow.PlanModeBySess != nil && p.app.AgentRuntime.Workflow.PlanModeBySess[sid]
	}) && inMem {
		return true
	}
	if p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil {
		if rec, err := p.app.RT.Data.Store.Context(context.Background(), sid); err == nil && rec.PlanMode {
			return true
		}
	}
	return false
}

func (p *Plugin) runOnUI(fn func()) {
	if fn == nil {
		return
	}
	if p.app != nil {
		p.app.RT.PostUI(fn)
		return
	}
	fn()
}

func newUIID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

type appParentController struct {
	plugin *Plugin
}

func (c *appParentController) Status(parentID string) sidechatdomain.ParentStatus {
	a := c.plugin.app
	if a == nil {
		return sidechatdomain.ParentStatus{}
	}
	var st sidechatdomain.ParentStatus
	if !a.RT.CallUI(context.Background(), func() {
		st.Running = a.IsRunning(parentID)
		if a.AgentRuntime.Workflow.PlanModeBySess != nil && a.AgentRuntime.Workflow.PlanModeBySess[parentID] {
			st.PlanMode = true
		}
		if s, ok := a.FindSession(parentID); ok {
			st.Title = s.Title
		}
		if v := a.Views[parentID]; v != nil {
			st.QueuedCount = len(v.Queue)
		}
		for _, pa := range a.AgentRuntime.Approvals {
			if pa != nil && pa.Req.SessionID == parentID {
				st.PendingApprovals++
			}
		}
	}) {
		st = sidechatdomain.ParentStatus{}
	}
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		if st.Title == "" {
			if s, err := a.RT.Data.Store.Get(context.Background(), parentID); err == nil {
				st.Title = s.Title
			}
		}
		if !st.PlanMode {
			if rec, err := a.RT.Data.Store.Context(context.Background(), parentID); err == nil && rec.PlanMode {
				st.PlanMode = true
			}
		}
	}
	return st
}

func (c *appParentController) Stop(_ context.Context, parentID string) error {
	a := c.plugin.app
	if a == nil {
		return errors.New("app unavailable")
	}
	c.plugin.runOnUI(func() {
		if c.plugin.shellHost.StopSession != nil {
			c.plugin.shellHost.StopSession(parentID)
		} else if v := a.Views[parentID]; v != nil && v.Cancel != nil {
			v.Cancel()
			v.Cancel = nil
		}
		a.RT.OnSessionStopped(parentID)
	})
	return nil
}

func (c *appParentController) Resume(_ context.Context, parentID string) error {
	a := c.plugin.app
	if a == nil {
		return errors.New("app unavailable")
	}
	c.plugin.runOnUI(func() {
		if c.plugin.shellHost.ContinueSession != nil {
			c.plugin.shellHost.ContinueSession(parentID)
		}
	})
	return nil
}

func (c *appParentController) EnqueueFromChild(ctx context.Context, parentID, childID, title, instruction string) (session.QueueItem, error) {
	a := c.plugin.app
	if a == nil {
		return session.QueueItem{}, errors.New("app unavailable")
	}
	item := session.QueueItem{
		ID:          newUIID("sctask"),
		Text:        instruction,
		Preview:     title,
		DisplayText: instruction,
		Origin:      "child",
		ChildID:     childID,
		FromPlugin:  sidechatdomain.PluginID,
		CreatedAt:   time.Now().UnixMilli(),
	}
	if a.RT.Data.Store != nil {
		saved, err := a.RT.Data.Store.Enqueue(ctx, parentID, item)
		if err != nil {
			return session.QueueItem{}, err
		}
		item = saved
	}
	c.plugin.runOnUI(func() {
		if v := c.plugin.ensureSessionView(parentID); v != nil {
			if !slices.ContainsFunc(v.Queue, func(existing session.QueueItem) bool { return existing.ID == item.ID }) {
				v.Queue = append(v.Queue, item)
				v.QueueOpGen++
			}
			if v.Cancel == nil && !v.Loading && !v.Truncating && !v.Compacting && c.plugin.shellHost.PumpIdleQueueHead != nil {
				if startedID, ok := c.plugin.shellHost.PumpIdleQueueHead(v); ok && startedID != "" && a.RT.Collab.ChildTasks() != nil {
					a.RT.Collab.ChildTasks().MarkRunning(startedID)
				}
			}
			c.plugin.notifyDomains(kit.DomainChat, kit.DomainPanel)
		}
	})
	return item, nil
}

func (c *appParentController) ClearChildQueue(ctx context.Context, parentID string) (int, error) {
	a := c.plugin.app
	if a == nil {
		return 0, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	hasStore := a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil
	cleared := 0
	var removedIDs map[string]bool
	if hasStore {
		items, err := a.RT.Data.Store.ListQueue(ctx, parentID)
		if err != nil {
			return 0, err
		}
		removedIDs = make(map[string]bool, len(items))
		for _, it := range items {
			if it.Origin != "child" {
				continue
			}
			if err := a.RT.Data.Store.RemoveQueueItem(ctx, parentID, it.ID); err != nil {
				return cleared, err
			}
			removedIDs[it.ID] = true
			cleared++
		}
	}
	memCleared := 0
	ok := a.RT.CallUI(ctx, func() {
		v := a.Views[parentID]
		if v == nil || len(v.Queue) == 0 {
			return
		}
		kept := make([]session.QueueItem, 0, len(v.Queue))
		for _, it := range v.Queue {
			if (hasStore && removedIDs[it.ID]) || (!hasStore && it.Origin == "child") {
				memCleared++
				continue
			}
			kept = append(kept, it)
		}
		v.Queue = kept
		v.QueueOpGen++
		if memCleared > 0 {
			c.plugin.notifyDomains(kit.DomainChat, kit.DomainPanel)
		}
	})
	if !ok {
		if ctx != nil && ctx.Err() != nil {
			return cleared, ctx.Err()
		}
		return cleared, nil
	}
	if cleared == 0 {
		cleared = memCleared
	}
	return cleared, nil
}

func (c *appParentController) AppendSyntheticNote(ctx context.Context, parentID, text string) error {
	a := c.plugin.app
	if a == nil || a.RT.Data.Store == nil {
		return nil
	}
	_, err := a.RT.Data.Store.AppendRecord(ctx, parentID, session.Record{
		Origin:     "child",
		FromPlugin: sidechatdomain.PluginID,
		Message: llm.Message{
			Role:      llm.RoleUser,
			Synthetic: true,
			Timestamp: time.Now().UnixMilli(),
			Content:   []llm.Content{{Type: "text", Text: text}},
		},
	})
	return err
}

func (p *Plugin) ensureSessionView(sessionID string) *state.SessionView {
	a := p.app
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	if v := a.Views[sessionID]; v != nil {
		return v
	}
	v := &state.SessionView{
		Id:            sessionID,
		GroupExpanded: map[string]bool{},
		QnavHovered:   -1,
	}
	a.Views[sessionID] = v
	return v
}

func (p *Plugin) reconcileLiveSessions() {
	if p.app == nil {
		return
	}
	live := map[string]bool{}
	if p.app.RT.Data.Store != nil {
		if all, err := p.app.RT.Data.Store.List(context.Background()); err == nil {
			for _, s := range all {
				live[s.ID] = true
			}
		}
	}
	for _, s := range p.app.Sessions {
		if s.ID != "" {
			live[s.ID] = true
		}
	}
	if len(live) == 0 {
		return
	}
	p.mu.RLock()
	bs, ms := p.bindings, p.marks
	p.mu.RUnlock()
	if bs != nil {
		_, _ = bs.KeepOnly(live)
	}
	if ms != nil {
		_, _ = ms.KeepOnly(live)
	}
}

func (p *Plugin) hookStoreTruncation() {
	if p.app == nil || p.app.RT.Data.Store == nil {
		return
	}
	p.mu.Lock()
	if p.cancelTruncation != nil {
		p.mu.Unlock()
		return
	}
	store := p.app.RT.Data.Store
	cancel := store.OnTruncated(func(sessionID string, removedToolCallIDs []string) {
		sum, err := store.Get(context.Background(), sessionID)
		if err != nil {
			return
		}
		p.mu.RLock()
		ms, ch := p.marks, p.changes
		p.mu.RUnlock()
		if sum.IsChild() && sum.Owner == sidechatdomain.OwnerID {
			if ch != nil {
				ch.OnSideTruncated(sum.ParentSessionID, sum.ID)
			}
			p.cancelTasksForSideTruncatedCalls(sum.ParentSessionID, sum.ID, removedToolCallIDs)
			return
		}
		if ms != nil {
			if recs, rErr := store.Records(context.Background(), sessionID); rErr == nil {
				_ = ms.OnParentTruncated(sessionID, recs)
			}
		}
		p.cancelInFlightTasksOnParentTruncated(sessionID)
	})
	unregister := p.app.RT.OnClose(cancel)
	p.cancelTruncation = func() {
		unregister()
		cancel()
	}
	p.mu.Unlock()
}

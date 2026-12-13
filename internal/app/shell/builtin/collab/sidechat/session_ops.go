// session_ops.go 管理侧边聊天真子会话的创建、消息检查、永久删除（DeleteTree）、跳转打开与消息投递。
package sidechat

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
)

func (p *Plugin) mountUISignal() *ui.Signal[uint64] {
	if p == nil {
		return ui.NewSignal[uint64](0)
	}
	return p.uiMounts.Mount()
}

func (p *Plugin) notifyUIMounts() {
	if p == nil {
		return
	}
	_ = p.uiMounts.Notify()
}

// notifyDomains 仅在 UI 主线程调用：唤醒已挂载的插件局部信号与宿主对应渲染域信号。
// 若当前不在活跃窗口上下文中但已有挂载窗口，则经 Context.Post 切回窗口上下文通知，
// 避免在窗口外同步 flush 触发外部订阅者内的 ui.Current() panic。
func (p *Plugin) notifyDomains(domains ...kit.UIDomain) {
	if p == nil {
		return
	}
	curCtx := currentUIContext()
	postCtx := p.uiMounts.Notify()
	if p.app == nil || len(domains) == 0 {
		return
	}
	if curCtx != nil || postCtx == nil {
		p.app.Signals.Notify(domains...)
		return
	}
	copied := append([]kit.UIDomain(nil), domains...)
	postCtx.Post(func() {
		if p.app != nil {
			p.app.Signals.Notify(copied...)
		}
	})
}

// requestRepaint 可从任意后台协程安全调用：经 Context.Post 唤醒已挂载视图并请求宿主重绘。
func (p *Plugin) requestRepaint() {
	if p == nil {
		return
	}
	p.notifyUIMounts()
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host != nil {
		host.RequestRepaint()
	}
}

func (p *Plugin) handleChildTaskChange(_ delivery.ChildTask) {
	if !p.enabled.Load() {
		return
	}
	p.requestRepaint()
}

// lookupSessionUI 仅在 UI 主线程调用：优先读取内存最新标题（a.Sessions），未命中再查 SQLite Store。
func (p *Plugin) lookupSessionUI(sessionID string) (session.Summary, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || p.app == nil {
		return session.Summary{}, false
	}
	if s, ok := p.app.FindSession(sid); ok {
		return s, true
	}
	if p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil {
		if s, err := p.app.RT.Data.Store.Get(context.Background(), sid); err == nil {
			return s, true
		}
	}
	return session.Summary{}, false
}

func (p *Plugin) resolveTopParentID(rawID string) string {
	sid := strings.TrimSpace(rawID)
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}
	if sid == "" {
		return ""
	}
	if sum, ok := p.lookupSessionUI(sid); ok && sum.IsChild() {
		return strings.TrimSpace(sum.ParentSessionID)
	}
	return sid
}

// createSideChatSession 为指定顶层主会话立即创建真子会话（Owner == "plume.side-chat"），同步入库与内存视图。
func (p *Plugin) createSideChatSession(parentID string) (session.Summary, error) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return session.Summary{}, errors.New("sidechat: parent session required")
	}
	parent, _ := p.lookupSessionUI(pid)
	modelID, harnessID, err := p.resolveModelForNewSideChat(parent)
	if err != nil {
		return session.Summary{}, err
	}

	var created session.Summary
	if p.app != nil && p.app.RT.Data.Store != nil {
		sum, err := p.app.RT.Data.Store.CreateWithOptions(context.Background(), session.CreateOptions{
			ProjectID:      parent.ProjectID,
			CWD:            parent.CWD,
			ParentID:       pid,
			Owner:          sidechatdomain.OwnerID,
			Model:          modelID,
			HarnessID:      harnessID,
			ThinkingEffort: parent.ThinkingEffort,
		})
		if err != nil {
			return session.Summary{}, err
		}
		created = sum
	} else {
		now := time.Now().UnixMilli()
		created = session.Summary{
			ID:              newUIID("side"),
			ProjectID:       parent.ProjectID,
			CWD:             parent.CWD,
			ParentSessionID: pid,
			Owner:           sidechatdomain.OwnerID,
			Model:           modelID,
			HarnessID:       harnessID,
			ThinkingEffort:  parent.ThinkingEffort,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
	}

	if p.app != nil {
		p.app.Sessions = append(p.app.Sessions, created)
		p.ensureSessionView(created.ID)
	}
	return created, nil
}

func (p *Plugin) sideSessionHasMessages(sideID string) bool {
	sid := strings.TrimSpace(sideID)
	if sid == "" || p.app == nil {
		return false
	}
	if v := p.app.Views[sid]; v != nil && len(v.Messages) > 0 {
		return true
	}
	if sum, ok := p.lookupSessionUI(sid); ok && sum.MessageCount > 0 {
		return true
	}
	if p.app.RT.Data.Store != nil {
		if msgs, err := p.app.RT.Data.Store.Messages(context.Background(), sid); err == nil && len(msgs) > 0 {
			return true
		}
	}
	return false
}

func (p *Plugin) deleteSideChatSession(sideID string) {
	sid := strings.TrimSpace(sideID)
	if sid == "" {
		return
	}
	a := p.app
	if a != nil {
		if p.shellHost.StopSession != nil {
			p.shellHost.StopSession(sid)
		} else if v := a.Views[sid]; v != nil && v.Cancel != nil {
			v.Cancel()
			v.Cancel = nil
		}
		a.DismissApprovalsForSession(sid)
		a.RT.OnSessionDeleted(sid)
		if a.RT.Data.Store != nil {
			_, _ = a.RT.Data.Store.DeleteTree(context.Background(), sid)
		}
		delete(a.Views, sid)
		kept := a.Sessions[:0]
		for _, s := range a.Sessions {
			if s.ID != sid {
				kept = append(kept, s)
			}
		}
		a.Sessions = kept
	}
	delete(p.unreadSideIDs, sid)
	p.mu.RLock()
	ms, ch := p.marks, p.changes
	p.mu.RUnlock()
	if ms != nil {
		_ = ms.ForgetSession(sid)
	}
	if ch != nil {
		ch.ForgetSession(sid)
	}
}

func (p *Plugin) openSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host != nil {
		host.OpenSession(sid, stateplugins.OpenSessionOptions{
			Target:   stateplugins.OpenTargetDefault,
			Focus:    true,
			MarkRead: true,
		})
		return
	}
	if p.app != nil && p.shellHost.OpenSession != nil {
		p.shellHost.OpenSession(sid)
	}
}

func (p *Plugin) sendToSessionView(sessionID, text string, atts []state.PendingAttachment, quotes []state.DraftQuote) bool {
	a := p.app
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	if err := p.validateSessionModelForSend(sessionID); err != nil {
		p.notifyErrorToast(err.Error())
		return false
	}
	v := p.ensureSessionView(sessionID)
	if v == nil || v.Loading || v.Truncating || v.Compacting {
		return false
	}
	if p.shellHost.SendMessageToViewWithDelivery != nil {
		p.shellHost.SendMessageToViewWithDelivery(v, false, text, atts, quotes, commands.DeliveryDefault, false)
		return true
	}
	v.Queue = append(v.Queue, session.QueueItem{
		ID:          newUIID("q"),
		Text:        text,
		Preview:     text,
		DisplayText: text,
		CreatedAt:   time.Now().UnixMilli(),
	})
	v.QueueOpGen++
	return true
}

func (p *Plugin) cancelInFlightTasksOnParentTruncated(parentID string) {
	if p.app == nil || strings.TrimSpace(parentID) == "" {
		return
	}
	ctx := context.Background()
	removedIDs := map[string]bool{}
	if p.app.RT.Collab.ChildTasks() != nil {
		for _, tk := range p.app.RT.Collab.ChildTasks().ListForParent(parentID) {
			if tk.Status.IsTerminal() {
				continue
			}
			p.app.RT.Collab.ChildTasks().Cancel(tk.ID, "parent_truncated")
			removedIDs[tk.ID] = true
		}
	}
	if p.app.RT.Data.Store != nil {
		if items, err := p.app.RT.Data.Store.ListQueue(ctx, parentID); err == nil {
			for _, it := range items {
				if removedIDs[it.ID] || (it.Origin == "child" && it.FromPlugin == sidechatdomain.PluginID) {
					_ = p.app.RT.Data.Store.RemoveQueueItem(ctx, parentID, it.ID)
					removedIDs[it.ID] = true
				}
			}
		}
	}
	if len(removedIDs) > 0 {
		p.runOnUI(func() {
			v := p.app.Views[parentID]
			if v == nil || len(v.Queue) == 0 {
				return
			}
			kept := make([]session.QueueItem, 0, len(v.Queue))
			for _, it := range v.Queue {
				if removedIDs[it.ID] || (it.Origin == "child" && it.FromPlugin == sidechatdomain.PluginID) {
					continue
				}
				kept = append(kept, it)
			}
			v.Queue = kept
			v.QueueOpGen++
			p.notifyDomains(kit.DomainChat, kit.DomainPanel)
		})
	}
	p.requestRepaint()
}

func (p *Plugin) cancelTasksForSideTruncatedCalls(parentID, sideID string, removedCallIDs []string) {
	if len(removedCallIDs) == 0 {
		return
	}
	copied := append([]string(nil), removedCallIDs...)
	// store.OnTruncated 来自后台截断协程，统一派发回 UI 主线程清理 dispatchCards 与内存队列，零锁零竞态。
	p.runOnUI(func() {
		var taskIDs []string
		for _, callID := range copied {
			cardKey := "dispatch-" + sideID + "-" + callID
			if st, ok := p.dispatchCards[cardKey]; ok && st != nil {
				if st.DispatchedTask != "" {
					taskIDs = append(taskIDs, st.DispatchedTask)
				}
				delete(p.dispatchCards, cardKey)
			}
		}
		for _, tid := range taskIDs {
			p.cancelDispatchedTask(parentID, tid)
		}
		p.notifyDomains(kit.DomainChat, kit.DomainPanel)
	})
}

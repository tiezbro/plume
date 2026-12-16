// queue_ops.go 负责会话待发送队列的插话入队、普通入队、置顶、移除、重编、上下移动、提升与立刻发送。
package turnctl

import (
	"cmp"
	"context"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	turnengine "plume/internal/plugin/engine"
)

// EnqueueSteeredToView 将消息作为步骤边界插话项插入队首插话段并同步到 DeliveryBus 与 SQLite。
func (t *Controller) EnqueueSteeredToView(view *state.SessionView, text string, images []llm.Content, fileRefs ...llm.FileAttachment) {
	a := t.App
	item := sessionops.NewQueueItem(text, images, fileRefs...)
	item.Steered = true
	view.Queue = delivery.InsertSteeredInSlice(view.Queue, item)
	view.QueueOpGen++
	opGen := view.QueueOpGen
	if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().PushSteered(view.Id, item)
	}
	t.persistQueueItemWithGen(view, item, 0, opGen)
	t.NotifyQueueChanged()
	t.dispatchEngineSteerAsync(view, item)
}

// EnqueueToView 将消息追加到会话待发队列末尾并异步写盘。
func (t *Controller) EnqueueToView(view *state.SessionView, text string, images []llm.Content, fileRefs ...llm.FileAttachment) {
	t.enqueueToViewWithDelivery(view, text, images, true, nil, fileRefs...)
}

func (t *Controller) enqueueToViewWithDelivery(
	view *state.SessionView,
	text string,
	images []llm.Content,
	isHuman bool,
	deliveryMeta *session.RecordDeliveryMeta,
	fileRefs ...llm.FileAttachment,
) {
	item := sessionops.NewQueueItem(text, images, fileRefs...)
	if deliveryMeta != nil {
		cp := *deliveryMeta
		item.Delivery = &cp
	}
	if (!isHuman || deliveryMeta != nil) && item.Origin == "" {
		item.Origin = "background"
	}
	view.Queue = append(view.Queue, item)
	view.QueueOpGen++
	opGen := view.QueueOpGen
	t.persistQueueItemWithGen(view, item, 0, opGen)
	t.NotifyQueueChanged()
}

// PrependToQueue 在维护 [0, steeredCount) 全为 Steered 不变量的前提下将队列项放回最前可用位置。
func (t *Controller) PrependToQueue(view *state.SessionView, item session.QueueItem) {
	a := t.App
	if view == nil {
		return
	}
	if item.ID == "" {
		steered := item.Steered
		item = sessionops.NewQueueItem(item.Text, item.Attachments, item.FileRefs...)
		item.Steered = steered
	}
	if item.Steered {
		view.Queue = delivery.InsertSteeredInSlice(view.Queue, item)
		view.QueueOpGen++
		opGen := view.QueueOpGen
		if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
			a.RT.Agent.DeliveryBus().PushSteered(view.Id, item)
		}
		t.persistQueueItemWithGen(view, item, 0, opGen)
		t.NotifyQueueChanged()
		return
	}
	steeredCount := 0
	for steeredCount < len(view.Queue) && view.Queue[steeredCount].Steered {
		steeredCount++
	}
	next := make([]session.QueueItem, 0, len(view.Queue)+1)
	next = append(next, view.Queue[:steeredCount]...)
	next = append(next, item)
	next = append(next, view.Queue[steeredCount:]...)
	view.Queue = next
	view.QueueOpGen++
	opGen := view.QueueOpGen
	t.persistQueueItemWithGen(view, item, len(view.Queue)-1-steeredCount, opGen)
	t.NotifyQueueChanged()
}

// TakeQueueItem 从队列中弹出指定项并同步删除 DeliveryBus 与数据库记录。
func (t *Controller) TakeQueueItem(view *state.SessionView, itemID string) (session.QueueItem, bool) {
	a := t.App
	for i := range view.Queue {
		if view.Queue[i].ID == itemID {
			picked := view.Queue[i]
			view.Queue = append(view.Queue[:i], view.Queue[i+1:]...)
			view.QueueOpGen++
			opGen := view.QueueOpGen
			if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
				a.RT.Agent.DeliveryBus().RemoveSteered(view.Id, itemID)
			}
			t.removeQueueItemForViewDB(view, itemID, opGen)
			t.NotifyQueueChanged()
			return picked, true
		}
	}
	return session.QueueItem{}, false
}

// RemoveQueueItem 移除指定的待发送队列项。
func (t *Controller) RemoveQueueItem(view *state.SessionView, itemID string) {
	t.TakeQueueItem(view, itemID)
}

// EditQueueItem 将队列项弹出并回填至输入框重新编辑。
func (t *Controller) EditQueueItem(view *state.SessionView, itemID string) {
	a := t.App
	picked, ok := t.TakeQueueItem(view, itemID)
	if !ok {
		return
	}
	draft, restoredAtts := deskmedia.RestoreAttachmentsFromMessage(a, &state.ChatMessage{
		Mine: true, Text: picked.Text, DisplayText: picked.DisplayText, Images: picked.Attachments, FileRefs: picked.FileRefs,
	})
	sessionops.RestoreSessionDraft(a, view.Id, draft, restoredAtts, true)
}

// MoveQueueItem 在允许区间内上下移动队列项顺序并持久化。
func (t *Controller) MoveQueueItem(view *state.SessionView, itemID string, delta int) {
	a := t.App
	if delta == 0 || view == nil {
		return
	}
	idx, minIdx, movable := delivery.CanMoveItemInSlice(view.Queue, itemID)
	if !movable || idx < 0 {
		return
	}
	target := min(max(idx+delta, minIdx), len(view.Queue)-1)
	if target == idx {
		return
	}
	moved := view.Queue[idx]
	rest := append(append([]session.QueueItem(nil), view.Queue[:idx]...), view.Queue[idx+1:]...)
	view.Queue = append(append(append([]session.QueueItem(nil), rest[:target]...), moved), rest[target:]...)
	view.QueueOpGen++
	opGen := view.QueueOpGen
	if view.Id != "" && a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		rt, store, sid := a.RT, a.RT.Data.Store, view.Id
		// 主线程提交前采样待对账标记，避免后台 DBWriter 协程越界读取 *state.SessionView。
		resyncHint := view.QueueNeedsResync
		if !t.SubmitQueueDB(func() {
			if err := store.MoveQueueItem(context.Background(), sid, itemID, delta); err != nil {
				t.recoverQueueWriteFailure(rt, store, view, sid, "MoveQueueItem", opGen, true, err)
				return
			}
			t.finishQueueWriteSuccess(rt, store, view, sid, "MoveQueueItem", opGen, resyncHint)
		}) {
			log.Printf("turnctl: drop MoveQueueItem session=%s item=%s delta=%d: queue db writer closed", sid, itemID, delta)
		}
	}
	t.NotifyQueueChanged()
}

// PromoteQueueItemToSteer 将普通排队项提升为步骤边界插话；子会话或代管来源仅挪到插话段之后、普通项之前（steered=false）。
func (t *Controller) PromoteQueueItemToSteer(view *state.SessionView, itemID string) {
	a := t.App
	if view == nil || view.Cancel == nil || itemID == "" {
		return
	}
	allowSteer := true
	for i := range view.Queue {
		if view.Queue[i].ID == itemID {
			orig := strings.ToLower(strings.TrimSpace(view.Queue[i].Origin))
			if (orig != "" && orig != "user") || strings.TrimSpace(view.Queue[i].ChildID) != "" || strings.TrimSpace(view.Queue[i].FromPlugin) != "" {
				allowSteer = false
			}
			break
		}
	}
	next, promoted, ok := delivery.PromoteInSlice(view.Queue, itemID, allowSteer)
	if !ok {
		return
	}
	view.Queue = next
	view.QueueOpGen++
	opGen := view.QueueOpGen
	a.ResetTranscriptToLatestForSession(view)
	if allowSteer {
		if a.RT != nil && a.RT.Agent != nil && view.Id != "" {
			a.RT.Agent.DeliveryBus().PushSteered(view.Id, promoted)
		}
		sessionops.MarkHumanSteer(a.RT, view.Id)
	}
	if view.Id != "" && a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		rt, store, sid, steer := a.RT, a.RT.Data.Store, view.Id, allowSteer
		// 主线程提交前采样待对账标记，避免后台 DBWriter 协程越界读取 *state.SessionView。
		resyncHint := view.QueueNeedsResync
		if !t.SubmitQueueDB(func() {
			if err := store.PromoteQueueItem(context.Background(), sid, itemID, steer); err != nil {
				t.recoverQueueWriteFailure(rt, store, view, sid, "PromoteQueueItem", opGen, true, err)
				return
			}
			t.finishQueueWriteSuccess(rt, store, view, sid, "PromoteQueueItem", opGen, resyncHint)
		}) {
			log.Printf("turnctl: drop PromoteQueueItem session=%s item=%s: queue db writer closed", sid, itemID)
		}
	}
	t.NotifyQueueChanged()
	if allowSteer {
		t.dispatchEngineSteerAsync(view, promoted)
	}
}

// SendQueueItemNow 立刻发出指定队列项：空闲时先确认本轮已启动再出队删库，运行中且未处于文件撤销锁定时才打断旧轮转入 PendingSendNow。
func (t *Controller) SendQueueItemNow(view *state.SessionView, itemID string) {
	a := t.App
	if view == nil || view.Loading || view.Truncating || view.Compacting || view.PendingSendNow != nil {
		return
	}
	model, ok := a.ModelForSession(view.Id)
	if !ok || a.RT == nil || a.RT.Agent == nil {
		return
	}
	idx := -1
	for i := range view.Queue {
		if view.Queue[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	picked := view.Queue[idx]
	if view.Cancel != nil {
		// 因为文件撤销锁定期间收尾续发会被拒启，所以此时不打断在途回合，保留原队列顺序。
		if t.rejectIfUndoing() {
			return
		}
		view.Queue = append(view.Queue[:idx], view.Queue[idx+1:]...)
		// 推进 QueueOpGen，防止此前在途写败回调把挂入 PendingSendNow 的旧队列状态回滚覆盖。
		view.QueueOpGen++
		if a.RT.Agent != nil && view.Id != "" {
			a.RT.Agent.DeliveryBus().RemoveSteered(view.Id, picked.ID)
		}
		t.RemoveQueueItemDB(view.Id, picked.ID)
		sessionops.MarkHumanSteer(a.RT, view.Id)
		cp := picked
		view.PendingSendNow = &cp
		view.Cancel()
		t.NotifyQueueChanged()
		return
	}
	if picked.Delivery != nil || picked.Origin == "background" || picked.Origin == "child" {
		sessionops.MarkBackgroundWakeCause(a.RT, view.Id)
	} else {
		sessionops.MarkHumanTurnStart(a.RT, view.Id)
	}
	meta := turnLaunchMeta{origin: picked.Origin, fromPlugin: picked.FromPlugin}
	if !t.startTurnCore(view, picked.Text, picked.Attachments, false, model, picked.Delivery, meta, picked.FileRefs...) {
		return
	}
	// 因为本轮已通过启动守卫进入执行态，此时再弹出队列项并推进 QueueOpGen，防止旧写败快照复活已启动项。
	if idx < len(view.Queue) && view.Queue[idx].ID == picked.ID {
		view.Queue = append(view.Queue[:idx], view.Queue[idx+1:]...)
		view.QueueOpGen++
	} else if curIdx := slices.IndexFunc(view.Queue, func(it session.QueueItem) bool { return it.ID == picked.ID }); curIdx >= 0 {
		view.Queue = append(view.Queue[:curIdx], view.Queue[curIdx+1:]...)
		view.QueueOpGen++
	}
	if a.RT.Agent != nil && view.Id != "" {
		a.RT.Agent.DeliveryBus().RemoveSteered(view.Id, picked.ID)
	}
	t.RemoveQueueItemDB(view.Id, picked.ID)
	t.NotifyQueueChanged()
}

const engineSteerTimeout = 5 * time.Second

func (t *Controller) registerActiveEngine(run turnengine.ActiveRun) {
	if t != nil && run.SessionID != "" {
		t.activeEngines.Store(run.SessionID, run)
	}
}

func (t *Controller) unregisterActiveEngine(run turnengine.ActiveRun) {
	if t != nil && run.SessionID != "" {
		t.activeEngines.CompareAndDelete(run.SessionID, run)
	}
}

func (t *Controller) lookupActiveEngine(sessionID string) (turnengine.ActiveRun, bool) {
	if t == nil || sessionID == "" {
		return turnengine.ActiveRun{}, false
	}
	v, ok := t.activeEngines.Load(sessionID)
	if !ok {
		return turnengine.ActiveRun{}, false
	}
	run, ok := v.(turnengine.ActiveRun)
	return run, ok
}

func (t *Controller) dispatchEngineSteerAsync(view *state.SessionView, item session.QueueItem) {
	// 仅发起异步插话尝试；未命中外部引擎或失败时条目留待当前轮结束后继续派发。
	_ = t.trySteerActiveEngineTurn(view, item)
}

// trySteerActiveEngineTurn 尝试将纯文本用户插话实时推送到当前活跃外部引擎轮次；受理成功后自动从队列、总线与 SQLite 清理该项，拒绝或报错时保留排队由轮末续发。
func (t *Controller) trySteerActiveEngineTurn(view *state.SessionView, item session.QueueItem) bool {
	if t == nil || t.App == nil || t.EngineRunner == nil || view == nil || view.Id == "" {
		return false
	}
	run, ok := t.lookupActiveEngine(view.Id)
	if !ok {
		return false
	}
	orig := strings.ToLower(strings.TrimSpace(item.Origin))
	if (orig != "" && orig != "user") || strings.TrimSpace(item.ChildID) != "" || strings.TrimSpace(item.FromPlugin) != "" {
		return false
	}
	if len(item.Attachments) > 0 || len(item.FileRefs) > 0 {
		return false
	}
	steerText := strings.TrimSpace(item.Text)
	if steerText == "" || item.ID == "" {
		return false
	}
	rt := t.App.RT
	if rt == nil {
		return false
	}
	runner := t.EngineRunner
	copied := item
	permMode := string(agent.NormalizePermissionMode(sessionops.ResolveSessionBasePermission(t.App, view.Id)))
	readOnly := turnhost.IsSessionPlanMode(t.App, view.Id)
	parentCtx := cmp.Or(rt.LifeCtx, context.Background())
	rt.Spawn(func() {
		steerCtx, cancel := context.WithTimeout(parentCtx, engineSteerTimeout)
		defer cancel()
		accepted, _, err := runner.SteerEngineTurn(steerCtx, run.PluginID, pluginapi.EngineTurnSteerRequest{
			TurnID:         run.TurnID,
			SessionID:      run.SessionID,
			EngineID:       run.EngineID,
			Text:           steerText,
			PermissionMode: permMode,
			ReadOnly:       &readOnly,
		})
		if err != nil || !accepted {
			return
		}
		t.applyAcceptedEngineSteer(parentCtx, view, run, copied)
	})
	return true
}

func (t *Controller) applyAcceptedEngineSteer(parentCtx context.Context, view *state.SessionView, run turnengine.ActiveRun, item session.QueueItem) {
	rt := t.App.RT
	sessionops.MarkHumanSteer(rt, run.SessionID)
	if run.Acc != nil {
		res := run.Acc.AcceptSteer(parentCtx, rt.Data.Store, run.SessionID, item)
		if res.Handled {
			if rt.Agent != nil && run.SessionID != "" && item.ID != "" {
				rt.Agent.DeliveryBus().RemoveSteered(run.SessionID, item.ID)
			}
			if res.PersistErr == nil && res.UserSeq >= 0 {
				if run.SessionID != "" && item.ID != "" {
					t.RemoveQueueItemDB(run.SessionID, item.ID)
				}
				if res.PostFn != nil {
					res.PostFn()
				}
				rt.Dispatch(func() { t.NotifyQueueChanged() })
				return
			}
			// 因为外部引擎已受理但本地写消息失败，所以不得删除 queue 备份，改为标记待补存并保留精确插入锚点。
			if run.SessionID != "" && item.ID != "" {
				t.MarkQueueItemAcceptedDB(run.SessionID, item, res.AnchorAfterSeq)
			}
			if res.PostFn != nil {
				res.PostFn()
			}
			errMsg := steerPersistErrMessage(res.PersistErr)
			rt.Dispatch(func() {
				t.markSteeredBubblePersistError(view, item.ID, errMsg)
				t.App.PushToast(ui.Toast{Title: locales.AppSteerPersistFailedToast(errMsg), Type: "error"})
				t.NotifyQueueChanged()
			})
			return
		}
		if res.PersistErr != nil || res.UserSeq < 0 {
			if run.SessionID != "" && item.ID != "" {
				t.MarkQueueItemAcceptedDB(run.SessionID, item, res.AnchorAfterSeq)
			}
		}
		t.dispatchSteeredBubbleWithResult(view, item, res.UserSeq, res.PersistErr)
		return
	}
	anchorSeq := -1
	if rt.Data != nil && rt.Data.Store != nil && run.SessionID != "" {
		if latest, lErr := rt.Data.Store.LatestRecordSeq(context.WithoutCancel(parentCtx), run.SessionID); lErr == nil {
			anchorSeq = latest
		}
	}
	userSeq, persistErr := turnengine.PersistSteeredUserMessage(parentCtx, rt.Data.Store, run.SessionID, item)
	if persistErr != nil || userSeq < 0 {
		if run.SessionID != "" && item.ID != "" {
			t.MarkQueueItemAcceptedDB(run.SessionID, item, anchorSeq)
		}
	}
	t.dispatchSteeredBubbleWithResult(view, item, userSeq, persistErr)
}

func steerPersistErrMessage(err error) string {
	if err != nil {
		return err.Error()
	}
	return "persist failed"
}

func (t *Controller) markSteeredBubblePersistError(view *state.SessionView, itemID, errMsg string) {
	if view == nil || view.Disposed {
		return
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		m := view.Messages[i]
		if m != nil && m.Mine && m.Steered && m.Seq < 0 && (itemID == "" || m.ClientID == itemID) {
			m.PersistError = errMsg
			return
		}
	}
}

func (t *Controller) dispatchSteeredBubbleToView(view *state.SessionView, item session.QueueItem, seq int) {
	t.dispatchSteeredBubbleWithResult(view, item, seq, nil)
}

func (t *Controller) dispatchSteeredBubbleWithResult(view *state.SessionView, item session.QueueItem, seq int, persistErr error) {
	rt := t.App.RT
	persistFailed := persistErr != nil || seq < 0
	errMsg := ""
	if persistFailed {
		errMsg = steerPersistErrMessage(persistErr)
	}
	rt.Dispatch(func() {
		if view == nil {
			return
		}
		if item.ID != "" {
			// 因为外部引擎已受理该插话，所以禁止走 TakeQueueItem（hasOpGen=true），防止删库失败复活重发。
			sessionops.RemoveQueueItemMemory(view, item.ID)
			if rt.Agent != nil && view.Id != "" {
				if bus := rt.Agent.DeliveryBus(); bus != nil {
					bus.RemoveSteered(view.Id, item.ID)
				}
			}
			// 仅当本地记录确认保存成功后才删除 SQLite queue 项；写败时保留已标记的待补存恢复依据。
			if !persistFailed {
				t.RemoveQueueItemDB(view.Id, item.ID)
			}
			t.NotifyQueueChanged()
		}
		if persistFailed {
			t.App.PushToast(ui.Toast{Title: locales.AppSteerPersistFailedToast(errMsg), Type: "error"})
		}
		if view.Disposed {
			return
		}
		now := time.Now()
		user := t.NewMessage(true, item.Text, now)
		user.ClientID = item.ID
		user.DisplayText = item.DisplayText
		user.Seq = seq
		user.Steered = true
		user.Done = true
		user.SentAt = now
		if persistFailed {
			user.PersistError = errMsg
		}
		n := len(view.Messages)
		if n > 0 && isEmptyStreamingAssistant(view.Messages[n-1]) {
			tail := view.Messages[n-1]
			view.Messages = append(view.Messages[:n-1], user, tail)
		} else {
			view.Messages = append(view.Messages, user)
		}
		t.App.ResetTranscriptToLatestForSession(view)
	})
}

func isEmptyStreamingAssistant(m *state.ChatMessage) bool {
	return m != nil && !m.Mine && !m.Done && m.Text == "" && m.Thinking == "" && len(m.ToolCalls) == 0
}

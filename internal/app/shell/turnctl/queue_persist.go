// queue_persist.go 封装基于 Runtime.DBWriter 的 FIFO 队列写盘闭环，以及外部引擎运行期协作回报的实时插话投递与持久化。
package turnctl

import (
	"cmp"
	"context"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	turnengine "plume/internal/app/shell/turnctl/engine"
	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// SubmitQueueDB 按 FIFO 顺序串行执行队列写库任务，统一经 Runtime.DBWriter 杜绝乱序复活；
// DBWriter 已关闭拒写时，优先经 UI 调度器弹错提示，无调度器时写日志并返回 false；
// 极简无头测试未初始化 DBWriter 时同步内联执行以保持严格顺序并返回 true。
func (t *Controller) SubmitQueueDB(fn func()) bool {
	if fn == nil {
		return false
	}
	if t != nil && t.App != nil && t.App.RT != nil && t.App.RT.Data != nil && t.App.RT.Data.DBWriter != nil {
		if ok := t.App.RT.Data.DBWriter.Submit(fn); !ok {
			// 调用方可能运行在后台协程（如外部引擎插话回执），严禁直接调用 PushToast，须先经 DispatchFn 回流主线程。
			if dispatch := t.App.RT.DispatchFn(); dispatch != nil {
				a := t.App
				dispatch(func() {
					a.PushToast(ui.Toast{Title: locales.AppQueueWriteFailedToast("queue writer closed"), Type: "error"})
				})
			} else {
				log.Printf("turnctl: queue db writer closed, drop write task")
			}
			return false
		}
		return true
	}
	fn()
	return true
}

// RemoveQueueItemDB 从 SQLite 队列表中异步移除已出队或已消费项；写库报错时记日志并在主线程弹错提示，
// 故意不回写权威快照（hasOpGen=false），避免删库失败把已启动或已消费的队列项复活回内存队列。
func (t *Controller) RemoveQueueItemDB(sid, itemID string) {
	t.submitRemoveQueueItemDB(nil, sid, itemID, 0, false)
}

func (t *Controller) removeQueueItemForViewDB(view *state.SessionView, itemID string, opGen uint64) {
	if view == nil || view.Id == "" {
		return
	}
	t.submitRemoveQueueItemDB(view, view.Id, itemID, opGen, true)
}

func (t *Controller) submitRemoveQueueItemDB(view *state.SessionView, sid, itemID string, opGen uint64, hasOpGen bool) {
	a := t.App
	if sid == "" || a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt, store := a.RT, a.RT.Data.Store
	if !t.SubmitQueueDB(func() {
		if err := store.RemoveQueueItem(context.Background(), sid, itemID); err != nil {
			t.recoverQueueWriteFailure(rt, store, view, sid, "RemoveQueueItem", opGen, hasOpGen, err)
		}
	}) {
		log.Printf("turnctl: drop RemoveQueueItemDB session=%s item=%s: queue db writer closed", sid, itemID)
	}
}

// PersistQueueItem 将队列项写入 SQLite 并在回流主线程时仅回填元数据，不整结构体覆盖；写败时按 QueueOpGen 回读权威快照自愈。
func (t *Controller) PersistQueueItem(view *state.SessionView, item session.QueueItem, prependSteps int) {
	if view == nil {
		return
	}
	t.persistQueueItemWithGen(view, item, prependSteps, view.QueueOpGen)
}

func (t *Controller) persistQueueItemWithGen(view *state.SessionView, item session.QueueItem, prependSteps int, opGen uint64) {
	a := t.App
	if view == nil || view.Id == "" || a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt, store, sid := a.RT, a.RT.Data.Store, view.Id
	if !t.SubmitQueueDB(func() {
		var (
			saved  session.QueueItem
			err    error
			opName = "Enqueue"
		)
		if item.Steered {
			opName = "PushSteered"
			saved, err = store.PushSteered(context.Background(), sid, item)
		} else {
			saved, err = store.Enqueue(context.Background(), sid, item)
			if err == nil && prependSteps > 0 {
				opName = "MoveQueueItem"
				err = store.MoveQueueItem(context.Background(), sid, saved.ID, -prependSteps)
			}
		}
		if err != nil {
			t.recoverQueueWriteFailure(rt, store, view, sid, opName, opGen, true, err)
			return
		}
		rt.Dispatch(func() {
			if view == nil || view.Disposed {
				return
			}
			if sid != "" && a.Views[sid] != nil && a.Views[sid] != view {
				return
			}
			for i := range view.Queue {
				if view.Queue[i].ID == item.ID {
					if saved.ID != "" {
						view.Queue[i].ID = saved.ID
					}
					if saved.CreatedAt != 0 {
						view.Queue[i].CreatedAt = saved.CreatedAt
					}
					break
				}
			}
		})
	}) {
		log.Printf("turnctl: drop PersistQueueItem session=%s item=%s: queue db writer closed", sid, item.ID)
	}
}

// recoverQueueWriteFailure 在同一 SubmitQueueDB 串行写任务内按需回读 SQLite 权威队列快照，
// 随后经 rt.Dispatch 回到主线程弹错并记录日志；仅当视图存活、仍为当前活跃视图且 QueueOpGen 未推进时回写权威快照。
func (t *Controller) recoverQueueWriteFailure(
	rt *state.Runtime,
	store *session.Store,
	view *state.SessionView,
	sid, opName string,
	opGen uint64,
	hasOpGen bool,
	writeErr error,
) {
	if writeErr == nil {
		return
	}
	log.Printf("turnctl: queue %s failed session=%s: %v", opName, sid, writeErr)
	a := t.App
	if rt == nil || store == nil || a == nil {
		return
	}
	var (
		authoritative []session.QueueItem
		loadErr       error
	)
	if hasOpGen && view != nil {
		authoritative, loadErr = store.ListQueue(context.Background(), sid)
		if loadErr != nil {
			log.Printf("turnctl: reload authoritative queue failed session=%s after %s error: %v", sid, opName, loadErr)
		}
	}
	errMsg := writeErr.Error()
	// 因为后台 DBWriter 协程严禁直接读写 *state.SessionView，且用户在写库期间可能已在主线程继续操作推进 QueueOpGen，
	// 所以必须在主线程回调内判空并核对 QueueOpGen == opGen 后才回写权威快照，避免旧回读覆盖新乐观状态。
	rt.Dispatch(func() {
		a.PushToast(ui.Toast{Title: locales.AppQueueWriteFailedToast(errMsg), Type: "error"})
		if !hasOpGen || loadErr != nil || view == nil || view.Disposed || view.QueueOpGen != opGen {
			return
		}
		// 因为旧视图被替换成孤儿后可能尚未标记 Disposed，所以必须核对 a.Views[sid]，
		// 禁止旧回调回写或调用 DeliveryBus.ClearSteered/PushSteered 污染新活跃视图。
		if sid != "" && a.Views[sid] != nil && a.Views[sid] != view {
			return
		}
		view.Queue = authoritative
		view.QueueOpGen++
		if a.RT != nil && a.RT.Agent != nil && sid != "" {
			bus := a.RT.Agent.DeliveryBus()
			bus.ClearSteered(sid)
			for _, it := range authoritative {
				if it.Steered {
					bus.PushSteered(sid, it)
				}
			}
		}
		t.NotifyQueueChanged()
	})
}

// TrySteerActiveEngineCollab 尝试将 CollabHub 就绪的协作回报实时注入正在运行的外部执行引擎回合；
// 外部引擎拒绝或报错时将批次退回 ready 队列，若此时回合恰已结束则立刻触发空闲唤醒，避免子智能体回报死锁或丢失。
func (t *Controller) TrySteerActiveEngineCollab(view *state.SessionView, hub *delivery.CollabHub) bool {
	if t == nil || t.App == nil || t.App.RT == nil || t.EngineRunner == nil || view == nil || view.Id == "" || view.Disposed || hub == nil {
		return false
	}
	run, ok := t.lookupActiveEngine(view.Id)
	if !ok {
		return false
	}
	batch, ok := hub.ConsumeBoundary(view.Id, false, nil, true)
	if !ok || batch.Empty() || strings.TrimSpace(batch.Text) == "" {
		return false
	}
	var meta *session.RecordDeliveryMeta
	if ds, hasMeta := batch.DeliverySummary(); hasMeta {
		meta = &session.RecordDeliveryMeta{Kind: ds.Kind, SourceSession: ds.SourceSession, Status: ds.Status, Summary: ds.Summary, Details: ds.Details}
	}
	rt, runner, sid := t.App.RT, t.EngineRunner, view.Id
	parentCtx := cmp.Or(rt.LifeCtx, context.Background())
	ro := run.ReadOnly
	rt.Spawn(func() {
		steerCtx, cancel := context.WithTimeout(parentCtx, engineSteerTimeout)
		defer cancel()
		accepted, _, err := runner.SteerEngineTurn(steerCtx, run.PluginID, pluginapi.EngineTurnSteerRequest{
			TurnID:         run.TurnID,
			SessionID:      run.SessionID,
			EngineID:       run.EngineID,
			Text:           batch.Text,
			PermissionMode: run.PermissionMode,
			ReadOnly:       &ro,
		})
		if err != nil || !accepted {
			hub.RestoreReady(sid, batch)
			rt.Dispatch(func() {
				if !view.Disposed && view.Cancel == nil && t.WakeCollabSession != nil && hub.ReadyCount(sid) > 0 {
					t.WakeCollabSession(sid)
				}
			})
			return
		}
		t.applyAcceptedEngineCollabDelivery(parentCtx, view, run, batch.Text, meta)
	})
	return true
}

// TrySteerActiveEngineBackgroundNotices 尝试将 DeliveryBus 系统后台通知槽中的待消费通知实时注入正在运行的外部引擎回合；
// 外部引擎拒绝或报错时将通知安全退回 DeliveryBus（绝不污染人类排队队列），若此时主回合恰已结束则立刻触发空闲续发。
func (t *Controller) TrySteerActiveEngineBackgroundNotices(view *state.SessionView) bool {
	if t == nil || t.App == nil || t.App.RT == nil || t.App.RT.Agent == nil || t.EngineRunner == nil || view == nil || view.Id == "" || view.Disposed {
		return false
	}
	run, ok := t.lookupActiveEngine(view.Id)
	if !ok {
		return false
	}
	bus := t.App.RT.Agent.DeliveryBus()
	notices := bus.DrainBackgroundNotices(view.Id)
	if len(notices) == 0 {
		return false
	}
	body, meta := delivery.FormatSystemNoticesBatch(notices)
	if strings.TrimSpace(body) == "" {
		return false
	}
	rt, runner, sid := t.App.RT, t.EngineRunner, view.Id
	parentCtx := cmp.Or(rt.LifeCtx, context.Background())
	ro := run.ReadOnly
	rt.Spawn(func() {
		steerCtx, cancel := context.WithTimeout(parentCtx, engineSteerTimeout)
		defer cancel()
		accepted, _, err := runner.SteerEngineTurn(steerCtx, run.PluginID, pluginapi.EngineTurnSteerRequest{
			TurnID:         run.TurnID,
			SessionID:      run.SessionID,
			EngineID:       run.EngineID,
			Text:           body,
			PermissionMode: run.PermissionMode,
			ReadOnly:       &ro,
		})
		if err != nil || !accepted {
			bus.RestoreBackgroundNotices(sid, notices)
			rt.Dispatch(func() {
				if !view.Disposed && view.Cancel == nil && bus.PendingBackgroundNoticeCount(sid) > 0 {
					t.OnBackgroundNoticesReady(sid)
				}
			})
			return
		}
		t.applyAcceptedEngineCollabDelivery(parentCtx, view, run, body, meta)
	})
	return true
}

func (t *Controller) applyAcceptedEngineCollabDelivery(
	parentCtx context.Context,
	view *state.SessionView,
	run turnengine.ActiveRun,
	text string,
	meta *session.RecordDeliveryMeta,
) {
	rt := t.App.RT
	if run.Acc != nil {
		if handled, seq, postFn := run.Acc.AcceptMidTurnDelivery(parentCtx, rt.Data.Store, run.SessionID, text, meta); handled {
			if postFn != nil {
				postFn()
			}
			return
		} else {
			t.dispatchDeliveryBubbleToView(view, text, meta, seq)
			return
		}
	}
	seq := turnengine.PersistMidTurnDeliveryMessage(parentCtx, rt.Data.Store, run.SessionID, text, meta)
	t.dispatchDeliveryBubbleToView(view, text, meta, seq)
}

func (t *Controller) dispatchDeliveryBubbleToView(view *state.SessionView, text string, meta *session.RecordDeliveryMeta, seq int) {
	if meta == nil {
		return
	}
	metaCopy := *meta
	t.App.RT.Dispatch(func() {
		if view == nil || view.Disposed {
			return
		}
		now := time.Now()
		msg := t.NewMessage(true, text, now)
		msg.Seq = seq
		msg.Delivery = &metaCopy
		msg.Done = true
		n := len(view.Messages)
		if n > 0 && isEmptyStreamingAssistant(view.Messages[n-1]) {
			tail := view.Messages[n-1]
			view.Messages = append(view.Messages[:n-1], msg, tail)
		} else {
			view.Messages = append(view.Messages, msg)
		}
		t.App.ResetTranscriptToLatestForSession(view)
	})
}

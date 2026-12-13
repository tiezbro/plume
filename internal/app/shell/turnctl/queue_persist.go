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

// RemoveQueueItemDB 从 SQLite 队列表中异步移除指定项。
func (t *Controller) RemoveQueueItemDB(sid, itemID string) {
	a := t.App
	if sid == "" || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt, store := a.RT, a.RT.Data.Store
	if !t.SubmitQueueDB(func() {
		if err := store.RemoveQueueItem(context.Background(), sid, itemID); err != nil {
			rt.Dispatch(func() { a.PushToast(ui.Toast{Title: locales.AppQueueWriteFailedToast(err.Error()), Type: "error"}) })
		}
	}) {
		log.Printf("turnctl: drop RemoveQueueItemDB session=%s item=%s: queue db writer closed", sid, itemID)
	}
}

// PersistQueueItem 将队列项写入 SQLite 并在回流主线程时仅回填元数据，不整结构体覆盖。
func (t *Controller) PersistQueueItem(view *state.SessionView, item session.QueueItem, prependSteps int) {
	a := t.App
	if view.Id == "" || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return
	}
	rt, store, sid := a.RT, a.RT.Data.Store, view.Id
	if !t.SubmitQueueDB(func() {
		var (
			saved session.QueueItem
			err   error
		)
		if item.Steered {
			saved, err = store.PushSteered(context.Background(), sid, item)
		} else {
			saved, err = store.Enqueue(context.Background(), sid, item)
			if err == nil && prependSteps > 0 {
				err = store.MoveQueueItem(context.Background(), sid, saved.ID, -prependSteps)
			}
		}
		rt.Dispatch(func() {
			if err != nil {
				a.PushToast(ui.Toast{Title: locales.AppQueueWriteFailedToast(err.Error()), Type: "error"})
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

// actions.go 封装定时任务原生页的异步业务 RPC 调用、失焦/回车提交校验、忙碌防连点保护、
// 开关失败回滚、删除确认执行与受手势保护的会话打开入口。
package scheduled

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type simpleError string

func (e simpleError) Error() string { return string(e) }

func rpcUnavailableError(msg string) error { return simpleError(msg) }

func (st *pageState) callRPC(method string, payload any, done func(json.RawMessage, error)) {
	if st.disposed {
		return
	}
	if st.view.Call == nil {
		if done != nil {
			done(nil, rpcUnavailableError(st.currentCopy().ErrBridgeMissing))
		}
		return
	}
	var raw json.RawMessage
	if payload == nil {
		raw = json.RawMessage(`{}`)
	} else {
		enc, err := json.Marshal(payload)
		if err != nil {
			if done != nil {
				done(nil, err)
			}
			return
		}
		raw = enc
	}
	st.view.Call(method, raw, func(res json.RawMessage, err error) {
		if st.disposed {
			return
		}
		if done != nil {
			done(res, err)
		}
	})
}

func (st *pageState) loadTasks(clearError bool) {
	if st.disposed {
		return
	}
	if st.loadingSig.Peek() {
		// 已有拉取在途时登记补查，确保高频 scheduled.changed 不会漏掉最后一次状态。
		st.reloadQueued = true
		return
	}
	st.loadingSig.Set(true)
	if clearError {
		st.errorBannerSig.Set("")
	}
	st.loadGen++
	gen := st.loadGen
	baseSeq := st.snapshotSeq

	st.callRPC(rpcList, map[string]any{}, func(res json.RawMessage, err error) {
		st.loadingSig.Set(false)
		if err != nil {
			st.errorBannerSig.Set(err.Error())
		} else if gen == st.loadGen && st.snapshotSeq == baseSeq {
			st.snapshotSeq++
			st.applySnapshot(res, true, "")
		}
		if st.reloadQueued && !st.disposed {
			st.reloadQueued = false
			st.loadTasks(false)
		}
	})
}

func (st *pageState) createTask() {
	if st.disposed || st.creatingSig.Peek() {
		return
	}
	cp := st.currentCopy()
	st.creatingSig.Set(true)
	st.errorBannerSig.Set("")

	payload := map[string]any{
		"task": pluginapi.ScheduledTask{
			Name:            cp.NewTaskName,
			Prompt:          cp.SamplePrompt,
			Enabled:         false,
			Kind:            pluginapi.ScheduledTaskKindDaily,
			DailyTime:       defaultDailyTime,
			IntervalMinutes: defaultIntervalMinutes,
		},
	}
	st.callRPC(rpcSave, payload, func(res json.RawMessage, err error) {
		st.creatingSig.Set(false)
		if err != nil {
			st.errorBannerSig.Set(err.Error())
			return
		}
		var out snapshotPayload
		if json.Unmarshal(res, &out) == nil && out.Task != nil && strings.TrimSpace(out.Task.ID) != "" {
			st.focusTaskID = strings.TrimSpace(out.Task.ID)
		}
		st.snapshotSeq++
		st.applySnapshot(res, false, "")
	})
}

func (st *pageState) commitCardDraft(taskID string, d *taskCardDraft, after func(pluginapi.ScheduledTask, bool)) {
	if st.disposed || d == nil {
		if after != nil {
			after(pluginapi.ScheduledTask{}, false)
		}
		return
	}
	cur, ok := st.taskByID(taskID)
	if !ok {
		if after != nil {
			after(pluginapi.ScheduledTask{}, false)
		}
		return
	}
	cp := st.currentCopy()
	rawName := d.nameSig.Peek()
	rawPrompt := d.promptSig.Peek()

	trimmedName := strings.TrimSpace(rawName)
	if utf8.RuneCountInString(trimmedName) > maxTaskNameRunes {
		trimmedName = string([]rune(trimmedName)[:maxTaskNameRunes])
	}
	trimmedPrompt := strings.TrimSpace(rawPrompt)

	kind := cur.Kind
	if kind == "" {
		kind = pluginapi.ScheduledTaskKindDaily
	}
	intervalMins := clampIntervalMinutes(cur.IntervalMinutes)
	dailyTime := cur.DailyTime
	if strings.TrimSpace(dailyTime) == "" {
		dailyTime = defaultDailyTime
	}

	if errMsg := validateTaskFields(trimmedName, trimmedPrompt, kind, dailyTime, intervalMins, cp); errMsg != "" {
		d.errSig.Set(errMsg)
		if after != nil {
			after(cur, false)
		}
		return
	}
	d.errSig.Set("")

	if trimmedName == strings.TrimSpace(cur.Name) && trimmedPrompt == strings.TrimSpace(cur.Prompt) {
		d.nameDirty = false
		d.promptDirty = false
		if after != nil {
			after(cur, true)
		}
		return
	}

	next := cur
	next.Name = trimmedName
	next.Prompt = trimmedPrompt
	next.Kind = kind
	next.DailyTime = dailyTime
	next.IntervalMinutes = intervalMins

	st.saveTaskUpdate(taskID, d, next, func(saved pluginapi.ScheduledTask, ok bool) {
		if ok {
			if d.nameSig.Peek() == rawName {
				d.nameDirty = false
				if d.nameSig.Peek() != saved.Name {
					d.nameSig.Set(saved.Name)
				}
			}
			if d.promptSig.Peek() == rawPrompt {
				d.promptDirty = false
				if d.promptSig.Peek() != saved.Prompt {
					d.promptSig.Set(saved.Prompt)
				}
			}
		}
		if after != nil {
			after(saved, ok)
		}
	})
}

func (st *pageState) updateCardSchedule(taskID string, d *taskCardDraft, kind, dailyTime string, intervalMins int) {
	if st.disposed || d == nil {
		return
	}
	cur, ok := st.taskByID(taskID)
	if !ok {
		return
	}
	cp := st.currentCopy()
	// 仅基于已落盘的任务名称与提示词校验并提交调度三字段，避免夹带未提交脏草稿或被编辑中的空名阻断。
	if errMsg := validateTaskFields(strings.TrimSpace(cur.Name), strings.TrimSpace(cur.Prompt), kind, dailyTime, intervalMins, cp); errMsg != "" {
		rollbackScheduleDraft(d, cur)
		d.errSig.Set(errMsg)
		return
	}
	d.errSig.Set("")

	next := cur
	next.Kind = kind
	next.DailyTime = dailyTime
	next.IntervalMinutes = intervalMins
	st.saveTaskUpdate(taskID, d, next, func(_ pluginapi.ScheduledTask, ok bool) {
		if ok || st.disposed {
			return
		}
		latest, found := st.taskByID(taskID)
		if !found {
			latest = cur
		}
		rollbackScheduleDraft(d, latest)
		st.loadTasks(false)
	})
}

func (st *pageState) saveTaskUpdate(taskID string, d *taskCardDraft, next pluginapi.ScheduledTask, done func(pluginapi.ScheduledTask, bool)) {
	st.beginTaskBusy(taskID)
	st.callRPC(rpcSave, map[string]any{"task": next}, func(res json.RawMessage, err error) {
		st.endTaskBusy(taskID)
		if err != nil {
			if d != nil {
				d.errSig.Set(err.Error())
			} else {
				st.errorBannerSig.Set(err.Error())
			}
			if done != nil {
				done(next, false)
			}
			return
		}
		if d != nil {
			d.errSig.Set("")
		}
		saved := next
		var out snapshotPayload
		if json.Unmarshal(res, &out) == nil && out.Task != nil && out.Task.ID != "" {
			saved = *out.Task
		}
		st.snapshotSeq++
		st.applySnapshot(res, false, "")
		if done != nil {
			done(saved, true)
		}
	})
}

func (st *pageState) toggleTaskEnabled(taskID string, d *taskCardDraft, enabled bool) {
	if st.disposed {
		return
	}
	if st.isTaskBusy(taskID) {
		if d != nil {
			d.enabledSig.Set(!enabled)
		}
		return
	}
	st.errorBannerSig.Set("")
	st.beginTaskBusy(taskID)
	payload := map[string]any{
		"task":          map[string]string{"id": taskID},
		"toggleEnabled": enabled,
	}
	st.callRPC(rpcSave, payload, func(res json.RawMessage, err error) {
		st.endTaskBusy(taskID)
		if err != nil {
			st.errorBannerSig.Set(err.Error())
			if d != nil {
				d.enabledSig.Set(!enabled)
			}
			st.loadTasks(false)
			return
		}
		st.snapshotSeq++
		st.applySnapshot(res, false, "")
	})
}

func (st *pageState) runTaskNow(taskID string, d *taskCardDraft) {
	if st.disposed || st.isTaskBusy(taskID) {
		return
	}
	if d != nil && d.startingSig.Peek() {
		return
	}
	st.commitCardDraft(taskID, d, func(_ pluginapi.ScheduledTask, ok bool) {
		if !ok || st.disposed {
			return
		}
		if d != nil {
			d.startingUntil = st.ctxNow().Add(runCooldownDur)
			d.startingSig.Set(true)
			st.scheduleCardStartOff(d, runCooldownDur)
		}
		st.errorBannerSig.Set("")
		st.beginTaskBusy(taskID)
		st.callRPC(rpcRunNow, map[string]string{"taskId": taskID}, func(res json.RawMessage, err error) {
			st.endTaskBusy(taskID)
			if err != nil {
				st.errorBannerSig.Set(err.Error())
				return
			}
			var out snapshotPayload
			// 仅提取可选 sessionId 做乐观状态展示，解码失败由下方 applySnapshot 统一报错处理。
			_ = json.Unmarshal(res, &out)
			st.snapshotSeq++
			st.applySnapshot(res, false, strings.TrimSpace(out.SessionID))
		})
	})
}

func (st *pageState) markAllSeen(clearError bool) {
	if st.disposed {
		return
	}
	if clearError {
		st.errorBannerSig.Set("")
	}
	st.callRPC(rpcMarkAllSeen, map[string]any{}, func(res json.RawMessage, err error) {
		if err != nil {
			st.errorBannerSig.Set(err.Error())
			return
		}
		st.snapshotSeq++
		st.applySnapshot(res, false, "")
	})
}

func (st *pageState) openTaskSession(taskID, sessionID string) {
	if st.disposed {
		return
	}
	cp := st.currentCopy()
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		st.errorBannerSig.Set(cp.ErrSessionMissing)
		return
	}
	// 会话明确不存在时直接报错提示，严禁回退跳转到当前会话。
	if info, known := st.sessionStatus[sid]; known && !info.Exists {
		st.errorBannerSig.Set(cp.ErrSessionMissing)
		return
	}
	if st.view.Gesture == nil {
		st.errorBannerSig.Set(cp.ErrGestureMissing)
		return
	}
	tok, err := st.view.Gesture(gestureActionOpenSession, sid)
	if err != nil || strings.TrimSpace(tok) == "" {
		if err != nil {
			st.errorBannerSig.Set(err.Error())
		} else {
			st.errorBannerSig.Set(cp.ErrGestureMissing)
		}
		return
	}
	st.errorBannerSig.Set("")
	st.callRPC(rpcOpenSession, map[string]string{
		"sessionId":    sid,
		"taskId":       taskID,
		"gestureToken": strings.TrimSpace(tok),
	}, func(_ json.RawMessage, err error) {
		if err != nil {
			st.errorBannerSig.Set(err.Error())
			return
		}
		if cur, ok := st.taskByID(taskID); ok && cur.UnseenFailure {
			st.loadTasks(false)
		}
	})
}

func (st *pageState) confirmDeleteTask() {
	if st.disposed || st.deletingSig.Peek() {
		return
	}
	pending := st.confirmDeleteSig.Peek()
	if pending == nil || pending.taskID == "" {
		return
	}
	taskID := pending.taskID
	st.deletingSig.Set(true)
	st.errorBannerSig.Set("")
	st.callRPC(rpcRemove, map[string]string{"taskId": taskID}, func(res json.RawMessage, err error) {
		st.deletingSig.Set(false)
		st.confirmDeleteSig.Set(nil)
		if err != nil {
			st.errorBannerSig.Set(err.Error())
			return
		}
		if d := st.drafts[taskID]; d != nil {
			d.stopTimers()
			delete(st.drafts, taskID)
		}
		if menu := st.openTimeMenuSig.Peek(); menu != nil && menu.taskID == taskID {
			st.openTimeMenuSig.Set(nil)
		}
		if st.litTaskID == taskID {
			st.litTaskID = ""
			st.litUntil = time.Time{}
		}
		st.snapshotSeq++
		st.applySnapshot(res, false, "")
	})
}

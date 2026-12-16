// actions.go 封装定时任务原生页的异步业务 RPC 调用、失焦/回车提交校验、忙碌防连点保护、
// 开关失败回滚、删除确认执行与受手势保护的会话打开入口。
package scheduled

import (
	"encoding/json"
	"errors"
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
		st.initialLoadedSig.Set(true)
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

func (st *pageState) enqueueTaskEdit(taskID string, d *taskCardDraft, edit queuedTaskEdit) {
	if st.disposed || d == nil {
		if edit.done != nil {
			edit.done(pluginapi.ScheduledTask{}, false)
		}
		return
	}
	d.pendingEdits = append(d.pendingEdits, edit)
	if !d.saveInFlight {
		st.drainTaskEditQueue(taskID, d)
	}
}

func (st *pageState) drainTaskEditQueue(taskID string, d *taskCardDraft) {
	for !st.disposed && d != nil && !d.saveInFlight && len(d.pendingEdits) > 0 {
		ed := d.pendingEdits[0]
		d.pendingEdits = d.pendingEdits[1:]
		cur, ok := st.taskByID(taskID)
		if !ok {
			if ed.done != nil {
				ed.done(pluginapi.ScheduledTask{}, false)
			}
			continue
		}
		next, changed, errMsg := ed.apply(cur)
		if errMsg != "" {
			d.errSig.Set(errMsg)
			if ed.done != nil {
				ed.done(cur, false)
			}
			continue
		}
		d.errSig.Set("")
		if !changed {
			if ed.done != nil {
				ed.done(cur, true)
			}
			continue
		}
		d.saveInFlight = true
		st.saveTaskUpdate(taskID, d, next, func(saved pluginapi.ScheduledTask, saveOK bool) {
			d.saveInFlight = false
			if ed.done != nil {
				ed.done(saved, saveOK)
			}
			st.drainTaskEditQueue(taskID, d)
		})
		return
	}
}

func (st *pageState) commitCardDraft(taskID string, d *taskCardDraft, after func(pluginapi.ScheduledTask, bool)) {
	if st.disposed || d == nil {
		if after != nil {
			after(pluginapi.ScheduledTask{}, false)
		}
		return
	}
	rawName := d.nameSig.Peek()
	rawPrompt := d.promptSig.Peek()
	st.enqueueTaskEdit(taskID, d, queuedTaskEdit{
		apply: func(cur pluginapi.ScheduledTask) (pluginapi.ScheduledTask, bool, string) {
			cp := st.currentCopy()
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
				return cur, false, errMsg
			}
			if trimmedName == strings.TrimSpace(cur.Name) && trimmedPrompt == strings.TrimSpace(cur.Prompt) {
				if d.nameSig.Peek() == rawName {
					d.nameDirty = false
				}
				if d.promptSig.Peek() == rawPrompt {
					d.promptDirty = false
				}
				return cur, false, ""
			}
			next := cur
			next.Name = trimmedName
			next.Prompt = trimmedPrompt
			next.Kind = kind
			next.DailyTime = dailyTime
			next.IntervalMinutes = intervalMins
			return next, true, ""
		},
		done: func(saved pluginapi.ScheduledTask, ok bool) {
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
		},
	})
}

func (st *pageState) updateCardSchedule(taskID string, d *taskCardDraft, kind, dailyTime string, intervalMins int) {
	if st.disposed || d == nil {
		return
	}
	st.enqueueTaskEdit(taskID, d, queuedTaskEdit{
		apply: func(cur pluginapi.ScheduledTask) (pluginapi.ScheduledTask, bool, string) {
			cp := st.currentCopy()
			effDaily := strings.TrimSpace(dailyTime)
			effInterval := intervalMins
			// 仅对当前未激活的另一调度字段保留最新已落盘值；激活字段严格按调用方入参校验，不静默兜底非法值。
			if kind == pluginapi.ScheduledTaskKindInterval && effDaily == "" {
				effDaily = cur.DailyTime
				if strings.TrimSpace(effDaily) == "" {
					effDaily = defaultDailyTime
				}
			}
			if kind == pluginapi.ScheduledTaskKindDaily && effInterval <= 0 {
				effInterval = clampIntervalMinutes(cur.IntervalMinutes)
			}
			// 仅基于最新已落盘的任务名称与提示词校验并合并调度字段，防止失焦文本提交与调度切换并发覆盖。
			if errMsg := validateTaskFields(strings.TrimSpace(cur.Name), strings.TrimSpace(cur.Prompt), kind, effDaily, effInterval, cp); errMsg != "" {
				rollbackScheduleDraft(d, cur)
				return cur, false, errMsg
			}
			next := cur
			next.Kind = kind
			next.DailyTime = effDaily
			next.IntervalMinutes = effInterval
			return next, true, ""
		},
		done: func(_ pluginapi.ScheduledTask, ok bool) {
			if ok || st.disposed {
				return
			}
			if latest, found := st.taskByID(taskID); found {
				rollbackScheduleDraft(d, latest)
			}
			st.loadTasks(false)
		},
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
				if d != nil {
					if d.cancelStart != nil {
						d.cancelStart()
						d.cancelStart = nil
					}
					d.startingUntil = time.Time{}
					d.startingSig.Set(false)
				}
				st.errorBannerSig.Set(formatRunNowError(err, st.currentCopy()))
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
		for i := range st.tasks {
			if st.tasks[i].ID == taskID && st.tasks[i].UnseenFailure {
				st.tasks[i].UnseenFailure = false
				st.saveCacheSnapshot()
				st.dataRevSig.Set(st.dataRevSig.Peek() + 1)
				break
			}
		}
	})
}

func formatRunNowError(err error, cp pageCopy) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	var perr *pluginapi.Error
	if errors.As(err, &perr) {
		if perr.Code == pluginapi.CodeBusy {
			return cp.ToastAlreadyRunning
		}
		if strings.TrimSpace(perr.Message) != "" {
			msg = strings.TrimSpace(perr.Message)
		}
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "previous run is still active") || strings.Contains(lower, "already running") {
		return cp.ToastAlreadyRunning
	}
	return cp.ToastRunFailed + msg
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

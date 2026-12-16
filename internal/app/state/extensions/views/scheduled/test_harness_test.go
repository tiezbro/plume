// test_harness_test.go 提供驱动 pluginsurface.View 的纯内存定时任务假后端桥接与响应式纯净断言辅助。
package scheduled

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type recordedRPC struct {
	Method string
	Args   json.RawMessage
}

type recordedOpenSession struct {
	SessionID    string
	TaskID       string
	GestureToken string
}

type fakeScheduledBridge struct {
	now           time.Time
	locale        string
	tasks         []pluginapi.ScheduledTask
	sessionStatus map[string]sessionStatusItem
	focusTaskID   string
	nextTaskSeq   int
	nextSessSeq   int

	calls       []recordedRPC
	gestures    []string
	opened      []recordedOpenSession
	subscribers []func(topic string, payload json.RawMessage)
	unsubCount  int

	errByMethod map[string]error
	gestureErr  error
	deferMethod string
	pendingDone []func()
}

func newFakeBridge(now time.Time, initial ...pluginapi.ScheduledTask) *fakeScheduledBridge {
	return &fakeScheduledBridge{
		now:           now,
		locale:        pluginapi.LocaleZhHans,
		tasks:         append([]pluginapi.ScheduledTask(nil), initial...),
		sessionStatus: make(map[string]sessionStatusItem),
		errByMethod:   make(map[string]error),
	}
}

func (b *fakeScheduledBridge) view(widthSig *ui.Signal[float32], shownSig *ui.Signal[bool], initialCtx json.RawMessage) pluginsurface.View {
	var wReader ui.Reader[float32]
	if widthSig != nil {
		wReader = widthSig
	}
	var sReader ui.Reader[bool]
	if shownSig != nil {
		sReader = shownSig
	}
	return pluginsurface.View{
		PluginID:           "plume.scheduled",
		SlotID:             "scheduled",
		SurfaceID:          "page:plume.scheduled:scheduled",
		InstanceGeneration: "gen-1",
		MountSeq:           1,
		Width:              wReader,
		Height:             ui.NewSignal(float32(720)),
		Shown:              sReader,
		InitialContext:     initialCtx,
		Call:               b.call,
		Subscribe:          b.subscribe,
		Gesture:            b.gesture,
	}
}

func (b *fakeScheduledBridge) subscribe(fn func(topic string, payload json.RawMessage)) func() {
	idx := len(b.subscribers)
	b.subscribers = append(b.subscribers, fn)
	return func() {
		if idx >= 0 && idx < len(b.subscribers) && b.subscribers[idx] != nil {
			b.subscribers[idx] = nil
			b.unsubCount++
		}
	}
}

func (b *fakeScheduledBridge) emitChanged() {
	b.emitChangedPayload(json.RawMessage(`{}`))
}

func (b *fakeScheduledBridge) emitChangedPayload(payload json.RawMessage) {
	for _, fn := range b.subscribers {
		if fn != nil {
			fn(topicScheduledChanged, payload)
		}
	}
}

func (b *fakeScheduledBridge) flushPending() {
	list := b.pendingDone
	b.pendingDone = nil
	for _, fn := range list {
		fn()
	}
}

func (b *fakeScheduledBridge) gesture(actionID, targetID string) (string, error) {
	b.gestures = append(b.gestures, actionID+":"+targetID)
	if b.gestureErr != nil {
		return "", b.gestureErr
	}
	return fmt.Sprintf("gt-%s-%s", actionID, targetID), nil
}

func (b *fakeScheduledBridge) callCount(method string) int {
	n := 0
	for _, c := range b.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func (b *fakeScheduledBridge) unseenCount() int {
	n := 0
	for _, item := range b.tasks {
		if item.UnseenFailure {
			n++
		}
	}
	return n
}

func (b *fakeScheduledBridge) call(method string, args json.RawMessage, done func(json.RawMessage, error)) {
	b.calls = append(b.calls, recordedRPC{Method: method, Args: append(json.RawMessage(nil), args...)})
	exec := func() {
		res, err := b.dispatch(method, args)
		if done != nil {
			done(res, err)
		}
	}
	if b.deferMethod != "" && b.deferMethod == method {
		b.pendingDone = append(b.pendingDone, exec)
		return
	}
	exec()
}

func (b *fakeScheduledBridge) stampNextRun(task pluginapi.ScheduledTask) pluginapi.ScheduledTask {
	if !task.Enabled {
		task.NextRunAt = 0
		return task
	}
	// 纯测试桩返回固定非平凡时间戳，反证视图直接展示宿主结果而不做本地算法推算。
	task.NextRunAt = b.now.Add(47 * time.Minute).UnixMilli()
	return task
}

func (b *fakeScheduledBridge) dispatch(method string, raw json.RawMessage) (json.RawMessage, error) {
	if err := b.errByMethod[method]; err != nil {
		return nil, err
	}
	switch method {
	case rpcList:
		fid := b.focusTaskID
		b.focusTaskID = ""
		return json.Marshal(map[string]any{
			"locale":             b.locale,
			"tasks":              b.tasks,
			"unseenFailureCount": b.unseenCount(),
			"focusTaskId":        fid,
			"sessionStatus":      b.sessionStatus,
		})

	case rpcSave:
		var req pluginapi.ScheduledTaskSaveRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ToggleEnabled != nil {
			for i := range b.tasks {
				if b.tasks[i].ID == req.Task.ID {
					b.tasks[i].Enabled = *req.ToggleEnabled
					b.tasks[i].UpdatedAt = b.now.UnixMilli()
					b.tasks[i] = b.stampNextRun(b.tasks[i])
					return b.encodeMutation(map[string]any{"task": b.tasks[i]})
				}
			}
			return nil, errors.New("task not found")
		}
		task := req.Task
		if strings.TrimSpace(task.Name) == "" || strings.TrimSpace(task.Prompt) == "" {
			return nil, errors.New("invalid task")
		}
		if task.ID == "" {
			b.nextTaskSeq++
			task.ID = fmt.Sprintf("sched-%d", b.nextTaskSeq)
			task.CreatedAt = b.now.UnixMilli()
			task.UpdatedAt = b.now.UnixMilli()
			task.LastStatus = pluginapi.ScheduledTaskStatusIdle
			task = b.stampNextRun(task)
			b.tasks = append(b.tasks, task)
			return b.encodeMutation(map[string]any{"task": task})
		}
		for i := range b.tasks {
			if b.tasks[i].ID == task.ID {
				prev := b.tasks[i]
				task.CreatedAt = prev.CreatedAt
				task.LastRunAt = prev.LastRunAt
				task.LastSessionID = prev.LastSessionID
				task.LastStatus = prev.LastStatus
				task.LastError = prev.LastError
				task.UnseenFailure = prev.UnseenFailure
				task.UpdatedAt = b.now.UnixMilli()
				task = b.stampNextRun(task)
				b.tasks[i] = task
				return b.encodeMutation(map[string]any{"task": task})
			}
		}
		return nil, errors.New("task not found")

	case rpcRemove:
		var in struct {
			TaskID string `json:"taskId"`
		}
		_ = json.Unmarshal(raw, &in)
		idx := slices.IndexFunc(b.tasks, func(t pluginapi.ScheduledTask) bool { return t.ID == in.TaskID })
		if idx < 0 {
			return nil, errors.New("task not found")
		}
		b.tasks = slices.Delete(b.tasks, idx, idx+1)
		return b.encodeMutation(map[string]any{"ok": true, "taskId": in.TaskID})

	case rpcRunNow:
		var in struct {
			TaskID string `json:"taskId"`
		}
		_ = json.Unmarshal(raw, &in)
		for i := range b.tasks {
			if b.tasks[i].ID == in.TaskID {
				b.nextSessSeq++
				sid := fmt.Sprintf("sess-run-%d", b.nextSessSeq)
				b.tasks[i].LastRunAt = b.now.UnixMilli()
				b.tasks[i].LastSessionID = sid
				b.tasks[i].LastStatus = pluginapi.ScheduledTaskStatusRunning
				b.tasks[i].LastError = ""
				b.tasks[i] = b.stampNextRun(b.tasks[i])
				b.sessionStatus[sid] = sessionStatusItem{Exists: true, Status: "running"}
				return b.encodeMutation(map[string]any{"task": b.tasks[i], "sessionId": sid})
			}
		}
		return nil, errors.New("task not found")

	case rpcMarkAllSeen:
		marked := 0
		for i := range b.tasks {
			if b.tasks[i].UnseenFailure {
				b.tasks[i].UnseenFailure = false
				marked++
			}
		}
		return b.encodeMutation(map[string]any{"markedCount": marked})

	case rpcOpenSession:
		var in recordedOpenSession
		_ = json.Unmarshal(raw, &in)
		if strings.TrimSpace(in.GestureToken) == "" {
			return nil, errors.New("missing gestureToken")
		}
		if info, ok := b.sessionStatus[in.SessionID]; ok && !info.Exists {
			return nil, errors.New("session not found")
		}
		b.opened = append(b.opened, in)
		return json.Marshal(map[string]any{"ok": true, "sessionId": in.SessionID})

	default:
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

func (b *fakeScheduledBridge) encodeMutation(extra map[string]any) (json.RawMessage, error) {
	extra["tasks"] = b.tasks
	extra["unseenFailureCount"] = b.unseenCount()
	extra["locale"] = b.locale
	return json.Marshal(extra)
}

func newTestPageTester(t *testing.T, v pluginsurface.View, darkSig *ui.Signal[bool], builds *int) *ui.Tester {
	t.Helper()
	if darkSig == nil {
		darkSig = ui.NewSignal(false)
	}
	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(res)
		if builds != nil {
			*builds++
		}
		BuildPage(v)
	}, 900, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	return tt
}

func assertReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

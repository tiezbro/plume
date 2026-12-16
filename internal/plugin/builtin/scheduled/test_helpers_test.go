// test_helpers_test.go 提供纯内存假 wakeups.schedule 能力后端与文档/角标断言辅助，供服务端单测共用。
package scheduled

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type fakeWakeupsBackend struct {
	mu              sync.Mutex
	now             time.Time
	seq             int
	sessSeq         int
	tasks           map[string]pluginapi.ScheduledTask
	sessionStatuses map[string]pluginapi.ScheduledTaskSessionStatus
	order           []string
	dueTaskIDs      map[string]bool
	validateSave    func(pluginapi.ScheduledTask) error
	listCalls       int
	failNextLists   int
	skipNextRunFill bool
	onCall          chan string
}

func (b *fakeWakeupsBackend) listCallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.listCalls
}

func newFakeWakeupsBackend(now time.Time, initial ...pluginapi.ScheduledTask) *fakeWakeupsBackend {
	b := &fakeWakeupsBackend{
		now:        now,
		tasks:      make(map[string]pluginapi.ScheduledTask, len(initial)),
		dueTaskIDs: make(map[string]bool),
		onCall:     make(chan string, 64),
	}
	for _, item := range initial {
		b.tasks[item.ID] = item
		b.order = append(b.order, item.ID)
	}
	return b
}

func (b *fakeWakeupsBackend) setTask(task pluginapi.ScheduledTask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.tasks[task.ID]; !exists {
		b.order = append(b.order, task.ID)
	}
	b.tasks[task.ID] = task
}

func (b *fakeWakeupsBackend) markDue(ids ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		b.dueTaskIDs[id] = true
	}
}

func (b *fakeWakeupsBackend) withHostNextRunLocked(item pluginapi.ScheduledTask) pluginapi.ScheduledTask {
	if b.skipNextRunFill {
		return item
	}
	if !item.Enabled {
		item.NextRunAt = 0
		return item
	}
	if item.NextRunAt <= 0 {
		// 测试桩只回填固定未来时间戳，用于验证插件原样透传而非本地推算。
		item.NextRunAt = b.now.Add(47 * time.Minute).UnixMilli()
	}
	return item
}

func (b *fakeWakeupsBackend) snapshotLocked() ([]pluginapi.ScheduledTask, int) {
	out := make([]pluginapi.ScheduledTask, 0, len(b.order))
	unseen := 0
	for _, id := range b.order {
		item, ok := b.tasks[id]
		if !ok {
			continue
		}
		if item.UnseenFailure {
			unseen++
		}
		out = append(out, b.withHostNextRunLocked(item))
	}
	return out, unseen
}

func (b *fakeWakeupsBackend) handle(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	defer func() {
		select {
		case b.onCall <- req.Action:
		default:
		}
	}()

	b.mu.Lock()
	defer b.mu.Unlock()

	switch req.Action {
	case pluginapi.WakeupActionList:
		b.listCalls++
		if b.failNextLists > 0 {
			b.failNextLists--
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "injected startup list failure")
		}
		var in pluginapi.ScheduledTaskListRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Scope != pluginapi.WakeupScopeTasks {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "list requires scope=tasks")
		}
		list, unseen := b.snapshotLocked()
		var statuses map[string]pluginapi.ScheduledTaskSessionStatus
		if len(b.sessionStatuses) > 0 {
			statuses = make(map[string]pluginapi.ScheduledTaskSessionStatus, len(b.sessionStatuses))
			for k, v := range b.sessionStatuses {
				statuses[k] = v
			}
		}
		return encodeCapJSON(pluginapi.ScheduledTaskListResponse{
			Tasks:              list,
			UnseenFailureCount: unseen,
			ServerNowUnixMs:    b.now.UnixMilli(),
			SessionStatuses:    statuses,
		})

	case pluginapi.WakeupActionSave:
		return b.handleSaveLocked(req.Payload)

	case pluginapi.WakeupActionRemove:
		var in pluginapi.ScheduledTaskRemoveRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || strings.TrimSpace(in.TaskID) == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remove requires taskId")
		}
		if _, exists := b.tasks[in.TaskID]; !exists {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
		delete(b.tasks, in.TaskID)
		delete(b.dueTaskIDs, in.TaskID)
		b.order = slices.DeleteFunc(b.order, func(id string) bool { return id == in.TaskID })
		return encodeCapJSON(pluginapi.ScheduledTaskRemoveResponse{OK: true, TaskID: in.TaskID})

	case pluginapi.WakeupActionRunNow:
		var in pluginapi.ScheduledTaskRunNowRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || strings.TrimSpace(in.TaskID) == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "run_now requires taskId")
		}
		cur, exists := b.tasks[in.TaskID]
		if !exists {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
		b.sessSeq++
		sid := fmt.Sprintf("sess-run-%d", b.sessSeq)
		cur.LastRunAt = b.now.UnixMilli()
		cur.LastSessionID = sid
		cur.LastStatus = pluginapi.ScheduledTaskStatusRunning
		cur.LastError = ""
		cur.UpdatedAt = b.now.UnixMilli()
		b.tasks[cur.ID] = cur
		return encodeCapJSON(pluginapi.ScheduledTaskRunNowResponse{Task: b.withHostNextRunLocked(cur), SessionID: sid})

	case pluginapi.WakeupActionCheckDue:
		triggered := 0
		for _, id := range b.order {
			if !b.dueTaskIDs[id] {
				continue
			}
			cur, ok := b.tasks[id]
			if !ok || !cur.Enabled {
				continue
			}
			delete(b.dueTaskIDs, id)
			b.sessSeq++
			cur.LastRunAt = b.now.UnixMilli()
			cur.LastSessionID = fmt.Sprintf("sess-due-%d", b.sessSeq)
			cur.LastStatus = pluginapi.ScheduledTaskStatusRunning
			cur.UpdatedAt = b.now.UnixMilli()
			b.tasks[id] = cur
			triggered++
		}
		list, unseen := b.snapshotLocked()
		return encodeCapJSON(pluginapi.ScheduledTaskCheckDueResponse{
			Triggered:          triggered,
			Tasks:              list,
			UnseenFailureCount: unseen,
		})

	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown wakeups action")
	}
}

func (b *fakeWakeupsBackend) handleSaveLocked(payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	var in pluginapi.ScheduledTaskSaveRequest
	if err := json.Unmarshal(payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid save payload")
	}
	if in.MarkAllSeen {
		marked := 0
		for id, item := range b.tasks {
			if item.UnseenFailure {
				item.UnseenFailure = false
				item.UpdatedAt = b.now.UnixMilli()
				b.tasks[id] = item
				marked++
			}
		}
		return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{MarkedCount: marked})
	}
	if in.MarkSeen {
		cur, ok := b.tasks[in.Task.ID]
		if !ok {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
		marked := 0
		if cur.UnseenFailure {
			cur.UnseenFailure = false
			cur.UpdatedAt = b.now.UnixMilli()
			b.tasks[cur.ID] = cur
			marked = 1
		}
		return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{Task: b.withHostNextRunLocked(cur), MarkedCount: marked})
	}
	if in.ToggleEnabled != nil {
		cur, ok := b.tasks[in.Task.ID]
		if !ok {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "task not found")
		}
		cur.Enabled = *in.ToggleEnabled
		cur.UpdatedAt = b.now.UnixMilli()
		b.tasks[cur.ID] = cur
		return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{Task: b.withHostNextRunLocked(cur)})
	}
	task := in.Task
	if b.validateSave != nil {
		if err := b.validateSave(task); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
	}
	nowMs := b.now.UnixMilli()
	if task.ID == "" {
		b.seq++
		task.ID = fmt.Sprintf("sched-%d", b.seq)
		task.CreatedAt = nowMs
		task.UpdatedAt = nowMs
		b.tasks[task.ID] = task
		b.order = append(b.order, task.ID)
		return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{Task: b.withHostNextRunLocked(task)})
	}
	prev, exists := b.tasks[task.ID]
	if !exists {
		task.CreatedAt = nowMs
		task.UpdatedAt = nowMs
		b.tasks[task.ID] = task
		b.order = append(b.order, task.ID)
		return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{Task: b.withHostNextRunLocked(task)})
	}
	prev.Name = task.Name
	prev.Prompt = task.Prompt
	prev.ProjectID = task.ProjectID
	prev.CWD = task.CWD
	prev.Enabled = task.Enabled
	prev.Kind = task.Kind
	prev.DailyTime = task.DailyTime
	prev.IntervalMinutes = task.IntervalMinutes
	prev.UpdatedAt = nowMs
	b.tasks[prev.ID] = prev
	return encodeCapJSON(pluginapi.ScheduledTaskSaveResponse{Task: b.withHostNextRunLocked(prev)})
}

func encodeCapJSON(v any) (pluginapi.CapabilityResult, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return pluginapi.CapabilityResult{Data: raw}, nil
}

func newTestHarness(t *testing.T, _ time.Time, backend *fakeWakeupsBackend, extraOpts ...plugintest.Option) *plugintest.Harness {
	t.Helper()
	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithCapabilities(
			pluginapi.CapWakeupsSchedule,
			pluginapi.CapSessionsRead,
			pluginapi.CapUIPublish,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithCapabilityHandler(pluginapi.CapWakeupsSchedule, backend.handle),
	}
	opts = append(opts, extraOpts...)
	return plugintest.New(t, srv, opts...)
}

func latestDocBySlot(t *testing.T, h *plugintest.Harness, slot uischema.SlotKind) (uischema.Document, bool) {
	t.Helper()
	pubs := h.PublishedUIs()
	for i := len(pubs) - 1; i >= 0; i-- {
		if len(pubs[i].Document) == 0 {
			continue
		}
		doc, err := uischema.DecodeDocument(pubs[i].Document)
		if err != nil {
			t.Fatalf("解码 ui.publish 文档失败: %v", err)
		}
		if doc.Slot == slot {
			return doc, true
		}
	}
	return uischema.Document{}, false
}

func latestBadgeCount(h *plugintest.Harness) (int, bool) {
	actions := h.HostActions()
	for i := len(actions) - 1; i >= 0; i-- {
		if actions[i].Kind == uischema.HostActionSetBadge && actions[i].Target == RailPageID {
			if raw, ok := actions[i].Payload["count"]; ok {
				switch v := raw.(type) {
				case float64:
					return int(v), true
				case int:
					return v, true
				}
			}
		}
	}
	return 0, false
}

func docContainsText(doc uischema.Document, needle string) bool {
	if strings.Contains(doc.Title, needle) || strings.Contains(doc.Subtitle, needle) || strings.Contains(doc.Badge, needle) {
		return true
	}
	var walk func(nodes []uischema.Node) bool
	walk = func(nodes []uischema.Node) bool {
		for _, n := range nodes {
			if strings.Contains(n.Text, needle) || strings.Contains(n.Label, needle) || strings.Contains(n.Title, needle) {
				return true
			}
			if walk(n.Children) {
				return true
			}
		}
		return false
	}
	return walk(doc.Nodes)
}

func waitForCondition(t *testing.T, desc string, timeout time.Duration, check func() bool) {
	t.Helper()
	if check() {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("等待条件超时: %s", desc)
		case <-ticker.C:
			if check() {
				return
			}
		}
	}
}

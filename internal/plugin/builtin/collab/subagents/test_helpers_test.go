// test_helpers_test.go 提供纯内存假宿主（sessions.subsession / parent.enqueue / workspace.read），
// 支持确定性事件通道同步（零 time.Sleep）与严格请求审计。
package subagents

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

type fakeSubsessionHost struct {
	mu sync.Mutex

	seq                    int
	tasks                  map[string]pluginapi.CollabTaskSnapshot
	order                  []string
	tools                  []pluginapi.SubsessionToolInfo
	workspace              map[string]string
	requireWorkspaceCallID bool
	reportByTask           map[string]string

	listToolReqs  []pluginapi.SubsessionListToolsRequest
	launchReqs    []pluginapi.SubsessionLaunchRequest
	startReqs     []pluginapi.SubsessionStartRequest
	cancelReqs    []pluginapi.SubsessionCancelTaskRequest
	updateReqs    []pluginapi.SubsessionUpdateTaskRequest
	parentEnqReqs []pluginapi.ParentEnqueueRequest
	workspaceReqs []pluginapi.CapabilityRequest

	launchCh    chan pluginapi.SubsessionLaunchRequest
	startCh     chan pluginapi.SubsessionStartRequest
	updateCh    chan pluginapi.SubsessionUpdateTaskRequest
	cancelCh    chan pluginapi.SubsessionCancelTaskRequest
	parentEnqCh chan pluginapi.ParentEnqueueRequest
}

func newFakeSubsessionHost() *fakeSubsessionHost {
	return &fakeSubsessionHost{
		tasks:        make(map[string]pluginapi.CollabTaskSnapshot),
		workspace:    make(map[string]string),
		reportByTask: make(map[string]string),
		tools: []pluginapi.SubsessionToolInfo{
			{Name: "read", ReadOnly: true, Mutating: false, Category: "view"},
			{Name: "glob", ReadOnly: true, Mutating: false, Category: "find"},
			{Name: "grep", ReadOnly: true, Mutating: false, Category: "search"},
			{Name: "ls", ReadOnly: true, Mutating: false, Category: "list"},
			{Name: "todo_write", ReadOnly: true, Mutating: false, Category: "plan"},
			{Name: "yield", ReadOnly: true, Mutating: false, Category: "delegate"},
			{Name: "write", ReadOnly: false, Mutating: true, Category: "edit"},
			{Name: "write_file", ReadOnly: false, Mutating: true, Category: "edit"},
			{Name: "edit", ReadOnly: false, Mutating: true, Category: "edit"},
			{Name: "multi_edit", ReadOnly: false, Mutating: true, Category: "edit"},
			{Name: "delete_file", ReadOnly: false, Mutating: true, Category: "edit"},
			// 刻意将 bash 标为 ReadOnly=true 模拟宿主脏标记，验证插件侧 fail-closed 仍能彻底剔除。
			{Name: "bash", ReadOnly: true, Mutating: false, Category: "command"},
			{Name: "bash_output", ReadOnly: true, Mutating: false, Category: "job"},
			{Name: "task", ReadOnly: false, Mutating: true, Category: "delegate"},
			{Name: "stop_subagent", ReadOnly: false, Mutating: true, Category: "job"},
		},
		launchCh:    make(chan pluginapi.SubsessionLaunchRequest, 32),
		startCh:     make(chan pluginapi.SubsessionStartRequest, 32),
		updateCh:    make(chan pluginapi.SubsessionUpdateTaskRequest, 64),
		cancelCh:    make(chan pluginapi.SubsessionCancelTaskRequest, 32),
		parentEnqCh: make(chan pluginapi.ParentEnqueueRequest, 32),
	}
}

func (f *fakeSubsessionHost) seedTask(t pluginapi.CollabTaskSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.tasks[t.ID]; !exists {
		f.order = append(f.order, t.ID)
	}
	f.tasks[t.ID] = t
}

func (f *fakeSubsessionHost) getTask(id string) (pluginapi.CollabTaskSnapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	return t, ok
}

func (f *fakeSubsessionHost) handleSubsession(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	switch req.Action {
	case pluginapi.SubsessionActionListTools:
		var in pluginapi.SubsessionListToolsRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		f.listToolReqs = append(f.listToolReqs, in)
		tools := slices.Clone(f.tools)
		f.mu.Unlock()
		return encodeCapResult(pluginapi.SubsessionListToolsResponse{Tools: tools})

	case pluginapi.SubsessionActionLaunch:
		var in pluginapi.SubsessionLaunchRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		f.seq++
		childID := fmt.Sprintf("child-%d", f.seq)
		taskID := in.TaskID
		if taskID == "" {
			taskID = fmt.Sprintf("task-%d", f.seq)
		}
		snap := pluginapi.CollabTaskSnapshot{
			ID:              taskID,
			ParentSessionID: in.ParentSessionID,
			ChildSessionID:  childID,
			ToolCallID:      in.ToolCallID,
			Owner:           in.Owner,
			Origin:          pluginapi.CollabTaskOriginLocal,
			Agent:           in.Role,
			Description:     in.Description,
			Prompt:          in.Prompt,
			CWD:             in.CWD,
			Model:           in.Model,
			Thinking:        in.ThinkingEffort,
			State:           pluginapi.CollabTaskStateRunning,
			Resumable:       true,
			CreatedAt:       int64(f.seq * 1000),
			StartedAt:       int64(f.seq * 1000),
			UpdatedAt:       int64(f.seq * 1000),
		}
		if _, exists := f.tasks[taskID]; !exists {
			f.order = append(f.order, taskID)
		}
		f.tasks[taskID] = snap
		f.launchReqs = append(f.launchReqs, in)
		f.mu.Unlock()
		select {
		case f.launchCh <- in:
		default:
		}
		return encodeCapResult(pluginapi.SubsessionLaunchResponse{
			OK:              true,
			SessionID:       childID,
			ParentSessionID: in.ParentSessionID,
			TaskID:          taskID,
			Title:           in.Title,
			Name:            in.Name,
			CWD:             in.CWD,
			Model:           in.Model,
			TurnID:          fmt.Sprintf("turn-%d", f.seq),
			Task:            &snap,
		})

	case pluginapi.SubsessionActionStart:
		var in pluginapi.SubsessionStartRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		f.startReqs = append(f.startReqs, in)
		f.mu.Unlock()
		select {
		case f.startCh <- in:
		default:
		}
		return encodeCapResult(pluginapi.SubsessionStartResponse{
			OK:        true,
			SessionID: in.SessionID,
			TurnID:    "turn-resume",
		})

	case pluginapi.SubsessionActionRegisterTask:
		var in pluginapi.SubsessionRegisterTaskRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		if _, exists := f.tasks[in.Task.ID]; !exists {
			f.order = append(f.order, in.Task.ID)
		}
		f.tasks[in.Task.ID] = in.Task
		f.mu.Unlock()
		return encodeCapResult(pluginapi.SubsessionRegisterTaskResponse{Task: in.Task, Version: 1})

	case pluginapi.SubsessionActionUpdateTask:
		var in pluginapi.SubsessionUpdateTaskRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		f.updateReqs = append(f.updateReqs, in)
		snap, ok := f.tasks[in.TaskID]
		if !ok {
			snap = pluginapi.CollabTaskSnapshot{ID: in.TaskID, ParentSessionID: in.ParentSessionID, ChildSessionID: in.ChildSessionID}
			f.order = append(f.order, in.TaskID)
		}
		if in.State != "" {
			snap.State = in.State
		}
		if in.StopReason != "" {
			snap.StopReason = in.StopReason
		}
		if in.Error != nil {
			snap.Error = *in.Error
		}
		if in.ResultText != nil {
			snap.ResultText = *in.ResultText
		}
		if len(in.Yielded) > 0 {
			snap.Yielded = append(json.RawMessage(nil), in.Yielded...)
		}
		if len(in.YieldWarnings) > 0 {
			snap.YieldWarnings = slices.Clone(in.YieldWarnings)
		}
		if in.Resumable != nil {
			snap.Resumable = *in.Resumable
		}
		if in.Reported != nil {
			v := *in.Reported
			snap.Reported = &v
		}
		if in.ResumedCount != nil {
			snap.ResumedCount = *in.ResumedCount
		}
		f.tasks[in.TaskID] = snap
		f.mu.Unlock()
		select {
		case f.updateCh <- in:
		default:
		}
		return encodeCapResult(pluginapi.SubsessionUpdateTaskResponse{Task: snap, Version: 2})

	case pluginapi.SubsessionActionGetTask:
		var in pluginapi.SubsessionGetTaskRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if in.TaskID != "" {
			if t, ok := f.tasks[in.TaskID]; ok {
				cp := t
				return encodeCapResult(pluginapi.SubsessionGetTaskResponse{Found: true, Task: &cp})
			}
		}
		for _, id := range f.order {
			t := f.tasks[id]
			if in.ParentSessionID != "" && t.ParentSessionID != in.ParentSessionID {
				continue
			}
			if (in.ChildSessionID != "" && t.ChildSessionID == in.ChildSessionID) ||
				(in.ToolCallID != "" && t.ToolCallID == in.ToolCallID) ||
				(in.Query != "" && (t.ID == in.Query || t.ChildSessionID == in.Query || t.ToolCallID == in.Query)) {
				cp := t
				return encodeCapResult(pluginapi.SubsessionGetTaskResponse{Found: true, Task: &cp})
			}
		}
		return encodeCapResult(pluginapi.SubsessionGetTaskResponse{Found: false})

	case pluginapi.SubsessionActionListTasks:
		var in pluginapi.SubsessionListTasksRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		out := make([]pluginapi.CollabTaskSnapshot, 0, len(f.order))
		for _, id := range f.order {
			t := f.tasks[id]
			if !in.IncludeAll && in.ParentSessionID != "" && t.ParentSessionID != in.ParentSessionID {
				continue
			}
			out = append(out, t)
		}
		f.mu.Unlock()
		return encodeCapResult(pluginapi.SubsessionListTasksResponse{ParentSessionID: in.ParentSessionID, Tasks: out, Version: 1})

	case pluginapi.SubsessionActionCancelTask:
		var in pluginapi.SubsessionCancelTaskRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		f.cancelReqs = append(f.cancelReqs, in)
		var last *pluginapi.CollabTaskSnapshot
		var cancelled []string
		for _, id := range f.order {
			t := f.tasks[id]
			match := (in.CancelAll && (in.ParentSessionID == "" || t.ParentSessionID == in.ParentSessionID) && t.State.IsActive()) ||
				(in.TaskID != "" && t.ID == in.TaskID) ||
				(in.ChildSessionID != "" && t.ChildSessionID == in.ChildSessionID)
			if match {
				t.State = pluginapi.CollabTaskStateStopped
				t.StopReason = in.Reason
				f.tasks[id] = t
				cp := t
				last = &cp
				cancelled = append(cancelled, id)
			}
		}
		f.mu.Unlock()
		select {
		case f.cancelCh <- in:
		default:
		}
		return encodeCapResult(pluginapi.SubsessionCancelTaskResponse{
			OK:           true,
			Cancelled:    len(cancelled),
			Task:         last,
			CancelledIDs: cancelled,
			Version:      3,
		})

	case pluginapi.SubsessionActionReport:
		var in pluginapi.SubsessionReportRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, id := range f.order {
			t := f.tasks[id]
			if (in.TaskID != "" && t.ID == in.TaskID) || (in.SessionID != "" && t.ChildSessionID == in.SessionID) {
				cp := t
				return encodeCapResult(pluginapi.SubsessionReportResponse{
					SessionID:  t.ChildSessionID,
					TaskID:     t.ID,
					State:      t.State,
					ResultText: firstNonEmpty(f.reportByTask[t.ID], t.ResultText),
					Task:       &cp,
				})
			}
		}
		return encodeCapResult(pluginapi.SubsessionReportResponse{})
	}
	return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown action "+req.Action)
}

func (f *fakeSubsessionHost) handleParentEnqueue(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.ParentEnqueueRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	f.mu.Lock()
	f.parentEnqReqs = append(f.parentEnqReqs, in)
	f.mu.Unlock()
	select {
	case f.parentEnqCh <- in:
	default:
	}
	return encodeCapResult(pluginapi.ParentEnqueueResponse{
		OK:              true,
		ParentSessionID: in.ParentSessionID,
		QueueItemID:     "q-1",
		Queued:          true,
		Pumped:          in.PumpIfIdle,
		QueueLen:        1,
	})
}

func (f *fakeSubsessionHost) handleWorkspaceRead(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceReqs = append(f.workspaceReqs, req)
	if f.requireWorkspaceCallID && strings.TrimSpace(req.CallID) == "" {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "missing active tool context for callId")
	}
	if req.Action == "list" {
		prefix := strings.TrimSuffix(in.Path, "/") + "/"
		var entries []workspaceListEntry
		for p := range f.workspace {
			if strings.HasPrefix(p, prefix) {
				entries = append(entries, workspaceListEntry{
					Name: path.Base(p),
					Path: p,
				})
			}
		}
		slices.SortFunc(entries, func(a, b workspaceListEntry) int { return strings.Compare(a.Path, b.Path) })
		return encodeCapResult(map[string]any{"path": in.Path, "entries": entries})
	}
	content, ok := f.workspace[in.Path]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
	}
	return encodeCapResult(pluginsdk.FileReadResult{Path: in.Path, Content: content})
}

func encodeCapResult(v any) (pluginapi.CapabilityResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return pluginapi.CapabilityResult{Data: b}, nil
}

func newTestHarness(t *testing.T, fake *fakeSubsessionHost, extra ...plugintest.Option) (*plugintest.Harness, pluginapi.Manifest) {
	t.Helper()
	srv, manifest := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("parent-1"),
		plugintest.WithCWD("/workspace"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, fake.handleSubsession),
		plugintest.WithCapabilityHandler(pluginapi.CapParentEnqueue, fake.handleParentEnqueue),
		plugintest.WithCapabilityHandler(pluginapi.CapWorkspaceRead, fake.handleWorkspaceRead),
	}
	opts = append(opts, extra...)
	h := plugintest.New(t, srv, opts...)
	return h, manifest
}

func waitChan[T any](t *testing.T, ch <-chan T, label string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		var zero T
		t.Fatalf("timed out waiting for %s", label)
		return zero
	}
}

// clients_collab_subsessions_test.go 验证 SubsessionsClient 全部 10 动作、ParentQueueClient 全部 5 动作、
// 参数早校验、能力鉴权与既有 Sessions().SpawnSubsession 兼容回归。
package pluginsdk_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestSubsessionsClientEndToEndAndValidation(t *testing.T) {
	var seenActions []string
	var seenSessionIDs []string

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.subsess", Version: "1.0.0"})
	if err := srv.Tool("sub_probe", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 1. 必填参数与枚举早校验（不得发出任何宿主请求）。
		_, err := run.Subsessions().Launch(ctx, pluginapi.SubsessionLaunchRequest{ForkUpToSeq: -1})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "negative forkUpToSeq in Launch")
		_, err = run.Subsessions().Launch(ctx, pluginapi.SubsessionLaunchRequest{StartTurn: true, Prompt: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "startTurn without prompt in Launch")
		_, err = run.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{SessionID: "", Prompt: "go"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty sessionId in Start")
		_, err = run.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{SessionID: "c1", Prompt: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty prompt in Start")
		_, err = run.Subsessions().Wait(ctx, pluginapi.SubsessionWaitRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty target in Wait")
		_, err = run.Subsessions().Wait(ctx, pluginapi.SubsessionWaitRequest{TaskID: "t1", TimeoutMs: -5})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "negative timeoutMs in Wait")
		_, err = run.Subsessions().Report(ctx, pluginapi.SubsessionReportRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty target in Report")
		_, err = run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{ParentSessionID: "p1"},
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty task.id in RegisterTask")
		_, err = run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{ID: "t1"},
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty parentSessionId in RegisterTask")
		_, err = run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{ID: "t1", ParentSessionID: "p1", State: "bogus"},
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid state in RegisterTask")
		_, err = run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{ID: "t1", ParentSessionID: "p1", Origin: "bogus"},
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid origin in RegisterTask")
		_, err = run.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{TaskID: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty taskId in UpdateTask")
		_, err = run.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{TaskID: "t1", State: "bogus"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid state in UpdateTask")
		_, err = run.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty keys in GetTask")
		_, err = run.Subsessions().ListTasks(ctx, pluginapi.SubsessionListTasksRequest{State: "bogus"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid state in ListTasks")
		_, err = run.Subsessions().ListTasks(ctx, pluginapi.SubsessionListTasksRequest{Origin: "bogus"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid origin in ListTasks")
		_, err = run.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty target in CancelTask")

		var nilSub *pluginsdk.SubsessionsClient
		_, err = nilSub.ListTools(ctx, pluginapi.SubsessionListToolsRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeProcessExited, "nil SubsessionsClient")

		// 2. 依次验证全部 10 动作（覆盖 ToolRun.Subsessions、Host.Subsessions 与既有 SpawnSubsession）。
		launched, err := run.Subsessions().Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: "p1",
			Owner:           "plume.subagents",
			Kind:            "subagent",
			Title:           "审查员",
			Role:            "reviewer",
			ReadOnly:        true,
			UseWorktree:     true,
			RunWorktreeInit: true,
			ReportBack:      true,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		started, err := run.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
			SessionID:  launched.SessionID,
			IsContinue: true,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		waited, err := run.Host.Subsessions().Wait(ctx, pluginapi.SubsessionWaitRequest{
			TaskID:    "ns-native1",
			TimeoutMs: 2500,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		reported, err := run.Subsessions().Report(ctx, pluginapi.SubsessionReportRequest{SessionID: launched.SessionID})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		registered, err := run.Subsessions().RegisterTask(ctx, pluginapi.SubsessionRegisterTaskRequest{
			Task: pluginapi.CollabTaskSnapshot{
				ID:              "ns-native1",
				ParentSessionID: "p1",
				ChildSessionID:  "",
				Origin:          pluginapi.CollabTaskOriginProviderNative,
				State:           pluginapi.CollabTaskStateRunning,
				Provider:        "codex",
			},
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		updated, err := run.Host.Subsessions().UpdateTask(ctx, pluginapi.SubsessionUpdateTaskRequest{
			TaskID:         "ns-native1",
			State:          pluginapi.CollabTaskStateDone,
			AppendActivity: []string{"finished checks"},
			MemoryOnly:     true,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		gotTask, err := run.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{
			ParentSessionID: "p1",
			Query:           "ns-native1",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		listedTasks, err := run.Host.Subsessions().ListTasks(ctx, pluginapi.SubsessionListTasksRequest{
			ParentSessionID: "p1",
			Origin:          pluginapi.CollabTaskOriginProviderNative,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		cancelled, err := run.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
			ParentSessionID: "p1",
			CancelAll:       true,
			Reason:          "parent_truncated",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		toolsRes, err := run.Host.Subsessions().ListTools(ctx, pluginapi.SubsessionListToolsRequest{
			SessionID: launched.SessionID,
			ReadOnly:  true,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		legacySID, err := run.Sessions().SpawnSubsession(ctx, pluginsdk.SpawnSubsessionRequest{
			Prompt: "legacy compatibility check",
			Title:  "Legacy",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"launched":    launched,
			"started":     started,
			"waited":      waited,
			"reported":    reported,
			"registered":  registered,
			"updated":     updated,
			"gotTask":     gotTask,
			"listedTasks": listedTasks,
			"cancelled":   cancelled,
			"tools":       toolsRes,
			"legacySID":   legacySID,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	nativeSnap := pluginapi.CollabTaskSnapshot{
		ID:              "ns-native1",
		ParentSessionID: "p1",
		Origin:          pluginapi.CollabTaskOriginProviderNative,
		State:           pluginapi.CollabTaskStateDone,
		Provider:        "codex",
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("p1"),
		plugintest.WithCapabilities(pluginapi.CapSessionsSubsession),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			seenSessionIDs = append(seenSessionIDs, req.SessionID)
			switch req.Action {
			case pluginapi.SubsessionActionLaunch:
				b, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
					OK: true, SessionID: "child-9", ParentSessionID: "p1", WorktreeBranch: "plume/child-9",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionStart:
				b, _ := json.Marshal(pluginapi.SubsessionStartResponse{OK: true, SessionID: "child-9", TurnID: "turn-1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionWait:
				b, _ := json.Marshal(pluginapi.SubsessionWaitResponse{TaskID: "ns-native1", State: pluginapi.CollabTaskStateDone, Task: &nativeSnap})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionReport:
				b, _ := json.Marshal(pluginapi.SubsessionReportResponse{SessionID: "child-9", State: pluginapi.CollabTaskStateDone, Summary: "ok"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionRegisterTask:
				b, _ := json.Marshal(pluginapi.SubsessionRegisterTaskResponse{Task: nativeSnap, Version: 1})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionUpdateTask:
				b, _ := json.Marshal(pluginapi.SubsessionUpdateTaskResponse{Task: nativeSnap, Version: 2})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionGetTask:
				b, _ := json.Marshal(pluginapi.SubsessionGetTaskResponse{Found: true, Task: &nativeSnap})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionListTasks:
				b, _ := json.Marshal(pluginapi.SubsessionListTasksResponse{ParentSessionID: "p1", Tasks: []pluginapi.CollabTaskSnapshot{nativeSnap}, Version: 2})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionCancelTask:
				b, _ := json.Marshal(pluginapi.SubsessionCancelTaskResponse{OK: true, Cancelled: 1, CancelledIDs: []string{"ns-native1"}, Version: 3})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SubsessionActionListTools:
				b, _ := json.Marshal(pluginapi.SubsessionListToolsResponse{Tools: []pluginapi.SubsessionToolInfo{{Name: "read_file", ReadOnly: true}}})
				return pluginapi.CapabilityResult{Data: b}, nil
			case "spawn":
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"sessionId":"legacy-sub-1"}`)}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("sub_probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool sub_probe failed: %v", err)
	}
	wantActions := []string{
		"launch", "start", "wait", "report",
		"register_task", "update_task", "get_task", "list_tasks", "cancel_task", "list_tools",
		"spawn",
	}
	if len(seenActions) != len(wantActions) {
		t.Fatalf("seenActions = %v, want %v", seenActions, wantActions)
	}
	for i, a := range wantActions {
		if seenActions[i] != a {
			t.Fatalf("seenActions[%d] = %q, want %q", i, seenActions[i], a)
		}
		if seenSessionIDs[i] != "p1" {
			t.Fatalf("seenSessionIDs[%d] = %q, want p1", i, seenSessionIDs[i])
		}
	}

	var decoded struct {
		Launched    pluginapi.SubsessionLaunchResponse       `json:"launched"`
		Started     pluginapi.SubsessionStartResponse        `json:"started"`
		Waited      pluginapi.SubsessionWaitResponse         `json:"waited"`
		Reported    pluginapi.SubsessionReportResponse       `json:"reported"`
		Registered  pluginapi.SubsessionRegisterTaskResponse `json:"registered"`
		Updated     pluginapi.SubsessionUpdateTaskResponse   `json:"updated"`
		GotTask     pluginapi.SubsessionGetTaskResponse      `json:"gotTask"`
		ListedTasks pluginapi.SubsessionListTasksResponse    `json:"listedTasks"`
		Cancelled   pluginapi.SubsessionCancelTaskResponse   `json:"cancelled"`
		Tools       pluginapi.SubsessionListToolsResponse    `json:"tools"`
		LegacySID   string                                   `json:"legacySID"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if decoded.Launched.SessionID != "child-9" || !decoded.Started.OK || decoded.Waited.State != pluginapi.CollabTaskStateDone ||
		decoded.Reported.Summary != "ok" || decoded.Registered.Task.ChildSessionID != "" ||
		decoded.Updated.Version != 2 || !decoded.GotTask.Found || len(decoded.ListedTasks.Tasks) != 1 ||
		decoded.Cancelled.Cancelled != 1 || len(decoded.Tools.Tools) != 1 || decoded.LegacySID != "legacy-sub-1" {
		t.Fatalf("unexpected decoded subsessions results: %+v", decoded)
	}
}

func TestParentQueueClientEndToEndAndValidation(t *testing.T) {
	var seenActions []string
	var steerFlagSeen bool

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.parentq", Version: "1.0.0"})
	if err := srv.Tool("pq_probe", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 1. 必填参数与投递模式早校验（不得发出宿主请求）。
		_, err := run.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{Text: "hi"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "missing parent target in Enqueue")
		_, err = run.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{ParentSessionID: "p1", Text: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty text in Enqueue")
		_, err = run.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{ParentSessionID: "p1", Text: "hi", DeliverMode: "invalid"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "invalid deliverMode in Enqueue")
		_, err = run.ParentQueue().Send(ctx, pluginapi.ParentEnqueueRequest{SessionID: "p1", Text: ""})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty text in Send")
		_, err = run.ParentQueue().Steer(ctx, pluginapi.ParentEnqueueRequest{Text: "steer"})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "missing target in Steer")
		_, err = run.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "missing target in Clear")
		_, err = run.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "missing target in List")

		var nilPQ *pluginsdk.ParentQueueClient
		_, err = nilPQ.List(ctx, pluginapi.ParentEnqueueListRequest{ParentSessionID: "p1"})
		assertPluginErrCode(t, err, pluginapi.CodeProcessExited, "nil ParentQueueClient")

		// 2. 依次验证全部 5 动作（覆盖 ToolRun.ParentQueue 与 Host.ParentQueue）。
		enq, err := run.ParentQueue().Enqueue(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: "p1",
			ChildID:         "side-1",
			TaskID:          "sctask-1",
			Origin:          "child",
			Title:           "补充单测",
			Text:            "补齐边界单测",
			DeliverMode:     pluginapi.ParentDeliverModeEnqueue,
			PumpIfIdle:      true,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		sent, err := run.Host.ParentQueue().Send(ctx, pluginapi.ParentEnqueueRequest{
			SessionID: "p1",
			Text:      "立即开始",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		steered, err := run.ParentQueue().Steer(ctx, pluginapi.ParentEnqueueRequest{
			ParentSessionID: "p1",
			Text:            "优先检查并发边界",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		listed, err := run.Host.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{
			ParentSessionID: "p1",
			Origin:          "child",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		cleared, err := run.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
			ParentSessionID: "p1",
			ChildID:         "side-1",
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"enq":     enq,
			"sent":    sent,
			"steered": steered,
			"listed":  listed,
			"cleared": cleared,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("side-1"),
		plugintest.WithCapabilities(pluginapi.CapParentEnqueue),
		plugintest.WithCapabilityHandler(pluginapi.CapParentEnqueue, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			switch req.Action {
			case pluginapi.ParentEnqueueActionEnqueue:
				b, _ := json.Marshal(pluginapi.ParentEnqueueResponse{
					OK: true, ParentSessionID: "p1", QueueItemID: "q-1", Queued: true, Pumped: true, QueueLen: 1,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.ParentEnqueueActionSend:
				b, _ := json.Marshal(pluginapi.ParentEnqueueResponse{OK: true, SessionID: "p1", TurnID: "turn-2"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.ParentEnqueueActionSteer:
				var in pluginapi.ParentEnqueueRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				steerFlagSeen = in.Steer
				b, _ := json.Marshal(pluginapi.ParentEnqueueResponse{OK: true, ParentSessionID: "p1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.ParentEnqueueActionList:
				b, _ := json.Marshal(pluginapi.ParentEnqueueListResponse{
					ParentSessionID: "p1",
					Items:           []pluginapi.ParentEnqueueItem{{QueueItemID: "q-1", Text: "补齐边界单测", Origin: "child", ChildID: "side-1"}},
					QueueLen:        1,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.ParentEnqueueActionClear:
				b, _ := json.Marshal(pluginapi.ParentEnqueueClearResponse{OK: true, ParentSessionID: "p1", Cleared: 1, RemovedIDs: []string{"q-1"}, QueueLen: 0})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("pq_probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool pq_probe failed: %v", err)
	}
	wantActions := []string{"enqueue", "send", "steer", "list", "clear"}
	if len(seenActions) != len(wantActions) {
		t.Fatalf("seenActions = %v, want %v", seenActions, wantActions)
	}
	for i, a := range wantActions {
		if seenActions[i] != a {
			t.Fatalf("seenActions[%d] = %q, want %q", i, seenActions[i], a)
		}
	}
	if !steerFlagSeen {
		t.Fatalf("expected Steer() to set steer=true in request payload")
	}

	var decoded struct {
		Enq     pluginapi.ParentEnqueueResponse      `json:"enq"`
		Sent    pluginapi.ParentEnqueueResponse      `json:"sent"`
		Steered pluginapi.ParentEnqueueResponse      `json:"steered"`
		Listed  pluginapi.ParentEnqueueListResponse  `json:"listed"`
		Cleared pluginapi.ParentEnqueueClearResponse `json:"cleared"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if !decoded.Enq.Queued || !decoded.Enq.Pumped || decoded.Sent.TurnID != "turn-2" ||
		!decoded.Steered.OK || len(decoded.Listed.Items) != 1 || decoded.Cleared.Cleared != 1 {
		t.Fatalf("unexpected decoded parent queue results: %+v", decoded)
	}
}

func TestSubsessionsAndParentQueueRequireCapabilityGrant(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.subdeny", Version: "1.0.0"})
	if err := srv.Tool("try_sub", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.Subsessions().ListTools(ctx, pluginapi.SubsessionListToolsRequest{})
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}
	if err := srv.Tool("try_pq", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.ParentQueue().List(ctx, pluginapi.ParentEnqueueListRequest{ParentSessionID: "p1"})
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	h := plugintest.New(t, srv)
	_, err := h.CallTool("try_sub", json.RawMessage(`{}`))
	assertPluginErrCode(t, err, pluginapi.CodePermissionDenied, "subsessions without grant")
	_, err = h.CallTool("try_pq", json.RawMessage(`{}`))
	assertPluginErrCode(t, err, pluginapi.CodePermissionDenied, "parent.enqueue without grant")
}

// harness_test.go 端到端验证 plugintest 纯内存假宿主：工具调用、进度流、密钥/KV/CAS 读写、权限拒绝、拦截钩子与 UI 闭环。
package plugintest_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

var emptyObjSchema = json.RawMessage(`{"type":"object","additionalProperties":false}`)

func TestHarnessToolProgressSecretsKVAndWorkspaceCAS(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{
		ID:      "com.example.harness",
		Version: "1.0.0",
		API:     pluginapi.V2_0Range,
	})

	editSchema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"append":{"type":"string"}},"required":["path","append"],"additionalProperties":false}`)
	if err := srv.Tool("workflow", editSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Path   string `json:"path"`
			Append string `json:"append"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad input")
		}

		if err := run.Progress(ctx, pluginapi.ToolProgress{Stage: "secrets", Message: "sealing token", Percent: 20}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		sealed, err := run.Secrets().Seal(ctx, "tok-secret-42")
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		plain, err := run.Secrets().Unseal(ctx, sealed)
		if err != nil || plain != "tok-secret-42" {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "secret roundtrip mismatch")
		}

		if err := run.Settings().Set(ctx, "endpoint", "https://api.example.com"); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.Store().Set(ctx, "last_token_len", len(plain)); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.SessionStore().Set(ctx, "step", "done"); err != nil {
			return pluginapi.ToolResult{}, err
		}

		if err := run.Progress(ctx, pluginapi.ToolProgress{Stage: "cas", Message: "updating file", Percent: 60}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		readRes, err := run.Workspace().FileReadLock(ctx, in.Path)
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		stamp := readRes.Stamp
		commitRes, err := run.Workspace().FileCommit(ctx, pluginsdk.FileCommitRequest{
			Path:          in.Path,
			Content:       readRes.Content + in.Append,
			ExpectedStamp: &stamp,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		scratchURI, err := run.Workspace().ScratchWrite(ctx, "trace.log", "ok")
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		artURI, err := run.Workspace().ArtifactSpill(ctx, "report.txt", "full-output", "text/plain")
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.Progress(ctx, pluginapi.ToolProgress{Stage: "done", Message: "finished", Percent: 100}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"sha256":   commitRes.Stamp.SHA256,
			"scratch":  scratchURI,
			"artifact": artURI,
		})
		return pluginapi.ToolResult{Content: "updated", Output: out}, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapSecretsSeal,
			pluginapi.CapSecretsUnseal,
			pluginapi.CapSettingsRead,
			pluginapi.CapSettingsWrite,
			pluginapi.CapStoreRead,
			pluginapi.CapStoreWrite,
			pluginapi.CapSessionStoreRead,
			pluginapi.CapSessionStoreWrite,
			pluginapi.CapWorkspaceFileLock,
			pluginapi.CapWorkspaceFileWrite,
			pluginapi.CapScratchWrite,
			pluginapi.CapArtifactSpill,
		),
		plugintest.WithWorkspaceFiles(map[string]string{"notes.txt": "hello"}),
	)

	outcome, err := h.CallTool("workflow", map[string]any{"path": "notes.txt", "append": " world"})
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if outcome.Result.Content != "updated" {
		t.Fatalf("unexpected tool result: %+v", outcome.Result)
	}
	if len(outcome.Progress) != 3 || outcome.Progress[0].Stage != "secrets" || outcome.Progress[2].Percent != 100 {
		t.Fatalf("expected 3 ordered progress updates, got %+v", outcome.Progress)
	}
	content, _, ok := h.WorkspaceFile("notes.txt")
	if !ok || content != "hello world" {
		t.Fatalf("workspace file not updated via CAS: ok=%v content=%q", ok, content)
	}
	if v, ok := h.ScratchFile("trace.log"); !ok || v != "ok" {
		t.Fatalf("scratch file missing: ok=%v val=%q", ok, v)
	}
	if v, ok := h.Artifact("report.txt"); !ok || v != "full-output" {
		t.Fatalf("artifact missing: ok=%v val=%q", ok, v)
	}
	if raw, ok := h.SettingValue("endpoint"); !ok || string(raw) != `"https://api.example.com"` {
		t.Fatalf("setting not persisted: ok=%v raw=%s", ok, string(raw))
	}
	if raw, ok := h.StoreValue("last_token_len"); !ok || string(raw) != `13` {
		t.Fatalf("store value mismatch: ok=%v raw=%s", ok, string(raw))
	}
	if raw, ok := h.SessionStoreValue("test-session", "step"); !ok || string(raw) != `"done"` {
		t.Fatalf("sessionStore value mismatch: ok=%v raw=%s", ok, string(raw))
	}
}

func TestHarnessPermissionDeniedAndWorkspaceCASConflict(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.guard", Version: "1.0.0"})

	if err := srv.Tool("try_fetch", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.Fetch(ctx, pluginsdk.FetchRequest{URL: "https://example.com"})
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatal(err)
	}

	var lockedStamp pluginsdk.FileStamp
	readDone := make(chan struct{})
	proceedCommit := make(chan struct{})
	if err := srv.Tool("cas_race", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		res, err := run.Workspace().FileReadLock(ctx, "a.txt")
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		lockedStamp = res.Stamp
		close(readDone)
		<-proceedCommit
		_, err = run.Workspace().FileCommit(ctx, pluginsdk.FileCommitRequest{
			Path:          "a.txt",
			Content:       "stale-write",
			ExpectedStamp: &lockedStamp,
		})
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(pluginapi.CapWorkspaceFileLock, pluginapi.CapWorkspaceFileWrite),
		plugintest.WithWorkspaceFiles(map[string]string{"a.txt": "v1"}),
	)

	// 1. 未授权能力必须返回真实 CodePermissionDenied。
	_, err := h.CallTool("try_fetch", nil)
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected permission_denied for ungranted net.fetch, got %v", err)
	}

	// 2. 并发改写触发 CAS 冲突返回 CodeBusy。
	errCh := make(chan error, 1)
	go func() {
		_, callErr := h.CallTool("cas_race", nil)
		errCh <- callErr
	}()
	<-readDone
	h.SetWorkspaceFile("a.txt", "v2-concurrent")
	close(proceedCommit)

	casErr := <-errCh
	if !errors.As(casErr, &perr) || perr.Code != pluginapi.CodeBusy {
		t.Fatalf("expected CAS conflict CodeBusy, got %v", casErr)
	}
}

func TestHarnessStubsInterceptUIAndEvents(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.full", Version: "1.0.0"})

	if err := srv.Tool("external_flow", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		app, err := run.Approve(ctx, pluginsdk.ApproveRequest{Op: pluginsdk.ApproveOpConfirm, Title: "Deploy", Action: "deploy"})
		if err != nil || !app.IsApproved() {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "not approved")
		}
		ans, err := run.AskHuman(ctx, pluginsdk.AskHumanRequest{Question: "env?"})
		if err != nil || !ans.Answered {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "human declined")
		}
		resp, err := run.Fetch(ctx, pluginsdk.FetchRequest{Method: "GET", URL: "https://api.example.com/status"})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		execRes, err := run.Exec(ctx, pluginsdk.ExecRequest{Command: "echo", Args: []string{ans.Answer}})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		svcRes, err := run.Service(ctx, "dep.audit", "record", json.RawMessage(`{"env":"prod"}`))
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{
			Content: execRes.Stdout + ":" + resp.Body + ":" + string(svcRes.Data),
		}, nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := srv.OnIntercept(pluginapi.InterceptToolExecute, pluginapi.PhaseBefore, func(_ context.Context, req pluginapi.HookInterceptRequest, _ *pluginsdk.Host) (pluginapi.HookInterceptResponse, error) {
		return pluginapi.HookInterceptResponse{Block: true, Reason: "policy blocked"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnCommand("status", func(_ context.Context, req pluginapi.CommandExecRequest, _ *pluginsdk.Host) (pluginapi.CommandExecResponse, error) {
		return pluginapi.CommandExecResponse{Handled: true, Output: "healthy:" + req.Args}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnMention(func(_ context.Context, req pluginapi.MentionQueryRequest, _ *pluginsdk.Host) (pluginapi.MentionQueryResponse, error) {
		return pluginapi.MentionQueryResponse{Items: []pluginapi.MentionCandidate{{ID: "m1", Label: "Match:" + req.Query}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnUIRPC(func(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		if err := host.HostAction(ctx, uischema.HostAction{
			Kind:    uischema.HostActionNotify,
			Payload: map[string]any{"message": "rpc-ok"},
		}); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"handled":"` + req.Method + `"}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnUIAction(func(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
		return host.PublishDocument(ctx, 1, uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotEnvSection,
			ID:            req.SurfaceID,
			Title:         "Env Status",
			Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "action=" + req.ActionID}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	hookCh := make(chan pluginapi.HookEvent, 1)
	if err := srv.OnHook(string(pluginapi.EventTurnFinished), func(_ context.Context, ev pluginapi.HookEvent) error {
		hookCh <- ev
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sessCh := make(chan pluginapi.SessionEventBody, 1)
	if err := srv.OnSessionEvent(func(_ context.Context, ev pluginapi.SessionEventBody) error {
		sessCh <- ev
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithApproveHandler(func(_ context.Context, _ pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error) {
			return pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce}, nil
		}),
		plugintest.WithAskHumanHandler(func(_ context.Context, _ pluginsdk.AskHumanRequest) (pluginsdk.AskHumanResult, error) {
			return pluginsdk.AskHumanResult{Answered: true, Answer: "prod"}, nil
		}),
		plugintest.WithFetchHandler(func(_ context.Context, _ pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			return pluginsdk.FetchResult{Status: 200, Body: "200-OK"}, nil
		}),
		plugintest.WithExecHandler(func(_ context.Context, req pluginsdk.ExecRequest) (pluginsdk.ExecResult, error) {
			return pluginsdk.ExecResult{ExitCode: 0, Stdout: strings.Join(req.Args, ",")}, nil
		}),
		plugintest.WithServiceHandler("dep.audit", func(_ context.Context, _ pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
			return pluginapi.ServiceCallResponse{Data: json.RawMessage(`{"logged":true}`)}, nil
		}),
	)

	out, err := h.CallTool("external_flow", nil)
	if err != nil {
		t.Fatalf("external_flow failed: %v", err)
	}
	if out.Result.Content != `prod:200-OK:{"logged":true}` {
		t.Fatalf("unexpected external_flow content: %q", out.Result.Content)
	}

	ic, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook: pluginapi.InterceptToolExecute, Phase: pluginapi.PhaseBefore, Payload: json.RawMessage(`{"tool":"bash"}`),
	})
	if err != nil || !ic.Block || ic.Reason != "policy blocked" {
		t.Fatalf("unexpected intercept response: %+v err=%v", ic, err)
	}

	cmdRes, err := h.ExecCommand(pluginapi.CommandExecRequest{Command: "status", Prefix: "/", Args: "all"})
	if err != nil || !cmdRes.Handled || cmdRes.Output != "healthy:all" {
		t.Fatalf("unexpected command exec response: %+v err=%v", cmdRes, err)
	}

	menRes, err := h.QueryMention(pluginapi.MentionQueryRequest{Query: "main"})
	if err != nil || len(menRes.Items) != 1 || menRes.Items[0].Label != "Match:main" {
		t.Fatalf("unexpected mention response: %+v err=%v", menRes, err)
	}

	rpcRes, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "panel1", Method: "load"})
	if err != nil || string(rpcRes.Result) != `{"handled":"load"}` {
		t.Fatalf("unexpected ui.rpc response: %+v err=%v", rpcRes, err)
	}
	if actions := h.HostActions(); len(actions) != 1 || actions[0].Kind != uischema.HostActionNotify {
		t.Fatalf("expected 1 notify HostAction, got %+v", actions)
	}

	if err := h.TriggerUIAction(pluginapi.UIActionRequest{SurfaceID: "env1", SlotID: "environment_section", ActionID: "refresh"}); err != nil {
		t.Fatalf("TriggerUIAction failed: %v", err)
	}
	if pubs := h.PublishedUIs(); len(pubs) != 1 || pubs[0].SurfaceID != "env1" || pubs[0].Revision != 1 {
		t.Fatalf("expected 1 published UI doc, got %+v", pubs)
	}

	if err := h.EmitHook(pluginapi.HookEvent{Name: pluginapi.EventTurnFinished, EventID: "e9", SessionID: "s1", TurnID: "t1", Outcome: pluginapi.OutcomeCompleted}); err != nil {
		t.Fatalf("EmitHook failed: %v", err)
	}
	if err := h.EmitSessionEvent(pluginapi.SessionEventBody{Event: "draft.changed", SessionID: "s1", Draft: "hello"}); err != nil {
		t.Fatalf("EmitSessionEvent failed: %v", err)
	}
	select {
	case ev := <-hookCh:
		if ev.Outcome != pluginapi.OutcomeCompleted {
			t.Fatalf("unexpected hook event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hook event")
	}
	select {
	case ev := <-sessCh:
		if ev.Draft != "hello" {
			t.Fatalf("unexpected session event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session event")
	}
}

func TestHarnessUnifiedCapabilitiesAndDraftSend(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.unified", Version: "2.0.0"})
	if err := srv.Tool("unified_caps", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		img, err := run.Model().GenerateImage(ctx, pluginsdk.ImageGenRequest{
			Prompt: "blue jay", Size: "1024x1024", Quality: "hd", Count: 1, SessionID: "s9",
		})
		if err != nil || len(img.Images) != 1 || !strings.HasPrefix(img.Images[0].Ref, "media://s9/") || img.Images[0].Mime != "image/png" {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected model.image result")
		}
		usage, err := run.Model().ScanUsage(ctx, pluginsdk.UsageScanRequest{Since: "2026-01-01T00:00:00Z", SessionID: "s9"})
		if err != nil || usage.InputTokens != 100 || usage.CacheReadTokens != 20 || usage.TotalCost <= 0 || usage.Entries != 1 || usage.Requests != 1 || len(usage.Records) != 1 {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected usage.scan result")
		}
		gitLog, err := run.Workspace().Git(ctx, pluginsdk.GitRequest{Op: "log", Limit: 5})
		if err != nil || gitLog.Branch != "main" || len(gitLog.Entries) != 1 {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected workspace.git log result")
		}
		draftRes, err := run.Sessions().Send(ctx, pluginsdk.SessionSendRequest{SessionID: "s9", Text: "hello draft", Draft: true})
		if err != nil || !draftRes.OK || !draftRes.Drafted {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected sessions.write draft result")
		}
		sendRes, err := run.Sessions().Send(ctx, pluginsdk.SessionSendRequest{SessionID: "s9", Text: "hello turn"})
		if err != nil || !sendRes.OK || sendRes.TurnID == "" || sendRes.Drafted {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected sessions.write send result")
		}
		return pluginapi.ToolResult{Content: img.Images[0].Ref}, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv, plugintest.WithAllCapabilities())
	out, err := h.CallTool("unified_caps", nil)
	if err != nil || out.Result.Content != "media://s9/img-1.png" {
		t.Fatalf("unified_caps failed: out=%+v err=%v", out, err)
	}
}

func TestHarnessUsageScanRecordsAndPagination(t *testing.T) {
	stream1, ttft1 := int64(1200), int64(310)
	missTokens, missCost, missCause := 2048, 0.012, "tools"
	sysPart, replyPart := 120.5, 80.25

	all := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "s1", CreatedAtMS: 1767225600111, Provider: "openai", Model: "gpt-5",
			InputTokens: 100, OutputTokens: 40, CostUSD: 0.15, Priced: true,
			StreamMS: &stream1, FirstTokenMS: &ttft1,
			Parts:      &pluginsdk.UsageSpendParts{System: &sysPart, OutputReply: &replyPart},
			MissTokens: &missTokens, MissCost: &missCost, MissCause: &missCause,
		},
		{
			ID: 2, SessionID: "s1", CreatedAtMS: 1767225600222, Provider: "local", Model: "ollama/qwen",
			InputTokens: 80, OutputTokens: 20, CostUSD: 0, Priced: false,
		},
		{
			ID: 3, SessionID: "s1", CreatedAtMS: 1767225600333, Provider: "openai", Model: "gpt-5",
			InputTokens: 60, OutputTokens: 10, CostUSD: 0.05, Priced: true,
		},
	}

	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.usage", Version: "2.0.0"})
	if err := srv.Tool("scan_all", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		if _, err := run.Model().ScanUsage(ctx, pluginsdk.UsageScanRequest{Limit: -1}); err == nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "expected error on negative limit")
		}
		var collected []pluginsdk.UsageSpendRecord
		cursor := ""
		for page := 0; page < 5; page++ {
			res, err := run.Model().ScanUsage(ctx, pluginsdk.UsageScanRequest{SessionID: "s1", Limit: 2, Cursor: cursor})
			if err != nil {
				return pluginapi.ToolResult{}, err
			}
			if res.Entries != 3 || res.Requests != 3 {
				return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "summary counts mismatch")
			}
			collected = append(collected, res.Records...)
			if res.NextCursor == "" {
				break
			}
			cursor = res.NextCursor
		}
		if len(collected) != 3 || collected[0].MissCause == nil || *collected[0].MissCause != "tools" ||
			collected[0].Parts == nil || collected[0].Parts.System == nil || *collected[0].Parts.System != 120.5 ||
			collected[1].Priced || collected[2].ID != 3 {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "paginated records mismatch")
		}
		return pluginapi.ToolResult{Content: "paginated-ok"}, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(pluginapi.CapUsageScan),
		plugintest.WithUsageScanHandler(func(_ context.Context, req pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			start := 0
			if req.Cursor == "p2" {
				start = 2
			}
			end := start + req.Limit
			if end > len(all) {
				end = len(all)
			}
			next := ""
			if end < len(all) {
				next = "p2"
			}
			return pluginsdk.UsageScanResult{
				InputTokens: 240, OutputTokens: 70, Requests: 3, Entries: 3, TotalCost: 0.20,
				Records: all[start:end], NextCursor: next,
			}, nil
		}),
	)
	out, err := h.CallTool("scan_all", nil)
	if err != nil || out.Result.Content != "paginated-ok" {
		t.Fatalf("scan_all failed: out=%+v err=%v", out, err)
	}
}

func TestHarnessPublishUIMountSeqRoundtrip(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.uiseq.pub", Version: "1.0.0"})

	if err := srv.OnUIMount(func(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
		if req.MountSeq == 5 {
			if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
				Event:   "mounted_auto",
				Payload: json.RawMessage(`{"seq":"auto"}`),
			}); err != nil {
				return err
			}
			return host.PublishUI(ctx, pluginapi.UIPublishBody{
				Event:    "mounted_override",
				MountSeq: 99,
				Payload:  json.RawMessage(`{"seq":"override"}`),
			})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnUIUnmount(func(_ context.Context, _ pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.OnUIRPC(func(ctx context.Context, _ pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		if err := host.PublishUI(ctx, pluginapi.UIPublishBody{
			Event:   "rpc_push",
			Payload: json.RawMessage(`{}`),
		}); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Tool("bg_push", emptyObjSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		if err := run.Host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: "panel-main",
			Event:     "bg_event",
			Payload:   json.RawMessage(`{}`),
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: "pushed"}, nil
	}); err != nil {
		t.Fatal(err)
	}

	h := plugintest.New(t, srv)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "panel-main", SlotID: "main", Kind: pluginapi.UISlotPanel, MountSeq: 5,
	}); err != nil {
		t.Fatalf("MountUI(5) failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "panel-main", Method: "push"}); err != nil {
		t.Fatalf("CallUIRPC failed: %v", err)
	}
	// 替换挂载到 seq=6 后投递陈旧 unmount(5)，后台推送仍应回填 6。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "panel-main", SlotID: "main", Kind: pluginapi.UISlotPanel, MountSeq: 6,
	}); err != nil {
		t.Fatalf("MountUI(6) failed: %v", err)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "panel-main", Reason: "replaced", MountSeq: 5}); err != nil {
		t.Fatalf("stale UnmountUI(5) failed: %v", err)
	}
	if _, err := h.CallTool("bg_push", nil); err != nil {
		t.Fatalf("CallTool bg_push(active=6) failed: %v", err)
	}
	// 匹配序号 unmount(6) 清理后，后台推送不再回填旧 mountSeq。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "panel-main", Reason: "closed", MountSeq: 6}); err != nil {
		t.Fatalf("UnmountUI(6) failed: %v", err)
	}
	if _, err := h.CallTool("bg_push", nil); err != nil {
		t.Fatalf("CallTool bg_push(cleared) failed: %v", err)
	}

	pubs := h.PublishedUIs()
	want := []struct {
		event    string
		mountSeq uint64
	}{
		{"mounted_auto", 5},
		{"mounted_override", 99},
		{"rpc_push", 5},
		{"bg_event", 6},
		{"bg_event", 0},
	}
	if len(pubs) != len(want) {
		t.Fatalf("expected %d published UIs, got %d: %+v", len(want), len(pubs), pubs)
	}
	for i, w := range want {
		if pubs[i].SurfaceID != "panel-main" || pubs[i].Event != w.event || pubs[i].MountSeq != w.mountSeq {
			t.Fatalf("pubs[%d] = {surface=%q event=%q mountSeq=%d}, want {surface=%q event=%q mountSeq=%d}",
				i, pubs[i].SurfaceID, pubs[i].Event, pubs[i].MountSeq, "panel-main", w.event, w.mountSeq)
		}
	}
}

func TestHarnessFetchProviderToken(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{
		ID:      "com.example.token-provider",
		Version: "1.0.0",
		API:     pluginapi.V2_4Range,
	})
	if err := srv.OnProvider(pluginsdk.ProviderHandlers{
		List: func(_ context.Context, _ *pluginsdk.Host) ([]pluginapi.ProviderInfo, error) {
			return []pluginapi.ProviderInfo{{ID: "p1", Name: "P1"}}, nil
		},
		Token: func(_ context.Context, req pluginapi.ProviderTokenRequest, _ *pluginsdk.Host) (pluginapi.ProviderTokenResponse, error) {
			if req.ProviderID == "empty" {
				return pluginapi.ProviderTokenResponse{}, nil
			}
			return pluginapi.ProviderTokenResponse{Token: "dyn-" + req.ProviderID, ExpiresAt: 1800000000}, nil
		},
	}); err != nil {
		t.Fatalf("OnProvider failed: %v", err)
	}

	h := plugintest.New(t, srv)
	resp, err := h.FetchProviderToken(pluginapi.ProviderTokenRequest{ProviderID: "p1", Model: "gpt-5.4"})
	if err != nil || resp.Token != "dyn-p1" || resp.ExpiresAt != 1800000000 {
		t.Fatalf("FetchProviderToken failed: resp=%+v err=%v", resp, err)
	}
	if _, err := h.FetchProviderToken(pluginapi.ProviderTokenRequest{ProviderID: "empty"}); err == nil {
		t.Fatal("expected empty token response to be rejected")
	}
}

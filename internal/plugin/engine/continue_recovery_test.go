// continue_recovery_test.go 验证外部引擎点击「继续」时的未送达用户消息补发、附件保留与防重复用户气泡边界。
package engine

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
)

func TestResolveUndeliveredContinuePayload(t *testing.T) {
	t.Run("extracts first-turn user text, images and file refs across empty error placeholder", func(t *testing.T) {
		prior := []llm.Message{
			{
				Role:        llm.RoleUser,
				DisplayText: "排查崩溃",
				Content: []llm.Content{
					{Type: "image", Path: "shot.png", MediaType: "image/png", Name: "shot.png"},
					{Type: "text", Text: "排查崩溃完整指令"},
				},
				Attachments: []llm.FileAttachment{
					{Path: "/tmp/demo/main.go", MediaType: "text/plain", Name: "main.go"},
				},
			},
			{
				Role:         llm.RoleAssistant,
				StopReason:   llm.StopError,
				ErrorMessage: "process exited before response",
			},
		}
		got, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonError, PreStart: true})
		if !ok {
			t.Fatal("expected undelivered user payload to be extracted")
		}
		if got.Text != "排查崩溃完整指令" || got.DisplayText != "排查崩溃" {
			t.Fatalf("unexpected text/displayText: %+v", got)
		}
		if len(got.Attachments) != 1 || got.Attachments[0].Path != "shot.png" {
			t.Fatalf("expected image attachment preserved, got %+v", got.Attachments)
		}
		if len(got.FileRefs) != 1 || got.FileRefs[0].Name != "main.go" {
			t.Fatalf("expected file ref preserved, got %+v", got.FileRefs)
		}
		if len(got.PriorBefore) != 0 {
			t.Fatalf("expected empty PriorBefore for first turn, got %d messages", len(got.PriorBefore))
		}
		// 缺少 TurnStop 元信息时，首轮空 StopError 占位仍可兜底补发。
		if _, okNil := ResolveUndeliveredContinuePayload(prior, nil); !okNil {
			t.Fatal("expected first-turn empty StopError fallback to succeed when prevStop is nil")
		}
	})

	t.Run("resends second-turn payload only when TurnStop proves PreStart error", func(t *testing.T) {
		prior := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一轮问题"}}},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一轮回答"}}, StopReason: llm.StopDone},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第二轮未送达"}}},
			{Role: llm.RoleAssistant, StopReason: llm.StopError, ErrorMessage: "dial failed"},
		}
		got, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonError, PreStart: true})
		if !ok {
			t.Fatal("expected second-turn pre-start error payload to be extracted")
		}
		if got.Text != "第二轮未送达" || len(got.PriorBefore) != 2 {
			t.Fatalf("unexpected payload: %+v", got)
		}
		if _, okPostStart := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonError, PreStart: false}); okPostStart {
			t.Fatal("must not resend second-turn prompt when engine already accepted/retried turn")
		}
		if _, okNil := ResolveUndeliveredContinuePayload(prior, nil); okNil {
			t.Fatal("must not blindly resend second-turn prompt without PreStart proof")
		}
	})

	t.Run("does not resend aborted or stalled turn with empty output", func(t *testing.T) {
		prior := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一轮问题"}}},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一轮回答"}}, StopReason: llm.StopDone},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "删除旧产物并重建"}}},
		}
		if _, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonAborted}); ok {
			t.Fatal("must not resend aborted turn verbatim")
		}
		if _, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonStalled}); ok {
			t.Fatal("must not resend stalled turn verbatim")
		}
	})

	t.Run("returns false when assistant already produced partial text or tools", func(t *testing.T) {
		prior := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "继续实现"}}},
			{
				Role:         llm.RoleAssistant,
				Content:      []llm.Content{{Type: "text", Text: "已经修改了一半"}},
				StopReason:   llm.StopError,
				ErrorMessage: "connection closed",
			},
		}
		if got, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonError, PreStart: true}); ok {
			t.Fatalf("must not resend user prompt when assistant has partial content, got %+v", got)
		}
	})

	t.Run("returns false when tail is tool_result-only user message", func(t *testing.T) {
		prior := []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "运行测试"}}},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "c1", Name: "bash"}}, StopReason: llm.StopToolUse},
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "c1", Result: "interrupted", IsError: true}}},
		}
		if got, ok := ResolveUndeliveredContinuePayload(prior, &session.TurnStop{Reason: session.StopReasonError, PreStart: true}); ok {
			t.Fatalf("must not treat tool_result message as undelivered user message, got %+v", got)
		}
	})
}

func TestPluginTurnEngineWarningDoesNotMarkAcceptedAndAbortedSecondTurnDoesNotResend(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	resets := &ResetTracker{}
	resets.Mark(sum.ID)

	runner := newTestRunner()
	attempt := 0
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		attempt++
		switch attempt {
		case 1:
			// 仅发出 warning 后启动前即失败：不得污染 accepted/preStartErr，ResetTracker 必须回补。
			emit(pluginapi.EngineTurnEvent{Kind: "warning", Text: "原会话已失效无法恢复，已重建新会话继续。"})
			return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "prompt rejected pre-start"}, nil
		case 2:
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "首轮完成"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		case 3:
			// 第 2 轮已送达但首包前被用户中止（0 产出）。
			return pluginapi.EngineTurnResult{StopReason: "aborted"}, nil
		case 4:
			// 第 2 轮点击继续：必须保留空文本 Continue=true，不得重发第 2 轮用户原文；本轮模拟发了 retry 后失败（非 PreStart）。
			emit(pluginapi.EngineTurnEvent{Kind: "retry", Attempt: 1, MaxAttempts: 2, Text: "重连中"})
			return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "exhausted"}, nil
		default:
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "续跑完成"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
	}

	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:  runner,
		AgentID: "eng-a",
		Model:   ModelSpec{ProviderID: "eng-a", ModelID: "model-1"},
		Deps:    Deps{Store: store},
		Resets:  resets,
	})
	baseScope := workspace.Scope{CWD: t.TempDir()}

	// 1. 发首轮消息，收到 warning 后报错：ResetTracker 应回补，且 TurnStop.PreStart=true。
	res1, _ := eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID, Text: "首轮指令", Scope: baseScope,
	}, agent.TurnCallbacks{})
	if !res1.Stop.PreStart {
		t.Fatalf("expected PreStart=true when only warning event emitted before error, got %+v", res1.Stop)
	}
	if !resets.Take(sum.ID) {
		t.Fatal("expected ResetTracker to be restored when turn failed after warning-only event")
	}

	// 2. 点击继续补发首轮指令成功。
	res2, err2 := eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID, Continue: true, Scope: baseScope,
	}, agent.TurnCallbacks{})
	if err2 != nil || res2.Stop.Reason != session.StopReasonDone {
		t.Fatalf("turn 2 expected done, got res=%+v err=%v", res2, err2)
	}

	// 3. 发第 2 轮指令，在首 token 前用户中止。
	_, _ = eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID, Text: "执行高风险迁移", Scope: baseScope,
	}, agent.TurnCallbacks{})

	// 4. 中止后点击继续：不得重发“执行高风险迁移”，必须保留空文本；且该轮发了 retry 后失败（PreStart=false）。
	res4, _ := eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID, Continue: true, Scope: baseScope,
	}, agent.TurnCallbacks{})
	if res4.Stop.PreStart {
		t.Fatalf("turn with retry progress must not mark PreStart=true, got %+v", res4.Stop)
	}

	// 5. retry 耗尽后再点继续：同样不得重发“执行高风险迁移”。
	res5, err5 := eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID, Continue: true, Scope: baseScope,
	}, agent.TurnCallbacks{})
	if err5 != nil || res5.Stop.Reason != session.StopReasonDone {
		t.Fatalf("turn 5 expected done, got res=%+v err=%v", res5, err5)
	}

	runner.mu.Lock()
	calls := slices.Clone(runner.runCalls)
	runner.mu.Unlock()
	if len(calls) != 5 {
		t.Fatalf("expected 5 runner calls, got %d", len(calls))
	}
	if calls[1].Text != "首轮指令" {
		t.Fatalf("call 2 should resend pre-start failed first turn, got %q", calls[1].Text)
	}
	if !calls[3].Continue || calls[3].Text != "" {
		t.Fatalf("call 4 after aborted second turn must keep empty Continue text, got text=%q continue=%v", calls[3].Text, calls[3].Continue)
	}
	if !calls[4].Continue || calls[4].Text != "" {
		t.Fatalf("call 5 after retry-exhausted error must keep empty Continue text, got text=%q continue=%v", calls[4].Text, calls[4].Continue)
	}
}

func TestPluginTurnEngineContinueResendsUndeliveredAndPreservesPartialContinue(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	mediaDir := t.TempDir()

	runner := newTestRunner()
	attempt := 0
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		attempt++
		switch attempt {
		case 1:
			// 首轮在未产生任何输出前即报错，模拟启动/建连失败。
			return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "cli spawn failed"}, errors.New("cli spawn failed")
		case 2:
			// 第二次点击「继续」补发首轮原消息，成功吐出半截内容后报错。
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "半截回复"})
			return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "stream broke"}, errors.New("stream broke")
		default:
			// 第三次点击「继续」时已有半截回复，必须保留空文本 Continue=true 交给插件注入核查续跑指令。
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "剩余回复"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
	}

	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:  runner,
		AgentID: "eng-a",
		Model:   ModelSpec{ProviderID: "eng-a", ModelID: "model-1"},
		Deps:    Deps{Store: store},
		Resets:  &ResetTracker{},
	})

	baseScope := workspace.Scope{CWD: t.TempDir()}

	// 1. 首轮发送带图片与文件引用的消息，但启动即报错。
	_, _ = eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID:   sum.ID,
		Text:        "帮我看这张截图和文件",
		DisplayText: "帮我看这张截图和文件",
		Attachments: []llm.Content{{Type: "image", Path: "err.png", MediaType: "image/png", Name: "err.png"}},
		FileRefs:    []llm.FileAttachment{{Path: filepath.Join(baseScope.CWD, "a.go"), MediaType: "text/plain", Name: "a.go"}},
		Options:     llm.StreamOptions{MediaDir: mediaDir},
		Scope:       baseScope,
	}, agent.TurnCallbacks{})

	// 2. 点击「继续」（Continue=true, Text=""）：必须自动补发原消息与附件，且不追加重复用户气泡。
	_, _ = eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID,
		Continue:  true,
		Options:   llm.StreamOptions{MediaDir: mediaDir},
		Scope:     baseScope,
	}, agent.TurnCallbacks{})

	// 3. 上一轮已产出半截回复后再次点击「继续」：不得重发原用户消息，保持 Text="" + Continue=true。
	res3, err3 := eng.RunTurn(ctx, nil, agent.TurnRequest{
		SessionID: sum.ID,
		Continue:  true,
		Options:   llm.StreamOptions{MediaDir: mediaDir},
		Scope:     baseScope,
	}, agent.TurnCallbacks{})
	if err3 != nil || res3.Stop.Reason != session.StopReasonDone {
		t.Fatalf("turn 3 expected done, got res=%+v err=%v", res3, err3)
	}

	runner.mu.Lock()
	calls := slices.Clone(runner.runCalls)
	runner.mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("expected 3 runner calls, got %d", len(calls))
	}

	// 验证第 2 次调用：补发了首轮原文本和 2 个附件，且 Briefing 为空不重复。
	c2 := calls[1]
	if !c2.Continue {
		t.Fatalf("call 2 expected Continue=true")
	}
	if c2.Text != "帮我看这张截图和文件" {
		t.Fatalf("call 2 expected resent original user text, got %q", c2.Text)
	}
	if len(c2.Attachments) != 2 {
		t.Fatalf("call 2 expected 2 resent attachments (image + file ref), got %+v", c2.Attachments)
	}
	if c2.Briefing != "" {
		t.Fatalf("call 2 expected empty briefing for first-turn resend, got %q", c2.Briefing)
	}

	// 验证第 3 次调用：因第 2 轮已吐出半截回复，点继续保持空文本交给 ACP 插件补核查续跑指令，且携带历史 Briefing。
	c3 := calls[2]
	if !c3.Continue || c3.Text != "" || len(c3.Attachments) != 0 {
		t.Fatalf("call 3 expected empty-text continue without resending user message, got text=%q atts=%d continue=%v", c3.Text, len(c3.Attachments), c3.Continue)
	}
	if c3.Briefing == "" {
		t.Fatalf("call 3 expected non-empty briefing carrying prior partial reply")
	}

	// 验证 SQLite 里只有 1 条用户消息（绝不因点击继续画出重复用户气泡）。
	msgs, err := store.Messages(ctx, sum.ID)
	if err != nil {
		t.Fatalf("read messages: %v", err)
	}
	userCount := 0
	for _, m := range msgs {
		if m.Role == llm.RoleUser && !m.IsToolResultOnly() {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("expected exactly 1 persisted user bubble, got %d (msgs=%d)", userCount, len(msgs))
	}
}

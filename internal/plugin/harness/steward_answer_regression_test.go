// steward_answer_regression_test.go 回归审批与人工问答的可信代答来源跨工具执行、SQLite 和回放传递。
package harness

import (
	"context"
	"encoding/json"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
)

func TestStewardAnswerSourcePersistsWithToolResult(t *testing.T) {
	for _, kind := range []string{"approval", "question"} {
		t.Run(kind, func(t *testing.T) {
			store, summary := openStore(t)
			registry := agent.NewRegistry()
			registry.RegisterTool(&wave4bStubTool{name: "answer", readOnly: true, execFn: func(ctx context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
				if kind == "approval" {
					if _, err := tc.ApproveDecision(ctx, agent.ApprovalRequest{Title: "synthetic approval"}); err != nil {
						t.Error(err)
					}
				} else {
					if _, err := tc.AskHuman(ctx, workflow.HumanRequest{Kind: workflow.HumanKindQuestion, Title: "synthetic question"}); err != nil {
						t.Error(err)
					}
				}
				return agent.ToolOutput{Content: "answered"}
			}})
			kernel := agent.NewKernel(store, registry)
			model := &wave4bScriptedModel{replies: []llm.Message{
				{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{{Type: "tool_use", ID: "answer-1", Name: "answer", Input: json.RawMessage(`{}`)}}},
				{Role: llm.RoleAssistant, StopReason: llm.StopDone, Content: []llm.Content{{Type: "text", Text: "done"}}},
			}}
			_, err := NewDefaultHarness(kernel).RunTurn(context.Background(), model, agent.TurnRequest{SessionID: summary.ID, Text: "test", Approver: func(_ context.Context, request agent.ApprovalRequest) (agent.ApprovalDecision, error) {
				request.RecordAnswerer("com.example.fixture")
				return agent.DecisionAllowOnce, nil
			}, HumanRequester: func(context.Context, workflow.HumanRequest) (workflow.HumanResponse, error) {
				return workflow.HumanResponse{AnsweredBy: "com.example.fixture", Payload: json.RawMessage(`{"answer":"ok"}`)}, nil
			}}, agent.TurnCallbacks{})
			if err != nil {
				t.Fatal(err)
			}
			records, err := store.Records(context.Background(), summary.ID)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, record := range records {
				for _, result := range record.Message.ToolResults() {
					if result.ToolUseID == "answer-1" {
						found = true
						if result.AnsweredBy != "com.example.fixture" {
							t.Fatalf("代答来源未落盘 %+v", result)
						}
					}
				}
			}
			if !found {
				t.Fatal("没有工具结果")
			}
		})
	}
}

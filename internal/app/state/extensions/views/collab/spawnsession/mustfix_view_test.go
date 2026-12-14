// mustfix_view_test.go 覆盖 Stage 3.5 修复的视图层核心回归：inherited 优先于 started、
// floatCardTransition 使用 EasePlumeOut、模型能力与思考档位联动及 *string 重置、
// 以及 composer_view 对 running/waiting 子会话与宿主 HandedOffStrip 的去重。
package spawnsession

import (
	"encoding/json"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestResolveEffectiveProposalStatusInheritedBeforeStarted(t *testing.T) {
	det := spawnToolDetails{
		ProposalID:       "prop-1",
		OriginSessionID:  "sess-origin",
		StartedSessionID: "sess-child",
		Status:           statusStarted,
		CreatedAt:        time.Now().UnixMilli(),
	}
	now := time.Now()
	if got := resolveEffectiveProposalStatus(det, "sess-forked", now); got != statusInherited {
		t.Fatalf("跨会话查看已有 StartedSessionID 的提案时必须优先返回 inherited，got=%q", got)
	}
	if got := resolveEffectiveProposalStatus(det, "sess-origin", now); got != statusStarted {
		t.Fatalf("来源会话查看已启动提案应返回 started，got=%q", got)
	}
}

func TestFloatCardTransitionUsesEasePlumeOutAndReducedSkips(t *testing.T) {
	spec := floatCardTransition(false)
	if spec.Transition.Animation.Ease == nil {
		t.Fatal("浮卡入场曲线不应为空")
	}
	for _, sample := range []float32{0.2, 0.5, 0.8} {
		if got, want := spec.Transition.Animation.Ease(sample), theme.EasePlumeOut(sample); got != want {
			t.Fatalf("浮卡入场曲线在 t=%v 不匹配 theme.EasePlumeOut：got=%v want=%v", sample, got, want)
		}
	}
	if spec.Transition.Animation.Duration != floatCardEnterDuration {
		t.Fatalf("浮卡入场时长不符：got=%v want=%v", spec.Transition.Animation.Duration, floatCardEnterDuration)
	}
	reduced := floatCardTransition(true)
	if reduced.Transition.Animation.Duration >= 0 || reduced.Transition.ExitDuration >= 0 {
		t.Fatalf("reduced-motion 必须使用负时长瞬切，got=%+v", reduced.Transition)
	}
}

func TestThinkingEffortLinksToModelCapabilitiesAndResetsEmptyString(t *testing.T) {
	var calls []recordedRPC
	var lastPickerOpts ModelPickerOptions
	nowMs := time.Now().UnixMilli()

	v := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin",
			CallID:    "call-model-link",
			ToolName:  toolSpawnSession,
			Done:      true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID:      "call-model-link",
				Initiation:      "own_initiative",
				Title:           "Model Linkage Task",
				Summary:         "Verify thinking effort linkage",
				Prompt:          "do work",
				OriginSessionID: "sess-origin",
				CreatedAt:       nowMs,
				Status:          statusPending,
				Model:           "claude-opus",
				ThinkingEffort:  "high",
			}),
		}),
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	deps := Deps{
		ModelPicker: func(opts ModelPickerOptions) {
			lastPickerOpts = opts
			ui.Text("picker:" + opts.Selected).Key("mock-model-picker")
		},
		ResolveThinking: func(_ string, modelID string) ModelThinkingInfo {
			if modelID == "gpt-no-think" {
				return ModelThinkingInfo{SupportsThinking: false}
			}
			return ModelThinkingInfo{
				SupportsThinking: true,
				DefaultEffort:    "medium",
				Options: []ThinkingOption{
					{ID: "low", Label: "低"},
					{ID: "medium", Label: "中", IsDefault: true},
					{ID: "high", Label: "高"},
				},
			}
		},
	}

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildToolCard(v, deps)
		})
	}, 640, 320)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	if lastPickerOpts.OnSelect == nil {
		t.Fatal("ModelPicker 必须收到非空 OnSelect 回调")
	}

	// 1. 切换到不支持思考的模型：自动清空思考档位并向后端发送显式空字符串 *string。
	lastPickerOpts.OnSelect("gpt-no-think")
	tt.Frame()
	if len(calls) == 0 {
		t.Fatal("切换模型后期望触发 proposal.update_options")
	}
	var meta cardActionMeta
	if err := json.Unmarshal(calls[len(calls)-1].args, &meta); err != nil {
		t.Fatalf("unmarshal update_options args: %v", err)
	}
	if meta.Model == nil || *meta.Model != "gpt-no-think" {
		t.Fatalf("期望 model=gpt-no-think，got=%v", meta.Model)
	}
	if meta.ThinkingEffort == nil || *meta.ThinkingEffort != "" {
		t.Fatalf("不支持思考的模型必须显式重置 thinkingEffort=\"\"，got=%v", meta.ThinkingEffort)
	}

	// 2. 重置回默认模型（""）：同样必须显式发送 *string("") 而非省略字段。
	lastPickerOpts.OnSelect("")
	tt.Frame()
	var resetMeta cardActionMeta
	if err := json.Unmarshal(calls[len(calls)-1].args, &resetMeta); err != nil {
		t.Fatalf("unmarshal reset args: %v", err)
	}
	if resetMeta.Model == nil || *resetMeta.Model != "" {
		t.Fatalf("重置回默认模型必须显式传空字符串 *string，got=%v", resetMeta.Model)
	}
	assertCleanReactive(t, tt)
}

func TestComposerDeduplicatesActiveChildrenCoveredByHandedOffStrip(t *testing.T) {
	in := []spawnLinkPayload{
		{ChildSessionID: "c-run", Title: "Running Child", Status: "running"},
		{ChildSessionID: "c-wait", Title: "Waiting Child", Status: "waiting"},
		{ChildSessionID: "c-done", Title: "Done Child", Status: "done"},
		{ChildSessionID: "c-fail", Title: "Failed Child", Status: "failed"},
	}
	got := collectVisibleChildren("sess-origin", spawnLinkPayload{}, in)
	if len(got) != 2 || got[0].ChildSessionID != "c-done" || got[1].ChildSessionID != "c-fail" {
		t.Fatalf("composer 关联条必须过滤 running/waiting 避免与宿主 HandedOffStrip 双条叠现，got=%+v", got)
	}
}

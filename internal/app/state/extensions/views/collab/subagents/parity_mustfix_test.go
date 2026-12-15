// parity_mustfix_test.go 回归验证四维全量核查补齐的 V12/V13/V14 前端原生视图能力：
// V14 宿主实时 SettingsCatalog 合并、ModelPickerOptions 透传与 OnChildOverlayChange、确认删除文案；
// V12 ChildLiveMeta 运行态融合、空态 BuildChild 外壳、Queued 文案、0 次调用、isIncomplete 与 OnSelectedTask；
// V13 任务卡错误降级行、审批等待表情、同角色 RoleSlot 色偏移，以及 BuildDelivery 单条/多条/非子智能体回退。
package subagents

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/tokens/theme"
)

func TestSettingsCatalogMergeModelPickerOptionsAndChildOverlay(t *testing.T) {
	be := newSettingsTestBackend()
	v := be.newView(settingsInitialContext{})

	var capturedOpts []ModelPickerOptions
	var overlayHistory []bool
	var triggerOpenChange func(bool)

	deps := Deps{
		SettingsCatalog: func() SettingsCatalog {
			return SettingsCatalog{
				ActiveSessionID: "sess-1",
				ActiveCWD:       "/ws/live-project",
				Projects: []SettingsProjectOption{
					{ID: "p1", Name: "LiveProject", Path: "/ws/live-project"},
				},
				Models: []SettingsModelOption{
					{
						ID:               "anthropic/claude-sonnet",
						ModelID:          "claude-sonnet",
						Name:             "Claude Sonnet",
						Provider:         "Anthropic",
						ProviderID:       "anthropic",
						SupportsThinking: true,
						ThinkingOptions: []SettingsThinkingOption{
							{ID: "off", Label: "关闭"},
							{ID: "high", Label: "高", IsDefault: true},
							{ID: "ultra", Label: "极致"},
						},
					},
					{
						ID:               "openai/gpt-4o-mini",
						ModelID:          "gpt-4o-mini",
						Name:             "GPT-4o Mini",
						Provider:         "OpenAI",
						ProviderID:       "openai",
						SupportsThinking: false,
					},
				},
				DefaultModel:    "anthropic/claude-sonnet",
				DefaultThinking: "high",
				Tools: []SettingsToolOption{
					{Name: "read", Kind: "view", ReadOnly: true},
					{Name: "deploy", Kind: "command", ReadOnly: false},
				},
			}
		},
		ModelPicker: func(opts ModelPickerOptions) {
			capturedOpts = append(capturedOpts, opts)
			if opts.Key == "subagents-model-general" {
				triggerOpenChange = opts.OnOpenChange
			}
			action.Button(action.ButtonSpec{
				Key:   opts.Key,
				Label: func() string { return opts.Key },
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					if opts.OnBeforeOpen != nil {
						opts.OnBeforeOpen()
					}
					if opts.OnSelect != nil {
						opts.OnSelect("openai/gpt-4o-mini")
					}
				},
			})
		},
		OnChildOverlayChange: func(open bool) {
			overlayHistory = append(overlayHistory, open)
		},
	}

	darkSig := ui.NewSignal(false)
	tester := newSettingsViewTester(t, v, deps, darkSig)
	tester.Frame()
	tester.Frame()

	// 1. 验证 ModelPickerOptions 传递 Compact=true, Width=168 与 FollowDefaultLabel/Hint。
	if len(capturedOpts) == 0 {
		t.Fatal("expected ModelPicker called with ModelPickerOptions")
	}
	var genOpt *ModelPickerOptions
	for i := range capturedOpts {
		if capturedOpts[i].Key == "subagents-model-general" {
			genOpt = &capturedOpts[i]
			break
		}
	}
	if genOpt == nil || !genOpt.Compact || genOpt.Width != 168 {
		t.Fatalf("expected Compact=true Width=168 on general ModelPickerOptions, got %+v", genOpt)
	}
	if genOpt.FollowDefaultHint == nil || genOpt.FollowDefaultHint() != "Claude Sonnet" {
		t.Fatalf("expected FollowDefaultHint to reflect live catalog DefaultModel, got %q", func() string {
			if genOpt.FollowDefaultHint == nil {
				return ""
			}
			return genOpt.FollowDefaultHint()
		}())
	}

	// 2. 验证宿主模型弹层与编辑器弹层开关都会驱动 OnChildOverlayChange(true/false)。
	if triggerOpenChange == nil {
		t.Fatal("expected OnOpenChange callback captured")
	}
	triggerOpenChange(true)
	triggerOpenChange(false)
	if len(overlayHistory) < 2 || !overlayHistory[0] || overlayHistory[1] {
		t.Fatalf("expected OnChildOverlayChange [true, false], got %v", overlayHistory)
	}

	// 3. 验证打开编辑器触发 OnChildOverlayChange(true)。
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click New failed: %v", err)
	}
	tester.Frame()
	if overlayHistory[len(overlayHistory)-1] != true {
		t.Fatalf("expected OnChildOverlayChange(true) when editor opens, got %v", overlayHistory)
	}
}

func TestPanelChildLiveMetaEmptyShellQueuedLabelZeroCallsAndOnSelectedTask(t *testing.T) {
	// 1. 空态必须优先委托 deps.BuildChild("", ChildPaneConfig{ComposerDisabled: true, EmptySlot: ...})。
	darkSig := ui.NewSignal(false)
	hEmpty := newPanelTestHarness()
	depsEmpty := hEmpty.deps()
	var selectedCalls [][2]string
	depsEmpty.OnSelectedTask = func(parentID, taskID string) {
		selectedCalls = append(selectedCalls, [2]string{parentID, taskID})
	}
	ttEmpty := mountPanelTester(t, hEmpty.view("parent-empty", nil, nil), depsEmpty, 480, 640, darkSig, nil)
	if len(hEmpty.builtIDs) == 0 || hEmpty.builtIDs[0] != "" || !hEmpty.lastChildCfg.ComposerDisabled || hEmpty.lastChildCfg.EmptySlot == nil {
		t.Fatalf("empty panel must delegate to BuildChild(\"\", ComposerDisabled=true, EmptySlot!=nil), got builtIDs=%v cfg=%+v", hEmpty.builtIDs, hEmpty.lastChildCfg)
	}
	if !ttEmpty.HasText("还没有派出子 Agent") {
		t.Fatalf("expected empty slot rendered inside BuildChild shell; texts=%q", ttEmpty.Texts())
	}

	// 2. 验证 ChildLiveMeta 融合（重连中 / 审批等待 / writing -> mascot.StateWriting）与 OnSelectedTask。
	h := newPanelTestHarness()
	liveMeta := ChildLiveMeta{Reconnecting: true}
	deps := h.deps()
	deps.ChildLiveMeta = func(childSessionID string) ChildLiveMeta {
		if childSessionID == "child-live-1" {
			return liveMeta
		}
		return ChildLiveMeta{}
	}
	deps.OnSelectedTask = func(parentID, taskID string) {
		selectedCalls = append(selectedCalls, [2]string{parentID, taskID})
	}

	nowMs := time.Now().UnixMilli()
	initPayload := map[string]any{
		"parentSessionId": "parent-live",
		"taskId":          "sa-live-1",
		"sessionId":       "child-live-1",
		"title":           "Check service",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateRunning,
		"tasks": []pluginapi.CollabTaskSnapshot{{
			ID:              "sa-live-1",
			ParentSessionID: "parent-live",
			ChildSessionID:  "child-live-1",
			Agent:           "explore",
			Description:     "Check service",
			State:           pluginapi.CollabTaskStateRunning,
			StartedAt:       nowMs - 5000,
			ToolCallCount:   0,
		}},
	}
	tt := mountPanelTester(t, h.view("parent-live", initPayload, nil), deps, 480, 640, darkSig, nil)
	if !tt.HasText("重连中") {
		t.Fatalf("expected Reconnecting badge from ChildLiveMeta, texts=%q", tt.Texts())
	}
	if !tt.HasText("0 次调用") {
		t.Fatalf("expected non-queued task to display 0 次调用, texts=%q", tt.Texts())
	}
	foundSel := false
	for _, call := range selectedCalls {
		if call[0] == "parent-live" && call[1] == "sa-live-1" {
			foundSel = true
			break
		}
	}
	if !foundSel {
		t.Fatalf("expected OnSelectedTask(parent-live, sa-live-1) called, got %v", selectedCalls)
	}

	// 3. 验证 Queued 文案与 AvatarMoodForTask(Queued) == AvatarMoodWaiting。
	if got := taskStateLabel(pluginapi.CollabTaskStateQueued); got != "排队中" {
		t.Fatalf("expected queued label \"排队中\", got %q", got)
	}
	if mood := AvatarMoodForTask(pluginapi.CollabTaskStateQueued, false); mood != display.AvatarMoodWaiting {
		t.Fatalf("expected AvatarMoodWaiting for queued task, got %v", mood)
	}
	if st := MascotStateForTask(pluginapi.CollabTaskStateRunning, string(mascot.StateWriting), false, ""); st != mascot.StateWriting {
		t.Fatalf("expected mascot.StateWriting when liveMeta.Writing hint is set, got %v", st)
	}

	// 4. 验证 isIncomplete 对任意非 done/completed StopReason 返回 true。
	if !(panelTaskDetail{CollabTaskSnapshot: pluginapi.CollabTaskSnapshot{State: pluginapi.CollabTaskStateDone, StopReason: "salvage_exhausted"}}).isIncomplete() {
		t.Fatal("expected salvage_exhausted treated as incomplete")
	}
	if (panelTaskDetail{CollabTaskSnapshot: pluginapi.CollabTaskSnapshot{State: pluginapi.CollabTaskStateDone, StopReason: "done"}}).isIncomplete() {
		t.Fatal("expected done not treated as incomplete")
	}
}

func TestTaskCardFallbackErrorAndDeliveryRowModes(t *testing.T) {
	darkSig := ui.NewSignal(false)

	// 1. V13 任务卡派发前报错（IsError=true, TaskID=""）降级为不可点击单行错误提示。
	hErr := newTaskCardTestHarness()
	vErr := hErr.view("surf-err", "parent-1", map[string]any{
		"toolName": "task",
		"isError":  true,
		"result":   "unknown subagent role \"ghost\"",
	})
	ttErr := mountTaskCardTester(t, vErr, hErr.deps(), darkSig, nil)
	if !ttErr.HasText("task") || !ttErr.HasText("unknown subagent role") {
		t.Fatalf("expected fallback error row with tool name and error text; texts=%q", ttErr.Texts())
	}

	// 2. V13 投递行：单条子智能体回报 + 点击触发 subagents.select_task。
	hDeliv := newTaskCardTestHarness()
	vSingle := hDeliv.view("surf-deliv-1", "parent-d1", map[string]any{
		"sessionId":    "parent-d1",
		"deliveryKind": "subagent",
		"details": map[string]any{
			"reports": []map[string]any{
				{"taskId": "sa-d1", "sessionId": "child-d1", "agent": "review", "description": "Audit diff", "status": "done"},
			},
		},
	})
	ttSingle := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		BuildDelivery(vSingle, hDeliv.deps())
	}, 460, 80)
	ttSingle.SetLocale("zh-Hans")
	ttSingle.Frame()
	if !ttSingle.HasText("消息来自 @review") || !ttSingle.HasText("Audit diff") {
		t.Fatalf("expected legacy single delivery row with '消息来自 @review' & description; texts=%q", ttSingle.Texts())
	}
	if err := ttSingle.Click("Audit diff（@review）— 已完成"); err != nil {
		t.Fatalf("click single delivery row failed: %v", err)
	}
	if len(hDeliv.calls) != 1 || hDeliv.calls[0].method != rpcSubagentsSelectTask || hDeliv.calls[0].args["taskId"] != "sa-d1" {
		t.Fatalf("expected click to invoke subagents.select_task(sa-d1), got %+v", hDeliv.calls)
	}

	// 3. V13 投递行：多条批量回报（含 1 项失败）+ XML 载荷解析 + 非子智能体通用回退。
	hMulti := newTaskCardTestHarness()
	vMulti := hMulti.view("surf-deliv-2", "parent-d2", map[string]any{
		"sessionId":    "parent-d2",
		"deliveryKind": "subagent",
		"body": `<subagent_result id="sa-m1" agent="explore" status="done">ok</subagent_result>
<subagent_result id="sa-m2" agent="verify" status="failed">err</subagent_result>`,
	})
	ttMulti := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		BuildDelivery(vMulti, hMulti.deps())
	}, 460, 80)
	ttMulti.SetLocale("zh-Hans")
	ttMulti.Frame()
	if !ttMulti.HasText("消息来自 2 个子 Agent") || !ttMulti.HasText("@explore · @verify") || !ttMulti.HasText("1 个出错") {
		t.Fatalf("expected legacy multi delivery row with role list & failed badge; texts=%q", ttMulti.Texts())
	}

	hGen := newTaskCardTestHarness()
	vGen := hGen.view("surf-deliv-gen", "parent-d3", map[string]any{
		"sessionId":    "parent-d3",
		"deliveryKind": "background_job",
		"summary":      "Build completed",
	})
	ttGen := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		BuildDelivery(vGen, hGen.deps())
	}, 460, 80)
	ttGen.SetLocale("zh-Hans")
	ttGen.Frame()
	if !ttGen.HasText("Build completed") || strings.Contains(strings.Join(ttGen.Texts(), " "), "子 Agent") {
		t.Fatalf("expected generic non-subagent delivery fallback; texts=%q", ttGen.Texts())
	}

	// 验证 Parallel RoleSlot 头像着色偏移。
	av0 := display.DistinctAvatarVariant(display.HashedAvatar("explore", nil), 0)
	av1 := display.DistinctAvatarVariant(display.HashedAvatar("explore", nil), 1)
	if av0.Shape != av1.Shape || av0.Color == av1.Color {
		t.Fatalf("expected parallel RoleSlot to preserve shape and shift color: av0=%+v av1=%+v", av0, av1)
	}
	_ = json.RawMessage(nil)
}

func TestBuildDeliveryParsesDescriptionLineFromSubagentResultBody(t *testing.T) {
	darkSig := ui.NewSignal(false)
	h := newTaskCardTestHarness()
	legacyBody := "<subagent_result id=\"sa-hist-1\" agent=\"explore\" status=\"done\">\n" +
		"Description: 梳理 shell 装配与 state 状态内核\n" +
		"shell 是唯一装配主壳。\n" +
		"</subagent_result>"
	v := h.view("surf-deliv-hist", "parent-hist", map[string]any{
		"sessionId":     "parent-hist",
		"sourceSession": "child-hist-1",
		"toolCallId":    "sa-hist-1",
		"body":          legacyBody,
	})
	tt := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		BuildDelivery(v, h.deps())
	}, 520, 80)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText("消息来自 @explore") || !tt.HasText("梳理 shell 装配与 state 状态内核") {
		t.Fatalf("历史 <subagent_result> 正文中的 Description 行应直接展示在投递行，texts=%q", tt.Texts())
	}
	if err := tt.Click("梳理 shell 装配与 state 状态内核（@explore）— 已完成"); err != nil {
		t.Fatalf("点击历史子智能体投递行失败：%v", err)
	}
	if len(h.calls) != 1 || h.calls[0].method != rpcSubagentsSelectTask || h.calls[0].args["taskId"] != "sa-hist-1" {
		t.Fatalf("点击投递行应打开对应子任务 sa-hist-1，实际=%+v", h.calls)
	}

	// 验证零重建英文热切与单条失败红字。
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Message from @explore") || !tt.HasText("梳理 shell 装配与 state 状态内核") {
		t.Fatalf("切换英文后应渲染 'Message from @explore'，texts=%q", tt.Texts())
	}
	if unt := tt.Untracked(); len(unt) > 0 {
		t.Fatalf("unexpected untracked reads: %v", unt)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("unexpected static effects: %v", st)
	}

	hFail := newTaskCardTestHarness()
	vFail := hFail.view("surf-deliv-fail", "parent-hist", map[string]any{
		"sessionId": "parent-hist",
		"body":      "<subagent_result id=\"sa-fail-1\" agent=\"verify\" status=\"failed\">\nDescription: 运行验证\nboom\n</subagent_result>",
	})
	ttFail := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		BuildDelivery(vFail, hFail.deps())
	}, 520, 80)
	ttFail.SetLocale("zh-Hans")
	ttFail.Frame()
	if !ttFail.HasText("消息来自 @verify") || !ttFail.HasText("运行验证") || !ttFail.HasText("出错") {
		t.Fatalf("单条失败投递行应独立展示「出错」，texts=%q", ttFail.Texts())
	}

	batchRaw, _ := json.Marshal(map[string]any{
		"sessionId": "parent-hist",
		"body": "<subagent_result id=\"sa-b1\" agent=\"explore\" status=\"done\">\nDescription: 任务甲\n正文甲\n</subagent_result>\n" +
			"<subagent_result id=\"sa-b2\" agent=\"review\" status=\"failed\">\nDescription: 任务乙\n正文乙\n</subagent_result>",
	})
	snap := ParseDeliveryRowContext(batchRaw, "parent-hist")
	if len(snap.Entries) != 2 || snap.Entries[0].Description != "任务甲" || snap.Entries[1].Description != "任务乙" {
		t.Fatalf("批量 <subagent_result> 应逐块解析各自 Description 行，got=%+v", snap.Entries)
	}
}

// composer_engine_pr3_test.go 验证上下文 1M 实时窗口优先计量与外部引擎 `/` 斜杠命令补全过滤。
package composer

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestContextUsagePrefersEstimateWindowTokens(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Models: []state.ComposerModel{
			{
				Id: "eng-vendor-coder/pro", ProviderID: "eng-vendor-coder", ModelID: "pro", Name: "Pro",
				ContextTokens: 200000, AgentID: "coder", PluginID: "com.vendor.coder",
				EngineCaps: pluginapi.EngineCapabilities{ContextEstimate: true},
			},
		},
		ModelIdx: 0,
		Views: map[string]*state.SessionView{
			"s1": {
				Id: "s1",
				Messages: []*state.ChatMessage{
					{Mine: true, Text: "hello"},
					{Mine: false, Done: true, Usage: &llm.Usage{Input: 400000, Output: 124288, Total: 524288}},
				},
				ContextEstimate: &session.ContextEstimate{
					Messages:     524288,
					WindowTokens: 1048576,
				},
			},
		},
	}

	info, ok := ContextUsageForSession(a, nil, "s1")
	if !ok {
		t.Fatal("有实时 WindowTokens 时应正常计算上下文用量")
	}
	if info.WindowTotal != 1048576 {
		t.Fatalf("应优先采用 ContextEstimate.WindowTokens=1048576，got=%d", info.WindowTotal)
	}
	if math.Abs(info.Ratio-0.5) > 1e-6 {
		t.Fatalf("524288/1048576 占比应为 0.5，got=%.6f", info.Ratio)
	}

	// 模型自身未声明 ContextTokens 时，只要 WindowTokens > 0 仍可展示。
	a.Models[0].ContextTokens = 0
	info2, ok := ContextUsageForSession(a, nil, "s1")
	if !ok || info2.WindowTotal != 1048576 {
		t.Fatalf("model.ContextTokens=0 但 WindowTokens>0 时应继续展示，ok=%v info=%+v", ok, info2)
	}

	// 两者皆 <= 0 时隐藏上下文用量。
	a.Views["s1"].ContextEstimate.WindowTokens = 0
	if _, ok := ContextUsageForSession(a, nil, "s1"); ok {
		t.Fatal("model.ContextTokens<=0 且 WindowTokens<=0 时必须隐藏上下文用量")
	}

	// WindowTokens 为 0 且模型声明了窗口时回退至模型窗口。
	a.Models[0].ContextTokens = 200000
	info3, ok := ContextUsageForSession(a, nil, "s1")
	if !ok || info3.WindowTotal != 200000 {
		t.Fatalf("WindowTokens=0 时应回退 model.ContextTokens=200000，ok=%v info=%+v", ok, info3)
	}
}

func TestContextUsagePluginEngineUsesEstimateInsteadOfCumulativeUsage(t *testing.T) {
	estAt := time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC)
	a := &state.App{
		CurrentID: "s-codex",
		Models: []state.ComposerModel{
			{
				Id: "eng-com-plumeai-codex-codex/gpt-6.2-sol", ProviderID: "eng-com-plumeai-codex-codex",
				ModelID: "gpt-6.2-sol", Name: "GPT-6.2-Sol", ContextTokens: 0,
				AgentID: "codex", PluginID: "com.plumeai.codex",
				EngineCaps: pluginapi.EngineCapabilities{ContextEstimate: true},
			},
		},
		ModelIdx: 0,
		Views: map[string]*state.SessionView{
			"s-codex": {
				Id: "s-codex",
				Messages: []*state.ChatMessage{
					{Mine: true, Text: "梳理架构", CreatedAt: estAt.Add(-10 * time.Second)},
					{
						Mine: false, Done: true, CreatedAt: estAt, FinishedAt: estAt.Add(time.Second),
						// 模拟 Codex 多步工具调用后的整轮累计消耗（远大于单次窗口上限 380K）。
						Usage: &llm.Usage{Input: 85928, Output: 3937, CacheRead: 508928, Total: 598793},
					},
				},
				ContextEstimate: &session.ContextEstimate{
					Messages:     87917,
					WindowTokens: 380000,
					At:           estAt.UnixMilli(),
				},
			},
		},
	}

	info, ok := ContextUsageForSession(a, nil, "s-codex")
	if !ok {
		t.Fatal("外部引擎有实时 ContextEstimate 时应正常展示上下文用量")
	}
	if info.UsedTokens != 87917 || info.WindowTotal != 380000 {
		t.Fatalf("外部引擎应使用单步实时水位 87917/380000 而非整轮累计 598793，got=%d/%d", info.UsedTokens, info.WindowTotal)
	}
	wantRatio := 87917.0 / 380000.0
	if math.Abs(info.Ratio-wantRatio) > 1e-6 {
		t.Fatalf("占比应为 %.6f，got=%.6f", wantRatio, info.Ratio)
	}
	if !info.Measured || info.CacheRead != 508928 || info.Input != 85928 {
		t.Fatalf("应保留 Measured 与本轮缓存命中统计，got=%+v", info)
	}

	// 新发用户消息（晚于 estAt）应作为增量叠加，而早于 estAt 的消息绝不重复计入。
	a.Views["s-codex"].Messages = append(a.Views["s-codex"].Messages,
		&state.ChatMessage{Mine: true, Text: "already included", CreatedAt: estAt.Add(-time.Second)},
		&state.ChatMessage{Mine: true, Text: "follow-up question after estimate", CreatedAt: estAt.Add(5 * time.Second)},
	)
	infoDelta, ok := ContextUsageForSession(a, nil, "s-codex")
	if !ok || infoDelta.UsedTokens <= 87917 || infoDelta.UsedTokens >= 90000 {
		t.Fatalf("晚于 estAt 的追加消息应累加小幅增量，got=%d", infoDelta.UsedTokens)
	}

	// 若外部引擎未提供 ContextEstimate.Messages，回退采用 lastUsage.Total。
	a.Views["s-codex"].Messages = a.Views["s-codex"].Messages[:2]
	a.Views["s-codex"].ContextEstimate.Messages = 0
	infoFallback, ok := ContextUsageForSession(a, nil, "s-codex")
	if !ok || infoFallback.UsedTokens != 598793 {
		t.Fatalf("ContextEstimate.Messages=0 时应回退 lastUsage.Total=598793，got=%d ok=%v", infoFallback.UsedTokens, ok)
	}
}

func TestContextUsageUsesTargetAPIModelWindowOnSwitch(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Models: []state.ComposerModel{
			{
				Id: "eng-vendor-coder/pro", ProviderID: "eng-vendor-coder", ModelID: "pro", Name: "Pro",
				ContextTokens: 200000, AgentID: "coder", PluginID: "com.vendor.coder",
				EngineCaps: pluginapi.EngineCapabilities{ContextEstimate: true},
			},
			{Id: "openai/gpt-mini", ProviderID: "openai", ModelID: "gpt-mini", Name: "GPT Mini", ContextTokens: 128000},
			{Id: "custom/unknown", ProviderID: "custom", ModelID: "unknown", Name: "Unknown", ContextTokens: 0},
		},
		ModelIdx: 1, // 切回 128K 普通 API 模型
		Views: map[string]*state.SessionView{
			"s1": {
				Id: "s1",
				Messages: []*state.ChatMessage{
					{Mine: true, Text: "hello"},
					{Mine: false, Done: true, Usage: &llm.Usage{Input: 50000, Output: 14000, Total: 64000}},
				},
				ContextEstimate: &session.ContextEstimate{
					Messages:     64000,
					WindowTokens: 1048576, // 上一轮外部引擎留下的 1M 窗口估算
				},
			},
		},
	}

	info, ok := ContextUsageForSession(a, nil, "s1")
	if !ok {
		t.Fatal("切回普通 API 模型时应正常计算上下文用量")
	}
	if info.WindowTotal != 128000 {
		t.Fatalf("切回小窗口普通 API 模型时应立即采用目标模型窗口 128000，got=%d", info.WindowTotal)
	}
	if math.Abs(info.Ratio-0.5) > 1e-6 {
		t.Fatalf("64000/128000 占比应为 0.5，got=%.6f", info.Ratio)
	}

	// 普通 API 模型未声明 ContextTokens（<=0）时，允许继续回落使用 ContextEstimate.WindowTokens。
	a.ModelIdx = 2
	infoFallback, ok := ContextUsageForSession(a, nil, "s1")
	if !ok || infoFallback.WindowTotal != 1048576 {
		t.Fatalf("普通 API 模型 ContextTokens<=0 时应回落至 WindowTokens=1048576，ok=%v info=%+v", ok, infoFallback)
	}
}

func TestAutocompleteMergesEngineSlashCommandsOnlyForPluginEngineModel(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", CWD: "/ws/s1"}},
		Models: []state.ComposerModel{
			{
				Id:         "eng-vendor-coder/pro",
				ProviderID: "eng-vendor-coder",
				ModelID:    "pro",
				Name:       "Pro",
				Provider:   "Coder CLI",
				AgentID:    "coder",
				PluginID:   "com.vendor.coder",
				ManagedBy:  "com.vendor.coder",
				EngineCaps: pluginapi.EngineCapabilities{CWDCommands: true, Compact: true},
			},
			{
				Id:         "openai/gpt-5",
				ProviderID: "openai",
				ModelID:    "gpt-5",
				Name:       "GPT-5",
				Provider:   "OpenAI",
			},
			{
				Id:         "eng-minimal/basic",
				ProviderID: "eng-minimal",
				ModelID:    "basic",
				Name:       "Basic",
				Provider:   "Minimal Engine",
				AgentID:    "minimal",
				PluginID:   "com.vendor.minimal",
				EngineCaps: pluginapi.EngineCapabilities{CWDCommands: false, Compact: false},
			},
		},
		ModelIdx: 0,
	}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"

	type cmdCall struct{ agentID, cwd string }
	var calls []cmdCall
	host := &Host{
		MediaHost: MediaHost{
			EngineSlashCommands: func(agentID, cwd string) []commands.Entry {
				calls = append(calls, cmdCall{agentID: agentID, cwd: cwd})
				if agentID == "minimal" {
					return []commands.Entry{
						{Name: "compact", Description: "should be ignored"},
						{Name: "global-help", Description: "引擎全局命令"},
					}
				}
				return []commands.Entry{
					{Name: "compact", Description: "should be ignored"},
					{Name: "plan", Description: "should be ignored"},
					{Name: "review", Description: "审查当前分支改动", ArgumentHint: "[branch]"},
					{Name: "REVIEW", Description: "duplicate"},
					{Name: "audit", Description: "执行静态检查"},
				}
			},
		},
	}

	m := locales.In("")
	trig := state.ComposerTrigger{Kind: state.TriggerSlash, StartRune: 0, EndRune: 1, Query: ""}
	items := BuildAutocompleteItems(a, host, m, trig, time.Now())
	if len(calls) != 1 || calls[0].agentID != "coder" || calls[0].cwd != "/ws/s1" {
		t.Fatalf("外部引擎模型应按 AgentID+CWD 调用 1 次 EngineSlashCommands，got=%+v", calls)
	}

	byCmd := map[string]state.AcItem{}
	compactCount := 0
	for _, it := range items {
		byCmd[it.CommandName] = it
		if it.CommandName == "compact" {
			compactCount++
		}
	}
	if compactCount != 1 {
		t.Fatalf("内置 /compact 不得被外部引擎重复覆盖，count=%d", compactCount)
	}
	rev, ok := byCmd["review"]
	if !ok || rev.Badge != "Coder CLI" || rev.Title != "/review" || rev.Insert != "/review" {
		t.Fatalf("外部引擎 /review 候选缺失或展示不符：ok=%v item=%+v", ok, rev)
	}
	if _, ok := byCmd["audit"]; !ok {
		t.Fatalf("外部引擎 /audit 候选缺失，items=%+v", items)
	}

	// 切换回普通 API 模型后，绝不拉取也不显示任何外部引擎命令。
	a.ModelIdx = 1
	apiItems := BuildAutocompleteItems(a, host, m, trig, time.Now())
	if len(calls) != 1 {
		t.Fatalf("普通 API 模型不应调用 EngineSlashCommands，calls=%+v", calls)
	}
	for _, it := range apiItems {
		if it.CommandName == "review" || it.CommandName == "audit" {
			t.Fatalf("切换到普通 API 模型后不应残留外部引擎命令：%+v", it)
		}
	}

	// 切换到 CWDCommands=false 且 Compact=false 的外部引擎：仍应传入空 cwd 读取全局命令，同时隐藏 /compact 与 @compact。
	a.ModelIdx = 2
	minItems := BuildAutocompleteItems(a, host, m, trig, time.Now())
	if len(calls) != 2 || calls[1].agentID != "minimal" || calls[1].cwd != "" {
		t.Fatalf("CWDCommands=false 的外部引擎应以空 cwd 拉取全局命令，calls=%+v", calls)
	}
	hasGlobalHelp := false
	for _, it := range minItems {
		if it.CommandName == "compact" {
			t.Fatalf("不支持 Compact 的引擎不应暴露 /compact：%+v", it)
		}
		if it.CommandName == "global-help" {
			hasGlobalHelp = true
		}
	}
	if !hasGlobalHelp {
		t.Fatalf("CWDCommands=false 的外部引擎应保留全局斜杠命令 /global-help，items=%+v", minItems)
	}
	atItems := BuildAutocompleteItems(a, host, m, state.ComposerTrigger{Kind: state.TriggerAt, StartRune: 0, EndRune: 1, Query: "compact"}, time.Now())
	for _, it := range atItems {
		if it.Id == "at-compact" {
			t.Fatalf("不支持 Compact 的引擎不应暴露 @compact 快捷项：%+v", it)
		}
	}
}

func TestContextUsageHiddenWhenEngineDisablesContextEstimate(t *testing.T) {
	a := &state.App{
		CurrentID: "s-no-est",
		Models: []state.ComposerModel{
			{
				Id: "eng-minimal/basic", ProviderID: "eng-minimal", ModelID: "basic", Name: "Basic",
				ContextTokens: 200000, AgentID: "minimal", PluginID: "com.vendor.minimal",
				EngineCaps: pluginapi.EngineCapabilities{ContextEstimate: false},
			},
		},
		ModelIdx: 0,
		Views: map[string]*state.SessionView{
			"s-no-est": {
				Id: "s-no-est",
				Messages: []*state.ChatMessage{
					{Mine: true, Text: "hello"},
					{Mine: false, Done: true, Usage: &llm.Usage{Input: 1000, Output: 500, Total: 1500}},
				},
				ContextEstimate: &session.ContextEstimate{Messages: 1500, WindowTokens: 200000},
			},
		},
	}
	if info, ok := ContextUsageForSession(a, nil, "s-no-est"); ok {
		t.Fatalf("ContextEstimate=false 的外部引擎应隐藏上下文估算，got=%+v", info)
	}
}

func TestManualCompactGuardedWhenEngineDisablesCompact(t *testing.T) {
	a := &state.App{
		CurrentID: "s-no-compact",
		Models: []state.ComposerModel{
			{
				Id: "eng-minimal/basic", ProviderID: "eng-minimal", Provider: "Minimal Engine",
				ModelID: "basic", Name: "Basic", AgentID: "minimal", PluginID: "com.vendor.minimal",
				EngineCaps: pluginapi.EngineCapabilities{Compact: false},
			},
		},
		ModelIdx: 0,
	}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-no-compact"

	submitted := false
	host := &Host{
		TurnQueueHost: TurnQueueHost{
			SubmitComposer: func(string, bool, func(string)) {
				submitted = true
			},
		},
	}
	v := newView(a, host)
	pc := v.composerBinding(cp)
	pc.draft.Input = "/compact keep decisions"
	v.submitComposerForPane(pc, nil, false)
	if submitted {
		t.Fatal("不支持 Compact 的引擎手敲 /compact 必须被守卫拦截，不得触发发送")
	}
	if len(a.PendingToasts) == 0 || !strings.Contains(a.PendingToasts[len(a.PendingToasts)-1].Title, "/compact") {
		t.Fatalf("拦截 /compact 时应给出清晰守卫提示 Toast，got=%+v", a.PendingToasts)
	}

	a.PendingToasts = nil
	pc.draft.Input = "/compact"
	v.submitComposerForPane(pc, nil, false)
	if submitted || len(a.PendingToasts) == 0 || !strings.Contains(a.PendingToasts[len(a.PendingToasts)-1].Title, "Minimal Engine") {
		t.Fatalf("无参 /compact 应拒发并提示当前引擎名，got=%+v", a.PendingToasts)
	}
}

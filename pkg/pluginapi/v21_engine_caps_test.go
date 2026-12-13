package pluginapi

import (
	"slices"
	"strings"
	"testing"
)

func TestEngineModelMetaHostDefaults(t *testing.T) {
	hostModels := []EngineModelMeta{
		{},
		{ID: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		{ID: "chatgpt/gpt-5", ProviderID: "chatgpt"},
		{ID: "magpie/claude", ProviderID: "magpie"},
	}

	for _, m := range hostModels {
		if m.IsExternalEngine() {
			t.Fatalf("宿主模型不应判定为外部引擎: %+v", m)
		}
		if got := m.EffectiveModelMode(); got != EngineModelModeHostModels {
			t.Fatalf("宿主模型默认模式应为 host_models，got=%q (%+v)", got, m)
		}
		if m.UsesOwnModels() || !m.UsesHostModels() || !m.CanDirectAPI() {
			t.Fatalf("宿主模型模式/直连判定错误: own=%v host=%v direct=%v", m.UsesOwnModels(), m.UsesHostModels(), m.CanDirectAPI())
		}
		if !m.SupportsCompact() || !m.SupportsAutoTitle() || !m.SupportsOneshotText() ||
			!m.SupportsRevert() || !m.SupportsFork() || !m.SupportsSteer() ||
			!m.SupportsCWDCommands() || !m.SupportsNativeSubagents() ||
			!m.SupportsContextEstimate() || !m.SupportsIdleCompaction() {
			t.Fatalf("宿主模型应默认支持全部宿主原生能力: %+v", m)
		}
		if m.SupportsMCPBridge() || m.SupportsSessionLock() {
			t.Fatalf("宿主模型不应启用外部引擎专属能力: mcpBridge=%v sessionLock=%v", m.SupportsMCPBridge(), m.SupportsSessionLock())
		}
		if got := m.ApprovalGranularity(); got != EngineApprovalStep {
			t.Fatalf("宿主模型审批粒度应为 step，got=%q", got)
		}
		if m.IsTurnOnlyApproval() || m.IsReadOnlyApproval() {
			t.Fatalf("宿主模型不应命中 turn_only/readonly_only 审批粒度")
		}
		if got := m.HarnessID(); got != "" {
			t.Fatalf("宿主模型 HarnessID 应为空，got=%q", got)
		}
		for _, grp := range AllNativeToolGroups() {
			if !m.HasNativeTool(grp) {
				t.Fatalf("宿主模型应具备全部原生工具组，缺失 %q", grp)
			}
		}
		if m.HasNativeTool("unknown") || m.HasNativeTool("") {
			t.Fatal("非法或空工具组不应返回 true")
		}
		if missing := m.MissingNativeTools(); missing != nil {
			t.Fatalf("宿主模型 MissingNativeTools 应为 nil，got=%v", missing)
		}
	}
}

func TestEngineModelMetaIdentityAndModelMode(t *testing.T) {
	cases := []struct {
		name       string
		model      EngineModelMeta
		external   bool
		mode       EngineModelMode
		ownModels  bool
		hostModels bool
		directAPI  bool
	}{
		{
			name:       "by AgentID defaults own_models",
			model:      EngineModelMeta{AgentID: "codex"},
			external:   true,
			mode:       EngineModelModeOwnModels,
			ownModels:  true,
			hostModels: false,
			directAPI:  false,
		},
		{
			name:       "by PluginID defaults own_models",
			model:      EngineModelMeta{PluginID: "com.plumeai.agy"},
			external:   true,
			mode:       EngineModelModeOwnModels,
			ownModels:  true,
			hostModels: false,
			directAPI:  false,
		},
		{
			name:       "whitespace identity treated as host",
			model:      EngineModelMeta{AgentID: "   ", PluginID: "\t"},
			external:   false,
			mode:       EngineModelModeHostModels,
			ownModels:  false,
			hostModels: true,
			directAPI:  true,
		},
		{
			name: "external host_models without API endpoint cannot direct API",
			model: EngineModelMeta{
				AgentID:   "custom-runner",
				ModelMode: EngineModelModeHostModels,
			},
			external:   true,
			mode:       EngineModelModeHostModels,
			ownModels:  false,
			hostModels: true,
			directAPI:  false,
		},
		{
			name: "external host_models with API format can direct API",
			model: EngineModelMeta{
				AgentID:   "custom-runner",
				ModelMode: EngineModelModeHostModels,
				API:       "openai-chat-completions",
			},
			external:   true,
			mode:       EngineModelModeHostModels,
			ownModels:  false,
			hostModels: true,
			directAPI:  true,
		},
		{
			name: "external host_models with BaseURL can direct API",
			model: EngineModelMeta{
				PluginID:  "com.vendor.runner",
				ModelMode: EngineModelModeHostModels,
				BaseURL:   "https://api.example.com/v1",
			},
			external:   true,
			mode:       EngineModelModeHostModels,
			ownModels:  false,
			hostModels: true,
			directAPI:  true,
		},
		{
			name: "explicit own_models disables direct API even if BaseURL set",
			model: EngineModelMeta{
				AgentID:   "codex",
				ModelMode: EngineModelModeOwnModels,
				BaseURL:   "https://api.example.com/v1",
			},
			external:   true,
			mode:       EngineModelModeOwnModels,
			ownModels:  true,
			hostModels: false,
			directAPI:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.model.IsExternalEngine(); got != tc.external {
				t.Fatalf("IsExternalEngine=%v, want %v", got, tc.external)
			}
			if got := tc.model.EffectiveModelMode(); got != tc.mode {
				t.Fatalf("EffectiveModelMode=%q, want %q", got, tc.mode)
			}
			if got := tc.model.UsesOwnModels(); got != tc.ownModels {
				t.Fatalf("UsesOwnModels=%v, want %v", got, tc.ownModels)
			}
			if got := tc.model.UsesHostModels(); got != tc.hostModels {
				t.Fatalf("UsesHostModels=%v, want %v", got, tc.hostModels)
			}
			if got := tc.model.CanDirectAPI(); got != tc.directAPI {
				t.Fatalf("CanDirectAPI=%v, want %v", got, tc.directAPI)
			}
		})
	}
}

func TestEngineModelMetaBooleanCapabilitiesIsolation(t *testing.T) {
	emptyExt := EngineModelMeta{AgentID: "codex"}
	checks := []struct {
		name  string
		apply func(*EngineCapabilities)
		fn    func(EngineModelMeta) bool
	}{
		{"Compact", func(c *EngineCapabilities) { c.Compact = true }, EngineModelMeta.SupportsCompact},
		{"AutoTitle", func(c *EngineCapabilities) { c.AutoTitle = true }, EngineModelMeta.SupportsAutoTitle},
		{"OneshotText", func(c *EngineCapabilities) { c.OneshotText = true }, EngineModelMeta.SupportsOneshotText},
		{"Revert", func(c *EngineCapabilities) { c.Revert = true }, EngineModelMeta.SupportsRevert},
		{"Fork", func(c *EngineCapabilities) { c.Fork = true }, EngineModelMeta.SupportsFork},
		{"Steer", func(c *EngineCapabilities) { c.Steer = true }, EngineModelMeta.SupportsSteer},
		{"CWDCommands", func(c *EngineCapabilities) { c.CWDCommands = true }, EngineModelMeta.SupportsCWDCommands},
		{"MCPBridge", func(c *EngineCapabilities) { c.MCPBridge = true }, EngineModelMeta.SupportsMCPBridge},
		{"NativeSubagents", func(c *EngineCapabilities) { c.NativeSubagents = true }, EngineModelMeta.SupportsNativeSubagents},
		{"ContextEstimate", func(c *EngineCapabilities) { c.ContextEstimate = true }, EngineModelMeta.SupportsContextEstimate},
		{"IdleCompaction", func(c *EngineCapabilities) { c.IdleCompaction = true }, EngineModelMeta.SupportsIdleCompaction},
		{"SessionLock", func(c *EngineCapabilities) { c.SessionLock = true }, EngineModelMeta.SupportsSessionLock},
	}

	for _, c := range checks {
		if c.fn(emptyExt) {
			t.Fatalf("零值外部引擎的 %s 应为 false", c.name)
		}
	}

	for i, target := range checks {
		m := EngineModelMeta{AgentID: "codex"}
		target.apply(&m.Capabilities)
		for j, other := range checks {
			want := i == j
			if got := other.fn(m); got != want {
				t.Fatalf("仅开启 %s 时，%s 返回 %v，期望 %v", target.name, other.name, got, want)
			}
		}
	}
}

func TestEngineModelMetaApprovalGranularity(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		want     string
		turnOnly bool
		readOnly bool
	}{
		{"empty defaults to step", "", EngineApprovalStep, false, false},
		{"whitespace defaults to step", "   ", EngineApprovalStep, false, false},
		{"explicit step", EngineApprovalStep, EngineApprovalStep, false, false},
		{"turn_only", EngineApprovalTurnOnly, EngineApprovalTurnOnly, true, false},
		{"readonly_only", EngineApprovalReadOnlyOnly, EngineApprovalReadOnlyOnly, false, true},
		{"trimmed turn_only", " turn_only ", EngineApprovalTurnOnly, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := EngineModelMeta{
				AgentID:      "codex",
				Capabilities: EngineCapabilities{ApprovalGranularity: tc.raw},
			}
			if got := m.ApprovalGranularity(); got != tc.want {
				t.Fatalf("ApprovalGranularity=%q, want %q", got, tc.want)
			}
			if got := m.IsTurnOnlyApproval(); got != tc.turnOnly {
				t.Fatalf("IsTurnOnlyApproval=%v, want %v", got, tc.turnOnly)
			}
			if got := m.IsReadOnlyApproval(); got != tc.readOnly {
				t.Fatalf("IsReadOnlyApproval=%v, want %v", got, tc.readOnly)
			}
		})
	}
}

func TestEngineModelMetaNativeToolsAndMissing(t *testing.T) {
	all := AllNativeToolGroups()
	if len(all) != MaxEngineNativeTools {
		t.Fatalf("标准原生工具组数应为 %d，got=%d", MaxEngineNativeTools, len(all))
	}
	all[0] = "mutated"
	if fresh := AllNativeToolGroups(); fresh[0] != "fs" {
		t.Fatalf("AllNativeToolGroups 必须返回独立副本，got=%v", fresh)
	}

	none := EngineModelMeta{AgentID: "minimal"}
	if got := none.MissingNativeTools(); !slices.Equal(got, AllNativeToolGroups()) {
		t.Fatalf("空声明外部引擎 MissingNativeTools=%v, want %v", got, AllNativeToolGroups())
	}

	partial := EngineModelMeta{
		AgentID:     "codex",
		NativeTools: []string{" FS ", "Shell", "search", "web", "invalid_group"},
	}
	if !partial.HasNativeTool("fs") || !partial.HasNativeTool("SHELL") || !partial.HasNativeTool(" web ") {
		t.Fatal("HasNativeTool 应支持大小写与空白归一化")
	}
	if partial.HasNativeTool("monitor") || partial.HasNativeTool("invalid_group") || partial.HasNativeTool("") {
		t.Fatal("未声明或非法工具组应返回 false")
	}
	wantMissing := []string{"monitor", "subagents", "interaction", "schedule"}
	if got := partial.MissingNativeTools(); !slices.Equal(got, wantMissing) {
		t.Fatalf("MissingNativeTools=%v, want %v", got, wantMissing)
	}

	full := EngineModelMeta{
		AgentID:     "full-engine",
		NativeTools: AllNativeToolGroups(),
	}
	if got := full.MissingNativeTools(); got != nil {
		t.Fatalf("全量声明外部引擎 MissingNativeTools 应为 nil，got=%v", got)
	}
}

func TestEngineModelMetaHarnessIDAndResolveBoundModel(t *testing.T) {
	host := EngineModelMeta{ID: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}
	codexA := EngineModelMeta{ID: "codex/m1", ProviderID: "codex", ModelID: "m1", AgentID: "com.plume.codex:codex", PluginID: "com.plume.codex"}
	codexB := EngineModelMeta{ID: "codex/m2", ProviderID: "codex", ModelID: "m2", AgentID: "com.plume.codex:codex", PluginID: "com.plume.codex"}
	pluginOnly := EngineModelMeta{ID: "ext/m1", ProviderID: "ext", ModelID: "m1", PluginID: "com.vendor.ext"}

	if got := host.HarnessID(); got != "" {
		t.Fatalf("host HarnessID=%q, want empty", got)
	}
	if got := codexA.HarnessID(); got != "com.plume.codex:codex" {
		t.Fatalf("codex HarnessID=%q", got)
	}
	if got := pluginOnly.HarnessID(); got != "com.vendor.ext" {
		t.Fatalf("pluginOnly HarnessID=%q", got)
	}

	models := []EngineModelMeta{host, codexA, codexB}
	// 默认内置 harness 归一化为空，直接返回选中索引。
	if got, err := ResolveBoundModel(models, 0, "plume.default-harness", host.ID, ""); err != nil || got.ID != host.ID {
		t.Fatalf("default harness resolve mismatch: got=%+v err=%v", got, err)
	}
	// 选中索引不匹配绑定引擎时，应定位同引擎目标模型而非误用全局默认。
	if got, err := ResolveBoundModel(models, 0, codexA.HarnessID(), "m2", ""); err != nil || got.ID != codexB.ID {
		t.Fatalf("bound external model match failed: got=%+v err=%v", got, err)
	}
	// 绑定引擎完全不可用时必须报错，严禁静默回退。
	if _, err := ResolveBoundModel(models, 0, "com.missing.engine", "m1", ""); err == nil || !strings.Contains(err.Error(), "refusing silent fallback") {
		t.Fatalf("missing bound external engine must fail, got err=%v", err)
	}
	// sidechat 绑定模型缺失时必须拒绝静默回退。
	if _, err := ResolveBoundModel(models, 0, "", "openai/missing", "plume.side-chat"); err == nil || !strings.Contains(err.Error(), "sidechat") {
		t.Fatalf("missing sidechat bound model must fail, got err=%v", err)
	}
}

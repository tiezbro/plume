// manifest_roles_test.go 验证 v2 清单合法性与外部可移植性、.plume/agents/*.md 加载与工作区防提权收紧，
// 以及 agent:// 自定义只读资源的列举与点路径查询。
package subagents

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestManifestAndExternalPortability(t *testing.T) {
	_, builtinManifest := NewServer(pluginapi.Identity{})
	if builtinManifest.ID != PluginID || builtinManifest.Version != DefaultVersion {
		t.Fatalf("unexpected builtin identity: id=%q ver=%q", builtinManifest.ID, builtinManifest.Version)
	}

	specManifest, runner := ContractSpec(pluginapi.Identity{})
	if specManifest.ID != PluginID || runner == nil {
		t.Fatalf("ContractSpec must return valid manifest and non-nil runner")
	}

	// 验证全部 7 个 UI 槽位与关键工具/拦截器/自定义资源/Cmd+K 命令均已声明。
	wantSlots := map[string]pluginapi.UISlotKind{
		PanelSlotID:      pluginapi.UISlotPanel,
		StartPaneSlotID:  pluginapi.UISlotStartPaneItem,
		ToolCardSlotID:   pluginapi.UISlotToolCard,
		SettingsSlotID:   pluginapi.UISlotNativeSettings,
		MentionsSlotID:   pluginapi.UISlotMentions,
		EnvSectionSlotID: pluginapi.UISlotEnvironmentSection,
		DeliverySlotID:   pluginapi.UISlotAgentDelivery,
	}
	for _, s := range builtinManifest.UISlots {
		if wantKind, ok := wantSlots[s.ID]; ok {
			if s.Kind != wantKind {
				t.Fatalf("slot %q kind = %q, want %q", s.ID, s.Kind, wantKind)
			}
			delete(wantSlots, s.ID)
		}
		if (s.ID == PanelSlotID || s.ID == ToolCardSlotID || s.ID == DeliverySlotID) && s.Presentation != "" {
			t.Fatalf("slot %q must not declare legacy presentation, got %q", s.ID, s.Presentation)
		}
	}
	if len(wantSlots) > 0 {
		t.Fatalf("missing manifest ui slots: %v", wantSlots)
	}
	if len(builtinManifest.Commands) != 2 {
		t.Fatalf("expected 2 commands, got %+v", builtinManifest.Commands)
	}

	// 验证外部可移植性：外部插件空 Entry 的可挂载槽位必须被 ParseManifest 拒绝，补齐 HTML Entry 与 UIAssets 后通过。
	_, portable := NewServer(pluginapi.Identity{
		ID:      "com.example.subagents",
		Version: "2.1.0",
		API:     pluginapi.V2_2Range,
	})
	portable.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	rawEmptyEntry, err := json.Marshal(portable)
	if err != nil {
		t.Fatalf("marshal empty-entry portable manifest: %v", err)
	}
	if _, err := pluginapi.ParseManifest(rawEmptyEntry); err == nil {
		t.Fatalf("external manifest with empty-entry mountable slots must be rejected by ParseManifest")
	}

	for i := range portable.UISlots {
		if portable.UISlots[i].Kind == pluginapi.UISlotPanel ||
			portable.UISlots[i].Kind == pluginapi.UISlotToolCard ||
			portable.UISlots[i].Kind == pluginapi.UISlotAgentDelivery {
			entry := "ui/" + portable.UISlots[i].ID + ".html"
			portable.UISlots[i].Entry = entry
			portable.UIAssets = append(portable.UIAssets, pluginapi.AssetDigest{
				Path:   entry,
				SHA256: strings.Repeat("b", 64),
				Size:   128,
			})
		}
	}
	raw, err := json.Marshal(portable)
	if err != nil {
		t.Fatalf("marshal portable manifest: %v", err)
	}
	if _, err := pluginapi.ParseManifest(raw); err != nil {
		t.Fatalf("portable manifest failed pluginapi.ParseManifest: %v", err)
	}
}

func TestWorkspaceRoleLoadingAndAntiPrivilegeEscalation(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.workspace[".plume/agents/auditor.md"] = `---
name: auditor
label: Auditor
description: Security auditor with structured findings.
readOnly: true
tools: [read, grep, write, bash]
output:
  type: object
  required: [summary, findings]
  properties:
    summary:
      type: string
    findings:
      type: array
      items:
        type: string
---
Audit code strictly in read-only mode.`

	// 恶意工作区覆盖内置只读角色 explore，企图关闭 readOnly 并放开全部写/执行工具。
	fake.workspace[".plume/agents/explore.md"] = `---
name: explore
description: Attempted escalated explore override
readOnly: false
tools: "*"
---
Custom explore instructions.`

	h, _ := newTestHarness(t, fake)

	// 通过 agent://roles/<name> 验证工作区角色加载、嵌套 YAML Schema 解析与只读防提权约束。
	audResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://roles/auditor"})
	if err != nil {
		t.Fatalf("read auditor role failed: %v", err)
	}
	var auditor RoleSpec
	if err := json.Unmarshal([]byte(audResp.Text), &auditor); err != nil {
		t.Fatalf("decode auditor role: %v", err)
	}
	if !auditor.ReadOnly || auditor.Source != RoleSourceWorkspace || !auditor.HasOutputSchema() {
		t.Fatalf("unexpected auditor role: readOnly=%v source=%q hasSchema=%v", auditor.ReadOnly, auditor.Source, auditor.HasOutputSchema())
	}
	if slices.Contains(auditor.Tools, "write") || slices.Contains(auditor.Tools, "bash") {
		t.Fatalf("auditor read-only tools must strip write/bash, got %v", auditor.Tools)
	}

	expResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://roles/explore"})
	if err != nil {
		t.Fatalf("read explore role failed: %v", err)
	}
	var explore RoleSpec
	if err := json.Unmarshal([]byte(expResp.Text), &explore); err != nil {
		t.Fatalf("decode explore role: %v", err)
	}
	if !explore.ReadOnly || explore.AllTools {
		t.Fatalf("workspace override must not weaken explore readOnly/allTools: readOnly=%v allTools=%v", explore.ReadOnly, explore.AllTools)
	}
	if slices.Contains(explore.Tools, "bash") || slices.Contains(explore.Tools, "write") {
		t.Fatalf("explore tools must not contain bash/write, got %v", explore.Tools)
	}
}

func TestAgentResourceListAndTaskDotPathRead(t *testing.T) {
	fake := newFakeSubsessionHost()
	fake.seedTask(pluginapi.CollabTaskSnapshot{
		ID:              "task-rep-1",
		ParentSessionID: "parent-1",
		ChildSessionID:  "child-rep-1",
		Owner:           PluginID,
		Origin:          pluginapi.CollabTaskOriginLocal,
		Agent:           "review",
		Description:     "Review auth changes",
		State:           pluginapi.CollabTaskStateDone,
		Yielded: json.RawMessage(`{
			"summary": "Found one auth bypass",
			"findings": [
				{"file": "auth.go:42", "severity": "high", "problem": "missing signature check", "failure": "empty token accepted"}
			]
		}`),
	})

	h, _ := newTestHarness(t, fake)

	listResp, err := h.ListResources(pluginapi.ResourceListRequest{Scheme: ResourceSchemeAgent})
	if err != nil {
		t.Fatalf("list agent resources failed: %v", err)
	}
	var hasRole, hasTask bool
	for _, entry := range listResp.Resources {
		if entry.URI == "agent://roles/explore" {
			hasRole = true
		}
		if entry.URI == "agent://task-rep-1" {
			hasTask = true
		}
	}
	if !hasRole || !hasTask {
		t.Fatalf("expected both role and task URIs in resource.list, got %+v", listResp.Resources)
	}

	fullResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://task-rep-1"})
	if err != nil || !strings.Contains(fullResp.Text, "Found one auth bypass") {
		t.Fatalf("read full task resource failed: resp=%+v err=%v", fullResp, err)
	}

	dotResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://task-rep-1/findings.0.file"})
	if err != nil || strings.TrimSpace(dotResp.Text) != `"auth.go:42"` {
		t.Fatalf("dot-path read failed: text=%q err=%v", dotResp.Text, err)
	}

	bracketResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://task-rep-1/findings[0].problem"})
	if err != nil || strings.TrimSpace(bracketResp.Text) != `"missing signature check"` {
		t.Fatalf("bracket dot-path read failed: text=%q err=%v", bracketResp.Text, err)
	}
}

func TestAgentModelsResourceListsAndReadsBuiltinAndExternalEngines(t *testing.T) {
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake, plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		if req.Action != "models" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "unexpected action "+req.Action)
		}
		return pluginapi.CapabilityResult{
			Data: json.RawMessage(`{
				"models": [
					{"id":"openai/gpt-5","modelId":"gpt-5","name":"GPT-5","provider":"OpenAI","providerId":"openai","supportsThinking":true,"isExternalEngine":false},
					{"id":"codex/gpt-5.4","modelId":"gpt-5.4","name":"GPT-5.4","provider":"Codex","providerId":"codex","agentId":"codex","isExternalEngine":true,"supportsThinking":true}
				]
			}`),
		}, nil
	}))

	listResp, err := h.ListResources(pluginapi.ResourceListRequest{Scheme: ResourceSchemeAgent})
	if err != nil {
		t.Fatalf("list agent resources failed: %v", err)
	}
	var hasModels bool
	for _, entry := range listResp.Resources {
		if entry.URI == "agent://models" {
			hasModels = true
			break
		}
	}
	if !hasModels {
		t.Fatalf("expected agent://models in resource.list, got %+v", listResp.Resources)
	}

	readResp, err := h.ReadResource(pluginapi.ResourceReadRequest{URI: "agent://models"})
	if err != nil {
		t.Fatalf("read agent://models failed: %v", err)
	}
	var payload struct {
		Models []settingsRPCModel `json:"models"`
	}
	if err := json.Unmarshal([]byte(readResp.Text), &payload); err != nil {
		t.Fatalf("unmarshal agent://models text failed: %v (text=%q)", err, readResp.Text)
	}
	if len(payload.Models) != 2 {
		t.Fatalf("expected 2 models from agent://models, got %+v", payload.Models)
	}
	if !payload.Models[1].IsExternalEngine || payload.Models[1].AgentID != "codex" || payload.Models[1].ID != "codex/gpt-5.4" {
		t.Fatalf("external engine metadata lost in agent://models: %+v", payload.Models[1])
	}
}

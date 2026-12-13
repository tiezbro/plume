// ui_slots_test.go 验证清单校验、SecHosting native_settings 编辑流、environment_section、StartPaneItem 与双语刷新。
package pullrequests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func waitForPublishedUI(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published UI document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for published UI: %s (total=%d)", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		}
	}
}

func TestManifestValidationAndContractSpec(t *testing.T) {
	_, builtinManifest := NewServer(pluginapi.Identity{})
	if builtinManifest.ID != PluginID {
		t.Fatalf("expected default PluginID %q, got %q", PluginID, builtinManifest.ID)
	}

	// 注入非保留外部发行身份与占位产物后，Manifest.Validate 必须完全通过（验证仓库外独立二进制构建契约）。
	extID := pluginapi.Identity{
		ID:      "com.example.pull-requests",
		Version: "1.2.3",
		API:     pluginapi.V2_2Range,
	}
	extManifest, runFn := ContractSpec(extID)
	if runFn == nil {
		t.Fatal("ContractSpec must return non-nil run function")
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("external manifest validation failed: %v", err)
	}

	// 核对 4 个关键 UI 槽位与关键能力声明。
	slotByID := make(map[string]pluginapi.UISlotDecl, len(extManifest.UISlots))
	for _, sl := range extManifest.UISlots {
		slotByID[sl.ID] = sl
	}
	if pg, ok := slotByID[RailPageID]; !ok || pg.Presentation != pluginapi.PresentationHostNative || pg.NativeView != pluginapi.NativeViewDiffWorkspace {
		t.Fatalf("page slot mismatch: %+v", pg)
	}
	if st, ok := slotByID[settingsSlotID]; !ok || st.Kind != pluginapi.UISlotNativeSettings || st.SettingsNavGroup != pluginapi.SettingsNavVCS {
		t.Fatalf("native_settings slot mismatch: %+v", st)
	}
	if env, ok := slotByID[envSlotID]; !ok || env.Kind != pluginapi.UISlotEnvironmentSection {
		t.Fatalf("environment_section slot mismatch: %+v", env)
	}
	if sp, ok := slotByID[startPaneSlotID]; !ok || sp.Kind != pluginapi.UISlotStartPaneItem {
		t.Fatalf("start_pane_item slot mismatch: %+v", sp)
	}
	if len(extManifest.Tools) != 1 || extManifest.Tools[0].Name != ToolReadPullRequest || !extManifest.Tools[0].ReadOnly {
		t.Fatalf("tool declaration mismatch: %+v", extManifest.Tools)
	}
}

func TestSettingsEditEnvironmentSectionStartPaneAndLocaleSwitch(t *testing.T) {
	const (
		acctID = "acc-ui1"
		pat    = "ghp_uislot_secret_1234567890abcdef"
	)

	seededAcct := Account{
		ID:       acctID,
		Platform: PlatformGitHub,
		BaseURL:  "https://github.com",
		Label:    "Dev",
		Username: "alice",
		Enabled:  true,
	}
	sealedVal := "plume-test-sealed-v2:" + base64.StdEncoding.EncodeToString([]byte(pat))

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithStore(map[string]any{
			accountsKVKey:          accountsKVDoc{Version: 1, Accounts: []Account{seededAcct}},
			SealedTokenKey(acctID): sealedVal,
		}),
		plugintest.WithGitHandler(func(_ context.Context, req pluginsdk.GitRequest) (pluginsdk.GitResult, error) {
			if req.Op == "remote" {
				return pluginsdk.GitResult{Output: "https://github.com/acme/ui-app.git\n", Branch: "feat/env-card"}, nil
			}
			return pluginsdk.GitResult{Branch: "feat/env-card"}, nil
		}),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			switch {
			case strings.HasSuffix(req.URL, "/user"):
				return pluginsdk.FetchResult{Status: 200, Body: `{"login":"alice","name":"Alice Updated"}`}, nil
			case strings.Contains(req.URL, "/search/issues"):
				if strings.Contains(req.URL, "author%3A%40me") && !strings.Contains(req.URL, "-author") {
					return pluginsdk.FetchResult{
						Status: 200,
						Body: `{"items":[` +
							`{"number":88,"title":"Env PR Card","state":"open","updated_at":"2026-12-13T10:00:00Z","html_url":"https://github.com/acme/ui-app/pull/88","repository_url":"https://api.github.com/repos/acme/ui-app","user":{"login":"alice"}}` +
							`]}`,
					}, nil
				}
				return pluginsdk.FetchResult{Status: 200, Body: `{"items":[]}`}, nil
			case strings.HasSuffix(req.URL, "/repos/acme/ui-app/pulls/88"):
				return pluginsdk.FetchResult{
					Status: 200,
					Body:   `{"number":88,"head":{"ref":"feat/env-card","sha":"11223344"},"base":{"ref":"main"}}`,
				}, nil
			case strings.Contains(req.URL, "/check-runs"):
				return pluginsdk.FetchResult{
					Status: 200,
					Body:   `{"check_runs":[{"name":"build","status":"completed","conclusion":"success"}]}`,
				}, nil
			default:
				return pluginsdk.FetchResult{Status: 404, Body: `{}`}, nil
			}
		}),
	)

	// 1. 挂载设置页，点击编辑账号：验证编辑态回填非敏感信息且 form_token 保持 Secret=true、Value=""（零明文回显）。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI settings failed: %v", err)
	}
	doc1, _ := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	editID := prefixEditAcct + accountControlSuffix(acctID)
	if err := h.TriggerUIAction(makeSettingsActionReq(t, doc1, editID, nil)); err != nil {
		t.Fatalf("enter edit mode failed: %v", err)
	}
	docEdit, rawEdit := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	if strings.Contains(string(rawEdit), pat) {
		t.Fatal("编辑态设置文档严禁回显明文 PAT")
	}
	var foundTokenInput bool
	for _, nd := range docEdit.Nodes {
		if nd.ID == ctrlFormToken {
			foundTokenInput = true
			if !nd.Secret || nd.Value != "" {
				t.Fatalf("form_token 必须 Secret=true 且 Value 为空，got secret=%v val=%v", nd.Secret, nd.Value)
			}
		}
	}
	if !foundTokenInput {
		t.Fatal("missing form_token node in settings doc")
	}

	// 编辑留空令牌保存（沿用旧密文验真更新备注名）。
	if err := h.TriggerUIAction(makeSettingsActionReq(t, docEdit, actionSaveAcct, map[string]any{
		ctrlFormLabel: "Dev Renamed",
		ctrlFormToken: "",
	})); err != nil {
		t.Fatalf("save edited account failed: %v", err)
	}
	docSaved, rawSaved := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	if !strings.Contains(string(rawSaved), "Dev Renamed") || strings.Contains(string(rawSaved), pat) {
		t.Fatalf("编辑更新未生效或泄露明文：%s", string(rawSaved))
	}

	// 2. 触发刷新并挂载 environment_section 与 start_pane_item。
	if err := h.TriggerUIAction(makeSettingsActionReq(t, docSaved, actionRefreshPRs, nil)); err != nil {
		t.Fatalf("refresh_prs failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: envSlotID,
		SlotID:    envSlotID,
		Kind:      pluginapi.UISlotEnvironmentSection,
		Context:   json.RawMessage(`{"cwd":"/workspace"}`),
	}); err != nil {
		t.Fatalf("MountUI env-pr failed: %v", err)
	}
	envDoc, rawEnv := latestDocForSlot(t, h, uischema.SlotEnvSection)
	if envDoc.Disabled || !strings.Contains(string(rawEnv), "#88 Env PR Card") {
		t.Fatalf("environment_section 应展示当前分支匹配的 PR #88，got=%s", string(rawEnv))
	}

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: startPaneSlotID,
		SlotID:    startPaneSlotID,
		Kind:      pluginapi.UISlotStartPaneItem,
	}); err != nil {
		t.Fatalf("MountUI start-pr failed: %v", err)
	}
	spDoc, _ := latestDocForSlot(t, h, uischema.SlotStartPaneItem)
	if spDoc.StartPaneItem == nil || spDoc.StartPaneItem.TargetSlotID != RailPageID || !strings.Contains(spDoc.StartPaneItem.Subtitle, "#88") {
		t.Fatalf("StartPaneItem 发布内容不符：%#v", spDoc.StartPaneItem)
	}

	// 3. 点击 env-pr 打开页面按钮（带手势令牌）触发 HostActionOpenPanel -> pull-requests。
	openEv := uischema.ActionEvent{
		DocumentID:   envDoc.ID,
		Slot:         envDoc.Slot,
		Revision:     1,
		ActionID:     actionOpenEnvPR,
		Values:       map[string]json.RawMessage{},
		GestureToken: "gesture-pr-open-1",
	}
	if err := uischema.ValidateAction(envDoc, openEv); err != nil {
		t.Fatalf("open env PR ActionEvent invalid: %v", err)
	}
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: envSlotID,
		SlotID:    envSlotID,
		ActionID:  actionOpenEnvPR,
		Payload:   mustMarshalJSON(t, openEv),
	}); err != nil {
		t.Fatalf("open pull requests action failed: %v", err)
	}
	acts := h.HostActions()
	if len(acts) != 1 || acts[0].Kind != uischema.HostActionOpenPanel || acts[0].Target != RailPageID {
		t.Fatalf("expected HostActionOpenPanel(%q), got %+v", RailPageID, acts)
	}

	// 4. 切换语言至英文，等待异步 state.sync(locale) 回调把 settings / env-pr / start-pr 全部刷新为英文。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync locale failed: %v", err)
	}
	waitForPublishedUI(t, h, "english native_settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Title == "Code Hosting"
	})
	waitForPublishedUI(t, h, "english environment_section", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotEnvSection && doc.Title == "Pull Requests"
	})
	waitForPublishedUI(t, h, "english start_pane_item", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotStartPaneItem && doc.StartPaneItem != nil && doc.StartPaneItem.Title == "Pull Requests"
	})
}

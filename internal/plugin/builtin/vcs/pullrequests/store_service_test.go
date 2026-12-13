// store_service_test.go 验证 secrets.seal/unseal 账号全生命周期、停用拒读令牌、KV 持久化、已读剪枝与工作区仓库置顶匹配。
package pullrequests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const testCustomSealPrefix = "mock-kms-v1:"

func newTrackedSecretHandlers(sealCalls, unsealCalls *atomic.Int32) []plugintest.Option {
	return []plugintest.Option{
		plugintest.WithCapabilityHandler(pluginapi.CapSecretsSeal, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			sealCalls.Add(1)
			var in struct {
				Plaintext string `json:"plaintext"`
			}
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad seal")
			}
			b, _ := json.Marshal(map[string]string{
				"sealed": testCustomSealPrefix + base64.StdEncoding.EncodeToString([]byte(in.Plaintext)),
			})
			return pluginapi.CapabilityResult{Data: b}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSecretsUnseal, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			unsealCalls.Add(1)
			var in struct {
				Sealed string `json:"sealed"`
			}
			if err := json.Unmarshal(req.Payload, &in); err != nil || !strings.HasPrefix(in.Sealed, testCustomSealPrefix) {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad unseal")
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(in.Sealed, testCustomSealPrefix))
			if err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "corrupt sealed")
			}
			b, _ := json.Marshal(map[string]string{"plaintext": string(raw)})
			return pluginapi.CapabilityResult{Data: b}, nil
		}),
	}
}

func makeSettingsActionReq(t *testing.T, doc uischema.Document, actionID string, overrides map[string]any) pluginapi.UIActionRequest {
	t.Helper()
	vals := make(map[string]json.RawMessage)
	var collect func([]uischema.Node)
	collect = func(nodes []uischema.Node) {
		for _, nd := range nodes {
			switch nd.Kind {
			case uischema.NodeInput, uischema.NodeSelect, uischema.NodeShortcut:
				s, _ := nd.StringValue()
				b, _ := json.Marshal(s)
				vals[nd.ID] = b
			case uischema.NodeToggle:
				bv, _ := nd.BoolValue()
				b, _ := json.Marshal(bv)
				vals[nd.ID] = b
			}
			if len(nd.Children) > 0 {
				collect(nd.Children)
			}
		}
	}
	collect(doc.Nodes)
	for k, v := range overrides {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal override %s: %v", k, err)
		}
		vals[k] = b
	}
	ev := uischema.ActionEvent{
		DocumentID: doc.ID,
		Slot:       doc.Slot,
		Revision:   1,
		ActionID:   actionID,
		Values:     vals,
	}
	if err := uischema.ValidateAction(doc, ev); err != nil {
		t.Fatalf("constructed ActionEvent failed ValidateAction: %v", err)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal ActionEvent: %v", err)
	}
	return pluginapi.UIActionRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		ActionID:  actionID,
		Payload:   raw,
	}
}

func latestDocForSlot(t *testing.T, h *plugintest.Harness, slot uischema.SlotKind) (uischema.Document, []byte) {
	t.Helper()
	pubs := h.PublishedUIs()
	for i := len(pubs) - 1; i >= 0; i-- {
		if len(pubs[i].Document) == 0 {
			continue
		}
		doc, err := uischema.DecodeDocument(pubs[i].Document)
		if err != nil {
			t.Fatalf("DecodeDocument failed for surface %q: %v", pubs[i].SurfaceID, err)
		}
		if doc.Slot == slot {
			return doc, pubs[i].Document
		}
	}
	t.Fatalf("no published document found for slot %q", slot)
	return uischema.Document{}, nil
}

func TestSecretsLifecycleVerifyBeforeSaveAndDisableBlocksUnseal(t *testing.T) {
	const rawPAT = "ghp_lifecycle_secret_1234567890abcdef"
	var sealCalls, unsealCalls atomic.Int32
	var verifyAllow atomic.Bool

	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			if strings.HasSuffix(req.URL, "/user") {
				if !verifyAllow.Load() {
					return pluginsdk.FetchResult{
						Status: http.StatusUnauthorized,
						Body:   `{"message":"bad credentials ` + rawPAT + `"}`,
					}, nil
				}
				return pluginsdk.FetchResult{
					Status: http.StatusOK,
					Body:   `{"login":"octocat","name":"Octo Cat"}`,
				}, nil
			}
			if strings.Contains(req.URL, "/search/issues") {
				return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"items":[]}`}, nil
			}
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI settings failed: %v", err)
	}
	doc, _ := latestDocForSlot(t, h, uischema.SlotNativeSettings)

	// 1. 先验后存：Verify 失败时，绝不调用 secrets.seal，绝不写入 KV，且错误文档不含明文 PAT。
	failReq := makeSettingsActionReq(t, doc, actionSaveAcct, map[string]any{
		ctrlFormPlatform: string(PlatformGitHub),
		ctrlFormBaseURL:  "https://github.com",
		ctrlFormLabel:    "Work",
		ctrlFormToken:    rawPAT,
	})
	if err := h.TriggerUIAction(failReq); err != nil {
		t.Fatalf("TriggerUIAction save (verify fail) returned transport error: %v", err)
	}
	if sealCalls.Load() != 0 {
		t.Fatalf("Verify 失败时绝不能调用 secrets.seal，实际=%d", sealCalls.Load())
	}
	if _, found := h.StoreValue(accountsKVKey); found {
		t.Fatal("Verify 失败时绝不能将账号写入 KV")
	}
	docAfterFail, rawFailDoc := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	if strings.Contains(string(rawFailDoc), rawPAT) {
		t.Fatalf("Verify 失败后的设置文档泄露明文 PAT：%s", string(rawFailDoc))
	}

	// 2. Verify 通过后经 secrets.seal 加密落盘，accounts 与 sealed_token 均不含明文。
	verifyAllow.Store(true)
	okReq := makeSettingsActionReq(t, docAfterFail, actionSaveAcct, map[string]any{
		ctrlFormPlatform: string(PlatformGitHub),
		ctrlFormBaseURL:  "https://github.com",
		ctrlFormLabel:    "Work",
		ctrlFormToken:    rawPAT,
	})
	if err := h.TriggerUIAction(okReq); err != nil {
		t.Fatalf("TriggerUIAction save failed: %v", err)
	}
	if sealCalls.Load() != 1 {
		t.Fatalf("Verify 通过后应恰好调用 1 次 secrets.seal，实际=%d", sealCalls.Load())
	}
	rawAccts, found := h.StoreValue(accountsKVKey)
	if !found || strings.Contains(string(rawAccts), rawPAT) {
		t.Fatalf("KV accounts 必须存在且严禁含明文 PAT：%s", string(rawAccts))
	}
	var acctDoc accountsKVDoc
	if err := json.Unmarshal(rawAccts, &acctDoc); err != nil || len(acctDoc.Accounts) != 1 {
		t.Fatalf("decode KV accounts failed: %+v err=%v", acctDoc, err)
	}
	acctID := acctDoc.Accounts[0].ID
	rawSealed, hasSealed := h.StoreValue(SealedTokenKey(acctID))
	if !hasSealed || !strings.Contains(string(rawSealed), testCustomSealPrefix) || strings.Contains(string(rawSealed), rawPAT) {
		t.Fatalf("KV 令牌键必须仅存密文且不含明文：%s", string(rawSealed))
	}

	// 3. 停用账号后，刷新列表与工具查询均严禁调用 secrets.unseal。
	docWithAcct, rawAcctDoc := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	if strings.Contains(string(rawAcctDoc), rawPAT) || strings.Contains(string(rawAcctDoc), testCustomSealPrefix) {
		t.Fatalf("设置页文档严禁回显明文或密文令牌：%s", string(rawAcctDoc))
	}
	toggleID := prefixToggleAcct + accountControlSuffix(acctID)
	disableReq := makeSettingsActionReq(t, docWithAcct, toggleID, map[string]any{toggleID: false})
	if err := h.TriggerUIAction(disableReq); err != nil {
		t.Fatalf("disable account failed: %v", err)
	}
	beforeUnseal := unsealCalls.Load()
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"refresh":true}`),
	}); err != nil {
		t.Fatalf("list while disabled failed: %v", err)
	}
	toolRes, err := h.CallTool(ToolReadPullRequest, map[string]any{
		"account_id": acctID,
		"repo":       "org/app",
		"number":     1,
	})
	if err != nil || !toolRes.Result.IsError {
		t.Fatalf("disabled account read_pull_request should return tool error, got res=%+v err=%v", toolRes.Result, err)
	}
	if unsealCalls.Load() != beforeUnseal {
		t.Fatalf("停用账号期间严禁触发 secrets.unseal，before=%d after=%d", beforeUnseal, unsealCalls.Load())
	}

	// 4. 删除账号必须同步删除 KV 密文键。
	docDisabled, _ := latestDocForSlot(t, h, uischema.SlotNativeSettings)
	delID := prefixDeleteAcct + accountControlSuffix(acctID)
	if err := h.TriggerUIAction(makeSettingsActionReq(t, docDisabled, delID, nil)); err != nil {
		t.Fatalf("delete account failed: %v", err)
	}
	if _, stillHasSealed := h.StoreValue(SealedTokenKey(acctID)); stillHasSealed {
		t.Fatal("删除账号后必须同步清除 KV 中的密文令牌")
	}
}

func TestWorkspaceOriginPinningAndReadStatePersistencePrune(t *testing.T) {
	const pat = "ghp_pinning_secret_1234567890abcdef"
	const acctID = "acc-pin1"
	var firstFetchDone atomic.Bool

	seededAcct := Account{
		ID:       acctID,
		Platform: PlatformGitHub,
		BaseURL:  "https://github.com",
		Label:    "Main",
		Username: "alice",
		Enabled:  true,
	}
	sealedVal := testCustomSealPrefix + base64.StdEncoding.EncodeToString([]byte(pat))

	var sealCalls, unsealCalls atomic.Int32
	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithStore(map[string]any{
			accountsKVKey:          accountsKVDoc{Version: 1, Accounts: []Account{seededAcct}},
			SealedTokenKey(acctID): sealedVal,
		}),
		plugintest.WithGitHandler(func(_ context.Context, req pluginsdk.GitRequest) (pluginsdk.GitResult, error) {
			if req.Op == "remote" {
				return pluginsdk.GitResult{Output: "git@github.com:acme/current-repo.git\n", Branch: "feat/pin"}, nil
			}
			return pluginsdk.GitResult{Branch: "feat/pin"}, nil
		}),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			if strings.Contains(req.URL, "/search/issues") {
				if strings.Contains(req.URL, "review-requested") {
					if firstFetchDone.Load() {
						// 二次刷新移除 #101，验证 Prune 清理历史已读键。
						return pluginsdk.FetchResult{
							Status: 200,
							Body: `{"items":[` +
								`{"number":202,"title":"Current repo PR","state":"open","updated_at":"2026-12-10T08:00:00Z","html_url":"https://github.com/acme/current-repo/pull/202","repository_url":"https://api.github.com/repos/acme/current-repo","user":{"login":"bob"}}` +
								`]}`,
						}, nil
					}
					return pluginsdk.FetchResult{
						Status: 200,
						Body: `{"items":[` +
							`{"number":101,"title":"Newer other repo PR","state":"open","updated_at":"2026-12-12T10:00:00Z","html_url":"https://github.com/acme/other/pull/101","repository_url":"https://api.github.com/repos/acme/other","user":{"login":"bob"}},` +
							`{"number":202,"title":"Older current repo PR","state":"open","updated_at":"2026-12-10T08:00:00Z","html_url":"https://github.com/acme/current-repo/pull/202","repository_url":"https://api.github.com/repos/acme/current-repo","user":{"login":"bob"}}` +
							`]}`,
					}, nil
				}
				return pluginsdk.FetchResult{Status: 200, Body: `{"items":[]}`}, nil
			}
			return pluginsdk.FetchResult{Status: 404, Body: `{}`}, nil
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	// 启动期仅加载元数据，绝不主动 unseal。
	if unsealCalls.Load() != 0 {
		t.Fatalf("启动期不应调用 secrets.unseal，实际=%d", unsealCalls.Load())
	}

	// 1. diff_workspace.list 应将匹配当前工作区 origin 的 #202 置顶（尽管 #101 更新时间更新）。
	listRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"refresh":true}`),
	})
	if err != nil {
		t.Fatalf("diff_workspace.list failed: %v", err)
	}
	var listResp pluginapi.DiffWorkspaceListResponse
	if err := json.Unmarshal(listRaw.Result, &listResp); err != nil {
		t.Fatalf("decode list failed: %v", err)
	}
	if len(listResp.Items) != 2 || listResp.Items[0].Number != 202 || listResp.Items[0].Meta["currentRepo"] != "true" {
		t.Fatalf("当前仓库 PR #202 应置顶并带 currentRepo=true，got=%+v", listResp.Items)
	}

	// 2. 标记 #101 为已读并验证写入 KV；再执行二次刷新移除 #101，验证 Prune 剪枝过期已读键。
	otherID := listResp.Items[1].ID
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCAction,
		Args:      mustMarshalJSON(t, pluginapi.DiffWorkspaceActionRequest{ItemID: otherID, ActionID: dwActionMarkRead}),
	}); err != nil {
		t.Fatalf("mark_read failed: %v", err)
	}
	rawRead1, ok := h.StoreValue(readStateKVKey)
	if !ok || !strings.Contains(string(rawRead1), "acme/other#101") {
		t.Fatalf("expected #101 persisted in read_state KV, got=%s ok=%v", string(rawRead1), ok)
	}

	firstFetchDone.Store(true)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"refresh":true}`),
	}); err != nil {
		t.Fatalf("second refresh failed: %v", err)
	}
	rawRead2, _ := h.StoreValue(readStateKVKey)
	if strings.Contains(string(rawRead2), "acme/other#101") {
		t.Fatalf("Prune 应清理已消失 PR #101 的历史已读键，got=%s", string(rawRead2))
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

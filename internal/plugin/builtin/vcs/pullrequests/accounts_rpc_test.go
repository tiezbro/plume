// accounts_rpc_test.go 回归验证 I25 私有账号 RPC（pr.accounts.*）、AccountView JSON 标签（含 hasToken 零凭据泄露）、
// VerifyAndSaveAccount 同平台同源核对防跨源套用旧令牌、KV 写盘失败回滚一致，以及 I30 OnUIUnmount 精确注销与在途取消。
package pullrequests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestAccountsRPCFullLifecycleJSONTagsAndCacheConsistency(t *testing.T) {
	const rawPAT = "ghp_accounts_rpc_secret_9876543210abcdef"
	var (
		sealCalls   atomic.Int32
		unsealCalls atomic.Int32
		verifyOK    atomic.Bool
	)

	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			switch {
			case strings.HasSuffix(req.URL, "/user"):
				if !verifyOK.Load() {
					return pluginsdk.FetchResult{
						Status: http.StatusUnauthorized,
						Body:   `{"message":"bad token ` + rawPAT + `"}`,
					}, nil
				}
				return pluginsdk.FetchResult{
					Status: http.StatusOK,
					Body:   `{"login":"octocat","name":"Octo Cat","avatar_url":"https://avatars.githubusercontent.com/u/1"}`,
				}, nil
			case strings.Contains(req.URL, "/search/issues"):
				if strings.Contains(req.URL, "review-requested") {
					return pluginsdk.FetchResult{
						Status: http.StatusOK,
						Body: `{"items":[` +
							`{"number":12,"title":"Cache Check PR","state":"open","updated_at":"2026-12-13T09:00:00Z","html_url":"https://github.com/acme/demo/pull/12","repository_url":"https://api.github.com/repos/acme/demo","user":{"login":"bob"}}` +
							`]}`,
					}, nil
				}
				return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"items":[]}`}, nil
			default:
				return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
			}
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	// 1. 初始列表必须返回合法 JSON 空数组 []（非 null）。
	listRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsList,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("pr.accounts.list failed: %v", err)
	}
	if strings.TrimSpace(string(listRaw.Result)) != `{"accounts":[]}` {
		t.Fatalf("expected empty accounts array, got %s", string(listRaw.Result))
	}

	// 2. 新增省略凭据必须被拒（CodeInvalidArgument），且零封存、零外网请求。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSave,
		Args:      json.RawMessage(`{"platform":"github","baseUrl":"https://github.com","label":"Work","enabled":true}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("missing token on create must return InvalidArgument, got %v", err)
	}

	// 3. 验证失败不得落盘、不得调用 secrets.seal，且错误信息绝不回显明文 PAT。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSave,
		Args: mustMarshalJSON(t, map[string]any{
			"platform": "github",
			"baseUrl":  "https://github.com",
			"label":    "Work",
			"token":    rawPAT,
			"enabled":  true,
		}),
	})
	if err == nil {
		t.Fatal("expected verify failure error")
	}
	if strings.Contains(err.Error(), rawPAT) {
		t.Fatalf("verify error leaked plaintext PAT: %v", err)
	}
	if sealCalls.Load() != 0 {
		t.Fatalf("verify failure must not call secrets.seal, got %d", sealCalls.Load())
	}

	// 4. 验证通过后保存成功，返回安全列表且 AccountView 精确具备 hasToken 等 11 个 JSON 字段、零凭据泄露。
	verifyOK.Store(true)
	saveRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSave,
		Args: mustMarshalJSON(t, map[string]any{
			"platform": "github",
			"baseUrl":  "https://github.com",
			"label":    "Work",
			"token":    rawPAT,
			"enabled":  true,
		}),
	})
	if err != nil {
		t.Fatalf("pr.accounts.save failed: %v", err)
	}
	rawStr := string(saveRaw.Result)
	if strings.Contains(rawStr, rawPAT) || strings.Contains(rawStr, testCustomSealPrefix) {
		t.Fatalf("save response leaked credential: %s", rawStr)
	}
	var rawObj struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err := json.Unmarshal(saveRaw.Result, &rawObj); err != nil || len(rawObj.Accounts) != 1 {
		t.Fatalf("decode raw accounts response failed: err=%v raw=%s", err, rawStr)
	}
	wantKeys := []string{
		"id", "platform", "baseUrl", "label", "username",
		"displayName", "avatarUrl", "enabled", "createdAt", "updatedAt", "hasToken",
	}
	for _, k := range wantKeys {
		if _, exists := rawObj.Accounts[0][k]; !exists {
			t.Fatalf("AccountView JSON missing expected key %q, got=%v", k, rawObj.Accounts[0])
		}
	}
	if _, badUpper := rawObj.Accounts[0]["HasToken"]; badUpper {
		t.Fatalf("AccountView JSON must use lowercase hasToken tag, got HasToken: %v", rawObj.Accounts[0])
	}
	if hasTok, ok := rawObj.Accounts[0]["hasToken"].(bool); !ok || !hasTok {
		t.Fatalf("expected hasToken=true, got %#v", rawObj.Accounts[0]["hasToken"])
	}
	for _, forbidden := range []string{"token", "sealed", "sealedToken", "secret"} {
		if _, bad := rawObj.Accounts[0][forbidden]; bad {
			t.Fatalf("AccountView JSON must never expose %q: %v", forbidden, rawObj.Accounts[0])
		}
	}
	acctID, _ := rawObj.Accounts[0]["id"].(string)

	// 5. 刷新列表填充缓存，再通过 pr.accounts.set_enabled 停用账号：验证缓存立即清空且后续不再触发 unseal。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"refresh":true}`),
	}); err != nil {
		t.Fatalf("diff_workspace.list failed: %v", err)
	}
	disRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSetEnabled,
		Args:      mustMarshalJSON(t, map[string]any{"id": acctID, "enabled": false}),
	})
	if err != nil {
		t.Fatalf("pr.accounts.set_enabled(false) failed: %v", err)
	}
	var disResp accountsListResponse
	if err := json.Unmarshal(disRaw.Result, &disResp); err != nil || len(disResp.Accounts) != 1 || disResp.Accounts[0].Enabled {
		t.Fatalf("expected disabled account in response, got %+v err=%v", disResp, err)
	}
	unsealBefore := unsealCalls.Load()
	afterDisListRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"refresh":false}`),
	})
	if err != nil {
		t.Fatalf("diff_workspace.list after disable failed: %v", err)
	}
	var afterDisList pluginapi.DiffWorkspaceListResponse
	if err := json.Unmarshal(afterDisListRaw.Result, &afterDisList); err != nil || len(afterDisList.Items) != 0 {
		t.Fatalf("disabled account PR cache must be invalidated, got %+v err=%v", afterDisList, err)
	}
	if unsealCalls.Load() != unsealBefore {
		t.Fatalf("disabled account must not unseal, before=%d after=%d", unsealBefore, unsealCalls.Load())
	}

	// 6. 删除账号：返回空安全列表并同步删除 KV 密文键。
	delRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsDelete,
		Args:      mustMarshalJSON(t, map[string]any{"id": acctID}),
	})
	if err != nil {
		t.Fatalf("pr.accounts.delete failed: %v", err)
	}
	if strings.TrimSpace(string(delRaw.Result)) != `{"accounts":[]}` {
		t.Fatalf("expected empty accounts after delete, got %s", string(delRaw.Result))
	}
	if _, stillSealed := h.StoreValue(SealedTokenKey(acctID)); stillSealed {
		t.Fatal("deleting account must remove sealed token from KV")
	}

	// 7. 手势辅助 RPC：open_page 与 open_token_url 校验手势并触发受控 HostAction。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsOpenPage,
		Args:      json.RawMessage(`{"gestureToken":"gst-open-page-1"}`),
	}); err != nil {
		t.Fatalf("pr.accounts.open_page failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsOpenTokenURL,
		Args:      json.RawMessage(`{"platform":"github","baseUrl":"https://github.com","gestureToken":"gst-open-tok-1"}`),
	}); err != nil {
		t.Fatalf("pr.accounts.open_token_url failed: %v", err)
	}
	acts := h.HostActions()
	var navActs []uischema.HostAction
	var badgeCounts []float64
	for _, act := range acts {
		if act.Kind == uischema.HostActionSetBadge && act.Target == RailPageID {
			if c, ok := act.Payload["count"].(float64); ok {
				badgeCounts = append(badgeCounts, c)
			}
			continue
		}
		navActs = append(navActs, act)
	}
	if len(badgeCounts) < 2 || badgeCounts[0] != 1 || badgeCounts[len(badgeCounts)-1] != 0 {
		t.Fatalf("expected waiting review badge to sync 1 -> 0 across refresh and disable/delete, got %v (all=%+v)", badgeCounts, acts)
	}
	if len(navActs) != 2 ||
		navActs[0].Kind != uischema.HostActionOpenPanel || navActs[0].Target != RailPageID ||
		navActs[1].Kind != uischema.HostActionOpenExternal || !strings.HasPrefix(navActs[1].Target, "https://github.com/settings/tokens/new") {
		t.Fatalf("unexpected host actions from open_page/open_token_url: %+v", navActs)
	}
}

func TestVerifyAndSaveAccountRejectsCrossPlatformAndCrossOriginTokenReuse(t *testing.T) {
	const (
		acctID = "acc-origin-1"
		pat    = "glpat-origin_guard_secret_1234567890"
	)
	var (
		sealCalls   atomic.Int32
		unsealCalls atomic.Int32
		fetchCalls  atomic.Int32
	)
	seeded := Account{
		ID:       acctID,
		Platform: PlatformGitLab,
		BaseURL:  "https://git.example.com/team",
		Label:    "Corp GitLab",
		Username: "alice",
		Enabled:  true,
	}
	sealedVal := testCustomSealPrefix + base64.StdEncoding.EncodeToString([]byte(pat))

	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithStore(map[string]any{
			accountsKVKey:          accountsKVDoc{Version: 1, Accounts: []Account{seeded}},
			SealedTokenKey(acctID): sealedVal,
		}),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			fetchCalls.Add(1)
			if strings.Contains(req.URL, "/api/v4/user") {
				return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"username":"alice","name":"Alice"}`}, nil
			}
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	rejectedCases := []struct {
		name     string
		id       string
		platform string
		baseURL  string
		wantCode pluginapi.Code
	}{
		{
			name:     "nonexistent_account",
			id:       "acc-missing",
			platform: string(PlatformGitLab),
			baseURL:  "https://git.example.com/team",
			wantCode: pluginapi.CodeNotFound,
		},
		{
			name:     "cross_platform_same_host",
			id:       acctID,
			platform: string(PlatformGitea),
			baseURL:  "https://git.example.com/team",
			wantCode: pluginapi.CodeInvalidArgument,
		},
		{
			name:     "cross_host_attacker_origin",
			id:       acctID,
			platform: string(PlatformGitLab),
			baseURL:  "https://attacker.example.net/team",
			wantCode: pluginapi.CodeInvalidArgument,
		},
		{
			name:     "cross_port_origin",
			id:       acctID,
			platform: string(PlatformGitLab),
			baseURL:  "https://git.example.com:8443/team",
			wantCode: pluginapi.CodeInvalidArgument,
		},
		{
			name:     "cross_scheme_downgrade",
			id:       acctID,
			platform: string(PlatformGitLab),
			baseURL:  "http://git.example.com/team",
			wantCode: pluginapi.CodeInvalidArgument,
		},
	}

	for _, tc := range rejectedCases {
		t.Run(tc.name, func(t *testing.T) {
			beforeUnseal := unsealCalls.Load()
			beforeFetch := fetchCalls.Load()
			_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
				SurfaceID: settingsSlotID,
				Method:    rpcAccountsSave,
				Args: mustMarshalJSON(t, map[string]any{
					"id":       tc.id,
					"platform": tc.platform,
					"baseUrl":  tc.baseURL,
					"label":    "Edited",
					"enabled":  true,
				}),
			})
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || perr.Code != tc.wantCode {
				t.Fatalf("expected error code %s, got %v", tc.wantCode, err)
			}
			if unsealCalls.Load() != beforeUnseal {
				t.Fatalf("rejected token reuse must NEVER call secrets.unseal (before=%d after=%d)", beforeUnseal, unsealCalls.Load())
			}
			if fetchCalls.Load() != beforeFetch {
				t.Fatalf("rejected token reuse must NEVER send outbound HTTP request (before=%d after=%d)", beforeFetch, fetchCalls.Load())
			}
		})
	}

	// 同平台且规范化来源一致（大小写域名 + 默认端口 443 + 实例子路径变更）允许省略令牌复用旧密文并完成验真保存。
	saveRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSave,
		Args: mustMarshalJSON(t, map[string]any{
			"id":       acctID,
			"platform": string(PlatformGitLab),
			"baseUrl":  "https://GIT.EXAMPLE.COM:443/team-v2",
			"label":    "Corp GitLab v2",
			"enabled":  true,
		}),
	})
	if err != nil {
		t.Fatalf("same-platform same-origin edit without token should succeed, got %v", err)
	}
	if unsealCalls.Load() != 1 || fetchCalls.Load() != 1 || sealCalls.Load() != 0 {
		t.Fatalf("expected 1 unseal, 1 verify fetch, 0 re-seal; got unseal=%d fetch=%d seal=%d",
			unsealCalls.Load(), fetchCalls.Load(), sealCalls.Load())
	}
	var resp accountsListResponse
	if err := json.Unmarshal(saveRaw.Result, &resp); err != nil || len(resp.Accounts) != 1 {
		t.Fatalf("decode save response failed: %+v err=%v", resp, err)
	}
	if resp.Accounts[0].Label != "Corp GitLab v2" || !resp.Accounts[0].HasToken {
		t.Fatalf("expected updated label and HasToken=true, got %+v", resp.Accounts[0])
	}
}

func TestAccountsSaveStoreWriteFailureRollsBackSealedToken(t *testing.T) {
	const rawPAT = "ghp_rollback_secret_1234567890abcdef"
	var (
		sealCalls   atomic.Int32
		unsealCalls atomic.Int32
		failAcctsKV atomic.Bool
	)
	failAcctsKV.Store(true)

	srv, _ := NewServer(pluginapi.Identity{})
	kvMem := map[string]json.RawMessage{}
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			if strings.HasSuffix(req.URL, "/user") {
				return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"login":"octocat","name":"Octo"}`}, nil
			}
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapStoreWrite, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			}
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad store payload")
			}
			switch req.Action {
			case "set":
				if in.Key == accountsKVKey && failAcctsKV.Load() {
					return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "simulated accounts kv write failure")
				}
				kvMem[in.Key] = append(json.RawMessage(nil), in.Value...)
			case "delete":
				delete(kvMem, in.Key)
			}
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsSave,
		Args: mustMarshalJSON(t, map[string]any{
			"platform": "github",
			"baseUrl":  "https://github.com",
			"label":    "ShouldRollback",
			"token":    rawPAT,
			"enabled":  true,
		}),
	})
	if err == nil {
		t.Fatal("expected accounts KV write failure to fail save RPC")
	}
	if strings.Contains(err.Error(), rawPAT) {
		t.Fatalf("KV failure error leaked plaintext PAT: %v", err)
	}
	// 确认孤立密文键已被回滚清理，且列表仍为空。
	for k := range kvMem {
		if strings.HasPrefix(k, sealedTokenKVPrefix) {
			t.Fatalf("orphaned sealed token key %q was not rolled back after accounts KV failure", k)
		}
	}
	listRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSlotID,
		Method:    rpcAccountsList,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil || strings.TrimSpace(string(listRaw.Result)) != `{"accounts":[]}` {
		t.Fatalf("accounts list must remain empty after rollback, got %s err=%v", string(listRaw.Result), err)
	}
}

func TestUIUnmountExactSurfaceMountSeqAndCancelsInFlightWork(t *testing.T) {
	startedVerify := make(chan struct{}, 1)
	canceledVerify := make(chan struct{}, 1)

	ps := &pluginServer{
		service:         NewService(time.Now),
		readyCh:         make(chan struct{}),
		locale:          pluginapi.LocaleZhHans,
		revs:            make(map[string]uint64),
		mountedSurfaces: make(map[string]mountedSurface),
	}
	srv := pluginsdk.New(normalizeIdentity(pluginapi.Identity{}))
	_ = srv.OnStarted(ps.handleStarted)
	_ = srv.OnUIMount(ps.handleUIMount)
	_ = srv.OnUIUnmount(ps.handleUIUnmount)
	_ = srv.OnUIRPC(ps.handleUIRPC)

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithFetchHandler(func(ctx context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			if strings.HasSuffix(req.URL, "/user") {
				select {
				case startedVerify <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case canceledVerify <- struct{}{}:
				default:
				}
				return pluginsdk.FetchResult{}, ctx.Err()
			}
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}),
	)

	// 1. 未知槽位必须返回 CodeNotFound。
	err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "bad-surface",
		SlotID:    "unknown-slot",
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("unknown slot must return CodeNotFound, got %v", err)
	}

	// 2. 挂载 settings(seq=1)，再重挂 settings(seq=2)：旧序号 1 的迟到卸载绝不注销新序号 2。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI seq=1 failed: %v", err)
	}
	ctx1 := ps.mountedSurfaceCtx(settingsSlotID)
	if ctx1 == nil {
		t.Fatal("expected mounted surface ctx for seq=1")
	}

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI seq=2 failed: %v", err)
	}
	if ctx1.Err() == nil {
		t.Fatal("remount seq=2 must cancel previous mount seq=1 context")
	}
	ctx2 := ps.mountedSurfaceCtx(settingsSlotID)
	if ctx2 == nil || ctx2.Err() != nil {
		t.Fatal("expected active context for seq=2")
	}

	// 迟到旧卸载 seq=1 必须被忽略。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: settingsSlotID,
		MountSeq:  1,
		Reason:    "stale",
	}); err != nil {
		t.Fatalf("stale UnmountUI failed: %v", err)
	}
	mounted, unmounted := ps.surfaceLifecycleSnapshot()
	if mounted != 1 || unmounted != 0 || ctx2.Err() != nil {
		t.Fatalf("stale unmount must not clear seq=2: mounted=%d unmounted=%d ctx2Err=%v", mounted, unmounted, ctx2.Err())
	}

	// 3. 在 seq=2 活跃期发起耗时验证 RPC，随后精准卸载 (settings, seq=2) 应立即取消在途请求并注销表面追踪。
	rpcErrCh := make(chan error, 1)
	go func() {
		_, rpcErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: settingsSlotID,
			Method:    rpcAccountsSave,
			Args: mustMarshalJSON(t, map[string]any{
				"platform": "github",
				"baseUrl":  "https://github.com",
				"label":    "InFlight",
				"token":    "ghp_inflight_unmount_1234567890abcd",
				"enabled":  true,
			}),
		})
		rpcErrCh <- rpcErr
	}()

	select {
	case <-startedVerify:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight verify request to start")
	}

	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: settingsSlotID,
		MountSeq:  2,
		Reason:    "closed",
	}); err != nil {
		t.Fatalf("UnmountUI seq=2 failed: %v", err)
	}

	select {
	case <-canceledVerify:
	case <-time.After(3 * time.Second):
		t.Fatal("OnUIUnmount must cancel in-flight verify request bound to the surface")
	}
	select {
	case rpcErr := <-rpcErrCh:
		if rpcErr == nil {
			t.Fatal("expected canceled in-flight save RPC to return error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for canceled RPC goroutine to finish")
	}

	mounted, unmounted = ps.surfaceLifecycleSnapshot()
	if mounted != 0 || unmounted != 1 || ctx2.Err() == nil {
		t.Fatalf("expected surface fully unmounted after exact seq=2 unmount: mounted=%d unmounted=%d ctx2Err=%v",
			mounted, unmounted, ctx2.Err())
	}
}

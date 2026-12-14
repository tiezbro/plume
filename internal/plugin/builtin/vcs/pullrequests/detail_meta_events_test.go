// detail_meta_events_test.go 回归验证 Audit-2B-1 定点修复项：
// MF-03 pr.open_settings 手势校验与 HostAction 跳转、MF-04 有界 Item.Meta / system 评论过滤 / pr.detail_meta 冻结契约，
// 以及 MF-07 账号变更向全部已挂载原生表面发送 pr.accounts.changed 定向通知（含 MountSeq 与递增正 Revision）。
package pullrequests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestOpenSettingsRPCRequiresGestureAndEmitsHostAction(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, plugintest.WithAllCapabilities())

	// 1. 缺少手势令牌必须拒绝（CodeInvalidArgument），零 HostAction。
	_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcOpenSettings,
		Args:      json.RawMessage(`{"section":"hosting"}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("missing gestureToken must fail with InvalidArgument, got %v", err)
	}
	if len(h.HostActions()) != 0 {
		t.Fatalf("rejected pr.open_settings must not emit HostAction, got %+v", h.HostActions())
	}

	// 2. 携带有效手势令牌应通过受控 HostActionOpenPanel 打开设置槽位。
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: PageSidebarSlotID,
		Method:    rpcOpenSettings,
		Args:      json.RawMessage(`{"section":"hosting","gestureToken":"gst-open-settings-1"}`),
	})
	if err != nil {
		t.Fatalf("pr.open_settings failed: %v", err)
	}
	if strings.TrimSpace(string(resp.Result)) != `{"ok":true}` {
		t.Fatalf("unexpected pr.open_settings result: %s", string(resp.Result))
	}
	acts := h.HostActions()
	if len(acts) != 1 || acts[0].Kind != uischema.HostActionOpenPanel || acts[0].Target != settingsSlotID ||
		acts[0].GestureToken != "gst-open-settings-1" {
		t.Fatalf("unexpected HostAction for pr.open_settings: %+v", acts)
	}
	if acts[0].Payload["slotKind"] != string(pluginapi.UISlotNativeSettings) || acts[0].Payload["slotId"] != settingsSlotID {
		t.Fatalf("unexpected HostAction payload: %+v", acts[0].Payload)
	}
}

func TestItemMetaBoundedKeysSystemCommentFilterAndDetailMetaRPC(t *testing.T) {
	const (
		acctID = "acc-meta-1"
		pat    = "ghp_detail_meta_secret_1234567890abcdef"
	)
	var detailFetches atomic.Int32

	h := seedTestGitHubHarness(t, acctID, pat, func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
		switch {
		case strings.Contains(req.URL, "/search/issues"):
			if strings.Contains(req.URL, "review-requested") {
				return pluginsdk.FetchResult{
					Status: http.StatusOK,
					Body: `{"items":[` +
						`{"number":42,"title":"Add meta","state":"open","comments":3,` +
						`"created_at":"2026-12-10T08:00:00Z","updated_at":"2026-12-13T10:00:00Z",` +
						`"html_url":"https://github.com/acme/demo/pull/42",` +
						`"repository_url":"https://api.github.com/repos/acme/demo","user":{"login":"alice"}}` +
						`]}`,
				}, nil
			}
			return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"items":[]}`}, nil

		case strings.HasSuffix(req.URL, "/repos/acme/demo/pulls/42") && req.Headers["Accept"] == "application/vnd.github.v3.diff":
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body:   "diff --git a/main.go b/main.go\n@@ -1 +1 @@\n-old\n+new\n",
			}, nil

		case strings.HasSuffix(req.URL, "/repos/acme/demo/pulls/42"):
			detailFetches.Add(1)
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body: `{"number":42,"title":"Add meta","body":"PR description","state":"open","mergeable":false,` +
					`"comments":3,"changed_files":1,"additions":1,"deletions":1,` +
					`"created_at":"2026-12-10T08:00:00Z","updated_at":"2026-12-13T10:00:00Z",` +
					`"html_url":"https://github.com/acme/demo/pull/42","user":{"login":"alice"},` +
					`"head":{"ref":"feat/meta","sha":"deadbeef12345678"},"base":{"ref":"main"},` +
					`"labels":[{"name":"bug"},{"name":"p1"}],` +
					`"requested_reviewers":[{"login":"carol"}]}`,
			}, nil

		case strings.Contains(req.URL, "/pulls/42/reviews"):
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body: `[{"id":501,"state":"APPROVED","body":"Looks great!","submitted_at":"2026-12-13T11:00:00Z","user":{"login":"bob"}},` +
					`{"id":502,"state":"CHANGES_REQUESTED","body":"Fix edge case ` + pat + `","submitted_at":"2026-12-13T12:00:00Z","user":{"login":"carol"}}]`,
			}, nil

		case strings.Contains(req.URL, "/pulls/42/commits"):
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body: `[{"sha":"1111aaaa","commit":{"message":"feat: first commit\n\nbody","author":{"name":"Alice","date":"2026-12-11T09:00:00Z"}},"author":{"login":"alice"}},` +
					`{"sha":"2222bbbb","commit":{"message":"fix: redact ` + pat + `","author":{"name":"Alice","date":"2026-12-12T09:00:00Z"}},"author":{"login":"alice"}}]`,
			}, nil

		case strings.Contains(req.URL, "/issues/42/comments"):
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body:   `[{"id":101,"body":"Normal comment","created_at":"2026-12-12T10:00:00Z","user":{"login":"dave"}}]`,
			}, nil

		case strings.Contains(req.URL, "/check-runs"):
			return pluginsdk.FetchResult{
				Status: http.StatusOK,
				Body:   `{"check_runs":[{"name":"ci","status":"completed","conclusion":"success"}]}`,
			}, nil

		default:
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}
	})

	// 1. diff_workspace.list 返回有界 Meta 键且严格通过 Validate。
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
		t.Fatalf("decode list: %v", err)
	}
	if err := listResp.Validate(); err != nil {
		t.Fatalf("list response failed pluginapi Validate: %v", err)
	}
	if len(listResp.Items) != 1 {
		t.Fatalf("expected 1 PR item, got %d", len(listResp.Items))
	}
	itemMeta := listResp.Items[0].Meta
	if itemMeta["accountLabel"] != "Main" || itemMeta["createdAtUnix"] == "" || itemMeta["commentCount"] != "3" {
		t.Fatalf("list item missing bounded Meta keys: %+v", itemMeta)
	}

	// 2. diff_workspace.detail 填充 reviewState/mergeable/headSha 等全部 6 项有界 Meta 键，且严格通过 Validate。
	detRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    pluginapi.DiffWorkspaceRPCDetail,
		Args:      mustMarshalJSON(t, pluginapi.DiffWorkspaceDetailRequest{ItemID: listResp.Items[0].ID}),
	})
	if err != nil {
		t.Fatalf("diff_workspace.detail failed: %v", err)
	}
	var detResp pluginapi.DiffWorkspaceDetailResponse
	if err := json.Unmarshal(detRaw.Result, &detResp); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if err := detResp.Validate(); err != nil {
		t.Fatalf("detail response failed pluginapi Validate: %v", err)
	}
	detMeta := detResp.Item.Meta
	if detMeta["reviewState"] != "CHANGES_REQUESTED" ||
		detMeta["accountLabel"] != "Main" ||
		detMeta["mergeable"] != "CONFLICTING" ||
		detMeta["createdAtUnix"] == "" ||
		detMeta["commentCount"] != "3" ||
		detMeta["headSha"] != "deadbeef12345678" {
		t.Fatalf("detail item missing expected bounded Meta keys: %+v", detMeta)
	}

	// 3. pr.detail_meta 命中缓存（0 次额外拉取）并严格按冻结契约返回 labels/reviewers/commits/commentReviewStates 且零泄露 PAT。
	fetchesBefore := detailFetches.Load()
	metaRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcDetailMeta,
		Args:      json.RawMessage(`{"accountId":"acc-meta-1","owner":"acme","repo":"demo","number":42}`),
	})
	if err != nil {
		t.Fatalf("pr.detail_meta failed: %v", err)
	}
	if detailFetches.Load() != fetchesBefore {
		t.Fatalf("pr.detail_meta after diff_workspace.detail should hit cache, fetches before=%d after=%d", fetchesBefore, detailFetches.Load())
	}
	if strings.Contains(string(metaRaw.Result), pat) {
		t.Fatalf("pr.detail_meta leaked PAT: %s", string(metaRaw.Result))
	}
	var metaResp prDetailMetaResponse
	if err := json.Unmarshal(metaRaw.Result, &metaResp); err != nil {
		t.Fatalf("decode pr.detail_meta: %v", err)
	}
	if metaResp.AccountLabel != "Main" || metaResp.Mergeable != "CONFLICTING" ||
		metaResp.HeadSHA != "deadbeef12345678" || metaResp.CreatedAtUnix == 0 || metaResp.CommentCount != 3 {
		t.Fatalf("unexpected pr.detail_meta scalar fields: %+v", metaResp)
	}
	if len(metaResp.Labels) != 2 || metaResp.Labels[0] != "bug" || metaResp.Labels[1] != "p1" {
		t.Fatalf("unexpected labels: %+v", metaResp.Labels)
	}
	if len(metaResp.Reviewers) != 2 || metaResp.Reviewers[0].Login != "carol" || metaResp.Reviewers[0].State != "CHANGES_REQUESTED" {
		t.Fatalf("unexpected reviewers: %+v", metaResp.Reviewers)
	}
	if len(metaResp.Commits) != 2 || metaResp.Commits[0].SHA != "1111aaaa" || metaResp.Commits[0].Message != "feat: first commit" ||
		metaResp.Commits[0].Author != "alice" || metaResp.Commits[0].CreatedAtUnix == 0 {
		t.Fatalf("unexpected commits: %+v", metaResp.Commits)
	}
	if metaResp.CommentReviewStates["review-501"] != "APPROVED" || metaResp.CommentReviewStates["review-502"] != "CHANGES_REQUESTED" {
		t.Fatalf("unexpected commentReviewStates: %+v", metaResp.CommentReviewStates)
	}

	// 4. 校验 system 评论在 buildDiffWorkspaceComments 与 buildPRDetailMetaResponse 中均被过滤，且非 system 评论 ID 对齐。
	mixed := []PRComment{
		{ID: "sys-1", Author: "bot", Body: "changed title", Kind: "system", ReviewState: "COMMENTED"},
		{ID: "", Author: "bob", Body: "real review note", Kind: "review", ReviewState: "APPROVED"},
	}
	gotCmts := buildDiffWorkspaceComments(mixed)
	if len(gotCmts) != 1 || gotCmts[0].Body != "real review note" || gotCmts[0].ID != "cmt-2" {
		t.Fatalf("system comments must be filtered while preserving canonical IDs, got %+v", gotCmts)
	}
	var ps pluginServer
	gotMeta := ps.buildPRDetailMetaResponse(acctID, PRDetail{Comments: mixed})
	if len(gotMeta.CommentReviewStates) != 1 || gotMeta.CommentReviewStates["cmt-2"] != "APPROVED" {
		t.Fatalf("commentReviewStates must filter system comments and align IDs, got %+v", gotMeta.CommentReviewStates)
	}
}

func TestAccountsMutationPublishesTargetedChangedEventToMountedNativeSurfaces(t *testing.T) {
	const rawPAT = "ghp_notify_changed_secret_1234567890"
	var sealCalls, unsealCalls atomic.Int32

	srv, _ := NewServer(pluginapi.Identity{})
	opts := []plugintest.Option{
		plugintest.WithAllCapabilities(),
		plugintest.WithFetchHandler(func(_ context.Context, req pluginsdk.FetchRequest) (pluginsdk.FetchResult, error) {
			if strings.HasSuffix(req.URL, "/user") {
				return pluginsdk.FetchResult{Status: http.StatusOK, Body: `{"login":"octocat","name":"Octo"}`}, nil
			}
			return pluginsdk.FetchResult{Status: http.StatusNotFound, Body: `{}`}, nil
		}),
	}
	opts = append(opts, newTrackedSecretHandlers(&sealCalls, &unsealCalls)...)
	h := plugintest.New(t, srv, opts...)

	const (
		pageSurfID     = "page:plume.pull-requests:pull-requests"
		sidebarSurfID  = "sidebar:plume.pull-requests:pull-requests-sidebar"
		settingsSurfID = "settings:plume.pull-requests:settings"
	)
	for _, req := range []pluginapi.UIMountRequest{
		{SurfaceID: pageSurfID, SlotID: RailPageID, Kind: pluginapi.UISlotPage, MountSeq: 11},
		{SurfaceID: sidebarSurfID, SlotID: PageSidebarSlotID, Kind: pluginapi.UISlotPageSidebar, MountSeq: 12},
		{SurfaceID: settingsSurfID, SlotID: settingsSlotID, Kind: pluginapi.UISlotNativeSettings, MountSeq: 13},
	} {
		if err := h.MountUI(req); err != nil {
			t.Fatalf("MountUI %s failed: %v", req.SurfaceID, err)
		}
	}

	collectChanged := func(surfaceID string) []pluginapi.UIPublishBody {
		var out []pluginapi.UIPublishBody
		for _, pub := range h.PublishedUIs() {
			if pub.Event == eventAccountsChanged && pub.SurfaceID == surfaceID {
				out = append(out, pub)
			}
		}
		return out
	}

	// 1. 只读 pr.accounts.list 绝不触发 pr.accounts.changed。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurfID,
		Method:    rpcAccountsList,
		Args:      json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("pr.accounts.list failed: %v", err)
	}
	if len(collectChanged(pageSurfID)) != 0 || len(collectChanged(sidebarSurfID)) != 0 {
		t.Fatal("read-only pr.accounts.list must not emit pr.accounts.changed")
	}

	// 2. pr.accounts.save 成功后向全部 3 个已挂载原生表面发送定向事件（带 SurfaceID/SlotID/MountSeq/正 Revision）。
	saveRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurfID,
		Method:    rpcAccountsSave,
		Args: mustMarshalJSON(t, map[string]any{
			"platform": "github",
			"baseUrl":  "https://github.com",
			"label":    "Broadcast",
			"token":    rawPAT,
			"enabled":  true,
		}),
	})
	if err != nil {
		t.Fatalf("pr.accounts.save failed: %v", err)
	}
	var savedResp accountsListResponse
	if err := json.Unmarshal(saveRaw.Result, &savedResp); err != nil || len(savedResp.Accounts) != 1 {
		t.Fatalf("decode save resp failed: %+v err=%v", savedResp, err)
	}
	acctID := savedResp.Accounts[0].ID

	for _, want := range []struct {
		surf string
		slot string
		seq  uint64
	}{
		{pageSurfID, RailPageID, 11},
		{sidebarSurfID, PageSidebarSlotID, 12},
		{settingsSurfID, settingsSlotID, 13},
	} {
		evs := collectChanged(want.surf)
		if len(evs) != 1 {
			t.Fatalf("expected 1 pr.accounts.changed for %s after save, got %d", want.surf, len(evs))
		}
		if evs[0].SlotID != want.slot || evs[0].MountSeq != want.seq || evs[0].Revision != 1 ||
			!bytes.Equal(bytes.TrimSpace(evs[0].Payload), []byte("{}")) {
			t.Fatalf("invalid pr.accounts.changed body for %s: %+v", want.surf, evs[0])
		}
	}

	// 3. 卸载 pageSurfID 后再调用 set_enabled 与 delete：已卸载表面不再收到通知，剩余表面 Revision 严格递增。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: pageSurfID,
		MountSeq:  11,
		Reason:    "closed",
	}); err != nil {
		t.Fatalf("UnmountUI page failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurfID,
		Method:    rpcAccountsSetEnabled,
		Args:      mustMarshalJSON(t, map[string]any{"id": acctID, "enabled": false}),
	}); err != nil {
		t.Fatalf("pr.accounts.set_enabled failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: settingsSurfID,
		Method:    rpcAccountsDelete,
		Args:      mustMarshalJSON(t, map[string]any{"id": acctID}),
	}); err != nil {
		t.Fatalf("pr.accounts.delete failed: %v", err)
	}

	if gotPage := collectChanged(pageSurfID); len(gotPage) != 1 {
		t.Fatalf("unmounted page must not receive further pr.accounts.changed, got %d", len(gotPage))
	}
	sidebarEvs := collectChanged(sidebarSurfID)
	if len(sidebarEvs) != 3 || sidebarEvs[0].Revision != 1 || sidebarEvs[1].Revision != 2 || sidebarEvs[2].Revision != 3 {
		t.Fatalf("sidebar should receive 3 strictly increasing pr.accounts.changed events, got %+v", sidebarEvs)
	}
}

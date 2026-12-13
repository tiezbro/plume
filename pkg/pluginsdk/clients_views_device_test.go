// clients_views_device_test.go 验证 MediaClient.List/ListMeta、diff_workspace 与 media_gallery
// ui.rpc 分发器及 NewAttachMediaDraftAction 端到端行为与边界反例。
package pluginsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestMediaClientListAndListMeta(t *testing.T) {
	var seenActions []string
	var badMetaMode bool

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.mediameta", Version: "1.0.0"})
	if err := srv.Tool("probe_media", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var nilMedia *pluginsdk.MediaClient
		if _, err := nilMedia.List(ctx); err == nil {
			t.Errorf("expected nil MediaClient.List rejected")
		}
		if _, err := nilMedia.ListMeta(ctx, pluginapi.MediaListMetaRequest{}); err == nil {
			t.Errorf("expected nil MediaClient.ListMeta rejected")
		}
		if _, err := run.Media().ListMeta(ctx, pluginapi.MediaListMetaRequest{Limit: pluginapi.MaxViewListLimit + 1}); err == nil {
			t.Errorf("expected oversized ListMeta limit rejected locally")
		}

		refs, err := run.Media().List(ctx)
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		meta, err := run.Host.Media().ListMeta(ctx, pluginapi.MediaListMetaRequest{
			SessionID: "sess-1",
			Offset:    0,
			Limit:     20,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		badMetaMode = true
		_, badErr := run.Media().ListMeta(ctx, pluginapi.MediaListMetaRequest{SessionID: "sess-1"})
		var perr *pluginapi.Error
		if !errors.As(badErr, &perr) || perr.Code != pluginapi.CodeInvalidResult {
			t.Errorf("expected CodeInvalidResult on malformed list_meta response, got %v", badErr)
		}

		out, _ := json.Marshal(map[string]any{"refs": refs, "meta": meta})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(pluginapi.CapMediaRW),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			switch req.Action {
			case "list":
				b, _ := json.Marshal(map[string]any{
					"mediaRefs": []string{"media://sess-1/a.png", "media://sess-1/b.png"},
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case "list_meta":
				if badMetaMode {
					b, _ := json.Marshal(pluginapi.MediaListMetaResponse{
						Items: []pluginapi.MediaMetaItem{{MediaRef: "media://../escape.png"}},
					})
					return pluginapi.CapabilityResult{Data: b}, nil
				}
				b, _ := json.Marshal(pluginapi.MediaListMetaResponse{
					SessionID: "sess-1",
					Items: []pluginapi.MediaMetaItem{{
						MediaRef:      "media://sess-1/a.png",
						ThumbRef:      "media://sess-1/a-thumb.webp",
						SessionID:     "sess-1",
						MIME:          "image/png",
						Size:          4096,
						Width:         512,
						Height:        512,
						UpdatedAtUnix: 1700000100,
					}},
					Total:   2,
					Offset:  0,
					Limit:   20,
					HasMore: true,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("probe_media", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool probe_media failed: %v", err)
	}
	if len(seenActions) != 3 || seenActions[0] != "list" || seenActions[1] != "list_meta" || seenActions[2] != "list_meta" {
		t.Fatalf("unexpected media.rw actions: %v", seenActions)
	}

	var decoded struct {
		Refs []string                        `json:"refs"`
		Meta pluginapi.MediaListMetaResponse `json:"meta"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal tool output: %v", err)
	}
	if len(decoded.Refs) != 2 || decoded.Refs[0] != "media://sess-1/a.png" {
		t.Fatalf("unexpected refs: %+v", decoded.Refs)
	}
	if decoded.Meta.Total != 2 || !decoded.Meta.HasMore || len(decoded.Meta.Items) != 1 || decoded.Meta.Items[0].Width != 512 {
		t.Fatalf("unexpected meta response: %+v", decoded.Meta)
	}
}

func TestDispatchDiffWorkspaceAndMediaGalleryRPC(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.views", Version: "1.0.0"})
	unread := false

	diffHandlers := pluginsdk.DiffWorkspaceRPCHandlers{
		List: func(_ context.Context, req pluginapi.DiffWorkspaceListRequest, _ *pluginsdk.Host) (pluginapi.DiffWorkspaceListResponse, error) {
			if req.Query == "bad-resp" {
				return pluginapi.DiffWorkspaceListResponse{
					Items: []pluginapi.DiffWorkspaceItem{{ID: "i1", Title: "bad", URL: "javascript:alert(1)"}},
				}, nil
			}
			return pluginapi.DiffWorkspaceListResponse{
				Items:  nil, // 验证分发器自动将 nil 切片归一化为 []
				Total:  0,
				Offset: req.Offset,
				Limit:  req.Limit,
			}, nil
		},
		Detail: func(_ context.Context, req pluginapi.DiffWorkspaceDetailRequest, _ *pluginsdk.Host) (pluginapi.DiffWorkspaceDetailResponse, error) {
			return pluginapi.DiffWorkspaceDetailResponse{
				Item:       pluginapi.DiffWorkspaceItem{ID: req.ItemID, Title: "Change 1", Untrusted: true},
				Untrusted:  true,
				TotalFiles: 0,
			}, nil
		},
		Patch: func(_ context.Context, req pluginapi.DiffWorkspacePatchRequest, _ *pluginsdk.Host) (pluginapi.DiffWorkspacePatchResponse, error) {
			return pluginapi.DiffWorkspacePatchResponse{
				ItemID:   req.ItemID,
				FilePath: req.FilePath,
				Patch:    "@@ -1 +1 @@\n-a\n+b\n",
				ByteSize: 18,
			}, nil
		},
		Action: func(_ context.Context, req pluginapi.DiffWorkspaceActionRequest, _ *pluginsdk.Host) (pluginapi.DiffWorkspaceActionResponse, error) {
			return pluginapi.DiffWorkspaceActionResponse{
				OK:            true,
				Message:       "done:" + req.ActionID,
				RefreshDetail: true,
				Unread:        &unread,
			}, nil
		},
	}

	galleryHandlers := pluginsdk.MediaGalleryRPCHandlers{
		List: func(_ context.Context, req pluginapi.MediaGalleryListRequest, _ *pluginsdk.Host) (pluginapi.MediaGalleryListResponse, error) {
			return pluginapi.MediaGalleryListResponse{
				Items:        nil,
				EmptyLibrary: true,
				Offset:       req.Offset,
				Limit:        req.Limit,
			}, nil
		},
		Detail: func(_ context.Context, req pluginapi.MediaGalleryDetailRequest, _ *pluginsdk.Host) (pluginapi.MediaGalleryDetailResponse, error) {
			return pluginapi.MediaGalleryDetailResponse{
				Item: pluginapi.MediaGalleryItem{ID: req.ItemID, MediaRef: "media://sess-1/img.png"},
				Edges: []pluginapi.MediaGalleryLineageEdge{
					{ParentID: "img-0", ChildID: req.ItemID, Relation: "variation"},
				},
			}, nil
		},
		// 刻意不注册 Action，验证返回 CodeUnsupported。
	}

	if err := srv.OnUIRPC(func(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		if resp, handled, err := pluginsdk.DispatchDiffWorkspaceRPC(ctx, req, host, diffHandlers); handled {
			return resp, err
		}
		if resp, handled, err := pluginsdk.DispatchMediaGalleryRPC(ctx, req, host, galleryHandlers); handled {
			return resp, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"custom":true}`)}, nil
	}); err != nil {
		t.Fatalf("OnUIRPC: %v", err)
	}

	h := plugintest.New(t, srv, plugintest.WithSessionID("sess-1"))

	// 1. diff_workspace 4 个方法正常往返（含空 args 默认 {} 与 nil 切片归一化 []）。
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "dw", Method: pluginapi.DiffWorkspaceRPCList})
	if err != nil {
		t.Fatalf("diff_workspace.list failed: %v", err)
	}
	var gotList pluginapi.DiffWorkspaceListResponse
	if err := json.Unmarshal(listResp.Result, &gotList); err != nil || gotList.Items == nil {
		t.Fatalf("expected non-nil empty items slice, raw=%s err=%v", string(listResp.Result), err)
	}

	detailResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCDetail,
		Args:      json.RawMessage(`{"itemId":"pr-1"}`),
	})
	if err != nil {
		t.Fatalf("diff_workspace.detail failed: %v", err)
	}
	var gotDetail pluginapi.DiffWorkspaceDetailResponse
	if err := json.Unmarshal(detailResp.Result, &gotDetail); err != nil || gotDetail.Item.ID != "pr-1" || gotDetail.Files == nil {
		t.Fatalf("unexpected detail response: raw=%s err=%v", string(detailResp.Result), err)
	}

	patchResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCPatch,
		Args:      json.RawMessage(`{"itemId":"pr-1","filePath":"pkg/pluginapi/views_device.go"}`),
	})
	if err != nil {
		t.Fatalf("diff_workspace.patch failed: %v", err)
	}
	var gotPatch pluginapi.DiffWorkspacePatchResponse
	if err := json.Unmarshal(patchResp.Result, &gotPatch); err != nil || gotPatch.ByteSize != 18 {
		t.Fatalf("unexpected patch response: %+v err=%v", gotPatch, err)
	}

	actResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCAction,
		Args:      json.RawMessage(`{"itemId":"pr-1","actionId":"approve"}`),
	})
	if err != nil {
		t.Fatalf("diff_workspace.action failed: %v", err)
	}
	var gotAct pluginapi.DiffWorkspaceActionResponse
	if err := json.Unmarshal(actResp.Result, &gotAct); err != nil || !gotAct.OK || gotAct.Unread == nil || *gotAct.Unread {
		t.Fatalf("unexpected action response: %+v err=%v", gotAct, err)
	}

	// 2. media_gallery 正常路由 + 未注册 Action 返回 CodeUnsupported。
	mgListResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "mg", Method: pluginapi.MediaGalleryRPCList})
	if err != nil {
		t.Fatalf("media_gallery.list failed: %v", err)
	}
	var gotMGList pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(mgListResp.Result, &gotMGList); err != nil || !gotMGList.EmptyLibrary || gotMGList.Items == nil {
		t.Fatalf("unexpected media_gallery.list: %+v err=%v", gotMGList, err)
	}

	mgDetailResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "mg",
		Method:    pluginapi.MediaGalleryRPCDetail,
		Args:      json.RawMessage(`{"itemId":"img-1"}`),
	})
	if err != nil {
		t.Fatalf("media_gallery.detail failed: %v", err)
	}
	var gotMGDetail pluginapi.MediaGalleryDetailResponse
	if err := json.Unmarshal(mgDetailResp.Result, &gotMGDetail); err != nil || len(gotMGDetail.Edges) != 1 {
		t.Fatalf("unexpected media_gallery.detail: %+v err=%v", gotMGDetail, err)
	}

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "mg",
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      json.RawMessage(`{"itemId":"img-1","actionId":"attach"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeUnsupported)

	// 3. 未知字段、非法参数与非法响应均按错误码精确拒绝；未命中方法穿透到自定义路由。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"unknownField":1}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCPatch,
		Args:      json.RawMessage(`{"itemId":"pr-1","filePath":"../escape.go"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "dw",
		Method:    pluginapi.DiffWorkspaceRPCList,
		Args:      json.RawMessage(`{"query":"bad-resp"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidResult)

	customResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "dw", Method: "custom.ping"})
	if err != nil || string(customResp.Result) != `{"custom":true}` {
		t.Fatalf("expected fallthrough to custom handler, got raw=%s err=%v", string(customResp.Result), err)
	}
}

func TestNewAttachMediaDraftAction(t *testing.T) {
	act := pluginsdk.NewAttachMediaDraftAction(pluginsdk.AttachMediaDraftOptions{
		SessionID:   " sess-9 ",
		Text:        "Please edit this render",
		MediaRefs:   []string{" media://sess-9/img1.png ", "", "media://sess-9/img2.png"},
		Append:      true,
		FocusWindow: true,
	})
	act.GestureToken = "gesture-tok-1"

	if act.Kind != uischema.HostActionDraftInSession || act.Target != "sess-9" {
		t.Fatalf("unexpected HostAction header: %+v", act)
	}
	if err := act.Validate(); err != nil {
		t.Fatalf("HostAction.Validate failed: %v", err)
	}
	if act.Payload["text"] != "Please edit this render" || act.Payload["append"] != true || act.Payload["focusWindow"] != true {
		t.Fatalf("unexpected payload flags: %+v", act.Payload)
	}
	refs, ok := act.Payload["attachMediaRefs"].([]string)
	if !ok || len(refs) != 2 || refs[0] != "media://sess-9/img1.png" || refs[1] != "media://sess-9/img2.png" {
		t.Fatalf("unexpected attachMediaRefs: %#v", act.Payload["attachMediaRefs"])
	}

	// 验证经 Host.HostAction 线协议往返（plugintest fake host 严格解码校验）。
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.draft", Version: "1.0.0"})
	if err := srv.Tool("send_draft", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		a := pluginsdk.NewAttachMediaDraftAction(pluginsdk.AttachMediaDraftOptions{
			SessionID:   "sess-9",
			Text:        "Attached",
			MediaRefs:   []string{"media://sess-9/img1.png"},
			FocusWindow: true,
		})
		a.GestureToken = "gesture-tok-2"
		return pluginapi.ToolResult{}, run.Host.HostAction(ctx, a)
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}
	h := plugintest.New(t, srv, plugintest.WithCapabilities(pluginapi.CapUIHostAction))
	if _, err := h.CallTool("send_draft", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("CallTool send_draft failed: %v", err)
	}
	acts := h.HostActions()
	if len(acts) != 1 || acts[0].Kind != uischema.HostActionDraftInSession || acts[0].Target != "sess-9" {
		t.Fatalf("unexpected recorded host actions: %+v", acts)
	}
}

func assertPluginErrCode(t *testing.T, err error, want pluginapi.Code) {
	t.Helper()
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != want {
		t.Fatalf("expected plugin error code %q, got %v", want, err)
	}
}

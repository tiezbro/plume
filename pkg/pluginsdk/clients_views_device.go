// clients_views_device.go 扩展 MediaClient 列表与元数据检索能力，并提供 diff_workspace / media_gallery
// 强类型 ui.rpc 分发器以及草稿附带媒体引用的 HostAction 构造辅助。
package pluginsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// List 列举当前会话或受控媒体目录中可见的 media:// 引用列表（media.rw/list）。
func (c *MediaClient) List(ctx context.Context) ([]string, error) {
	if c == nil || c.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	var resp struct {
		Items     []string `json:"items"`
		MediaRefs []string `json:"mediaRefs"`
	}
	if err := c.host.callCapabilityJSON(ctx, pluginapi.CapMediaRW, "list", c.callID, c.sessionID, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Items != nil {
		return resp.Items, nil
	}
	if resp.MediaRefs != nil {
		return resp.MediaRefs, nil
	}
	return []string{}, nil
}

// ListMeta 分页查询外置媒体对象的尺寸、MIME 与更新时间等元数据摘要（media.rw/list_meta）。
func (c *MediaClient) ListMeta(ctx context.Context, req pluginapi.MediaListMetaRequest) (pluginapi.MediaListMetaResponse, error) {
	if c == nil || c.host == nil {
		return pluginapi.MediaListMetaResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := req.Validate(); err != nil {
		return pluginapi.MediaListMetaResponse{}, err
	}
	var out pluginapi.MediaListMetaResponse
	if err := c.host.callCapabilityJSON(ctx, pluginapi.CapMediaRW, "list_meta", c.callID, c.sessionID, req, &out); err != nil {
		return pluginapi.MediaListMetaResponse{}, err
	}
	if out.Items == nil {
		out.Items = []pluginapi.MediaMetaItem{}
	}
	if err := out.Validate(); err != nil {
		return pluginapi.MediaListMetaResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	return out, nil
}

// DiffWorkspaceRPCHandlers 汇总差异评审工作台视图（diff_workspace）的 4 类强类型 ui.rpc 处理器。
type DiffWorkspaceRPCHandlers struct {
	List   func(context.Context, pluginapi.DiffWorkspaceListRequest, *Host) (pluginapi.DiffWorkspaceListResponse, error)
	Detail func(context.Context, pluginapi.DiffWorkspaceDetailRequest, *Host) (pluginapi.DiffWorkspaceDetailResponse, error)
	Patch  func(context.Context, pluginapi.DiffWorkspacePatchRequest, *Host) (pluginapi.DiffWorkspacePatchResponse, error)
	Action func(context.Context, pluginapi.DiffWorkspaceActionRequest, *Host) (pluginapi.DiffWorkspaceActionResponse, error)
}

// MediaGalleryRPCHandlers 汇总媒体画廊视图（media_gallery）的 3 类强类型 ui.rpc 处理器。
type MediaGalleryRPCHandlers struct {
	List   func(context.Context, pluginapi.MediaGalleryListRequest, *Host) (pluginapi.MediaGalleryListResponse, error)
	Detail func(context.Context, pluginapi.MediaGalleryDetailRequest, *Host) (pluginapi.MediaGalleryDetailResponse, error)
	Action func(context.Context, pluginapi.MediaGalleryActionRequest, *Host) (pluginapi.MediaGalleryActionResponse, error)
}

type viewValidatable interface {
	Validate() error
}

// DispatchDiffWorkspaceRPC 按 method 分发 diff_workspace.* ui.rpc 请求并校验请求与响应边界。
// 命中 4 类标准方法时返回 handled=true；未命中时返回 handled=false 供调用方继续路由其余方法。
func DispatchDiffWorkspaceRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *Host, h DiffWorkspaceRPCHandlers) (pluginapi.UIRPCResponse, bool, error) {
	switch req.Method {
	case pluginapi.DiffWorkspaceRPCList:
		return dispatchTypedViewRPC(ctx, req, host, h.List, func(out *pluginapi.DiffWorkspaceListResponse) {
			if out.Items == nil {
				out.Items = []pluginapi.DiffWorkspaceItem{}
			}
		})
	case pluginapi.DiffWorkspaceRPCDetail:
		return dispatchTypedViewRPC(ctx, req, host, h.Detail, func(out *pluginapi.DiffWorkspaceDetailResponse) {
			if out.Files == nil {
				out.Files = []pluginapi.DiffWorkspaceFile{}
			}
		})
	case pluginapi.DiffWorkspaceRPCPatch:
		return dispatchTypedViewRPC(ctx, req, host, h.Patch, nil)
	case pluginapi.DiffWorkspaceRPCAction:
		return dispatchTypedViewRPC(ctx, req, host, h.Action, nil)
	default:
		return pluginapi.UIRPCResponse{}, false, nil
	}
}

// DispatchMediaGalleryRPC 按 method 分发 media_gallery.* ui.rpc 请求并校验请求与响应边界。
// 命中 3 类标准方法时返回 handled=true；未命中时返回 handled=false 供调用方继续路由其余方法。
func DispatchMediaGalleryRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *Host, h MediaGalleryRPCHandlers) (pluginapi.UIRPCResponse, bool, error) {
	switch req.Method {
	case pluginapi.MediaGalleryRPCList:
		return dispatchTypedViewRPC(ctx, req, host, h.List, func(out *pluginapi.MediaGalleryListResponse) {
			if out.Items == nil {
				out.Items = []pluginapi.MediaGalleryItem{}
			}
		})
	case pluginapi.MediaGalleryRPCDetail:
		return dispatchTypedViewRPC(ctx, req, host, h.Detail, nil)
	case pluginapi.MediaGalleryRPCAction:
		return dispatchTypedViewRPC(ctx, req, host, h.Action, nil)
	default:
		return pluginapi.UIRPCResponse{}, false, nil
	}
}

func dispatchTypedViewRPC[Req viewValidatable, Resp viewValidatable](
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *Host,
	fn func(context.Context, Req, *Host) (Resp, error),
	normalize func(*Resp),
) (pluginapi.UIRPCResponse, bool, error) {
	if fn == nil {
		return pluginapi.UIRPCResponse{}, true, pluginapi.NewError(
			pluginapi.CodeUnsupported,
			fmt.Sprintf("ui.rpc method %q handler is not registered", req.Method),
		)
	}
	var in Req
	trimmed := bytes.TrimSpace(req.Args)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := decodeStrictStruct(trimmed, &in); err != nil {
			return pluginapi.UIRPCResponse{}, true, pluginapi.NewError(
				pluginapi.CodeInvalidArgument,
				fmt.Sprintf("invalid %s args: %s", req.Method, err.Error()),
			)
		}
	}
	if err := in.Validate(); err != nil {
		return pluginapi.UIRPCResponse{}, true, err
	}
	out, err := fn(ctx, in, host)
	if err != nil {
		return pluginapi.UIRPCResponse{}, true, err
	}
	if normalize != nil {
		normalize(&out)
	}
	if err := out.Validate(); err != nil {
		return pluginapi.UIRPCResponse{}, true, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return pluginapi.UIRPCResponse{}, true, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode ui.rpc response")
	}
	if len(raw) > pluginapi.MaxPayloadBytes {
		return pluginapi.UIRPCResponse{}, true, pluginapi.NewError(pluginapi.CodeInvalidResult, "ui.rpc response exceeds 256 KiB payload limit")
	}
	return pluginapi.UIRPCResponse{Result: raw}, true, nil
}

// AttachMediaDraftOptions 描述构造附带 media:// 附件的 draftInSession 宿主动作所需参数。
type AttachMediaDraftOptions struct {
	SessionID   string
	Text        string
	MediaRefs   []string
	Append      bool
	FocusWindow bool
}

// NewAttachMediaDraftAction 构造向目标会话输入框填入文本并附带 media:// 附件的 draftInSession 宿主动作。
// 调用方在通过 Host.HostAction 发送前，应结合当前用户交互上下文填入有效的 GestureToken。
func NewAttachMediaDraftAction(opts AttachMediaDraftOptions) uischema.HostAction {
	payload := make(map[string]any, 4)
	if opts.Text != "" {
		payload["text"] = opts.Text
	}
	if len(opts.MediaRefs) > 0 {
		refs := make([]string, 0, len(opts.MediaRefs))
		for _, ref := range opts.MediaRefs {
			if clean := strings.TrimSpace(ref); clean != "" {
				refs = append(refs, clean)
			}
		}
		if len(refs) > 0 {
			payload["attachMediaRefs"] = refs
		}
	}
	if opts.Append {
		payload["append"] = true
	}
	if opts.FocusWindow {
		payload["focusWindow"] = true
	}
	if len(payload) == 0 {
		payload = nil
	}
	return uischema.HostAction{
		Kind:    uischema.HostActionDraftInSession,
		Target:  strings.TrimSpace(opts.SessionID),
		Payload: payload,
	}
}

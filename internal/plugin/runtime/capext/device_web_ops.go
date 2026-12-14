// device_web_ops.go 实现 web.preview（CapWebPreview）与 web.browser（CapBrowser）受控能力网关、
// 租约准入/清理回滚、全量契约校验与哨兵错误码映射，核心入口为 registerWebHandlers。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

const webLeaseCleanupKey = "webhost.lease"

type webSessionIDCtxKey struct{}

// WithWebSessionID 将调用方会话标识附着到上下文，供桌面 WebView 宿主在无显式会话字段的请求中精确归属会话。
func WithWebSessionID(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ctx
	}
	return context.WithValue(ctx, webSessionIDCtxKey{}, sid)
}

// WebSessionIDFromContext 读取经 WithWebSessionID 附着在上下文中的调用方会话标识。
func WebSessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	sid, _ := ctx.Value(webSessionIDCtxKey{}).(string)
	return strings.TrimSpace(sid)
}

var (
	// ErrLeaseRevoked 表示调用方插件实例租约已被撤销或宿主服务已关闭。
	ErrLeaseRevoked = errors.New("webhost: plugin lease revoked")
	// ErrWebHostClosed 表示桌面 WebView 宿主服务已关闭。
	ErrWebHostClosed = errors.New("webhost: service closed")
	// ErrWebInvalidLease 表示调用方缺失合法插件租约标识。
	ErrWebInvalidLease = errors.New("webhost: invalid plugin lease")
	// ErrWebPermissionDenied 表示请求被策略、协议白名单、审批守卫或只读会话拒绝。
	ErrWebPermissionDenied = errors.New("webhost: permission denied")
	// ErrWebNotFound 表示目标交互网页快照或浏览器标签页不存在。
	ErrWebNotFound = errors.New("webhost: resource not found")
	// ErrWebInvalidArgument 表示请求载荷、路径、URL、状态 JSON 或视口参数不合法。
	ErrWebInvalidArgument = errors.New("webhost: invalid argument")
	// ErrWebUnsupported 表示当前宿主或平台不支持所请求的 WebView 或同步操作。
	ErrWebUnsupported = errors.New("webhost: operation unsupported")
	// ErrWebBusy 表示同目标截屏或互斥操作正在执行中。
	ErrWebBusy = errors.New("webhost: operation busy")
)

// WebLease 标识单次插件实例对桌面 WebView 宿主资源的租约归属，用于在停用或重启时回收句柄与令牌。
type WebLease struct {
	PluginID    string `json:"pluginId"`
	InstanceGen uint64 `json:"instanceGen,omitempty"`
}

// Normalized 返回裁剪首尾空白后的规范化租约副本。
func (l WebLease) Normalized() WebLease {
	return WebLease{
		PluginID:    strings.TrimSpace(l.PluginID),
		InstanceGen: l.InstanceGen,
	}
}

// Valid 报告租约是否包含非空且安全的插件标识。
func (l WebLease) Valid() bool {
	return IsSafeID(strings.TrimSpace(l.PluginID))
}

// WebHost 定义桌面 WebView 预览与受控浏览器宿主的纯 Go 窄端口接口（严禁反向依赖 internal/app/**）。
type WebHost interface {
	PreviewCreate(ctx context.Context, lease WebLease, req pluginapi.WebPreviewCreateRequest) (pluginapi.WebPreviewCreateResponse, error)
	PreviewGet(ctx context.Context, lease WebLease, req pluginapi.WebPreviewGetRequest) (pluginapi.PreviewArtifactView, error)
	PreviewList(ctx context.Context, lease WebLease, req pluginapi.WebPreviewListRequest) (pluginapi.WebPreviewListResponse, error)
	PreviewSetTweaks(ctx context.Context, lease WebLease, req pluginapi.WebPreviewSetTweaksRequest) (pluginapi.PreviewArtifactView, error)
	PreviewCapture(ctx context.Context, lease WebLease, req pluginapi.WebPreviewCaptureRequest) (pluginapi.WebPreviewCaptureResponse, error)
	PreviewDrainDirty(ctx context.Context, lease WebLease, req pluginapi.WebPreviewDrainDirtyRequest) (pluginapi.WebPreviewDrainDirtyResponse, error)
	PreviewControl(ctx context.Context, lease WebLease, req pluginapi.WebPreviewControlRequest) (pluginapi.PreviewArtifactView, error)
	PreviewDeleteSession(ctx context.Context, lease WebLease, req pluginapi.WebPreviewDeleteSessionRequest) error

	BrowserOpen(ctx context.Context, lease WebLease, req pluginapi.WebBrowserOpenRequest) (pluginapi.WebBrowserOpenResponse, error)
	BrowserAct(ctx context.Context, lease WebLease, req pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, error)
	BrowserTabs(ctx context.Context, lease WebLease, req pluginapi.WebBrowserTabsRequest) (pluginapi.WebBrowserTabsResponse, error)
	BrowserViewport(ctx context.Context, lease WebLease, req pluginapi.WebBrowserViewportRequest) (pluginapi.BrowserTabView, error)
	BrowserScreenshot(ctx context.Context, lease WebLease, req pluginapi.WebBrowserScreenshotRequest) (pluginapi.WebBrowserScreenshotResponse, error)
	BrowserSettings(ctx context.Context, lease WebLease, req pluginapi.WebBrowserSettingsRequest) (pluginapi.WebBrowserSettingsResponse, error)
	BrowserLinkRoute(ctx context.Context, lease WebLease, req pluginapi.WebBrowserLinkRouteRequest) (pluginapi.WebBrowserLinkRouteResponse, error)

	RevokeLease(lease WebLease)
	IsLeaseRevoked(lease WebLease) bool
}

type webValidatable interface {
	Validate() error
}

type webCapHandler struct {
	svc        WebHost
	regCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool
}

// webErrGroups 按优先级将宿主哨兵错误映射为 pluginapi.Code；
// 租约撤销与服务关闭必须排在权限拒绝之前，避免停用联动误报为普通权限不足。
var webErrGroups = []struct {
	code pluginapi.Code
	errs []error
}{
	{pluginapi.CodeProcessExited, []error{ErrLeaseRevoked, ErrWebHostClosed}},
	{pluginapi.CodePermissionDenied, []error{ErrWebPermissionDenied, ErrWebInvalidLease, os.ErrPermission}},
	{pluginapi.CodeNotFound, []error{ErrWebNotFound, os.ErrNotExist}},
	{pluginapi.CodeInvalidArgument, []error{ErrWebInvalidArgument}},
	{pluginapi.CodeUnsupported, []error{ErrWebUnsupported, errors.ErrUnsupported}},
	{pluginapi.CodeBusy, []error{ErrWebBusy}},
}

func registerWebHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	h := &webCapHandler{
		svc:        deps.WebHost,
		regCleanup: deps.RegisterInstanceCleanup,
	}
	registerAudited(r, deps, pluginapi.CapWebPreview, h.handlePreview)
	registerAudited(r, deps, pluginapi.CapBrowser, h.handleBrowser)
}

func (h *webCapHandler) checkLease(ctx context.Context, req capgate.Request, capName string) (WebLease, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return WebLease{}, err
	}
	if h.svc == nil {
		return WebLease{}, pluginapi.NewError(pluginapi.CodeUnsupported, capName+" host service unavailable")
	}
	lease := WebLease{
		PluginID:    strings.TrimSpace(req.Caller.PluginID),
		InstanceGen: req.Caller.InstanceGen,
	}.Normalized()
	if !lease.Valid() {
		return WebLease{}, pluginapi.NewError(pluginapi.CodePermissionDenied, ErrWebInvalidLease.Error())
	}
	if h.svc.IsLeaseRevoked(lease) {
		return WebLease{}, pluginapi.NewError(pluginapi.CodeProcessExited, ErrLeaseRevoked.Error())
	}
	return lease, nil
}

// runStateful 在有状态 Web 操作前预登记 webhost.lease 清理闭包，并在完成后复检回滚，
// 防止插件停用或重启期间遗留孤儿 WebView 句柄与本地文件令牌。
func (h *webCapHandler) runStateful(lease WebLease, fn func() (json.RawMessage, error)) (json.RawMessage, error) {
	if h.svc.IsLeaseRevoked(lease) {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, ErrLeaseRevoked.Error())
	}
	var cleanup func()
	if lease.InstanceGen > 0 && h.regCleanup != nil {
		cleanup = func() { h.svc.RevokeLease(lease) }
		if !h.regCleanup(lease.PluginID, lease.InstanceGen, webLeaseCleanupKey, cleanup) {
			h.svc.RevokeLease(lease)
			return nil, pluginapi.NewError(pluginapi.CodeProcessExited, ErrLeaseRevoked.Error())
		}
	}
	res, err := fn()
	if err != nil {
		return nil, err
	}
	if h.svc.IsLeaseRevoked(lease) {
		// 操作在途期间若租约已被撤销，丢弃响应并再次确保句柄回收。
		h.svc.RevokeLease(lease)
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, ErrLeaseRevoked.Error())
	}
	if cleanup != nil && !h.regCleanup(lease.PluginID, lease.InstanceGen, webLeaseCleanupKey, cleanup) {
		// 操作完成前实例恰已退出时立即回滚回收刚创建的 WebView 与令牌。
		h.svc.RevokeLease(lease)
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, ErrLeaseRevoked.Error())
	}
	return res, nil
}

func (h *webCapHandler) handlePreview(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ctx = WithWebSessionID(ctx, req.SessionID)
	lease, err := h.checkLease(ctx, req, string(pluginapi.CapWebPreview))
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(req.Action) {
	case pluginapi.WebPreviewActionCreate:
		return runWebStatefulResp(ctx, h, lease, req.Payload, func(in *pluginapi.WebPreviewCreateRequest) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
		}, func(in pluginapi.WebPreviewCreateRequest) (pluginapi.WebPreviewCreateResponse, error) {
			resp, err := h.svc.PreviewCreate(ctx, lease, in)
			if err == nil {
				normalizePreviewCreateResp(&resp)
			}
			return resp, err
		})
	case pluginapi.WebPreviewActionGet:
		return runWebResp(ctx, h, req.Payload, nil, func(in pluginapi.WebPreviewGetRequest) (pluginapi.PreviewArtifactView, error) {
			return h.svc.PreviewGet(ctx, lease, in)
		})
	case pluginapi.WebPreviewActionList:
		return runWebResp(ctx, h, req.Payload, func(in *pluginapi.WebPreviewListRequest) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
		}, func(in pluginapi.WebPreviewListRequest) (pluginapi.WebPreviewListResponse, error) {
			resp, err := h.svc.PreviewList(ctx, lease, in)
			if err == nil && resp.Items == nil {
				resp.Items = []pluginapi.PreviewArtifactView{}
			}
			return resp, err
		})
	case pluginapi.WebPreviewActionSetTweaks:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebPreviewSetTweaksRequest) (pluginapi.PreviewArtifactView, error) {
			return h.svc.PreviewSetTweaks(ctx, lease, in)
		})
	case pluginapi.WebPreviewActionCapture:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebPreviewCaptureRequest) (pluginapi.WebPreviewCaptureResponse, error) {
			return h.svc.PreviewCapture(ctx, lease, in)
		})
	case pluginapi.WebPreviewActionDrainDirty:
		return runWebStatefulResp(ctx, h, lease, req.Payload, func(in *pluginapi.WebPreviewDrainDirtyRequest) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
		}, func(in pluginapi.WebPreviewDrainDirtyRequest) (pluginapi.WebPreviewDrainDirtyResponse, error) {
			resp, err := h.svc.PreviewDrainDirty(ctx, lease, in)
			if err == nil && resp.Changes == nil {
				resp.Changes = []pluginapi.PreviewStateChangeView{}
			}
			return resp, err
		})
	case pluginapi.WebPreviewActionControl:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebPreviewControlRequest) (pluginapi.PreviewArtifactView, error) {
			return h.svc.PreviewControl(ctx, lease, in)
		})
	case pluginapi.WebPreviewActionDeleteSession:
		return runWebOK(ctx, h, req.Payload, func(in *pluginapi.WebPreviewDeleteSessionRequest) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
		}, func(in pluginapi.WebPreviewDeleteSessionRequest) error {
			return h.svc.PreviewDeleteSession(ctx, lease, in)
		})
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported web.preview action %q", req.Action))
	}
}

func (h *webCapHandler) handleBrowser(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	ctx = WithWebSessionID(ctx, req.SessionID)
	lease, err := h.checkLease(ctx, req, string(pluginapi.CapBrowser))
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(req.Action) {
	case pluginapi.WebBrowserActionOpen:
		return runWebStatefulResp(ctx, h, lease, req.Payload, func(in *pluginapi.WebBrowserOpenRequest) {
			in.SessionID = pickFirst(in.SessionID, req.SessionID)
		}, func(in pluginapi.WebBrowserOpenRequest) (pluginapi.WebBrowserOpenResponse, error) {
			resp, err := h.svc.BrowserOpen(ctx, lease, in)
			if err == nil {
				normalizeBrowserOpenResp(&resp)
			}
			return resp, err
		})
	case pluginapi.WebBrowserActionAct:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, error) {
			resp, err := h.svc.BrowserAct(ctx, lease, in)
			if err == nil {
				normalizeBrowserActResp(&resp)
			}
			return resp, err
		})
	case pluginapi.WebBrowserActionTabs:
		return h.handleBrowserTabs(ctx, lease, req)
	case pluginapi.WebBrowserActionViewport:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebBrowserViewportRequest) (pluginapi.BrowserTabView, error) {
			return h.svc.BrowserViewport(ctx, lease, in)
		})
	case pluginapi.WebBrowserActionScreenshot:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebBrowserScreenshotRequest) (pluginapi.WebBrowserScreenshotResponse, error) {
			return h.svc.BrowserScreenshot(ctx, lease, in)
		})
	case pluginapi.WebBrowserActionSettings:
		return h.handleBrowserSettings(ctx, lease, req.Payload)
	case pluginapi.WebBrowserActionLinkRoute:
		return runWebStatefulResp(ctx, h, lease, req.Payload, nil, func(in pluginapi.WebBrowserLinkRouteRequest) (pluginapi.WebBrowserLinkRouteResponse, error) {
			return h.svc.BrowserLinkRoute(ctx, lease, in)
		})
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported web.browser action %q", req.Action))
	}
}

func (h *webCapHandler) handleBrowserTabs(ctx context.Context, lease WebLease, req capgate.Request) (json.RawMessage, error) {
	return withWebReq(req.Payload, func(in *pluginapi.WebBrowserTabsRequest) {
		in.SessionID = pickFirst(in.SessionID, req.SessionID)
	}, func(in pluginapi.WebBrowserTabsRequest) (json.RawMessage, error) {
		exec := func() (json.RawMessage, error) {
			resp, err := h.svc.BrowserTabs(ctx, lease, in)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			if resp.Tabs == nil {
				resp.Tabs = []pluginapi.BrowserTabView{}
			}
			return marshalValidatedWeb(resp)
		}
		if in.Op == "new" || in.Op == "switch" {
			return h.runStateful(lease, exec)
		}
		return exec()
	})
}

func (h *webCapHandler) handleBrowserSettings(ctx context.Context, lease WebLease, raw json.RawMessage) (json.RawMessage, error) {
	return withWebReq(raw, nil, func(in pluginapi.WebBrowserSettingsRequest) (json.RawMessage, error) {
		exec := func() (json.RawMessage, error) {
			resp, err := h.svc.BrowserSettings(ctx, lease, in)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			normalizeBrowserSettingsResp(&resp)
			return marshalValidatedWeb(resp)
		}
		if in.Op != "get" && in.Op != "list_profiles" {
			return h.runStateful(lease, exec)
		}
		return exec()
	})
}

func (h *webCapHandler) mapErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var apiErr *pluginapi.Error
	if errors.As(err, &apiErr) && apiErr != nil {
		return pluginapi.NewError(apiErr.Code, sanitizeEngineText(apiErr.Message))
	}
	msg := sanitizeEngineText(err.Error())
	for _, grp := range webErrGroups {
		for _, target := range grp.errs {
			if errors.Is(err, target) {
				return pluginapi.NewError(grp.code, msg)
			}
		}
	}
	mapped := MapErr(ctx, err)
	if errors.As(mapped, &apiErr) && apiErr != nil {
		return pluginapi.NewError(apiErr.Code, sanitizeEngineText(apiErr.Message))
	}
	return pluginapi.NewError(pluginapi.CodeHandlerError, sanitizeEngineText(mapped.Error()))
}

func withWebReq[T webValidatable](raw json.RawMessage, prepare func(*T), fn func(T) (json.RawMessage, error)) (json.RawMessage, error) {
	var in T
	if err := DecodePayload(raw, &in); err != nil {
		return nil, err
	}
	if prepare != nil {
		prepare(&in)
	}
	if err := in.Validate(); err != nil {
		return nil, err
	}
	return fn(in)
}

func runWebOK[Req webValidatable](
	ctx context.Context,
	h *webCapHandler,
	raw json.RawMessage,
	prepare func(*Req),
	fn func(Req) error,
) (json.RawMessage, error) {
	return withWebReq(raw, prepare, func(in Req) (json.RawMessage, error) {
		if err := fn(in); err != nil {
			return nil, h.mapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	})
}

func runWebResp[Req, Resp webValidatable](
	ctx context.Context,
	h *webCapHandler,
	raw json.RawMessage,
	prepare func(*Req),
	fn func(Req) (Resp, error),
) (json.RawMessage, error) {
	return withWebReq(raw, prepare, func(in Req) (json.RawMessage, error) {
		resp, err := fn(in)
		if err != nil {
			return nil, h.mapErr(ctx, err)
		}
		return marshalValidatedWeb(resp)
	})
}

func runWebStatefulResp[Req, Resp webValidatable](
	ctx context.Context,
	h *webCapHandler,
	lease WebLease,
	raw json.RawMessage,
	prepare func(*Req),
	fn func(Req) (Resp, error),
) (json.RawMessage, error) {
	return withWebReq(raw, prepare, func(in Req) (json.RawMessage, error) {
		return h.runStateful(lease, func() (json.RawMessage, error) {
			resp, err := fn(in)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			return marshalValidatedWeb(resp)
		})
	})
}

func marshalValidatedWeb(v webValidatable) (json.RawMessage, error) {
	if err := v.Validate(); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "invalid web response: "+sanitizeEngineText(err.Error()))
	}
	return MarshalJSON(v)
}

func normalizePreviewCreateResp(out *pluginapi.WebPreviewCreateResponse) {
	if out.Exceptions == nil {
		out.Exceptions = []string{}
	}
	if out.ConsoleErrors == nil {
		out.ConsoleErrors = []string{}
	}
}

func normalizeBrowserOpenResp(out *pluginapi.WebBrowserOpenResponse) {
	if out.Elements == nil {
		out.Elements = []pluginapi.BrowserElementView{}
	}
	if out.Dialogs == nil {
		out.Dialogs = []pluginapi.BrowserDialogRecord{}
	}
}

func normalizeBrowserActResp(out *pluginapi.WebBrowserActResponse) {
	if out.Dialogs == nil {
		out.Dialogs = []pluginapi.BrowserDialogRecord{}
	}
	if out.Page != nil {
		normalizeBrowserOpenResp(out.Page)
	}
}

func normalizeBrowserSettingsResp(out *pluginapi.WebBrowserSettingsResponse) {
	if out.Settings.Bookmarks == nil {
		out.Settings.Bookmarks = []pluginapi.BrowserBookmarkView{}
	}
	if out.Settings.ChromeProfiles == nil {
		out.Settings.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
	}
}

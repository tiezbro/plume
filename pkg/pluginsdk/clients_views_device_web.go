// clients_views_device_web.go 定义 web.preview 与 web.browser 受控能力强类型客户端
// WebPreviewClient / WebBrowserClient 以及 web_surface 原生视图 ui.rpc 分发器 DispatchWebSurfaceRPC。
package pluginsdk

import (
	"context"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// WebPreview 返回绑定到当前 Host 的交互网页预览能力客户端（web.preview）。
func (h *Host) WebPreview() *WebPreviewClient { return &WebPreviewClient{host: h} }

// WebPreview 返回绑定当次工具调用上下文（callId / sessionId）的交互网页预览能力客户端（web.preview）。
func (r ToolRun) WebPreview() *WebPreviewClient {
	return &WebPreviewClient{host: r.Host, callID: r.Call.CallID, sessionID: r.Call.SessionID}
}

// WebBrowser 返回绑定到当前 Host 的受控内置浏览器能力客户端（web.browser）。
func (h *Host) WebBrowser() *WebBrowserClient { return &WebBrowserClient{host: h} }

// WebBrowser 返回绑定当次工具调用上下文（callId / sessionId）的受控内置浏览器能力客户端（web.browser）。
func (r ToolRun) WebBrowser() *WebBrowserClient {
	return &WebBrowserClient{host: r.Host, callID: r.Call.CallID, sessionID: r.Call.SessionID}
}

// WebPreviewClient 封装 web.preview 全部 8 项受控能力动作的强类型脱敏调用，并在收发两端校验契约边界。
type WebPreviewClient struct {
	host      *Host
	callID    string
	sessionID string
}

// WithSession 返回绑定指定会话 ID 的预览能力客户端副本，供非工具调用路径显式指定目标会话。
func (c *WebPreviewClient) WithSession(sessionID string) *WebPreviewClient {
	if c == nil {
		return nil
	}
	cp := *c
	cp.sessionID = sessionID
	return &cp
}

// WebBrowserClient 封装 web.browser 全部 7 项受控能力动作的强类型脱敏调用，并在收发两端校验契约边界。
type WebBrowserClient struct {
	host      *Host
	callID    string
	sessionID string
}

// WithSession 返回绑定指定会话 ID 的浏览器能力客户端副本，供非工具调用路径显式指定目标会话。
func (c *WebBrowserClient) WithSession(sessionID string) *WebBrowserClient {
	if c == nil {
		return nil
	}
	cp := *c
	cp.sessionID = sessionID
	return &cp
}

func callWebCap[Req viewValidatable, Resp viewValidatable](
	ctx context.Context,
	host *Host,
	cap pluginapi.Capability,
	action, callID, sessionID string,
	req Req,
	normalize func(*Resp),
) (Resp, error) {
	var zero Resp
	if host == nil {
		return zero, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	var out Resp
	if err := host.callCapabilityJSON(ctx, cap, action, callID, sessionID, req, &out); err != nil {
		return zero, err
	}
	if normalize != nil {
		normalize(&out)
	}
	if err := out.Validate(); err != nil {
		return zero, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	return out, nil
}

func callWebCapVoid[Req viewValidatable](
	ctx context.Context,
	host *Host,
	cap pluginapi.Capability,
	action, callID, sessionID string,
	req Req,
) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := req.Validate(); err != nil {
		return err
	}
	return host.callCapabilityJSON(ctx, cap, action, callID, sessionID, req, nil)
}

func (c *WebPreviewClient) hostRef() (*Host, string, string) {
	if c == nil {
		return nil, "", ""
	}
	return c.host, c.callID, c.sessionID
}

func (c *WebBrowserClient) hostRef() (*Host, string, string) {
	if c == nil {
		return nil, "", ""
	}
	return c.host, c.callID, c.sessionID
}

func normalizeWebPreviewCreate(out *pluginapi.WebPreviewCreateResponse) {
	if out.Exceptions == nil {
		out.Exceptions = []string{}
	}
	if out.ConsoleErrors == nil {
		out.ConsoleErrors = []string{}
	}
}

func normalizeWebPreviewList(out *pluginapi.WebPreviewListResponse) {
	if out.Items == nil {
		out.Items = []pluginapi.PreviewArtifactView{}
	}
}

func normalizeWebPreviewDrainDirty(out *pluginapi.WebPreviewDrainDirtyResponse) {
	if out.Changes == nil {
		out.Changes = []pluginapi.PreviewStateChangeView{}
	}
}

func normalizeWebBrowserOpen(out *pluginapi.WebBrowserOpenResponse) {
	if out.Elements == nil {
		out.Elements = []pluginapi.BrowserElementView{}
	}
	if out.Dialogs == nil {
		out.Dialogs = []pluginapi.BrowserDialogRecord{}
	}
}

func normalizeWebBrowserAct(out *pluginapi.WebBrowserActResponse) {
	if out.Dialogs == nil {
		out.Dialogs = []pluginapi.BrowserDialogRecord{}
	}
	if out.Page != nil {
		normalizeWebBrowserOpen(out.Page)
	}
}

func normalizeWebBrowserTabs(out *pluginapi.WebBrowserTabsResponse) {
	if out.Tabs == nil {
		out.Tabs = []pluginapi.BrowserTabView{}
	}
}

func normalizeWebBrowserSettings(out *pluginapi.WebBrowserSettingsResponse) {
	if out.Settings.Bookmarks == nil {
		out.Settings.Bookmarks = []pluginapi.BrowserBookmarkView{}
	}
	if out.Settings.ChromeProfiles == nil {
		out.Settings.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
	}
}

func normalizeWebSurfaceState(out *pluginapi.WebSurfaceStateResponse) {
	if out.Artifacts == nil {
		out.Artifacts = []pluginapi.PreviewArtifactView{}
	}
	if out.Tabs == nil {
		out.Tabs = []pluginapi.BrowserTabView{}
	}
	if out.Approvals == nil {
		out.Approvals = []pluginapi.WebSurfaceApprovalView{}
	}
	if out.Settings != nil {
		if out.Settings.Bookmarks == nil {
			out.Settings.Bookmarks = []pluginapi.BrowserBookmarkView{}
		}
		if out.Settings.ChromeProfiles == nil {
			out.Settings.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
		}
	}
}

// Create 创建、离屏预检（check=true）或凭 ID 发布交互网页快照（web.preview/create）。
func (c *WebPreviewClient) Create(
	ctx context.Context,
	req pluginapi.WebPreviewCreateRequest,
) (pluginapi.WebPreviewCreateResponse, error) {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCap(ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionCreate, cid, sid, req, normalizeWebPreviewCreate)
}

// Get 按快照 ID 获取单条交互网页脱敏制品视图（web.preview/get）。
func (c *WebPreviewClient) Get(
	ctx context.Context,
	req pluginapi.WebPreviewGetRequest,
) (pluginapi.PreviewArtifactView, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebPreviewGetRequest, pluginapi.PreviewArtifactView](
		ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionGet, cid, sid, req, nil,
	)
}

// List 分页列举会话内的交互网页快照脱敏列表（web.preview/list）。
func (c *WebPreviewClient) List(
	ctx context.Context,
	req pluginapi.WebPreviewListRequest,
) (pluginapi.WebPreviewListResponse, error) {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCap(ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionList, cid, sid, req, normalizeWebPreviewList)
}

// SetTweaks 更新交互网页调参定义、实时参数值或持久化状态（web.preview/set_tweaks）。
func (c *WebPreviewClient) SetTweaks(
	ctx context.Context,
	req pluginapi.WebPreviewSetTweaksRequest,
) (pluginapi.PreviewArtifactView, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebPreviewSetTweaksRequest, pluginapi.PreviewArtifactView](
		ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionSetTweaks, cid, sid, req, nil,
	)
}

// Capture 对指定交互网页执行海报或整页拼接截屏并返回 media:// 引用（web.preview/capture）。
func (c *WebPreviewClient) Capture(
	ctx context.Context,
	req pluginapi.WebPreviewCaptureRequest,
) (pluginapi.WebPreviewCaptureResponse, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebPreviewCaptureRequest, pluginapi.WebPreviewCaptureResponse](
		ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionCapture, cid, sid, req, nil,
	)
}

// DrainDirty 原子取出并清空指定会话待注入模型的交互网页状态变更（web.preview/drain_dirty）。
func (c *WebPreviewClient) DrainDirty(
	ctx context.Context,
	req pluginapi.WebPreviewDrainDirtyRequest,
) (pluginapi.WebPreviewDrainDirtyResponse, error) {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCap(ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionDrainDirty, cid, sid, req, normalizeWebPreviewDrainDirty)
}

// Control 控制交互网页激活、移入/移出面板、尺寸重排、重载或关闭（web.preview/control）。
func (c *WebPreviewClient) Control(
	ctx context.Context,
	req pluginapi.WebPreviewControlRequest,
) (pluginapi.PreviewArtifactView, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebPreviewControlRequest, pluginapi.PreviewArtifactView](
		ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionControl, cid, sid, req, nil,
	)
}

// DeleteSession 级联清理指定会话的全部交互网页快照与持久化文件（web.preview/delete_session）。
func (c *WebPreviewClient) DeleteSession(ctx context.Context, req pluginapi.WebPreviewDeleteSessionRequest) error {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCapVoid(ctx, h, pluginapi.CapWebPreview, pluginapi.WebPreviewActionDeleteSession, cid, sid, req)
}

// Open 在受控浏览器中经策略与审批守卫打开目标地址并返回页快照（web.browser/open）。
func (c *WebBrowserClient) Open(
	ctx context.Context,
	req pluginapi.WebBrowserOpenRequest,
) (pluginapi.WebBrowserOpenResponse, error) {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCap(ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, cid, sid, req, normalizeWebBrowserOpen)
}

// Act 在指定浏览器标签页上执行单步或批量交互流水线（web.browser/act）。
func (c *WebBrowserClient) Act(
	ctx context.Context,
	req pluginapi.WebBrowserActRequest,
) (pluginapi.WebBrowserActResponse, error) {
	h, cid, sid := c.hostRef()
	return callWebCap(ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionAct, cid, sid, req, normalizeWebBrowserAct)
}

// Tabs 列举、新建、切换、关闭或清理会话内的受控浏览器标签页（web.browser/tabs）。
func (c *WebBrowserClient) Tabs(
	ctx context.Context,
	req pluginapi.WebBrowserTabsRequest,
) (pluginapi.WebBrowserTabsResponse, error) {
	h, cid, sid := c.hostRef()
	if req.SessionID == "" && sid != "" {
		req.SessionID = sid
	}
	return callWebCap(ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionTabs, cid, sid, req, normalizeWebBrowserTabs)
}

// Viewport 更新指定浏览器标签页的视口预设、尺寸与缩放倍率（web.browser/viewport）。
func (c *WebBrowserClient) Viewport(
	ctx context.Context,
	req pluginapi.WebBrowserViewportRequest,
) (pluginapi.BrowserTabView, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebBrowserViewportRequest, pluginapi.BrowserTabView](
		ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionViewport, cid, sid, req, nil,
	)
}

// Screenshot 对指定或当前活跃浏览器标签页截屏并返回 media:// 引用（web.browser/screenshot）。
func (c *WebBrowserClient) Screenshot(
	ctx context.Context,
	req pluginapi.WebBrowserScreenshotRequest,
) (pluginapi.WebBrowserScreenshotResponse, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebBrowserScreenshotRequest, pluginapi.WebBrowserScreenshotResponse](
		ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionScreenshot, cid, sid, req, nil,
	)
}

// Settings 读写受控浏览器配置、管理书签与触发脱敏 Chrome Cookie 同步（web.browser/settings）。
func (c *WebBrowserClient) Settings(
	ctx context.Context,
	req pluginapi.WebBrowserSettingsRequest,
) (pluginapi.WebBrowserSettingsResponse, error) {
	h, cid, sid := c.hostRef()
	return callWebCap(ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionSettings, cid, sid, req, normalizeWebBrowserSettings)
}

// LinkRoute 执行应用内链接路由策略判定（内置浏览器打开、外部打开或拦截）（web.browser/link_route）。
func (c *WebBrowserClient) LinkRoute(
	ctx context.Context,
	req pluginapi.WebBrowserLinkRouteRequest,
) (pluginapi.WebBrowserLinkRouteResponse, error) {
	h, cid, sid := c.hostRef()
	return callWebCap[pluginapi.WebBrowserLinkRouteRequest, pluginapi.WebBrowserLinkRouteResponse](
		ctx, h, pluginapi.CapBrowser, pluginapi.WebBrowserActionLinkRoute, cid, sid, req, nil,
	)
}

// WebSurfaceRPCHandlers 汇总 web_surface 通用原生视图的全部 5 类强类型 ui.rpc 处理器。
type WebSurfaceRPCHandlers struct {
	State     func(context.Context, pluginapi.WebSurfaceStateRequest, *Host) (pluginapi.WebSurfaceStateResponse, error)
	Action    func(context.Context, pluginapi.WebSurfaceActionRequest, *Host) (pluginapi.WebSurfaceActionResponse, error)
	SyncMount func(context.Context, pluginapi.WebSurfaceSyncMountRequest, *Host) (pluginapi.WebSurfaceSyncMountResponse, error)
	Tweaks    func(context.Context, pluginapi.WebSurfaceTweaksRequest, *Host) (pluginapi.WebSurfaceActionResponse, error)
	Navigate  func(context.Context, pluginapi.WebSurfaceNavigateRequest, *Host) (pluginapi.WebSurfaceActionResponse, error)
}

// DispatchWebSurfaceRPC 按 method 分发 web_surface.* ui.rpc 请求并校验请求与响应边界。
// 命中 5 类标准方法时返回 handled=true；未命中时返回 handled=false 供调用方继续路由其余方法。
func DispatchWebSurfaceRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *Host,
	h WebSurfaceRPCHandlers,
) (pluginapi.UIRPCResponse, bool, error) {
	switch req.Method {
	case pluginapi.WebSurfaceRPCState:
		return dispatchTypedViewRPC(ctx, req, host, h.State, normalizeWebSurfaceState)
	case pluginapi.WebSurfaceRPCAction:
		return dispatchTypedViewRPC(ctx, req, host, h.Action, nil)
	case pluginapi.WebSurfaceRPCSyncMount:
		return dispatchTypedViewRPC(ctx, req, host, h.SyncMount, nil)
	case pluginapi.WebSurfaceRPCTweaks:
		return dispatchTypedViewRPC(ctx, req, host, h.Tweaks, nil)
	case pluginapi.WebSurfaceRPCNavigate:
		return dispatchTypedViewRPC(ctx, req, host, h.Navigate, nil)
	default:
		return pluginapi.UIRPCResponse{}, false, nil
	}
}

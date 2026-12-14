// server.go 实现 plume.browser 纯契约插件服务端装配（NewServer / ContractSpec）、
// 表面挂载与会话状态管理、生命周期钩子与 model.context 技能注入。
package browser

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	promptSectionSkillID = "browser:skill"
	actionOpenPanel      = "open_browser_panel"
	maxOpaqueSurfaceLen  = 128

	eventSurfaceUpdated          = "web_surface.updated"
	eventSurfaceApprovalPending  = "web_surface.approval_pending"
	eventSurfaceApprovalResolved = "web_surface.approval_resolved"
	eventSurfaceSettingsUpdated  = "web_surface.settings_updated"
	eventSurfaceInspectChanged   = "web_surface.inspect_changed"
	eventSurfaceOpenDevTools     = "web_surface.open_devtools"
	eventSurfaceStopLoading      = "web_surface.stop_loading"
	eventSurfaceStopTakeover     = "web_surface.stop_takeover"
	eventSurfaceOpenSettings     = "web_surface.open_settings"
	eventSurfaceTurnFinished     = "web_surface.turn_finished"
	eventSurfaceSessionDeleted   = "web_surface.session_deleted"
)

type surfaceMountState struct {
	mountSeq   uint64
	windowID   string
	popout     bool
	isPanel    bool
	resourceID string
	visible    bool
	focused    bool
}

type sessionState struct {
	approvedOrigins     map[string]bool
	approvedFiles       map[string]bool
	approvedEvalOrigins map[string]bool
	pendingApprovals    []pluginapi.WebSurfaceApprovalView
	inspectActive       bool
	inspectCapture      *pluginapi.BrowserInspectCaptureView
	lastWall            *pluginapi.BrowserWallInfo
	activeTabID         string
	shortCircuitReason  string
	publishedStartID    string
	lastTabs            []pluginapi.BrowserTabView
}

func newSessionState() *sessionState {
	return &sessionState{
		approvedOrigins:     make(map[string]bool),
		approvedFiles:       make(map[string]bool),
		approvedEvalOrigins: make(map[string]bool),
	}
}

type browserPlugin struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// mu 仅保护内存状态快照，严禁在持锁期间调用 host.WebBrowser() / host.PublishUI() / host.HostAction()。
	mu                  sync.Mutex
	host                *pluginsdk.Host
	locale              string
	sessions            map[string]*sessionState
	mountedPanels       map[string]surfaceMountState
	mountedSettings     map[string]surfaceMountState
	settings            pluginapi.BrowserSettingsView
	settingsLoaded      bool
	settingsStatus      string
	settingsTone        uischema.Tone
	confirmSyncPending  bool
	confirmClearPending bool
	profileOptToDir     map[string]string
	bookmarkCtrlToKey   map[string]string
	approvalSeq         uint64

	// pubMu 串行化单调递增 revision 与 ui.publish 发送，避免与 mu 嵌套持锁。
	pubMu sync.Mutex
	revs  map[string]uint64
}

// NewServer 构造发行身份参数化的内置浏览器纯契约插件服务端与对应 v2.2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := Manifest(normID)
	srv := pluginsdk.New(normID)

	p := &browserPlugin{
		readyCh:           make(chan struct{}),
		locale:            srv.Locale(),
		sessions:          make(map[string]*sessionState),
		mountedPanels:     make(map[string]surfaceMountState),
		mountedSettings:   make(map[string]surfaceMountState),
		settings:          defaultSettingsView(),
		profileOptToDir:   make(map[string]string),
		bookmarkCtrlToKey: make(map[string]string),
		revs:              make(map[string]uint64),
	}

	// 以下注册均在未启动的新 Server 上绑定已静态预校验的 Schema 与非空回调，不会返回注册错误。
	_ = srv.OnStarted(p.handleStarted)
	_ = srv.Tool(ToolOpen, openToolInputSchema, p.handleOpenTool)
	_ = srv.Tool(ToolRead, readToolInputSchema, p.handleReadTool)
	_ = srv.Tool(ToolAct, actToolInputSchema, p.handleActTool)
	_ = srv.Tool(ToolTabs, tabsToolInputSchema, p.handleTabsTool)
	_ = srv.Tool(ToolViewport, viewportToolInputSchema, p.handleViewportTool)
	_ = srv.Tool(ToolScreenshot, screenshotToolInputSchema, p.handleScreenshotTool)
	_ = srv.OnCommandList(p.handleCommandList)
	_ = srv.OnCommand(cmdOpenName, p.handleOpenCommand)
	_ = srv.OnCommand(cmdNewTabName, p.handleNewTabCommand)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), p.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), p.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), p.handleHookEvent)
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, p.handleModelContextIntercept)
	_ = srv.OnUIMount(p.handleUIMount)
	_ = srv.OnUIUnmount(p.handleUIUnmount)
	_ = srv.OnUIAction(p.handleUIAction)
	_ = srv.OnUIRPC(p.handleUIRPC)
	_ = srv.OnLocaleChanged(p.handleLocaleChanged)

	return srv, manifest
}

// ContractSpec 返回供宿主壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用流运行器均构造独立 Server 实例，确保热停用后重启用时状态与 revision 重新收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := Manifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (p *browserPlugin) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	p.readyOnce.Do(func() {
		defer close(p.readyCh)

		p.mu.Lock()
		p.host = host
		if host != nil {
			p.locale = host.Locale()
		}
		p.mu.Unlock()

		// 启动期尽力拉取持久化浏览器设置并发布初始 native_settings；若宿主尚未就绪则在 ui.mount 重试。
		_ = p.refreshAndPublishSettings(ctx, host, false)
	})
}

func (p *browserPlugin) waitReady(ctx context.Context) error {
	select {
	case <-p.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *browserPlugin) resolveHost(host *pluginsdk.Host) *pluginsdk.Host {
	if host != nil {
		p.mu.Lock()
		if p.host == nil {
			p.host = host
		}
		p.mu.Unlock()
		return host
	}
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

func (p *browserPlugin) currentLocale(host *pluginsdk.Host) string {
	p.mu.Lock()
	loc := p.locale
	p.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return loc
}

func (p *browserPlugin) getOrCreateSessionLocked(sessionID string) *sessionState {
	sid := normalizeSessionKey(sessionID)
	st, ok := p.sessions[sid]
	if !ok {
		st = newSessionState()
		p.sessions[sid] = st
	}
	return st
}

func normalizeSessionKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "default"
	}
	return sid
}

func (p *browserPlugin) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == SettingsSlotID:
		surfaceID := firstNonEmpty(req.SurfaceID, SettingsSlotID)
		p.mu.Lock()
		cur := p.mountedSettings[surfaceID]
		// 仅接受不低于当前序号的挂载，防止乱序到达的旧挂载覆写新序号。
		if req.MountSeq >= cur.mountSeq {
			cur.mountSeq = req.MountSeq
			cur.visible = true
			p.mountedSettings[surfaceID] = cur
		}
		p.mu.Unlock()
		return p.refreshAndPublishSettings(ctx, targetHost, true)

	case req.Kind == pluginapi.UISlotPanel || req.SlotID == PanelSlotID:
		surfaceID := firstNonEmpty(req.SurfaceID, PanelSlotID)
		p.mu.Lock()
		cur := p.mountedPanels[surfaceID]
		if req.MountSeq > cur.mountSeq {
			cur.mountSeq = req.MountSeq
		}
		cur.isPanel = true
		cur.visible = true
		p.mountedPanels[surfaceID] = cur
		p.mu.Unlock()
		return nil

	default:
		return nil
	}
}

func (p *browserPlugin) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	surfaceID := strings.TrimSpace(body.SurfaceID)
	if surfaceID == "" {
		return nil
	}
	p.mu.Lock()
	if cur, exists := p.mountedPanels[surfaceID]; exists && (body.MountSeq == 0 || body.MountSeq >= cur.mountSeq) {
		delete(p.mountedPanels, surfaceID)
	}
	// 设置视图按精确 (surfaceID, mountSeq) 注销（mountSeq==0 兼容无序号调用），防迟到旧卸载误删新挂载。
	if cur, exists := p.mountedSettings[surfaceID]; exists && (body.MountSeq == 0 || body.MountSeq == cur.mountSeq) {
		delete(p.mountedSettings, surfaceID)
	}
	p.mu.Unlock()
	return nil
}

func (p *browserPlugin) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	p.mu.Lock()
	p.locale = locale
	type sessTabs struct {
		sid  string
		tabs []pluginapi.BrowserTabView
	}
	var activeSessions []sessTabs
	for sid, st := range p.sessions {
		if st.publishedStartID != "" && len(st.lastTabs) > 0 {
			activeSessions = append(activeSessions, sessTabs{
				sid:  sid,
				tabs: append([]pluginapi.BrowserTabView(nil), st.lastTabs...),
			})
		}
	}
	p.mu.Unlock()

	if err := p.publishCachedSettings(ctx, targetHost); err != nil {
		return err
	}
	sort.Slice(activeSessions, func(i, j int) bool { return activeSessions[i].sid < activeSessions[j].sid })
	for _, item := range activeSessions {
		_ = p.syncSessionStartPaneItem(ctx, targetHost, item.sid, item.tabs)
	}
	return nil
}

func (p *browserPlugin) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	host := p.resolveHost(nil)
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return nil
	}

	switch ev.Name {
	case pluginapi.EventSessionOpened:
		p.mu.Lock()
		p.getOrCreateSessionLocked(sid)
		p.mu.Unlock()
		if host != nil {
			if tabsResp, err := host.WebBrowser().WithSession(sid).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
				SessionID: sid,
				Op:        "list",
			}); err == nil && len(tabsResp.Tabs) > 0 {
				_ = p.syncSessionStartPaneItem(ctx, host, sid, tabsResp.Tabs)
			}
		}
		return nil

	case pluginapi.EventTurnFinished:
		p.mu.Lock()
		if st, ok := p.sessions[normalizeSessionKey(sid)]; ok {
			st.shortCircuitReason = ""
		}
		p.mu.Unlock()
		if host != nil {
			// 通过合法的 tabs(list) 同步宿主最新标签与锁定状态，并广播 turn_finished 通知视图解除轮次锁。
			if tabsResp, err := host.WebBrowser().WithSession(sid).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
				SessionID: sid,
				Op:        "list",
			}); err == nil {
				_ = p.syncSessionStartPaneItem(ctx, host, sid, tabsResp.Tabs)
			}
			_ = p.publishPanelEvent(ctx, host, eventSurfaceTurnFinished, map[string]any{
				"sessionId":        sid,
				"turnId":           ev.TurnID,
				"outcome":          string(ev.Outcome),
				"releaseAgentLock": true,
				"refresh":          true,
			})
		}
		return nil

	case pluginapi.EventSessionDeleted:
		var publishedID string
		p.mu.Lock()
		key := normalizeSessionKey(sid)
		if st, ok := p.sessions[key]; ok {
			publishedID = st.publishedStartID
			delete(p.sessions, key)
		}
		p.mu.Unlock()

		if host != nil {
			_ = p.clearSessionStartPaneItem(ctx, host, sid, publishedID)
			_, _ = host.WebBrowser().WithSession(sid).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
				SessionID: sid,
				Op:        "clear_session",
			})
			_ = p.publishPanelEvent(ctx, host, eventSurfaceSessionDeleted, map[string]any{
				"sessionId": sid,
				"refresh":   true,
			})
		}
		return nil

	default:
		return nil
	}
}

type promptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

type modelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []promptSection `json:"addSections,omitempty"`
}

func (p *browserPlugin) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	_ *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	// 每步模型请求前按会话清理上一轮批处理短路标记，避免跨回复误阻断。
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		p.mu.Lock()
		if st, ok := p.sessions[normalizeSessionKey(sid)]; ok {
			st.shortCircuitReason = ""
		}
		p.mu.Unlock()
	}

	skill := BuiltinSkillMarkdown()
	if skill == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}
	patch := modelContextPatch{
		RemoveSections: []string{promptSectionSkillID},
		AddSections: []promptSection{
			{
				ID:       promptSectionSkillID,
				Category: "browser",
				Text:     skill,
			},
		},
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal browser model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: raw}, nil
}

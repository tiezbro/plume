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
	approvedOrigins         map[string]bool
	approvedFiles           map[string]bool
	approvedEvalOrigins     map[string]bool
	pendingApprovals        []pluginapi.WebSurfaceApprovalView
	pendingSubjects         map[string]string
	approvalBlockedThisStep map[string]bool
	inspectActive           bool
	inspectCapture          *pluginapi.BrowserInspectCaptureView
	lastWall                *pluginapi.BrowserWallInfo
	activeTabID             string
	shortCircuitReason      string
	publishedStartID        string
	lastTabs                []pluginapi.BrowserTabView
}

func newSessionState() *sessionState {
	return &sessionState{
		approvedOrigins:         make(map[string]bool),
		approvedFiles:           make(map[string]bool),
		approvedEvalOrigins:     make(map[string]bool),
		pendingSubjects:         make(map[string]string),
		approvalBlockedThisStep: make(map[string]bool),
	}
}

type browserPlugin struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// mu 仅保护内存状态快照，严禁在持锁期间调用 host.WebBrowser() / host.PublishUI() / host.HostAction()。
	mu              sync.Mutex
	host            *pluginsdk.Host
	locale          string
	sessions        map[string]*sessionState
	mountedPanels   map[string]surfaceMountState
	mountedSettings map[string]surfaceMountState
	settings        pluginapi.BrowserSettingsView
	settingsLoaded  bool
	approvalSeq     uint64
	lastPanelTitle  string
	hasPanelTitle   bool
	titleCh         chan string

	// pubMu 串行化单调递增 revision 与 ui.publish 发送，避免与 mu 嵌套持锁。
	pubMu sync.Mutex
	revs  map[string]uint64

	// bookmarksMu 串行化书签私有 KV 读写与缓存更新，避免与 mu/pubMu 嵌套持锁。
	bookmarksMu     sync.Mutex
	bookmarks       []browserBookmark
	bookmarksLoaded bool
	bookmarksVer    uint64
}

// NewServer 构造发行身份参数化的内置浏览器纯契约插件服务端与对应 v2.2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := Manifest(normID)
	srv := pluginsdk.New(normID)

	p := &browserPlugin{
		readyCh:         make(chan struct{}),
		locale:          srv.Locale(),
		sessions:        make(map[string]*sessionState),
		mountedPanels:   make(map[string]surfaceMountState),
		mountedSettings: make(map[string]surfaceMountState),
		settings:        defaultSettingsView(),
		titleCh:         make(chan string, 1),
		revs:            make(map[string]uint64),
	}

	// 以下注册均在未启动的新 Server 上绑定已静态预校验的 Schema 与非空回调，不会返回注册错误。
	_ = srv.OnStarted(p.handleStarted)
	mustRegisterTool(ToolOpen, srv.Tool(ToolOpen, openToolInputSchema, p.handleOpenTool))
	mustRegisterTool(ToolRead, srv.Tool(ToolRead, readToolInputSchema, p.handleReadTool))
	mustRegisterTool(ToolAct, srv.Tool(ToolAct, actToolInputSchema, p.handleActTool))
	mustRegisterTool(ToolTabs, srv.Tool(ToolTabs, tabsToolInputSchema, p.handleTabsTool))
	mustRegisterTool(ToolViewport, srv.Tool(ToolViewport, viewportToolInputSchema, p.handleViewportTool))
	mustRegisterTool(ToolScreenshot, srv.Tool(ToolScreenshot, screenshotToolInputSchema, p.handleScreenshotTool))
	_ = srv.OnCommandList(p.handleCommandList)
	_ = srv.OnCommand(cmdOpenName, p.handleOpenCommand)
	_ = srv.OnCommand(cmdNewTabName, p.handleNewTabCommand)
	_ = srv.OnCommand(cmdDevToolsName, p.handleDevToolsCommand)
	_ = srv.OnCommand(cmdSettingsName, p.handleSettingsCommand)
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

		// 启动期尽力预热持久化浏览器设置与插件私有书签缓存；若宿主尚未就绪则在后续 RPC 重试。
		p.refreshSettingsCache(ctx, host, false)
		p.preloadBookmarks(ctx, host)
	})
	p.runPanelTitleLoop(ctx, host)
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
		p.refreshSettingsCache(ctx, targetHost, true)
		return nil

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
		removed := p.clearTurnBlockedApprovals(sid)
		if host != nil {
			p.notifyClearedApprovals(ctx, host, sid, removed, false)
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
	// 每步模型请求前按会话清理上一轮批处理短路标记与同轮阻断防重记录，并剔除已失效受阻横幅。
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		removed := p.resetStepGuardsAndPruneApprovals(sid)
		if len(removed) > 0 {
			if host := p.resolveHost(nil); host != nil {
				p.notifyClearedApprovals(ctx, host, sid, removed, true)
			}
		}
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

func removeMatchingApprovalsLocked(
	st *sessionState,
	match func(pluginapi.WebSurfaceApprovalView) bool,
) []pluginapi.WebSurfaceApprovalView {
	if st == nil || len(st.pendingApprovals) == 0 {
		return nil
	}
	var removed []pluginapi.WebSurfaceApprovalView
	kept := st.pendingApprovals[:0]
	for _, item := range st.pendingApprovals {
		if match(item) {
			removed = append(removed, item)
			delete(st.pendingSubjects, item.ApprovalID)
			delete(st.approvalBlockedThisStep, approvalDedupKey(item.Kind, item.Origin))
			continue
		}
		kept = append(kept, item)
	}
	st.pendingApprovals = kept
	return removed
}

func isApprovalSatisfiedLocked(st *sessionState, item pluginapi.WebSurfaceApprovalView) bool {
	if st == nil {
		return false
	}
	normKind := strings.ToLower(strings.TrimSpace(item.Kind))
	normOrigin, ok := normalizeApprovableOrigin(normKind, item.Origin)
	if !ok {
		return true
	}
	switch normKind {
	case "eval":
		return st.approvedEvalOrigins[normOrigin]
	case "local_file":
		return st.approvedFiles[normOrigin]
	default:
		return st.approvedOrigins[normOrigin]
	}
}

func (p *browserPlugin) clearPendingApprovalsForTargets(
	sessionID, kind string,
	rawURLs ...string,
) []pluginapi.WebSurfaceApprovalView {
	normKind := strings.ToLower(strings.TrimSpace(kind))
	targets := make(map[string]bool, len(rawURLs))
	for _, raw := range rawURLs {
		if normOrigin, ok := normalizeApprovableOrigin(normKind, raw); ok {
			targets[strings.ToLower(normOrigin)] = true
		} else if _, httpOrigin, _, ok := normalizeOrigin(raw); ok {
			targets[strings.ToLower(httpOrigin)] = true
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	if !ok {
		return nil
	}
	return removeMatchingApprovalsLocked(st, func(item pluginapi.WebSurfaceApprovalView) bool {
		if isApprovalSatisfiedLocked(st, item) {
			return true
		}
		if len(targets) == 0 {
			return false
		}
		if normKind != "" && !strings.EqualFold(item.Kind, normKind) {
			return false
		}
		return targets[strings.ToLower(strings.TrimSpace(item.Origin))]
	})
}

func (p *browserPlugin) clearPendingApprovalByIDOrOrigin(
	sessionID, approvalID, kind, rawOrigin string,
) []pluginapi.WebSurfaceApprovalView {
	trimmedID := strings.TrimSpace(approvalID)
	normKind := strings.ToLower(strings.TrimSpace(kind))
	normOrigin, hasOrigin := normalizeApprovableOrigin(normKind, rawOrigin)

	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	if !ok {
		return nil
	}
	if hasOrigin {
		delete(st.approvalBlockedThisStep, approvalDedupKey(normKind, normOrigin))
	}
	return removeMatchingApprovalsLocked(st, func(item pluginapi.WebSurfaceApprovalView) bool {
		if trimmedID != "" && item.ApprovalID == trimmedID {
			return true
		}
		if !hasOrigin {
			return false
		}
		if normKind != "" && !strings.EqualFold(item.Kind, normKind) {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(item.Origin), normOrigin)
	})
}

func (p *browserPlugin) clearTurnBlockedApprovals(sessionID string) []pluginapi.WebSurfaceApprovalView {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	if !ok {
		return nil
	}
	st.shortCircuitReason = ""
	clear(st.approvalBlockedThisStep)
	return removeMatchingApprovalsLocked(st, func(pluginapi.WebSurfaceApprovalView) bool {
		return true
	})
}

func (p *browserPlugin) resetStepGuardsAndPruneApprovals(sessionID string) []pluginapi.WebSurfaceApprovalView {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	if !ok {
		return nil
	}
	st.shortCircuitReason = ""
	clear(st.approvalBlockedThisStep)
	return removeMatchingApprovalsLocked(st, func(item pluginapi.WebSurfaceApprovalView) bool {
		return isApprovalSatisfiedLocked(st, item)
	})
}

func (p *browserPlugin) notifyClearedApprovals(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID string,
	removed []pluginapi.WebSurfaceApprovalView,
	refresh bool,
) {
	targetHost := p.resolveHost(host)
	if targetHost == nil || len(removed) == 0 {
		return
	}
	for i, item := range removed {
		// 显式置 fromTool=true 与 approved=false，仅同步移除前端过期横幅，不触发宿主授权写入或误拒对话审批。
		_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceApprovalResolved, map[string]any{
			"sessionId":  sessionID,
			"approvalId": item.ApprovalID,
			"origin":     item.Origin,
			"kind":       item.Kind,
			"approved":   false,
			"fromTool":   true,
			"expired":    true,
			"refresh":    refresh && i == len(removed)-1,
		})
	}
}

func mustRegisterTool(name string, err error) {
	if err != nil {
		panic("browser: register tool " + name + ": " + err.Error())
	}
}

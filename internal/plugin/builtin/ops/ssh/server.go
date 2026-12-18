// server.go 实现 plume.ssh 纯契约插件服务端装配（NewServer / ContractSpec）、挂载生命周期、
// 失焦暂停指标同步、文档发布与多语刷新。
package ssh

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

type visibilityState struct {
	Visible      bool
	Focused      bool
	ConnectionID string
}

type mountedNativeSurface struct {
	SurfaceID string
	SlotID    string
	Kind      pluginapi.UISlotKind
	MountSeq  uint64
}

type sshPlugin struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// mu 仅保护内存状态快照，绝不在持锁期间调用 host.SSH() / host.Store() / host.PublishUI()。
	mu              sync.Mutex
	host            *pluginsdk.Host
	locale          string
	settings        Settings
	settingsStatus  string
	settingsTone    uischema.Tone
	mountedSurfaces map[string]mountedNativeSurface
	pageVisible     bool
	pageFocused     bool
	metricsActive   bool
	activeConnID    string
	lastBadgeCount  int
	hasBadgeSynced  bool

	// pubMu 串行化 revision 单调递增与 ui.publish 发送，避免与 mu 嵌套持锁。
	pubMu sync.Mutex
	revs  map[string]uint64

	// uiPrefsMu 串行化插件私有 KV（ssh.ui_prefs.v1）的读写，绝不与 mu 或 pubMu 嵌套持锁。
	uiPrefsMu     sync.Mutex
	uiPrefs       sshUIPrefs
	uiPrefsLoaded bool
	uiPrefsVer    uint64
}

// NewServer 构造发行身份参数化的 SSH 运维台纯契约插件服务端与对应 v2.2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	p := &sshPlugin{
		readyCh:         make(chan struct{}),
		locale:          srv.Locale(),
		settings:        DefaultSettings(),
		mountedSurfaces: make(map[string]mountedNativeSurface),
		revs:            make(map[string]uint64),
	}

	// 在未启动的新 Server 上注册已静态预校验的回调与 Schema，不会返回注册错误。
	_ = srv.OnStarted(p.handleStarted)
	mustRegisterTool(ToolNameSessions, srv.Tool(ToolNameSessions, sshSessionsInputSchema, p.handleSessionsTool))
	mustRegisterTool(ToolNameConnect, srv.Tool(ToolNameConnect, sshConnectInputSchema, p.handleConnectTool))
	mustRegisterTool(ToolNameRun, srv.Tool(ToolNameRun, sshRunInputSchema, p.handleRunTool))
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, p.handleModelContextIntercept)
	_ = srv.OnUIMount(p.handleUIMount)
	_ = srv.OnUIUnmount(p.handleUIUnmount)
	_ = srv.OnUIAction(p.handleUIAction)
	_ = srv.OnUIRPC(p.handleUIRPC)
	_ = srv.OnLocaleChanged(p.handleLocaleChanged)

	return srv, manifest
}

func mustRegisterTool(name string, err error) {
	if err != nil {
		panic("ssh: register tool " + name + ": " + err.Error())
	}
}

// ContractSpec 返回供宿主壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用流运行器均构造独立 Server 实例，确保热停用后重启用时全部状态与 revision 重新收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (p *sshPlugin) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	p.readyOnce.Do(func() {
		defer close(p.readyCh)

		// 启动期仅从插件 KV 恢复轻量偏好设置与界面偏好，绝不触发任何 SSH 网络连接或主机扫描。
		cfg := loadSettings(ctx, host)
		p.preloadUIPrefs(ctx, host)

		p.mu.Lock()
		p.host = host
		p.settings = cfg
		if host != nil {
			p.locale = host.Locale()
		}
		p.mu.Unlock()

		// 初始设置文档尽力发布；若此时宿主尚未挂载对应槽位，会在后续 ui.mount 重新发布。
		_ = p.publishSettings(ctx, host)
	})
}

func (p *sshPlugin) waitReady(ctx context.Context) error {
	select {
	case <-p.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *sshPlugin) resolveHost(host *pluginsdk.Host) *pluginsdk.Host {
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

func (p *sshPlugin) currentLocale(host *pluginsdk.Host) string {
	p.mu.Lock()
	loc := p.locale
	p.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return loc
}

func (p *sshPlugin) currentSettings() Settings {
	p.mu.Lock()
	cfg := p.settings
	p.mu.Unlock()
	return cfg
}

func (p *sshPlugin) hasMountedPageLocked() bool {
	for _, m := range p.mountedSurfaces {
		if m.Kind == pluginapi.UISlotPage {
			return true
		}
	}
	return false
}

func (p *sshPlugin) trackNativeSurfaceMountLocked(req pluginapi.UIMountRequest, kind pluginapi.UISlotKind, defaultSlotID string) bool {
	surfaceID := strings.TrimSpace(req.SurfaceID)
	if surfaceID == "" {
		return true
	}
	if prev, exists := p.mountedSurfaces[surfaceID]; exists {
		// 落后于当前活跃 MountSeq 的迟到挂载必须丢弃，避免覆盖更新的挂载实例。
		if req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			return false
		}
	}
	slotID := strings.TrimSpace(req.SlotID)
	if slotID == "" {
		slotID = defaultSlotID
	}
	p.mountedSurfaces[surfaceID] = mountedNativeSurface{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Kind:      kind,
		MountSeq:  req.MountSeq,
	}
	return true
}

func (p *sshPlugin) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == settingsSlotID:
		return p.publishSettings(ctx, targetHost)

	case req.Kind == pluginapi.UISlotPageSidebar || req.SlotID == SidebarSlotID:
		p.mu.Lock()
		p.trackNativeSurfaceMountLocked(req, pluginapi.UISlotPageSidebar, SidebarSlotID)
		p.mu.Unlock()
		return nil

	case req.Kind == pluginapi.UISlotPage || req.SlotID == RailPageID:
		p.mu.Lock()
		if !p.trackNativeSurfaceMountLocked(req, pluginapi.UISlotPage, RailPageID) {
			p.mu.Unlock()
			return nil
		}
		p.pageVisible = true
		p.pageFocused = true
		connID := p.activeConnID
		p.mu.Unlock()

		// 页面挂载默认可见且聚焦，立即恢复远端主机指标轮询。
		return p.applyMetricsVisibility(ctx, targetHost, visibilityState{
			Visible:      true,
			Focused:      true,
			ConnectionID: connID,
		})

	default:
		return nil
	}
}

func (p *sshPlugin) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)
	surfaceID := strings.TrimSpace(body.SurfaceID)

	var pauseMetrics bool
	p.mu.Lock()
	if surfaceID != "" {
		if cur, ok := p.mountedSurfaces[surfaceID]; ok {
			// 按 (surfaceID, mountSeq) 精确匹配：迟到或错序的卸载绝不能误伤当前活跃挂载。
			if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq == cur.MountSeq {
				delete(p.mountedSurfaces, surfaceID)
				if cur.Kind == pluginapi.UISlotPage && !p.hasMountedPageLocked() {
					p.pageVisible = false
					p.pageFocused = false
					pauseMetrics = true
				}
			}
		}
	}
	p.mu.Unlock()

	if pauseMetrics {
		return p.setMetricsActive(ctx, targetHost, false, "")
	}
	return nil
}

func (p *sshPlugin) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	p.mu.Lock()
	p.locale = locale
	p.mu.Unlock()

	return p.publishSettings(ctx, targetHost)
}

func (p *sshPlugin) applyMetricsVisibility(ctx context.Context, host *pluginsdk.Host, vis visibilityState) error {
	p.mu.Lock()
	p.pageVisible = vis.Visible
	p.pageFocused = vis.Focused
	if strings.TrimSpace(vis.ConnectionID) != "" {
		p.activeConnID = strings.TrimSpace(vis.ConnectionID)
	}
	autoPause := p.settings.AutoPauseMetricsOnBlur
	connID := p.activeConnID
	p.mu.Unlock()

	active := vis.Visible && (vis.Focused || !autoPause)
	return p.setMetricsActive(ctx, host, active, connID)
}

func (p *sshPlugin) setMetricsActive(ctx context.Context, host *pluginsdk.Host, active bool, connID string) error {
	p.mu.Lock()
	p.metricsActive = active
	p.mu.Unlock()

	if host == nil {
		return nil
	}
	return host.SSH().SetMetricsActive(ctx, pluginapi.SSHMetricsActiveRequest{
		Active:       active,
		ConnectionID: strings.TrimSpace(connID),
	})
}

func (p *sshPlugin) syncApprovalBadge(ctx context.Context, host *pluginsdk.Host, count int) {
	if host == nil {
		return
	}
	if count < 0 {
		count = 0
	}
	p.mu.Lock()
	unchanged := p.hasBadgeSynced && p.lastBadgeCount == count
	p.mu.Unlock()
	if unchanged {
		return
	}
	if err := host.HostAction(ctx, uischema.HostAction{
		Kind:   uischema.HostActionSetBadge,
		Target: RailPageID,
		Payload: map[string]any{
			"count": count,
		},
	}); err == nil {
		p.mu.Lock()
		p.lastBadgeCount = count
		p.hasBadgeSynced = true
		p.mu.Unlock()
	}
}

func (p *sshPlugin) refreshApprovalBadge(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	if resp, err := host.SSH().ListApprovals(ctx); err == nil {
		p.syncApprovalBadge(ctx, host, len(resp.Approvals))
	}
}

func (p *sshPlugin) publishSettings(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	p.mu.Lock()
	loc := p.locale
	cfg := p.settings
	status := p.settingsStatus
	tone := p.settingsTone
	p.mu.Unlock()

	doc := buildSettingsDocument(loc, cfg, status, tone)
	return p.publishDocument(ctx, host, settingsSlotID, settingsSlotID, doc)
}

func (p *sshPlugin) publishDocument(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID string,
	doc uischema.Document,
) error {
	if host == nil {
		return nil
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	p.revs[doc.ID]++
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  p.revs[doc.ID],
		Document:  rawDoc,
	})
}

func (p *sshPlugin) publishTerminalEvent(ctx context.Context, host *pluginsdk.Host, topic string, payload any) error {
	if host == nil || strings.TrimSpace(topic) == "" {
		return nil
	}
	p.mu.Lock()
	targets := make([]mountedNativeSurface, 0, len(p.mountedSurfaces))
	for _, surf := range p.mountedSurfaces {
		if surf.Kind == pluginapi.UISlotPage || surf.Kind == pluginapi.UISlotPageSidebar {
			targets = append(targets, surf)
		}
	}
	p.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].SurfaceID < targets[j].SurfaceID
	})

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	var firstErr error
	for _, target := range targets {
		revKey := "event:" + target.SurfaceID + ":" + topic
		p.revs[revKey]++
		if pubErr := host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: target.SurfaceID,
			SlotID:    target.SlotID,
			MountSeq:  target.MountSeq,
			Revision:  p.revs[revKey],
			Event:     topic,
			Payload:   rawPayload,
		}); pubErr != nil && firstErr == nil {
			firstErr = pubErr
		}
	}
	return firstErr
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

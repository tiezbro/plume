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

type sshPlugin struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// mu 仅保护内存状态快照，绝不在持锁期间调用 host.SSH() / host.Store() / host.PublishUI()。
	mu               sync.Mutex
	host             *pluginsdk.Host
	locale           string
	settings         Settings
	settingsStatus   string
	settingsTone     uischema.Tone
	mountedPages     map[string]struct{}
	pageVisible      bool
	pageFocused      bool
	metricsActive    bool
	activeConnID     string
	sidebarMounted   bool
	sidebarPublished bool
	sidebarSurfaceID string
	sidebarQuery     string
	sidebarGroup     string
	sidebarOffset    int
	sidebarStatus    string
	sidebarTone      uischema.Tone
	collapsedGroups  map[string]bool
	sidebarHostByKey map[string]string
	sidebarSecByKey  map[string]string
	sidebarGroupOpts map[string]string
	lastHostPage     pluginapi.SSHHostListResponse
	lastSessions     []pluginapi.SSHConnectionRef

	// pubMu 串行化 revision 单调递增与 ui.publish 发送，避免与 mu 嵌套持锁。
	pubMu sync.Mutex
	revs  map[string]uint64
}

// NewServer 构造发行身份参数化的 SSH 运维台纯契约插件服务端与对应 v2.2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	p := &sshPlugin{
		readyCh:          make(chan struct{}),
		locale:           srv.Locale(),
		settings:         DefaultSettings(),
		mountedPages:     make(map[string]struct{}),
		collapsedGroups:  make(map[string]bool),
		sidebarHostByKey: make(map[string]string),
		sidebarSecByKey:  make(map[string]string),
		sidebarGroupOpts: make(map[string]string),
		revs:             make(map[string]uint64),
	}

	// 在未启动的新 Server 上注册已静态预校验的回调与 Schema，不会返回注册错误。
	_ = srv.OnStarted(p.handleStarted)
	_ = srv.Tool(ToolNameSessions, sshSessionsInputSchema, p.handleSessionsTool)
	_ = srv.Tool(ToolNameRun, sshRunInputSchema, p.handleRunTool)
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, p.handleModelContextIntercept)
	_ = srv.OnUIMount(p.handleUIMount)
	_ = srv.OnUIUnmount(p.handleUIUnmount)
	_ = srv.OnUIAction(p.handleUIAction)
	_ = srv.OnUIRPC(p.handleUIRPC)
	_ = srv.OnLocaleChanged(p.handleLocaleChanged)

	return srv, manifest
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

		// 启动期仅从插件 KV 恢复轻量偏好设置，绝不触发任何 SSH 网络连接或主机扫描。
		cfg := loadSettings(ctx, host)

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

func (p *sshPlugin) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == settingsSlotID:
		return p.publishSettings(ctx, targetHost)

	case req.Kind == pluginapi.UISlotPageSidebar || req.SlotID == sidebarSlotID:
		p.mu.Lock()
		p.sidebarMounted = true
		if id := strings.TrimSpace(req.SurfaceID); id != "" {
			p.sidebarSurfaceID = id
		}
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, targetHost)

	case req.Kind == pluginapi.UISlotPage || req.SlotID == RailPageID:
		surfaceID := strings.TrimSpace(req.SurfaceID)
		p.mu.Lock()
		if surfaceID != "" {
			p.mountedPages[surfaceID] = struct{}{}
		}
		p.pageVisible = true
		p.pageFocused = true
		connID := p.activeConnID
		p.mu.Unlock()

		// 页面挂载默认可见且聚焦，立即恢复远端主机指标轮询并同步左侧主机树。
		if err := p.applyMetricsVisibility(ctx, targetHost, visibilityState{
			Visible:      true,
			Focused:      true,
			ConnectionID: connID,
		}); err != nil {
			return err
		}
		_ = p.refreshAndPublishSidebar(ctx, targetHost)
		return nil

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
		if _, isPage := p.mountedPages[surfaceID]; isPage {
			delete(p.mountedPages, surfaceID)
			if len(p.mountedPages) == 0 {
				p.pageVisible = false
				p.pageFocused = false
				pauseMetrics = true
			}
		}
		if surfaceID == p.sidebarSurfaceID || surfaceID == sidebarSlotID {
			p.sidebarMounted = false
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
	shouldPubSidebar := p.sidebarMounted || p.sidebarPublished || len(p.mountedPages) > 0
	p.mu.Unlock()

	if err := p.publishSettings(ctx, targetHost); err != nil {
		return err
	}
	if shouldPubSidebar {
		return p.publishCachedSidebar(ctx, targetHost)
	}
	return nil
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

func (p *sshPlugin) refreshAndPublishSidebar(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	p.mu.Lock()
	query := p.sidebarQuery
	group := p.sidebarGroup
	offset := p.sidebarOffset
	p.mu.Unlock()

	hostsResp, err := host.SSH().ListHosts(ctx, pluginapi.SSHHostListRequest{
		Group:  group,
		Query:  query,
		Offset: offset,
		Limit:  sidebarPageSize,
	})
	if err != nil {
		return err
	}
	// 当删除主机导致当前页偏移越界时，自动回退到最后一页并重新拉取。
	if hostsResp.Total > 0 && offset >= hostsResp.Total {
		lastOffset := ((hostsResp.Total - 1) / sidebarPageSize) * sidebarPageSize
		p.mu.Lock()
		p.sidebarOffset = lastOffset
		p.mu.Unlock()
		hostsResp, err = host.SSH().ListHosts(ctx, pluginapi.SSHHostListRequest{
			Group:  group,
			Query:  query,
			Offset: lastOffset,
			Limit:  sidebarPageSize,
		})
		if err != nil {
			return err
		}
	}

	var sessions []pluginapi.SSHConnectionRef
	if sessResp, sErr := host.SSH().ListSessions(ctx); sErr == nil {
		sessions = sessResp.Sessions
	}

	p.mu.Lock()
	p.lastHostPage = hostsResp
	p.lastSessions = sessions
	p.mu.Unlock()

	return p.publishCachedSidebar(ctx, host)
}

func (p *sshPlugin) publishCachedSidebar(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	p.mu.Lock()
	in := sidebarDocInput{
		Locale:          p.locale,
		HostsResp:       p.lastHostPage,
		Sessions:        append([]pluginapi.SSHConnectionRef(nil), p.lastSessions...),
		ActiveConnID:    p.activeConnID,
		Query:           p.sidebarQuery,
		SelectedGroup:   p.sidebarGroup,
		Offset:          p.sidebarOffset,
		CollapsedGroups: cloneBoolMap(p.collapsedGroups),
		StatusMsg:       p.sidebarStatus,
		StatusTone:      p.sidebarTone,
	}
	surfaceID := p.sidebarSurfaceID
	if surfaceID == "" {
		surfaceID = sidebarSlotID
	}
	p.mu.Unlock()

	built := buildBoundedSidebarDocument(in)

	p.mu.Lock()
	p.sidebarHostByKey = built.hostByKey
	p.sidebarSecByKey = built.secByKey
	p.sidebarGroupOpts = built.groupByOpt
	p.sidebarPublished = true
	p.mu.Unlock()

	return p.publishDocument(ctx, host, surfaceID, sidebarSlotID, built.doc)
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
	targets := make([]string, 0, len(p.mountedPages))
	for sid := range p.mountedPages {
		targets = append(targets, sid)
	}
	p.mu.Unlock()
	if len(targets) == 0 {
		return nil
	}
	sort.Strings(targets)

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	var firstErr error
	for _, surfaceID := range targets {
		if pubErr := host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: surfaceID,
			SlotID:    RailPageID,
			Event:     topic,
			Payload:   rawPayload,
		}); pubErr != nil && firstErr == nil {
			firstErr = pubErr
		}
	}
	return firstErr
}

func cloneBoolMap(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

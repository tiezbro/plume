// server.go 实现 plume.preview 纯契约插件服务端装配（NewServer / ContractSpec）、
// 表面挂载与 MountSeq 状态追踪、开始页 StartPaneItem 发布/清空、多语刷新与会话级联清理。
package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type surfaceMount struct {
	SurfaceID  string
	SlotID     string
	SessionID  string
	ResourceID string
	MountSeq   uint64
	WindowID   string
	Popout     bool
	IsPanel    bool
	Visible    bool
	Focused    bool
	Width      int
	Height     int
}

type previewPlugin struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// mu 仅保护内存状态快照，绝不在持锁期间调用 host.WebPreview() / host.PublishUI() / host.HostAction()。
	mu             sync.Mutex
	host           *pluginsdk.Host
	locale         string
	surfaces       map[string]surfaceMount
	panelActive    map[string]string
	tweakOpen      map[string]bool
	tweakValues    map[string]map[string]any
	tweakDirty     map[string]bool
	snapSessions   map[string]string
	publishedItems map[string]map[string]pluginapi.PreviewArtifactView
	lastPanelTitle string
	hasPanelTitle  bool
	titleCh        chan string

	// pubMu 串行化 revision 单调递增与 ui.publish 发送，避免与 mu 嵌套持锁。
	pubMu sync.Mutex
	revs  map[string]uint64
}

// NewServer 构造发行身份参数化的交互网页预览纯契约插件服务端与对应 v2.2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	p := &previewPlugin{
		readyCh:        make(chan struct{}),
		locale:         srv.Locale(),
		surfaces:       make(map[string]surfaceMount),
		panelActive:    make(map[string]string),
		tweakOpen:      make(map[string]bool),
		tweakValues:    make(map[string]map[string]any),
		tweakDirty:     make(map[string]bool),
		snapSessions:   make(map[string]string),
		publishedItems: make(map[string]map[string]pluginapi.PreviewArtifactView),
		titleCh:        make(chan string, 1),
		revs:           make(map[string]uint64),
	}

	// 在未启动的新 Server 上注册静态校验过的处理器与 JSON Schema，不会返回注册错误。
	_ = srv.OnStarted(p.handleStarted)
	if err := srv.Tool(ToolName, previewInputSchema, p.handlePreviewTool); err != nil {
		panic("preview: register tool " + ToolName + ": " + err.Error())
	}
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, p.handleModelContextIntercept)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), p.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), p.handleHookEvent)
	_ = srv.OnSessionEvent(p.handleSessionEvent)
	_ = srv.OnUIMount(p.handleUIMount)
	_ = srv.OnUIUnmount(p.handleUIUnmount)
	_ = srv.OnUIRPC(p.handleUIRPC)
	_ = srv.OnUIAction(p.handleUIAction)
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

func (p *previewPlugin) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	p.readyOnce.Do(func() {
		defer close(p.readyCh)

		p.mu.Lock()
		p.host = host
		if host != nil {
			p.locale = host.Locale()
		}
		p.mu.Unlock()
	})
	p.runPanelTitleLoop(ctx, host)
}

func (p *previewPlugin) waitReady(ctx context.Context) error {
	select {
	case <-p.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *previewPlugin) resolveHost(host *pluginsdk.Host) *pluginsdk.Host {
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

func (p *previewPlugin) currentLocale(host *pluginsdk.Host) string {
	p.mu.Lock()
	loc := p.locale
	p.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return loc
}

func (p *previewPlugin) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	_ = p.resolveHost(host)

	if req.Kind != pluginapi.UISlotPanel && req.Kind != pluginapi.UISlotToolCard &&
		req.SlotID != PanelSlotID && req.SlotID != CardSlotID {
		return nil
	}

	surfaceID := firstNonEmpty(req.SurfaceID, req.SlotID)
	if surfaceID == "" {
		return nil
	}
	isPanel := req.Kind == pluginapi.UISlotPanel || req.SlotID == PanelSlotID
	resID := extractContextSnapshotID(req.Context)

	p.mu.Lock()
	cur := p.surfaces[surfaceID]
	// 若迟到挂载携带旧于当前记录的 MountSeq，直接忽略以防止回退代际围栏。
	if req.MountSeq > 0 && cur.MountSeq > 0 && req.MountSeq < cur.MountSeq {
		p.mu.Unlock()
		return nil
	}
	if req.MountSeq > 0 {
		cur.MountSeq = req.MountSeq
	} else if cur.MountSeq == 0 {
		cur.MountSeq = 1
	}
	cur.SurfaceID = surfaceID
	cur.SlotID = firstNonEmpty(req.SlotID, cur.SlotID)
	if cur.SlotID == "" {
		if isPanel {
			cur.SlotID = PanelSlotID
		} else {
			cur.SlotID = CardSlotID
		}
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		cur.SessionID = sid
	}
	if resID != "" {
		cur.ResourceID = resID
		if cur.SessionID != "" {
			p.snapSessions[resID] = cur.SessionID
		}
	}
	cur.IsPanel = isPanel
	cur.Visible = true
	p.surfaces[surfaceID] = cur
	if isPanel && cur.SessionID != "" && cur.ResourceID != "" {
		p.panelActive[cur.SessionID] = cur.ResourceID
	}
	p.mu.Unlock()
	return nil
}

func (p *previewPlugin) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)
	surfaceID := strings.TrimSpace(body.SurfaceID)
	if surfaceID == "" {
		return nil
	}

	var (
		releaseSnapID string
		releaseSeq    uint64
		releaseSID    string
		releaseOp     string
	)
	p.mu.Lock()
	cur, ok := p.surfaces[surfaceID]
	if !ok {
		p.mu.Unlock()
		return nil
	}
	// 迟到的旧 MountSeq 卸载通知不得破坏当前活跃挂载。
	if body.MountSeq > 0 && cur.MountSeq > 0 && body.MountSeq < cur.MountSeq {
		p.mu.Unlock()
		return nil
	}
	delete(p.surfaces, surfaceID)

	if cur.IsPanel {
		snapID := cur.ResourceID
		if snapID == "" && cur.SessionID != "" {
			snapID = p.panelActive[cur.SessionID]
		}
		if cur.SessionID != "" && p.panelActive[cur.SessionID] == snapID {
			delete(p.panelActive, cur.SessionID)
		}
		if snapID != "" && !p.hasOtherMountedSurfaceLocked(snapID, true) {
			releaseSnapID = snapID
			releaseSeq = cur.MountSeq
			releaseSID = cur.SessionID
			releaseOp = "return_from_panel"
		}
	} else if cur.ResourceID != "" && !p.hasOtherMountedSurfaceLocked(cur.ResourceID, false) {
		releaseSnapID = cur.ResourceID
		releaseSeq = cur.MountSeq
		releaseSID = cur.SessionID
		releaseOp = "deactivate"
	}
	p.mu.Unlock()

	// 关闭预览页签或卸载视图时仅释放对应活 WebView，绝不删除快照存储，防止丢快照或留孤儿 WebView。
	if targetHost != nil && pluginapi.IsValidWebPreviewSnapshotID(releaseSnapID) {
		_, _ = targetHost.WebPreview().WithSession(releaseSID).Control(ctx, pluginapi.WebPreviewControlRequest{
			SnapshotID: releaseSnapID,
			SurfaceID:  surfaceID,
			MountSeq:   releaseSeq,
			Op:         releaseOp,
		})
	}
	return nil
}

func (p *previewPlugin) hasOtherMountedSurfaceLocked(snapshotID string, isPanel bool) bool {
	for _, m := range p.surfaces {
		if m.IsPanel == isPanel && m.ResourceID == snapshotID {
			return true
		}
	}
	return false
}

const panelTitleSyncTimeout = 2 * time.Second

func (p *previewPlugin) runPanelTitleLoop(ctx context.Context, host *pluginsdk.Host) {
	for {
		select {
		case <-ctx.Done():
			return
		case clean := <-p.titleCh:
			targetHost := p.resolveHost(host)
			if targetHost == nil {
				continue
			}
			// HostActionSetTitle 经宿主 RT.CallUI 同步回切主线程；在 OnStarted 托管协程中串行派发，避免阻塞 ui.rpc 重入死锁。
			callCtx, cancel := context.WithTimeout(ctx, panelTitleSyncTimeout)
			_ = targetHost.HostAction(callCtx, uischema.HostAction{
				Kind:    uischema.HostActionSetTitle,
				Target:  PanelSlotID,
				Payload: map[string]any{"title": clean},
			})
			cancel()
		}
	}
}

// syncPanelTitle 通过 HostActionSetTitle 异步合并同步右侧交互预览面板顶栏标题（空串清除覆写以恢复默认标题）。
func (p *previewPlugin) syncPanelTitle(_ context.Context, host *pluginsdk.Host, title string) {
	if p.resolveHost(host) == nil || p.titleCh == nil {
		return
	}
	clean := sanitizeSingleLine(title, uischema.MaxLabelRunes)
	p.mu.Lock()
	if p.hasPanelTitle && p.lastPanelTitle == clean {
		p.mu.Unlock()
		return
	}
	p.hasPanelTitle = true
	p.lastPanelTitle = clean
	// 持 mu 替换单槽缓冲，确保最新标题严格覆盖旧值且绝不阻塞 ui.rpc / 工具调用返回。
	select {
	case <-p.titleCh:
	default:
	}
	select {
	case p.titleCh <- clean:
	default:
	}
	p.mu.Unlock()
}

func (p *previewPlugin) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	p.mu.Lock()
	p.locale = locale
	type pendingItem struct {
		sid string
		art pluginapi.PreviewArtifactView
	}
	var items []pendingItem
	for sid, byItem := range p.publishedItems {
		for _, art := range byItem {
			items = append(items, pendingItem{sid: sid, art: art})
		}
	}
	p.mu.Unlock()

	sort.Slice(items, func(i, j int) bool {
		if items[i].sid != items[j].sid {
			return items[i].sid < items[j].sid
		}
		return items[i].art.SnapshotID < items[j].art.SnapshotID
	})

	for _, it := range items {
		// 语言切换时尽力刷新全部活跃开始页条目，单条失败不中断其余会话更新。
		_ = p.publishStartPaneArtifact(ctx, targetHost, it.sid, it.art)
	}
	return nil
}

func (p *previewPlugin) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	return p.handleLifecycleEvent(ctx, string(ev.Name), ev.SessionID)
}

func (p *previewPlugin) handleSessionEvent(ctx context.Context, ev pluginapi.SessionEventBody) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	return p.handleLifecycleEvent(ctx, ev.Event, ev.SessionID)
}

func (p *previewPlugin) handleLifecycleEvent(ctx context.Context, eventName, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	targetHost := p.resolveHost(nil)

	switch eventName {
	case string(pluginapi.EventSessionDeleted):
		if targetHost != nil {
			_ = targetHost.WebPreview().WithSession(sid).DeleteSession(ctx, pluginapi.WebPreviewDeleteSessionRequest{
				SessionID: sid,
			})
		}
		p.clearSessionState(ctx, targetHost, sid)

	case string(pluginapi.EventSessionOpened):
		if targetHost == nil {
			return nil
		}
		resp, err := targetHost.WebPreview().WithSession(sid).List(ctx, pluginapi.WebPreviewListRequest{
			SessionID: sid,
			Limit:     defaultListLimit,
		})
		if err != nil {
			// 会话打开时列表拉取属尽力恢复，宿主未就绪时不阻断会话打开事件。
			return nil
		}
		for _, art := range resp.Items {
			p.rememberArtifact(sid, art)
			if art.Published {
				_ = p.publishStartPaneArtifact(ctx, targetHost, sid, art)
			}
		}
	}
	return nil
}

func (p *previewPlugin) clearSessionState(ctx context.Context, host *pluginsdk.Host, sid string) {
	var itemsToClear []string

	p.mu.Lock()
	delete(p.panelActive, sid)
	for surfID, m := range p.surfaces {
		if m.SessionID == sid {
			delete(p.surfaces, surfID)
		}
	}
	for snapID, ownerSID := range p.snapSessions {
		if ownerSID == sid {
			delete(p.snapSessions, snapID)
			delete(p.tweakOpen, snapID)
			delete(p.tweakValues, snapID)
			delete(p.tweakDirty, snapID)
		}
	}
	if byItem := p.publishedItems[sid]; len(byItem) > 0 {
		for itemID, art := range byItem {
			itemsToClear = append(itemsToClear, itemID)
			delete(p.tweakOpen, art.SnapshotID)
			delete(p.tweakValues, art.SnapshotID)
			delete(p.tweakDirty, art.SnapshotID)
		}
		delete(p.publishedItems, sid)
	}
	loc := p.locale
	p.mu.Unlock()

	slices.Sort(itemsToClear)
	for _, itemID := range itemsToClear {
		// 会话删除时尽力向宿主发送 Disabled=true 清空该会话全部开始页产物条目。
		_ = p.clearStartPaneItem(ctx, host, loc, sid, itemID)
	}
}

func (p *previewPlugin) rememberArtifact(sid string, art pluginapi.PreviewArtifactView) {
	snapID := strings.TrimSpace(art.SnapshotID)
	owner := firstNonEmpty(art.SessionID, sid)
	if snapID == "" || owner == "" {
		return
	}
	p.mu.Lock()
	p.snapSessions[snapID] = owner
	p.mu.Unlock()
}

func (p *previewPlugin) publishStartPaneArtifact(
	ctx context.Context,
	host *pluginsdk.Host,
	sid string,
	art pluginapi.PreviewArtifactView,
) error {
	targetHost := p.resolveHost(host)
	owner := firstNonEmpty(sid, art.SessionID)
	if targetHost == nil || owner == "" || strings.TrimSpace(art.SnapshotID) == "" {
		return nil
	}
	loc := p.currentLocale(targetHost)
	item := buildStartPaneItem(loc, owner, art)

	p.pubMu.Lock()
	p.revs[item.ID]++
	rev := p.revs[item.ID]
	err := targetHost.PublishStartPaneItem(ctx, rev, item)
	p.pubMu.Unlock()
	if err != nil {
		return err
	}

	p.mu.Lock()
	p.snapSessions[art.SnapshotID] = owner
	if p.publishedItems[owner] == nil {
		p.publishedItems[owner] = make(map[string]pluginapi.PreviewArtifactView)
	}
	p.publishedItems[owner][item.ID] = art
	p.mu.Unlock()
	return nil
}

func (p *previewPlugin) clearStartPaneItem(
	ctx context.Context,
	host *pluginsdk.Host,
	locale, sid, itemID string,
) error {
	targetHost := p.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(itemID) == "" {
		return nil
	}
	txt := textsForLocale(locale)
	// 因为宿主 uibatch 约定带 session:<sid>:<id> 作用域且 Disabled=true 的合法文档为显式清空，
	// 所以此处携带最小合法 StartPaneItem 元信息并置 Disabled=true，立即移除旧产物条目。
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            itemID,
		Disabled:      true,
		StartPaneItem: &uischema.StartPaneItem{
			ID:        itemID,
			Kind:      startPaneKindArtifact,
			Title:     txt.displayName,
			SessionID: safeStartPaneSessionID(sid),
		},
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	surfaceID := itemID
	if safeSID := safeStartPaneSessionID(sid); safeSID != "" {
		if scoped := "session:" + safeSID + ":" + itemID; len(scoped) <= maxOpaqueSurfaceLen && !strings.ContainsAny(scoped, " \t\r\n") {
			surfaceID = scoped
		}
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	p.revs[itemID]++
	return targetHost.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    string(uischema.SlotStartPaneItem),
		Revision:  p.revs[itemID],
		Document:  rawDoc,
	})
}

func (p *previewPlugin) broadcastSurfaceEvent(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, topic string,
	payload any,
) error {
	targetHost := p.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(topic) == "" {
		return nil
	}
	sid := strings.TrimSpace(sessionID)

	p.mu.Lock()
	var targets []surfaceMount
	for _, m := range p.surfaces {
		if sid != "" && m.SessionID != "" && m.SessionID != sid {
			continue
		}
		targets = append(targets, m)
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
	for _, t := range targets {
		if pubErr := targetHost.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: t.SurfaceID,
			SlotID:    t.SlotID,
			Event:     topic,
			Payload:   rawPayload,
		}); pubErr != nil && firstErr == nil {
			firstErr = pubErr
		}
	}
	return firstErr
}

func extractContextSnapshotID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var ctxObj struct {
		ResourceID string `json:"resourceId,omitempty"`
		SnapshotID string `json:"snapshotId,omitempty"`
		ItemID     string `json:"itemId,omitempty"`
		ID         string `json:"id,omitempty"`
	}
	if json.Unmarshal(trimmed, &ctxObj) != nil {
		return ""
	}
	cand := firstNonEmpty(ctxObj.ResourceID, ctxObj.SnapshotID, ctxObj.ItemID, ctxObj.ID)
	if pluginapi.IsValidWebPreviewSnapshotID(cand) {
		return cand
	}
	return ""
}

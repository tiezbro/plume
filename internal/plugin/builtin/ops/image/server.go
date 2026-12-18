// server.go 实现 plume.image 的纯 v2 契约插件服务端装配（NewServer / ContractSpec）：
// 承载启动期 KV 索引加载与一次性旧种子迁移、media_gallery ui.rpc 分发、
// 开始页 StartPaneItem 发布与多语言刷新，以及会话删除/归档生命周期清理。
package image

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	maxOpaqueSurfaceLen    = 128
	rpcMethodGetPanelWidth = "image.get_panel_width"
	rpcMethodSetPanelWidth = "image.set_panel_width"
	rpcMethodDetailMeta    = "image.detail_meta"
)

type imageService struct {
	store *Store

	readyOnce sync.Once
	readyCh   chan struct{}

	// opMu 串行化 host/locale、活跃会话开始页条目状态与单调递增 revision 的 ui.publish。
	opMu           sync.Mutex
	host           *pluginsdk.Host
	locale         string
	publishedItems map[string]string // sessionID -> StartPaneItem ID
	revs           map[string]uint64

	// lifecycleMu 保护已挂载 UI 表面追踪表、单调卸载水位与生命周期计数，绝不跨 IO 或 cancel 回调持有。
	lifecycleMu  sync.Mutex
	surfaces     map[string]*mountedImageSurface
	unmountedSeq map[string]uint64
	mountCount   int
	unmountCount int
}

// NewServer 构造发行身份参数化的 AI 生图与画廊纯契约插件服务端与对应 v2 清单。
// 首次激活时若插件 KV 无历史记录且 legacySeed 非空，将一次性迁移 legacySeed 写入 KV 并生效。
func NewServer(id pluginapi.Identity, legacySeed ...Record) (*pluginsdk.Server, pluginapi.Manifest) {
	srv, manifest, _ := newServerAndService(id, legacySeed...)
	return srv, manifest
}

func newServerAndService(id pluginapi.Identity, legacySeed ...Record) (*pluginsdk.Server, pluginapi.Manifest, *imageService) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	svc := &imageService{
		store:          NewStore(legacySeed...),
		readyCh:        make(chan struct{}),
		locale:         srv.Locale(),
		publishedItems: make(map[string]string),
		revs:           make(map[string]uint64),
		surfaces:       make(map[string]*mountedImageSurface),
		unmountedSeq:   make(map[string]uint64),
	}

	// 以下注册在未启动的新 Server 上仅校验静态非空回调与预校验 Schema，恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	if err := srv.Tool(ToolName, imageGenerateInputSchema, svc.handleGenerateTool); err != nil {
		panic("image: register tool " + ToolName + ": " + err.Error())
	}
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleHookEvent)
	_ = srv.OnSessionEvent(svc.handleSessionEvent)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)

	return srv, manifest, svc
}

// ContractSpec 返回便于应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用 RunStream 都会构造独立 Server 实例，确保热停用后重启用时 revision、缓存与 KV 重新收敛。
func ContractSpec(id pluginapi.Identity, legacySeed ...Record) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	seedCopy := cloneRecords(legacySeed)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID, seedCopy...)
		return srv.RunStream(ctx, in, out)
	}
}

func (s *imageService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		// 启动期加载 KV 索引或迁移一次性种子；若宿主尚未就绪或 KV 读取偶发失败，保留内存态继续服务。
		_ = s.store.LoadOrMigrate(ctx, host)

		s.opMu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.opMu.Unlock()
	})
}

func (s *imageService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *imageService) currentLocale(host *pluginsdk.Host) string {
	s.opMu.Lock()
	loc := s.locale
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	if s.host == nil && host != nil {
		s.host = host
	}
	s.opMu.Unlock()
	return loc
}

func (s *imageService) resolveHost(host *pluginsdk.Host) *pluginsdk.Host {
	if host != nil {
		return host
	}
	s.opMu.Lock()
	h := s.host
	s.opMu.Unlock()
	return h
}

type panelWidthResponse struct {
	Width float64 `json:"width"`
}

func (s *imageService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	method := strings.TrimSpace(req.Method)
	switch method {
	case rpcMethodGetPanelWidth:
		qCtx, release := s.bindSurfaceContext(ctx, req.SurfaceID)
		defer release()
		return s.handleGetPanelWidth(qCtx, req.Args)
	case rpcMethodSetPanelWidth:
		// 写盘型 RPC 沿用调用方 ctx，避免瞬时卸载截断已提交的 KV 持久化。
		return s.handleSetPanelWidth(ctx, req.Args, host)
	case rpcMethodDetailMeta:
		qCtx, release := s.bindSurfaceContext(ctx, req.SurfaceID)
		defer release()
		return s.handleDetailMeta(qCtx, req.Args)
	case pluginapi.MediaGalleryRPCList, pluginapi.MediaGalleryRPCDetail:
		qCtx, release := s.bindSurfaceContext(ctx, req.SurfaceID)
		defer release()
		if resp, handled, err := pluginsdk.DispatchMediaGalleryRPC(qCtx, req, host, s.mediaGalleryHandlers()); handled {
			return resp, err
		}
	}
	if resp, handled, err := pluginsdk.DispatchMediaGalleryRPC(ctx, req, host, s.mediaGalleryHandlers()); handled {
		return resp, err
	}
	return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown ui rpc method")
}

func (s *imageService) handleGetPanelWidth(ctx context.Context, rawArgs json.RawMessage) (pluginapi.UIRPCResponse, error) {
	if err := ctx.Err(); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	if err := decodeStrictEmptyObject(rawArgs); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	encoded, err := json.Marshal(panelWidthResponse{Width: float64(s.store.PanelWidth())})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode panel width failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *imageService) handleSetPanelWidth(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	width, err := decodePanelWidthArg(rawArgs)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := s.resolveHost(host)
	if err := s.store.SetPanelWidth(ctx, targetHost, width); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	encoded, err := json.Marshal(panelWidthResponse{Width: float64(s.store.PanelWidth())})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode panel width failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func decodeStrictEmptyObject(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "image.get_panel_width expects empty JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var empty struct{}
	if err := dec.Decode(&empty); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid image.get_panel_width args")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid trailing data in image.get_panel_width args")
	}
	return nil
}

func decodePanelWidthArg(raw json.RawMessage) (float32, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "image.set_panel_width requires JSON object with positive width")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var in struct {
		Width *float64 `json:"width"`
	}
	if err := dec.Decode(&in); err != nil {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid image.set_panel_width args")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid trailing data in image.set_panel_width args")
	}
	if in.Width == nil {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "panel width is required")
	}
	w := *in.Width
	if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 || w > math.MaxFloat32 {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "panel width must be a finite positive number")
	}
	f32 := float32(w)
	if f32 <= 0 || math.IsInf(float64(f32), 0) || math.IsNaN(float64(f32)) {
		return 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "panel width must be a finite positive number")
	}
	return f32, nil
}

func (s *imageService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err != nil {
			if req.ActionID != openGalleryActionID {
				return err
			}
		} else {
			ev = decoded
			hasEv = true
		}
	}

	actionID := strings.TrimSpace(req.ActionID)
	if hasEv && strings.TrimSpace(ev.ActionID) != "" {
		actionID = strings.TrimSpace(ev.ActionID)
	}
	if actionID != openGalleryActionID && !(hasEv && ev.Slot == uischema.SlotStartPaneItem) {
		return nil
	}

	rawToken := ""
	if hasEv {
		rawToken = strings.TrimSpace(ev.GestureToken)
	} else if len(bytes.TrimSpace(req.Payload)) > 0 {
		var direct struct {
			GestureToken string `json:"gestureToken,omitempty"`
		}
		if json.Unmarshal(req.Payload, &direct) == nil {
			rawToken = strings.TrimSpace(direct.GestureToken)
		}
	}
	// HostActionOpenPanel 属于敏感导航动作，严禁伪造手势令牌，缺失时直接返回错误。
	if rawToken == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "open gallery requires non-empty gestureToken")
	}
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	payload := map[string]any{"slotId": gallerySlotID}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		payload["sessionId"] = sid
	}
	return targetHost.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       gallerySlotID,
		Payload:      payload,
		GestureToken: rawToken,
	})
}

func (s *imageService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.host == nil && host != nil {
		s.host = host
	}
	s.locale = locale
	s.republishStartPaneItemsLocked(ctx)
	return nil
}

func (s *imageService) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.handleLifecycleCleanup(ctx, string(ev.Name), ev.SessionID, ev.Payload)
}

func (s *imageService) handleSessionEvent(ctx context.Context, ev pluginapi.SessionEventBody) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.handleLifecycleCleanup(ctx, ev.Event, ev.SessionID, ev.Payload)
}

func (s *imageService) handleLifecycleCleanup(ctx context.Context, eventName, sessionID string, payload json.RawMessage) error {
	evName := strings.TrimSpace(eventName)
	sid := strings.TrimSpace(sessionID)
	targetHost := s.resolveHost(nil)

	if evName == eventSessionState {
		if len(bytes.TrimSpace(payload)) > 0 {
			s.publishSurfaceEvent(ctx, targetHost, eventSessionState, payload, pluginapi.UISlotPage)
		} else if sid != "" {
			s.publishSurfaceEvent(ctx, targetHost, eventSessionState, map[string]any{"sessionId": sid}, pluginapi.UISlotPage)
		}
		return nil
	}
	if sid == "" {
		return nil
	}
	switch evName {
	case string(pluginapi.EventSessionDeleted):
		// 会话删除时同时清理画廊索引中该会话的记录、开始页条目，并通知已挂载画廊页与生图卡片同步失效。
		_, _ = s.store.DeleteBySessionAndSave(ctx, targetHost, sid)
		s.clearSessionStartPane(ctx, sid)
		evPayload := map[string]any{"sessionId": sid}
		s.publishSurfaceEvent(ctx, targetHost, eventSessionDeleted, evPayload, pluginapi.UISlotPage, pluginapi.UISlotToolCard)
		s.publishSurfaceEvent(ctx, targetHost, eventMediaGalleryUpdated, evPayload, pluginapi.UISlotPage)
	case string(pluginapi.EventSessionArchived):
		var p struct {
			Archived *bool `json:"archived,omitempty"`
		}
		if len(bytes.TrimSpace(payload)) > 0 {
			// 载荷解析失败时按保守语义视为已归档并清理开始页摘要，保留画廊历史作品。
			_ = json.Unmarshal(payload, &p)
		}
		if p.Archived == nil || *p.Archived {
			s.clearSessionStartPane(ctx, sid)
			s.publishSurfaceEvent(ctx, targetHost, eventMediaGalleryUpdated, map[string]any{"sessionId": sid}, pluginapi.UISlotPage)
		}
	case eventTurnStarted:
		s.publishSurfaceEvent(ctx, targetHost, eventTurnStarted, map[string]any{"sessionId": sid}, pluginapi.UISlotPage)
	case string(pluginapi.EventTurnFinished):
		s.publishSurfaceEvent(ctx, targetHost, eventTurnFinished, map[string]any{"sessionId": sid}, pluginapi.UISlotPage)
	}
	return nil
}

func (s *imageService) publishSessionStartPane(ctx context.Context, host *pluginsdk.Host, sid string) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return
	}
	recs := s.store.SessionRecords(sid)
	if len(recs) == 0 {
		return
	}
	latest := recs[len(recs)-1]

	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.host == nil && host != nil {
		s.host = host
	}
	targetHost := host
	if targetHost == nil {
		targetHost = s.host
	}
	if targetHost == nil {
		return
	}
	item := buildStartPaneItem(s.locale, sid, latest, len(recs))
	s.revs[item.ID]++
	if err := targetHost.PublishStartPaneItem(ctx, s.revs[item.ID], item); err == nil {
		s.publishedItems[sid] = item.ID
	}
}

func (s *imageService) republishStartPaneItemsLocked(ctx context.Context) {
	if s.host == nil || len(s.publishedItems) == 0 {
		return
	}
	sids := make([]string, 0, len(s.publishedItems))
	for sid := range s.publishedItems {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	for _, sid := range sids {
		recs := s.store.SessionRecords(sid)
		if len(recs) == 0 {
			continue
		}
		item := buildStartPaneItem(s.locale, sid, recs[len(recs)-1], len(recs))
		s.revs[item.ID]++
		// 语言切换时尽力刷新全部活跃开始页条目，单条失败不阻断其余会话刷新。
		_ = s.host.PublishStartPaneItem(ctx, s.revs[item.ID], item)
	}
}

func (s *imageService) clearSessionStartPane(ctx context.Context, sid string) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	itemID, published := s.publishedItems[sid]
	if !published {
		return
	}
	if err := s.clearStartPaneItemLocked(ctx, sid, itemID); err == nil {
		delete(s.publishedItems, sid)
	}
}

func (s *imageService) clearStartPaneItemLocked(ctx context.Context, sid, itemID string) error {
	if s.host == nil {
		return nil
	}
	txt := textsForLocale(s.locale)
	// 因为宿主 uibatch 约定带 session:<sid>:<id> 且 Disabled=true 的合法文档为显式清空，
	// 所以此处携带最小合法 StartPaneItem 元信息并置 Disabled=true，立即释放旧条目。
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            itemID,
		Disabled:      true,
		StartPaneItem: &uischema.StartPaneItem{
			ID:        itemID,
			Kind:      "image",
			Title:     txt.startPaneTitle,
			SessionID: sid,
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
	if scoped := "session:" + sid + ":" + itemID; len(scoped) <= maxOpaqueSurfaceLen && !strings.ContainsAny(scoped, " \t\r\n") {
		surfaceID = scoped
	}
	s.revs[itemID]++
	return s.host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    string(uischema.SlotStartPaneItem),
		Revision:  s.revs[itemID],
		Document:  rawDoc,
	})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// server.go 实现 plume.side-chat 纯 v2 契约插件服务端装配（NewServer / ContractSpec）、
// 启动期旧设置一次性迁入 KV、状态恢复、MultiInstance 单标签面板挂载/卸载与 /side 斜杠命令入口。
package sidechat

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type bgMetaSyncState struct {
	LastTitle       string
	HasSyncedTitle  bool
	LastUnread      bool
	HasSyncedUnread bool
}

type mountedPanelState struct {
	SurfaceID       string
	SlotID          string
	ParentSessionID string
	PanelTabID      int
	BindingTabID    string
	SideSessionID   string
	MountSeq        uint64
	LastTitle       string
	HasSyncedTitle  bool
	LastUnread      bool
	HasSyncedUnread bool
}

type mountedCardState struct {
	SurfaceID string
	SlotID    string
	SessionID string
	CallID    string
	TaskID    string
	MountSeq  uint64
}

type mountedSettingsSurface struct {
	SurfaceID string
	SlotID    string
	MountSeq  uint64
}

type sideChatService struct {
	identity pluginapi.Identity
	seed     *Settings

	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序约定：publishMu（串行化递增同表面 revision 与 ui.publish）-> mu（短持保护内存状态表）。
	// 严禁在持有 publishMu 或 mu 期间发起宿主同步 RPC，防止跨通道死锁。
	publishMu sync.Mutex
	mu        sync.Mutex

	host              *pluginsdk.Host
	locale            string
	settings          Settings
	activeParentID    string
	bindings          *bindingStore
	marks             map[string]ReadMark
	changes           *changeTracker
	dispatches        map[string]dispatchRecord
	dispatchOrder     []string
	pendingClose      map[string]*pendingClosePrompt
	mountedPanels     map[string]mountedPanelState
	mountedCards      map[string]mountedCardState
	mountedSettings   map[string]mountedSettingsSurface
	sideSurfaceBySide map[string]string
	bgSyncedMeta      map[string]bgMetaSyncState
	pendingQuotes     map[string][]pendingQuote
	spawnedBySide     map[string][]string
	parentCancelNotes map[string]string
	publishedStart    map[string]bool
	revs              map[string]uint64
}

// NewServer 构造发行身份参数化的 plume.side-chat 纯契约插件服务端与对应 v2 清单。
// 可选传入旧版 Settings 种子：首次启动且插件 KV 尚无 settings 键时一次性迁入 KV，不覆盖已有 KV 值。
func NewServer(id pluginapi.Identity, seed ...*Settings) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	var clonedSeed *Settings
	for _, s := range seed {
		if s != nil {
			clonedSeed = s.Clone()
			break
		}
	}

	svc := &sideChatService{
		identity:          normID,
		seed:              clonedSeed,
		readyCh:           make(chan struct{}),
		locale:            srv.Locale(),
		bindings:          newBindingStore(),
		marks:             make(map[string]ReadMark),
		changes:           newChangeTracker(),
		dispatches:        make(map[string]dispatchRecord),
		pendingClose:      make(map[string]*pendingClosePrompt),
		mountedPanels:     make(map[string]mountedPanelState),
		mountedCards:      make(map[string]mountedCardState),
		mountedSettings:   make(map[string]mountedSettingsSurface),
		sideSurfaceBySide: make(map[string]string),
		bgSyncedMeta:      make(map[string]bgMetaSyncState),
		pendingQuotes:     make(map[string][]pendingQuote),
		spawnedBySide:     make(map[string][]string),
		parentCancelNotes: make(map[string]string),
		publishedStart:    make(map[string]bool),
		revs:              make(map[string]uint64),
	}

	// 以下注册均采用静态合法标识与非空处理器，在未启动的新 Server 上恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	mustRegisterTool(ToolReadMainChat, srv.Tool(ToolReadMainChat, readMainChatSchema, svc.handleReadMainChat))
	mustRegisterTool(ToolControlMain, srv.Tool(ToolControlMain, controlMainSchema, svc.handleControlMain))
	mustRegisterTool(ToolDispatchTask, srv.Tool(ToolDispatchTask, dispatchTaskSchema, svc.handleDispatchTask))
	mustRegisterTool(ToolSendToSession, srv.Tool(ToolSendToSession, sendToSessionSchema, svc.handleSendToSession))
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, svc.handleModelContextIntercept)
	_ = srv.OnIntercept(pluginapi.InterceptToolExecute, pluginapi.PhaseBefore, svc.handleToolExecuteBefore)
	_ = srv.OnCommandList(svc.handleCommandList)
	_ = srv.OnCommand(SlashCommandSide, svc.handleSlashCommand)
	_ = srv.OnCommand(SlashCommandBtw, svc.handleSlashCommand)
	_ = srv.OnCommand(CommandToggleSideChat, svc.handleToggleCommand)
	_ = srv.OnCommand(CommandNewSideChatTab, svc.handleNewTabCommand)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionClosed), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleLifecycleHook)

	return srv, manifest
}

// ContractSpec 返回便于应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用运行器都会构造独立 Server 实例，确保热停用后重启用时 revision 与缓存干净收敛。
func ContractSpec(id pluginapi.Identity, seed ...*Settings) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	var clonedSeed *Settings
	for _, s := range seed {
		if s != nil {
			clonedSeed = s.Clone()
			break
		}
	}
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		var srv *pluginsdk.Server
		if clonedSeed != nil {
			srv, _ = NewServer(normID, clonedSeed.Clone())
		} else {
			srv, _ = NewServer(normID)
		}
		return srv.RunStream(ctx, in, out)
	}
}

func (s *sideChatService) ownerID() string {
	return s.identity.ID
}

func (s *sideChatService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		s.mu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.mu.Unlock()

		qCtx, cancel := detachedGlobalContext(ctx, hostQueryTimeout)
		defer cancel()

		s.loadOrMigrateSettings(qCtx, host)
		s.restorePersistedState(qCtx, host)
	})
}

func (s *sideChatService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *sideChatService) resolveHost(fallback *pluginsdk.Host) *pluginsdk.Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fallback != nil {
		if s.host == nil {
			s.host = fallback
		}
		return fallback
	}
	return s.host
}

func (s *sideChatService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return pluginapi.NormalizeLocale(loc)
}

func (s *sideChatService) persistBindings(ctx context.Context, host *pluginsdk.Host) error {
	s.mu.Lock()
	snap := s.bindings.snapshot()
	s.mu.Unlock()
	return saveKVJSON(ctx, host, kvKeyBindings, snap)
}

func (s *sideChatService) persistMarks(ctx context.Context, host *pluginsdk.Host) error {
	s.mu.Lock()
	cp := make(map[string]ReadMark, len(s.marks))
	for k, v := range s.marks {
		cp[k] = v
	}
	s.mu.Unlock()
	return saveKVJSON(ctx, host, kvKeyMarks, cp)
}

func (s *sideChatService) persistSettings(ctx context.Context, host *pluginsdk.Host) error {
	s.mu.Lock()
	cur := s.settings
	s.mu.Unlock()
	return saveKVJSON(ctx, host, kvKeySettings, cur)
}

func (s *sideChatService) resolveTopParentID(ctx context.Context, host *pluginsdk.Host, rawSessionID string) string {
	sid := strings.TrimSpace(rawSessionID)
	if sid == "" {
		s.mu.Lock()
		sid = s.activeParentID
		s.mu.Unlock()
	}
	if sid == "" {
		return ""
	}
	s.mu.Lock()
	if bound, ok := s.bindings.tabForSide(sid); ok && bound.ParentID != "" {
		s.mu.Unlock()
		return bound.ParentID
	}
	s.mu.Unlock()

	if meta, err := fetchSessionMeta(ctx, host, sid); err == nil {
		if pid := meta.resolvedParentID(); pid != "" {
			return pid
		}
		if meta.ID != "" {
			return meta.ID
		}
	}
	return sid
}

func (s *sideChatService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	h := s.resolveHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == SettingsSlotID:
		surfID := firstNonEmpty(req.SurfaceID, SettingsSlotID)
		slotID := firstNonEmpty(req.SlotID, SettingsSlotID)
		s.mu.Lock()
		if prev, exists := s.mountedSettings[surfID]; exists && req.MountSeq > 0 && prev.MountSeq > 0 && req.MountSeq < prev.MountSeq {
			s.mu.Unlock()
			return nil
		}
		ms := mountedSettingsSurface{
			SurfaceID: surfID,
			SlotID:    slotID,
			MountSeq:  req.MountSeq,
		}
		s.mountedSettings[surfID] = ms
		s.mu.Unlock()
		return s.publishSettingsSurface(ctx, h, ms)

	case req.Kind == pluginapi.UISlotPanel || req.SlotID == PanelSlotID:
		surfID := firstNonEmpty(req.SurfaceID, PanelSlotID)
		slotID := firstNonEmpty(req.SlotID, PanelSlotID)
		args := parsePanelMountArgs(surfID, req.Context)

		reqSideID := args.SideSessionID
		parentID := args.ParentSessionID
		if rawSID := strings.TrimSpace(req.SessionID); rawSID != "" {
			s.mu.Lock()
			bound, isBoundSide := s.bindings.tabForSide(rawSID)
			s.mu.Unlock()
			if isBoundSide {
				if reqSideID == "" {
					reqSideID = rawSID
				}
				if parentID == "" {
					parentID = bound.ParentID
				}
			} else if parentID == "" {
				parentID = s.resolveTopParentID(ctx, h, rawSID)
			}
		}
		if parentID == "" && reqSideID != "" {
			parentID = s.resolveTopParentID(ctx, h, reqSideID)
		}
		if parentID == "" {
			parentID = s.resolveTopParentID(ctx, h, "")
		}

		s.mu.Lock()
		panel, accepted := s.bindMountedPanelLocked(surfID, slotID, parentID, reqSideID, args.BindingTabID, args.TabKeyToken, args.PanelTabID, req.MountSeq)
		s.mu.Unlock()
		if !accepted {
			return nil
		}
		panel = s.ensureMountedPanelBinding(ctx, h, panel, reqSideID, args.BindingTabID, args.TabKeyToken, req.SessionID)
		if err := s.publishPanelSurface(ctx, h, panel); err != nil {
			return err
		}
		if panel.ParentSessionID != "" {
			_ = s.publishStartPaneForParent(ctx, h, panel.ParentSessionID)
		}
		return nil

	case req.Kind == pluginapi.UISlotToolCard || req.SlotID == DispatchCardSlotID:
		st := s.parseMountedDispatchCard(req)
		s.mu.Lock()
		if prev, exists := s.mountedCards[st.SurfaceID]; exists && st.MountSeq > 0 && prev.MountSeq > 0 && st.MountSeq < prev.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedCards[st.SurfaceID] = st
		s.mu.Unlock()
		return s.publishDispatchCardSurface(ctx, h, st)

	default:
		return nil
	}
}

func (s *sideChatService) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, host *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}
	panelClosed := strings.EqualFold(strings.TrimSpace(body.Reason), "panel_closed")

	var closeTabID, closeSideID string
	s.mu.Lock()
	if cur, ok := s.mountedPanels[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedPanels, sid)
			delete(s.bgSyncedMeta, sid)
			if panelClosed {
				closeTabID = cur.BindingTabID
				closeSideID = cur.SideSessionID
				if closeSideID != "" && s.sideSurfaceBySide[closeSideID] == sid {
					delete(s.sideSurfaceBySide, closeSideID)
				}
			} else if cur.SideSessionID != "" {
				// 切走标签或收起面板时保留最近顶层 SurfaceID 映射，以便后台回合结束继续推送标题与未读圆点。
				s.sideSurfaceBySide[cur.SideSessionID] = sid
			}
		}
	} else if panelClosed {
		// 后台未挂载标签直接被用户点 × 关闭时，按最近记录的 SurfaceID 反查对应侧聊绑定并删除子会话。
		for sideID, lastSurf := range s.sideSurfaceBySide {
			if lastSurf == sid {
				closeSideID = sideID
				delete(s.sideSurfaceBySide, sideID)
				break
			}
		}
		delete(s.bgSyncedMeta, sid)
	}
	if cur, ok := s.mountedCards[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedCards, sid)
		}
	}
	if cur, ok := s.mountedSettings[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedSettings, sid)
		}
	}
	if panelClosed && closeTabID == "" && closeSideID != "" {
		if ent, ok := s.bindings.tabForSide(closeSideID); ok {
			closeTabID = ent.TabID
		}
	}
	s.mu.Unlock()

	if panelClosed && (closeTabID != "" || closeSideID != "") {
		h := s.resolveHost(host)
		if closeTabID != "" {
			_, _ = s.finalizeCloseTab(ctx, h, closeTabID, closePanelOpts{sendClosePanel: false})
		} else if closeSideID != "" {
			_ = deleteSessionTree(ctx, h, s.ownerID(), closeSideID)
		}
	}
	return nil
}

func (s *sideChatService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	h := s.resolveHost(host)

	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	panels := make([]mountedPanelState, 0, len(s.mountedPanels))
	for _, p := range s.mountedPanels {
		panels = append(panels, p)
	}
	cards := make([]mountedCardState, 0, len(s.mountedCards))
	for _, c := range s.mountedCards {
		cards = append(cards, c)
	}
	startParents := make([]string, 0, len(s.publishedStart))
	for pid := range s.publishedStart {
		startParents = append(startParents, pid)
	}
	s.mu.Unlock()

	slices.Sort(startParents)
	for _, p := range panels {
		_ = s.publishPanelSurface(ctx, h, p)
	}
	for _, c := range cards {
		_ = s.publishDispatchCardSurface(ctx, h, c)
	}
	for _, pid := range startParents {
		_ = s.publishStartPaneForParent(ctx, h, pid)
	}
	return nil
}

func (s *sideChatService) recordDispatch(rec dispatchRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := firstNonEmpty(rec.TaskID, rec.CallID)
	if key == "" {
		return
	}
	if rec.TaskID == "" {
		rec.TaskID = key
	}
	now := time.Now().UnixMilli()
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if _, exists := s.dispatches[key]; !exists {
		s.dispatchOrder = append(s.dispatchOrder, key)
	}
	s.dispatches[key] = rec
	for len(s.dispatchOrder) > maxDispatchRecords {
		oldest := s.dispatchOrder[0]
		s.dispatchOrder = s.dispatchOrder[1:]
		delete(s.dispatches, oldest)
	}
}

func (s *sideChatService) findDispatch(taskID, callID string) (dispatchRecord, bool) {
	tid := strings.TrimSpace(taskID)
	cid := strings.TrimSpace(callID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if tid != "" {
		if rec, ok := s.dispatches[tid]; ok {
			return rec, true
		}
	}
	if cid != "" {
		if rec, ok := s.dispatches[cid]; ok {
			return rec, true
		}
		for _, k := range s.dispatchOrder {
			if rec, ok := s.dispatches[k]; ok && rec.CallID == cid {
				return rec, true
			}
		}
	}
	return dispatchRecord{}, false
}

func (s *sideChatService) visibleDispatchesForChild(childID string) []dispatchRecord {
	cid := strings.TrimSpace(childID)
	if cid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var active []dispatchRecord
	var terminal []dispatchRecord
	for _, k := range s.dispatchOrder {
		rec, ok := s.dispatches[k]
		if !ok || rec.ChildID != cid || rec.Dismissed {
			continue
		}
		switch rec.Status {
		case "queued", "running", "steered":
			active = append(active, rec)
		case "done", "sent", "failed", "stopped":
			terminal = append(terminal, rec)
		}
	}
	if len(terminal) > recentDoneKeep {
		terminal = terminal[len(terminal)-recentDoneKeep:]
	}
	out := make([]dispatchRecord, 0, len(terminal)+len(active))
	out = append(out, terminal...)
	out = append(out, active...)
	return out
}

func mustRegisterTool(name string, err error) {
	if err != nil {
		panic("sidechat: register tool " + name + ": " + err.Error())
	}
}

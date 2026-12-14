// server.go 实现 plume.side-chat 纯 v2 契约插件服务端装配（NewServer / ContractSpec）、
// 启动期旧设置一次性迁入 KV、状态恢复、MultiInstance 单标签面板挂载/卸载与 /side 斜杠命令入口。
package sidechat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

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

	host            *pluginsdk.Host
	locale          string
	settings        Settings
	activeParentID  string
	bindings        *bindingStore
	marks           map[string]ReadMark
	changes         *changeTracker
	dispatches      map[string]dispatchRecord
	dispatchOrder   []string
	pendingClose    map[string]*pendingClosePrompt
	mountedPanels   map[string]mountedPanelState
	mountedCards    map[string]mountedCardState
	mountedSettings map[string]mountedSettingsSurface
	publishedStart  map[string]bool
	revs            map[string]uint64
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
		identity:        normID,
		seed:            clonedSeed,
		readyCh:         make(chan struct{}),
		locale:          srv.Locale(),
		bindings:        newBindingStore(),
		marks:           make(map[string]ReadMark),
		changes:         newChangeTracker(),
		dispatches:      make(map[string]dispatchRecord),
		pendingClose:    make(map[string]*pendingClosePrompt),
		mountedPanels:   make(map[string]mountedPanelState),
		mountedCards:    make(map[string]mountedCardState),
		mountedSettings: make(map[string]mountedSettingsSurface),
		publishedStart:  make(map[string]bool),
		revs:            make(map[string]uint64),
	}

	// 以下注册均采用静态合法标识与非空处理器，在未启动的新 Server 上恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	_ = srv.Tool(ToolReadMainChat, readMainChatSchema, svc.handleReadMainChat)
	_ = srv.Tool(ToolControlMain, controlMainSchema, svc.handleControlMain)
	_ = srv.Tool(ToolDispatchTask, dispatchTaskSchema, svc.handleDispatchTask)
	_ = srv.Tool(ToolSendToSession, sendToSessionSchema, svc.handleSendToSession)
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, svc.handleModelContextIntercept)
	_ = srv.OnCommandList(svc.handleCommandList)
	_ = srv.OnCommand(SlashCommandSide, svc.handleSlashCommand)
	_ = srv.OnCommand(SlashCommandBtw, svc.handleSlashCommand)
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

func (s *sideChatService) loadOrMigrateSettings(ctx context.Context, host *pluginsdk.Host) {
	var stored Settings
	found, err := loadKVJSON(ctx, host, kvKeySettings, &stored)
	if err == nil && found {
		stored.DefaultModelID = strings.TrimSpace(stored.DefaultModelID)
		s.mu.Lock()
		s.settings = stored
		s.mu.Unlock()
		return
	}

	var migrated Settings
	shouldPersist := false
	if s.seed != nil {
		migrated = *s.seed.Clone()
		shouldPersist = true
	}
	s.mu.Lock()
	s.settings = migrated
	s.mu.Unlock()

	if shouldPersist && err == nil {
		// 首次启动且 KV 尚无设置记录时，将旧 PluginPrefs 种子一次性写入插件持久化 KV。
		_ = saveKVJSON(ctx, host, kvKeySettings, migrated)
	}
}

func (s *sideChatService) restorePersistedState(ctx context.Context, host *pluginsdk.Host) {
	var bindSnap persistedBindings
	if found, err := loadKVJSON(ctx, host, kvKeyBindings, &bindSnap); err == nil && found {
		s.mu.Lock()
		s.bindings.restore(bindSnap)
		s.mu.Unlock()
	}
	var markSnap map[string]ReadMark
	if found, err := loadKVJSON(ctx, host, kvKeyMarks, &markSnap); err == nil && found && len(markSnap) > 0 {
		s.mu.Lock()
		for sid, mk := range markSnap {
			if strings.TrimSpace(sid) != "" && strings.TrimSpace(mk.ParentID) != "" {
				s.marks[strings.TrimSpace(sid)] = mk
			}
		}
		s.mu.Unlock()
	}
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

func (s *sideChatService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	if cur, ok := s.mountedPanels[sid]; ok {
		if body.MountSeq == 0 || cur.MountSeq == 0 || body.MountSeq >= cur.MountSeq {
			delete(s.mountedPanels, sid)
		}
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
	s.mu.Unlock()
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

func (s *sideChatService) handleCommandList(_ context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	txt := textsForLocale(s.currentLocale(host))
	return []pluginapi.CommandDecl{
		{
			Name:        SlashCommandSide,
			Prefix:      "/",
			Title:       txt.panelTitle,
			Description: txt.slashSideDesc,
			Usage:       "/side [question]",
		},
		{
			Name:        SlashCommandBtw,
			Prefix:      "/",
			Title:       txt.panelTitle,
			Description: txt.slashSideDesc,
			Usage:       "/btw [question]",
		},
	}, nil
}

func (s *sideChatService) handleSlashCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	h := s.resolveHost(host)
	parentID := s.resolveTopParentID(ctx, h, req.SessionID)
	if parentID == "" {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "side-chat command requires an active session")
	}

	question := strings.TrimSpace(req.Args)
	var (
		tab tabBinding
		err error
	)
	if question == "" {
		tab, err = s.activateOrCreateTab(ctx, h, activateTabOpts{
			parentID:     parentID,
			allowReuse:   true,
			preferActive: true,
		})
	} else {
		// 若当前父会话已有尚无消息的空白侧聊标签（如刚展开侧聊面板自动建好的空会话），直接复用并发送问题，避免遗留孤立空标签。
		var reusedEmpty tabBinding
		s.mu.Lock()
		if cand, ok := s.bindings.activeTab(parentID); ok && cand.SideID != "" {
			reusedEmpty = cand
		}
		s.mu.Unlock()
		if reusedEmpty.SideID != "" && !s.sideSessionHasMessages(ctx, h, reusedEmpty.SideID) {
			if _, startErr := h.Subsessions().Start(ctx, pluginapi.SubsessionStartRequest{
				SessionID: reusedEmpty.SideID,
				Prompt:    question,
			}); startErr != nil {
				return pluginapi.CommandExecResponse{}, startErr
			}
			tab = reusedEmpty
		} else {
			tab, err = s.activateOrCreateTab(ctx, h, activateTabOpts{
				parentID:      parentID,
				allowReuse:    false,
				initialPrompt: question,
			})
		}
	}
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}

	s.bindTabToMountedPanel("", tab, false)
	_ = s.publishPanelsForParent(ctx, h, parentID)
	_ = s.publishStartPaneForParent(ctx, h, parentID)

	data, _ := json.Marshal(map[string]any{
		"parentSessionId": parentID,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"panelSlotId":     PanelSlotID,
	})
	txt := textsForLocale(s.currentLocale(h))
	output := fmt.Sprintf("%s (%s)", txt.panelTitle, tab.SideID)
	if question != "" {
		output = fmt.Sprintf("%s: %s", txt.panelTitle, truncateRunes(question, 80))
	}
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  output,
		Data:    data,
	}, nil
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
		case "queued", "running", "steered", "pending":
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

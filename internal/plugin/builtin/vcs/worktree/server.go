// server.go 实现 plume.worktree 纯 v2 契约插件服务端装配（NewServer / ContractSpec）、
// 启动初始化、ui.mount/ui.unmount/locale.changed 处理及线程安全内存快照管理。
package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type mountedSurface struct {
	surfaceID string
	slotID    string
	kind      pluginapi.UISlotKind
	sessionID string
	projectID string
	mountSeq  uint64
}

type worktreeService struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序：publishMu（串行化递增 revision 与 ui.publish）-> mu（保护内存状态缓存）。
	// 严禁在持有 publishMu 或 mu 期间发起 outbound CapWorktree / HostAction 同步 RPC，防止跨通道死锁。
	publishMu sync.Mutex
	revs      map[string]uint64

	mu                sync.Mutex
	host              *pluginsdk.Host
	locale            string
	config            pluginapi.WorktreeConfig
	resolvedRoot      string
	items             []pluginapi.WorktreeManagedItem
	settingsPage      int
	pageBindings      map[string]string
	statuses          map[string]pluginapi.WorktreeStatusResponse
	projectPicks      map[string]bool
	activeSessionID   string
	publishedChips    map[string]bool
	deleteNoteMounted map[string]bool
	mountedSurfaces   map[string]mountedSurface
}

// NewServer 构造发行身份参数化的受管 Git 工作树纯契约插件服务端与对应 v2 清单。
// 当 id.ID 为空时默认采用 PluginID；非空时原样保留调用方发行身份以支持仓库外独立移植运行。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	svc := &worktreeService{
		readyCh:           make(chan struct{}),
		revs:              make(map[string]uint64),
		locale:            srv.Locale(),
		config:            pluginapi.WorktreeConfig{KeepLimit: defaultKeepLimit},
		pageBindings:      make(map[string]string),
		statuses:          make(map[string]pluginapi.WorktreeStatusResponse),
		projectPicks:      make(map[string]bool),
		publishedChips:    make(map[string]bool),
		deleteNoteMounted: make(map[string]bool),
		mountedSurfaces:   make(map[string]mountedSurface),
	}

	// 以下注册在未启动的新 Server 上仅校验非空回调与合法事件名，恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionClosed), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionStopped), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleHookEvent)
	_ = srv.OnSessionEvent(svc.handleSessionEvent)

	return srv, manifest
}

// ContractSpec 返回便于宿主零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用 RunStream 都构造独立 Server 实例，确保热停用后重启用时 revision 与缓存干净收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (s *worktreeService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		s.mu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.mu.Unlock()

		var activeChips []string
		if host != nil {
			if listResp, err := host.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: false}); err == nil {
				activeChips = s.applyListSnapshot(listResp, true)
			} else if cfgResp, cfgErr := host.Worktree().GetConfig(ctx); cfgErr == nil {
				s.applyConfigSnapshot(cfgResp)
			}
		}

		// 启动初期发布若遇连接已关闭将在后续 ui.mount 自动重试，不阻塞 readyCh 就绪信号。
		_ = s.publishSettings(ctx, host)
		for i, sid := range activeChips {
			if i >= maxStartupChipEmit {
				break
			}
			_ = s.publishSessionChipFromCache(ctx, host, sid)
		}
	})
}

func (s *worktreeService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *worktreeService) resolveHost(host *pluginsdk.Host) *pluginsdk.Host {
	if host != nil {
		s.mu.Lock()
		if s.host == nil {
			s.host = host
		}
		s.mu.Unlock()
		return host
	}
	s.mu.Lock()
	h := s.host
	s.mu.Unlock()
	return h
}

func (s *worktreeService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return pluginapi.NormalizeLocale(loc)
}

func (s *worktreeService) applyConfigSnapshot(resp pluginapi.WorktreeConfigResponse) {
	s.mu.Lock()
	s.config = resp.Config
	s.resolvedRoot = strings.TrimSpace(resp.ResolvedRootDir)
	s.mu.Unlock()
}

func (s *worktreeService) applyListSnapshot(resp pluginapi.WorktreeListResponse, seedActive bool) []string {
	itemsCopy := append([]pluginapi.WorktreeManagedItem(nil), resp.Items...)
	var activeSIDs []string

	s.mu.Lock()
	s.items = itemsCopy
	s.config = resp.Config
	s.resolvedRoot = strings.TrimSpace(resp.ResolvedRootDir)
	if seedActive {
		for i := range itemsCopy {
			it := itemsCopy[i]
			sid := strings.TrimSpace(it.SessionID)
			if sid == "" || !it.Active {
				continue
			}
			if !it.HasActiveWorktree && strings.TrimSpace(it.Error) == "" {
				continue
			}
			s.statuses[sid] = statusFromManagedItem(it)
			if s.activeSessionID == "" {
				s.activeSessionID = sid
			}
			activeSIDs = append(activeSIDs, sid)
		}
	}
	s.mu.Unlock()
	return activeSIDs
}

func statusFromManagedItem(it pluginapi.WorktreeManagedItem) pluginapi.WorktreeStatusResponse {
	return pluginapi.WorktreeStatusResponse{
		SessionID:         it.SessionID,
		ProjectID:         it.ProjectID,
		HasActiveWorktree: it.HasActiveWorktree,
		Branch:            it.Branch,
		Base:              it.Base,
		Root:              it.Root,
		CWD:               it.CWD,
		RepoRoot:          it.RepoRoot,
		SubDir:            it.SubDir,
		Detached:          it.Detached,
		Error:             it.Error,
		Exists:            it.Exists,
		Dirty:             it.Dirty,
		Uncommitted:       append([]string(nil), it.Uncommitted...),
		UnmergedCount:     it.UnmergedCount,
		BehindCount:       it.BehindCount,
		Conflicted:        it.Conflicted,
		ConflictFiles:     append([]string(nil), it.ConflictFiles...),
		CurrentBranch:     it.CurrentBranch,
		BranchExists:      it.BranchExists,
		BaseExists:        it.BaseExists,
		CreatedAt:         it.CreatedAt,
		UpdatedAt:         it.UpdatedAt,
	}
}

func (s *worktreeService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	h := s.resolveHost(host)

	switch req.Kind {
	case pluginapi.UISlotNativeSettings:
		if h != nil {
			resp, err := h.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: true})
			if err != nil {
				return err
			}
			s.applyListSnapshot(resp, false)
		}
		if err := s.publishSettings(ctx, h); err != nil {
			return err
		}
		s.trackMountedSurface(req)
		return nil

	case pluginapi.UISlotComposerChip:
		reqSID := strings.TrimSpace(req.SessionID)
		if reqSID == "" {
			// 新会话芯片（仅含 projectId、无 sessionId）绝不回退到上一个无关的 activeSessionID。
			if extractProjectIDFromContext(req.Context) != "" {
				s.trackMountedSurface(req)
			}
			return nil
		}
		s.mu.Lock()
		s.activeSessionID = reqSID
		s.mu.Unlock()
		if err := s.refreshAndPublishSession(ctx, h, reqSID, sessionRefreshOpts{refresh: true}); err != nil {
			return err
		}
		s.trackMountedSurface(req)
		return nil

	case pluginapi.UISlotDeleteNote:
		sid := s.resolveTargetSession(req.SessionID)
		if sid == "" {
			return nil
		}
		s.mu.Lock()
		s.deleteNoteMounted[sid] = true
		s.mu.Unlock()
		return s.refreshAndPublishSession(ctx, h, sid, sessionRefreshOpts{refresh: true, publishDeleteNote: true})

	default:
		return nil
	}
}

func (s *worktreeService) handleUIUnmount(ctx context.Context, body pluginapi.UIUnmountBody, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	s.untrackMountedSurface(body.SurfaceID, body.MountSeq)

	sid, ok := parseSessionSurfaceForSlot(body.SurfaceID, DeleteNoteSlotID)
	if !ok {
		return nil
	}
	s.mu.Lock()
	wasMounted := s.deleteNoteMounted[sid]
	delete(s.deleteNoteMounted, sid)
	s.mu.Unlock()
	if !wasMounted {
		return nil
	}
	return s.clearSessionDeleteNote(ctx, s.resolveHost(host), sid)
}

func (s *worktreeService) trackMountedSurface(req pluginapi.UIMountRequest) {
	surfaceID := strings.TrimSpace(req.SurfaceID)
	if surfaceID == "" || req.MountSeq == 0 {
		return
	}
	if req.Kind != pluginapi.UISlotNativeSettings && req.Kind != pluginapi.UISlotComposerChip {
		return
	}
	defaultSlot := SettingsSlotID
	if req.Kind == pluginapi.UISlotComposerChip {
		defaultSlot = ComposerChipSlotID
	}
	entry := mountedSurface{
		surfaceID: surfaceID,
		slotID:    firstNonEmpty(req.SlotID, defaultSlot),
		kind:      req.Kind,
		sessionID: strings.TrimSpace(req.SessionID),
		projectID: extractProjectIDFromContext(req.Context),
		mountSeq:  req.MountSeq,
	}
	s.mu.Lock()
	// 仅接受不低于当前序号的挂载，防止乱序到达的旧挂载覆盖新序号。
	if cur, exists := s.mountedSurfaces[surfaceID]; !exists || req.MountSeq >= cur.mountSeq {
		s.mountedSurfaces[surfaceID] = entry
	}
	s.mu.Unlock()
}

func (s *worktreeService) untrackMountedSurface(surfaceID string, mountSeq uint64) {
	id := strings.TrimSpace(surfaceID)
	if id == "" {
		return
	}
	s.mu.Lock()
	if cur, exists := s.mountedSurfaces[id]; exists {
		// 按精确 (surfaceID, mountSeq) 注销（mountSeq==0 兼容无序号旧调用），防止迟到的旧卸载误删新挂载。
		if mountSeq == 0 || mountSeq == cur.mountSeq {
			delete(s.mountedSurfaces, id)
		}
	}
	s.mu.Unlock()
}

func extractProjectIDFromContext(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var payload struct {
		ProjectID string `json:"projectId,omitempty"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.ProjectID)
}

func parseSessionSurfaceForSlot(surfaceID, slotID string) (string, bool) {
	const prefix = "session:"
	suffix := ":" + slotID
	if !strings.HasPrefix(surfaceID, prefix) || !strings.HasSuffix(surfaceID, suffix) {
		return "", false
	}
	sid := surfaceID[len(prefix) : len(surfaceID)-len(suffix)]
	if sid == "" || strings.ContainsAny(sid, " \t\r\n:") {
		return "", false
	}
	return sid, true
}

func (s *worktreeService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	h := s.resolveHost(host)

	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	chipSIDs := make([]string, 0, len(s.publishedChips))
	for sid := range s.publishedChips {
		chipSIDs = append(chipSIDs, sid)
	}
	noteSIDs := make([]string, 0, len(s.deleteNoteMounted))
	for sid := range s.deleteNoteMounted {
		noteSIDs = append(noteSIDs, sid)
	}
	s.mu.Unlock()

	slices.Sort(chipSIDs)
	slices.Sort(noteSIDs)

	if err := s.publishSettings(ctx, h); err != nil {
		return err
	}
	for _, sid := range chipSIDs {
		// 语言切换尽力刷新所有活跃芯片，单会话失败不阻断其余会话文案同步。
		_ = s.publishSessionChipFromCache(ctx, h, sid)
	}
	for _, sid := range noteSIDs {
		_ = s.publishSessionDeleteNoteFromCache(ctx, h, sid)
	}
	return nil
}

// server.go 实现 plume.subagents 纯 v2 契约插件服务端（NewServer / ContractSpec）、
// 内存调度状态管理、插件 KV 配置持久化与工作区 .plume/agents/*.md 受控读取加载器。
package subagents

import (
	"context"
	"encoding/json"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	kvLoadTimeout          = 5 * time.Second
	workspaceCacheTTL      = 3 * time.Second
	maxWorkspaceRoleFiles  = 64
	defaultMaxRunningSlots = MaxRunning
)

type activeRun struct {
	TaskID          string
	ParentSessionID string
	ChildSessionID  string
	ToolCallID      string
	Role            RoleSpec
	Description     string
	Prompt          string
	CWD             string
	Model           string
	Thinking        string
	Epoch           uint64
	Salvage         bool
	YieldRetries    int
	YieldAccepted   bool
	Yielded         json.RawMessage
	YieldWarnings   []string
	Guard           *checkpointGuard
	CreatedAt       int64
}

type queuedTask struct {
	TaskID          string
	ParentSessionID string
	ToolCallID      string
	ResumeSessionID string
	Role            RoleSpec
	Description     string
	Prompt          string
	CWD             string
	Model           string
	Thinking        string
	Epoch           uint64
	CreatedAt       int64
}

type mountedPanel struct {
	SurfaceID       string
	SlotID          string
	SessionID       string
	TaskID          string
	MultiTab        bool
	MountSeq        uint64
	HasSyncedUnread bool
	LastUnread      bool
}

type mountedToolCard struct {
	SurfaceID  string
	SlotID     string
	SessionID  string
	TaskID     string
	ToolCallID string
	Role       string
	Desc       string
	MountSeq   uint64
}

type mountedSettingsSurface struct {
	SurfaceID string
	SlotID    string
	MountSeq  uint64
}

type workspaceRoleCache struct {
	loadedAt time.Time
	roles    []RoleSpec
}

type subagentsService struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序约定：publishMu（串行化同表面版本号递增与 ui.publish）-> mu（短持保护内存状态）；
	// 所有宿主能力往返（Subsessions / ParentQueue / Store / Workspace / HostAction）必须在锁外执行，避免双向 RPC 死锁。
	publishMu sync.Mutex
	mu        sync.Mutex

	host   *pluginsdk.Host
	locale string
	nowFn  func() time.Time

	choices     map[string]AgentChoice
	disabled    map[string]bool
	customRoles map[string]CustomRoleRecord
	wsCache     map[string]workspaceRoleCache

	parentEpoch   map[string]uint64
	runningByPar  map[string][]string
	queueByPar    map[string][]*queuedTask
	runsByTask    map[string]*activeRun
	runBySession  map[string]*activeRun
	taskSnapshot  map[string]pluginapi.CollabTaskSnapshot
	sessionCWD    map[string]string
	selectedTasks map[string]string

	mountedPanels     map[string]mountedPanel
	mountedCards      map[string]mountedToolCard
	mountedSettings   map[string]mountedSettingsSurface
	mountedDeliveries map[string]mountedDelivery
	mountedEnv        map[string]bool
	envBindings       map[string]map[string]string
	awaitWatches      map[string]*awaitWatch
	startItems        map[string]map[string]string // sessionID -> itemID -> title
	revs              map[string]uint64
}

// NewServer 构造发行身份参数化的 plume.subagents 纯契约插件服务端与对应 v2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	svc := &subagentsService{
		readyCh:           make(chan struct{}),
		locale:            srv.Locale(),
		nowFn:             time.Now,
		choices:           make(map[string]AgentChoice),
		disabled:          make(map[string]bool),
		customRoles:       make(map[string]CustomRoleRecord),
		wsCache:           make(map[string]workspaceRoleCache),
		parentEpoch:       make(map[string]uint64),
		runningByPar:      make(map[string][]string),
		queueByPar:        make(map[string][]*queuedTask),
		runsByTask:        make(map[string]*activeRun),
		runBySession:      make(map[string]*activeRun),
		taskSnapshot:      make(map[string]pluginapi.CollabTaskSnapshot),
		sessionCWD:        make(map[string]string),
		selectedTasks:     make(map[string]string),
		mountedPanels:     make(map[string]mountedPanel),
		mountedCards:      make(map[string]mountedToolCard),
		mountedSettings:   make(map[string]mountedSettingsSurface),
		mountedDeliveries: make(map[string]mountedDelivery),
		mountedEnv:        make(map[string]bool),
		envBindings:       make(map[string]map[string]string),
		awaitWatches:      make(map[string]*awaitWatch),
		startItems:        make(map[string]map[string]string),
		revs:              make(map[string]uint64),
	}

	// 以下全部使用静态合法标识与非空处理器，在未启动的新 Server 上恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	mustRegisterTool(ToolTask, srv.Tool(ToolTask, taskToolSchema, svc.handleTaskTool))
	mustRegisterTool(ToolStopSubagent, srv.Tool(ToolStopSubagent, stopSubagentToolSchema, svc.handleStopSubagentTool))
	mustRegisterTool(ToolYield, srv.Tool(ToolYield, yieldToolSchema, svc.handleYieldTool))
	_ = srv.OnCommandList(svc.handleCommandList)
	_ = srv.OnCommand(CommandTogglePanel, svc.handleTogglePanelCommand)
	_ = srv.OnCommand(CommandStopAll, svc.handleStopAllCommand)
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, svc.handleModelContextIntercept)
	_ = srv.OnIntercept(pluginapi.InterceptToolExecute, pluginapi.PhaseBefore, svc.handleToolExecuteIntercept)
	_ = srv.OnMention(svc.handleMentionQuery)
	_ = srv.OnResource(ResourceSchemeAgent, pluginsdk.ResourceHandlers{
		List: svc.handleResourceList,
		Read: svc.handleResourceRead,
	})
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionStopped), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventContextReset), svc.handleLifecycleHook)

	return srv, manifest
}

// ContractSpec 返回便于应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用运行器都会构造独立 Server 实例，确保热停用后重启用时状态与 revision 重新收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (s *subagentsService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		s.mu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.mu.Unlock()

		qCtx, cancel := detachedContext(ctx, kvLoadTimeout)
		defer cancel()
		s.loadPersistedState(qCtx, host)
	})
}

func (s *subagentsService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *subagentsService) currentHost(fallback *pluginsdk.Host) *pluginsdk.Host {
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

func (s *subagentsService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if loc != "" {
		return loc
	}
	if host != nil {
		return host.Locale()
	}
	return pluginapi.LocaleZhHans
}

func (s *subagentsService) nowMs() int64 {
	if s.nowFn != nil {
		return s.nowFn().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (s *subagentsService) nextRev(surfaceID string) uint64 {
	s.mu.Lock()
	s.revs[surfaceID]++
	rev := s.revs[surfaceID]
	s.mu.Unlock()
	return rev
}

// --- 插件 KV 持久化（choices / disabled / custom_roles）---

func (s *subagentsService) loadPersistedState(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	store := host.Store()

	choices := map[string]AgentChoice{}
	if raw, found, err := store.Get(ctx, kvKeyChoices); err == nil && found && len(raw) > 0 {
		var loaded map[string]AgentChoice
		if json.Unmarshal(raw, &loaded) == nil {
			for k, v := range loaded {
				if norm := normalizeRoleName(firstNonEmpty(v.Agent, k)); norm != "" {
					v.Agent = norm
					v.Model = strings.TrimSpace(v.Model)
					v.Thinking = normalizeThinking(v.Thinking)
					if v.Model != "" || v.Thinking != "" {
						choices[norm] = v
					}
				}
			}
		}
	}

	disabled := map[string]bool{}
	if raw, found, err := store.Get(ctx, kvKeyDisabled); err == nil && found && len(raw) > 0 {
		var loaded map[string]bool
		if json.Unmarshal(raw, &loaded) == nil {
			for k, v := range loaded {
				if norm := normalizeRoleName(k); norm != "" && v {
					disabled[norm] = true
				}
			}
		}
	}

	customRoles := map[string]CustomRoleRecord{}
	if raw, found, err := store.Get(ctx, kvKeyCustomRoles); err == nil && found && len(raw) > 0 {
		var loaded map[string]CustomRoleRecord
		if json.Unmarshal(raw, &loaded) == nil {
			for k, rec := range loaded {
				if norm := normalizeRoleName(firstNonEmpty(rec.Name, k)); norm != "" {
					rec.Name = norm
					customRoles[norm] = rec
				}
			}
		}
	}

	s.mu.Lock()
	s.choices = choices
	s.disabled = disabled
	s.customRoles = customRoles
	s.mu.Unlock()
}

func (s *subagentsService) persistChoices(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	s.mu.Lock()
	snap := make(map[string]AgentChoice, len(s.choices))
	for k, v := range s.choices {
		snap[k] = v
	}
	s.mu.Unlock()
	return host.Store().Set(ctx, kvKeyChoices, snap)
}

func (s *subagentsService) persistDisabled(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	s.mu.Lock()
	snap := make(map[string]bool, len(s.disabled))
	for k, v := range s.disabled {
		if v {
			snap[k] = true
		}
	}
	s.mu.Unlock()
	return host.Store().Set(ctx, kvKeyDisabled, snap)
}

func (s *subagentsService) persistCustomRoles(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	s.mu.Lock()
	snap := make(map[string]CustomRoleRecord, len(s.customRoles))
	for k, v := range s.customRoles {
		snap[k] = v
	}
	s.mu.Unlock()
	return host.Store().Set(ctx, kvKeyCustomRoles, snap)
}

// --- 工作区 .plume/agents/*.md 受控只读加载（CapWorkspaceRead）---

type workspaceListEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

func (s *subagentsService) invalidateWorkspaceCache() {
	s.mu.Lock()
	clear(s.wsCache)
	s.mu.Unlock()
}

func (s *subagentsService) loadWorkspaceRoles(ctx context.Context, host *pluginsdk.Host, callID, sessionID, cwd string) []RoleSpec {
	cacheKey := firstNonEmpty(cwd, sessionID)
	now := time.Now()
	if s.nowFn != nil {
		now = s.nowFn()
	}

	if cacheKey != "" {
		s.mu.Lock()
		if entry, ok := s.wsCache[cacheKey]; ok && now.Sub(entry.loadedAt) < workspaceCacheTTL {
			out := cloneRoleSlice(entry.roles)
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
	}

	if host == nil {
		if diskRoles, derr := s.loadAuthorizedWorkspaceRoles(ctx, nil, sessionID, cwd); derr == nil {
			if cacheKey != "" {
				s.mu.Lock()
				s.wsCache[cacheKey] = workspaceRoleCache{loadedAt: now, roles: cloneRoleSlice(diskRoles)}
				s.mu.Unlock()
			}
			return diskRoles
		}
		return nil
	}

	cid := strings.TrimSpace(callID)
	sid := strings.TrimSpace(sessionID)
	listPayload, _ := json.Marshal(map[string]string{"path": workspaceAgentsDir})
	res, err := host.Capability(ctx, pluginapi.CapWorkspaceRead, "list", cid, sid, listPayload)
	if err != nil {
		// 非工具上下文或宿主无该目录会话映射时，若 cwd 是受控本地真实目录则降级读盘，否则回退缓存或内置/KV 角色。
		if cid == "" {
			if diskRoles, derr := s.loadAuthorizedWorkspaceRoles(ctx, host, sid, cwd); derr == nil {
				if cacheKey != "" {
					s.mu.Lock()
					s.wsCache[cacheKey] = workspaceRoleCache{loadedAt: now, roles: cloneRoleSlice(diskRoles)}
					s.mu.Unlock()
				}
				return diskRoles
			}
		}
		if cacheKey != "" {
			s.mu.Lock()
			if entry, ok := s.wsCache[cacheKey]; ok {
				out := cloneRoleSlice(entry.roles)
				s.mu.Unlock()
				return out
			}
			s.mu.Unlock()
		}
		return nil
	}

	var listed struct {
		Entries []workspaceListEntry `json:"entries"`
	}
	if err := json.Unmarshal(res.Data, &listed); err != nil {
		return nil
	}

	mdPaths := make([]string, 0, len(listed.Entries))
	for _, entry := range listed.Entries {
		if entry.IsDir {
			continue
		}
		name := firstNonEmpty(entry.Name, path.Base(strings.ReplaceAll(entry.Path, "\\", "/")))
		if name == "" || strings.HasPrefix(name, ".") || !strings.EqualFold(path.Ext(name), ".md") {
			continue
		}
		relPath := firstNonEmpty(entry.Path, workspaceAgentsDir+"/"+name)
		mdPaths = append(mdPaths, relPath)
	}
	slices.Sort(mdPaths)
	if len(mdPaths) > maxWorkspaceRoleFiles {
		mdPaths = mdPaths[:maxWorkspaceRoleFiles]
	}

	wsRoles := make([]RoleSpec, 0, len(mdPaths))
	for _, relPath := range mdPaths {
		readPayload, _ := json.Marshal(map[string]string{"path": relPath})
		readCap, rerr := host.Capability(ctx, pluginapi.CapWorkspaceRead, "read", cid, sid, readPayload)
		if rerr != nil {
			continue
		}
		var fileRes pluginsdk.FileReadResult
		if json.Unmarshal(readCap.Data, &fileRes) != nil {
			continue
		}
		base := path.Base(strings.ReplaceAll(relPath, "\\", "/"))
		if spec, perr := ParseRoleMarkdown(base, fileRes.Content, RoleSourceWorkspace, relPath); perr == nil {
			wsRoles = append(wsRoles, spec)
		}
	}

	if cacheKey != "" {
		s.mu.Lock()
		s.wsCache[cacheKey] = workspaceRoleCache{loadedAt: now, roles: cloneRoleSlice(wsRoles)}
		s.mu.Unlock()
	}
	return wsRoles
}

func cloneRoleSlice(src []RoleSpec) []RoleSpec {
	out := make([]RoleSpec, len(src))
	for i, r := range src {
		out[i] = r.Clone()
	}
	return out
}

func (s *subagentsService) allRoles(ctx context.Context, host *pluginsdk.Host, callID, sessionID, cwd string) []RoleSpec {
	wsRoles := s.loadWorkspaceRoles(ctx, host, callID, sessionID, cwd)

	s.mu.Lock()
	customSnap := make(map[string]CustomRoleRecord, len(s.customRoles))
	for k, v := range s.customRoles {
		customSnap[k] = v
	}
	s.mu.Unlock()

	return mergeRoles(customSnap, wsRoles)
}

func (s *subagentsService) enabledRoles(ctx context.Context, host *pluginsdk.Host, callID, sessionID, cwd string) []RoleSpec {
	all := s.allRoles(ctx, host, callID, sessionID, cwd)
	s.mu.Lock()
	disabledSnap := make(map[string]bool, len(s.disabled))
	for k, v := range s.disabled {
		disabledSnap[k] = v
	}
	s.mu.Unlock()

	out := make([]RoleSpec, 0, len(all))
	for _, r := range all {
		if !disabledSnap[r.Name] {
			out = append(out, r)
		}
	}
	return out
}

func (s *subagentsService) resolveRole(ctx context.Context, host *pluginsdk.Host, callID, sessionID, cwd, rawName string) (RoleSpec, bool) {
	name := normalizeRoleName(rawName)
	if name == "" {
		name = "general"
	}
	for _, r := range s.allRoles(ctx, host, callID, sessionID, cwd) {
		if r.Name == name {
			return r, true
		}
	}
	return RoleSpec{}, false
}

func (s *subagentsService) isRoleDisabled(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disabled[normalizeRoleName(name)]
}

func (s *subagentsService) effectiveModelAndThinking(role RoleSpec, explicitModel, explicitThinking string) (string, string) {
	s.mu.Lock()
	choice := s.choices[role.Name]
	s.mu.Unlock()

	model := firstNonEmpty(explicitModel, choice.Model, role.Model)
	thinking := normalizeThinking(firstNonEmpty(explicitThinking, choice.Thinking, role.Thinking))
	return model, thinking
}

func (s *subagentsService) recordSessionCWD(sessionID, cwd string) {
	sid := strings.TrimSpace(sessionID)
	dir := strings.TrimSpace(cwd)
	if sid == "" || dir == "" {
		return
	}
	s.mu.Lock()
	s.sessionCWD[sid] = dir
	s.mu.Unlock()
}

func (s *subagentsService) lookupSessionCWD(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionCWD[strings.TrimSpace(sessionID)]
}

func (s *subagentsService) lookupChildRole(ctx context.Context, host *pluginsdk.Host, sessionID string) (RoleSpec, bool, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return RoleSpec{}, false, false
	}
	s.mu.Lock()
	if run := s.runBySession[sid]; run != nil {
		role := run.Role.Clone()
		salvage := run.Salvage
		s.mu.Unlock()
		return role, salvage, true
	}
	for _, snap := range s.taskSnapshot {
		if snap.ChildSessionID == sid {
			agentName := snap.Agent
			cwd := snap.CWD
			s.mu.Unlock()
			if role, found := s.resolveRole(ctx, host, "", sid, cwd, agentName); found {
				return role, false, true
			}
			return fallbackReadOnlyRole(agentName), false, true
		}
	}
	s.mu.Unlock()

	if host != nil {
		if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{ChildSessionID: sid}); err == nil && resp.Found && resp.Task != nil {
			s.cacheTaskSnapshot(*resp.Task)
			if role, found := s.resolveRole(ctx, host, "", sid, resp.Task.CWD, resp.Task.Agent); found {
				return role, false, true
			}
			return fallbackReadOnlyRole(resp.Task.Agent), false, true
		}
	}
	return RoleSpec{}, false, false
}

func (s *subagentsService) cacheTaskSnapshot(snap pluginapi.CollabTaskSnapshot) {
	if strings.TrimSpace(snap.ID) == "" {
		return
	}
	s.mu.Lock()
	s.taskSnapshot[snap.ID] = snap
	s.mu.Unlock()
}

func (s *subagentsService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)
	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	s.mu.Unlock()

	s.notifySettingsUpdated(ctx, targetHost)
	s.refreshAllPanels(ctx, targetHost)
	s.refreshAllToolCards(ctx, targetHost)
	s.refreshEnvironmentSections(ctx, targetHost, "")
	return nil
}

func mustRegisterTool(name string, err error) {
	if err != nil {
		panic("subagents: register tool " + name + ": " + err.Error())
	}
}

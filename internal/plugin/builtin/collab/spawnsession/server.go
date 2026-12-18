// server.go 实现 plume.spawn-session 纯 v2 契约插件服务端装配（NewServer / ContractSpec）、
// 启动期旧 Settings 一次性迁入 KV 及线程安全状态持久化。
package spawnsession

import (
	"bytes"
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

type turnCauseKind string

const (
	turnCauseUnknown  turnCauseKind = ""
	turnCauseHuman    turnCauseKind = "human"
	turnCauseNonHuman turnCauseKind = "non_human"
)

type offerWaiter struct {
	offer  PendingOffer
	respCh chan OfferDecision
	done   bool
}

type acceptedOffer struct {
	SessionID      string
	Title          string
	Model          string
	HasModelSet    bool
	ThinkingEffort string
	HasEffortSet   bool
	UseWorktree    bool
	HasWorktreeSet bool
	AcceptedAt     time.Time
}

type proposalDraft struct {
	UseWorktree    bool
	HasWorktreeSet bool
	Model          string
	HasModelSet    bool
	ThinkingEffort string
	HasEffortSet   bool
}

type mountedCard struct {
	SurfaceID  string
	SlotID     string
	Kind       pluginapi.UISlotKind
	SessionID  string
	MountSeq   uint64
	ProposalID string
	OfferID    string
	ToolName   string
	RawContext json.RawMessage
}

type mountedComposerSurface struct {
	SurfaceID string
	SlotID    string
	SessionID string
	MountSeq  uint64
}

type serviceOption func(*spawnService)

func withClock(fn func() time.Time) serviceOption {
	return func(s *spawnService) {
		if fn != nil {
			s.clock = fn
		}
	}
}

func withOfferTimeout(d time.Duration) serviceOption {
	return func(s *spawnService) {
		s.offerTimeout = d
	}
}

func withOfferPendingHook(fn func(PendingOffer)) serviceOption {
	return func(s *spawnService) {
		s.onOfferPending = fn
	}
}

type spawnService struct {
	identity       pluginapi.Identity
	legacySeed     *Settings
	clock          func() time.Time
	offerTimeout   time.Duration
	onOfferPending func(PendingOffer)

	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序：persistMu（串行化 KV 写盘）-> publishMu（串行化 revision 递增与 ui.publish）-> mu（短持保护内存状态表）。
	// 严禁持任何锁调用同步宿主 capability RPC（Subsessions/PeerSessions/Sessions/Worktree/HostAction），防双向通道死锁。
	persistMu sync.Mutex
	publishMu sync.Mutex
	mu        sync.Mutex

	host           *pluginsdk.Host
	locale         string
	offersEnabled  bool
	dismissed      *DismissedStore
	settingsActive bool

	proposals         map[string]Proposal
	links             map[string]SpawnLink // childSessionID -> SpawnLink
	startedByProposal map[string]string    // proposalID/toolCallID -> childSessionID
	startingProposals map[string]bool      // 防并发重复启动围栏
	withdrawnIDs      map[string]bool
	proposalDrafts    map[string]proposalDraft

	pendingOffers  map[string]*offerWaiter
	sessionOfferID map[string]string
	acceptedOffers map[string]acceptedOffer

	turnProposals   map[string]map[string]int // sessionID -> turnKey -> count
	activeTurnID    map[string]string
	turnCauses      map[string]turnCauseKind
	peerReadOrigin  map[string]bool
	pendingArchive  map[string]bool
	worktreeSupport map[string]*bool
	cmdChildTargets map[string]string // dynamic Cmd+K command name -> childSessionID

	mountedCards     map[string]mountedCard
	mountedComposer  map[string]mountedComposerSurface
	mountedEnv       map[string]bool
	slotBindings     map[string]map[string]string // surfaceID -> actionID -> targetSessionID
	publishedWorktre map[string]pluginapi.WorktreeStatusResponse
	revs             map[string]uint64
}

// NewServer 构造发行身份参数化的 plume.spawn-session 纯契约插件服务端与对应 v2 清单。
// 可选 seed 参数用于将旧 PluginPrefs 中的 offers 开关与 200 条 dismissed 列表一次性迁入插件 KV。
func NewServer(id pluginapi.Identity, seed ...*Settings) (*pluginsdk.Server, pluginapi.Manifest) {
	return newServerWithOptions(id, pickFirstSeed(seed))
}

// ContractSpec 返回便于应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用 RunStream 都会构造独立 Server 实例，确保热停用后重启用时 revision 与内存状态干净收敛。
func ContractSpec(id pluginapi.Identity, seed ...*Settings) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	seedCopy := pickFirstSeed(seed)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := newServerWithOptions(normID, cloneSettingsPtr(seedCopy))
		return srv.RunStream(ctx, in, out)
	}
}

func newServerWithOptions(id pluginapi.Identity, legacySeed *Settings, opts ...serviceOption) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	svc := &spawnService{
		identity:          normID,
		legacySeed:        cloneSettingsPtr(legacySeed),
		clock:             time.Now,
		offerTimeout:      DefaultOfferTimeout,
		readyCh:           make(chan struct{}),
		locale:            srv.Locale(),
		offersEnabled:     true,
		dismissed:         NewDismissedStore(nil),
		proposals:         make(map[string]Proposal),
		links:             make(map[string]SpawnLink),
		startedByProposal: make(map[string]string),
		startingProposals: make(map[string]bool),
		withdrawnIDs:      make(map[string]bool),
		proposalDrafts:    make(map[string]proposalDraft),
		pendingOffers:     make(map[string]*offerWaiter),
		sessionOfferID:    make(map[string]string),
		acceptedOffers:    make(map[string]acceptedOffer),
		turnProposals:     make(map[string]map[string]int),
		activeTurnID:      make(map[string]string),
		turnCauses:        make(map[string]turnCauseKind),
		peerReadOrigin:    make(map[string]bool),
		pendingArchive:    make(map[string]bool),
		worktreeSupport:   make(map[string]*bool),
		cmdChildTargets:   make(map[string]string),
		mountedCards:      make(map[string]mountedCard),
		mountedComposer:   make(map[string]mountedComposerSurface),
		mountedEnv:        make(map[string]bool),
		slotBindings:      make(map[string]map[string]string),
		publishedWorktre:  make(map[string]pluginapi.WorktreeStatusResponse),
		revs:              make(map[string]uint64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}

	// 以下注册项均使用静态有效标识符与预校验 Schema，在未启动的新 Server 上恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	mustRegisterTool(ToolSpawnSession, srv.Tool(ToolSpawnSession, spawnSessionSchema, svc.handleSpawnSession))
	mustRegisterTool(ToolHandOffToSession, srv.Tool(ToolHandOffToSession, handOffSchema, svc.handleHandOffToSession))
	mustRegisterTool(ToolDismissTask, srv.Tool(ToolDismissTask, dismissTaskSchema, svc.handleDismissTask))
	mustRegisterTool(ToolArchiveSession, srv.Tool(ToolArchiveSession, archiveSessionSchema, svc.handleArchiveSession))
	_ = srv.OnCommandList(svc.handleCommandList)
	_ = srv.OnCommand(CmdViewLinked, svc.handleViewLinkedCommand)
	_ = srv.OnCommand(CmdOpenSession, svc.handleOpenLinkedCommand)
	for i := 1; i <= maxDynamicCmdChildren; i++ {
		slotName := fmt.Sprintf("%s%d", CmdOpenPrefix, i)
		_ = srv.OnCommand(slotName, svc.handleOpenLinkedCommand)
	}
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, svc.handleModelContextIntercept)
	_ = srv.OnIntercept(pluginapi.InterceptPromptSubmit, pluginapi.PhaseBefore, svc.handlePromptSubmitIntercept)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionClosed), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionStopped), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleHookEvent)
	_ = srv.OnSessionEvent(svc.handleSessionEvent)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)

	return srv, manifest
}

func (s *spawnService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		loadedSettings := s.loadOrMigrateSettings(ctx, host)
		loadedState := s.loadPersistedState(ctx, host)

		s.mu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.offersEnabled = loadedSettings.OffersEnabled()
		s.dismissed.Load(loadedSettings.Dismissed)
		s.settingsActive = true
		s.applyPersistedStateLocked(loadedState)
		s.mu.Unlock()

		// 启动初期若宿主通道尚未挂载或关闭，在后续 ui.mount 自动重试，不阻塞 readyCh 就绪。
		_ = s.publishSettings(ctx, host)
	})
}

func (s *spawnService) loadOrMigrateSettings(ctx context.Context, host *pluginsdk.Host) Settings {
	if host == nil {
		if s.legacySeed != nil {
			return s.normalizeSettings(*s.legacySeed)
		}
		return Settings{Offers: BoolPtr(true)}
	}
	raw, found, err := host.Store().Get(ctx, kvKeySettings)
	if err == nil && found && len(bytes.TrimSpace(raw)) > 0 {
		var loaded Settings
		if json.Unmarshal(raw, &loaded) == nil {
			return s.normalizeSettings(loaded)
		}
	}
	if s.legacySeed != nil {
		seeded := s.normalizeSettings(*s.legacySeed)
		if err == nil && !found {
			// 仅当插件 KV 尚无持久化记录时执行一次性旧偏好迁移，绝不覆盖用户在新 KV 中的后续修改。
			_ = host.Store().Set(ctx, kvKeySettings, seeded)
		}
		return seeded
	}
	return Settings{Offers: BoolPtr(true)}
}

func (s *spawnService) normalizeSettings(in Settings) Settings {
	offers := in.OffersEnabled()
	tmp := NewDismissedStore(in.Dismissed)
	return Settings{
		Offers:    BoolPtr(offers),
		Dismissed: tmp.Snapshot(),
	}
}

func (s *spawnService) loadPersistedState(ctx context.Context, host *pluginsdk.Host) persistedState {
	if host == nil {
		return persistedState{}
	}
	raw, found, err := host.Store().Get(ctx, kvKeyState)
	if err != nil || !found || len(bytes.TrimSpace(raw)) == 0 {
		return persistedState{}
	}
	var st persistedState
	if json.Unmarshal(raw, &st) != nil {
		return persistedState{}
	}
	return st
}

func (s *spawnService) applyPersistedStateLocked(st persistedState) {
	for _, prop := range st.Proposals {
		id := strings.TrimSpace(prop.ID)
		if id == "" {
			continue
		}
		s.proposals[id] = prop
		if prop.ToolCallID != "" && prop.ToolCallID != id {
			s.proposals[prop.ToolCallID] = prop
		}
		if prop.StartedSessionID != "" {
			s.startedByProposal[id] = prop.StartedSessionID
			if prop.ToolCallID != "" {
				s.startedByProposal[prop.ToolCallID] = prop.StartedSessionID
			}
		}
	}
	for _, link := range st.Links {
		cid := strings.TrimSpace(link.ChildSessionID)
		if cid == "" {
			continue
		}
		s.links[cid] = link
		if link.ProposalID != "" {
			s.startedByProposal[link.ProposalID] = cid
		}
		if link.ToolCallID != "" {
			s.startedByProposal[link.ToolCallID] = cid
		}
	}
	for k, v := range st.StartedByProposal {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			s.startedByProposal[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, wid := range st.WithdrawnIDs {
		if w := strings.TrimSpace(wid); w != "" {
			s.withdrawnIDs[w] = true
		}
	}
}

func (s *spawnService) persistSettings(ctx context.Context, host *pluginsdk.Host) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	snap := Settings{
		Offers:    BoolPtr(s.offersEnabled),
		Dismissed: s.dismissed.Snapshot(),
	}
	s.mu.Unlock()

	return targetHost.Store().Set(ctx, kvKeySettings, snap)
}

func (s *spawnService) persistState(ctx context.Context, host *pluginsdk.Host) error {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	snap := s.snapshotPersistedState()
	return targetHost.Store().Set(ctx, kvKeyState, snap)
}

func (s *spawnService) snapshotPersistedState() persistedState {
	s.mu.Lock()
	defer s.mu.Unlock()

	seenProps := make(map[string]struct{}, len(s.proposals))
	props := make([]Proposal, 0, len(s.proposals))
	for _, prop := range s.proposals {
		id := strings.TrimSpace(prop.ID)
		if id == "" {
			continue
		}
		if _, dup := seenProps[id]; dup {
			continue
		}
		seenProps[id] = struct{}{}
		props = append(props, prop)
	}
	slices.SortFunc(props, func(a, b Proposal) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt < b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(props) > maxPersistedProposals {
		props = props[len(props)-maxPersistedProposals:]
	}

	links := make([]SpawnLink, 0, len(s.links))
	for _, link := range s.links {
		links = append(links, link)
	}
	slices.SortFunc(links, func(a, b SpawnLink) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt < b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ChildSessionID, b.ChildSessionID)
	})
	if len(links) > maxPersistedLinks {
		links = links[len(links)-maxPersistedLinks:]
	}

	started := make(map[string]string, len(s.startedByProposal))
	for k, v := range s.startedByProposal {
		started[k] = v
	}

	withdrawn := make([]string, 0, len(s.withdrawnIDs))
	for wid := range s.withdrawnIDs {
		withdrawn = append(withdrawn, wid)
	}
	slices.Sort(withdrawn)

	return persistedState{
		Proposals:         props,
		Links:             links,
		StartedByProposal: started,
		WithdrawnIDs:      withdrawn,
	}
}

func (s *spawnService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *spawnService) resolveHost(fallback *pluginsdk.Host) *pluginsdk.Host {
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

func (s *spawnService) now() time.Time {
	if s.clock != nil {
		if t := s.clock(); !t.IsZero() {
			return t
		}
	}
	return time.Now()
}

func (s *spawnService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return pluginapi.NormalizeLocale(loc)
}

func (s *spawnService) isOffersEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offersEnabled
}

func (s *spawnService) setOffersEnabled(ctx context.Context, host *pluginsdk.Host, enabled bool) error {
	s.mu.Lock()
	s.offersEnabled = enabled
	s.mu.Unlock()
	if err := s.persistSettings(ctx, host); err != nil {
		return err
	}
	return s.publishSettings(ctx, host)
}

func scopedRun(host *pluginsdk.Host, sessionID string) pluginsdk.ToolRun {
	return pluginsdk.ToolRun{
		Call: pluginapi.ToolCall{SessionID: strings.TrimSpace(sessionID)},
		Host: host,
	}
}

func mapSortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v && strings.TrimSpace(k) != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func mustRegisterTool(name string, err error) {
	if err != nil {
		panic("spawnsession: register tool " + name + ": " + err.Error())
	}
}

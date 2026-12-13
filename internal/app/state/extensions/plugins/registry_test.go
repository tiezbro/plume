// registry_test.go 验证内置插件注册校验、热启停生命周期、外部目录合并、事件广播、确定性排序与并发安全。
package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

type stubTool struct {
	name string
}

func (t stubTool) Definition() llm.ToolDefinition { return llm.ToolDefinition{Name: t.name} }
func (t stubTool) ReadOnly() bool                 { return true }
func (t stubTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: t.name}
}

type stubHostContext struct {
	pluginID string
	reg      *Registry
}

func (h stubHostContext) Context() context.Context                   { return context.Background() }
func (h stubHostContext) PluginID() string                           { return h.pluginID }
func (h stubHostContext) Prefs() PluginPrefStore                     { return nil }
func (h stubHostContext) DataDir() string                            { return "" }
func (h stubHostContext) IsPluginEnabled(id string) bool             { return h.reg.IsEnabled(id) }
func (h stubHostContext) OpenSession(_ string, _ OpenSessionOptions) {}
func (h stubHostContext) EmitEvent(ev SessionEvent)                  { h.reg.PublishEvent(ev) }
func (h stubHostContext) NotifyToast(_ string, _ bool)               {}
func (h stubHostContext) RequestRepaint()                            {}
func (h stubHostContext) RegisterAgentTool(_ agent.Tool)             {}
func (h stubHostContext) RegisterAgentHook(_ agent.Hook)             {}

type fullStubPlugin struct {
	manifest        BuiltinManifest
	priority        int
	activateErr     atomic.Pointer[error]
	activateCalls   atomic.Int32
	deactivateCalls atomic.Int32
	onActivate      func(ctx HostContext)

	mu            sync.Mutex
	events        []SessionEvent
	stageActive   bool
	activeSessID  string
	visibleSess   []string
	panelKind     string
	railPageID    string
	blockedSessID string
	tools         []agent.Tool
}

func (p *fullStubPlugin) Manifest() BuiltinManifest { return p.manifest }
func (p *fullStubPlugin) Priority() int             { return p.priority }

func (p *fullStubPlugin) Activate(ctx HostContext) error {
	p.activateCalls.Add(1)
	if p.onActivate != nil {
		p.onActivate(ctx)
	}
	if ep := p.activateErr.Load(); ep != nil && *ep != nil {
		return *ep
	}
	return nil
}

func (p *fullStubPlugin) Deactivate(_ context.Context) error {
	p.deactivateCalls.Add(1)
	return nil
}

func (p *fullStubPlugin) AgentTools() []agent.Tool { return p.tools }
func (p *fullStubPlugin) AgentHooks() []agent.Hook { return nil }
func (p *fullStubPlugin) AllowToolForSession(sessionID, _ string) bool {
	return p.blockedSessID == "" || sessionID != p.blockedSessID
}

func (p *fullStubPlugin) IsStageActive() bool         { return p.stageActive }
func (p *fullStubPlugin) ActiveSessionID() string     { return p.activeSessID }
func (p *fullStubPlugin) VisibleSessionIDs() []string { return slices.Clone(p.visibleSess) }
func (p *fullStubPlugin) BuildStageBody(_, _ float32, _ func(PaneRenderReq)) bool {
	return p.stageActive
}

func (p *fullStubPlugin) SessionBadges(_ SidebarSessionReq, _ locales.Messages) []SidebarBadge {
	return []SidebarBadge{{Key: p.manifest.ID, Label: p.manifest.ID}}
}

func (p *fullStubPlugin) SessionMenuItems(_ SidebarSessionReq, _ locales.Messages) []SidebarMenuItem {
	return []SidebarMenuItem{{Key: p.manifest.ID, Placement: SidebarMenuOpenIn, Title: p.manifest.ID}}
}

func (p *fullStubPlugin) InterceptSessionClick(_ string, _ ui.Modifiers) bool {
	return false
}

func (p *fullStubPlugin) MatchToolCard(req ToolCardReq) bool { return req.ToolName == p.manifest.ID }
func (p *fullStubPlugin) BuildToolCard(_ locales.Messages, _ ToolCardReq) {
}
func (p *fullStubPlugin) MatchDeliveryRow(req DeliveryRowReq) bool {
	return req.DeliveryKind == p.manifest.ID
}
func (p *fullStubPlugin) BuildDeliveryRow(_ locales.Messages, _ DeliveryRowReq) {
}

func (p *fullStubPlugin) PanelSpecs(_ locales.Messages) []PluginPanelSpec {
	if p.panelKind == "" {
		return nil
	}
	return []PluginPanelSpec{{Kind: p.panelKind, Title: p.manifest.ID, Order: p.priority}}
}
func (p *fullStubPlugin) BuildPanelBody(_ locales.Messages, _ PanelBodyReq) {
}
func (p *fullStubPlugin) CleanupPanelTab(_ int, _ string)          {}
func (p *fullStubPlugin) PanelConsumesEscape(_ int, _ string) bool { return false }

func (p *fullStubPlugin) CmdKEntries(_ string, _ locales.Messages) []PluginCmdKEntry {
	return []PluginCmdKEntry{{ID: p.manifest.ID, Title: p.manifest.ID}}
}
func (p *fullStubPlugin) SlashCommands(_ locales.Messages) []commands.Entry {
	return []commands.Entry{{Name: p.manifest.ID}}
}
func (p *fullStubPlugin) HandleGlobalShortcut(_ string) bool { return false }

func (p *fullStubPlugin) MentionItems(_ MentionQuery, _ locales.Messages) []MentionItem {
	return []MentionItem{{ID: p.manifest.ID, InsertText: "@" + p.manifest.ID, Priority: p.priority}}
}
func (p *fullStubPlugin) SelectionActions(_ SelectionActionReq, _ locales.Messages) []SelectionActionItem {
	return []SelectionActionItem{{Key: p.manifest.ID, Label: p.manifest.ID}}
}
func (p *fullStubPlugin) QueueActions(_ QueueActionReq, _ locales.Messages) []QueueActionItem {
	return []QueueActionItem{{Key: p.manifest.ID, Label: p.manifest.ID}}
}
func (p *fullStubPlugin) BuildComposerAbove(_ locales.Messages, _ ComposerAboveReq) {
}
func (p *fullStubPlugin) EnvironmentSections(_ EnvironmentSectionReq, _ locales.Messages) []environment.SectionSnapshot {
	return []environment.SectionSnapshot{{ID: environment.SectionID(p.manifest.ID), Place: environment.PlaceBackground}}
}
func (p *fullStubPlugin) RailPages(_ locales.Messages) []RailPageSpec {
	if p.railPageID == "" {
		return nil
	}
	return []RailPageSpec{{ID: p.railPageID, Title: p.manifest.ID, Order: p.priority}}
}
func (p *fullStubPlugin) BuildRailPage(_ locales.Messages, _ string, _, _ float32) {
}
func (p *fullStubPlugin) NotificationItems(_ locales.Messages) []NotificationItem {
	return []NotificationItem{{ID: p.manifest.ID, Title: p.manifest.ID, Priority: p.priority}}
}
func (p *fullStubPlugin) BuildSettingsBody(_ locales.Messages) {}

func (p *fullStubPlugin) OnSessionEvent(ev SessionEvent) {
	p.mu.Lock()
	p.events = append(p.events, ev)
	p.mu.Unlock()
}

func (p *fullStubPlugin) receivedEvents() []SessionEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events)
}

func TestRegistryRegistrationValidation(t *testing.T) {
	reg := NewRegistry()

	if err := reg.Register(nil); !errors.Is(err, ErrNilPlugin) {
		t.Fatalf("nil plugin should fail with ErrNilPlugin, got %v", err)
	}
	for _, badID := range []string{"", "plume", "plume.", "external.foo", "plume.BadCase", "plume.a..b", "plume.foo bar"} {
		err := reg.Register(&fullStubPlugin{manifest: BuiltinManifest{ID: badID}})
		if !errors.Is(err, ErrInvalidPluginID) {
			t.Fatalf("id %q should fail with ErrInvalidPluginID, got %v", badID, err)
		}
	}

	okPlugin := &fullStubPlugin{manifest: BuiltinManifest{ID: "plume.split-view", DefaultEnabled: true, CanDisable: true}}
	if err := reg.Register(okPlugin); err != nil {
		t.Fatalf("valid plugin register failed: %v", err)
	}
	if err := reg.Register(okPlugin); !errors.Is(err, ErrDuplicatePlugin) {
		t.Fatalf("duplicate register should fail with ErrDuplicatePlugin, got %v", err)
	}
}

func TestRegistryLifecycleHotToggleAndCanDisable(t *testing.T) {
	reg := NewRegistry()
	factory := func(id string) HostContext { return stubHostContext{pluginID: id, reg: reg} }

	var reentrantEnabled bool
	pLocked := &fullStubPlugin{
		manifest: BuiltinManifest{ID: "plume.core-locked", DefaultEnabled: true, CanDisable: false},
	}
	pToggle := &fullStubPlugin{
		manifest: BuiltinManifest{ID: "plume.side-chat", DefaultEnabled: true, CanDisable: true},
		onActivate: func(ctx HostContext) {
			// 验证 Activate 内重入 IsPluginEnabled 不会触发死锁。
			reentrantEnabled = ctx.IsPluginEnabled("plume.core-locked")
		},
	}
	pOff := &fullStubPlugin{
		manifest: BuiltinManifest{ID: "plume.scheduled", DefaultEnabled: false, CanDisable: true},
	}

	for _, p := range []*fullStubPlugin{pLocked, pToggle, pOff} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}

	var changes []string
	var changeMu sync.Mutex
	reg.SetStateChangeHook(func(id string, enabled bool) {
		changeMu.Lock()
		state := "off"
		if enabled {
			state = "on"
		}
		changes = append(changes, id+":"+state)
		changeMu.Unlock()
	})

	if err := reg.ActivateAll(factory); err != nil {
		t.Fatalf("ActivateAll failed: %v", err)
	}
	if !reentrantEnabled {
		t.Fatal("expected reentrant IsPluginEnabled to return true during Activate")
	}
	if pLocked.activateCalls.Load() != 1 || pToggle.activateCalls.Load() != 1 || pOff.activateCalls.Load() != 0 {
		t.Fatalf("unexpected activate calls: locked=%d toggle=%d off=%d",
			pLocked.activateCalls.Load(), pToggle.activateCalls.Load(), pOff.activateCalls.Load())
	}

	// CanDisable=false 不可停用。
	if err := reg.SetEnabled("plume.core-locked", false, factory); !errors.Is(err, ErrCannotDisable) {
		t.Fatalf("expected ErrCannotDisable, got %v", err)
	}
	if !reg.IsEnabled("plume.core-locked") {
		t.Fatal("core-locked must remain enabled")
	}

	// 热停用 plume.side-chat。
	if err := reg.SetEnabled("plume.side-chat", false, factory); err != nil {
		t.Fatalf("disable side-chat failed: %v", err)
	}
	if reg.IsEnabled("plume.side-chat") || pToggle.deactivateCalls.Load() != 1 {
		t.Fatal("expected side-chat disabled and deactivated once")
	}

	// 热启用失败时置为 unavailable 并记录原因，恢复后重新启用成功。
	boom := errors.New("init failed")
	pOff.activateErr.Store(&boom)
	if err := reg.SetEnabled("plume.scheduled", true, factory); !errors.Is(err, boom) {
		t.Fatalf("expected init error, got %v", err)
	}
	if reg.IsEnabled("plume.scheduled") {
		t.Fatal("failed activation must leave plugin disabled")
	}
	cat := reg.Catalog(locales.Messages{})
	var foundScheduled PluginOverview
	for _, ov := range cat {
		if ov.ID == "plume.scheduled" {
			foundScheduled = ov
		}
	}
	if foundScheduled.Status != StatusUnavailable || foundScheduled.Reason != "init failed" {
		t.Fatalf("expected unavailable status with reason, got %+v", foundScheduled)
	}

	var nilErr error
	pOff.activateErr.Store(&nilErr)
	if err := reg.SetEnabled("plume.scheduled", true, factory); err != nil {
		t.Fatalf("re-enable scheduled failed: %v", err)
	}
	if !reg.IsEnabled("plume.scheduled") {
		t.Fatal("expected scheduled enabled after recovery")
	}

	if err := reg.ShutdownAll(context.Background()); err != nil {
		t.Fatalf("ShutdownAll failed: %v", err)
	}
	if pLocked.deactivateCalls.Load() != 1 || pOff.deactivateCalls.Load() != 1 {
		t.Fatalf("expected active plugins deactivated on ShutdownAll")
	}
}

func TestRegistryDeterministicOrderCatalogAndEvents(t *testing.T) {
	reg := NewRegistry()

	pZ := &fullStubPlugin{
		manifest: BuiltinManifest{
			ID: "plume.zeta", Version: "1.0.0", Category: CategoryWorkflow,
			Name: func(locales.Messages) string { return "Zeta" }, DefaultEnabled: true, CanDisable: true,
		},
		priority:     10,
		panelKind:    "zeta-panel",
		railPageID:   "zeta-page",
		stageActive:  true,
		activeSessID: "sess-z",
		visibleSess:  []string{"sess-z"},
		tools:        []agent.Tool{stubTool{name: "zeta_tool"}},
	}
	pB := &fullStubPlugin{
		manifest: BuiltinManifest{
			ID: "plume.beta", Version: "1.0.0", Category: CategoryCollaboration,
			Name: func(locales.Messages) string { return "Beta" }, DefaultEnabled: true, CanDisable: true,
		},
		priority:      5,
		panelKind:     "beta-panel",
		railPageID:    "beta-page",
		blockedSessID: "child-1",
		tools:         []agent.Tool{stubTool{name: "beta_tool"}},
	}
	pA := &fullStubPlugin{
		manifest: BuiltinManifest{
			ID: "plume.alpha", Version: "1.0.0", Category: CategoryWorkspace,
			Name: func(locales.Messages) string { return "Alpha" }, DefaultEnabled: true, CanDisable: true,
		},
		priority:     5,
		panelKind:    "alpha-panel",
		railPageID:   "alpha-page",
		stageActive:  true,
		activeSessID: "sess-a",
		visibleSess:  []string{"sess-a", "sess-b"},
	}

	// 故意乱序注册。
	for _, p := range []*fullStubPlugin{pZ, pB, pA} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}

	// 验证确定性排序：(5, plume.alpha) < (5, plume.beta) < (10, plume.zeta)。
	enabled := reg.EnabledPlugins()
	gotIDs := make([]string, len(enabled))
	for i, p := range enabled {
		gotIDs[i] = p.Manifest().ID
	}
	wantIDs := []string{"plume.alpha", "plume.beta", "plume.zeta"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("EnabledPlugins order = %v, want %v", gotIDs, wantIDs)
	}

	// 验证外部目录合并、按 ID 排序与去重（不覆盖内置 ID）。
	reg.SetExternalProvider(func() []PluginOverview {
		return []PluginOverview{
			{ID: "ext.z", Name: "Ext Z", Status: StatusUnavailable, Reason: "isolation_unavailable", ToolCount: 2},
			{ID: "plume.alpha", Name: "Spoof", Status: StatusEnabled},
			{ID: "ext.a", Name: "Ext A", Status: StatusEnabled, ToolCount: 1},
		}
	})
	cat := reg.Catalog(locales.Messages{})
	var catIDs []string
	for _, c := range cat {
		catIDs = append(catIDs, c.ID)
	}
	wantCat := []string{"plume.alpha", "plume.beta", "plume.zeta", "ext.a", "ext.z"}
	if !slices.Equal(catIDs, wantCat) {
		t.Fatalf("Catalog IDs = %v, want %v", catIDs, wantCat)
	}
	if cat[3].Source != SourceExternal || cat[4].Source != SourceExternal {
		t.Fatalf("expected external source on merged entries: %+v", cat[3:])
	}

	// 验证各 Contributor 确定性派发。
	if got := reg.ActiveStageSessionID(); got != "sess-a" {
		t.Fatalf("ActiveStageSessionID = %q, want sess-a", got)
	}
	if vis := reg.VisibleStageSessionIDs(); !slices.Equal(vis, []string{"sess-a", "sess-b"}) {
		t.Fatalf("VisibleStageSessionIDs = %v", vis)
	}
	if badges := reg.SidebarBadges(SidebarSessionReq{SessionID: "s1"}, locales.Messages{}); len(badges) != 3 || badges[0].Key != "plume.alpha" {
		t.Fatalf("unexpected badges: %+v", badges)
	}
	if menus := reg.SidebarMenuItems(SidebarSessionReq{SessionID: "s1"}, locales.Messages{}); len(menus) != 3 || menus[0].Key != "plume.alpha" {
		t.Fatalf("unexpected menus: %+v", menus)
	}
	if reg.FindToolCardContributor(ToolCardReq{ToolName: "plume.beta"}) == nil {
		t.Fatal("expected FindToolCardContributor match")
	}
	if reg.FindDeliveryRowContributor(DeliveryRowReq{DeliveryKind: "plume.zeta"}) == nil {
		t.Fatal("expected FindDeliveryRowContributor match")
	}
	if pc := reg.PanelTabContributorFor("beta-panel", locales.Messages{}); pc == nil {
		t.Fatal("expected PanelTabContributorFor match")
	}
	if len(reg.CmdKEntries("s1", locales.Messages{})) != 3 || len(reg.SlashCommands(locales.Messages{})) != 3 {
		t.Fatal("expected 3 CmdK and SlashCommand entries")
	}
	if len(reg.MentionItems(MentionQuery{Query: "a"}, locales.Messages{})) != 3 {
		t.Fatal("expected 3 MentionItems")
	}
	if len(reg.SelectionActions(SelectionActionReq{SelectedText: "hi"}, locales.Messages{})) != 3 {
		t.Fatal("expected 3 SelectionActions")
	}
	if len(reg.QueueActions(QueueActionReq{ItemID: "q1"}, locales.Messages{})) != 3 {
		t.Fatal("expected 3 QueueActions")
	}
	if len(reg.EnvironmentSections(EnvironmentSectionReq{SessionID: "s1"}, locales.Messages{})) != 3 {
		t.Fatal("expected 3 EnvironmentSections")
	}
	if reg.RailPageContributorFor("alpha-page", locales.Messages{}) == nil {
		t.Fatal("expected RailPageContributorFor match")
	}
	if len(reg.NotificationItems(locales.Messages{})) != 3 {
		t.Fatal("expected 3 NotificationItems")
	}
	if reg.SettingsContributorFor("plume.alpha") == nil {
		t.Fatal("expected SettingsContributorFor match")
	}

	filter := reg.SessionToolFilter()
	if filter("child-1", stubTool{name: "beta_tool"}) {
		t.Fatal("expected SessionToolFilter to reject child-1")
	}
	if !filter("top-1", stubTool{name: "beta_tool"}) {
		t.Fatal("expected SessionToolFilter to allow top-1")
	}

	// 验证事件广播仅送达已启用订阅者，并同步送达通用订阅者与外部转发钩子。
	var subEvents []SessionEvent
	unsub := reg.Subscribe(func(ev SessionEvent) {
		subEvents = append(subEvents, ev)
	})
	var extEvents []SessionEvent
	reg.SetExternalEventHook(func(ev SessionEvent) {
		extEvents = append(extEvents, ev)
	})
	if err := reg.SetEnabled("plume.beta", false, nil); err != nil {
		t.Fatal(err)
	}
	reg.PublishEvent(SessionEvent{Kind: EventSessionOpened, SessionID: "s1"})
	if len(pA.receivedEvents()) != 1 || len(pZ.receivedEvents()) != 1 || len(pB.receivedEvents()) != 0 {
		t.Fatalf("unexpected event counts: a=%d b=%d z=%d", len(pA.receivedEvents()), len(pB.receivedEvents()), len(pZ.receivedEvents()))
	}
	if pA.receivedEvents()[0].Timestamp.IsZero() {
		t.Fatal("expected PublishEvent to populate Timestamp")
	}
	if len(subEvents) != 1 || subEvents[0].SessionID != "s1" || len(extEvents) != 1 || extEvents[0].Kind != EventSessionOpened {
		t.Fatalf("unexpected listener/external hook events: sub=%+v ext=%+v", subEvents, extEvents)
	}
	unsub()
	reg.SetExternalEventHook(nil)
	reg.PublishEvent(SessionEvent{Kind: EventSessionClosed, SessionID: "s1"})
	if len(subEvents) != 1 || len(extEvents) != 1 {
		t.Fatalf("unsubscribed listener or cleared external hook should not fire: sub=%d ext=%d", len(subEvents), len(extEvents))
	}
}

func TestRegistryConcurrentRaceSafety(t *testing.T) {
	reg := NewRegistry()
	factory := func(id string) HostContext { return stubHostContext{pluginID: id, reg: reg} }

	for _, id := range []string{"plume.one", "plume.two", "plume.three"} {
		if err := reg.Register(&fullStubPlugin{
			manifest: BuiltinManifest{ID: id, DefaultEnabled: true, CanDisable: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.ActivateAll(factory); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				_ = reg.SetEnabled("plume.two", (i+idx)%2 == 0, factory)
				_ = reg.IsEnabled("plume.two")
				_ = reg.EnabledPlugins()
				_ = reg.Catalog(locales.Messages{})
				reg.PublishEvent(SessionEvent{Kind: EventPaneFocusChanged, SessionID: "s1"})
				_ = reg.SidebarBadges(SidebarSessionReq{SessionID: "s1"}, locales.Messages{})
			}
		}(g)
	}
	wg.Wait()
}

func TestRegistryExternalToggleDelegation(t *testing.T) {
	reg := NewRegistry()

	var changes []string
	reg.SetStateChangeHook(func(id string, enabled bool) {
		state := "off"
		if enabled {
			state = "on"
		}
		changes = append(changes, id+":"+state)
	})

	// 1. 未注册外部委托时，非内置 ID 必须返回 ErrPluginNotFound 且不触发状态钩子。
	if err := reg.SetEnabled("vendor.ext-alpha", true, nil); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound without external toggle, got %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("onStateChange must not fire when external toggle is unset, got %v", changes)
	}

	// 验证 Catalog 保留外部条目的 Origin/Runtime/LocalTrustPending/Capabilities 等元数据。
	reg.SetExternalProvider(func() []PluginOverview {
		return []PluginOverview{
			{
				ID:                "vendor.ext-alpha",
				Name:              "Ext Alpha",
				Origin:            "local",
				Runtime:           "node",
				LocalTrustPending: true,
				Status:            StatusDisabled,
				CanDisable:        true,
				Capabilities:      []string{"workspace.read", "net.fetch"},
			},
		}
	})
	cat := reg.Catalog(locales.Messages{})
	if len(cat) != 1 || cat[0].Origin != "local" || cat[0].Runtime != "node" || !cat[0].LocalTrustPending || len(cat[0].Capabilities) != 2 {
		t.Fatalf("expected external overview metadata preserved, got %+v", cat)
	}

	// 2. 注册外部委托：验证成功时在锁外执行（可重入只读接口）并触发 onStateChange。
	var toggleErr error
	var delegated []string
	reg.SetExternalToggle(func(id string, enabled bool) error {
		// 锁外调用验证：在回调内重入读取 Catalog 与 IsEnabled 不应死锁。
		_ = reg.IsEnabled(id)
		_ = reg.Catalog(locales.Messages{})
		state := "off"
		if enabled {
			state = "on"
		}
		delegated = append(delegated, id+":"+state)
		return toggleErr
	})

	if err := reg.SetEnabled("vendor.ext-alpha", true, nil); err != nil {
		t.Fatalf("external enable failed: %v", err)
	}
	if err := reg.SetEnabled("vendor.ext-alpha", false, nil); err != nil {
		t.Fatalf("external disable failed: %v", err)
	}
	want := []string{"vendor.ext-alpha:on", "vendor.ext-alpha:off"}
	if !slices.Equal(delegated, want) || !slices.Equal(changes, want) {
		t.Fatalf("unexpected external toggle trace: delegated=%v changes=%v", delegated, changes)
	}

	// 3. 外部委托失败时透传错误且不得触发 onStateChange。
	boom := errors.New("sandbox denied")
	toggleErr = boom
	if err := reg.SetEnabled("vendor.ext-alpha", true, nil); !errors.Is(err, boom) {
		t.Fatalf("expected external toggle error %v, got %v", boom, err)
	}
	if len(changes) != 2 {
		t.Fatalf("onStateChange must not fire on failed external toggle, got %v", changes)
	}

	// 4. 清空委托后恢复返回 ErrPluginNotFound。
	reg.SetExternalToggle(nil)
	if err := reg.SetEnabled("vendor.ext-alpha", false, nil); !errors.Is(err, ErrPluginNotFound) {
		t.Fatalf("expected ErrPluginNotFound after clearing external toggle, got %v", err)
	}
}

type slotStubContributor struct {
	id         string
	handled    bool
	openErr    error
	note       SessionDeleteNote
	hasNote    bool
	openTrace  *[]string
	chipTrace  *[]string
	noteCalls  atomic.Int32
	openerHits atomic.Int32
}

func (s *slotStubContributor) OpenLink(rawURL, _ string, _ bool) (bool, error) {
	s.openerHits.Add(1)
	if s.openTrace != nil {
		*s.openTrace = append(*s.openTrace, s.id+":"+rawURL)
	}
	return s.handled, s.openErr
}

func (s *slotStubContributor) SessionDeleteNote(_ string) (SessionDeleteNote, bool) {
	s.noteCalls.Add(1)
	return s.note, s.hasNote
}

func (s *slotStubContributor) BuildComposerChips(sessionID string) {
	if s.chipTrace != nil {
		*s.chipTrace = append(*s.chipTrace, s.id+":"+sessionID)
	}
}

type slotStubBuiltinPlugin struct {
	manifest BuiltinManifest
	priority int
	slotStubContributor
}

func (p *slotStubBuiltinPlugin) Manifest() BuiltinManifest        { return p.manifest }
func (p *slotStubBuiltinPlugin) Priority() int                    { return p.priority }
func (p *slotStubBuiltinPlugin) Activate(HostContext) error       { return nil }
func (p *slotStubBuiltinPlugin) Deactivate(context.Context) error { return nil }

func TestRegistryStandardSlotsPriorityAndExternalContributors(t *testing.T) {
	// nil 接收者安全检查。
	var nilReg *Registry
	if nilReg.LinkOpeners() != nil || nilReg.DeleteNoteContributors() != nil || nilReg.ComposerChipContributors() != nil {
		t.Fatal("nil Registry must return nil slices")
	}
	nilReg.RegisterExternalContributor(ExternalContributor{ID: "noop", Contributor: &slotStubContributor{id: "noop"}})()
	nilReg.SetExternalContributors(ExternalContributor{ID: "noop", Contributor: &slotStubContributor{id: "noop"}})

	reg := NewRegistry()
	var openTrace []string
	var chipTrace []string

	bLow := &slotStubBuiltinPlugin{
		manifest: BuiltinManifest{ID: "plume.slot-low", DefaultEnabled: true, CanDisable: true},
		priority: 40,
		slotStubContributor: slotStubContributor{
			id: "plume.slot-low", handled: true, hasNote: true,
			note:      SessionDeleteNote{PluginID: "plume.slot-low"},
			openTrace: &openTrace, chipTrace: &chipTrace,
		},
	}
	bMid := &slotStubBuiltinPlugin{
		manifest: BuiltinManifest{ID: "plume.slot-mid", DefaultEnabled: true, CanDisable: true},
		priority: 20,
		slotStubContributor: slotStubContributor{
			id: "plume.slot-mid", handled: true, hasNote: true,
			note:      SessionDeleteNote{PluginID: "plume.slot-mid"},
			openTrace: &openTrace, chipTrace: &chipTrace,
		},
	}
	for _, p := range []*slotStubBuiltinPlugin{bLow, bMid} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}

	collectOpenerIDs := func() []string {
		openTrace = nil
		for _, op := range reg.LinkOpeners() {
			_, _ = op.OpenLink("u", "s", false)
		}
		return slices.Clone(openTrace)
	}
	collectNoteIDs := func() []string {
		var ids []string
		for _, dn := range reg.DeleteNoteContributors() {
			if n, ok := dn.SessionDeleteNote("s"); ok {
				ids = append(ids, n.PluginID)
			}
		}
		return ids
	}
	collectChipIDs := func() []string {
		chipTrace = nil
		for _, ch := range reg.ComposerChipContributors() {
			ch.BuildComposerChips("s")
		}
		return slices.Clone(chipTrace)
	}

	// 1. 纯内置路径直接复用 collectContributors：按 (Priority, ID) 升序。
	if got := collectOpenerIDs(); !slices.Equal(got, []string{"plume.slot-mid:u", "plume.slot-low:u"}) {
		t.Fatalf("builtin LinkOpeners order mismatch: %v", got)
	}
	if got := collectNoteIDs(); !slices.Equal(got, []string{"plume.slot-mid", "plume.slot-low"}) {
		t.Fatalf("builtin DeleteNoteContributors order mismatch: %v", got)
	}
	if got := collectChipIDs(); !slices.Equal(got, []string{"plume.slot-mid:s", "plume.slot-low:s"}) {
		t.Fatalf("builtin ComposerChipContributors order mismatch: %v", got)
	}

	// 2. 注入高/同/低优先级外部贡献者，校验优先级合并、同优先级顺序、动态启停与幂等注销。
	var highEnabled atomic.Bool
	highEnabled.Store(true)
	extHigh := &slotStubContributor{
		id: "ext.high", handled: true, hasNote: true,
		note: SessionDeleteNote{PluginID: "ext.high"}, openTrace: &openTrace, chipTrace: &chipTrace,
	}
	extSame1 := &slotStubContributor{
		id: "ext.same-1", handled: true, hasNote: true,
		note: SessionDeleteNote{PluginID: "ext.same-1"}, openTrace: &openTrace, chipTrace: &chipTrace,
	}
	extSame2 := &slotStubContributor{
		id: "ext.same-2", handled: true, hasNote: true,
		note: SessionDeleteNote{PluginID: "ext.same-2"}, openTrace: &openTrace, chipTrace: &chipTrace,
	}
	extTail := &slotStubContributor{
		id: "ext.tail", handled: true, hasNote: true,
		note: SessionDeleteNote{PluginID: "ext.tail"}, openTrace: &openTrace, chipTrace: &chipTrace,
	}

	_ = reg.RegisterExternalContributor(ExternalContributor{
		ID: "ext.high", Priority: 10, Contributor: extHigh, Enabled: highEnabled.Load,
	})
	_ = reg.RegisterExternalContributor(ExternalContributor{ID: "ext.same-1", Priority: 20, Contributor: extSame1})
	unregSame2 := reg.RegisterExternalContributor(ExternalContributor{ID: "ext.same-2", Priority: 20, Contributor: extSame2})
	_ = reg.RegisterExternalContributor(ExternalContributor{ID: "ext.tail", Priority: 60, Contributor: extTail})

	wantOpeners := []string{"ext.high:u", "ext.same-2:u", "ext.same-1:u", "plume.slot-mid:u", "plume.slot-low:u", "ext.tail:u"}
	if got := collectOpenerIDs(); !slices.Equal(got, wantOpeners) {
		t.Fatalf("merged LinkOpeners order = %v, want %v", got, wantOpeners)
	}
	wantNotes := []string{"ext.high", "plume.slot-mid", "ext.same-1", "ext.same-2", "plume.slot-low", "ext.tail"}
	if got := collectNoteIDs(); !slices.Equal(got, wantNotes) {
		t.Fatalf("merged DeleteNoteContributors order = %v, want %v", got, wantNotes)
	}
	wantChips := []string{"ext.high:s", "plume.slot-mid:s", "ext.same-1:s", "ext.same-2:s", "plume.slot-low:s", "ext.tail:s"}
	if got := collectChipIDs(); !slices.Equal(got, wantChips) {
		t.Fatalf("merged ComposerChipContributors order = %v, want %v", got, wantChips)
	}

	// 动态停用外部贡献者 + 幂等注销 + 热停用内置贡献者。
	highEnabled.Store(false)
	unregSame2()
	unregSame2()
	if err := reg.SetEnabled("plume.slot-mid", false, nil); err != nil {
		t.Fatal(err)
	}
	wantAfterDisable := []string{"ext.same-1:u", "plume.slot-low:u", "ext.tail:u"}
	if got := collectOpenerIDs(); !slices.Equal(got, wantAfterDisable) {
		t.Fatalf("after disable LinkOpeners = %v, want %v", got, wantAfterDisable)
	}

	// SetExternalContributors 原子替换并忽略 nil，传空彻底清除。
	reg.SetExternalContributors(
		ExternalContributor{ID: "ext.nil", Priority: 1, Contributor: nil},
		ExternalContributor{ID: "ext.only", Priority: 5, Contributor: extTail},
	)
	if got := collectNoteIDs(); !slices.Equal(got, []string{"ext.tail", "plume.slot-low"}) {
		t.Fatalf("after SetExternalContributors notes = %v", got)
	}
	reg.SetExternalContributors()
	if got := collectNoteIDs(); !slices.Equal(got, []string{"plume.slot-low"}) {
		t.Fatalf("after clearing externals notes = %v", got)
	}
}

func TestRegistryStandardSlotsConcurrentRaceSafety(t *testing.T) {
	reg := NewRegistry()
	b := &slotStubBuiltinPlugin{
		manifest:            BuiltinManifest{ID: "plume.slot-race", DefaultEnabled: true, CanDisable: true},
		priority:            25,
		slotStubContributor: slotStubContributor{id: "plume.slot-race", handled: true, hasNote: true, note: SessionDeleteNote{PluginID: "plume.slot-race"}},
	}
	if err := reg.Register(b); err != nil {
		t.Fatal(err)
	}
	ext := &slotStubContributor{id: "ext.race", handled: true, hasNote: true, note: SessionDeleteNote{PluginID: "ext.race"}}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				unreg := reg.RegisterExternalContributor(ExternalContributor{ID: "ext.race", Priority: 10, Contributor: ext})
				_ = reg.LinkOpeners()
				_ = reg.DeleteNoteContributors()
				_ = reg.ComposerChipContributors()
				if i%5 == 0 {
					reg.SetExternalContributors(ExternalContributor{ID: "ext.race", Priority: 10, Contributor: ext})
				}
				unreg()
				_ = reg.SetEnabled("plume.slot-race", (i+idx)%2 == 0, nil)
			}
		}(g)
	}
	wg.Wait()
}

func TestRegistryExternalEngineEnricherInCatalog(t *testing.T) {
	reg := NewRegistry()
	reg.SetExternalProvider(func() []PluginOverview {
		return []PluginOverview{
			{ID: "vendor.codex", Name: "Codex", Status: StatusEnabled},
			{ID: "vendor.plain", Name: "Plain Tool", Status: StatusEnabled},
		}
	})
	called := false
	reg.SetExternalEngineEnricher(func(pluginID string) []PluginEngineOverview {
		if pluginID != "vendor.codex" {
			return nil
		}
		return []PluginEngineOverview{{
			AgentID:      "codex",
			EngineID:     "codex",
			DisplayName:  "Codex CLI",
			ModelMode:    "own_models",
			Status:       "ready",
			ModelCount:   3,
			CommandCount: 5,
			FromCache:    true,
			Refresh: func(onDone func(error)) {
				called = true
				if onDone != nil {
					onDone(nil)
				}
			},
		}}
	})

	cat := reg.Catalog(locales.Messages{})
	if len(cat) != 2 {
		t.Fatalf("expected 2 external plugins, got %d", len(cat))
	}
	if cat[0].ID != "vendor.codex" || len(cat[0].Engines) != 1 {
		t.Fatalf("expected enriched engine overview on vendor.codex, got %+v", cat[0])
	}
	eng := cat[0].Engines[0]
	if eng.AgentID != "codex" || eng.ModelCount != 3 || eng.CommandCount != 5 || !eng.FromCache || eng.Refresh == nil {
		t.Fatalf("unexpected enriched engine fields: %+v", eng)
	}
	if len(cat[1].Engines) != 0 {
		t.Fatalf("non-engine plugin should have empty Engines, got %+v", cat[1].Engines)
	}
	eng.Refresh(nil)
	if !called {
		t.Fatal("expected Refresh callback to execute")
	}
}

func TestRegistrySetEnabledReleasesOpMuBeforeCallbacks(t *testing.T) {
	reg := NewRegistry()
	pMain := &fullStubPlugin{
		manifest: BuiltinManifest{ID: "plume.main", DefaultEnabled: true, CanDisable: true},
	}
	pHelper := &fullStubPlugin{
		manifest: BuiltinManifest{ID: "plume.helper", DefaultEnabled: true, CanDisable: true},
	}
	for _, p := range []*fullStubPlugin{pMain, pHelper} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatalf("ActivateAll failed: %v", err)
	}

	var hookChecks []string
	reg.SetStateChangeHook(func(id string, enabled bool) {
		// 回调执行时不得持有 opMu 或 mu。
		if !reg.opMu.TryLock() {
			t.Errorf("onStateChange(%s, %v) must not hold opMu", id, enabled)
		} else {
			reg.opMu.Unlock()
		}
		_ = reg.IsEnabled(id)
		state := "off"
		if enabled {
			state = "on"
		}
		hookChecks = append(hookChecks, id+":"+state)
	})

	extReentered := false
	reg.SetExternalToggle(func(id string, enabled bool) error {
		// 外部委托执行期间不得持有 opMu，且允许安全重入只读与其他切换操作。
		if !reg.opMu.TryLock() {
			t.Fatalf("externalToggle(%s, %v) must not hold opMu", id, enabled)
		}
		reg.opMu.Unlock()
		_ = reg.IsEnabled(id)
		_ = reg.Catalog(locales.Messages{})
		if !extReentered {
			extReentered = true
			if err := reg.SetEnabled("plume.helper", false, nil); err != nil {
				return err
			}
		}
		return nil
	})

	if err := reg.SetEnabled("ext.demo", true, nil); err != nil {
		t.Fatalf("external SetEnabled failed: %v", err)
	}
	if reg.IsEnabled("plume.helper") {
		t.Fatal("expected reentrant builtin disable inside externalToggle to take effect")
	}
	if err := reg.SetEnabled("plume.main", false, nil); err != nil {
		t.Fatalf("builtin disable failed: %v", err)
	}
	if err := reg.SetEnabled("plume.main", true, nil); err != nil {
		t.Fatalf("builtin enable failed: %v", err)
	}

	want := []string{"plume.helper:off", "ext.demo:on", "plume.main:off", "plume.main:on"}
	if !slices.Equal(hookChecks, want) {
		t.Fatalf("onStateChange trace = %v, want %v", hookChecks, want)
	}
}

// slot_index_test.go 验证 ExternalUIAdapter 两层不可变预编译槽位快照索引、无锁单调 SlotMetaVersion、
// 精准失效与抗误击穿、StartPaneTarget 统一路由、CleanupPlugin 以及多插件全开高频读取 P95 耗时回归。
package pluginui

import (
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func buildRichTestCatalog() []ExternalSlotEntry {
	return []ExternalSlotEntry{
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "home", Title: "Alpha Home", Icon: "home", Order: 20},
		},
		{
			PluginID: "com.acme.beta", DisplayName: "Beta", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "board", Title: "Beta Board", Icon: "grid", Order: 10},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "alpha-nav", Title: "Alpha Nav", PageID: "home"},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "inspect", Title: "Inspector", Icon: "eye", Order: 15, MultiInstance: true},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "tool-a", Title: "Tool A", Tools: []string{"search_docs"}},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotAgentDelivery, ID: "deliv-a", Title: "Delivery"},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotCodeBlock, ID: "mermaid", Languages: []string{"Mermaid", "plantuml"}},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotDocumentViewer, ID: "pdf", Extensions: []string{".PDF", "csv"}},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "req-bash", Order: 10, Tools: []string{"bash"}},
		},
		{
			PluginID: "com.acme.beta", DisplayName: "Beta", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "req-kind", Order: 5, Tools: []string{"plan"}},
		},
		{
			PluginID: "com.acme.gamma", DisplayName: "Gamma", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "req-any", Order: 30},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotConversationCard, ID: "conv-1", Title: "Summary"},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				Kind: pluginapi.UISlotNativeSettings, ID: "cfg", Title: "Alpha Config",
				Icon: "settings", Order: 20, SettingsNavGroup: pluginapi.SettingsNavAgent,
			},
		},
		{
			PluginID: "com.acme.beta", DisplayName: "Beta", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				Kind: pluginapi.UISlotSettings, ID: "cfg", Title: "Beta Config",
				Icon: "wrench", Order: 10, SettingsNavGroup: pluginapi.SettingsNavAgent,
			},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRailMeter, ID: "quota", Title: "Alpha Quota", Icon: "sparkles", Order: 5},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQuoteAction, ID: "quote", Title: "Quote"},
		},
		{
			PluginID: "com.acme.alpha", DisplayName: "Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQueueAction, ID: "queue", Title: "Queue"},
		},
	}
}

func buildRichTestSurfaces() []pluginsurface.Surface {
	return []pluginsurface.Surface{
		{
			Owner: "com.acme.alpha", OwnerName: "Alpha", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "cfg",
				Title: "Alpha Live Settings", Subtitle: "Realtime subtitle",
			},
		},
		{
			Owner: "com.acme.alpha", OwnerName: "Alpha", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotEnvSection, ID: "env1",
				Title: "Runtime Env", Subtitle: "healthy", Position: uischema.EnvPositionTop, Priority: 10,
			},
		},
		{
			Owner: "com.acme.alpha", OwnerName: "Alpha", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotSessionMark, ID: "badge1",
				Badge: "Synced", Tooltip: "Workspace synced", Icon: "check",
			},
		},
		{
			Owner: "com.acme.alpha", OwnerName: "Alpha", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotRailMeter, ID: "quota",
				Title: "Alpha Quota", Priority: 0,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeProgress, Label: "Daily", Value: 80.0, Max: 100},
				},
			},
		},
	}
}

func TestPrecompiledSlotSnapshotSingleScanAndZeroRealloc(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	surfaces.SetSurfaces(buildRichTestSurfaces())

	var catalogCalls atomic.Int32
	var catalogVer atomic.Uint64
	catalogVer.Store(1)
	catalog := buildRichTestCatalog()

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:          mgr,
		Surfaces:         surfaces,
		CatalogVersionFn: func() uint64 { return catalogVer.Load() },
		CatalogFn: func() []ExternalSlotEntry {
			catalogCalls.Add(1)
			return catalog
		},
	})
	m := locales.Messages{}

	pages1 := adapter.RailPages(m)
	zhPages1 := adapter.RailPages(locales.In("zh-Hans"))
	panels1 := adapter.PanelSpecs(m)
	nav1 := adapter.SettingsNavEntries(m)
	env1 := adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m)
	badges1 := adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
	meters1 := adapter.RailMeters()
	sig1 := adapter.ComposerAboveSignature()
	snapVer1 := adapter.SlotSnapshotVersion()

	if len(pages1) != 2 || pages1[0].ID != "ext:com.acme.beta:board" || pages1[1].ID != "ext:com.acme.alpha:home" {
		t.Fatalf("unexpected sorted RailPages: %+v", pages1)
	}
	if len(panels1) != 1 || !adapter.HasPanelKind("ext:com.acme.alpha:inspect") || adapter.HasPanelKind("ext:missing:p") {
		t.Fatalf("unexpected PanelSpecs/HasPanelKind: %+v", panels1)
	}
	if !adapter.HasRailPage("ext:com.acme.alpha:home") || adapter.HasRailPage("ext:missing:home") {
		t.Fatal("unexpected HasRailPage lookup")
	}
	if len(nav1) != 2 || nav1[0].PluginID != "com.acme.beta" || nav1[1].Title != "Alpha Live Settings" || nav1[1].Subtitle != "Realtime subtitle" {
		t.Fatalf("unexpected sorted SettingsNavEntries: %+v", nav1)
	}
	if len(env1) != 1 || len(badges1) != 1 || len(meters1) != 1 || meters1[0].Order != 5 {
		t.Fatalf("unexpected surface projections: env=%d badges=%d meters=%+v", len(env1), len(badges1), meters1)
	}
	if !adapter.HasToolCard("search_docs") || !adapter.HasToolCard("com.acme.alpha/search_docs") || adapter.HasToolCard("other") {
		t.Fatal("unexpected HasToolCard result")
	}
	if !adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "search_docs"}) || !adapter.HasDeliveryRow() {
		t.Fatal("expected MatchToolCard and HasDeliveryRow true")
	}
	if !adapter.HasCodeBlock("MERMAID") || !adapter.MatchCodeBlock(stateplugins.CodeBlockReq{Language: "plantuml"}) || adapter.HasCodeBlock("rust") {
		t.Fatal("unexpected HasCodeBlock/MatchCodeBlock result")
	}
	if !adapter.HasDocumentViewer("/tmp/report.pdf") || !adapter.MatchDocumentViewer(stateplugins.DocumentViewerReq{FilePath: "data.CSV"}) || adapter.HasDocumentViewer("a.txt") {
		t.Fatal("unexpected HasDocumentViewer/MatchDocumentViewer result")
	}
	// request_card 排序优先级：order 5 的 kind("plan") 优先于 order 10 的 tool("bash")，其余走 order 30 通配。
	if e, ok := adapter.matchRequestCard(stateplugins.RequestCardReq{ToolName: "bash", Kind: "plan"}); !ok || e.PluginID != "com.acme.beta" {
		t.Fatalf("expected lower-order kind match com.acme.beta, got ok=%v entry=%+v", ok, e)
	}
	if e, ok := adapter.matchRequestCard(stateplugins.RequestCardReq{ToolName: "com.acme.alpha/bash"}); !ok || e.PluginID != "com.acme.alpha" {
		t.Fatalf("expected qualified tool match com.acme.alpha, got ok=%v entry=%+v", ok, e)
	}
	// req.Kind 不得误命中由短工具名自动派生的 PluginID/local 限定键（应回落到通配槽位 com.acme.gamma）。
	if e, ok := adapter.matchRequestCard(stateplugins.RequestCardReq{Kind: "com.acme.alpha/bash"}); !ok || e.PluginID != "com.acme.gamma" {
		t.Fatalf("req.Kind must not match synthesized qualified key, got ok=%v entry=%+v", ok, e)
	}
	if e, ok := adapter.matchRequestCard(stateplugins.RequestCardReq{ToolName: "unknown"}); !ok || e.PluginID != "com.acme.gamma" {
		t.Fatalf("expected wildcard request_card com.acme.gamma, got ok=%v entry=%+v", ok, e)
	}
	if !adapter.HasRequestCard(stateplugins.RequestCardReq{ToolName: "bash"}) || !adapter.MatchRequestCard(stateplugins.RequestCardReq{Kind: "plan"}) {
		t.Fatal("expected HasRequestCard/MatchRequestCard true")
	}
	if !adapter.HasRailPageSidebar("ext:com.acme.alpha:home") || adapter.HasRailPageSidebar("ext:com.acme.beta:board") {
		t.Fatal("unexpected HasRailPageSidebar result")
	}
	if !adapter.HasPluginSettings("com.acme.alpha") || !adapter.HasPluginSettings("com.acme.beta") || adapter.HasPluginSettings("com.acme.gamma") {
		t.Fatal("unexpected HasPluginSettings result")
	}

	// 版本未变时二次读取：CatalogFn 仅调用 1 次，且全部预编译切片复用同一底层数组（零重排、零分配）。
	pages2 := adapter.RailPages(m)
	zhPages2 := adapter.RailPages(locales.In("zh-Hans"))
	panels2 := adapter.PanelSpecs(m)
	nav2 := adapter.SettingsNavEntries(m)
	env2 := adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m)
	badges2 := adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
	meters2 := adapter.RailMeters()
	sig2 := adapter.ComposerAboveSignature()
	snapVer2 := adapter.SlotSnapshotVersion()

	if catalogCalls.Load() != 1 {
		t.Fatalf("expected CatalogFn called exactly once across steady reads, got %d", catalogCalls.Load())
	}
	if &pages1[0] != &pages2[0] || &pages1[0] != &zhPages1[0] || &zhPages1[0] != &zhPages2[0] {
		t.Fatal("RailPages must reuse identical precompiled backing array")
	}
	if &panels1[0] != &panels2[0] || &nav1[0] != &nav2[0] || &env1[0] != &env2[0] || &badges1[0] != &badges2[0] || &meters1[0] != &meters2[0] {
		t.Fatal("PanelSpecs/SettingsNavEntries/EnvironmentSections/SessionBadges/RailMeters must reuse precompiled backing arrays")
	}
	// 所有发布切片必须锁死 cap == len，防止调用方 append 污染共享缓存底层数组。
	if cap(pages1) != len(pages1) || cap(panels1) != len(panels1) || cap(nav1) != len(nav1) ||
		cap(env1) != len(env1) || cap(badges1) != len(badges1) || cap(meters1) != len(meters1) {
		t.Fatalf("published slices must be clipped (cap==len): pages=%d/%d panels=%d/%d nav=%d/%d env=%d/%d badges=%d/%d meters=%d/%d",
			len(pages1), cap(pages1), len(panels1), cap(panels1), len(nav1), cap(nav1),
			len(env1), cap(env1), len(badges1), cap(badges1), len(meters1), cap(meters1))
	}
	for _, e := range adapter.slotsByKind(pluginapi.UISlotPage, "") {
		byPid := adapter.slotsByKind(pluginapi.UISlotPage, e.PluginID)
		if cap(byPid) != len(byPid) {
			t.Fatalf("byKindPlugin slice for %s must be clipped: len=%d cap=%d", e.PluginID, len(byPid), cap(byPid))
		}
	}
	if sig1 == "" || sig1 != sig2 || snapVer1 != snapVer2 {
		t.Fatalf("expected stable signature and snapshot version: sig=(%q,%q) ver=(%d,%d)", sig1, sig2, snapVer1, snapVer2)
	}

	// 在 MyGo 响应式上下文中调用表面投影与版本号，严禁产生 untracked signal 读。
	tt := ui.NewTester(func() {
		_ = adapter.SlotSnapshotVersion()
		_ = adapter.ComposerAboveSignature()
		_ = adapter.SettingsNavEntries(m)
		_ = adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m)
		_ = adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
		_ = adapter.RailMeters()
	}, 320, 240)
	tt.Frame()
	assertNoReactiveIssues(t, tt)
}

func TestSlotCacheInvalidationPrecisionAndResizeOcclusionStability(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)
	surfaces.SetSurfaces(buildRichTestSurfaces())

	var catalogCalls atomic.Int32
	var catalogVer atomic.Uint64
	catalogVer.Store(1)
	catalog := buildRichTestCatalog()

	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:          mgr,
		Surfaces:         surfaces,
		CatalogVersionFn: func() uint64 { return catalogVer.Load() },
		CatalogFn: func() []ExternalSlotEntry {
			catalogCalls.Add(1)
			return catalog
		},
	})
	m := locales.Messages{}

	_ = adapter.RailPages(m)
	_ = adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
	baseMetaVer := mgr.SlotMetaVersion()
	baseSnapVer := adapter.SlotSnapshotVersion()
	baseSig := adapter.ComposerAboveSignature()
	if catalogCalls.Load() != 1 {
		t.Fatalf("expected 1 initial CatalogFn call, got %d", catalogCalls.Load())
	}

	// 1. 仅改变 WebView 高度与模态遮挡，不得递增 SlotMetaVersion 或击穿目录快照缓存。
	if _, err := mgr.handleResize("ext:com.acme.alpha:inspect", 420); err != nil {
		t.Fatalf("handleResize failed: %v", err)
	}
	mgr.SetOcclusionState(true, false, false)
	mgr.SetOcclusionState(false, true, false)
	mgr.SetOcclusionState(false, false, false)
	if mgr.SlotMetaVersion() != baseMetaVer {
		t.Fatalf("height/occlusion must not bump SlotMetaVersion: before=%d after=%d", baseMetaVer, mgr.SlotMetaVersion())
	}
	if adapter.SlotSnapshotVersion() != baseSnapVer {
		t.Fatalf("height/occlusion must not change SlotSnapshotVersion: before=%d after=%d", baseSnapVer, adapter.SlotSnapshotVersion())
	}
	_ = adapter.RailPages(m)
	if catalogCalls.Load() != 1 {
		t.Fatalf("height/occlusion must not trigger CatalogFn rebuild, got %d", catalogCalls.Load())
	}

	// 2. Manager.SetSlotBadge 变更真实值时递增 SlotMetaVersion 并刷新 RailPages 烘焙角标；重复设同值不递增。
	mgr.SetSlotBadge("com.acme.alpha", "home", 7)
	metaVerAfterBadge := mgr.SlotMetaVersion()
	if metaVerAfterBadge != baseMetaVer+1 {
		t.Fatalf("expected SlotMetaVersion=%d after SetSlotBadge, got %d", baseMetaVer+1, metaVerAfterBadge)
	}
	mgr.SetSlotBadge("com.acme.alpha", "home", 7)
	if mgr.SlotMetaVersion() != metaVerAfterBadge {
		t.Fatalf("setting identical badge must not bump SlotMetaVersion, got %d", mgr.SlotMetaVersion())
	}
	if adapter.SlotSnapshotVersion() == baseSnapVer {
		t.Fatal("SlotSnapshotVersion must change after SetSlotBadge")
	}
	pages := adapter.RailPages(m)
	if pages[1].ID != "ext:com.acme.alpha:home" || pages[1].BadgeCount != 7 {
		t.Fatalf("expected baked live BadgeCount=7, got %+v", pages)
	}
	callsAfterBadge := catalogCalls.Load()

	// 3. 仅 Surfaces.SetSurfaces 变更 RevPeek() 时精确失效第二层表面缓存，不触发 CatalogFn 重扫。
	nextSurfaces := buildRichTestSurfaces()
	nextSurfaces[2].Document.Badge = "Updated"
	surfaces.SetSurfaces(nextSurfaces)
	if adapter.ComposerAboveSignature() == baseSig {
		t.Fatalf("ComposerAboveSignature must change after SetSurfaces: %q", baseSig)
	}
	badges := adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
	if len(badges) != 1 || badges[0].Label != "Updated" {
		t.Fatalf("expected updated SessionBadges after SetSurfaces, got %+v", badges)
	}
	if catalogCalls.Load() != callsAfterBadge {
		t.Fatalf("SetSurfaces must not rebuild slotCatalogCache: before=%d after=%d", callsAfterBadge, catalogCalls.Load())
	}

	// 3b. 仅主题 Accent 变化时刷新 SessionBadges 配色，不重扫目录。
	palRed := theme.Compute(false, s.Hex("#E11D48"), 0.5)
	palBlue := theme.Compute(false, theme.AccentBlue, 0.5)
	var redCol, blueCol s.Color
	theme.With(palRed, func() {
		redBadges := adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
		if len(redBadges) != 1 {
			t.Fatalf("expected 1 badge under palRed, got %d", len(redBadges))
		}
		redCol = redBadges[0].Color
	})
	theme.With(palBlue, func() {
		blueBadges := adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
		if len(blueBadges) != 1 {
			t.Fatalf("expected 1 badge under palBlue, got %d", len(blueBadges))
		}
		blueCol = blueBadges[0].Color
	})
	if colorRGBAKey(redCol) != colorRGBAKey(palRed.Accent) || colorRGBAKey(blueCol) != colorRGBAKey(palBlue.Accent) || colorRGBAKey(redCol) == colorRGBAKey(blueCol) {
		t.Fatalf("SessionBadges accent must track theme changes: red=%+v blue=%+v", redCol, blueCol)
	}
	if catalogCalls.Load() != callsAfterBadge {
		t.Fatalf("theme accent change must not rebuild slotCatalogCache: before=%d after=%d", callsAfterBadge, catalogCalls.Load())
	}

	// 4. CatalogVersion 递增时精确刷新目录与表面缓存。
	catalog = append(catalog, ExternalSlotEntry{
		PluginID: "com.acme.delta", DisplayName: "Delta", Generation: "g1",
		Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "logs", Title: "Logs", Order: 1},
	})
	catalogVer.Add(1)
	if !adapter.HasPanelKind("ext:com.acme.delta:logs") {
		t.Fatal("expected new panel visible after CatalogVersion bump")
	}
	if catalogCalls.Load() != callsAfterBadge+1 {
		t.Fatalf("expected 1 rebuild on CatalogVersion bump, got %d", catalogCalls.Load())
	}

	// 5. CleanupPlugin 卸载目标插件 HTML/原生视图、清理其元数据并失效缓存。
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.acme.alpha", SurfaceID: "ext:com.acme.alpha:inspect", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	}); err != nil {
		t.Fatal(err)
	}
	verBeforeCleanup := mgr.SlotMetaVersion()
	adapter.CleanupPlugin("com.acme.alpha", UnmountAllMountSeq)
	if _, ok := mgr.Instance("ext:com.acme.alpha:inspect"); ok {
		t.Fatal("CleanupPlugin must unmount plugin surfaces")
	}
	if mgr.SlotMetaVersion() <= verBeforeCleanup {
		t.Fatalf("CleanupPlugin clearing slotMeta must bump SlotMetaVersion: before=%d after=%d", verBeforeCleanup, mgr.SlotMetaVersion())
	}
	// 无 slotMeta 残留时再次 UnmountPlugin 或 Close 不误增 SlotMetaVersion。
	verAfterCleanup := mgr.SlotMetaVersion()
	mgr.UnmountPlugin("com.acme.alpha", UnmountAllMountSeq)
	if mgr.SlotMetaVersion() != verAfterCleanup {
		t.Fatalf("UnmountPlugin without slotMeta must not bump SlotMetaVersion: before=%d after=%d", verAfterCleanup, mgr.SlotMetaVersion())
	}
	mgr.SetSlotTitle("com.acme.beta", "board", "Live Board")
	verBeforeClose := mgr.SlotMetaVersion()
	mgr.Close()
	if mgr.SlotMetaVersion() != verBeforeClose+1 {
		t.Fatalf("Close with remaining slotMeta must bump SlotMetaVersion once: before=%d after=%d", verBeforeClose, mgr.SlotMetaVersion())
	}
	verAfterClose := mgr.SlotMetaVersion()
	mgr.Close()
	if mgr.SlotMetaVersion() != verAfterClose {
		t.Fatalf("idempotent second Close must not bump SlotMetaVersion: before=%d after=%d", verAfterClose, mgr.SlotMetaVersion())
	}
}

func TestStartPaneTargetResolveAndNavigateAllBranches(t *testing.T) {
	catalog := []ExternalSlotEntry{
		{
			PluginID: "com.acme.notes", DisplayName: "Notes", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "board", Title: "Notes Board"},
		},
		{
			PluginID: "com.acme.notes", DisplayName: "Notes", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "outline", Title: "Outline"},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		CatalogFn: func() []ExternalSlotEntry { return catalog },
	})

	// 1. (PluginID, SlotID) 解析为规范 PageID / PanelKind；兼容已是 ext:... 的输入。
	resPage := adapter.ResolveStartPaneTarget(StartPaneTarget{PluginID: "com.acme.notes", SlotID: "board"})
	if resPage.PageID != "ext:com.acme.notes:board" || resPage.PanelKind != "" {
		t.Fatalf("expected resolved PageID, got %+v", resPage)
	}
	resPanel := adapter.ResolveStartPaneTarget(StartPaneTarget{PluginID: "com.acme.notes", SlotID: "outline"})
	if resPanel.PanelKind != "ext:com.acme.notes:outline" || resPanel.PageID != "" {
		t.Fatalf("expected resolved PanelKind, got %+v", resPanel)
	}
	resExtPage := adapter.ResolveStartPaneTarget(StartPaneTarget{PageID: "ext:com.acme.notes:board"})
	if resExtPage.PageID != "ext:com.acme.notes:board" || resExtPage.PluginID != "com.acme.notes" || resExtPage.SlotID != "board" {
		t.Fatalf("expected ext: PageID enriched with plugin/slot, got %+v", resExtPage)
	}
	resExtSlot := adapter.ResolveStartPaneTarget(StartPaneTarget{SlotID: "ext:com.acme.notes:outline"})
	if resExtSlot.PanelKind != "ext:com.acme.notes:outline" || resExtSlot.PluginID != "com.acme.notes" || resExtSlot.SlotID != "outline" {
		t.Fatalf("expected ext: SlotID resolved to PanelKind, got %+v", resExtSlot)
	}

	// 2. 全量路由分支（PageID / PanelKind / (PluginID,SlotID) / SessionID / Path / URL / ActionID）。
	var hits []string
	nav := StartPaneNavigator{
		OpenRailPage:    func(id string) { hits = append(hits, "page:"+id) },
		OpenPanelKind:   func(kind string) { hits = append(hits, "panel:"+kind) },
		OpenSession:     func(sid string) { hits = append(hits, "session:"+sid) },
		OpenFilePreview: func(p string) { hits = append(hits, "path:"+p) },
		OpenURL:         func(u string) { hits = append(hits, "url:"+u) },
		TriggerAction:   func(pid, sid, act string) { hits = append(hits, fmt.Sprintf("act:%s:%s:%s", pid, sid, act)) },
	}

	cases := []struct {
		target StartPaneTarget
		want   string
	}{
		{StartPaneTarget{PageID: "ext:com.acme.notes:board"}, "page:ext:com.acme.notes:board"},
		{StartPaneTarget{PluginID: "com.acme.notes", SlotID: "board"}, "page:ext:com.acme.notes:board"},
		{StartPaneTarget{PanelKind: "ext:com.acme.notes:outline"}, "panel:ext:com.acme.notes:outline"},
		{StartPaneTarget{PluginID: "com.acme.notes", SlotID: "outline"}, "panel:ext:com.acme.notes:outline"},
		{StartPaneTarget{SessionID: "sess-42"}, "session:sess-42"},
		{StartPaneTarget{Path: "docs/plan.md"}, "path:docs/plan.md"},
		{StartPaneTarget{URL: "https://example.com/guide"}, "url:https://example.com/guide"},
		{StartPaneTarget{PluginID: "com.acme.notes", SlotID: "custom", ActionID: "refresh"}, "act:com.acme.notes:custom:refresh"},
	}
	for i, tc := range cases {
		if !adapter.NavigateStartPaneTarget(tc.target, nav) {
			t.Fatalf("case #%d expected NavigateStartPaneTarget=true for %+v", i, tc.target)
		}
		if hits[len(hits)-1] != tc.want {
			t.Fatalf("case #%d got %q want %q", i, hits[len(hits)-1], tc.want)
		}
	}

	// 3. 空回调与空目标安全（不 panic 且返回 false，或降级到后续可用回调）。
	if adapter.NavigateStartPaneTarget(StartPaneTarget{PageID: "ext:com.acme.notes:board"}, StartPaneNavigator{}) {
		t.Fatal("expected false when all navigator callbacks are nil")
	}
	if adapter.NavigateStartPaneTarget(StartPaneTarget{}, nav) {
		t.Fatal("expected false for empty StartPaneTarget")
	}
	var fallbackAct string
	okFallback := adapter.NavigateStartPaneTarget(
		StartPaneTarget{PluginID: "com.acme.notes", SlotID: "board", ActionID: "open"},
		StartPaneNavigator{TriggerAction: func(_, _, act string) { fallbackAct = act }},
	)
	if !okFallback || fallbackAct != "open" {
		t.Fatalf("expected fallback to TriggerAction when OpenRailPage is nil, ok=%v act=%q", okFallback, fallbackAct)
	}
	var nilAdapter *ExternalUIAdapter
	if !nilAdapter.NavigateStartPaneTarget(StartPaneTarget{URL: "https://example.com"}, nav) {
		t.Fatal("nil adapter must still safely dispatch direct URL target")
	}
}

func TestHighFrequencySlotSnapshotReadsP95Budget(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfaces := pluginsurface.NewState(nil)

	// 模拟 14 个内置契约插件 + 2 个外部插件、48 个槽位全开场景。
	var catalog []ExternalSlotEntry
	var surfList []pluginsurface.Surface
	for i := 0; i < 16; i++ {
		prefix := "plume.builtin-"
		if i >= 14 {
			prefix = "com.external.plugin-"
		}
		pid := fmt.Sprintf("%s%02d", prefix, i)
		name := fmt.Sprintf("Plugin %02d", i)
		catalog = append(catalog,
			ExternalSlotEntry{
				PluginID: pid, DisplayName: name, Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "page", Title: name + " Page", Icon: "grid", Order: i},
			},
			ExternalSlotEntry{
				PluginID: pid, DisplayName: name, Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "panel", Title: name + " Panel", Icon: "eye", Order: i},
			},
			ExternalSlotEntry{
				PluginID: pid, DisplayName: name, Generation: "g1",
				Slot: pluginapi.UISlotDecl{
					Kind: pluginapi.UISlotToolCard, ID: "tool", Title: name + " Tool",
					Tools: []string{fmt.Sprintf("tool_%02d", i)}, Order: i,
				},
			},
		)
		if i < 6 {
			catalog = append(catalog, ExternalSlotEntry{
				PluginID: pid, DisplayName: name, Generation: "g1",
				Slot: pluginapi.UISlotDecl{
					Kind: pluginapi.UISlotNativeSettings, ID: "cfg", Title: name + " Settings",
					Order: i, SettingsNavGroup: pluginapi.SettingsNavAgent,
				},
			})
			surfList = append(surfList, pluginsurface.Surface{
				Owner: pid, OwnerName: name, Generation: "g1", Revision: 1,
				Document: uischema.Document{
					SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotEnvSection, ID: "env",
					Title: name + " Env", Subtitle: "ok", Priority: i,
				},
			})
		}
		if i < 4 {
			catalog = append(catalog,
				ExternalSlotEntry{
					PluginID: pid, DisplayName: name, Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotCodeBlock, ID: "code", Languages: []string{fmt.Sprintf("lang%d", i)}},
				},
				ExternalSlotEntry{
					PluginID: pid, DisplayName: name, Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotDocumentViewer, ID: "doc", Extensions: []string{fmt.Sprintf(".ext%d", i)}},
				},
				ExternalSlotEntry{
					PluginID: pid, DisplayName: name, Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRailMeter, ID: "meter", Title: name + " Meter", Order: i},
				},
			)
			surfList = append(surfList,
				pluginsurface.Surface{
					Owner: pid, OwnerName: name, Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotRailMeter, ID: "meter",
						Title: name + " Meter", Priority: i,
						Nodes: []uischema.Node{{Kind: uischema.NodeProgress, Label: "Quota", Value: 75.0, Max: 100}},
					},
				},
				pluginsurface.Surface{
					Owner: pid, OwnerName: name, Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotSessionMark, ID: fmt.Sprintf("b%d", i),
						Badge: "OK", Icon: "check",
					},
				},
			)
		}
	}
	if len(catalog) < 40 {
		t.Fatalf("expected 40+ slots in benchmark fixture, got %d", len(catalog))
	}
	surfaces.SetSurfaces(surfList)
	mgr.SetSlotBadge("plume.builtin-00", "page", 3)

	var catalogCalls atomic.Int32
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:          mgr,
		Surfaces:         surfaces,
		CatalogVersionFn: func() uint64 { return 1 },
		CatalogFn: func() []ExternalSlotEntry {
			catalogCalls.Add(1)
			return catalog
		},
	})
	m := locales.Messages{}

	// 预热首帧后连续采集 200 帧高频快照读取耗时。
	_ = adapter.RailPages(m)
	_ = adapter.RailMeters()

	const frames = 200
	durations := make([]time.Duration, frames)
	for f := 0; f < frames; f++ {
		start := time.Now()
		_ = adapter.RailPages(m)
		_ = adapter.RailPages(locales.In("zh-Hans"))
		_ = adapter.HasRailPage("plume.builtin-00")
		_ = adapter.HasRailPage("ext:plume.builtin-00:page")
		_ = adapter.PanelSpecs(m)
		_ = adapter.HasPanelKind("ext:com.external.plugin-15:panel")
		_ = adapter.SettingsNavEntries(m)
		_ = adapter.HasPluginSettings("plume.builtin-02")
		_ = adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m)
		_ = adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)
		_ = adapter.RailMeters()
		_ = adapter.HasToolCard("tool_15")
		_ = adapter.HasDeliveryRow()
		_ = adapter.HasCodeBlock("lang3")
		_ = adapter.HasDocumentViewer("/work/demo.ext2")
		_ = adapter.HasRequestCard(stateplugins.RequestCardReq{ToolName: "bash"})
		_ = adapter.HasConversationCards("s1")
		_ = adapter.HasRailPageSidebar("ext:plume.builtin-00:page")
		_ = adapter.ComposerAboveSignature()
		_ = adapter.SlotSnapshotVersion()
		_ = adapter.ResolveStartPaneTarget(StartPaneTarget{PluginID: "com.external.plugin-14", SlotID: "panel"})
		durations[f] = time.Since(start)
	}
	if catalogCalls.Load() != 1 {
		t.Fatalf("expected single CatalogFn scan across %d frames, got %d", frames, catalogCalls.Load())
	}

	slices.Sort(durations)
	p50 := durations[frames/2]
	p95 := durations[(frames*95)/100]
	maxDur := durations[frames-1]
	t.Logf("16 plugins / %d slots x %d frames: p50=%v p95=%v max=%v", len(catalog), frames, p50, p95, maxDur)

	const frameBudget = 8330 * time.Microsecond
	if p95 >= frameBudget {
		t.Fatalf("per-frame snapshot read P95=%v exceeded 120fps budget %v", p95, frameBudget)
	}
}

func TestRailMetersSortBySlotOrderBeforeCapAndClip(t *testing.T) {
	surfaces := pluginsurface.NewState(nil)
	// 6 个可见 rail_meter 的 Document.Priority 均为 0，仅依赖清单 Slot.Order 排序；
	// 按 Owner 字典序靠后的插件拥有更低 Slot.Order，必须先全量按 (Order, ID) 排序再截断为前 4 项。
	specs := []struct {
		pid   string
		order int
	}{
		{"com.acme.m1", 60},
		{"com.acme.m2", 50},
		{"com.acme.m3", 20},
		{"com.acme.m4", 10},
		{"com.acme.m5", 30},
		{"com.acme.m6", 5},
	}
	var catalog []ExternalSlotEntry
	var surfList []pluginsurface.Surface
	for _, sp := range specs {
		catalog = append(catalog, ExternalSlotEntry{
			PluginID: sp.pid, DisplayName: sp.pid, Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotRailMeter, ID: "q", Title: sp.pid, Order: sp.order},
		})
		surfList = append(surfList, pluginsurface.Surface{
			Owner: sp.pid, OwnerName: sp.pid, Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotRailMeter, ID: "q",
				Title: sp.pid, Priority: 0,
				Nodes: []uischema.Node{{Kind: uischema.NodeProgress, Label: "W", Value: 50.0, Max: 100}},
			},
		})
	}
	surfaces.SetSurfaces(surfList)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Surfaces:  surfaces,
		CatalogFn: func() []ExternalSlotEntry { return catalog },
	})

	items := adapter.RailMeters()
	wantIDs := []string{"com.acme.m6", "com.acme.m4", "com.acme.m3", "com.acme.m5"}
	if len(items) != maxRailMeters {
		t.Fatalf("expected %d capped rail meters, got %d", maxRailMeters, len(items))
	}
	if cap(items) != len(items) {
		t.Fatalf("RailMeters slice must be clipped: len=%d cap=%d", len(items), cap(items))
	}
	for i, want := range wantIDs {
		if items[i].PluginID != want {
			t.Fatalf("item[%d] got plugin=%q order=%d, want %q", i, items[i].PluginID, items[i].Order, want)
		}
	}
}

func TestInvalidateCatalogCacheDuringInFlightReadNotSwallowed(t *testing.T) {
	var adapter *ExternalUIAdapter
	var calls atomic.Int32
	stale := []ExternalSlotEntry{
		{
			PluginID: "com.acme.old", DisplayName: "Old", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "p1", Title: "Old Panel"},
		},
	}
	fresh := []ExternalSlotEntry{
		{
			PluginID: "com.acme.new", DisplayName: "New", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "p2", Title: "New Panel"},
		},
	}
	// CatalogVersion 保持不变，模拟后台线程在首个 CatalogFn 读出旧数据后、写回缓存前并发触发 InvalidateCatalogCache。
	adapter = NewExternalUIAdapter(ExternalUIAdapterConfig{
		CatalogVersionFn: func() uint64 { return 1 },
		CatalogFn: func() []ExternalSlotEntry {
			n := calls.Add(1)
			if n == 1 {
				adapter.InvalidateCatalogCache()
				return stale
			}
			return fresh
		},
	})

	// 首次在途读返回其已采集到的旧快照，但因为 invalidationSeq 已递增，绝不可把旧快照写死进缓存。
	if !adapter.HasPanelKind("ext:com.acme.old:p1") {
		t.Fatal("first in-flight call expected stale snapshot result")
	}
	// 紧随其后的二次查询必须命中最新目录而非被旧快照吞掉失效。
	if !adapter.HasPanelKind("ext:com.acme.new:p2") || adapter.HasPanelKind("ext:com.acme.old:p1") {
		t.Fatal("subsequent query after concurrent InvalidateCatalogCache must rebuild and reflect fresh catalog")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 CatalogFn calls (1 invalidated + 1 fresh), got %d", calls.Load())
	}
	// 稳态下第三次查询继续命中缓存。
	if !adapter.HasPanelKind("ext:com.acme.new:p2") || calls.Load() != 2 {
		t.Fatalf("steady query after fresh build must hit cache, calls=%d", calls.Load())
	}
}

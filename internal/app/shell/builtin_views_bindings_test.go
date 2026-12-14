// builtin_views_bindings_test.go 验证 T03 内置插件原生视图静态绑定全集与负例拒载：
// 经真实主壳装配（initPluginUIManager + RegisterBuiltinContractPlugins + CatalogSnapshot）核验全部 14 份内置清单
// 与 27 项静态原生键（V01–V25 + V15b + subagent-delivery）一一对应，并逐项拒绝缺失、重复、错来源、未知槽位、孤儿键与双生产者。
package shell

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	"plume/internal/infra/locales"
	pluginhost "plume/internal/plugin/host"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// expected14BuiltinPluginIDs 列出全部 14 个内置纯契约插件标识。
var expected14BuiltinPluginIDs = []string{
	"plume.browser",
	"plume.image",
	"plume.preview",
	"plume.pull-requests",
	"plume.review",
	"plume.scheduled",
	"plume.session-status-cards",
	"plume.sessions",
	"plume.side-chat",
	"plume.spawn-session",
	"plume.ssh",
	"plume.subagents",
	"plume.usage",
	"plume.worktree",
}

// expected27BuiltinNativeKeys 列出全部 27 项内置原生视图静态键（V01–V25 + V15b + Stage 3.5 subagent-delivery）。
var expected27BuiltinNativeKeys = []struct {
	code string
	key  pluginui.NativeViewKey
}{
	{"V01", pluginui.NativeViewKey{PluginID: "plume.worktree", Slot: pluginapi.UISlotComposerChip, SlotID: "worktree_chip"}},
	{"V02", pluginui.NativeViewKey{PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"}},
	{"V03", pluginui.NativeViewKey{PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled"}},
	{"V04", pluginui.NativeViewKey{PluginID: "plume.review", Slot: pluginapi.UISlotToolCard, SlotID: "review-brief-card"}},
	{"V05", pluginui.NativeViewKey{PluginID: "plume.sessions", Slot: pluginapi.UISlotToolCard, SlotID: "send-message-card"}},
	{"V06", pluginui.NativeViewKey{PluginID: "plume.spawn-session", Slot: pluginapi.UISlotRequestCard, SlotID: "offer-request"}},
	{"V07", pluginui.NativeViewKey{PluginID: "plume.spawn-session", Slot: pluginapi.UISlotToolCard, SlotID: "spawn-tool-card"}},
	{"V08", pluginui.NativeViewKey{PluginID: "plume.spawn-session", Slot: pluginapi.UISlotComposerAbove, SlotID: "spawn-composer-above"}},
	{"V09", pluginui.NativeViewKey{PluginID: "plume.side-chat", Slot: pluginapi.UISlotPanel, SlotID: "side-chat"}},
	{"V10", pluginui.NativeViewKey{PluginID: "plume.side-chat", Slot: pluginapi.UISlotToolCard, SlotID: "dispatch-task-card"}},
	{"V11", pluginui.NativeViewKey{PluginID: "plume.side-chat", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"}},
	{"V12", pluginui.NativeViewKey{PluginID: "plume.subagents", Slot: pluginapi.UISlotPanel, SlotID: "subagents"}},
	{"V13", pluginui.NativeViewKey{PluginID: "plume.subagents", Slot: pluginapi.UISlotToolCard, SlotID: "subagent-task-card"}},
	{"V13b", pluginui.NativeViewKey{PluginID: "plume.subagents", Slot: pluginapi.UISlotAgentDelivery, SlotID: "subagent-delivery"}},
	{"V14", pluginui.NativeViewKey{PluginID: "plume.subagents", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"}},
	{"V15", pluginui.NativeViewKey{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotPage, SlotID: "pull-requests"}},
	{"V15b", pluginui.NativeViewKey{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotPageSidebar, SlotID: "pull-requests-sidebar"}},
	{"V16", pluginui.NativeViewKey{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"}},
	{"V17", pluginui.NativeViewKey{PluginID: "plume.image", Slot: pluginapi.UISlotPage, SlotID: "gallery"}},
	{"V18", pluginui.NativeViewKey{PluginID: "plume.image", Slot: pluginapi.UISlotToolCard, SlotID: "image-card"}},
	{"V19", pluginui.NativeViewKey{PluginID: "plume.ssh", Slot: pluginapi.UISlotPage, SlotID: "ssh"}},
	{"V20", pluginui.NativeViewKey{PluginID: "plume.ssh", Slot: pluginapi.UISlotPageSidebar, SlotID: "ssh-hosts"}},
	{"V21", pluginui.NativeViewKey{PluginID: "plume.preview", Slot: pluginapi.UISlotToolCard, SlotID: "preview-card"}},
	{"V22", pluginui.NativeViewKey{PluginID: "plume.preview", Slot: pluginapi.UISlotPanel, SlotID: "preview-panel"}},
	{"V23", pluginui.NativeViewKey{PluginID: "plume.browser", Slot: pluginapi.UISlotPanel, SlotID: "browser-panel"}},
	{"V24", pluginui.NativeViewKey{PluginID: "plume.browser", Slot: pluginapi.UISlotNativeSettings, SlotID: "browser-settings"}},
	{"V25", pluginui.NativeViewKey{PluginID: "plume.usage", Slot: pluginapi.UISlotSettings, SlotID: "usage"}},
}

func collectBuiltinSlotCatalog(pluginRT *pluginruntime.Runtime) []pluginui.ExternalSlotEntry {
	var catalog []pluginui.ExternalSlotEntry
	for _, e := range pluginRT.CatalogSnapshot() {
		if e.Origin != string(pluginhost.OriginBuiltin) {
			continue
		}
		for _, slot := range e.UISlots {
			catalog = append(catalog, pluginui.ExternalSlotEntry{
				PluginID:     e.ID,
				Origin:       e.Origin,
				DisplayName:  e.Name,
				Generation:   e.Generation,
				EnabledOrder: e.EnabledOrder,
				Slot:         slot,
			})
		}
	}
	return catalog
}

// TestBuiltinViewBindings 按 T03 验收规程对 14 个内置契约清单与 27 项静态原生视图绑定执行真实主壳装配及全套负例校验。
func TestBuiltinViewBindings(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(string) bool { return true })
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)

	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager 失败: %v", err)
	}
	if err := RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins 失败: %v", err)
	}
	unwire := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unwire)

	// 1. 核验真实 CatalogSnapshot 恰好发现 14 个 OriginBuiltin 契约插件且全部处于启用可发现状态。
	snap := pluginRT.CatalogSnapshot()
	var builtinIDs []string
	for _, entry := range snap {
		if entry.Origin != string(pluginhost.OriginBuiltin) {
			continue
		}
		builtinIDs = append(builtinIDs, entry.ID)
		if entry.Status != "enabled" {
			t.Fatalf("内置契约插件 %s 应处于可发现启用态，实际 status=%q reason=%q", entry.ID, entry.Status, entry.Reason)
		}
	}
	slices.Sort(builtinIDs)
	if !slices.Equal(builtinIDs, expected14BuiltinPluginIDs) {
		t.Fatalf("内置契约插件全集不符：\ngot (%d): %v\nwant(%d): %v", len(builtinIDs), builtinIDs, len(expected14BuiltinPluginIDs), expected14BuiltinPluginIDs)
	}

	// 2. 核验真实目录与 27 项静态原生键精确一一对应，且 ValidateBuiltinViewBindings 返回 nil。
	catalog := collectBuiltinSlotCatalog(pluginRT)
	if err := h.app.pluginUIMgr.ValidateBuiltinViewBindings(catalog); err != nil {
		t.Fatalf("ValidateBuiltinViewBindings 应通过真实 14 清单 + 27 键装配，实际错误: %v", err)
	}

	expectedSet := make(map[pluginui.NativeViewKey]string, len(expected27BuiltinNativeKeys))
	for _, item := range expected27BuiltinNativeKeys {
		if prev, dup := expectedSet[item.key]; dup {
			t.Fatalf("期望清单自身存在重复键 %+v (%s vs %s)", item.key, prev, item.code)
		}
		expectedSet[item.key] = item.code
	}

	catalogNativeCount := make(map[pluginui.NativeViewKey]int, len(expected27BuiltinNativeKeys))
	for _, entry := range catalog {
		key := pluginui.NativeViewKey{PluginID: entry.PluginID, Slot: entry.Slot.Kind, SlotID: entry.Slot.ID}
		_, wantNative := expectedSet[key]
		hasKey := h.app.pluginUIMgr.HasNativeViewKey(key)
		fn, ok := h.app.pluginUIMgr.LookupNativeView(entry)
		if wantNative {
			catalogNativeCount[key]++
			if !hasKey || !ok || fn == nil {
				t.Fatalf("[%s] 真实装配缺少原生视图绑定 %s/%s/%s (hasKey=%v ok=%v)", expectedSet[key], key.PluginID, key.Slot, key.SlotID, hasKey, ok)
			}
		} else if hasKey || ok {
			t.Fatalf("保留声明式/命令槽位 %s/%s/%s 不应注册为原生视图键", key.PluginID, key.Slot, key.SlotID)
		}
	}
	if len(catalogNativeCount) != 27 {
		t.Fatalf("期望在真实内置清单中命中 27 项静态原生键，实际=%d", len(catalogNativeCount))
	}
	for _, item := range expected27BuiltinNativeKeys {
		if cnt := catalogNativeCount[item.key]; cnt != 1 {
			t.Fatalf("[%s] 键 %s/%s/%s 在真实内置目录应恰好出现 1 次，实际=%d", item.code, item.key.PluginID, item.key.Slot, item.key.SlotID, cnt)
		}
	}

	// 3. 负例一：缺失强制原生槽位绑定（如 V13b subagent-delivery、V15b pull-requests-sidebar、V03 scheduled）→ ValidateBuiltinViewBindings 报错。
	t.Run("missing_mandatory_binding_rejected", func(t *testing.T) {
		for _, omit := range []pluginui.NativeViewKey{
			{PluginID: "plume.subagents", Slot: pluginapi.UISlotAgentDelivery, SlotID: "subagent-delivery"},
			{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotPageSidebar, SlotID: "pull-requests-sidebar"},
			{PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled"},
		} {
			mgr := pluginui.NewManager(pluginui.ManagerConfig{})
			defer mgr.Close()
			for _, item := range expected27BuiltinNativeKeys {
				if item.key == omit {
					continue
				}
				if err := mgr.RegisterNativeView(item.key, func(pluginsurface.View) {}); err != nil {
					t.Fatalf("预注册 %+v 失败: %v", item.key, err)
				}
			}
			err := mgr.ValidateBuiltinViewBindings(catalog)
			if err == nil || !strings.Contains(err.Error(), omit.SlotID) {
				t.Fatalf("缺失强制绑定 %+v 必须报错，实际 err=%v", omit, err)
			}
		}
	})

	// 4. 负例二：重复注册同一 NativeViewKey → RegisterNativeView 报错且不得覆盖原函数。
	t.Run("duplicate_key_rejected_without_overwrite", func(t *testing.T) {
		mgr := pluginui.NewManager(pluginui.ManagerConfig{})
		defer mgr.Close()

		key := pluginui.NativeViewKey{PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled"}
		firstCalled := false
		secondCalled := false
		if err := mgr.RegisterNativeView(key, func(pluginsurface.View) { firstCalled = true }); err != nil {
			t.Fatalf("首次注册失败: %v", err)
		}
		if err := mgr.RegisterNativeView(key, func(pluginsurface.View) { secondCalled = true }); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("重复注册同一键必须返回 duplicate 错误，实际 err=%v", err)
		}
		fn, ok := mgr.LookupNativeView(pluginui.ExternalSlotEntry{
			PluginID: key.PluginID,
			Origin:   string(pluginhost.OriginBuiltin),
			Slot:     pluginapi.UISlotDecl{Kind: key.Slot, ID: key.SlotID},
		})
		if !ok || fn == nil {
			t.Fatal("重复注册报错后原绑定仍须可查找")
		}
		fn(pluginsurface.View{})
		if !firstCalled || secondCalled {
			t.Fatalf("重复注册不得覆盖原函数：firstCalled=%v secondCalled=%v", firstCalled, secondCalled)
		}
	})

	// 5. 负例三：错来源（OriginMarket / OriginLocal / OriginEnvPath / 空来源）同名同槽 → LookupNativeView 全部返回 false。
	t.Run("wrong_origins_rejected", func(t *testing.T) {
		badOrigins := []string{
			string(pluginhost.OriginMarket),
			string(pluginhost.OriginLocal),
			string(pluginhost.OriginEnvPath),
			"marketplace",
			"external",
			"",
		}
		for _, origin := range badOrigins {
			for _, item := range expected27BuiltinNativeKeys {
				fn, ok := h.app.pluginUIMgr.LookupNativeView(pluginui.ExternalSlotEntry{
					PluginID: item.key.PluginID,
					Origin:   origin,
					Slot:     pluginapi.UISlotDecl{Kind: item.key.Slot, ID: item.key.SlotID},
				})
				if ok || fn != nil {
					t.Fatalf("非 builtin 来源 %q 严禁命中内置原生绑定 [%s] %+v", origin, item.code, item.key)
				}
			}
		}
	})

	// 6. 负例四：未知/非法槽位类型与清单未声明的孤儿键/槽位类型不匹配 → 报错拒绝。
	t.Run("unknown_slot_kind_and_orphan_key_rejected", func(t *testing.T) {
		mgr := pluginui.NewManager(pluginui.ManagerConfig{})
		defer mgr.Close()

		badSlotKeys := []pluginui.NativeViewKey{
			{PluginID: "plume.scheduled", Slot: pluginapi.UISlotKind("unknown_slot"), SlotID: "scheduled"},
			{PluginID: "plume.side-chat", Slot: pluginapi.UISlotQuoteAction, SlotID: "ask-side-chat"},
			{PluginID: "plume.pull-requests", Slot: pluginapi.UISlotEnvironmentSection, SlotID: "env-pr"},
			{PluginID: "plume.session-status-cards", Slot: pluginapi.UISlotSessionMark, SlotID: "session-cards-mark"},
			{PluginID: "", Slot: pluginapi.UISlotPage, SlotID: "scheduled"},
			{PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: ""},
		}
		for _, k := range badSlotKeys {
			if err := mgr.RegisterNativeView(k, func(pluginsurface.View) {}); err == nil {
				t.Fatalf("非法/不支持槽位键 %+v 必须被 RegisterNativeView 拒绝", k)
			}
		}

		// 注册全部 27 项后追加一个清单未声明的孤儿键与一个同 ID 错槽位键。
		for _, item := range expected27BuiltinNativeKeys {
			if err := mgr.RegisterNativeView(item.key, func(pluginsurface.View) {}); err != nil {
				t.Fatalf("预注册 %+v 失败: %v", item.key, err)
			}
		}
		if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
			PluginID: "plume.orphan", Slot: pluginapi.UISlotPanel, SlotID: "ghost",
		}, func(pluginsurface.View) {}); err != nil {
			t.Fatalf("注册孤儿键前置失败: %v", err)
		}
		if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
			PluginID: "plume.scheduled", Slot: pluginapi.UISlotPanel, SlotID: "scheduled",
		}, func(pluginsurface.View) {}); err != nil {
			t.Fatalf("注册错槽位键前置失败: %v", err)
		}
		err := mgr.ValidateBuiltinViewBindings(catalog)
		if err == nil || !strings.Contains(err.Error(), "plume.orphan") || !strings.Contains(err.Error(), "slot kind mismatch") {
			t.Fatalf("孤儿键与槽位类型不匹配必须同时报错，实际 err=%v", err)
		}
	})

	// 7. 负例五：双生产者冲突（双插件占同工具卡/请求卡、双侧栏占同页、内置槽位残留 HTML Entry/Presentation，
	//    以及同一内置槽位同时存在声明式文档时的单所有者排他拦截）。
	t.Run("dual_producer_and_declarative_collision_rejected", func(t *testing.T) {
		catDupTool := append(slices.Clone(catalog), pluginui.ExternalSlotEntry{
			PluginID: "plume.dup-reviewer",
			Origin:   string(pluginhost.OriginBuiltin),
			Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "dup-brief", Tools: []string{"review_brief"}},
		})
		if err := h.app.pluginUIMgr.ValidateBuiltinViewBindings(catDupTool); err == nil || !strings.Contains(err.Error(), "dual builtin tool_card producer") {
			t.Fatalf("双插件重复占用 tool_card 必须报错，实际 err=%v", err)
		}

		catDupReq := append(slices.Clone(catalog), pluginui.ExternalSlotEntry{
			PluginID: "plume.dup-spawner",
			Origin:   string(pluginhost.OriginBuiltin),
			Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotRequestCard, ID: "dup-offer", Tools: []string{"spawn_session"}},
		})
		if err := h.app.pluginUIMgr.ValidateBuiltinViewBindings(catDupReq); err == nil || !strings.Contains(err.Error(), "dual builtin request_card producer") {
			t.Fatalf("双插件重复占用 request_card 必须报错，实际 err=%v", err)
		}

		catDupSidebar := append(slices.Clone(catalog), pluginui.ExternalSlotEntry{
			PluginID: "plume.ssh",
			Origin:   string(pluginhost.OriginBuiltin),
			Slot:     pluginapi.UISlotDecl{Kind: pluginapi.UISlotPageSidebar, ID: "ssh-hosts-dup", PageID: "ssh"},
		})
		if err := h.app.pluginUIMgr.ValidateBuiltinViewBindings(catDupSidebar); err == nil || !strings.Contains(err.Error(), "duplicate builtin page_sidebar") {
			t.Fatalf("同页双 page_sidebar 必须报错，实际 err=%v", err)
		}

		catHTML := slices.Clone(catalog)
		for i := range catHTML {
			if catHTML[i].PluginID == "plume.usage" && catHTML[i].Slot.ID == "usage" {
				catHTML[i].Slot.Entry = "ui/index.html"
				catHTML[i].Slot.Presentation = pluginapi.PresentationHTML
				break
			}
		}
		if err := h.app.pluginUIMgr.ValidateBuiltinViewBindings(catHTML); err == nil || !strings.Contains(err.Error(), "HTML entry") {
			t.Fatalf("内置槽位残留 HTML entry/presentation 必须报错，实际 err=%v", err)
		}

		// 同一槽位（plume.worktree/native_settings/settings）同时存在声明式文档与原生绑定时，
		// ExternalUIAdapter 必须强制单所有者排他渲染，屏蔽碰撞声明式文档且保留 plume.review/settings 声明式文档。
		surfState := pluginsurface.NewState(nil)
		surfState.SetSurfaces([]pluginsurface.Surface{
			{
				Owner: "plume.worktree", OwnerName: "Worktree", Generation: "g1",
				SurfaceID: "ext:plume.worktree:settings", Revision: 1,
				Document: uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotNativeSettings,
					ID:            "settings",
					Title:         "COLLIDING-WORKTREE-DECL",
					Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "SHOULD-NOT-RENDER-WT-DECL"}},
				},
			},
			{
				Owner: "plume.review", OwnerName: "Review", Generation: "g1",
				SurfaceID: "ext:plume.review:settings", Revision: 1,
				Document: uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotNativeSettings,
					ID:            "settings",
					Title:         "KEEP-REVIEW-DECL",
					Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "REVIEW-DECL-OK"}},
				},
			},
		})
		isoMgr := pluginui.NewManager(pluginui.ManagerConfig{})
		defer isoMgr.Close()
		if err := isoMgr.RegisterNativeView(
			pluginui.NativeViewKey{PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings"},
			func(pluginsurface.View) { ui.Text("NATIVE-WORKTREE-ONLY") },
		); err != nil {
			t.Fatalf("注册原生 worktree settings 失败: %v", err)
		}
		ext := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
			Manager:  isoMgr,
			Surfaces: surfState,
			CatalogFn: func() []pluginui.ExternalSlotEntry {
				return []pluginui.ExternalSlotEntry{
					{PluginID: "plume.worktree", Origin: string(pluginhost.OriginBuiltin), Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "settings"}},
					{PluginID: "plume.review", Origin: string(pluginhost.OriginBuiltin), Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: "settings"}},
				}
			},
		})
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ext.BuildPluginSettingsBody("")
			})
		}, 720, 480)
		defer tt.Close()
		tt.Frame()
		if !tt.HasText("NATIVE-WORKTREE-ONLY") || !tt.HasText("REVIEW-DECL-OK") {
			t.Fatalf("单所有者渲染应显示原生 worktree 设置与保留的 review 声明式设置，got=%v", tt.Texts())
		}
		if tt.HasText("SHOULD-NOT-RENDER-WT-DECL") || tt.HasText("COLLIDING-WORKTREE-DECL") {
			t.Fatalf("碰撞的 worktree 声明式文档必须被原生绑定排他拦截，got=%v", tt.Texts())
		}
		assertTesterDiagnosticsClean(t, tt)
		_ = locales.Messages{}
	})
}

// windows_panel_legacy_upgrade_test.go 验证历史协作面板标签（side-chat/subagents）在解码恢复与延迟复水边界的归一化与焦点保持。
package windows

import (
	"testing"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/storage/prefs"
	"plume/internal/ui/tokens/icons"
)

func newLegacyPanelTestRegistry(t *testing.T, withBrowser bool) *stateplugins.Registry {
	t.Helper()
	reg := stateplugins.NewRegistry()
	if withBrowser {
		browserPlug := &stubPanelPersistencePlugin{
			id: "plume.test-browser",
			specs: []stateplugins.PluginPanelSpec{
				{Kind: "browser", Title: "浏览器", Icon: icons.Globe},
			},
		}
		if err := reg.Register(browserPlug); err != nil {
			t.Fatal(err)
		}
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}
	return reg
}

func registerCollabContractPanel(reg *stateplugins.Registry, id, kind, title string) func() {
	plug := &stubPanelPersistencePlugin{
		id: id,
		specs: []stateplugins.PluginPanelSpec{
			{Kind: kind, Title: title, Icon: icons.Sparkles},
		},
	}
	return reg.RegisterExternalContributor(stateplugins.ExternalContributor{
		ID:          id,
		Contributor: plug,
	})
}

func TestRestoreLegacyCollabPanelKindsImmediateAndPreservesActiveFocus(t *testing.T) {
	reg := newLegacyPanelTestRegistry(t, true)
	registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
	registerCollabContractPanel(reg, "plume.subagents", "ext:plume.subagents:subagents", "子智能体")

	a := &state.App{
		CurrentID: "s-imm",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"s-imm": {
					Open:      true,
					ActiveIdx: 2,
					Tabs: []state.SavedPanelTab{
						{Kind: string(state.PanelFiles)},
						{Kind: "side-chat", Title: "旧侧聊"},
						{Kind: "subagents", Title: "旧子智能体"},
						{Kind: "browser", Title: "浏览器"},
					},
				},
			},
		},
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{Plugins: reg},
		},
	}

	RestoreSessionPanelState(a, &Host{}, "s-imm")

	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 4 {
		t.Fatalf("所有 4 个面板应立即可用并展开，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	wantKinds := []state.PanelTabKind{
		state.PanelFiles,
		state.PanelTabKind("ext:plume.side-chat:side-chat"),
		state.PanelTabKind("ext:plume.subagents:subagents"),
		state.PanelTabKind("browser"),
	}
	for i, want := range wantKinds {
		if a.Panels.PanelTabs[i].Kind != want {
			t.Fatalf("tab[%d].Kind = %q, want %q", i, a.Panels.PanelTabs[i].Kind, want)
		}
	}
	act := a.ActivePanelTab()
	if act == nil || act.Kind != state.PanelTabKind("ext:plume.subagents:subagents") {
		t.Fatalf("原激活标签 subagents 焦点应映射并保持在 ext:plume.subagents:subagents，实际=%+v", act)
	}
	st := a.Panels.SessionPanels["s-imm"]
	if st == nil || len(st.DeferredTabs) != 0 || st.DeferredActive != "" {
		t.Fatalf("立即恢复后延迟队列应为空，实际=%+v", st)
	}
}

func TestRestoreLegacyCollabPanelKindsDeferredRehydrationPreservesFocus(t *testing.T) {
	dir := t.TempDir()
	pw := prefs.NewWriter(dir, nil)
	t.Cleanup(pw.Close)

	reg := newLegacyPanelTestRegistry(t, true)
	syncCount := 0
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			SyncStageGeometry: func() { syncCount++ },
		},
	}

	a := &state.App{
		CurrentID: "s-cold",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"s-cold": {
					Open:      true,
					ActiveIdx: 1,
					Tabs: []state.SavedPanelTab{
						{Kind: "browser", Title: "浏览器"},
						{Kind: "side-chat", Title: "侧边聊天"},
						{Kind: "subagents", Title: "子智能体"},
					},
				},
			},
		},
		RT: &state.Runtime{
			Data: &state.DataHub{PrefsWriter: pw},
			Ext:  &state.ExtensionHub{Plugins: reg},
		},
	}

	// 1. 冷启动契约插件尚未注册：browser 立即恢复，历史 side-chat/subagents 归一化为 ext: 进入延迟队列。
	RestoreSessionPanelState(a, h, "s-cold")
	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 1 || a.Panels.PanelTabs[0].Kind != state.PanelTabKind("browser") {
		t.Fatalf("冷启动阶段应先恢复 browser，实际 open=%v tabs=%+v", a.Panels.PanelOpen, a.Panels.PanelTabs)
	}
	st := a.Panels.SessionPanels["s-cold"]
	if st == nil || len(st.DeferredTabs) != 2 {
		t.Fatalf("历史 side-chat 与 subagents 应进入 DeferredTabs，实际=%+v", st)
	}
	if st.DeferredTabs[0].Kind != "ext:plume.side-chat:side-chat" ||
		st.DeferredTabs[1].Kind != "ext:plume.subagents:subagents" {
		t.Fatalf("DeferredTabs 应保存归一化后的契约键，实际=%+v", st.DeferredTabs)
	}
	if st.DeferredActive != "ext:plume.side-chat:side-chat" || !st.DeferredOpen {
		t.Fatalf("DeferredActive/DeferredOpen 应保持原激活焦点与展开态，实际 active=%q open=%v",
			st.DeferredActive, st.DeferredOpen)
	}

	// 2. 等待目录就绪期间触发中间保存，不得抹掉延迟面板且落盘应已是规范新键。
	SyncCurrentSessionPanelPersistence(a)
	persisted := a.Prefs.PanelSessions["s-cold"]
	if len(persisted.Tabs) != 3 ||
		persisted.Tabs[0].Kind != "browser" ||
		persisted.Tabs[1].Kind != "ext:plume.side-chat:side-chat" ||
		persisted.Tabs[2].Kind != "ext:plume.subagents:subagents" {
		t.Fatalf("中间保存应保留全部延迟协作面板并输出新键，实际=%+v", persisted.Tabs)
	}

	// 3. 非激活项 subagents 先就绪：仅追加标签，不抢占待激活的 side-chat 焦点。
	registerCollabContractPanel(reg, "plume.subagents", "ext:plume.subagents:subagents", "子智能体")
	if !RehydrateDeferredPluginPanels(a, h, "s-cold") {
		t.Fatal("plume.subagents 就绪后 RehydrateDeferredPluginPanels 应返回 true")
	}
	if len(a.Panels.PanelTabs) != 2 || len(st.DeferredTabs) != 1 {
		t.Fatalf("第一阶段复水后应有 2 个活跃标签与 1 个剩余延迟标签，实际 tabs=%d deferred=%d",
			len(a.Panels.PanelTabs), len(st.DeferredTabs))
	}
	if st.DeferredActive != "ext:plume.side-chat:side-chat" {
		t.Fatalf("原激活项尚未到达前 DeferredActive 不应被清空，实际=%q", st.DeferredActive)
	}

	// 4. 原激活项 side-chat 就绪：完整复水并恢复焦点至 ext:plume.side-chat:side-chat。
	registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
	if !RehydrateDeferredPluginPanels(a, h, "s-cold") {
		t.Fatal("plume.side-chat 就绪后 RehydrateDeferredPluginPanels 应返回 true")
	}
	if len(a.Panels.PanelTabs) != 3 || len(st.DeferredTabs) != 0 || st.DeferredActive != "" || st.DeferredOpen {
		t.Fatalf("全部复水后应清空延迟队列，实际 tabs=%d deferred=%+v active=%q open=%v",
			len(a.Panels.PanelTabs), st.DeferredTabs, st.DeferredActive, st.DeferredOpen)
	}
	act := a.ActivePanelTab()
	if act == nil || act.Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") {
		t.Fatalf("复水后应切回原激活标签 ext:plume.side-chat:side-chat，实际=%+v", act)
	}
	if RehydrateDeferredPluginPanels(a, h, "s-cold") {
		t.Fatal("延迟队列清空后再次复水应幂等返回 false")
	}
	if syncCount == 0 {
		t.Fatal("恢复与复水过程中应触发 SyncStageGeometry")
	}
}

func TestRestoreOnlyLegacyCollabTabOpensOnDeferredRehydrate(t *testing.T) {
	reg := newLegacyPanelTestRegistry(t, false)
	a := &state.App{
		CurrentID: "s-only",
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"s-only": {
					Open:      true,
					ActiveIdx: 0,
					Tabs: []state.SavedPanelTab{
						{Kind: "subagents", Title: "子智能体"},
					},
				},
			},
		},
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{Plugins: reg},
		},
	}

	RestoreSessionPanelState(a, &Host{}, "s-only")
	if a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("唯一延迟面板未就绪前不应展开空面板，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	registerCollabContractPanel(reg, "plume.subagents", "ext:plume.subagents:subagents", "子智能体")
	if !RehydrateDeferredPluginPanels(a, &Host{}, "s-only") {
		t.Fatal("plume.subagents 就绪后应完成复水")
	}
	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 1 {
		t.Fatalf("复水后应恢复原展开态与唯一标签，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.subagents:subagents") {
		t.Fatalf("复水后激活标签应为 ext:plume.subagents:subagents，实际=%+v", act)
	}
}

func TestRehydrateDeferredPluginPanelsNormalizesInMemoryLegacyEntries(t *testing.T) {
	reg := newLegacyPanelTestRegistry(t, true)
	registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
	registerCollabContractPanel(reg, "plume.subagents", "ext:plume.subagents:subagents", "子智能体")

	browserTab := &state.PanelTab{Id: 1, Kind: state.PanelTabKind("browser"), Title: "浏览器"}
	a := &state.App{
		CurrentID: "s-mem-def",
		Panels: state.PanelHostState{
			NextPanelTabID:   1,
			PanelOpen:        false,
			PanelTabs:        []*state.PanelTab{browserTab},
			ActivePanelTabID: browserTab.Id,
			SessionPanels: map[string]*state.SessionPanelState{
				"s-mem-def": {
					Open:           false,
					Tabs:           []*state.PanelTab{browserTab},
					ActiveTabID:    browserTab.Id,
					DeferredOpen:   true,
					DeferredActive: "subagents",
					DeferredTabs: []state.SavedPanelTab{
						{Kind: "side-chat"},
						{Kind: "subagents"},
					},
				},
			},
		},
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{Plugins: reg},
		},
	}

	if !RehydrateDeferredPluginPanels(a, &Host{}, "s-mem-def") {
		t.Fatal("内存旧 DeferredTabs 应归一化并完成复水")
	}
	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 3 {
		t.Fatalf("复水后应展开并恢复 3 个标签，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	if a.Panels.PanelTabs[0].Kind != state.PanelTabKind("browser") ||
		a.Panels.PanelTabs[1].Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") ||
		a.Panels.PanelTabs[2].Kind != state.PanelTabKind("ext:plume.subagents:subagents") {
		t.Fatalf("复水后标签种类不符合预期: %+v", a.Panels.PanelTabs)
	}
	if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.subagents:subagents") {
		t.Fatalf("旧 DeferredActive=\"subagents\" 应归一化并聚焦 ext:plume.subagents:subagents，实际=%+v", act)
	}
}

func TestRestoreLegacyAndCanonicalDuplicateTabsDeduplicatesAndKeepsFocus(t *testing.T) {
	t.Run("immediate_dedupe_keeps_active_focus", func(t *testing.T) {
		reg := newLegacyPanelTestRegistry(t, false)
		registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
		a := &state.App{
			CurrentID: "s-dup-imm",
			Prefs: state.Preferences{
				PanelSessions: map[string]state.SavedPanelState{
					"s-dup-imm": {
						Open:      true,
						ActiveIdx: 2,
						Tabs: []state.SavedPanelTab{
							{Kind: string(state.PanelFiles)},
							{Kind: "side-chat"},
							{Kind: "ext:plume.side-chat:side-chat"},
						},
					},
				},
			},
			RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		}
		RestoreSessionPanelState(a, &Host{}, "s-dup-imm")
		if len(a.Panels.PanelTabs) != 2 {
			t.Fatalf("重复单实例协作面板应去重为 2 个标签，实际=%d", len(a.Panels.PanelTabs))
		}
		if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") {
			t.Fatalf("去重后仍应保留原激活标签焦点，实际=%+v", act)
		}
	})

	t.Run("deferred_dedupe_keeps_active_focus", func(t *testing.T) {
		reg := newLegacyPanelTestRegistry(t, false)
		a := &state.App{
			CurrentID: "s-dup-def",
			Prefs: state.Preferences{
				PanelSessions: map[string]state.SavedPanelState{
					"s-dup-def": {
						Open:      true,
						ActiveIdx: 2,
						Tabs: []state.SavedPanelTab{
							{Kind: string(state.PanelFiles)},
							{Kind: "side-chat"},
							{Kind: "ext:plume.side-chat:side-chat"},
						},
					},
				},
			},
			RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		}
		RestoreSessionPanelState(a, &Host{}, "s-dup-def")
		st := a.Panels.SessionPanels["s-dup-def"]
		if st == nil || len(st.DeferredTabs) != 1 || st.DeferredActive != "ext:plume.side-chat:side-chat" {
			t.Fatalf("延迟队列应去重且保留 DeferredActive，实际=%+v", st)
		}
		registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
		if !RehydrateDeferredPluginPanels(a, &Host{}, "s-dup-def") {
			t.Fatal("复水应返回 true")
		}
		if len(a.Panels.PanelTabs) != 2 {
			t.Fatalf("复水后应有 2 个标签，实际=%d", len(a.Panels.PanelTabs))
		}
		if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") {
			t.Fatalf("复水后应保持聚焦 ext:plume.side-chat:side-chat，实际=%+v", act)
		}
	})
}

func TestRestartFromLegacyPreferencesJSONDiskToDeferredRehydrate(t *testing.T) {
	dir := t.TempDir()
	oldJSON := `{
  "panelSessions": {
    "s-restart": {
      "open": true,
      "width": 480,
      "activeIdx": 1,
      "tabs": [
        {"kind": "browser", "title": "浏览器"},
        {"kind": "side-chat", "title": "侧边聊天"},
        {"kind": "subagents", "title": "子智能体"}
      ]
    }
  }
}`
	if err := stateprefs.WritePreferences(dir, []byte(oldJSON)); err != nil {
		t.Fatalf("写入旧偏好失败: %v", err)
	}
	loaded, err := stateprefs.LoadPreferences(dir)
	if err != nil {
		t.Fatalf("加载并升级偏好失败: %v", err)
	}

	reg := newLegacyPanelTestRegistry(t, true)
	a := &state.App{
		CurrentID: "s-restart",
		Prefs:     loaded,
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}

	// 重启后外部/纯契约插件尚未注册：browser 立即恢复，side-chat/subagents 进入延迟复水队列。
	RestoreSessionPanelState(a, &Host{}, "s-restart")
	if len(a.Panels.PanelTabs) != 1 || a.Panels.PanelTabs[0].Kind != state.PanelTabKind("browser") {
		t.Fatalf("重启初态应先恢复 browser，实际=%+v", a.Panels.PanelTabs)
	}
	st := a.Panels.SessionPanels["s-restart"]
	if st == nil || st.Width != 480 || len(st.DeferredTabs) != 2 {
		t.Fatalf("重启初态应保留宽度 480 与 2 个延迟协作面板，实际=%+v", st)
	}

	// 目录就绪后统一补恢复并切回原激活标签 side-chat。
	registerCollabContractPanel(reg, "plume.side-chat", "ext:plume.side-chat:side-chat", "侧边聊天")
	registerCollabContractPanel(reg, "plume.subagents", "ext:plume.subagents:subagents", "子智能体")
	if !RehydrateDeferredPluginPanels(a, &Host{}, "s-restart") {
		t.Fatal("目录就绪后应完成延迟复水")
	}
	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 3 {
		t.Fatalf("重启复水后应恢复全部 3 个面板，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") {
		t.Fatalf("重启复水后原激活标签应保持为 ext:plume.side-chat:side-chat，实际=%+v", act)
	}
}

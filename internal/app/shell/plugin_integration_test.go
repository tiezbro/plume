package shell

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	setdialog "plume/internal/app/settings/dialog"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/shell/pluginui"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

func TestAppPluginSurfaceProjectionAndAboutBrandLogo(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.settle()

	// 1. 空快照时不渲染插件停靠区，不影响原有主界面。
	if h.tester.HasText("插件 ·") {
		t.Fatalf("empty plugin surfaces must not render dock: %q", h.tester.Texts())
	}

	// 2. 注入 v2 原生轻槽位快照后，主窗口绝不再渲染旧 308px 停靠栏，而是经槽位投影与代际/修订动作校验回传。
	var gotOwner, gotGen string
	var gotEvent uischema.ActionEvent
	h.app.PluginSurfaces.SetActionCallback(func(owner, generation, _, _ string, ev uischema.ActionEvent) error {
		gotOwner = owner
		gotGen = generation
		gotEvent = ev
		return nil
	})
	h.app.PluginSurfaces.SetSurfaces([]pluginsurface.Surface{{
		Owner:      "fixture.merged",
		OwnerName:  "合并验证插件",
		Generation: "gen-merge-1",
		Revision:   3,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "card_merged",
			Title:         "插件卡片",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: "来自原生插件微内核的声明式快照"},
				{Kind: uischema.NodeButton, ID: "confirm", Label: "触发插件动作", Style: uischema.StylePrimary},
			},
		},
	}})
	h.settle()

	if h.tester.HasText("插件 · 合并验证插件") {
		t.Fatalf("legacy 308px plugin dock must no longer render in main shell: %q", h.tester.Texts())
	}
	composerSurfs := h.app.PluginSurfaces.SurfacesForSlot(uischema.SlotComposerAbove)
	if len(composerSurfs) != 1 {
		t.Fatalf("expected 1 composer_above slot surface")
	}
	if err := h.app.PluginSurfaces.SubmitActionForRevision(composerSurfs[0], "", "confirm"); err != nil {
		t.Fatalf("submit v2 plugin slot action failed: %v", err)
	}
	if gotOwner != "fixture.merged" || gotGen != "gen-merge-1" || gotEvent.DocumentID != "card_merged" || gotEvent.Revision != 3 || gotEvent.ActionID != "confirm" {
		t.Fatalf("unexpected action event: owner=%q gen=%q ev=%+v", gotOwner, gotGen, gotEvent)
	}

	// 3. 清空快照后槽位立即归零。
	h.app.PluginSurfaces.SetSurfaces(nil)
	if h.app.PluginSurfaces.HasSurfaces() {
		t.Fatal("plugin surfaces should be empty after clearing")
	}

	// 4. 打开设置「关于」页，确认 M3 品牌行与版本更新区块同时呈现。
	if setstorage.AboutBrandLogoBitmap() == nil {
		t.Fatal("expected embedded M3 brand logo bitmap to decode cleanly")
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAbout
	h.app.Signals.Notify()
	h.settle()
	for _, want := range []string{"原生 AI 工作台 · MyGo", "版本与更新"} {
		if !h.tester.HasText(want) {
			t.Fatalf("expected about page text %q in %q", want, h.tester.Texts())
		}
	}
}

func TestStewardBannerAndForbidAlwaysAllowInApprovalCard(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.settle()

	stopped := false
	h.app.stopStewardFn = func() {
		stopped = true
		h.app.AgentRuntime.Steward = state.StewardBannerState{}
		h.app.Signals.Notify()
	}
	h.app.AgentRuntime.Steward = state.StewardBannerState{
		Active:      true,
		PluginID:    "com.plume.steward",
		DisplayName: "Steward Probe",
		RelayNotice: "由「Steward Probe」代管转话（来源未经本机用户核实；已禁止「以后不再问」）",
	}
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID:          "req-steward-1",
			SessionID:   h.app.CurrentID,
			ToolName:    "bash",
			Title:       "运行命令",
			Detail:      "echo hi",
			AllowAlways: true,
			Subject:     "bash:echo",
		},
	}}
	h.app.Signals.Notify()
	h.settle()

	if !h.tester.HasText("Steward Probe") || !h.tester.HasText("停止代管") {
		t.Fatalf("Steward 代管横幅未渲染：%q", h.tester.Texts())
	}
	if _, foundAlways := h.tester.Find("总是允许"); foundAlways {
		t.Fatalf("Steward 代管期间审批卡严禁出现「总是允许」按钮：%q", h.tester.Texts())
	}
	if _, foundAlwaysAlt := h.tester.Find("以后不再问"); foundAlwaysAlt {
		t.Fatalf("Steward 代管期间审批卡严禁出现「以后不再问」按钮：%q", h.tester.Texts())
	}
	if err := h.tester.Click("停止代管"); err != nil {
		t.Fatalf("点击停止代管失败：%v", err)
	}
	h.settle()
	if !stopped || h.app.AgentRuntime.Steward.Active {
		t.Fatal("点击停止代管后应立即收回代管权并关闭横幅")
	}
	// 停止代管后，带 AllowAlways=true 的审批卡应恢复展示永久授权选项。
	if _, okAllow := h.tester.Find("总是允许"); !okAllow {
		if _, okAlt := h.tester.Find("以后不再问"); !okAlt {
			t.Fatalf("停止代管后应恢复审批卡的「总是允许/以后不再问」选项：%q", h.tester.Texts())
		}
	}

	// 后端硬门禁回归（P0-2）：即使绕过 UI 按钮直接向 resolveApproval 投递 DecisionAlwaysAllow，
	// 只要宿主处于 Steward 代管态，必须强制降级为 DecisionAllowOnce。
	respCh := make(chan agent.ApprovalDecision, 1)
	h.app.RT.Ext.IsStewardActiveFn = func() bool { return true }
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID:          "req-steward-backend",
			SessionID:   h.app.CurrentID,
			ToolName:    "bash",
			AllowAlways: true,
			Subject:     "bash:echo",
		},
		RespCh: respCh,
	}}
	chattools.ResolveApproval(&h.app.App, "req-steward-backend", agent.DecisionAlwaysAllow)
	if got := <-respCh; got != agent.DecisionAllowOnce {
		t.Fatalf("Steward 激活期后端必须将 DecisionAlwaysAllow 降级为 DecisionAllowOnce，got=%v", got)
	}

	// Steward 激活期禁止经权限选择器将权限从 ask 提升为 auto/full，仅允许降权。
	h.app.Prefs.PermissionMode = string(agent.PermissionAsk)
	h.app.MainWindow().Confirms.FullAccess = false
	h.app.settings.dialog.RequestPermissionModeChange(agent.PermissionAuto)
	if got := h.app.Prefs.ResolvedPermissionMode(); got != agent.PermissionAsk {
		t.Fatalf("Steward 激活期必须阻止提升至 PermissionAuto，got=%v", got)
	}
	h.app.settings.dialog.RequestPermissionModeChange(agent.PermissionFull)
	if h.app.MainWindow().Confirms.FullAccess || h.app.Prefs.ResolvedPermissionMode() != agent.PermissionAsk {
		t.Fatalf("Steward 激活期必须阻止请求 PermissionFull：confirm=%v mode=%v", h.app.MainWindow().Confirms.FullAccess, h.app.Prefs.ResolvedPermissionMode())
	}
	// 降权（full -> auto -> ask）仍应允许。
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)
	h.app.settings.dialog.RequestPermissionModeChange(agent.PermissionAsk)
	if got := h.app.Prefs.ResolvedPermissionMode(); got != agent.PermissionAsk {
		t.Fatalf("Steward 激活期应允许向下收紧权限为 PermissionAsk，got=%v", got)
	}
}

func TestSettingsPluginsPageAndShellEventWiring(t *testing.T) {
	h := newHarness(t)
	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.Prefs.PluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager failed: %v", err)
	}

	var evMu sync.Mutex
	var events []pluginapi.HookEvent
	recordHook := func(_ context.Context, ev pluginapi.HookEvent) error {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
		return nil
	}
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.shell-demo",
			Version:         "1.0.0",
			DisplayName:     "壳层演示插件",
			Description:     "验证设置页与壳层事件广播集成",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Capabilities: []pluginapi.CapabilityGrant{
				{Name: pluginapi.CapUIPublish, Reason: "publish native settings document"},
			},
			Events: []pluginapi.EventHook{pluginapi.EventSessionOpened, pluginapi.EventSessionClosed, pluginapi.EventSessionArchived},
			UISlots: []pluginapi.UISlotDecl{{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    "settings",
				Title: "壳层演示插件",
			}},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: "plume.shell-demo", Version: "1.0.0"})
			doc := uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotNativeSettings,
				ID:            "settings",
				Title:         "壳层演示插件",
				Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "壳层插件专属配置内容"}},
			}
			_ = srv.OnStarted(func(sCtx context.Context, host *pluginsdk.Host) {
				_ = host.PublishDocument(sCtx, 1, doc)
			})
			_ = srv.OnUIMount(func(mCtx context.Context, _ pluginapi.UIMountRequest, host *pluginsdk.Host) error {
				return host.PublishDocument(mCtx, 2, doc)
			})
			_ = srv.OnHook(string(pluginapi.EventSessionOpened), recordHook)
			_ = srv.OnHook(string(pluginapi.EventSessionClosed), recordHook)
			_ = srv.OnHook(string(pluginapi.EventSessionArchived), recordHook)
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin failed: %v", err)
	}
	unregV2 := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unregV2)
	h.applyUntil("plume.shell-demo 就绪并发布设置面", func() bool {
		return h.app.hasPluginSettings("plume.shell-demo") && h.app.PluginSurfaces.HasSlot(uischema.SlotNativeSettings)
	})

	// 1. 打开设置并切到「插件」页，验证导航项、列表、二级详情页、面包屑与 Esc 返回、热切换开关及深链直达。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	m := locales.In("zh-Hans")
	for _, want := range []string{m.SettingsNavPlugins(), "壳层演示插件", m.SettingsPluginsSectionBuiltin(), m.SettingsPluginsSectionExternal(), m.SettingsPluginsEmptyExternal()} {
		if !h.tester.HasText(want) {
			t.Fatalf("主设置插件页缺少 %q，实际文本：%q", want, h.tester.Texts())
		}
	}
	if err := h.tester.Click(m.SettingsPluginsConfigure()); err != nil {
		t.Fatalf("点击插件配置按钮失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText("壳层插件专属配置内容") || !h.tester.HasText(m.CommonBack()) {
		t.Fatalf("进入插件二级详情页后应呈现专属表单与返回按钮，实际文本：%q", h.tester.Texts())
	}
	if h.tester.HasText(m.SettingsPluginsEmptyExternal()) {
		t.Fatalf("进入插件二级详情页后不应同时展示列表分组，实际文本：%q", h.tester.Texts())
	}
	if err := h.tester.Click(m.SettingsPluginsToggleLabel("壳层演示插件")); err != nil {
		t.Fatalf("点击插件开关失败: %v", err)
	}
	h.applyUntil("设置页停用同步更新运行时与偏好", func() bool {
		return !h.app.isPluginEnabled("plume.shell-demo") && !h.app.Prefs.PluginEnabled("plume.shell-demo", true)
	})
	h.settle()
	if err := h.tester.Click(m.SettingsPluginsToggleLabel("壳层演示插件")); err != nil {
		t.Fatalf("重新启用插件失败: %v", err)
	}
	h.applyUntil("重新启用后恢复启用态与设置面", func() bool {
		return h.app.isPluginEnabled("plume.shell-demo") && h.app.PluginSurfaces.HasSlot(uischema.SlotNativeSettings)
	})
	h.settle()
	// Esc 在详情页先退回列表页，不关闭整个设置弹窗。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !h.app.Settings.SettingsOpen || !h.tester.HasText(m.SettingsPluginsEmptyExternal()) || h.tester.HasText("壳层插件专属配置内容") {
		t.Fatalf("详情页按 Esc 应先返回插件列表: open=%v texts=%q", h.app.Settings.SettingsOpen, h.tester.Texts())
	}
	// 深链 OpenPluginSettings 应直接进入目标插件二级详情页，且点击「返回」或二次 Esc 可退出。
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()
	setdialog.OpenPluginSettings(&h.app.App, &h.app.settings.dialog, "plume.shell-demo")
	h.settle()
	if !h.app.Settings.SettingsOpen || !h.tester.HasText("壳层插件专属配置内容") {
		t.Fatalf("OpenPluginSettings 深链应直达插件二级详情页: open=%v texts=%q", h.app.Settings.SettingsOpen, h.tester.Texts())
	}
	if err := h.tester.Click(m.CommonBack()); err != nil {
		t.Fatalf("深链详情页点击返回失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText(m.SettingsPluginsEmptyExternal()) {
		t.Fatalf("点击返回后应回到插件列表，实际文本：%q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("插件列表页按 Esc 应关闭设置弹窗")
	}

	// 2. 验证主壳会话打开/关闭/归档事件经 PublishLifecycle 广播到纯契约插件 OnHook。
	s1, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = append(h.app.Sessions, s1)
	h.app.sessions.OpenSession(s1.ID)
	h.app.sessions.OpenSession("")
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, s1.ID, true)
	wantKinds := []pluginapi.EventHook{
		pluginapi.EventSessionOpened,
		pluginapi.EventSessionClosed,
		pluginapi.EventSessionArchived,
	}
	h.applyUntil("等待纯契约插件收到打开/关闭/归档三类生命周期事件", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		var got []pluginapi.EventHook
		for _, ev := range events {
			if ev.SessionID == s1.ID {
				got = append(got, ev.Name)
			}
		}
		if len(got) < len(wantKinds) {
			return false
		}
		for i, wk := range wantKinds {
			if got[i] != wk {
				return false
			}
		}
		return true
	})
}

func TestExternalPluginDisablePersistsAcrossRestart(t *testing.T) {
	dataDir := t.TempDir()
	pluginDir := filepath.Join(dataDir, "local-plugins", "vendor.persist")
	if err := os.MkdirAll(filepath.Join(pluginDir, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	jsBytes := []byte("export default {};\n")
	if err := os.WriteFile(filepath.Join(pluginDir, "dist", "index.mjs"), jsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(jsBytes)
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.persist",
		Version:         "1.0.0",
		DisplayName:     "Persist Demo",
		Description:     "验证停用状态经 InitialEnabledFn 跨重启持久化",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNode,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			"any": {Path: "dist/index.mjs", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(jsBytes))},
		},
	}
	rawMan, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawMan, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	prefs := state.DefaultPreferences()
	rt1 := pluginruntime.NewWithOptions(dataDir, func(fn func()) { fn() }, func(id string) bool {
		return prefs.PluginEnabled(id, true)
	})
	defer func() { _ = rt1.Close(ctx) }()

	if err := rt1.RefreshAndSync(ctx); err != nil {
		t.Fatalf("rt1 RefreshAndSync failed: %v", err)
	}
	if err := rt1.ApproveLocalTrust(ctx, "vendor.persist", pluginruntime.LocalTrustApproveOptions{}); err != nil {
		t.Fatalf("ApproveLocalTrust failed: %v", err)
	}

	var disabledMu sync.Mutex
	var disabledIDs []string
	rt1.SetOnPluginDisabledCallback(func(id string) {
		disabledMu.Lock()
		disabledIDs = append(disabledIDs, id)
		disabledMu.Unlock()
	})
	if err := rt1.SetPluginEnabled(ctx, "vendor.persist", false); err != nil {
		t.Fatalf("SetPluginEnabled(false) failed: %v", err)
	}
	prefs.SetPluginEnabled("vendor.persist", false)

	disabledMu.Lock()
	gotDisabled := append([]string(nil), disabledIDs...)
	disabledMu.Unlock()
	if len(gotDisabled) == 0 || gotDisabled[0] != "vendor.persist" {
		t.Fatalf("停用外部插件应触发 SetOnPluginDisabledCallback，got=%v", gotDisabled)
	}
	if err := rt1.Close(ctx); err != nil {
		t.Fatalf("rt1 Close failed: %v", err)
	}

	// 模拟应用冷重启：仅凭 prefs 中的停用记录与 NewWithOptions 注入的 InitialEnabledFn，重启后仍须保持停用。
	rt2 := pluginruntime.NewWithOptions(dataDir, func(fn func()) { fn() }, func(id string) bool {
		return prefs.PluginEnabled(id, true)
	})
	defer func() { _ = rt2.Close(ctx) }()
	if err := rt2.RefreshAndSync(ctx); err != nil {
		t.Fatalf("rt2 RefreshAndSync failed: %v", err)
	}
	found := false
	for _, entry := range rt2.CatalogSnapshot() {
		if entry.ID == "vendor.persist" {
			found = true
			if entry.Status != "disabled" {
				t.Fatalf("重启后已停用外部插件必须保持 disabled，got=%q", entry.Status)
			}
		}
	}
	if !found {
		t.Fatal("重启后的目录快照中未找到 vendor.persist")
	}
}

func TestLayeredModalOcclusionForPluginUI(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{
		SessionIDFn: h.app.RT.CurrentSessionID,
	})
	t.Cleanup(h.app.pluginUIMgr.Close)

	// 1. 仅打开设置弹窗时，设置页内部 SlotSettings 不应被遮挡，主窗后台 SlotPanel 必须被遮挡。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	if h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("仅打开设置弹窗时 SlotSettings 不应被自身遮挡")
	}
	if !h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) {
		t.Fatal("打开设置弹窗时主窗后台 SlotPanel 必须被遮挡")
	}

	// 2. 设置弹窗之上再弹出二级确认框时，SlotSettings 与 SlotPanel 均须立即遮挡防穿透。
	h.app.MainWindow().Confirms.FullAccess = true
	h.app.Signals.Notify()
	h.settle()
	if !h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("设置页之上弹出确认框时 SlotSettings 必须立即被遮挡")
	}
	if !h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) {
		t.Fatal("设置页之上弹出确认框时 SlotPanel 必须保持被遮挡")
	}

	// 3. 全部关闭后恢复不遮挡。
	h.app.MainWindow().Confirms.FullAccess = false
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()
	if h.app.pluginUIMgr.IsOccludedFor(uischema.SlotSettings) || h.app.pluginUIMgr.IsOccludedFor(uischema.SlotPanel) {
		t.Fatal("关闭全部弹窗后 SlotSettings 与 SlotPanel 均应恢复可见")
	}
}

func TestStewardRespondApprovalBlocksEscalationAndDataDir(t *testing.T) {
	h := newHarness(t)
	h.app.RT.BindDispatch(func(fn func()) { fn() })
	steward := capextStewardOps{&capextHost{
		app:     h.app,
		rt:      h.app.RT,
		store:   h.store,
		dataDir: h.app.DataDir,
	}}
	ctx := context.Background()

	assertPermissionDenied := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected permission_denied error, got nil", name)
		}
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("%s: expected os.ErrPermission wrap, got %v", name, err)
		}
		var pe *pluginapi.Error
		if !errors.As(capext.MapErr(ctx, err), &pe) || pe.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("%s: expected mapped CodePermissionDenied, got %v", name, capext.MapErr(ctx, err))
		}
	}

	// 1. 提权审批（IsEscalation=true）必须硬拦返回 permission_denied，且不结清审批项。
	escCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:           "req-esc-1",
			SessionID:    "s1",
			ToolName:     "bash",
			Title:        "提权命令",
			IsEscalation: true,
		},
		RespCh: escCh,
	}}
	assertPermissionDenied("IsEscalation", steward.RespondApproval(ctx, "com.plume.steward", "s1", "req-esc-1", "allow_once"))
	if len(escCh) != 0 || len(h.app.AgentRuntime.Approvals) != 1 {
		t.Fatalf("被拦截的提权审批绝不可被结算：respLen=%d pending=%d", len(escCh), len(h.app.AgentRuntime.Approvals))
	}

	// 2. 写入 Plume DataDir 的受保护审批同样必须硬拦返回 permission_denied。
	dataCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:        "req-datadir-1",
			SessionID: "s1",
			ToolName:  "write",
			DiffPath:  filepath.Join(h.app.DataDir, "preferences.json"),
		},
		RespCh: dataCh,
	}}
	assertPermissionDenied("DataDirWrite", steward.RespondApproval(ctx, "com.plume.steward", "s1", "req-datadir-1", "allow_once"))
	if len(dataCh) != 0 || len(h.app.AgentRuntime.Approvals) != 1 {
		t.Fatalf("被拦截的 DataDir 写审批绝不可被结算：respLen=%d pending=%d", len(dataCh), len(h.app.AgentRuntime.Approvals))
	}

	// 3. 普通非受保护审批允许 allow_once 正常结算。
	okCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:        "req-normal-1",
			SessionID: "s1",
			ToolName:  "bash",
			Summary:   "echo ok",
		},
		RespCh: okCh,
	}}
	if err := steward.RespondApproval(ctx, "com.plume.steward", "s1", "req-normal-1", "allow_once"); err != nil {
		t.Fatalf("普通审批 allow_once 不应失败: %v", err)
	}
	if got := <-okCh; got != agent.DecisionAllowOnce {
		t.Fatalf("普通审批应交付 DecisionAllowOnce，got=%v", got)
	}
}

type capturedStaticRPC struct {
	pluginID string
	req      pluginapi.UIRPCRequest
}

type staticSlotTestFacade struct {
	rpcCh chan capturedStaticRPC
}

func (*staticSlotTestFacade) StagedUIAssets(string) (string, string, []pluginapi.AssetDigest, bool) {
	return "", "", nil, false
}
func (*staticSlotTestFacade) MountUI(context.Context, string, pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	return nil, "inst-static-1", nil
}
func (*staticSlotTestFacade) UnmountUI(context.Context, string, string, pluginapi.UIUnmountBody) error {
	return nil
}
func (f *staticSlotTestFacade) InvokeUIRPC(_ context.Context, pluginID, _ string, _ uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	f.rpcCh <- capturedStaticRPC{pluginID: pluginID, req: req}
	return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
}
func (*staticSlotTestFacade) InvokeCapability(context.Context, string, pluginapi.Capability, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func TestExternalUIAdapterStaticSlotRoutesToSlotInvokeRPC(t *testing.T) {
	facade := &staticSlotTestFacade{rpcCh: make(chan capturedStaticRPC, 4)}
	mgr := pluginui.NewManager(pluginui.ManagerConfig{
		Runtime:     facade,
		SessionIDFn: func() string { return "sess-static-1" },
	})
	t.Cleanup(mgr.Close)

	adapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager:  mgr,
		Surfaces: pluginsurface.NewState(nil),
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{{
				PluginID:    "vendor.static",
				DisplayName: "Static Demo",
				Generation:  "gen-1",
				Slot: pluginapi.UISlotDecl{
					Kind:  pluginapi.UISlotQuoteAction,
					ID:    "quote_btn",
					Title: "发送到静态槽位",
				},
			}}
		},
	})

	actions := adapter.SelectionActions(stateplugins.SelectionActionReq{
		SessionID:    "sess-static-1",
		SelectedText: "选中文本",
	}, locales.In("zh-Hans"))
	if len(actions) != 1 {
		t.Fatalf("期望 1 条外部选区动作，got=%d", len(actions))
	}
	actions[0].OnClick()

	select {
	case got := <-facade.rpcCh:
		if got.pluginID != "vendor.static" || got.req.Method != "slot.invoke" || got.req.SurfaceID != "quote_btn" || got.req.SessionID != "sess-static-1" {
			t.Fatalf("静态槽位未按预期走 slot.invoke RPC：got=%+v", got)
		}
		var args struct {
			SlotID   string         `json:"slotId"`
			SlotKind string         `json:"slotKind"`
			ActionID string         `json:"actionId"`
			Payload  map[string]any `json:"payload"`
		}
		if err := json.Unmarshal(got.req.Args, &args); err != nil {
			t.Fatalf("解码 slot.invoke 参数失败：%v", err)
		}
		if args.SlotID != "quote_btn" || args.SlotKind != string(pluginapi.UISlotQuoteAction) || args.ActionID != "quote" || args.Payload["text"] != "选中文本" {
			t.Fatalf("slot.invoke 参数内容不符：got=%+v", args)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待静态槽位触发 slot.invoke RPC 超时")
	}
}

func TestSettingsDetailDirectTrustEndToEndApproveAndRevoke(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.settle()

	dataDir := t.TempDir()
	pluginID := "vendor.shell-direct"
	pluginDir := filepath.Join(dataDir, "local-plugins", pluginID)
	if err := os.MkdirAll(filepath.Join(pluginDir, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	jsBytes := []byte("export default { direct: true };\n")
	if err := os.WriteFile(filepath.Join(pluginDir, "dist", "index.mjs"), jsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(jsBytes)
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              pluginID,
		Version:         "1.0.0",
		DisplayName:     "Shell Direct Demo",
		Description:     "验证设置详情页直跑授权与吊销端到端接线",
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNode,
		Execution:       pluginapi.ExecutionDirect,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			"any": {Path: "dist/index.mjs", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(jsBytes))},
		},
	}
	rawMan, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawMan, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	rt := pluginruntime.NewWithOptions(dataDir, func(fn func()) { fn() }, nil)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	if err := rt.RefreshAndSync(ctx); err != nil {
		t.Fatalf("RefreshAndSync failed: %v", err)
	}

	prevRT := h.app.pluginRT.Swap(rt)
	t.Cleanup(func() { h.app.pluginRT.Store(prevRT) })

	findEntry := func() pluginruntime.PluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == pluginID {
				return e
			}
		}
		t.Fatalf("plugin %q not found in runtime catalog", pluginID)
		return pluginruntime.PluginEntry{}
	}

	// 打开设置弹窗并直达该本地直跑插件详情页。
	m := locales.In("zh-Hans")
	setdialog.OpenPluginSettings(&h.app.App, &h.app.settings.dialog, pluginID)
	h.settle()

	if !h.tester.HasText(m.SettingsPluginsDirectTrustWarn()) || !h.tester.HasText(m.SettingsPluginsDirectTrustApprove()) {
		t.Fatalf("待授权直跑详情页应渲染警示条与授权按钮，texts=%q", h.tester.Texts())
	}

	// 1. 点击「信任并允许直跑」按钮：经 shell -> pluginruntime.ApproveLocalDirect -> Host.ApproveLocalTrust 落盘生效。
	if err := h.tester.Click(m.SettingsPluginsDirectTrustApprove()); err != nil {
		t.Fatalf("点击详情页直跑授权按钮失败：%v", err)
	}
	h.settle()

	if got := findEntry(); got.LocalTrustPending || got.Status != "enabled" || got.TrustSource != "local_fingerprint" {
		t.Fatalf("点击详情页授权直跑后宿主应切换为启用 local_fingerprint 态，got=%+v", got)
	}
	if !h.tester.HasText(m.SettingsPluginsDirectTrustRevoke()) || !h.tester.HasText(m.SettingsPluginsExecLocalDirect()) {
		t.Fatalf("授权成功后详情页应立即切换为本地直跑徽章与吊销按钮，texts=%q", h.tester.Texts())
	}

	// 2. 点击「撤销本地信任」按钮：经 shell -> pluginruntime.RevokeLocalTrust 立即吊销并退回待审。
	if err := h.tester.Click(m.SettingsPluginsDirectTrustRevoke()); err != nil {
		t.Fatalf("点击详情页撤销本地信任按钮失败：%v", err)
	}
	h.settle()

	if got := findEntry(); !got.LocalTrustPending || got.Status != "unavailable" || got.TrustSource != "" {
		t.Fatalf("点击详情页撤销信任后宿主应退回待审不可用态，got=%+v", got)
	}
	if !h.tester.HasText(m.SettingsPluginsDirectTrustApprove()) || !h.tester.HasText(m.SettingsPluginsExecDirectPending()) {
		t.Fatalf("撤销信任后详情页应恢复待授权直跑徽章与授权按钮，texts=%q", h.tester.Texts())
	}
}

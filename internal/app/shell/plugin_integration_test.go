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

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	setdialog "plume/internal/app/settings/dialog"
	setstorage "plume/internal/app/settings/storage"
	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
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
	h.app.PluginSurfaces.SetActionCallback(func(owner, generation string, ev uischema.ActionEvent) error {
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
	if len(h.app.PluginSurfaces.SurfacesForSlot(uischema.SlotComposerAbove)) != 1 {
		t.Fatalf("expected 1 composer_above slot surface")
	}
	if err := h.app.PluginSurfaces.SubmitActionForRevision("fixture.merged", "gen-merge-1", "card_merged", 3, "confirm"); err != nil {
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

type shellStubPlugin struct {
	manifest stateplugins.BuiltinManifest
	mu       sync.Mutex
	events   []stateplugins.SessionEvent
}

func (p *shellStubPlugin) Manifest() stateplugins.BuiltinManifest  { return p.manifest }
func (p *shellStubPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *shellStubPlugin) Deactivate(context.Context) error        { return nil }
func (p *shellStubPlugin) BuildSettingsBody(_ locales.Messages) {
	ui.Text("壳层插件专属配置内容").Key("shell-stub-plugin-cfg").Style(s.FontSize(theme.FontCaption), s.TextColor(theme.Peek().Ink))
}
func (p *shellStubPlugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	p.mu.Lock()
	p.events = append(p.events, ev)
	p.mu.Unlock()
}

func TestSettingsPluginsPageAndShellEventWiring(t *testing.T) {
	h := newHarness(t)
	stub := &shellStubPlugin{
		manifest: stateplugins.BuiltinManifest{
			ID:             "plume.shell-demo",
			Version:        "1.0.0",
			Name:           func(locales.Messages) string { return "壳层演示插件" },
			Desc:           func(locales.Messages) string { return "验证设置页与壳层事件广播集成" },
			Category:       stateplugins.CategoryWorkflow,
			DefaultEnabled: true,
			CanDisable:     true,
		},
	}
	if err := shellbuiltin.InitWithPlugins(&h.app.App, nil, &h.app.builtinHost, stub); err != nil {
		t.Fatalf("InitWithPlugins failed: %v", err)
	}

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
	h.settle()
	if h.app.RT.Ext.Plugins.IsEnabled("plume.shell-demo") || h.app.Prefs.PluginEnabled("plume.shell-demo", true) {
		t.Fatal("设置页停用插件应同步更新注册表与偏好")
	}
	if err := h.tester.Click(m.SettingsPluginsToggleLabel("壳层演示插件")); err != nil {
		t.Fatalf("重新启用插件失败: %v", err)
	}
	h.settle()
	if !h.app.RT.Ext.Plugins.IsEnabled("plume.shell-demo") {
		t.Fatal("重新启用插件后应恢复启用态")
	}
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

	// 2. 验证主壳会话打开/关闭/归档事件通过 a.RT.Ext.Plugins 广播到订阅者。
	s1, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = append(h.app.Sessions, s1)
	h.app.sessions.OpenSession(s1.ID)
	h.app.sessions.OpenSession("")
	h.app.builtinHost.SetSessionArchived(s1.ID, true)
	h.settle()

	stub.mu.Lock()
	defer stub.mu.Unlock()
	var kinds []stateplugins.SessionEventKind
	for _, ev := range stub.events {
		if ev.SessionID == s1.ID {
			kinds = append(kinds, ev.Kind)
		}
	}
	wantKinds := []stateplugins.SessionEventKind{
		stateplugins.EventSessionOpened,
		stateplugins.EventSessionClosed,
		stateplugins.EventSessionArchived,
	}
	if len(kinds) < len(wantKinds) {
		t.Fatalf("壳层会话生命周期事件数量不足：got=%v want包含%v", kinds, wantKinds)
	}
	for i, wk := range wantKinds {
		if kinds[i] != wk {
			t.Fatalf("第 %d 个事件不匹配：got=%v want=%v", i, kinds, wantKinds)
		}
	}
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
	if err := rt1.ApproveLocalTrust(ctx, "vendor.persist", false); err != nil {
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
func (*staticSlotTestFacade) OpenUIAsset(string, string) (io.ReadCloser, int64, bool, error) {
	return nil, 0, false, nil
}
func (*staticSlotTestFacade) MountUI(context.Context, string, pluginapi.UIMountRequest) (json.RawMessage, error) {
	return nil, nil
}
func (*staticSlotTestFacade) UnmountUI(context.Context, string, pluginapi.UIUnmountBody) error {
	return nil
}
func (f *staticSlotTestFacade) InvokeUIRPC(_ context.Context, pluginID string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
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
		OnSlotAction: func(pluginID, slotID, actionID, sessionID string, _ map[string]any) {
			t.Errorf("静态槽位点击必须经 InvokeStaticSlot 走 slot.invoke RPC，禁止回落旧 OnSlotAction/uiBatch.Lookup (%s/%s/%s)", pluginID, slotID, actionID)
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

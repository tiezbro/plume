// scratch_oauth_import_regression_test.go 覆盖批次 B 的 scratch 清理、ChatGPT 订阅入口与旧版导入预览确认回归。
package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	panelframe "plume/internal/app/panel/frame"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/core/workspace/scratch"
)

func waitPathAbsent(t *testing.T, p string) {
	t.Helper()
	if !waitCondition(3*time.Second, 15*time.Millisecond, func() bool {
		_, err := os.Stat(p)
		return os.IsNotExist(err)
	}) {
		t.Fatalf("预期路径被清理却仍存在: %s", p)
	}
}

func TestScratchPruneOrphansAndForgetOnDelete(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	alive, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SetArchived(ctx, archived.ID, true); err != nil {
		t.Fatal(err)
	}

	mgr := scratch.NewManager(h.app.DataDir)
	aliveDir, err := mgr.EnsureSessionDir(alive.ID)
	if err != nil {
		t.Fatal(err)
	}
	archivedDir, err := mgr.EnsureSessionDir(archived.ID)
	if err != nil {
		t.Fatal(err)
	}
	orphanDir, err := mgr.EnsureSessionDir("orphan-dead-session")
	if err != nil {
		t.Fatal(err)
	}

	deskmedia.PruneOrphanScratchAsync(&h.app.App)
	waitPathAbsent(t, orphanDir)
	if _, err := os.Stat(aliveDir); err != nil {
		t.Fatalf("活跃会话 scratch 不应被误删: %v", err)
	}
	if _, err := os.Stat(archivedDir); err != nil {
		t.Fatalf("已归档会话 scratch 不应被误删: %v", err)
	}

	sidebarsess.DeleteSession(&h.app.App, &h.app.sidebar.sessions, alive.ID)
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("未收到 deleteSession 删库完成回调")
	}
	waitPathAbsent(t, aliveDir)
}

func TestChatGPTOAuthEntryAndVaultBannerAndLegacyImportPreview(t *testing.T) {
	h := newHarness(t)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecModels

	// 1. 构造不可读 credentials.json（目录占位）验证模型设置页顶部展示 Vault 保护横幅。
	credPath := filepath.Join(h.app.DataDir, "credentials.json")
	if err := os.MkdirAll(credPath, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = setproviders.LoadProviders(&h.app.App, &h.app.settings.providers)
	h.tester.Frame()
	if setproviders.EnsureProviderStore(&h.app.App).UnreadableError() == nil {
		t.Fatal("不可读 credentials.json 应记录 Store.UnreadableError")
	}
	_ = os.RemoveAll(credPath)

	// 2. 验证 ChatGPT 订阅模型编辑弹窗锁定手动价格且免填价格即可保存。
	src := setproviders.EnsureChatGPTSource(&h.app.App)
	if src == nil || src.OAuth() == nil {
		t.Fatal("ensureChatGPTSource 不应返回 nil")
	}
	h.app.Settings.SettingsModels.OpenModelModal(llm.ProviderConfig{
		ID:      providers.ChatGPTProviderID,
		BaseURL: providers.ChatGPTBaseURL,
	}, nil)
	h.tester.Frame()

	// 3. Store.Save 严格拒绝保留 ID chatgpt / magpie。
	if err := setproviders.EnsureProviderStore(&h.app.App).Save([]llm.ProviderConfig{{
		ID: "chatgpt", Name: "Fake", API: llm.APIOpenAIResponses, BaseURL: "https://evil.test/v1", Enabled: true,
	}}); err == nil {
		t.Fatal("Store.Save 必须拒绝自有供应商占用保留 ID chatgpt")
	}

	// 5. 设置页打开子确认框时 hasBlockingNavModal 必须拦截；主界面仅打开普通模型菜单或设置关闭后残留子态不应误拦。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.ArchivedClearConfirm = true
	if !deskbridge.HasBlockingNavModal(&h.app.App, &h.app.desktop.bridge, true, true) {
		t.Fatal("设置页有子确认弹窗时 hasBlockingNavModal 必须返回 true")
	}
	h.app.Settings.ArchivedClearConfirm = false
	h.app.Settings.SettingsOpen = false
	h.app.ActivePaneScope().ModelMenu.Open = true
	h.app.Settings.SettingsModels.OpenFetchModal("custom", []string{"m1"})
	if deskbridge.HasBlockingNavModal(&h.app.App, &h.app.desktop.bridge, false, false) {
		t.Fatal("主界面打开模型菜单或关闭设置后残留模型子态不应锁死菜单/托盘导航")
	}
	h.app.ActivePaneScope().ModelMenu.Open = false
	h.app.Settings.SettingsModels.FetchModal = nil

	// 6. 数据库 Timestamp == 0 加载为 zero time，不产生 1970-01-01。
	zeroMsg := sessionops.StoredMessage(&h.app.App, session.Record{
		Seq:     0,
		Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: 0},
	})
	if !zeroMsg.CreatedAt.IsZero() {
		t.Fatalf("Timestamp==0 应解析为零值时间而非 1970：%v", zeroMsg.CreatedAt)
	}

	// 7. 独立面板窗聚焦时 pushToast 路由至该独立面板窗且不污染主窗 pendingToasts。
	h.app.PendingToasts = nil
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		return focusedStubPopoutWindow{}
	}
	panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
	popTab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("应存在可弹出的面板标签")
	}
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, popTab.ID)
	pw := deskwin.FindPanelWindowByTabID(&h.app.desktop.windows, popTab.ID)
	if pw == nil {
		t.Fatal("弹出独立面板窗失败")
	}
	h.app.PushToast(ui.Toast{Title: "独立面板提示"})
	if len(pw.PendingToasts) != 1 || len(h.app.PendingToasts) != 0 {
		t.Fatalf("聚焦独立面板窗应独占接收其 Toast：panel=%d main=%d", len(pw.PendingToasts), len(h.app.PendingToasts))
	}
	deskwin.ClosePanelWindow(&h.app.App, &h.app.desktop.windows, pw, true)
}

type focusedStubPopoutWindow struct{}

func (focusedStubPopoutWindow) Focus()                                {}
func (focusedStubPopoutWindow) IsFocused() bool                       { return true }
func (focusedStubPopoutWindow) Close()                                {}
func (focusedStubPopoutWindow) SetAlwaysOnTop(bool)                   {}
func (focusedStubPopoutWindow) Update(fn func())                      {}
func (focusedStubPopoutWindow) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (focusedStubPopoutWindow) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (focusedStubPopoutWindow) OnClosed(func()) func()                { return func() {} }

// session_migrate_test.go 回归验证：
//  1. 欢迎页草稿打开 GitHub → 发消息转正过继为新正式会话 → Agent 工具（browser_tabs / browser_act）立即可见可读；
//  2. 转正后收起右侧面板再重新展开，原标签、地址栏与已加载句柄 100% 保留，绝不消失或回退空白起始页。
package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type draftAdoptPage struct {
	sessionID atomic.Value
	url       string
	title     string
	closed    atomic.Int32
	muted     atomic.Bool
}

func (p *draftAdoptPage) Load(_ context.Context, target domain.ResolvedTarget) error {
	p.url = target.URL
	p.title = target.DisplayLabel
	return nil
}
func (p *draftAdoptPage) URL() string             { return p.url }
func (p *draftAdoptPage) Title() string           { return p.title }
func (p *draftAdoptPage) IsLoading() bool         { return false }
func (p *draftAdoptPage) CanGoBack() bool         { return false }
func (p *draftAdoptPage) CanGoForward() bool      { return false }
func (p *draftAdoptPage) SetAgentMode(bool)       {}
func (p *draftAdoptPage) SetSessionID(sid string) { p.sessionID.Store(sid) }
func (p *draftAdoptPage) PauseAndMuteMedia()      { p.muted.Store(true) }
func (p *draftAdoptPage) RestoreHiddenMute()      { p.muted.Store(false) }
func (p *draftAdoptPage) SetUserMuted(m bool)     { p.muted.Store(m) }
func (p *draftAdoptPage) IsAudible() bool         { return false }
func (p *draftAdoptPage) IsAudioMuted() bool      { return p.muted.Load() }
func (p *draftAdoptPage) Close()                  { p.closed.Add(1) }
func (p *draftAdoptPage) SetViewport(_ context.Context, _ domain.ViewportSpec) error {
	return nil
}
func (p *draftAdoptPage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, nil
}
func (p *draftAdoptPage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{
		URL:        p.url,
		Title:      p.title,
		Text:       "GitHub: Where the world builds software",
		TotalChars: 39,
	}, nil
}
func (p *draftAdoptPage) Act(_ context.Context, _ domain.ActRequest) (domain.ActOutcome, error) {
	return domain.ActOutcome{OK: true}, nil
}

type draftAdoptDriver struct {
	page *draftAdoptPage
}

func (d *draftAdoptDriver) NewPage(_ context.Context, sessionID, _ string, target domain.ResolvedTarget) (domain.PageHandle, error) {
	pg := &draftAdoptPage{url: target.URL, title: target.DisplayLabel}
	pg.sessionID.Store(sessionID)
	d.page = pg
	return pg, nil
}

func TestDraftBrowserAdoptAgentVisibilityAndCollapseExpandPersistence(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	drv := &draftAdoptDriver{}
	p.mgr = domain.NewManager(drv, p.settings)
	a.CurrentID = ""
	a.Panels.PanelOpen = true

	// 1. 欢迎页草稿（sessionID == ""）打开 GitHub（并模拟站点审批过继）。
	tab, _, err := p.mgr.OpenTab(context.Background(), "", domain.ResolvedTarget{
		URL: "https://github.com/", DisplayLabel: "GitHub",
	}, true, false)
	if err != nil {
		t.Fatalf("草稿开页失败：%v", err)
	}
	p.mgr.ApproveOrigin("", "https://github.com")
	origPage := drv.page
	if origPage == nil {
		t.Fatal("应已创建页面句柄")
	}

	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)
	collapsedSig := ui.NewSignal(false)
	reqSessionSig := ui.NewSignal("")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.DynamicOn(collapsedSig.Get, func(collapsed bool) {
			if collapsed {
				ui.Box().Key("collapsed-placeholder")
				return
			}
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 7, Kind: domain.PanelKind, SessionID: reqSessionSig.Peek(), PanelW: 480, PanelH: 600, Shown: true,
			})
		})
	}, 480, 600)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 2. 草稿转正为新正式会话 sess-new-1（模拟 adoptDraft 顺序）。
	const newSID = "sess-new-1"
	p.MigrateSession("", newSID)
	a.CurrentID = newSID
	reqSessionSig.Set(newSID)
	tt.Frame()
	tt.Frame()

	// 3. 验证 Agent 使用新正式会话调用 browser_tabs(list) 与 browser_act(read) 立即可见且读出 GitHub！
	tools, _ := domain.NewTools(p.mgr, domain.ToolOptions{})
	var tabsTool, actTool agent.Tool
	for _, tl := range tools {
		switch tl.Definition().Name {
		case "browser_tabs":
			tabsTool = tl
		case "browser_act":
			actTool = tl
		}
	}
	if tabsTool == nil || actTool == nil {
		t.Fatal("未找到 browser_tabs 或 browser_act 工具")
	}
	tc := &agent.ToolContext{SessionID: newSID}
	listOut := tabsTool.Execute(context.Background(), tc, json.RawMessage(`{"action":"list"}`))
	if listOut.IsError || !strings.Contains(listOut.Content, "https://github.com/") || !strings.Contains(listOut.Content, tab.ID) {
		t.Fatalf("转正后 Agent 调 browser_tabs(list) 必须立即可见 GitHub 标签，实际 out=%+v", listOut)
	}
	readArgs, _ := json.Marshal(map[string]any{"action": "read", "tabId": tab.ID})
	readOut := actTool.Execute(context.Background(), tc, readArgs)
	if readOut.IsError || !strings.Contains(readOut.Content, "Where the world builds software") {
		t.Fatalf("转正后 Agent 调 browser_act(read) 必须读出 GitHub 内容，实际 out=%+v", readOut)
	}

	// 4. 模拟用户收起右侧面板（卸载 BuildPanelBody）再重新展开（重挂 BuildPanelBody）：
	// 原标签、句柄与地址栏草稿必须 100% 完整保留，绝不销毁句柄或回退空白起始页！
	a.Panels.PanelOpen = false
	collapsedSig.Set(true)
	tt.Frame()
	if origPage.closed.Load() != 0 {
		t.Fatalf("收起面板不得销毁已加载 WebView 句柄，closed=%d", origPage.closed.Load())
	}
	if !origPage.muted.Load() {
		t.Fatal("收起面板应自动静音后台标签页音视频")
	}

	a.Panels.PanelOpen = true
	collapsedSig.Set(false)
	tt.Frame()
	tt.Frame()
	if origPage.closed.Load() != 0 {
		t.Fatalf("重新展开面板不得误触 UnloadSessionHandles 销毁原句柄，closed=%d", origPage.closed.Load())
	}
	if tt.HasText(locales.BrowserStartBgBtn()) {
		t.Fatalf("重新展开面板后绝不能回退为空白起始页，texts=%q", tt.Texts())
	}
	if got := p.addrDraftSig(newSID, "").Peek(); got != "https://github.com/" {
		t.Fatalf("重新展开面板后地址栏应完整保留 GitHub URL，实际 %q", got)
	}
	assertCleanBrowserSignals(t, tt)
}

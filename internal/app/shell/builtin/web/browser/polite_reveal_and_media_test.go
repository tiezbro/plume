// polite_reveal_and_media_test.go 回归验证：
//  1. Agent 后台打开/操作网页时绝不抢走用户正在使用的「侧边聊天」等右侧面板标签；
//  2. 用户手动关闭浏览器面板标签或折叠面板后，本轮后续 Agent 操作不再强行弹开；用户主动点击仍正常打开；
//  3. 关闭浏览器标签（CleanupPanelTab）与面板视图卸载（折叠/切 Tab/切会话）立即硬静音停媒并销毁 WebView 句柄，杜绝后台续播。
package browser

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type spyMediaPage struct {
	url            string
	title          string
	pauseMuteCalls atomic.Int32
	restoreCalls   atomic.Int32
	closeCalls     atomic.Int32
	audible        atomic.Bool
	userMuted      atomic.Bool
}

func (p *spyMediaPage) Load(_ context.Context, target domain.ResolvedTarget) error {
	p.url = target.URL
	p.title = target.DisplayLabel
	return nil
}
func (p *spyMediaPage) URL() string        { return p.url }
func (p *spyMediaPage) Title() string      { return p.title }
func (p *spyMediaPage) IsLoading() bool    { return false }
func (p *spyMediaPage) CanGoBack() bool    { return false }
func (p *spyMediaPage) CanGoForward() bool { return false }
func (p *spyMediaPage) SetAgentMode(bool)  {}
func (p *spyMediaPage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{URL: p.url, Title: p.title}, nil
}
func (p *spyMediaPage) Act(_ context.Context, _ domain.ActRequest) (domain.ActOutcome, error) {
	return domain.ActOutcome{OK: true}, nil
}
func (p *spyMediaPage) SetViewport(_ context.Context, _ domain.ViewportSpec) error { return nil }
func (p *spyMediaPage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, nil
}
func (p *spyMediaPage) Close() {
	p.pauseMuteCalls.Add(1)
	p.closeCalls.Add(1)
}
func (p *spyMediaPage) PauseAndMuteMedia()  { p.pauseMuteCalls.Add(1) }
func (p *spyMediaPage) RestoreHiddenMute()  { p.restoreCalls.Add(1) }
func (p *spyMediaPage) SetUserMuted(v bool) { p.userMuted.Store(v) }
func (p *spyMediaPage) IsAudible() bool     { return p.audible.Load() }
func (p *spyMediaPage) IsAudioMuted() bool  { return p.userMuted.Load() }

type spyMediaDriver struct {
	pages []*spyMediaPage
}

func (d *spyMediaDriver) NewPage(_ context.Context, _, _ string, target domain.ResolvedTarget) (domain.PageHandle, error) {
	pg := &spyMediaPage{url: target.URL, title: target.DisplayLabel}
	pg.audible.Store(true)
	d.pages = append(d.pages, pg)
	return pg, nil
}

func TestAgentRevealNeverStealsSideChatFocusAndRespectsDismiss(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	const sid = "sess-ui-1"

	// 1. 用户已在右侧面板打开并活跃在「侧边聊天」（自定义非开始页插件标签）。
	sideChatTab := &state.PanelTab{Id: 101, Kind: state.PanelTabKind("side_chat"), Title: "侧边聊天"}
	a.Panels.PanelOpen = true
	a.Panels.PanelTabs = []*state.PanelTab{sideChatTab}
	a.Panels.ActivePanelTabID = sideChatTab.Id
	a.Panels.NextPanelTabID = 101

	// Agent 连续触发打开网页与步进活动：绝不可抢走「侧边聊天」的 ActivePanelTabID！
	p.revealPanelForAgent(sid)
	p.revealPanelForAgent(sid)
	if a.Panels.ActivePanelTabID != sideChatTab.Id {
		t.Fatalf("Agent 操作浏览器绝不可抢走用户当前「侧边聊天」焦点：got activeTab=%d want=%d", a.Panels.ActivePanelTabID, sideChatTab.Id)
	}
	browserTab := a.FindPanelTabByKind(state.PanelTabKind(domain.PanelKind))
	if browserTab == nil {
		t.Fatalf("后台应静默追加浏览器面板标签供用户随时切换查看")
	}

	// 2. 用户关闭浏览器标签（CleanupPanelTab）并收起面板：本轮后续 Agent 操作不再强行弹开。
	p.panelTabSessions[browserTab.Id] = sid
	a.Panels.PanelOpen = false
	a.Panels.PanelTabs = nil
	a.Panels.ActivePanelTabID = 0
	p.CleanupPanelTab(browserTab.Id, domain.PanelKind)

	p.revealPanelForAgent(sid)
	if a.Panels.PanelOpen {
		t.Fatalf("用户主动关闭浏览器面板后，本轮后续 Agent 操作不得强行重新弹开面板")
	}

	// 3. 用户主动点击「查看浏览器」入口（OpenPanelForSession）：清除抑制并正常展开聚焦。
	p.OpenPanelForSession(sid)
	if !a.Panels.PanelOpen {
		t.Fatalf("用户主动调用 OpenPanelForSession 应立即展开浏览器面板")
	}
	if cur := a.ActivePanelTab(); cur == nil || cur.Kind != state.PanelTabKind(domain.PanelKind) {
		t.Fatalf("用户主动打开浏览器应激活浏览器标签，实际 %+v", cur)
	}

	// 4. 新一轮 EventTurnStarted 自动清除抑制，下一轮首次操作恢复礼貌展开。
	p.userDismissedPanel[sid] = true
	a.Panels.PanelOpen = false
	p.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnStarted, SessionID: sid})
	p.revealPanelForAgent(sid)
	if !a.Panels.PanelOpen {
		t.Fatalf("新一轮对话开始后应清除上轮关闭抑制，重新支持首次礼貌展开")
	}
}

func TestBrowserCloseAndUnmountSilenceAndDestroyMediaHandles(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	spyDrv := &spyMediaDriver{}
	p.mgr = domain.NewManager(spyDrv, p.settings)
	p.mgr.SetSessionPoolResolver(p.resolveWorkspacePool)

	const sid = "sess-ui-1"
	info, _, err := p.mgr.OpenTab(context.Background(), sid, domain.ResolvedTarget{URL: "https://video.example.com/watch", DisplayLabel: "视频页"}, true, false)
	if err != nil {
		t.Fatalf("OpenTab failed: %v", err)
	}
	if len(spyDrv.pages) != 1 {
		t.Fatalf("expected 1 media page, got %d", len(spyDrv.pages))
	}
	pg := spyDrv.pages[0]

	// 1. 测试 Chrome 风格标签页静音切换。
	if muted := p.mgr.ToggleTabAudioMute(sid, info.ID); !muted || !pg.IsAudioMuted() {
		t.Fatalf("ToggleTabAudioMute 应置为静音态：muted=%v pgMuted=%v", muted, pg.IsAudioMuted())
	}
	if muted := p.mgr.ToggleTabAudioMute(sid, info.ID); muted || pg.IsAudioMuted() {
		t.Fatalf("二次 ToggleTabAudioMute 应取消静音：muted=%v pgMuted=%v", muted, pg.IsAudioMuted())
	}

	// 2. 挂载后卸载视图（模拟折叠面板或切去其他标签页）：必须立即调用 PauseAndMuteMedia。
	mountedSig := ui.NewSignal(true)
	a.Panels.PanelOpen = true
	a.Panels.PanelTabs = []*state.PanelTab{{Id: 55, Kind: state.PanelTabKind(domain.PanelKind), Title: "Browser"}}
	a.Panels.ActivePanelTabID = 55
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Show(mountedSig.Get, func() {
				p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: 55, Kind: domain.PanelKind, SessionID: sid, PanelW: 520, PanelH: 720, Shown: true,
				})
			})
		})
	}, 520, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if pg.restoreCalls.Load() == 0 {
		t.Fatalf("可见挂载时应恢复非用户手动静音页面的音频通道")
	}

	// 模拟用户收起右侧面板导致视图卸载：必须立即静音停播。
	a.Panels.PanelOpen = false
	mountedSig.Set(false)
	tt.Frame()
	if pg.pauseMuteCalls.Load() == 0 {
		t.Fatalf("折叠/卸载浏览器视图时必须立即调用 PauseAndMuteMedia 防止后台继续放视频/音频")
	}

	// 3. 模拟点击浏览器面板标签 × 关闭（CleanupPanelTab）：必须彻底静音并销毁 WebView 句柄。
	a.Panels.PanelTabs = nil
	a.Panels.ActivePanelTabID = 0
	p.CleanupPanelTab(55, domain.PanelKind)
	if pg.closeCalls.Load() == 0 {
		t.Fatalf("关闭浏览器面板标签后必须销毁该会话全部 WebView 句柄")
	}
	for _, tab := range p.mgr.ListTabs(sid) {
		if tab.Loaded {
			t.Fatalf("CleanupPanelTab 后该会话不应再残留任何已加载 WebView 句柄：%+v", tab)
		}
	}
}

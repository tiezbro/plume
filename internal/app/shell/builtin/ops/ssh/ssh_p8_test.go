package ssh

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/tokens/theme"
)

type pipeTermConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newPipeTermConn() (*pipeTermConn, *io.PipeWriter) {
	pr, pw := io.Pipe()
	_, wDiscard := io.Pipe()
	return &pipeTermConn{r: pr, w: wDiscard}, pw
}

func (c *pipeTermConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *pipeTermConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *pipeTermConn) Close() error {
	_ = c.r.Close()
	_ = c.w.Close()
	return nil
}
func (c *pipeTermConn) Resize(int, int) error { return nil }

func TestSSHLeftHostsFilterKeepsSearchFocusAndZeroRebuildOnThemeSwitch(t *testing.T) {
	app := &state.App{
		DataDir: t.TempDir(),
		Views:   map[string]*state.SessionView{},
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	for _, h := range []domain.HostInput{
		{Name: "prod-api-01", Group: "生产", Address: "10.0.1.10", Port: 22, User: "ops", Password: "secret-1"},
		{Name: "prod-db-01", Group: "生产", Address: "10.0.1.11", Port: 22, User: "ops", Password: "secret-2"},
		{Name: "staging-web-01", Group: "预发", Address: "10.0.2.20", Port: 22, User: "dev", Password: "secret-3"},
	} {
		if _, err := plug.Store().Upsert(h); err != nil {
			t.Fatalf("upsert host %s: %v", h.Name, err)
		}
	}

	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	mounts := 0
	initPal := theme.Compute(false, theme.AccentBlue, 0.5)
	mZH := locales.In("zh-Hans")

	tester, unmount := mountSSHTestView(1280, 760, func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		mounts++
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPageSidebar(mZH, stateplugins.PageSidebarReq{
					PageID: domain.RailPageID, Width: 248, StickyBg: initPal.WindowBg,
				})
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPage(mZH, domain.RailPageID, 1032, 760)
			})
		})
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if mounts != 1 {
		t.Fatalf("expected 1 initial mount, got %d", mounts)
	}
	if !tester.HasText("prod-api-01") || !tester.HasText("staging-web-01") {
		t.Fatalf("expected all hosts rendered initially, texts=%v", tester.Texts())
	}

	// 点击并聚焦搜索框，连续输入筛选关键字，严禁踢焦或重建外层容器。
	if err := tester.Click(mZH.SshHostsSearchPlaceholder()); err != nil {
		t.Fatalf("focus host search: %v", err)
	}
	tester.Frame()
	if !plug.hostSearchEl.Valid() || !plug.hostSearchEl.Focused() {
		t.Fatal("expected host search input focused")
	}

	tester.Type("prod")
	tester.Frame()
	if !plug.hostSearchEl.Focused() {
		t.Fatal("host search input lost focus while typing 'prod'")
	}
	if !tester.HasText("prod-api-01") || !tester.HasText("prod-db-01") || tester.HasText("staging-web-01") {
		t.Fatalf("unexpected filtered hosts after 'prod': texts=%v", tester.Texts())
	}

	tester.Type("-db")
	tester.Frame()
	if !plug.hostSearchEl.Focused() {
		t.Fatal("host search input lost focus while refining query to 'prod-db'")
	}
	if !tester.HasText("prod-db-01") || tester.HasText("prod-api-01") {
		t.Fatalf("unexpected filtered hosts after 'prod-db': texts=%v", tester.Texts())
	}

	// 明暗 Oklab 渐变 + ReduceMotion 热切均零重建且搜索框焦点保持。
	darkSig.Set(true)
	tester.Advance(60 * time.Millisecond)
	tester.Advance(240 * time.Millisecond)
	reducedSig.Set(true)
	tester.Frame()

	if mounts != 1 {
		t.Fatalf("theme/reduced switch must not rebuild SSH sidebar/page: mounts=%d", mounts)
	}
	if !plug.hostSearchEl.Focused() {
		t.Fatal("host search input lost focus during theme transition")
	}

	// 语言热切 zh-Hans → en 零重建且更新顶部按钮文案。
	tester.SetLocale("en")
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("locale switch must not rebuild SSH sidebar/page: mounts=%d", mounts)
	}
	if !tester.HasText(locales.In("en").SshHostsAdd()) {
		t.Fatalf("expected English SshHostsAdd after locale switch, texts=%v", tester.Texts())
	}
	assertCleanSSHSignals(t, tester)
}

func TestSSHTerminalPaneHotThemeAndFontUpdate(t *testing.T) {
	app := &state.App{
		DataDir: t.TempDir(),
		Views:   map[string]*state.SessionView{},
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	app.Prefs.CodeFont = "Menlo"
	app.Prefs.CodeFontSize = 13

	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	conn, peerW := newPipeTermConn()
	defer peerW.Close()
	initPal := theme.Compute(false, theme.AccentBlue, 0.5)
	initTheme := buildSSHTerminalTheme(initPal)
	term, err := terminal.New(terminal.Options{
		Conn:          conn,
		Font:          terminal.Font{Family: "Menlo", Size: 13, LineHeight: 1.2},
		Theme:         initTheme,
		DarkTheme:     initTheme,
		NoExitMessage: true,
	})
	if err != nil {
		t.Fatalf("terminal.New failed: %v", err)
	}
	defer term.Close()

	tab := &sshTab{
		SessionID:      "ssh-live-hot-1",
		HostID:         "h-hot",
		Name:           "prod-hot",
		User:           "ops",
		Addr:           "10.0.0.9:22",
		Term:           term,
		termFontFamily: "Menlo",
		termFontSize:   13,
	}
	plug.tabs = []*sshTab{tab}
	plug.activeTabID = tab.SessionID

	darkSig := ui.NewSignal(false)
	mounts := 0
	var res *theme.Resolver

	tester, unmount := mountSSHTestView(1100, 720, func() {
		res = theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(res)
		mounts++
		plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1100, 720)
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if !tab.termDarkMixSet || tab.termDarkMix != 0 || tab.termFontSize != 13 {
		t.Fatalf("unexpected initial terminal state: darkSet=%v mix=%v font=%q size=%v", tab.termDarkMixSet, tab.termDarkMix, tab.termFontFamily, tab.termFontSize)
	}

	// 1. 响应式主题切换浅→深，终端原地热更新 SetTheme 而不重建根视图。
	darkSig.Set(true)
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("theme switch must not remount terminal pane: mounts=%d", mounts)
	}
	if tab.termDarkMix != 1 || tab.termBg != res.Peek().Shell {
		t.Fatalf("expected terminal theme hot-updated to dark: mix=%v bg=%v wantBg=%v", tab.termDarkMix, tab.termBg, res.Peek().Shell)
	}

	// 2. 设置域字体/字号变更触发 DomainSettings，终端原地热更新 SetFont。
	app.Prefs.CodeFont = "JetBrains Mono"
	app.Prefs.CodeFontSize = 16
	app.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("font change must not remount terminal pane: mounts=%d", mounts)
	}
	if !strings.HasPrefix(tab.termFontFamily, "JetBrains Mono") || tab.termFontSize != 16 {
		t.Fatalf("expected terminal font hot-updated to JetBrains Mono 16, got %q %v", tab.termFontFamily, tab.termFontSize)
	}

	assertCleanSSHSignals(t, tester)
}

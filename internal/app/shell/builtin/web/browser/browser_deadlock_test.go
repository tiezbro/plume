// browser_deadlock_test.go 模拟 macOS 单通道主线程调度队列（精确复现 mygo.onMain），
// 验证 #015 根因 #2（后台 OpenTab 建页 tab.creating=true 与主线程 BuildPanelBody 同步 ResolveHandle 的 AB-BA 死锁）
// 以及 LRU 卸载标签异步懒重载的先红后绿回归。
package browser

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type testMainLoop struct {
	mainGID atomic.Uint64
	tasks   chan func()
	stopCh  chan struct{}
	doneCh  chan struct{}
	once    sync.Once
}

func newTestMainLoop() *testMainLoop {
	l := &testMainLoop{
		tasks:  make(chan func(), 128),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	ready := make(chan struct{})
	go func() {
		defer close(l.doneCh)
		l.mainGID.Store(curGoroutineID())
		close(ready)
		for {
			select {
			case <-l.stopCh:
				return
			case fn := <-l.tasks:
				if fn != nil {
					fn()
				}
			}
		}
	}()
	<-ready
	return l
}

func (l *testMainLoop) Stop() {
	l.once.Do(func() { close(l.stopCh) })
	select {
	case <-l.doneCh:
	case <-time.After(time.Second):
	}
}

func (l *testMainLoop) OnMain(fn func()) bool {
	if curGoroutineID() == l.mainGID.Load() {
		fn()
		return true
	}
	done := make(chan struct{})
	wrapped := func() {
		defer close(done)
		fn()
	}
	select {
	case l.tasks <- wrapped:
	case <-l.stopCh:
		return false
	}
	select {
	case <-done:
		return true
	case <-l.stopCh:
		return false
	}
}

func (l *testMainLoop) Post(fn func()) {
	select {
	case l.tasks <- fn:
	case <-l.stopCh:
	}
}

func curGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	line := buf[:n]
	const prefix = "goroutine "
	if !bytes.HasPrefix(line, []byte(prefix)) {
		return 0
	}
	rest := line[len(prefix):]
	idx := bytes.IndexByte(rest, ' ')
	if idx <= 0 {
		return 0
	}
	id, _ := strconv.ParseUint(string(rest[:idx]), 10, 64)
	return id
}

type blockingMainDriver struct {
	loop             *testMainLoop
	beforeNewPage    func()
	newPageCallCount atomic.Int32
}

func (d *blockingMainDriver) NewPage(ctx context.Context, _ string, _ string, target domain.ResolvedTarget) (domain.PageHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.newPageCallCount.Add(1)
	if d.beforeNewPage != nil {
		d.beforeNewPage()
	}
	var h domain.PageHandle
	if !d.loop.OnMain(func() {
		h = &mainBoundFakePage{
			loop:  d.loop,
			url:   target.URL,
			title: target.DisplayLabel,
		}
	}) {
		return nil, errors.New("main loop stopped")
	}
	return h, nil
}

type mainBoundFakePage struct {
	loop    *testMainLoop
	url     string
	title   string
	loading bool
}

func (p *mainBoundFakePage) Load(_ context.Context, target domain.ResolvedTarget) error {
	p.loop.OnMain(func() {
		p.url = target.URL
		p.title = target.DisplayLabel
		p.loading = false
	})
	return nil
}
func (p *mainBoundFakePage) URL() string {
	var u string
	p.loop.OnMain(func() { u = p.url })
	return u
}
func (p *mainBoundFakePage) Title() string {
	var s string
	p.loop.OnMain(func() { s = p.title })
	return s
}
func (p *mainBoundFakePage) IsLoading() bool {
	var b bool
	p.loop.OnMain(func() { b = p.loading })
	return b
}
func (p *mainBoundFakePage) CanGoBack() bool    { return false }
func (p *mainBoundFakePage) CanGoForward() bool { return false }
func (p *mainBoundFakePage) SetAgentMode(bool)  {}
func (p *mainBoundFakePage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{URL: p.URL(), Title: p.Title(), Text: "ready", TotalChars: 5}, nil
}
func (p *mainBoundFakePage) Act(_ context.Context, _ domain.ActRequest) (domain.ActOutcome, error) {
	return domain.ActOutcome{OK: true}, nil
}
func (p *mainBoundFakePage) SetViewport(_ context.Context, _ domain.ViewportSpec) error { return nil }
func (p *mainBoundFakePage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, nil
}
func (p *mainBoundFakePage) Close() { p.loop.OnMain(func() {}) }

// TestDeadlockRootCause2_BuildPanelBodyDuringConcurrentOpenTab 复现 #015 根因 #2：
// 后台 OpenTab 已把新 tab 插入 pool.tabs 且置 tab.creating=true 后进入 driver.NewPage 等待主线程创建 WebView，
// 与此同时主线程正在执行 BuildPanelBody(Shown: true) 重绘右侧面板；
// 旧代码在 panel.go:158 同步调用 ResolveHandle(p.lifeCtx(), ...) 死等 <-tab.createDone，100% 永久死锁。
func TestDeadlockRootCause2_BuildPanelBodyDuringConcurrentOpenTab(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	loop := newTestMainLoop()
	defer loop.Stop()

	enteredNewPage := make(chan struct{}, 1)
	mainRenderStarted := make(chan struct{})
	var once sync.Once
	drv := &blockingMainDriver{
		loop: loop,
		beforeNewPage: func() {
			once.Do(func() {
				enteredNewPage <- struct{}{}
				select {
				case <-mainRenderStarted:
				case <-time.After(300 * time.Millisecond):
				}
			})
		},
	}
	p.mgr.SetDriver(drv)

	target, err := domain.ResolveTarget("http://localhost:5173/", domain.PolicyOptions{})
	if err != nil {
		t.Fatal(err)
	}

	openErrCh := make(chan error, 1)
	go func() {
		_, _, oErr := p.mgr.OpenTab(context.Background(), "sess-ui-1", target, true, true)
		openErrCh <- oErr
	}()

	select {
	case <-enteredNewPage:
	case <-time.After(time.Second):
		t.Fatal("OpenTab did not reach driver.NewPage")
	}

	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	renderDone := make(chan struct{})
	var renderedTexts string
	loop.Post(func() {
		defer close(renderDone)
		close(mainRenderStarted)
		tester := ui.NewTester(func() {
			theme.With(pal, func() {
				p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: 1, Kind: domain.PanelKind, SessionID: "sess-ui-1", PanelW: 640, PanelH: 720, Shown: true,
				})
			})
		}, 640, 720)
		tester.SetLocale("zh-Hans")
		tester.Frame()
		renderedTexts = strings.Join(tester.Texts(), " ")
		assertCleanBrowserSignals(t, tester)
	})

	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	select {
	case <-renderDone:
	case <-timeout.C:
		loop.Stop()
		t.Fatal("DEADLOCK (root cause #2): main thread BuildPanelBody blocked waiting for tab.createDone while OpenTab awaited main thread NewPage")
	}
	if !strings.Contains(renderedTexts, mZH.CommonLoading()) {
		t.Fatalf("expected graceful loading placeholder during tab creation, got texts=%q", renderedTexts)
	}
	select {
	case oErr := <-openErrCh:
		if oErr != nil {
			t.Fatalf("OpenTab failed: %v", oErr)
		}
	case <-timeout.C:
		loop.Stop()
		t.Fatal("DEADLOCK (root cause #2): OpenTab did not complete after BuildPanelBody")
	}

	// 建页完成后，主线程再渲染一帧可直接拿到活句柄且不再处于加载占位态。
	tabs := p.mgr.ListTabs("sess-ui-1")
	if len(tabs) != 1 || !tabs[0].Loaded || tabs[0].Creating {
		t.Fatalf("expected tab loaded after OpenTab completion, got %+v", tabs)
	}
}

// TestDeadlockRootCause1And2_CombinedUIAndAgentStress 并发压测全链路主线程交互 + 后台 Agent OpenTab：
// 模拟真实点击审批放行后，后台并发 OpenTab / TabInfoByID / ListTabs，
// 同时主线程高频执行 BuildPanelBody / PanelTabMeta / OpenURLInPanel / applyViewportFromUI / IsOriginApproved。
func TestDeadlockRootCause1And2_CombinedUIAndAgentStress(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	loop := newTestMainLoop()
	defer loop.Stop()

	drv := &blockingMainDriver{loop: loop}
	p.mgr.SetDriver(drv)
	p.mgr.ApproveOrigin("sess-ui-1", "http://localhost:5173")

	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	bgDone := make(chan error, 1)
	go func() {
		for i := range 6 {
			u := "http://localhost:5173/route-" + strconv.Itoa(i%3)
			target, err := domain.ResolveTarget(u, domain.PolicyOptions{})
			if err != nil {
				bgDone <- err
				return
			}
			info, _, err := p.mgr.OpenTab(context.Background(), "sess-ui-1", target, i < 2, true)
			if err != nil {
				bgDone <- err
				return
			}
			_, _ = p.mgr.TabInfoByID("sess-ui-1", info.ID)
			_ = p.mgr.ListTabs("sess-ui-1")
		}
		bgDone <- nil
	}()

	uiDone := make(chan error, 1)
	var step func(i int)
	step = func(i int) {
		if i >= 6 {
			uiDone <- nil
			return
		}
		_ = p.mgr.IsOriginApproved("sess-ui-1", "http://localhost:5173/route-0")
		_, _ = p.PanelTabMeta(1, domain.PanelKind, mZH)
		if i == 1 {
			if err := p.OpenURLInPanel("sess-ui-1", "http://localhost:5173/route-0", false); err != nil {
				uiDone <- err
				return
			}
		}
		if tabs := p.mgr.ListTabs("sess-ui-1"); len(tabs) > 0 {
			p.applyViewportFromUI("sess-ui-1", tabs[0].ID, domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.1})
		}
		tester := ui.NewTester(func() {
			theme.With(pal, func() {
				p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: 1, Kind: domain.PanelKind, SessionID: "sess-ui-1", PanelW: 640, PanelH: 720, Shown: true,
				})
			})
		}, 640, 720)
		tester.SetLocale("zh-Hans")
		tester.Frame()
		// 逐帧交错派发，使后台 OpenTab 的 OnMain 调用能与主线程渲染帧真实交替运行。
		loop.Post(func() { step(i + 1) })
	}
	loop.Post(func() { step(0) })

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	select {
	case err := <-bgDone:
		if err != nil {
			t.Fatalf("background stress failed: %v", err)
		}
	case <-deadline.C:
		loop.Stop()
		t.Fatal("DEADLOCK: background stress timed out")
	}
	select {
	case err := <-uiDone:
		if err != nil {
			t.Fatalf("UI stress failed: %v", err)
		}
	case <-deadline.C:
		loop.Stop()
		t.Fatal("DEADLOCK: UI stress timed out")
	}
}

// TestPanelLRUDormantTabAsyncReloadAndDedup 验证被 LRU 卸载的休眠标签切回时：
// 1. 主线程 BuildPanelBody 绝不阻塞，渲染优雅加载占位；
// 2. 连续多帧重绘仅派发 1 次去重后台 ResolveHandle 重载；
// 3. 后台重载完成后自动触发 uiNotif 并恢复 Loaded==true。
func TestPanelLRUDormantTabAsyncReloadAndDedup(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	loop := newTestMainLoop()
	defer loop.Stop()

	reloadEntered := make(chan struct{}, 1)
	reloadRelease := make(chan struct{})
	var gateReload atomic.Bool
	var reloadOnce sync.Once
	drv := &blockingMainDriver{
		loop: loop,
		beforeNewPage: func() {
			if !gateReload.Load() {
				return
			}
			reloadOnce.Do(func() {
				reloadEntered <- struct{}{}
				<-reloadRelease
			})
		},
	}
	p.mgr.SetDriver(drv)

	// 打开 4 个会话触发 LRU 淘汰，使 sess-A 的 WebView 句柄休眠卸载。
	for _, sid := range []string{"sess-A", "sess-B", "sess-C", "sess-D"} {
		target, _ := domain.ResolveTarget("https://"+sid+".example.com/", domain.PolicyOptions{})
		if _, _, err := p.mgr.OpenTab(context.Background(), sid, target, true, false); err != nil {
			t.Fatalf("OpenTab %s failed: %v", sid, err)
		}
	}
	tabsBefore := p.mgr.ListTabs("sess-A")
	if len(tabsBefore) != 1 || tabsBefore[0].Loaded {
		t.Fatalf("expected sess-A evicted by LRU before switch back, got %+v", tabsBefore)
	}

	callsBefore := drv.newPageCallCount.Load()
	notifBefore := p.uiNotif.Version()
	gateReload.Store(true)

	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	// 在主线程连续渲染 3 帧：均必须零阻塞返回、显示加载中占位，且仅触发 1 次去重后台重载。
	framesDone := make(chan string, 1)
	loop.Post(func() {
		tester := ui.NewTester(func() {
			theme.With(pal, func() {
				p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: 2, Kind: domain.PanelKind, SessionID: "sess-A", PanelW: 640, PanelH: 720, Shown: true,
				})
			})
		}, 640, 720)
		tester.SetLocale("zh-Hans")
		var lastTexts string
		for i := range 3 {
			if i > 0 {
				p.bumpPanel()
			}
			tester.Frame()
			lastTexts = strings.Join(tester.Texts(), " ")
			assertCleanBrowserSignals(t, tester)
		}
		framesDone <- lastTexts
	})

	select {
	case txt := <-framesDone:
		if !strings.Contains(txt, mZH.CommonLoading()) {
			t.Fatalf("expected loading placeholder while dormant tab reloads, got %q", txt)
		}
	case <-time.After(2 * time.Second):
		close(reloadRelease)
		t.Fatal("BuildPanelBody blocked on dormant LRU tab reload")
	}

	select {
	case <-reloadEntered:
	case <-time.After(time.Second):
		close(reloadRelease)
		t.Fatal("expected async background reload to invoke driver.NewPage")
	}

	close(reloadRelease)

	// 等待异步重载完成并触发 uiNotif 刷新。
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		cur := p.mgr.ListTabs("sess-A")
		if len(cur) == 1 && cur[0].Loaded && !cur[0].Creating && p.uiNotif.Version() > notifBefore {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("dormant tab did not finish async reload in time: tabs=%+v notif=%d->%d", cur, notifBefore, p.uiNotif.Version())
		}
	}
	if gotCalls := drv.newPageCallCount.Load() - callsBefore; gotCalls != 1 {
		t.Fatalf("expected deduplicated async reload to call NewPage exactly once, got %d", gotCalls)
	}
}

// TestMyGoPageAtomicLoadingAndNavStateZeroOnMain 验证 mygoPage 的 IsLoading/CanGoBack/CanGoForward
// 均为 O(1) 无锁原子读（即使 wv==nil 也零 panic 零 mygo.onMain 阻塞），且状态迁移准确。
func TestMyGoPageAtomicLoadingAndNavStateZeroOnMain(t *testing.T) {
	mp := newMyGoPage(nil, "sess-atomic", "tab-1", nil, "https://example.com", "Example", domain.PolicyOptions{})
	if mp.IsLoading() || mp.CanGoBack() || mp.CanGoForward() {
		t.Fatalf("expected initial atomic nav flags false, got loading=%v back=%v fwd=%v", mp.IsLoading(), mp.CanGoBack(), mp.CanGoForward())
	}
	mp.updateState(func(s *mygoPageState) {
		s.loading = true
		s.canGoBack = true
		s.canGoForward = true
	})
	if !mp.IsLoading() || !mp.CanGoBack() || !mp.CanGoForward() {
		t.Fatalf("expected atomic nav flags true, got loading=%v back=%v fwd=%v", mp.IsLoading(), mp.CanGoBack(), mp.CanGoForward())
	}
	mp.Close()
	if mp.IsLoading() {
		t.Fatal("Close must reset atomic loading flag to false")
	}
}

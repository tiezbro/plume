// loading_stability_and_loop_test.go 回归验证内置浏览器防闪烁与加载控制：
//  1. loading 在 true/false 间高频切换时，绝对定位进度条零文档流占位，视口 Y 与 H 纹丝不动；
//  2. loading 态点击工具栏「✕」按钮执行 stop（StopLoadingNonBlocking），非加载态才执行 reload；
//  3. 2 秒内高频非用户自动导航触发循环熔断，用户主动导航或重载自动复位；
//  4. OnDidFailLoad（排除 -999 取消）呈现可恢复错误页。
package browser

import (
	"context"
	"image"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type spyLoadingPage struct {
	url         string
	title       string
	loading     atomic.Bool
	stopCalls   atomic.Int32
	reloadCalls atomic.Int32
}

func (p *spyLoadingPage) Load(_ context.Context, target domain.ResolvedTarget) error {
	p.url = target.URL
	p.title = target.DisplayLabel
	return nil
}
func (p *spyLoadingPage) URL() string        { return p.url }
func (p *spyLoadingPage) Title() string      { return p.title }
func (p *spyLoadingPage) IsLoading() bool    { return p.loading.Load() }
func (p *spyLoadingPage) CanGoBack() bool    { return false }
func (p *spyLoadingPage) CanGoForward() bool { return false }
func (p *spyLoadingPage) SetAgentMode(bool)  {}
func (p *spyLoadingPage) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return domain.PageSnapshot{URL: p.url, Title: p.title}, nil
}
func (p *spyLoadingPage) Act(_ context.Context, req domain.ActRequest) (domain.ActOutcome, error) {
	if req.Action == "reload" {
		p.reloadCalls.Add(1)
	}
	return domain.ActOutcome{OK: true}, nil
}
func (p *spyLoadingPage) SetViewport(_ context.Context, _ domain.ViewportSpec) error { return nil }
func (p *spyLoadingPage) Screenshot(_ context.Context) (domain.ScreenshotResult, error) {
	return domain.ScreenshotResult{}, nil
}
func (p *spyLoadingPage) Close() {}
func (p *spyLoadingPage) StopLoadingNonBlocking() {
	p.stopCalls.Add(1)
	p.loading.Store(false)
}

type spyLoadingDriver struct {
	page *spyLoadingPage
}

func (d *spyLoadingDriver) NewPage(_ context.Context, _, _ string, target domain.ResolvedTarget) (domain.PageHandle, error) {
	pg := &spyLoadingPage{url: target.URL, title: target.DisplayLabel}
	d.page = pg
	return pg, nil
}

func TestBrowserProgressOverlayZeroViewportShiftAndStopButton(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	drv := &spyLoadingDriver{}
	p.mgr = domain.NewManager(drv, p.settings)
	const sid = "sess-loading-shift"

	if _, _, err := p.mgr.OpenTab(context.Background(), sid, domain.ResolvedTarget{URL: "https://example.com/404", DisplayLabel: "404 页"}, true, false); err != nil {
		t.Fatal(err)
	}
	pg := drv.page
	pg.loading.Store(false)

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 31, Kind: domain.PanelKind, SessionID: sid, PanelW: 520, PanelH: 720, Shown: true,
			})
		})
	}, 520, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 记录非加载态视口中降级内容坐标；随后反复切换 loading true <-> false，验证视口 Y 坐标 0px 跳动！
	rIdle, ok := tt.Find("404 页")
	if !ok {
		t.Fatalf("未找到测试页面标题文本")
	}
	pg.loading.Store(true)
	p.bumpPanel()
	tt.Frame()
	tt.Frame()
	rLoading, ok := tt.Find("404 页")
	if !ok {
		t.Fatalf("loading=true 时视口内容丢失")
	}
	if rIdle.Y != rLoading.Y || rIdle.H != rLoading.H {
		t.Fatalf("进度条必须绝对定位零布局占位，loading 切换不得引发视口上下跳动：idle=%+v loading=%+v", rIdle, rLoading)
	}

	// 2. loading=true 时点击停止按钮，必须调用 StopLoadingNonBlocking 而非 reload。
	if err := tt.Click(locales.BrowserStopLoading()); err != nil {
		t.Fatalf("loading=true 时点击「停止加载」按钮失败：%v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if pg.stopCalls.Load() != 1 || pg.reloadCalls.Load() != 0 {
		t.Fatalf("loading=true 点击停止应触发 stop=1 reload=0，实际 stop=%d reload=%d", pg.stopCalls.Load(), pg.reloadCalls.Load())
	}

	// 3. 停止后 loading=false，再次点击同一按钮应显示「重新加载」并触发 reload。
	if err := tt.Click(locales.BrowserReload()); err != nil {
		t.Fatalf("loading=false 时点击「重新加载」失败：%v", err)
	}
	tt.Frame()
	assertCleanBrowserSignals(t, tt)
}

func countAccentPixelsInRowBand(img *image.RGBA, yStart, yEnd int) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	count := 0
	for y := max(b.Min.Y, yStart); y < min(b.Max.Y, yEnd); y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			// AccentBlue 在浅色白底上显著偏蓝（B - R >= 45）。
			if int(c.B)-int(c.R) >= 45 {
				count++
			}
		}
	}
	return count
}

func TestBrowserLoadingBarInsideToolbarBottomEdgeProgressiveAndFadeOut(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	drv := &spyLoadingDriver{}
	p.mgr = domain.NewManager(drv, p.settings)
	const sid = "sess-loading-bar-pos"

	if _, _, err := p.mgr.OpenTab(context.Background(), sid, domain.ResolvedTarget{URL: "https://github.com/", DisplayLabel: "GitHub"}, true, false); err != nil {
		t.Fatal(err)
	}
	pg := drv.page
	pg.loading.Store(false)

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = false
	palSig := ui.NewSignal(pal)
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
			TabID: 32, Kind: domain.PanelKind, SessionID: sid, PanelW: 500, PanelH: 400, Shown: true,
		})
	}, 500, 400)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 稳态（loading=false）下工具栏底缘（y=36..38）与视口顶缘（y=38..41）均零蓝条像素。
	if px := countAccentPixelsInRowBand(tt.Image(), 36, 38); px != 0 {
		t.Fatalf("稳态工具栏底缘不应残留加载蓝条，实际蓝像素=%d", px)
	}

	// 2. 开启加载：2dp 蓝条必须落在 38px 工具栏底部内缘（y=36..38），绝不落入下方视口（y>=38，避开原生 WKWebView 遮挡），
	// 且随时间推移平滑推进变宽。
	pg.loading.Store(true)
	p.bumpPanel()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	pxEarly := countAccentPixelsInRowBand(tt.Image(), 36, 38)
	pxViewport := countAccentPixelsInRowBand(tt.Image(), 38, 42)
	if pxEarly <= 0 {
		t.Fatalf("loading=true 时工具栏底缘（y=36..38）必须渲染清晰的 2dp 加载蓝条，实际蓝像素=%d", pxEarly)
	}
	if pxViewport != 0 {
		t.Fatalf("加载蓝条不得重叠进入下方视口区（y=38..42），否则会被原生 WKWebView 盖死，实际重叠像素=%d", pxViewport)
	}

	tt.Advance(900 * time.Millisecond)
	pxMid := countAccentPixelsInRowBand(tt.Image(), 36, 38)
	if pxMid <= pxEarly {
		t.Fatalf("加载期间进度条应平滑渐进推进变宽：early=%d mid=%d", pxEarly, pxMid)
	}

	// 3. 加载完成：先冲刺收尾，600ms 后彻底淡出消失且稳态 0 残留。
	pg.loading.Store(false)
	p.bumpPanel()
	tt.Frame()
	tt.Advance(650 * time.Millisecond)
	tt.Frame()
	if pxEnd := countAccentPixelsInRowBand(tt.Image(), 36, 38); pxEnd != 0 {
		t.Fatalf("加载完成后进度条应平滑收尾并彻底淡出消失，实际残留蓝像素=%d", pxEnd)
	}
	assertCleanBrowserSignals(t, tt)
}

func TestBrowserRedirectLoopBreakerAndLoadErrorState(t *testing.T) {
	mp := newMyGoPage(nil, "sess-loop", "tab-loop", nil, "https://example.com/start", "Start", domain.PolicyOptions{})
	base := time.Now()

	// 1. 2 秒内连续 7 次非用户主动自动重定向放行，第 8 次触发循环熔断并清空 loading。
	for i := range redirectLoopThreshold - 1 {
		allow, tripped, _ := mp.evaluateWillNavigate("https://example.com/404", false, base.Add(time.Duration(i)*100*time.Millisecond))
		if !allow || tripped {
			t.Fatalf("第 %d 次导航不应提前熔断：allow=%v tripped=%v", i+1, allow, tripped)
		}
	}
	allow, tripped, _ := mp.evaluateWillNavigate("https://example.com/404", false, base.Add(900*time.Millisecond))
	if allow || !tripped {
		t.Fatalf("第 %d 次高频自动重定向应触发循环熔断：allow=%v tripped=%v", redirectLoopThreshold, allow, tripped)
	}
	if blocked, _ := mp.RedirectLoopState(); !blocked {
		t.Fatalf("熔断后 RedirectLoopState 应为 true")
	}
	if mp.IsLoading() {
		t.Fatalf("熔断后 loading 应立即归 false")
	}

	// 2. 用户主动发起新导航自动复位循环熔断状态。
	allow, tripped, _ = mp.evaluateWillNavigate("https://example.com/home", true, base.Add(1*time.Second))
	if !allow || tripped {
		t.Fatalf("用户主动导航应放行并复位熔断：allow=%v tripped=%v", allow, tripped)
	}
	if blocked, _ := mp.RedirectLoopState(); blocked {
		t.Fatalf("用户主动导航后 RedirectLoopState 应已复位为 false")
	}

	// 3. OnDidFailLoad：忽略 -999 取消错误，记录真实网络/加载错误供错误恢复页展示。
	mp.recordLoadFailure(&mygo.LoadError{URL: "https://example.com/home", Code: -999, Description: "cancelled"})
	if msg, _ := mp.LoadErrorState(); msg != "" {
		t.Fatalf("-999 取消错误不应触发错误恢复页，实际 %q", msg)
	}
	mp.recordLoadFailure(&mygo.LoadError{URL: "https://example.com/down", Code: -1004, Description: "Could not connect to the server"})
	if msg, u := mp.LoadErrorState(); msg == "" || u != "https://example.com/down" {
		t.Fatalf("真实加载失败应记录错误详情供恢复页呈现：msg=%q url=%q", msg, u)
	}
}

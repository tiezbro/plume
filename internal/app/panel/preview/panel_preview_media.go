// panel_preview_media.go 定义文件预览状态及视频（mygo/ui/video）、纯音频（mygo/audio）、多页 PDF WebView 的打开与生命周期清理。
package preview

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp3"
	_ "github.com/egoist/mygo/audio/mp4"
	_ "github.com/egoist/mygo/audio/vorbis"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func formatMediaDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func openVideoPreview(path string) (*ui.VideoPlayer, error) {
	vp, err := video.Open(path)
	if err != nil {
		return nil, err
	}
	vp.Pause()
	return vp, nil
}

func openAudioPreview(path string) (*audio.Player, *os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	p, err := audio.OpenStream(f)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return p, f, nil
}

func (a *view) tabIDForPreviewState(st *state.PreviewPanelState) int {
	if a == nil || a.panels == nil || st == nil {
		return 0
	}
	for _, tab := range a.panels.PanelTabs {
		if tab != nil && tab.Preview == st {
			return tab.Id
		}
	}
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Preview == st {
			return pw.Tab.Id
		}
	}
	for _, sp := range a.panels.SessionPanels {
		if sp == nil {
			continue
		}
		for _, tab := range sp.Tabs {
			if tab != nil && tab.Preview == st {
				return tab.Id
			}
		}
	}
	return 0
}

func (a *view) ownerSessionForPreviewState(st *state.PreviewPanelState) string {
	if st != nil {
		for _, pw := range a.panels.PanelWindows {
			if pw != nil && pw.Tab != nil && pw.Tab.Preview == st && strings.TrimSpace(pw.OwnerSessionID) != "" {
				return strings.TrimSpace(pw.OwnerSessionID)
			}
		}
		for sid, sp := range a.panels.SessionPanels {
			if sp == nil || strings.TrimSpace(sid) == "" {
				continue
			}
			for _, tab := range sp.Tabs {
				if tab != nil && tab.Preview == st {
					return strings.TrimSpace(sid)
				}
			}
		}
	}
	return a.currentID()
}

func (a *view) ensurePDFWebView(st *state.PreviewPanelState) {
	if st == nil || st.PdfWebView != nil || st.PdfWebViewFailed {
		return
	}
	factory := st.NewWebView
	if factory == nil {
		factory = a.hostBridge.NewWebView
	}
	if factory == nil {
		st.PdfWebViewFailed = true
		a.maybeStartPDFFallbackBitmap(st)
		return
	}
	wv, err := factory(mygo.WebViewOptions{
		Page: mygo.PageOptions{
			Untrusted: true,
		},
	})
	if err != nil || wv == nil {
		st.PdfWebViewFailed = true
		a.maybeStartPDFFallbackBitmap(st)
		return
	}
	page := wv.Page()
	if page == nil {
		wv.Destroy()
		st.PdfWebViewFailed = true
		a.maybeStartPDFFallbackBitmap(st)
		return
	}
	page.SetWindowOpenHandler(nil)
	sid := a.ownerSessionForPreviewState(st)
	pdfPath := st.Path
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		handlePDFWebViewNavigate(e, pdfPath, func(rawURL string) error {
			if a.host != nil && a.host.OpenURL != nil {
				win := a.currentWindow()
				return a.host.OpenURL(rawURL, sid, win != nil && win.ShiftHeld)
			}
			return mygo.Shell.OpenExternal(rawURL)
		})
	})
	if err := page.LoadFile(pdfPath); err != nil {
		wv.Destroy()
		st.PdfWebViewFailed = true
		a.maybeStartPDFFallbackBitmap(st)
		return
	}
	st.PdfWebView = wv
}

// handlePDFWebViewNavigate 对齐受限文档 WebView 安全策略：
// 仅放行 about:blank 与当前目标本地 PDF 文件自身加载/页内锚点跳转；
// 拦截一切其他导航，并仅在用户主动点击合法 http/https 外链时经 Bus.OpenURL 打开。
func handlePDFWebViewNavigate(e *mygo.NavigateEvent, targetPDFPath string, openURL func(string) error) {
	if e == nil {
		return
	}
	raw := strings.TrimSpace(e.URL)
	if raw == "" || strings.EqualFold(raw, "about:blank") {
		return
	}
	u, err := url.Parse(raw)
	if err == nil && strings.EqualFold(u.Scheme, "file") && u.Opaque == "" &&
		(u.Host == "" || strings.EqualFold(u.Host, "localhost")) &&
		sameLocalPDFPath(fileURLToLocalPath(u), targetPDFPath) {
		return
	}
	e.PreventDefault()
	if !e.UserInitiated || openURL == nil || err != nil || u.Opaque != "" {
		return
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return
	}
	_ = openURL(raw) // 外链打开失败由 Bus.OpenURL 内部或系统处理，不影响只读 PDF 预览态
}

func fileURLToLocalPath(u *url.URL) string {
	if u == nil || u.Opaque != "" || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
		return ""
	}
	p := u.Path
	if unescaped, err := url.PathUnescape(p); err == nil {
		p = unescaped
	}
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func sameLocalPDFPath(aPath, bPath string) bool {
	if strings.TrimSpace(aPath) == "" || strings.TrimSpace(bPath) == "" {
		return false
	}
	absA, errA := filepath.Abs(aPath)
	absB, errB := filepath.Abs(bPath)
	if errA != nil || errB != nil {
		return false
	}
	cleanA, cleanB := filepath.Clean(absA), filepath.Clean(absB)
	if cleanA == cleanB {
		return true
	}
	realA, errRA := filepath.EvalSymlinks(cleanA)
	realB, errRB := filepath.EvalSymlinks(cleanB)
	return errRA == nil && errRB == nil && filepath.Clean(realA) == filepath.Clean(realB)
}

func (a *view) ensureDocWebView(st *state.PreviewPanelState, rt *docPreviewRuntimeState) {
	if st == nil || rt == nil || rt.Preview == nil || st.DocWebView != nil || st.DocWebViewFailed {
		return
	}
	factory := st.NewWebView
	if factory == nil {
		factory = a.hostBridge.NewWebView
	}
	if factory == nil {
		st.DocWebViewFailed = true
		return
	}
	wv, err := factory(mygo.WebViewOptions{
		Page: mygo.PageOptions{
			Untrusted: true,
		},
	})
	if err != nil || wv == nil {
		st.DocWebViewFailed = true
		return
	}
	page := wv.Page()
	if page == nil {
		wv.Destroy()
		st.DocWebViewFailed = true
		return
	}
	page.SetWindowOpenHandler(nil)
	sid := rt.SessionID
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		handleDocWebViewNavigate(e, func(rawURL string) error {
			if a.host != nil && a.host.OpenURL != nil {
				win := a.currentWindow()
				return a.host.OpenURL(rawURL, sid, win != nil && win.ShiftHeld)
			}
			return mygo.Shell.OpenExternal(rawURL)
		})
	})
	page.LoadHTML(rt.Preview.HTML, "about:blank")
	st.DocWebView = wv
}

// handleDocWebViewNavigate 强制拦截受限静态文档 WebView 中的一切非 about:blank 导航；
// 仅在用户主动点击 http / https 外链时经统一 OpenURL 路由打开。
func handleDocWebViewNavigate(e *mygo.NavigateEvent, openURL func(string) error) {
	if e == nil {
		return
	}
	raw := strings.TrimSpace(e.URL)
	if raw == "" || strings.EqualFold(raw, "about:blank") {
		return
	}
	e.PreventDefault()
	if !e.UserInitiated || openURL == nil {
		return
	}
	u, err := url.Parse(raw)
	if err != nil {
		return
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return
	}
	_ = openURL(raw) // 外链打开失败由 Bus.OpenURL 内部或系统处理，不影响只读文档预览态
}

func (a *view) maybeStartPDFFallbackBitmap(st *state.PreviewPanelState) {
	if st == nil || st.PdfFallbackTried || st.Bitmap != nil || runtime.GOOS != "darwin" || st.SizeBytes > maxPreviewPDFBytes || st.Path == "" {
		return
	}
	st.PdfFallbackTried = true
	gen, filePath, update := st.LoadGen, st.Path, a.rt.DispatchFn()
	parentCtx := st.LoadCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go func() {
		bmp := rasterizePDFFirstPage(parentCtx, filePath)
		if bmp == nil || update == nil {
			return
		}
		update(func() {
			if st.LoadGen != gen || st.Bitmap != nil {
				return
			}
			st.Bitmap = bmp
			st.ImgW, st.ImgH = bmp.Size()
			a.signals.Notify(kit.DomainPanel)
			if a.host != nil && a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	}()
}

func rasterizePDFFirstPage(parent context.Context, pdfPath string) *ui.Bitmap {
	absPDF, err := filepath.Abs(pdfPath)
	if err != nil || absPDF == "" {
		return nil
	}
	tmpDir, err := os.MkdirTemp("", "plume-pdf-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)
	outPNG := filepath.Join(tmpDir, "page1.png")
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sips", "-s", "format", "png", "-Z", "1400", absPDF, "--out", outPNG)
	if err := cmd.Run(); err != nil {
		return nil
	}
	raw, err := os.ReadFile(outPNG)
	if err != nil || !IsImageDimensionsSafe(raw) {
		return nil
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		return nil
	}
	return bmp
}

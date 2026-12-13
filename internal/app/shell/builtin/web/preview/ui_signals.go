// ui_signals.go 提供 plume.preview 的零锁跨线程 UI 通知器与旋钮持久化 Signal 管理，
// 保障 Retained Mode 下后台/协议/WebView 事件线程安全唤醒视图，且旋钮连续交互零失焦、零 OwnedWrites。
package preview

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/preview"
	"plume/internal/ui/tokens/theme"
)

func locFn(fn func(locales.Messages) string) func() string {
	return func() string { return fn(locales.In(locales.ActiveLocale())) }
}

func locNow() locales.Messages { return locales.In(ui.Untrack(locales.ActiveLocale)) }

func cardChromeAttr(r ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
	})
}

type previewUIWatcher struct {
	id  uint64
	ctx *ui.Context
	fn  func()
}

// previewUINotifier 提供零互斥锁跨线程 UI 版本通知，通过 ui.Context.Post 安全切回主线程刷新 Retained 视图。
type previewUINotifier struct {
	rev      atomic.Uint64
	seq      atomic.Uint64
	watchers atomic.Pointer[[]previewUIWatcher]
}

func (n *previewUINotifier) Version() uint64 {
	if n == nil {
		return 0
	}
	return n.rev.Load()
}

func (n *previewUINotifier) Watch(c *ui.Context, fn func()) func() {
	if n == nil || c == nil || fn == nil {
		return func() {}
	}
	id := n.seq.Add(1)
	for {
		cur := n.watchers.Load()
		var next []previewUIWatcher
		if cur != nil {
			next = make([]previewUIWatcher, len(*cur)+1)
			copy(next, *cur)
			next[len(*cur)] = previewUIWatcher{id: id, ctx: c, fn: fn}
		} else {
			next = []previewUIWatcher{{id: id, ctx: c, fn: fn}}
		}
		if n.watchers.CompareAndSwap(cur, &next) {
			break
		}
	}
	return func() {
		for {
			cur := n.watchers.Load()
			if cur == nil || len(*cur) == 0 {
				return
			}
			next := make([]previewUIWatcher, 0, len(*cur))
			removed := false
			for _, w := range *cur {
				if w.id == id {
					removed = true
					continue
				}
				next = append(next, w)
			}
			if !removed || n.watchers.CompareAndSwap(cur, &next) {
				return
			}
		}
	}
}

func (n *previewUINotifier) Notify() {
	if n == nil {
		return
	}
	n.rev.Add(1)
	if cur := n.watchers.Load(); cur != nil {
		for _, w := range *cur {
			if w.ctx != nil && w.fn != nil {
				w.ctx.Post(w.fn)
			}
		}
	}
}

func (n *previewUINotifier) Clear() {
	if n != nil {
		n.watchers.Store(nil)
	}
}

func (p *Plugin) ensureSignals() {
	if p == nil {
		return
	}
	if p.uiRev == nil {
		p.uiRev = ui.NewSignal[uint64](0)
	}
	if p.tweakBoolSigs == nil {
		p.tweakBoolSigs = map[string]*ui.Signal[bool]{}
	}
	if p.tweakFloatSigs == nil {
		p.tweakFloatSigs = map[string]*ui.Signal[float64]{}
	}
	if p.tweakTextSigs == nil {
		p.tweakTextSigs = map[string]*ui.Signal[string]{}
	}
}

func (p *Plugin) bumpUI() {
	if p == nil || p.inBuild || p.uiRev == nil {
		return
	}
	p.uiRev.Set(ui.Untrack(p.uiRev.Get) + 1)
}

func tweakSigKey(snapID, ctrlKey string) string {
	return snapID + "\x00" + ctrlKey
}

func (p *Plugin) tweakBoolSig(snapID, ctrlKey string, initial bool) *ui.Signal[bool] {
	p.ensureSignals()
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := p.tweakBoolSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	p.tweakBoolSigs[k] = sig
	return sig
}

func (p *Plugin) tweakFloatSig(snapID, ctrlKey string, initial float64) *ui.Signal[float64] {
	p.ensureSignals()
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := p.tweakFloatSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	p.tweakFloatSigs[k] = sig
	return sig
}

func (p *Plugin) tweakTextSig(snapID, ctrlKey string, initial string) *ui.Signal[string] {
	p.ensureSignals()
	k := tweakSigKey(snapID, ctrlKey)
	if sig, ok := p.tweakTextSigs[k]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	p.tweakTextSigs[k] = sig
	return sig
}

// syncTweakSignalsOnEvent 仅由用户点击重置等事件回调调用，把持久化旋钮信号同步到目标值，严禁在渲染期调用。
func (p *Plugin) syncTweakSignalsOnEvent(snap domain.Snapshot) {
	if p == nil || snap.Tweak == nil {
		return
	}
	for _, g := range snap.Tweak.Groups {
		for _, ct := range g.Controls {
			k := tweakSigKey(snap.ID, ct.Key)
			switch ct.Type {
			case domain.TweakToggle:
				if sig, ok := p.tweakBoolSigs[k]; ok {
					v, _ := ct.Value.(bool)
					sig.Set(v)
				}
			case domain.TweakSlider, domain.TweakNumber:
				if sig, ok := p.tweakFloatSigs[k]; ok {
					sig.Set(toFloat64(ct.Value, ct.Min))
				}
			case domain.TweakSelect, domain.TweakColor, domain.TweakText:
				if sig, ok := p.tweakTextSigs[k]; ok {
					v := ""
					if ct.Value != nil {
						v = fmt.Sprint(ct.Value)
					}
					sig.Set(v)
				}
			}
		}
	}
}

func (p *Plugin) clearTweakSignalsForSnapshots(ids ...string) {
	if p == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		prefix := id + "\x00"
		for k := range p.tweakBoolSigs {
			if strings.HasPrefix(k, prefix) {
				delete(p.tweakBoolSigs, k)
			}
		}
		for k := range p.tweakFloatSigs {
			if strings.HasPrefix(k, prefix) {
				delete(p.tweakFloatSigs, k)
			}
		}
		for k := range p.tweakTextSigs {
			if strings.HasPrefix(k, prefix) {
				delete(p.tweakTextSigs, k)
			}
		}
	}
}

// resolveChatWebViewTarget 解析对话流交互卡片所属窗口的弹出态、WindowID 与 WebView 工厂；
// 优先采用 req.NewWebView，缺省时依次检查 a.WindowPopout() 与当前 WindowScope.RenderPane + a.Panels.SessionWindows 兜底。
func resolveChatWebViewTarget(a *state.App, req stateplugins.ToolCardReq) (popout bool, windowID string, factory func(mygo.WebViewOptions) *mygo.WebView) {
	popout = req.Popout
	windowID = strings.TrimSpace(req.WindowID)
	factory = req.NewWebView
	if factory == nil && a != nil {
		sw := a.WindowPopout()
		if sw == nil {
			if rp := a.CurrentWindow().RenderPane; rp != nil && rp.IsPopout() {
				sw = a.Panels.SessionWindows[strings.TrimSpace(rp.SessionID)]
			}
		}
		if sw != nil && sw.Win != nil {
			sid := strings.TrimSpace(sw.SessionID)
			popout = true
			if windowID == "" && sid != "" {
				windowID = "session-popout:" + sid
			}
			switch w := any(sw.Win).(type) {
			case interface {
				NewWebView(mygo.WebViewOptions) *mygo.WebView
			}:
				factory = w.NewWebView
			case interface {
				NewWebView(mygo.WebViewOptions) (*mygo.WebView, error)
			}:
				factory = func(opts mygo.WebViewOptions) *mygo.WebView {
					wv, err := w.NewWebView(opts)
					if err != nil {
						return nil
					}
					return wv
				}
			}
		}
	}
	return popout, windowID, factory
}

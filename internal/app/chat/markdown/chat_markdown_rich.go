// chat_markdown_rich.go 装配对话与文档预览的离线数学公式（KaTeX/LaTeX）、Mermaid 图表与 ```ui 原生界面块渲染。
package markdown

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/markdown/diagram"
	"plume/internal/ui/engines/nativeui"
	"plume/internal/ui/tokens/theme"
)

// bindRichMarkdownOptions 启用 ExtDollarMath 并注册行内/块级公式、Mermaid 图表与 ```ui 原生界面块渲染回调。
// 全部按值捕获上下文参数，杜绝同窗格多条消息共享可变绑定导致的串号。
func (a *view) bindRichMarkdownOptions(
	opts *markdown.Options,
	pal ui.Reader[theme.Palette],
	cwd, sessionID, paneID string,
	childMode bool,
	msgID int,
	kind OptionKind,
	allowNativeUI bool,
) {
	_ = cwd
	if pal == nil {
		pal = theme.Reader()
	}
	opts.Extensions = parser.Default | parser.ExtDollarMath
	opts.InlineMath = func(tex string, size float32) (markdown.InlineObject, bool) {
		// 对齐 Electron markdown.css .markdown .katex { font-size: 1.06em }，行内与块级公式统一 1.06 倍。
		scaled := size * 1.06
		res, err := diagram.RenderMath(tex, false, scaled)
		if err != nil || res.SVG == nil {
			return markdown.InlineObject{}, false
		}
		rawSVG, fallbackSVG := res.RawSVG, res.SVG
		_ = coloredInlineMathSVG(tex, rawSVG, fallbackSVG, scaled, inlineMathTargetColor(pal.Peek(), kind))
		return markdown.InlineObject{
			Width:  res.Width,
			Height: res.Ascent,
			Depth:  res.Descent,
			Draw: func(painter *ui.Painter, r ui.Rect) {
				// 必须走 Painter.Image（drawSVG 管线）而非 Painter.Icon：
				// MyGo 的 drawIcon 经 text.System.Mask 持锁后再调 svgFonts.Shape 会死锁含 <text> 的 SVG；
				// 绘制前按当前 Palette（含 DarkMix 插值）替换 currentColor 并走量化 LRU 缓存，确保深色与过渡态可读。
				svg := coloredInlineMathSVG(tex, rawSVG, fallbackSVG, scaled, inlineMathTargetColor(pal.Peek(), kind))
				painter.Image(svg, r, ui.Contain)
			},
		}, true
	}
	opts.Math = func(tex string) { a.buildDisplayMathBlock(tex, pal, kind) }
	if opts.Code == nil {
		opts.Code = map[string]func(cb *markdown.CodeBlockView){}
	}
	opts.Code["mermaid"] = func(cb *markdown.CodeBlockView) {
		a.buildMermaidBlock(cb, pal, msgID, sessionID, paneID)
	}
	if allowNativeUI {
		opts.Code["ui"] = func(cb *markdown.CodeBlockView) {
			a.buildNativeUIBlock(cb, pal, msgID, sessionID, paneID, childMode, kind)
		}
	} else {
		delete(opts.Code, "ui")
	}
}

type mermaidBlockKey struct {
	code      string
	pluginRev uint64
	darkMixQ  uint8
	card      s.Color
	ink       s.Color
	accent    s.Color
	line      s.Color
}

func (a *view) buildMermaidBlock(cb *markdown.CodeBlockView, pal ui.Reader[theme.Palette], msgID int, sessionID, paneID string) {
	if pal == nil {
		pal = theme.Reader()
	}
	srcLine := cb.SourceLine()
	ui.DynamicOn(cb.Open, func(open bool) {
		if open {
			// 流式未闭合时保持普通代码块，不读 cb.Code() 避免每 token 销毁重建。
			a.renderPlainCodeBlock(cb, msgID, sessionID, paneID)
			return
		}
		keyMemo := ui.NewMemo(func() mermaidBlockKey {
			cur := pal.Get()
			return mermaidBlockKey{
				code:      cb.Code(),
				pluginRev: a.app.Signals.Watch(kit.DomainPlugins),
				darkMixQ:  uint8(cur.DarkMix*4 + 0.5),
				card:      cur.Card,
				ink:       cur.Ink,
				accent:    cur.Accent,
				line:      cur.Line,
			}
		})
		ui.DynamicOn(keyMemo.Get, func(mk mermaidBlockKey) {
			curP := pal.Peek()
			if a.renderPluginCodeBlock(cb, msgID, sessionID, paneID, strings.TrimSuffix(mk.code, "\n")) {
				return
			}
			res, err := diagram.RenderMermaid(mk.code, curP)
			if err != nil || res.SVG == nil {
				a.renderPlainCodeBlock(cb, msgID, sessionID, paneID)
				return
			}
			boxKey := fmt.Sprintf("mermaid-%s-%d-%d", paneID, msgID, srcLine)
			ui.Column().Key(boxKey).Style(s.Width(s.Fill), s.Margin(theme.Space12, 0)).Children(func() {
				buildCenteredHScroll(boxKey+"-sc", 0, 0, 0, func() {
					ui.Image(res.SVG).Fit(ui.Contain).Style(s.Width(res.Width), s.Height(res.Height), s.NoShrink(true))
				})
			})
		})
	})
}

type nativeUIBlockKey struct {
	enabled, interactive, loaded bool
	persistKey, code, locale     string
}

func (a *view) buildNativeUIBlock(
	cb *markdown.CodeBlockView,
	pal ui.Reader[theme.Palette],
	msgID int,
	sessionID, paneID string,
	childMode bool,
	kind OptionKind,
) {
	if pal == nil {
		pal = theme.Reader()
	}
	srcLine := cb.SourceLine()
	c := ui.Current()
	readLocale := func() string {
		if cur := activeUICtx(c); cur != nil {
			return cur.Locale()
		}
		return ""
	}
	resolveSubsession := func(resolvedSID string) bool {
		if childMode {
			return true
		}
		if resolvedSID != "" {
			if sum, ok := a.app.FindSession(resolvedSID); ok && (sum.IsSubsession() || sum.IsChild()) {
				return true
			}
		}
		return false
	}

	ui.DynamicOn(cb.Open, func(open bool) {
		if open {
			openMemo := ui.NewMemo(func() struct {
				enabled bool
				locale  string
			} {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				return struct {
					enabled bool
					locale  string
				}{enabled: a.app.NativeUIEnabled() && kind != KindThinking, locale: readLocale()}
			})
			ui.DynamicOn(openMemo.Get, func(okState struct {
				enabled bool
				locale  string
			}) {
				sv := a.resolveSessionView(sessionID)
				resolvedSID := strings.TrimSpace(sessionID)
				if sv != nil && sv.Id != "" {
					resolvedSID = sv.Id
				}
				if okState.enabled && kind == KindReply && !resolveSubsession(resolvedSID) {
					renderKey := fmt.Sprintf("nui-%s-%d-%d", paneID, msgID, srcLine)
					if sv != nil {
						renderKey = fmt.Sprintf("nui-%s-%s-%d-%d", paneID, sv.UiKey(), msgID, srcLine)
					}
					nativeui.RenderStreamingPlaceholder(renderKey, nativeUILabelsFor(locales.In(okState.locale)), a.app.ReduceMotion())
					return
				}
				a.renderPlainCodeBlock(cb, msgID, sessionID, paneID)
			})
			return
		}

		// 已闭合块：一旦消息完成、落库序号就绪且会话持久化状态已加载，即停止订阅全局 DomainChat，
		// 彻底杜绝后续新消息流式输出销毁重建旧消息的交互表单与下拉框。
		keyMemo := ui.NewMemo(func() nativeUIBlockKey {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			enabled := a.app.NativeUIEnabled() && kind != KindThinking
			if !enabled {
				return nativeUIBlockKey{enabled: false}
			}
			sv := a.resolveSessionView(sessionID)
			ownerMsg := findOwnerMessage(sv, msgID)
			needStoreLoad := sv != nil && !sv.NativeUI.Loaded && a.app.RT != nil && a.app.RT.Data != nil && a.app.RT.Data.Store != nil
			if ownerMsg == nil || !ownerMsg.Done || (ownerMsg.Seq < 0 && msgID > 0) || needStoreLoad {
				_ = a.app.Signals.Watch(kit.DomainChat)
				sv = a.resolveSessionView(sessionID)
				ownerMsg = findOwnerMessage(sv, msgID)
			}
			resolvedSID := strings.TrimSpace(sessionID)
			if sv != nil && sv.Id != "" {
				resolvedSID = sv.Id
			}
			isSubsession := resolveSubsession(resolvedSID)
			persistKey := fmt.Sprintf("msg:%d:idx:%d", msgID, srcLine)
			if ownerMsg != nil && ownerMsg.Seq >= 0 {
				persistKey = fmt.Sprintf("seq:%d:idx:%d", ownerMsg.Seq, srcLine)
			}
			interactive := kind == KindReply && !isSubsession &&
				ownerMsg != nil && !ownerMsg.Mine && ownerMsg.Done && !ownerMsg.Stopped && ownerMsg.Failed == ""
			loaded := sv != nil && sv.NativeUI.Loaded
			return nativeUIBlockKey{
				enabled:     true,
				interactive: interactive,
				persistKey:  persistKey,
				loaded:      loaded,
				code:        cb.Code(),
				locale:      readLocale(),
			}
		})

		ui.DynamicOn(keyMemo.Get, func(nk nativeUIBlockKey) {
			if !nk.enabled {
				a.renderPlainCodeBlock(cb, msgID, sessionID, paneID)
				return
			}
			sv := a.resolveSessionView(sessionID)
			resolvedSID := strings.TrimSpace(sessionID)
			if sv != nil && sv.Id != "" {
				resolvedSID = sv.Id
			}
			isSubsession := resolveSubsession(resolvedSID)
			a.ensureSessionNativeUIStatesLoaded(sv, resolvedSID)

			msgPersistKey := fmt.Sprintf("msg:%d:idx:%d", msgID, srcLine)
			if nk.persistKey != msgPersistKey && sv != nil && sv.NativeUI.Live != nil && msgID > 0 {
				if prev, ok := sv.NativeUI.Live[msgPersistKey]; ok {
					if _, exists := sv.NativeUI.Live[nk.persistKey]; !exists {
						sv.NativeUI.Live[nk.persistKey] = prev
					}
					delete(sv.NativeUI.Live, msgPersistKey)
				}
			}
			diagKey := nk.persistKey
			if msgID > 0 {
				diagKey = msgPersistKey
			}
			renderKey := fmt.Sprintf("nui-%s-%d-%d", paneID, msgID, srcLine)
			if sv != nil {
				renderKey = fmt.Sprintf("nui-%s-%s-%d-%d", paneID, sv.UiKey(), msgID, srcLine)
			}
			blockState := resolveBlockState(sv, nk.persistKey)
			opts := nativeui.RenderOptions{
				Key:           renderKey,
				PaneKey:       a.resolveNativeUIPaneKey(paneID),
				Interactive:   func() bool { return nk.interactive },
				ReducedMotion: a.app.ReduceMotion(),
				Labels:        nativeUILabelsFor(locales.In(nk.locale)),
				OnStateChange: func(raw json.RawMessage) {
					if sv != nil {
						if sv.NativeUI.Raw == nil {
							sv.NativeUI.Raw = map[string]json.RawMessage{}
						}
						sv.NativeUI.Raw[nk.persistKey] = append(json.RawMessage(nil), raw...)
					}
					if resolvedSID != "" && a.host.SaveNativeUIState != nil {
						a.host.SaveNativeUIState(resolvedSID, nk.persistKey, raw)
					}
				},
				OnSend: func(displayText, modelText string) bool {
					if !nk.interactive || a.host.SendNativeUIMessage == nil {
						return false
					}
					return a.host.SendNativeUIMessage(resolvedSID, nk.persistKey, displayText, modelText)
				},
			}
			if diag, err := nativeui.Render(nk.code, blockState, opts); err != nil {
				if diag != nil && kind == KindReply && !isSubsession && resolvedSID != "" && a.host.RecordNativeUIDiagnostic != nil {
					a.host.RecordNativeUIDiagnostic(resolvedSID, diagKey, diag.Message)
				}
				a.renderPlainCodeBlock(cb, msgID, sessionID, paneID)
			}
		})
	})
}

func (a *view) resolveNativeUIPaneKey(paneID string) string {
	if k := strings.TrimSpace(paneID); k != "" {
		return k
	}
	if rp := a.app.CurrentWindow().RenderPane; rp != nil && rp.IsPopout() {
		return "popout:" + rp.SessionID
	}
	if wp := a.app.WindowPopoutPane(); wp != nil {
		return wp.ID
	}
	return "primary"
}

func nativeUILabelsFor(m locales.Messages) nativeui.Labels {
	return nativeui.Labels{
		Streaming:   m.RichUiStreaming(),
		Sent:        m.RichUiSent(),
		Send:        m.RichUiSend(),
		EmptyTable:  m.RichUiEmptyTable(),
		SelectEmpty: m.RichUiSelectPlaceholder(),
		On:          m.RichUiOn(),
		Off:         m.RichUiOff(),
	}
}

func resolveBlockState(view *state.SessionView, persistKey string) *nativeui.BlockState {
	if view == nil {
		return nativeui.NewBlockState()
	}
	if view.NativeUI.Live == nil {
		view.NativeUI.Live = map[string]*nativeui.BlockState{}
	}
	if existing := view.NativeUI.Live[persistKey]; existing != nil {
		return existing
	}
	var st *nativeui.BlockState
	if raw, ok := view.NativeUI.Raw[persistKey]; ok && len(raw) > 0 {
		st = nativeui.UnmarshalState(raw)
	} else {
		st = nativeui.NewBlockState()
	}
	view.NativeUI.Live[persistKey] = st
	return st
}

func (a *view) ensureSessionNativeUIStatesLoaded(view *state.SessionView, sessionID string) {
	if view == nil || sessionID == "" || view.NativeUI.Loaded || view.NativeUI.Loading || a.app.RT == nil || a.app.RT.Data == nil || a.app.RT.Data.Store == nil {
		return
	}
	view.NativeUI.Loading = true
	rt, store, lifeCtx := a.app.RT, a.app.RT.Data.Store, a.app.RT.LifeCtx
	if lifeCtx == nil {
		lifeCtx = context.Background()
	}
	update := rt.DispatchFn()
	applyLoaded := func(loaded map[string]json.RawMessage, err error, notify bool) {
		view.NativeUI.Loading, view.NativeUI.Loaded = false, true
		if err != nil || len(loaded) == 0 {
			return
		}
		if view.NativeUI.Raw == nil {
			view.NativeUI.Raw = map[string]json.RawMessage{}
		}
		for k, raw := range loaded {
			if _, exists := view.NativeUI.Raw[k]; !exists {
				view.NativeUI.Raw[k] = raw
			}
			if cur := view.NativeUI.Live[k]; cur != nil && !cur.Dirty {
				view.NativeUI.Live[k] = nativeui.UnmarshalState(raw)
			}
		}
		if notify {
			a.app.Signals.Notify(kit.DomainChat)
		}
	}
	if update == nil {
		loaded, err := store.LoadNativeUIStates(lifeCtx, sessionID)
		applyLoaded(loaded, err, false)
		return
	}
	rt.Spawn(func() {
		loaded, err := store.LoadNativeUIStates(lifeCtx, sessionID)
		update(func() { applyLoaded(loaded, err, true) })
	})
}

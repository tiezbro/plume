// native_web_surface.go 实现通用宿主原生视图 web_surface（按 Mode 与 Slot 渲染，零具体 PluginID 硬编码），
// 承载预览卡片/面板与多标签受控浏览器交互、实时调参、跨源审批条与移窗 MountSeq 同步防旧回调写回。
package pluginui

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// WebSurfaceDeps 为 web_surface 通用宿主原生渲染器注入受控宿主能力回调（零 *state.App、零互斥锁、零插件硬编码）。
type WebSurfaceDeps struct {
	SyncMount func(pluginID, surfaceID string, isPanel bool, minMountSeq uint64,
		windowID string, popout bool, newWV func(mygo.WebViewOptions) *mygo.WebView) (mountSeq uint64, changed bool)
	LiveWebView     func(mode, pluginID, sessionID, resourceID, surfaceID string, mountSeq uint64) *mygo.WebView
	PosterBitmap    func(pluginID, snapshotID string) *ui.Bitmap
	MarkUserGesture func(pluginID, snapshotID string)
	SetMounted      func(mode, pluginID, sessionID, resourceID string, mounted bool)
	IsAppBlurred    func() bool
	OpenSettings    func(section string)
}

// RegisterWebSurfaceNativeView 向 UISlotPanel 与 UISlotToolCard 注册通用 NativeViewWebSurface 渲染器。
func RegisterWebSurfaceNativeView(m *Manager, deps WebSurfaceDeps) {
	for _, sl := range [2]pluginapi.UISlotKind{pluginapi.UISlotPanel, pluginapi.UISlotToolCard} {
		if m != nil {
			m.RegisterNativeView(NativeViewKey{Slot: sl, Kind: pluginapi.NativeViewWebSurface}, func(c NativeViewContext) { renderNativeWebSurface(deps, c) })
		}
	}
}

type webSurfaceVM struct {
	h                                                      richAsyncHost
	deps                                                   WebSurfaceDeps
	r                                                      ui.Reader[theme.Palette]
	ink, muted, accent, line, shell, side                  func() s.Color
	kp, lastErr, lastURL, initRes                          string
	isPanel, unmount, vpOpen, curBlur, crashed, tweakReset bool
	curWV                                                  *mygo.WebView
	curPoster                                              *ui.Bitmap
	rev                                                    *ui.Signal[uint64]
	addr                                                   *ui.Signal[string]
	st                                                     pluginapi.WebSurfaceStateResponse
	tweakVals                                              map[string]any
	mountSeq, stateGen, paySeq, tweakGen                   uint64
	activeMountSeq                                         atomic.Uint64
}

func renderNativeWebSurface(deps WebSurfaceDeps, nvCtx NativeViewContext) {
	r := theme.Reader()
	c := func(fn func(theme.Palette) s.Color) func() s.Color { return theme.ColorOf(r, fn) }
	ink, muted := c(func(p theme.Palette) s.Color { return p.Ink }), c(func(p theme.Palette) s.Color { return p.InkMuted })
	accent, line := c(func(p theme.Palette) s.Color { return p.Accent }), c(func(p theme.Palette) s.Color { return p.LineSoft })
	shell, side := c(func(p theme.Palette) s.Color { return p.Shell }), c(func(p theme.Palette) s.Color { return p.Sidebar })
	kp := "nws-" + sanitizeSurfaceSegment(nvCtx.SurfaceID)
	if nvCtx.Slot == pluginapi.UISlotToolCard && nvCtx.Pending && !nvCtx.Done { // 流式生成期仅渲染静态占位，不拉起 WebView。
		barRow(kp+"-draft", 34, func() { microText(locales.PreviewWebDraftBadge, muted) }, s.BorderWidth(1), wsCardChrome(r))
		return
	}
	var det struct{ Mode, ResourceID, SnapshotID, ActiveID string }
	_ = json.Unmarshal(nvCtx.InitialContext, &det)
	_ = json.Unmarshal(nvCtx.Details, &det)
	initRes := firstNonEmptyStr(det.ResourceID, det.SnapshotID, det.ActiveID)
	vm := &webSurfaceVM{
		h: newRichAsyncHost(RichSurfaceDeps{OpenSettings: deps.OpenSettings}, nvCtx), deps: deps, r: r, kp: kp, isPanel: nvCtx.Slot == pluginapi.UISlotPanel, initRes: initRes,
		ink: ink, muted: muted, accent: accent, line: line, shell: shell, side: side, rev: ui.NewSignal(uint64(0)), addr: ui.NewSignal(""),
		tweakVals: map[string]any{}, st: pluginapi.WebSurfaceStateResponse{Mode: det.Mode, ActiveID: initRes},
	}
	ui.OnCleanup(func() {
		vm.unmount = true
		vm.activeMountSeq.Store(0) // 卸载归零 activeMountSeq，阻断在途旧回调与宿主副作用。
	})
	vm.syncMount(true)
	vm.loadState()
	if vm.h.mgr != nil {
		vm.paySeq = vm.h.mgr.NativeViewPayloadSeq(nvCtx.SurfaceID)
		ui.OnCleanup(vm.h.mgr.watchUI(vm.h.c, func() {
			vm.syncMount(false)
			if raw, seq, ok := vm.h.mgr.NativeViewPayload(nvCtx.SurfaceID); ok && seq != 0 && seq != vm.paySeq {
				vm.paySeq = seq
				vm.applyPublish(raw)
			}
		}))
	}
	ui.Watch(func() [2]bool {
		hid, act := vm.h.c.WindowHidden().Get(), vm.h.c.WindowActive().Get()
		vis := (!vm.isPanel || nvCtx.Shown) && !hid
		return [2]bool{vis, vis && act}
	}, func(cur, _ [2]bool) { vm.postSyncMount(vm.mountSeq, cur[0], cur[1] && vm.isFocused()) })
	ui.DynamicOn(func() string { return revRead(vm.rev, &vm.st.Mode) }, func(mode string) {
		if mode == "preview" {
			vm.renderPreview(vm.isPanel)
		} else if mode == "browser" {
			vm.renderBrowser()
		} else {
			ui.DynamicOn(vm.rev.Get, func(_ uint64) {
				if wv := vm.liveWV("generic", vm.resID()); wv != nil {
					vm.bindMounted("generic", vm.resID())
					ui.WebView(wv).Key(vm.kp + "-generic-wv").Style(termFillAttrs...)
				} else {
					fb := firstNonEmptyStr(vm.lastErr, vm.st.Notice)
					microText(func() string { return firstNonEmptyStr(fb, locales.CommonLoading()) }, vm.muted, s.Padding(theme.Space16))
				}
			})
		}
	})
}
func (vm *webSurfaceVM) locked() bool { return vm.st.AgentLock != nil && vm.st.AgentLock.Locked }
func (vm *webSurfaceVM) isFocused() bool {
	return !vm.st.Blurred && (vm.deps.IsAppBlurred == nil || !vm.deps.IsAppBlurred())
}
func (vm *webSurfaceVM) act(id string) func() { return func() { vm.send(id, "", "", nil) } }
func (vm *webSurfaceVM) actP(id, res, txt string, p map[string]string) func() {
	return func() { vm.send(id, res, txt, p) }
}
func (vm *webSurfaceVM) navFn(op, id string) func() { return func() { vm.nav(op, id) } }
func (vm *webSurfaceVM) bar(suf string, h float32, bg func() s.Color, body func()) {
	barRow(vm.kp+"-"+suf, h, body, s.BorderWidth(0, 0, 1, 0), s.BorderColor(vm.line), s.Background(bg))
}
func (vm *webSurfaceVM) icon(suf string, ic *ui.SVG, lbl func() string, dis, act bool, onClick func()) {
	action.IconButton(action.IconSpec{Key: vm.kp + "-" + suf, Icon: ic, Label: lbl, Tooltip: lbl, Size: theme.HeightSM, IconSize: 13.5, ShrinkZero: true,
		Active: func() bool { return act }, Disabled: func() bool { return dis }, OnClick: onClick})
}
func (vm *webSurfaceVM) errBar(msg string) {
	if msg != "" {
		vm.bar("err", 28, theme.ColorOf(vm.r, func(p theme.Palette) s.Color { return p.Danger.Alpha(0.10) }), func() {
			microText(msg, theme.ColorOf(vm.r, func(p theme.Palette) s.Color { return p.Danger }), s.FontSize(theme.FontCaption))
		})
	}
}
func (vm *webSurfaceVM) omni(raw string, newTab bool) {
	p := map[string]string{"cwd": vm.h.nvCtx.CWD}
	if newTab {
		p["newTab"] = "true"
	}
	vm.send("omnibox", "", firstNonEmptyStr(raw, vm.addr.Peek()), p)
}
func (vm *webSurfaceVM) activeArt() *pluginapi.PreviewArtifactView {
	if len(vm.st.Artifacts) == 0 {
		return nil
	}
	id := vm.st.ActiveID
	return &vm.st.Artifacts[max(0, slices.IndexFunc(vm.st.Artifacts, func(a pluginapi.PreviewArtifactView) bool { return id != "" && a.SnapshotID == id }))]
}
func (vm *webSurfaceVM) activeTab() *pluginapi.BrowserTabView {
	if len(vm.st.Tabs) == 0 {
		return nil
	}
	want := strings.TrimSpace(vm.st.ActiveID)
	if vm.locked() && vm.st.AgentLock.TabID != "" {
		want = vm.st.AgentLock.TabID
	}
	if i := slices.IndexFunc(vm.st.Tabs, func(t pluginapi.BrowserTabView) bool { return want != "" && t.ID == want }); i >= 0 {
		return &vm.st.Tabs[i]
	}
	return &vm.st.Tabs[max(0, slices.IndexFunc(vm.st.Tabs, func(t pluginapi.BrowserTabView) bool { return t.ActiveForUser }))]
}
func (vm *webSurfaceVM) resID() string {
	id := vm.initRes
	if a := vm.activeArt(); a != nil {
		id = a.SnapshotID
	} else if t := vm.activeTab(); t != nil {
		id = t.ID
	}
	return firstNonEmptyStr(vm.st.ActiveID, id)
}
func (vm *webSurfaceVM) liveWV(mode, resID string) *mygo.WebView {
	if vm.deps.LiveWebView != nil {
		if wv := vm.deps.LiveWebView(mode, vm.h.nvCtx.PluginID, vm.h.nvCtx.SessionID, resID, vm.h.nvCtx.SurfaceID, vm.mountSeq); wv != nil && !wv.IsDestroyed() {
			return wv
		}
	}
	return nil
}
func (vm *webSurfaceVM) bindMounted(mode, resID string) {
	if fn := vm.deps.SetMounted; fn != nil {
		fn(mode, vm.h.nvCtx.PluginID, vm.h.nvCtx.SessionID, resID, true)
		ui.OnCleanup(func() { fn(mode, vm.h.nvCtx.PluginID, vm.h.nvCtx.SessionID, resID, false) })
	}
}
func (vm *webSurfaceVM) syncAddrAndBump() {
	if t := vm.activeTab(); t != nil && t.URL != vm.lastURL {
		vm.lastURL = t.URL
		vm.addr.Set(t.URL)
	}
	bumpRev(vm.rev)
}
func (vm *webSurfaceVM) syncMount(initial bool) {
	nv := vm.h.nvCtx
	seq, chg, minSeq := vm.mountSeq, initial, vm.h.mgr.NativeViewMountSeq(nv.SurfaceID)
	if vm.deps.SyncMount != nil {
		seq, chg = vm.deps.SyncMount(nv.PluginID, nv.SurfaceID, vm.isPanel, minSeq, nv.WindowID, nv.Popout, nv.NewWebView)
	}
	seq = vm.h.mgr.SyncNativeViewMountSeq(nv.SurfaceID, nv.WindowID, max(seq, minSeq, 1))
	if initial || chg || seq != vm.mountSeq {
		vm.mountSeq, vm.stateGen = seq, vm.stateGen+1
		vm.activeMountSeq.Store(seq)
		if !initial {
			vis := !vm.isPanel || nv.Shown
			vm.postSyncMount(seq, vis, vis && vm.isFocused())
			vm.loadState()
			bumpRev(vm.rev)
		}
	}
}

// wsRPC 按当前 MountSeq 发起异步 RPC，移窗/弹出/卸载后丢弃在途旧回调与宿主副作用。
func (vm *webSurfaceVM) wsRPC(seq, gen uint64, showErr bool, method string, req, dst any, onBG func() bool, onUI func()) {
	if vm.h.hasRT && seq != 0 {
		stale := func() bool { return vm.activeMountSeq.Load() != seq || vm.h.lifeCtx.Err() != nil }
		vm.h.goGen(nil, 0, func() func() {
			if stale() {
				return nil
			}
			err := vm.h.rpc(method, req, dst)
			if stale() || (err == nil && onBG != nil && !onBG()) {
				return nil
			}
			if err != nil {
				vm.h.mgr.reportError(vm.h.nvCtx.PluginID, err)
			}
			return func() {
				if !vm.unmount && vm.mountSeq == seq && (gen == 0 || vm.stateGen == gen) {
					if err != nil && showErr {
						vm.lastErr = err.Error()
						bumpRev(vm.rev)
					} else if err == nil && onUI != nil {
						onUI()
					}
				}
			}
		})
	}
}
func (vm *webSurfaceVM) postSyncMount(seq uint64, vis, foc bool) {
	nv, w := vm.h.nvCtx, vm.h.nvCtx.Width
	if vm.isPanel && nv.PanelW > 0 {
		w = nv.PanelW
	}
	r, req := pluginapi.WebSurfaceSyncMountResponse{}, pluginapi.WebSurfaceSyncMountRequest{ResourceID: vm.resID(), MountSeq: seq,
		WindowID: strings.TrimSpace(nv.WindowID), Popout: nv.Popout, IsPanel: vm.isPanel, Visible: vis, Focused: foc, Width: max(0, int(w)), Height: max(0, int(nv.Height))}
	vm.wsRPC(seq, 0, false, pluginapi.WebSurfaceRPCSyncMount, req, &r, func() bool { return r.MountSeq == 0 || r.MountSeq == seq }, func() {
		vm.st.ActiveID = firstNonEmptyStr(vm.st.ActiveID, r.ResourceID)
		if r.ReloadNeeded {
			vm.loadState()
		}
	})
}
func (vm *webSurfaceVM) loadState() {
	vm.stateGen++
	seq, gen, r := vm.mountSeq, vm.stateGen, pluginapi.WebSurfaceStateResponse{}
	req := pluginapi.WebSurfaceStateRequest{ResourceID: vm.resID(), MountSeq: seq, Limit: pluginapi.MaxViewListLimit}
	vm.wsRPC(seq, gen, true, pluginapi.WebSurfaceRPCState, req, &r, func() bool { return r.MountSeq == 0 || r.MountSeq == seq }, func() {
		vm.lastErr, vm.st = "", r
		if vm.tweakReset {
			vm.tweakReset, vm.tweakGen = false, vm.tweakGen+1
			clear(vm.tweakVals)
		}
		vm.syncAddrAndBump()
	})
}
func (vm *webSurfaceVM) sendActRPC(method, actionID string, req any) {
	if !vm.h.hasRT && actionID == "open_settings" && vm.deps.OpenSettings != nil {
		vm.deps.OpenSettings(vm.st.Mode)
		return
	}
	var r pluginapi.WebSurfaceActionResponse
	vm.wsRPC(vm.mountSeq, 0, true, method, req, &r, func() bool {
		vm.h.applyEffects(r.DraftText, r.OpenURL, r.OpenSessionID, r.Message, !r.OK, r.AttachMediaRefs)
		return true
	}, func() {
		if actionID == "open_settings" && r.OK && vm.deps.OpenSettings != nil {
			vm.deps.OpenSettings(vm.st.Mode)
		}
		if actionID == "tweaks_reset" && r.OK && !r.Refresh {
			vm.tweakGen++
			clear(vm.tweakVals)
		}
		vm.tweakReset = vm.tweakReset || (actionID == "tweaks_reset" && r.OK && r.Refresh)
		vm.st.ActiveID = firstNonEmptyStr(r.ActiveID, vm.st.ActiveID)
		bumpRev(vm.rev)
		if r.Refresh {
			vm.loadState()
		}
	})
}
func (vm *webSurfaceVM) send(actionID, resID, text string, params map[string]string) {
	p := map[string]string{}
	for k, v := range params {
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); k != "" && v != "" {
			p[k] = string([]rune(v)[:min(len([]rune(v)), pluginapi.MaxViewShortTextRunes)])
		}
	}
	res := strings.TrimSpace(firstNonEmptyStr(resID, vm.resID()))
	tok, _ := vm.h.mgr.issueNativeGesture(vm.h.nvCtx.PluginID, vm.h.nvCtx.SurfaceID, vm.mountSeq, actionID, res)
	req := pluginapi.WebSurfaceActionRequest{ActionID: actionID, ResourceID: res, MountSeq: vm.mountSeq, GestureToken: tok, Text: text, Params: p}
	vm.sendActRPC(pluginapi.WebSurfaceRPCAction, actionID, req)
}
func (vm *webSurfaceVM) nav(op, resID string) {
	if !vm.locked() {
		if t := vm.activeTab(); op == "reload" && t != nil && t.Loading {
			op = "stop"
		}
		req := pluginapi.WebSurfaceNavigateRequest{ResourceID: strings.TrimSpace(firstNonEmptyStr(resID, vm.resID())), MountSeq: vm.mountSeq, Op: op, NewTab: op == "new_tab"}
		vm.sendActRPC(pluginapi.WebSurfaceRPCNavigate, op, req)
	}
}
func (vm *webSurfaceVM) pickVP(pr string) {
	vm.vpOpen = pr == "" && !vm.vpOpen
	bumpRev(vm.rev)
	if pr != "" {
		vm.send("set_viewport", "", "", map[string]string{"preset": pr})
	}
}
func (vm *webSurfaceVM) applyPublish(raw json.RawMessage) {
	var m struct {
		MountSeq              uint64
		ClearInspect, Refresh bool
		Artifacts, Tabs       json.RawMessage
	}
	if json.Unmarshal(raw, &m) == nil && (m.MountSeq == 0 || m.MountSeq == vm.mountSeq) {
		var next pluginapi.WebSurfaceStateResponse
		// 仅含完整列表数组（artifacts/tabs）时替换 vm.st，增量广播保留现场并走 loadState 刷新以防活 WebView 闪卸。
		if ((len(m.Artifacts) > 0 && m.Artifacts[0] == '[') || (len(m.Tabs) > 0 && m.Tabs[0] == '[')) && json.Unmarshal(raw, &next) == nil {
			next.Mode = firstNonEmptyStr(next.Mode, vm.st.Mode)
			vm.st = next
			vm.syncAddrAndBump()
		}
		if m.ClearInspect && vm.st.Inspect != nil {
			vm.st.Inspect = nil
			bumpRev(vm.rev)
		}
		if m.Refresh {
			vm.loadState()
		}
	}
}

func (vm *webSurfaceVM) renderPreview(inPanel bool) {
	pfx, root := vm.kp+"-pcard", []s.Attr{s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), wsCardChrome(vm.r)}
	if inPanel {
		pfx, root = vm.kp+"-ppanel", append(slices.Clone(termFillAttrs), s.Background(vm.shell))
	}
	ui.Column().Key(pfx).Style(root...).Children(func() {
		ui.DynamicOn(vm.rev.Get, func(_ uint64) {
			if art := vm.activeArt(); !inPanel || art != nil {
				vm.bar("hdr", 36, vm.shell, func() {
					artTitle := ""
					if art != nil {
						artTitle = art.Title
					}
					microText(func() string { return firstNonEmptyStr(artTitle, vm.h.nvCtx.Title, locales.PreviewWebPanelTitle()) },
						vm.ink, s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.Ellipsis("…"))
					if art != nil && art.Tweak != nil && len(art.Tweak.Groups) > 0 {
						termBtn(pfx+"-tweak", locales.PreviewWebTweakToggle, icons.Sliders, action.ToneGhost, func() {
							vm.st.TweakOpen = !vm.st.TweakOpen
							bumpRev(vm.rev)
							vm.send("toggle_tweaks", "", "", nil)
						})
					}
					vm.icon("copy", icons.Copy, locales.PreviewWebCopyFullPage, false, false, vm.act("capture_copy"))
					if inPanel {
						termBtn(pfx+"-return", locales.PreviewWebReturnToChat, nil, action.ToneOutline, vm.act("return_from_panel"))
					} else {
						vm.icon("move", icons.SquareArrowOutUpRight, locales.PreviewWebMoveToPanel, false, false, vm.act("move_to_panel"))
					}
				})
				vm.errBar(firstNonEmptyStr(vm.lastErr, vm.st.Notice))
			}
		})
		ui.DynamicOn(func() string {
			_, art := vm.rev.Get(), vm.activeArt()
			vm.curWV, vm.curPoster, vm.curBlur = nil, nil, !vm.isFocused()
			if art == nil {
				return "e"
			}
			if !vm.curBlur && (inPanel || !art.InPanel) && (!inPanel || vm.h.nvCtx.Shown) {
				vm.curWV = vm.liveWV("preview", art.SnapshotID)
			}
			if vm.curWV == nil && vm.deps.PosterBitmap != nil {
				vm.curPoster = vm.deps.PosterBitmap(vm.h.nvCtx.PluginID, art.SnapshotID)
			}
			return fmt.Sprintf("%s:%t:%t:%p:%p:%d:%d", art.SnapshotID, art.InPanel, vm.curBlur, vm.curWV, vm.curPoster, art.Height, vm.mountSeq)
		}, func(_ string) {
			if art := vm.activeArt(); art == nil {
				if lbl := locales.PreviewWebPanelDesc; inPanel {
					wsCenter(pfx+"-empty", 4, func() { ui.Text(lbl).Style(s.FontSize(theme.FontCaption), s.TextColor(vm.muted)) })
				}
			} else if seg, h := sanitizeSurfaceSegment(art.SnapshotID), min(float32(max(art.Height, 320)), float32(640)); !inPanel && art.InPanel {
				vm.bar("moved", 48, vm.side, func() {
					microText(locales.PreviewWebMovedToPanelNotice, vm.muted, s.FontSize(theme.FontCaption))
					termBtn(vm.kp+"-return-chat", locales.PreviewWebReturnToChat, nil, action.ToneOutline, vm.act("return_from_panel"))
				})
			} else if vm.curWV != nil {
				vm.bindMounted("preview", art.SnapshotID)
				st := termFillAttrs
				if !inPanel {
					st = []s.Attr{s.Width(s.Fill), s.Height(h)}
				}
				ui.WebView(vm.curWV).Key(vm.kp + "-wv-" + seg).Style(st...).ObserveInput(func(ev ui.InputEvent) {
					if vm.deps.MarkUserGesture != nil && (ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputKeyDown || (ev.Kind == ui.InputPointerUp && !ev.Canceled)) {
						vm.deps.MarkUserGesture(vm.h.nvCtx.PluginID, art.SnapshotID)
					}
				})
			} else {
				lbl := locales.PreviewWebClickToActivate
				if vm.curBlur {
					lbl = locales.PreviewWebPausedBlur
				} else if inPanel {
					lbl = locales.PreviewWebUnavailable
				}
				box := wsCenter(vm.kp+"-poster", 6, func() {
					if p := vm.curPoster; p != nil {
						ui.Image(func() ui.ImageSource { return p }).Fit(ui.Contain).Style(s.MaxWidth(240)).IgnoreInput(true)
					}
					ui.Text(lbl).Key(vm.kp+"-poster-pill").Style(s.FontSize(theme.FontCaption), s.TextColor(vm.accent))
				}).Style(s.Background(vm.side))
				if !inPanel {
					box.Style(s.Grow(0), s.Height(min(h, 300)), theme.HoverOf(vm.r)).OnClick(func() { vm.send("activate", art.SnapshotID, "", nil) })
				}
			}
		})
		ui.DynamicOn(func() string {
			if a := vm.activeArt(); revRead(vm.rev, &vm.st.TweakOpen) && a != nil && a.Tweak != nil && len(a.Tweak.Groups) > 0 && (inPanel || !a.InPanel) {
				return fmt.Sprintf("%s:%d", a.SnapshotID, vm.tweakGen)
			}
			return ""
		}, func(tk string) {
			if a := vm.activeArt(); tk != "" && a != nil && a.Tweak != nil {
				send := func(aid string, vals map[string]any, reset, toAgent bool) {
					req := pluginapi.WebSurfaceTweaksRequest{ResourceID: a.SnapshotID, MountSeq: vm.mountSeq, Values: vals, Reset: reset, Send: toAgent}
					vm.sendActRPC(pluginapi.WebSurfaceRPCTweaks, aid, req)
				}
				// 仅发送本次变更键，避免多控件连点并发 RPC 乱序到达时用旧快照覆写其他控件的新值。
				onChg := func(k string, v any) {
					vm.tweakVals[k] = v
					send("tweaks", map[string]any{k: v}, false, false)
				}
				ui.Column().Key(pfx+"-tweak-bar").Style(
					s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(vm.line), s.Background(vm.side),
				).Children(func() {
					for _, grp := range a.Tweak.Groups {
						for _, ct := range grp.Controls {
							cur := vm.tweakVals[ct.Key]
							if cur == nil {
								if cur = ct.Value; cur == nil {
									cur = ""
								}
								vm.tweakVals[ct.Key] = cur
							}
							key, lbl := pfx+"-tc-"+sanitizeSurfaceSegment(ct.Key), firstNonEmptyStr(ct.Label, ct.Key)
							ui.Row().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
								ui.Text(lbl).Style(s.FontSize(theme.FontCaption), s.TextColor(vm.ink), s.Width(108), s.SingleLine(true), s.NoShrink(true))
								switch ct.Type {
								case "toggle":
									b, _ := cur.(bool)
									form.Switch(key+"-sw", lbl, ui.NewSignal(b), func(v bool) { onChg(ct.Key, v) })
								case "slider":
									f, ok := cur.(float64)
									if !ok {
										f = ct.Min
									}
									form.Slider(form.SliderSpec{Key: key + "-sl", Label: lbl, Value: ui.NewSignal(f), Min: ct.Min, Max: ct.Max, Width: 144, OnChange: func(v float64) { onChg(ct.Key, v) }})
								case "select":
									sig := ui.NewSignal(fmt.Sprint(cur))
									for _, o := range ct.Options {
										val := o.Value
										onSel := func() {
											sig.Set(val)
											onChg(ct.Key, val)
										}
										action.Chip(action.ChipSpec{Key: key + "-opt-" + sanitizeSurfaceSegment(val), Label: o.Label, Selected: func() bool { return sig.Get() == val }, OnClick: onSel})
									}
								default:
									onTxt := func(v string) { onChg(ct.Key, v) }
									wsTextField(key, ui.NewSignal(fmt.Sprint(cur)), func() string { return lbl }, nil, theme.HeightSM, false, onTxt, nil)
								}
							})
						}
					}
					barRow(pfx+"-tweak-actions", 28, func() {
						termBtn(pfx+"-tweak-reset", locales.PreviewWebTweakReset, icons.RotateCcw, action.ToneGhost, func() { send("tweaks_reset", nil, true, false) })
						termBtn(pfx+"-tweak-send", locales.PreviewWebTweakSend, icons.Send, action.TonePrimary, func() { send("tweaks", maps.Clone(vm.tweakVals), false, true) })
					}, s.Justify(s.End))
				})
			}
		})
	})
}
func (vm *webSurfaceVM) renderBrowser() {
	ui.Column().Key(vm.kp + "-bpanel").Style(append(slices.Clone(termFillAttrs), s.Background(vm.shell))...).Children(func() {
		vm.bar("tabs", 32, vm.side, func() {
			ui.DynamicOn(vm.rev.Get, func(_ uint64) {
				for _, tab := range vm.st.Tabs {
					tid, seg := tab.ID, sanitizeSurfaceSegment(tab.ID)
					termBtn(vm.kp+"-tab-"+seg, func() string { return firstNonEmptyStr(tab.Title, tab.URL, tid) }, nil, action.ToneGhost, vm.navFn("switch_tab", tid))
					vm.icon("tab-close-"+seg, icons.Close, locales.BrowserCloseTab, vm.locked(), false, vm.navFn("close_tab", tid))
				}
				vm.icon("new-tab", icons.Plus, locales.BrowserNewTab, vm.locked(), false, vm.navFn("new_tab", ""))
			})
		})
		vm.bar("toolbar", 40, vm.shell, func() {
			ui.DynamicOn(vm.rev.Get, func(_ uint64) {
				t, lk := vm.activeTab(), vm.locked()
				vm.icon("back", icons.ArrowLeft, locales.BrowserBack, t == nil || !t.CanGoBack || lk, false, vm.navFn("back", ""))
				vm.icon("fwd", icons.ArrowRight, locales.BrowserForward, t == nil || !t.CanGoForward || lk, false, vm.navFn("forward", ""))
				vm.icon("reload", icons.RefreshCw, locales.BrowserReload, t == nil || lk, t != nil && t.Loading, vm.navFn("reload", ""))
			})
			ui.DynamicOn(func() bool { return revRead(vm.rev, &vm.st.AgentLock) != nil && vm.st.AgentLock.Locked }, func(isLocked bool) {
				onEnt := func() { vm.omni("", false) }
				wsTextField(vm.kp+"-addr", vm.addr, locales.BrowserAddressPlaceholder, icons.Globe, theme.HeightSM, isLocked, nil, onEnt).Style(s.Grow(1), s.MinWidth(120))
			})
			ui.DynamicOn(vm.rev.Get, func(_ uint64) {
				t, lk, tid, title, u := vm.activeTab(), vm.locked(), "", "", ""
				if t != nil {
					tid, title, u = t.ID, t.Title, strings.TrimSpace(t.URL)
				}
				p := map[string]string{"url": u, "title": title}
				star := u != "" && vm.st.Settings != nil && slices.ContainsFunc(vm.st.Settings.Bookmarks, func(b pluginapi.BrowserBookmarkView) bool { return strings.TrimSpace(b.URL) == u })
				vm.icon("star", icons.Star, locales.BrowserBookmarkAdd, u == "" || lk, star, vm.actP("toggle_bookmark", tid, u, p))
				vm.icon("vp-btn", icons.Monitor, locales.BrowserViewportLabel, t == nil || lk, vm.vpOpen, func() { vm.pickVP("") })
				vm.icon("inspect-btn", icons.Telescope, locales.BrowserInspect, t == nil || lk, vm.st.InspectActive && !lk, vm.act("toggle_inspect"))
				vm.icon("devtools", icons.Code2, locales.BrowserDevTools, t == nil || lk, false, vm.act("open_devtools"))
				vm.icon("ext-open", icons.ExternalLink, locales.BrowserOpenExternal, u == "" || lk, false, vm.actP("open_external", tid, u, p))
				if vm.deps.OpenSettings != nil {
					vm.icon("settings", icons.Settings, locales.BrowserCmdOpenSettings, false, false, vm.act("open_settings"))
				}
			})
		})
		ui.DynamicOn(vm.rev.Get, func(_ uint64) {
			t := vm.activeTab()
			if vm.vpOpen && t != nil && !vm.locked() {
				vm.bar("vp-bar", 30, vm.side, func() {
					termBtn(vm.kp+"-vp-responsive", locales.BrowserViewportResponsive, nil, action.ToneGhost, func() { vm.pickVP("responsive") })
					termBtn(vm.kp+"-vp-desktop", locales.BrowserViewportDesktop, nil, action.ToneGhost, func() { vm.pickVP("desktop") })
					termBtn(vm.kp+"-vp-tablet", locales.BrowserViewportTablet, nil, action.ToneGhost, func() { vm.pickVP("tablet") })
					termBtn(vm.kp+"-vp-mobile", locales.BrowserViewportMobile, nil, action.ToneGhost, func() { vm.pickVP("mobile") })
				})
			}
			if t != nil && t.Loading {
				ui.Row().Key(vm.kp+"-loading").Style(s.Width(s.Fill), s.Height(2), s.NoShrink(true), s.Background(vm.accent))
			}
			for _, apr := range vm.st.Approvals {
				it, seg := apr, sanitizeSurfaceSegment(apr.ApprovalID)
				p, pa := map[string]string{"origin": it.Origin, "kind": it.Kind}, map[string]string{"origin": it.Origin, "kind": it.Kind, "always": "true"}
				vm.bar("apr-"+seg, 38, theme.ColorOf(vm.r, func(p theme.Palette) s.Color { return p.Warning.Alpha(0.10) }), func() {
					microText(firstNonEmptyStr(it.Title, it.Summary, it.Origin), vm.ink, s.FontSize(theme.FontCaption), s.Ellipsis("…"))
					termBtn(vm.kp+"-apr-allow-"+seg, locales.ApprovalAllowOnce, nil, action.TonePrimary, vm.actP("approve_origin", it.ApprovalID, it.Origin, p))
					if it.AllowAlways {
						termBtn(vm.kp+"-apr-always-"+seg, locales.ApprovalAllowAlways, nil, action.ToneOutline, vm.actP("approve_origin", it.ApprovalID, it.Origin, pa))
					}
					termBtn(vm.kp+"-apr-deny-"+seg, locales.ApprovalDeny, nil, action.ToneGhost, vm.actP("deny_approval", it.ApprovalID, it.Origin, p))
				})
			}
			if w := vm.st.Wall; w != nil && (w.Reason != "" || w.Hint != "") {
				vm.bar("wall", 30, vm.shell, func() { microText(firstNonEmptyStr(w.Hint, w.Reason), vm.muted, s.FontSize(theme.FontCaption)) })
			}
			vm.errBar(vm.lastErr)
		})
		ui.DynamicOn(func() string {
			rev, t := vm.rev.Get(), vm.activeTab()
			vm.curWV, vm.crashed = nil, strings.Contains(strings.ToLower(vm.st.Notice), "crash")
			if t == nil {
				return fmt.Sprintf("e:%d:%d", rev, vm.mountSeq)
			}
			if !vm.crashed && vm.h.nvCtx.Shown {
				vm.curWV = vm.liveWV("browser", t.ID)
			}
			return fmt.Sprintf("%s:%t:%t:%s:%d:%d:%p:%d", t.ID, vm.crashed, t.Loading, t.Viewport.Preset, t.Viewport.Width, t.Viewport.Height, vm.curWV, vm.mountSeq)
		}, func(_ string) {
			if t := vm.activeTab(); t == nil {
				wsCenter(vm.kp+"-bempty", theme.Space12, func() {
					ui.Text(locales.BrowserEmptyTitle).Style(s.FontSize(theme.FontH2), s.TextColor(vm.ink))
					wsTextField(vm.kp+"-bempty", vm.addr, locales.BrowserAddressPlaceholder, icons.Search, theme.HeightLG, false, nil, func() { vm.omni("", true) }).Style(s.Width(360))
					if vm.st.Settings != nil && len(vm.st.Settings.Bookmarks) > 0 {
						ui.Row().Key(vm.kp+"-bempty-bm").Style(s.MaxWidth(420), s.Wrap(true), s.Justify(s.Center), s.Gap(theme.Space6)).Children(func() {
							for i, bm := range vm.st.Settings.Bookmarks[:min(len(vm.st.Settings.Bookmarks), 8)] {
								url, lbl := bm.URL, firstNonEmptyStr(bm.Title, bm.URL)
								termBtn(fmt.Sprintf("%s-bm-%d", vm.kp, i), func() string { return lbl }, icons.Globe, action.ToneOutline, func() { vm.omni(url, true) })
							}
						})
					}
				})
			} else if seg := sanitizeSurfaceSegment(t.ID); vm.crashed {
				wsCenter(vm.kp+"-crash-"+seg, theme.Space12, func() {
					ui.Text(locales.BrowserCrashTitle).Style(s.FontSize(theme.FontControl), s.TextColor(vm.ink))
					termBtn(vm.kp+"-crash-reload-"+seg, locales.BrowserCrashReload, icons.RefreshCw, action.TonePrimary, vm.act("recover_crash"))
				})
			} else if vm.curWV != nil {
				vm.bindMounted("browser", t.ID)
				if vp := t.Viewport; vp.Preset != "" && vp.Preset != "responsive" && vp.Width > 0 && vp.Height > 0 {
					wsCenter(vm.kp+"-bstage-"+seg, 0, func() {
						ui.WebView(vm.curWV).Key(vm.kp+"-bwv-"+seg).Style(s.Width(float32(vp.Width)), s.Height(float32(vp.Height)), s.BorderWidth(1), s.BorderColor(vm.line))
					})
				} else {
					ui.WebView(vm.curWV).Key(vm.kp + "-bwv-" + seg).Style(termFillAttrs...)
				}
			} else {
				lbl := locales.BrowserWebViewUnavailable
				if t.Loading {
					lbl = locales.CommonLoading
				}
				wsCenter(vm.kp+"-bfb-"+seg, 4, func() { ui.Text(lbl).Style(s.FontSize(theme.FontCaption), s.TextColor(vm.muted)) })
			}
		})
		ui.DynamicOn(vm.rev.Get, func(_ uint64) {
			if vm.locked() || vm.st.InspectActive || vm.st.Inspect != nil {
				barRow(vm.kp+"-dock", 40, func() {
					if vm.locked() {
						termBtn(vm.kp+"-stop-takeover", locales.CommonStop, icons.Stop, action.ToneDanger, vm.act("stop_takeover"))
					} else if vm.st.InspectActive {
						microText(locales.BrowserInspectActive, vm.ink, s.FontSize(theme.FontCaption))
						vm.icon("insp-cancel", icons.Close, locales.BrowserInspectCancel, false, false, vm.act("toggle_inspect"))
					} else {
						microText(firstNonEmptyStr(vm.st.Inspect.Selector, vm.st.Inspect.Tag), vm.ink, s.Font("monospace"), s.FontSize(theme.FontLabel), s.Ellipsis("…"))
						termBtn(vm.kp+"-insp-send", locales.BrowserInspectSendToAgent, icons.Send, action.ToneAccent, vm.act("inspect_send"))
						vm.icon("insp-dismiss", icons.Close, locales.BrowserInspectCancel, false, false, vm.act("inspect_dismiss"))
					}
				}, s.Justify(s.Center), s.BorderWidth(1, 0, 0, 0), wsCardChrome(vm.r))
			}
		})
	})
}
func wsCenter(key string, gap float32, body func()) ui.Element {
	return ui.Column().Key(key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space24), s.Gap(gap)).Children(body)
}
func wsCardChrome(r ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(r, func(p theme.Palette) s.Attr {
		return s.Of(s.Background(p.Card), s.BorderColor(p.LineSoft), s.Radius(p.RCard))
	})
}
func wsTextField(key string, val *ui.Signal[string], lbl func() string, ic *ui.SVG, h float32, dis bool, onChg func(string), onEnt func()) ui.Element {
	b, _ := form.TextField(form.TextFieldSpec{BoxKey: key + "-box", InputKey: key + "-in", Value: val, Label: lbl, Placeholder: lbl, PrefixIcon: ic,
		Height: h, FontSize: theme.FontCaption, CardBg: true, Disabled: dis, OnChange: onChg, OnSubmit: onEnt})
	return b
}

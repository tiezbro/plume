// wire_device_web.go 装配纯契约内置插件 plume.preview / plume.browser、桌面 WebView 宿主服务 deskweb.Service、
// 零 PluginID 硬编码的 web_surface 原生视图回调及统一外链/面板/Omnibox/快照入口。
package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	viewsusage "plume/internal/app/state/extensions/views/ops/usage"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	viewspreview "plume/internal/app/state/extensions/views/web/preview"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	webPanelRPCTimeout = 10 * time.Second
	webReadOnlyTimeout = 2 * time.Second
	webWaitStableLimit = 8 * time.Second
)

// registerWebContractPlugins 将 plume.preview 与 plume.browser 纯契约内置插件注册进微内核运行时。
func registerWebContractPlugins(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var errs []error
	pManifest, pRun := webpreview.ContractSpec(pluginapi.Identity{ID: webpreview.PluginID, Version: "1.0.0"})
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: pManifest, RunStream: pRun}); err != nil {
		errs = append(errs, err)
	}
	bManifest, bRun := webbrowser.ContractSpec(pluginapi.Identity{ID: webbrowser.PluginID, Version: "1.0.0"})
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: bManifest, RunStream: bRun}); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ensureWebHost 幂等初始化主壳桌面 WebView 宿主服务，以 CAS 保证零互斥锁单例发布并绑定协议处理器与后台搜索执行器。
func (a *app) ensureWebHost(dataDir string) *deskweb.Service {
	return a.ensureWebHostWithDriver(dataDir, nil)
}

func (a *app) ensureWebHostWithDriver(dataDir string, driver deskweb.PageDriver) *deskweb.Service {
	if a == nil || a.webHost.Load() != nil {
		if a == nil {
			return nil
		}
		return a.webHost.Load()
	}
	dir := cmp.Or(strings.TrimSpace(dataDir), strings.TrimSpace(a.DataDir))
	if dir == "" && a.RT != nil && a.RT.Data != nil {
		dir = strings.TrimSpace(a.RT.Data.DataDir)
	}
	svc := deskweb.NewService(deskweb.ServiceOptions{
		DataDir:    dir,
		PageDriver: driver,
		LifeCtx:    a.lifecycleCtx,
		MainWindow: a.mainWin.Load,
		DefaultNewWebView: func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			win := a.mainWin.Load()
			if win == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			wv, err := win.NewWebView(opts)
			if err == nil && wv == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			return wv, err
		},
		HasAnyWindowFocused: a.hasAnyWindowFocused,
		ResolveSessionCWD:   a.resolveWebSessionCWD,
		ActiveSessionID: func() string {
			if a.RT != nil {
				return strings.TrimSpace(a.RT.CurrentSessionID())
			}
			return ""
		},
		IsSessionReadOnly:   a.isWebSessionReadOnly,
		SendSessionMessage:  a.sendWebPreviewMessage,
		OpenExternalURL:     a.defaultOpenExternalURL,
		WriteClipboardImage: a.writeWebClipboardImage,
		CallUI: func(ctx context.Context, fn func()) bool {
			return a.RT != nil && a.RT.CallUI(ctx, fn)
		},
		PostUI: func(fn func()) {
			if a.RT != nil {
				a.RT.PostUI(fn)
			}
		},
		OnPreviewChange: func(sessionID, snapshotID string) {
			a.dispatchWebHostNativeEvent(webpreview.PluginID, sessionID, "", "web_surface.updated", map[string]any{
				"sessionId": sessionID, "snapshotId": snapshotID, "refresh": true,
			})
		},
		OnBrowserChange: func() {
			a.dispatchWebHostNativeEvent(webbrowser.PluginID, "", webbrowser.PanelSlotID, "web_surface.updated", map[string]any{"refresh": true})
			if a.RT != nil {
				a.RT.PostUI(func() { a.Signals.Notify(kit.DomainPanel) })
			}
		},
		OnBrowserPageMeta: func(sessionID, tabID string) {
			a.dispatchWebHostNativeEvent(webbrowser.PluginID, sessionID, webbrowser.PanelSlotID, "web_surface.updated", map[string]any{
				"sessionId": sessionID, "tabId": tabID, "refresh": true,
			})
			if a.RT != nil {
				a.RT.PostUI(func() { a.Signals.Notify(kit.DomainPanel) })
			}
		},
		OnBrowserPopupLogin: func(sessionID, tabID string, res deskweb.PopupLoginResult) {
			a.dispatchWebHostNativeEvent(webbrowser.PluginID, sessionID, webbrowser.PanelSlotID, "web_surface.popup_closed", map[string]any{
				"sessionId": sessionID, "tabId": tabID, "wallCleared": res.WallCleared, "refresh": true,
			})
		},
		OnBrowserRevealPanel: func(sessionID string) {
			if a.RT != nil {
				a.RT.Dispatch(func() { a.openBrowserPanel(sessionID) })
			}
		},
		OnChromeSyncStatus: func(_ deskweb.ChromeSyncStatus) {
			a.dispatchWebHostNativeEvent(webbrowser.PluginID, "", "", "web_surface.settings_updated", map[string]any{"refresh": true})
		},
	})
	if !a.webHost.CompareAndSwap(nil, svc) {
		svc.Close()
		return a.webHost.Load()
	}
	deskweb.BindActiveService(svc)
	a.syncBrowserSearchRunner()
	return svc
}

// resolveWebSessionCWD 通过线程安全的 SQLite 会话存储解析会话工作目录，避免在同步 link.open 路径中重入 RT.CallUI 导致死锁。
func (a *app) resolveWebSessionCWD(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), webReadOnlyTimeout)
	defer cancel()
	sess, err := a.RT.Data.Store.Get(ctx, sid)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sess.CWD)
}

// isWebSessionReadOnly 遵循 fail-closed 原则判定目标会话是否只读：任意上下文缺失、归档、调度失败或处于 PlanMode 均按只读拦截。
func (a *app) isWebSessionReadOnly(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), webReadOnlyTimeout)
	defer cancel()
	if a.RT.Data != nil && a.RT.Data.Store != nil {
		if sess, err := a.RT.Data.Store.Get(ctx, sid); err == nil && sess.Archived {
			return true
		}
	}
	readOnly := true
	ok := a.RT.CallUI(ctx, func() {
		if a.Views[sid] == nil || turnhost.IsSessionPlanMode(&a.App, sid) || a.isSessionArchivedOnUI(sid) {
			return
		}
		readOnly = false
	})
	if !ok {
		return true
	}
	return readOnly
}

func (a *app) isSessionArchivedOnUI(sessionID string) bool {
	return slices.ContainsFunc(a.Sessions, func(sum session.Summary) bool { return sum.ID == sessionID && sum.Archived })
}

func (a *app) sendWebPreviewMessage(ctx context.Context, sessionID, text string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.turns == nil {
		return deskweb.ErrSendReadOnly
	}
	var sendErr error
	if !a.RT.CallUI(ctx, func() {
		v := a.Views[sid]
		if v == nil || turnhost.IsSessionPlanMode(&a.App, sid) || a.isSessionArchivedOnUI(sid) {
			sendErr = deskweb.ErrSendReadOnly
			return
		}
		a.turns.SendMessageToViewWithDelivery(v, false, text, nil, nil, commands.DeliveryDefault, false)
	}) {
		return uiDispatchErr(ctx)
	}
	return sendErr
}

func (a *app) writeWebClipboardImage(pngBytes []byte) error {
	if a == nil || len(pngBytes) == 0 {
		return nil
	}
	var writeImg func([]byte) error
	if a.RT != nil && a.RT.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), clipboardLookupTimeout)
		defer cancel()
		if !a.RT.CallUI(ctx, func() { writeImg = a.Host.WriteClipboardImage }) {
			return uiDispatchErr(ctx)
		}
	} else {
		writeImg = a.Host.WriteClipboardImage
	}
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	return writeImg(pngBytes)
}

// hasEnabledPluginCapability 基于运行时目录快照执行最小权限校验，避免在事件桥接中硬编码具体插件 ID。
func (a *app) hasEnabledPluginCapability(pluginID string, cap pluginapi.Capability) bool {
	pid := strings.TrimSpace(pluginID)
	want := strings.TrimSpace(string(cap))
	if a == nil || pid == "" || want == "" {
		return false
	}
	rt := a.pluginRT.Load()
	if rt == nil {
		return false
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.ID != pid {
			continue
		}
		return e.Status == "enabled" && slices.Contains(e.Capabilities, want)
	}
	return false
}

// webPanelSurfaceID 解析插件在目录中声明的面板真实表面标识（ext:<pluginID>:<slotID>），
// 缺失目录项时回退到默认槽位拼装，保证与 pluginui 原生视图注册键完全对齐且绝不双拼 ext: 前缀。
func (a *app) webPanelSurfaceID(pluginID, defaultSlotID string) string {
	pid := strings.TrimSpace(pluginID)
	slotID := strings.TrimSpace(defaultSlotID)
	if strings.HasPrefix(slotID, "ext:") {
		return slotID
	}
	if a != nil && pid != "" {
		if rt := a.pluginRT.Load(); rt != nil {
			for _, e := range rt.CatalogSnapshot() {
				if e.ID != pid {
					continue
				}
				var firstPanel string
				for _, slot := range e.UISlots {
					if slot.Kind != pluginapi.UISlotPanel {
						continue
					}
					if sid := strings.TrimSpace(slot.ID); sid != "" {
						if sid == slotID {
							return "ext:" + pid + ":" + sid
						}
						firstPanel = cmp.Or(firstPanel, sid)
					}
				}
				if firstPanel != "" {
					return "ext:" + pid + ":" + firstPanel
				}
				break
			}
		}
	}
	if pid == "" {
		return slotID
	}
	return "ext:" + pid + ":" + slotID
}

// dispatchWebHostNativeEvent 按 I32 将桌面 Web 宿主刷新信号定向投递到匹配插件、槽位与会话的已挂载表面（未挂载不缓存）。
func (a *app) dispatchWebHostNativeEvent(pluginID, sessionID, slotID, event string, payload map[string]any) {
	if a == nil || a.pluginUIMgr == nil {
		return
	}
	surfs := a.pluginUIMgr.ActiveNativeSurfaces(pluginID)
	if len(surfs) == 0 {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	wantSID, wantSlot := strings.TrimSpace(sessionID), strings.TrimSpace(slotID)
	var expectedGen string
	if rt := a.pluginRT.Load(); rt != nil {
		if gen := rt.InstanceGen(pluginID); gen > 0 {
			expectedGen = fmt.Sprintf("inst:%s:%d", strings.TrimSpace(pluginID), gen)
		}
	}
	for _, surf := range surfs {
		if wantSlot != "" && surf.SlotID != wantSlot {
			continue
		}
		if expectedGen != "" && surf.MountCommitted &&
			strings.HasPrefix(surf.InstanceGeneration, "inst:") &&
			surf.InstanceGeneration != expectedGen {
			continue
		}
		if wantSID != "" {
			if surfSID := cmp.Or(strings.TrimSpace(surf.SessionID), strings.TrimSpace(surf.OwnerSessionID)); surfSID != "" && surfSID != wantSID {
				continue
			}
		}
		a.pluginUIMgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, event, raw)
	}
}

// handlePluginHTMLPublishEvent 接收带真实实例代际的 ui.publish 视图事件：
// 按精确身份投递至原生视图，仅对活跃外置 HTML 实例解码派发，再按最小权限校验驱动桌面浏览器宿主。
func (a *app) handlePluginHTMLPublishEvent(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) {
	if a == nil {
		return
	}
	nativeMatched := false
	if a.pluginUIMgr != nil {
		nativeMatched = a.pluginUIMgr.DispatchNativeViewEvent(pluginID, instanceGeneration, body)
		if a.pluginUIMgr.HasHTMLSurface(pluginID, body.SurfaceID) {
			var payload any
			if raw := bytes.TrimSpace(body.Payload); len(raw) > 0 {
				_ = json.Unmarshal(raw, &payload)
			}
			a.pluginUIMgr.DispatchHTMLEvent(pluginID, body.SurfaceID, body.Event, payload)
		}
	}
	trimmedTopic := strings.TrimSpace(body.Event)
	if !strings.HasPrefix(trimmedTopic, "web_surface.") || !nativeMatched || !a.hasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) {
		return
	}
	if rt := a.pluginRT.Load(); rt != nil {
		if gen := rt.InstanceGen(pluginID); gen > 0 && strings.TrimSpace(instanceGeneration) != fmt.Sprintf("inst:%s:%d", strings.TrimSpace(pluginID), gen) {
			return
		}
	}
	a.handleBrowserSurfacePublishEvent(pluginID, body.SurfaceID, trimmedTopic, body.Payload)
}

func (a *app) revokeWebPlugin(pluginID string) {
	if a == nil {
		return
	}
	a.cancelWebInspectPollersByPlugin(pluginID)
	if svc := a.webHost.Load(); svc != nil {
		svc.RevokePlugin(pluginID)
	}
}

// syncBrowserSearchRunner 按 plume.browser 当前启停态同步绑定或解绑后台 WebView 搜索与动态页渲染器。
func (a *app) syncBrowserSearchRunner() {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.ExtBundle == nil {
		return
	}
	svc := a.webHost.Load()
	enabled := svc != nil && a.isPluginEnabled(webbrowser.PluginID)
	var runner *deskweb.SearchRunner
	if svc != nil {
		runner = svc.SearchRunner()
		if runner != nil {
			runner.SetEnabled(enabled)
		}
	}
	if !enabled {
		runner = nil
	}
	if a.RT.Ext.ExtBundle.SearchEngine != nil {
		a.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(runner)
	}
	if a.RT.Ext.ExtBundle.Fetcher != nil {
		a.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(runner)
	}
}

func (a *app) closeWebHost() {
	if a == nil {
		return
	}
	a.cancelAllWebInspectPollers()
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.ExtBundle != nil {
		if a.RT.Ext.ExtBundle.SearchEngine != nil {
			a.RT.Ext.ExtBundle.SearchEngine.SetBrowserBackend(nil)
		}
		if a.RT.Ext.ExtBundle.Fetcher != nil {
			a.RT.Ext.ExtBundle.Fetcher.SetBrowserRenderer(nil)
		}
	}
	if svc := a.webHost.Swap(nil); svc != nil {
		svc.Close()
	}
}

func (a *app) webLease(pluginID string) deskweb.Lease {
	lease := deskweb.Lease{PluginID: strings.TrimSpace(pluginID)}
	if a != nil && lease.PluginID != "" {
		if rt := a.pluginRT.Load(); rt != nil {
			lease.InstanceGen = rt.InstanceGen(lease.PluginID)
		}
	}
	return lease.Normalize()
}

// registerWebAndUsageNativeViews 向 pluginui.Manager 静态登记 V21–V25（预览卡/面板、浏览器面板/设置页与使用统计设置页）。
func (a *app) registerWebAndUsageNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return errors.New("plugin ui manager unavailable")
	}
	previewDeps := func(v pluginsurface.View) viewspreview.Deps {
		return viewspreview.Deps{
			BuildViewport: func(resID string) { a.buildWebViewport("preview", v, resID) },
			Focused:       a.hasAnyWindowFocused,
			Poster:        a.webPreviewPosterBitmap,
			MarkGesture: func(snapID string) {
				if svc := a.webHost.Load(); svc != nil {
					svc.PreviewHost().MarkUserGesture(snapID)
				}
			},
		}
	}
	return errors.Join(
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: webpreview.PluginID, Slot: pluginapi.UISlotToolCard, SlotID: webpreview.CardSlotID}, func(v pluginsurface.View) {
			a.syncWebSurfaceMount(v, false)
			viewspreview.BuildCard(a.wrapWebSurfaceView(v, "preview"), previewDeps(v))
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: webpreview.PluginID, Slot: pluginapi.UISlotPanel, SlotID: webpreview.PanelSlotID}, func(v pluginsurface.View) {
			a.syncWebSurfaceMount(v, true)
			viewspreview.BuildPanel(a.wrapWebSurfaceView(v, "preview"), previewDeps(v))
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: webbrowser.PluginID, Slot: pluginapi.UISlotPanel, SlotID: webbrowser.PanelSlotID}, func(v pluginsurface.View) {
			a.syncWebSurfaceMount(v, true)
			viewsbrowser.BuildPanel(a.wrapWebSurfaceView(v, "browser"), viewsbrowser.Deps{
				BuildViewport: func(resID string) { a.buildWebViewport("browser", v, resID) },
				Focused:       a.hasAnyWindowFocused,
			})
		}),
		mgr.RegisterNativeView(
			pluginui.NativeViewKey{PluginID: webbrowser.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: webbrowser.SettingsSlotID},
			viewsbrowser.BuildSettings,
		),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: opsusage.PluginID, Slot: pluginapi.UISlotSettings, SlotID: opsusage.SettingsSlotID}, func(v pluginsurface.View) {
			viewsusage.BuildSettings(v, viewsusage.Deps{PickExportDir: a.pickUsageExportDir})
		}),
	)
}

func (a *app) syncWebSurfaceMount(v pluginsurface.View, isPanel bool) {
	svc := a.webHost.Load()
	if svc == nil {
		return
	}
	winID := strings.TrimSpace(v.WindowID)
	var newWV func(mygo.WebViewOptions) *mygo.WebView
	if isPanel && v.TabID > 0 && a.panelCtrl != nil {
		popout, resolvedWin, _, resolvedWV := a.panelCtrl.ResolveWebViewTarget(v.TabID, nil)
		winID = cmp.Or(winID, resolvedWin)
		if popout || resolvedWV != nil {
			newWV = resolvedWV
		}
	}
	if winID == "" {
		if v.Popout {
			winID = cmp.Or(v.SurfaceID, fmt.Sprintf("panel-tab-%d", v.TabID))
		} else {
			winID = state.MainWindowID
		}
	}
	svc.SyncSurfaceMountSeq(a.webLease(v.PluginID), v.SurfaceID, isPanel, max(uint64(1), v.MountSeq), winID, v.Popout, newWV)
}

func (a *app) buildWebViewport(mode string, v pluginsurface.View, resourceID string) {
	svc := a.webHost.Load()
	resID := strings.TrimSpace(resourceID)
	if svc == nil || resID == "" {
		return
	}
	if curSeq := svc.CurrentSurfaceMountSeq(a.webLease(v.PluginID), v.SurfaceID); curSeq > 0 && v.MountSeq > 0 && curSeq != v.MountSeq {
		return
	}
	var wv *mygo.WebView
	switch mode {
	case "preview":
		if h := svc.PreviewHost().LiveHandle(resID); h != nil && !h.IsDestroyed() {
			wv = h.WebView()
		}
	case "browser":
		sid := cmp.Or(strings.TrimSpace(v.SessionID), strings.TrimSpace(v.OwnerSessionID))
		if sid == "" && a.RT != nil {
			sid = strings.TrimSpace(a.RT.CurrentSessionID())
		}
		if h := svc.BrowserManager().HandleByID(sid, resID); h != nil {
			if mp, ok := h.(interface{ SetMounted(bool) }); ok {
				mp.SetMounted(true)
				ui.OnCleanup(func() { mp.SetMounted(false) })
			}
			if wvp, ok := h.(interface{ WebView() *mygo.WebView }); ok {
				wv = wvp.WebView()
			}
		}
	}
	if wv != nil && !wv.IsDestroyed() {
		ui.WebView(wv).Key("web-vp-"+mode+"-"+v.SurfaceID+"-"+resID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	}
}

func (a *app) webPreviewPosterBitmap(snapshotID string) *ui.Bitmap {
	svc := a.webHost.Load()
	if svc == nil {
		return nil
	}
	raw := svc.PreviewHost().PosterPNG(snapshotID)
	if len(raw) == 0 {
		return nil
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		return nil
	}
	return bmp
}

func (a *app) wrapWebSurfaceView(v pluginsurface.View, mode string) pluginsurface.View {
	baseCall := v.Call
	if baseCall == nil {
		return v
	}
	sid := cmp.Or(strings.TrimSpace(v.SessionID), strings.TrimSpace(v.OwnerSessionID))
	v.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		m := strings.TrimSpace(method)
		var actionID string
		if m == pluginapi.WebSurfaceRPCAction && len(bytes.TrimSpace(args)) > 0 {
			var req pluginapi.WebSurfaceActionRequest
			if json.Unmarshal(args, &req) == nil {
				actionID = strings.TrimSpace(req.ActionID)
			}
		}
		isEffect := m == pluginapi.WebSurfaceRPCAction || m == pluginapi.WebSurfaceRPCNavigate || m == pluginapi.WebSurfaceRPCTweaks
		baseCall(method, args, func(res json.RawMessage, err error) {
			if err == nil && isEffect && len(bytes.TrimSpace(res)) > 0 {
				var out pluginapi.WebSurfaceActionResponse
				if json.Unmarshal(res, &out) == nil {
					a.applyWebSurfaceActionEffects(sid, mode, actionID, out)
				}
			}
			if done != nil {
				done(res, err)
			}
		})
	}
	return v
}

func (a *app) openBrowserPanel(_ string) {
	if a == nil || !a.isPluginEnabled(webbrowser.PluginID) {
		return
	}
	a.openPluginSlot(webbrowser.PluginID, webbrowser.PanelSlotID)
}

func (a *app) openBrowserOmnibox(sessionID, cwd, raw string) {
	if a == nil || a.pluginUIMgr == nil || !a.isPluginEnabled(webbrowser.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), a.ActiveSessionID())
	a.openBrowserPanel(sid)
	params := map[string]string{"newTab": "true"}
	if cleanCWD := strings.TrimSpace(cwd); cleanCWD != "" {
		params["cwd"] = cleanCWD
	}
	a.dispatchWebSurfaceActionAsync(webbrowser.PluginID, a.webPanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID), sid, pluginapi.WebSurfaceActionRequest{
		ActionID: "omnibox", Text: raw, Params: params,
	})
}

func (a *app) openPreviewArtifact(sessionID, snapID string) {
	if a == nil || a.pluginUIMgr == nil || !a.isPluginEnabled(webpreview.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), a.ActiveSessionID())
	a.openPluginSlot(webpreview.PluginID, webpreview.PanelSlotID)
	a.dispatchWebSurfaceActionAsync(webpreview.PluginID, a.webPanelSurfaceID(webpreview.PluginID, webpreview.PanelSlotID), sid, pluginapi.WebSurfaceActionRequest{
		ActionID: "open_snapshot", ResourceID: strings.TrimSpace(snapID),
	})
}

// dispatchWebSurfaceActionAsync 在受生命周期约束的后台协程等待本次面板挂载提交后发起 web_surface.action RPC，
// 绑定真实 (instanceGeneration, mountSeq)，严禁早于挂载提交发 RPC 或在 UI 线程阻塞。
func (a *app) dispatchWebSurfaceActionAsync(pluginID, surfaceID, sessionID string, req pluginapi.WebSurfaceActionRequest) {
	if a.RT == nil || a.pluginUIMgr == nil {
		return
	}
	mgr := a.pluginUIMgr
	rt := a.RT
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), webPanelRPCTimeout)
		defer cancel()
		instGen, mountSeq, err := mgr.WaitSurfaceMounted(ctx, pluginID, surfaceID)
		if err != nil {
			return
		}
		req.MountSeq = mountSeq
		args, err := json.Marshal(req)
		if err != nil {
			return
		}
		rpcResp, rpcErr := mgr.InvokeUIRPCSync(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
			SurfaceID: surfaceID, Method: pluginapi.WebSurfaceRPCAction, SessionID: sessionID, Args: args,
		})
		var toastMsg string
		if rpcErr != nil {
			toastMsg = rpcErr.Error()
		} else {
			var res pluginapi.WebSurfaceActionResponse
			if json.Unmarshal(rpcResp.Result, &res) == nil && !res.OK && strings.TrimSpace(res.Message) != "" {
				toastMsg = strings.TrimSpace(res.Message)
			}
		}
		if toastMsg != "" {
			rt.Dispatch(func() { a.PushToast(ui.Toast{Title: toastMsg, Type: "error"}) })
		}
	})
}

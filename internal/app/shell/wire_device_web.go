// wire_device_web.go 装配纯契约内置插件 plume.preview / plume.browser、桌面 WebView 宿主服务 deskweb.Service、
// 零 PluginID 硬编码的 web_surface 原生视图回调及统一外链/面板/Omnibox/快照入口。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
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
	if a == nil {
		return nil
	}
	if existing := a.webHost.Load(); existing != nil {
		return existing
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = strings.TrimSpace(a.DataDir)
	}
	if dir == "" && a.RT != nil && a.RT.Data != nil {
		dir = strings.TrimSpace(a.RT.Data.DataDir)
	}
	svc := deskweb.NewService(deskweb.ServiceOptions{
		DataDir:    dir,
		PageDriver: driver,
		LifeCtx: func() context.Context {
			if a.RT != nil && a.RT.LifeCtx != nil {
				return a.RT.LifeCtx
			}
			return context.Background()
		},
		MainWindow: a.mainWin.Load,
		DefaultNewWebView: func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			win := a.mainWin.Load()
			if win == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			wv, err := win.NewWebView(opts)
			if err != nil {
				return nil, err
			}
			if wv == nil {
				return nil, deskweb.ErrDriverUnavailable
			}
			return wv, nil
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
			if a.RT == nil {
				return false
			}
			return a.RT.CallUI(ctx, fn)
		},
		PostUI: func(fn func()) {
			if a.RT != nil {
				a.RT.PostUI(fn)
			}
		},
		OnPreviewChange: func(sessionID, snapshotID string) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.DispatchNativeViewEvent(webpreview.PluginID, "", "web_surface.updated", map[string]any{
					"sessionId": sessionID, "snapshotId": snapshotID, "refresh": true,
				})
			}
		},
		OnBrowserChange: func() {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.DispatchNativeViewEvent(webbrowser.PluginID, "", "web_surface.updated", map[string]any{"refresh": true})
			}
			if a.RT != nil {
				a.RT.PostUI(func() { a.Signals.Notify(kit.DomainPanel) })
			}
		},
		OnBrowserPageMeta: func(sessionID, tabID string) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.DispatchNativeViewEvent(webbrowser.PluginID, "", "web_surface.updated", map[string]any{
					"sessionId": sessionID, "tabId": tabID, "refresh": true,
				})
			}
			if a.RT != nil {
				a.RT.PostUI(func() { a.Signals.Notify(kit.DomainPanel) })
			}
		},
		OnBrowserRevealPanel: func(sessionID string) {
			if a.RT != nil {
				a.RT.Dispatch(func() { a.openBrowserPanel(sessionID) })
			}
		},
		OnChromeSyncStatus: func(_ deskweb.ChromeSyncStatus) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.DispatchNativeViewEvent(webbrowser.PluginID, "", "web_surface.settings_updated", map[string]any{"refresh": true})
			}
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
	for _, sum := range a.Sessions {
		if sum.ID == sessionID && sum.Archived {
			return true
		}
	}
	return false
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

func (a *app) isContractPluginEnabled(pluginID string) bool {
	if a == nil {
		return false
	}
	rt := a.pluginRT.Load()
	if rt == nil {
		return false
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			return e.Status == "enabled"
		}
	}
	return false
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

// webPanelSurfaceID 解析插件在目录中声明的 web_surface 面板真实表面标识（ext:<pluginID>:<slotID>），
// 缺失目录项时回退到默认槽位拼装，保证与 pluginui 原生视图注册键完全对齐。
func (a *app) webPanelSurfaceID(pluginID, defaultSlotID string) string {
	pid := strings.TrimSpace(pluginID)
	slotID := strings.TrimSpace(defaultSlotID)
	if a != nil && pid != "" {
		if rt := a.pluginRT.Load(); rt != nil {
			for _, e := range rt.CatalogSnapshot() {
				if e.ID != pid {
					continue
				}
				for _, slot := range e.UISlots {
					if slot.Kind == pluginapi.UISlotPanel &&
						slot.NativeView == pluginapi.NativeViewWebSurface &&
						strings.TrimSpace(slot.ID) != "" {
						return "ext:" + pid + ":" + strings.TrimSpace(slot.ID)
					}
				}
				break
			}
		}
	}
	if pid == "" || strings.HasPrefix(slotID, "ext:") {
		return slotID
	}
	return "ext:" + pid + ":" + slotID
}

// handlePluginHTMLPublishEvent 先将事件派发至 pluginui 视图层，再按最小权限校验驱动桌面浏览器宿主。
func (a *app) handlePluginHTMLPublishEvent(pluginID, surfaceID, topic string, payload any) {
	if a == nil {
		return
	}
	// 因为 capimpl / state.sync 的空 surfaceID KV 广播仅面向 HTML WebView 的 plume.state.on 监听，
	// 对无 HTML 槽位的纯宿主原生插件透传会覆盖 nativePayloads 中已发布的 child_session / summary_card 状态。
	if rt := a.pluginRT.Load(); rt != nil && strings.TrimSpace(surfaceID) == "" && isPluginStateSyncTopic(topic) && !pluginHasHTMLSlots(rt, pluginID) {
		return
	}
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.DispatchHTMLEvent(pluginID, surfaceID, topic, payload)
	}
	trimmedTopic := strings.TrimSpace(topic)
	if !strings.HasPrefix(trimmedTopic, "web_surface.") {
		return
	}
	if !a.hasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) {
		return
	}
	a.handleBrowserSurfacePublishEvent(pluginID, surfaceID, trimmedTopic, payload)
}

type webInspectPollerEntry struct {
	pluginID string
	cancel   context.CancelFunc
	done     chan struct{}
}

func (a *app) cancelWebInspectPoller(sid string) {
	if a == nil {
		return
	}
	if prev, loaded := a.webInspectCancels.LoadAndDelete(sid); loaded {
		if entry, ok := prev.(*webInspectPollerEntry); ok && entry != nil && entry.cancel != nil {
			entry.cancel()
		}
	}
}

func (a *app) cancelWebInspectPollersByPlugin(pluginID string) {
	pid := strings.TrimSpace(pluginID)
	if a == nil || pid == "" {
		return
	}
	a.webInspectCancels.Range(func(k, v any) bool {
		entry, ok := v.(*webInspectPollerEntry)
		if !ok || entry == nil || entry.pluginID != pid {
			return true
		}
		if a.webInspectCancels.CompareAndDelete(k, v) && entry.cancel != nil {
			entry.cancel()
		}
		return true
	})
}

func (a *app) cancelAllWebInspectPollers() {
	if a == nil {
		return
	}
	a.webInspectCancels.Range(func(k, v any) bool {
		a.webInspectCancels.Delete(k)
		if entry, ok := v.(*webInspectPollerEntry); ok && entry != nil && entry.cancel != nil {
			entry.cancel()
		}
		return true
	})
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
	enabled := svc != nil && a.isContractPluginEnabled(webbrowser.PluginID)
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

// wireDeviceWebNativeView 将通用 web_surface 宿主原生视图渲染器接入 pluginUIMgr（零具体 PluginID 硬编码）。
func (a *app) wireDeviceWebNativeView() {
	if a == nil || a.pluginUIMgr == nil {
		return
	}
	pluginui.RegisterWebSurfaceNativeView(a.pluginUIMgr, a.deviceWebSurfaceDeps())
}

func (a *app) deviceWebSurfaceDeps() pluginui.WebSurfaceDeps {
	return pluginui.WebSurfaceDeps{
		SyncMount: func(pluginID, surfaceID string, isPanel bool, minSeq uint64,
			windowID string, popout bool, newWV func(mygo.WebViewOptions) *mygo.WebView,
		) (uint64, bool) {
			svc := a.webHost.Load()
			if svc == nil {
				return max(uint64(1), minSeq), false
			}
			return svc.SyncSurfaceMountSeq(a.webLease(pluginID), surfaceID, isPanel, minSeq, windowID, popout, newWV)
		},
		LiveWebView: func(mode, pluginID, sessionID, resourceID, surfaceID string, mountSeq uint64) *mygo.WebView {
			svc := a.webHost.Load()
			if svc == nil || strings.TrimSpace(resourceID) == "" {
				return nil
			}
			lease := a.webLease(pluginID)
			if curSeq := svc.CurrentSurfaceMountSeq(lease, surfaceID); curSeq > 0 && mountSeq > 0 && curSeq != mountSeq {
				return nil
			}
			switch strings.TrimSpace(mode) {
			case "preview":
				if h := svc.PreviewHost().LiveHandle(resourceID); h != nil && !h.IsDestroyed() {
					return h.WebView()
				}
			case "browser":
				sid := strings.TrimSpace(sessionID)
				if sid == "" && a.RT != nil {
					sid = strings.TrimSpace(a.RT.CurrentSessionID())
				}
				if h := svc.BrowserManager().HandleByID(sid, resourceID); h != nil {
					if wvp, ok := h.(interface{ WebView() *mygo.WebView }); ok {
						return wvp.WebView()
					}
				}
			}
			return nil
		},
		PosterBitmap: func(_, snapshotID string) *ui.Bitmap {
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
		},
		MarkUserGesture: func(_, snapshotID string) {
			if svc := a.webHost.Load(); svc != nil {
				svc.PreviewHost().MarkUserGesture(snapshotID)
			}
		},
		SetMounted: func(mode, _, sessionID, resourceID string, mounted bool) {
			if strings.TrimSpace(mode) != "browser" {
				return
			}
			svc := a.webHost.Load()
			if svc == nil {
				return
			}
			sid := strings.TrimSpace(sessionID)
			if sid == "" && a.RT != nil {
				sid = strings.TrimSpace(a.RT.CurrentSessionID())
			}
			if h := svc.BrowserManager().HandleByID(sid, resourceID); h != nil {
				if mp, ok := h.(interface{ SetMounted(bool) }); ok {
					mp.SetMounted(mounted)
				}
			}
		},
		IsAppBlurred: func() bool { return !a.hasAnyWindowFocused() },
		OpenSettings: func(section string) {
			sec := state.SettingsSectionID(strings.TrimSpace(section))
			if sec == "" {
				sec = state.SecPlugins
			}
			a.OpenSettings(sec)
		},
	}
}

// routeOpenURL 统一执行外链与本地单 .html 协议白名单检查，按优先级路由 LinkOpeners 并绝不将非 http/https 交给 OpenExternal。
func (a *app) routeOpenURL(rawURL, sessionID string, forceExternal bool) error {
	_, isLocal, err := deskweb.ValidateOpenURLScheme(rawURL)
	if err != nil {
		return err
	}
	if isLocal && forceExternal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	if a != nil && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		for _, opener := range a.RT.Ext.Plugins.LinkOpeners() {
			if opener == nil {
				continue
			}
			if handled, oErr := opener.OpenLink(rawURL, sessionID, forceExternal); handled {
				return oErr
			}
		}
	}
	if isLocal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	return a.defaultOpenExternalURL(rawURL, sessionID, forceExternal)
}

func (a *app) openBrowserPanel(_ string) {
	if a == nil || !a.isContractPluginEnabled(webbrowser.PluginID) {
		return
	}
	a.openPluginSlot(webbrowser.PluginID, webbrowser.PanelSlotID)
}

func (a *app) openBrowserOmnibox(sessionID, cwd, raw string) {
	if a == nil || a.pluginUIMgr == nil || !a.isContractPluginEnabled(webbrowser.PluginID) {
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
	if a == nil || a.pluginUIMgr == nil || !a.isContractPluginEnabled(webpreview.PluginID) {
		return
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), a.ActiveSessionID())
	a.openPluginSlot(webpreview.PluginID, webpreview.PanelSlotID)
	a.dispatchWebSurfaceActionAsync(webpreview.PluginID, a.webPanelSurfaceID(webpreview.PluginID, webpreview.PanelSlotID), sid, pluginapi.WebSurfaceActionRequest{
		ActionID: "open_snapshot", ResourceID: strings.TrimSpace(snapID),
	})
}

// dispatchWebSurfaceActionAsync 在受生命周期约束的后台协程发起 web_surface.action RPC，避免阻塞 UI 线程或重入 CallUI 死锁。
func (a *app) dispatchWebSurfaceActionAsync(pluginID, surfaceID, sessionID string, req pluginapi.WebSurfaceActionRequest) {
	args, err := json.Marshal(req)
	if err != nil || a.RT == nil || a.pluginUIMgr == nil {
		return
	}
	mgr := a.pluginUIMgr
	rt := a.RT
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), webPanelRPCTimeout)
		defer cancel()
		rpcResp, rpcErr := mgr.InvokeUIRPCSync(ctx, pluginID, pluginapi.UIRPCRequest{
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

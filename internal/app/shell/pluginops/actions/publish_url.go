// publish_url.go 承担插件 ui.publish 通用代际核验与分发、安全外链校验/路由，以及插件独立页与槽位导航。
package actions

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
)

// Publish 接收带真实实例代际标签的 ui.publish 视图事件：
// 先经 pluginruntime.Runtime 核验当前活跃实例代际，再分发至 pluginui.Manager 的原生与隔离 HTML 视图；
// 具备 CapBrowser 能力的 web_surface.* 事件进一步转交注入的 HandleWebPublishEvent 回调。
func (h *Host) Publish(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) {
	if h == nil || h.closed.Load() {
		return
	}
	var instGen uint64
	if rt := h.pluginRT(); rt != nil {
		var ok bool
		if instGen, ok = rt.MatchInstanceGenTag(pluginID, instanceGeneration); !ok {
			return
		}
	}
	nativeMatched := false
	if mgr := h.pluginUIMgr(); mgr != nil {
		nativeMatched = mgr.DispatchNativeViewEvent(pluginID, instanceGeneration, body)
		mgr.DispatchHTMLPublishEvent(pluginID, instanceGeneration, body)
	}
	trimmedTopic := strings.TrimSpace(body.Event)
	if !strings.HasPrefix(trimmedTopic, "web_surface.") || !h.HasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) {
		return
	}
	if h.deps.HandleWebPublishEvent != nil {
		h.deps.HandleWebPublishEvent(pluginID, instGen, body, nativeMatched)
	}
}

// HasEnabledPluginCapability 基于运行时目录快照核验指定插件处于启用态且声明了目标能力。
func (h *Host) HasEnabledPluginCapability(pluginID string, cap pluginapi.Capability) bool {
	pid := strings.TrimSpace(pluginID)
	want := strings.TrimSpace(string(cap))
	if h == nil || pid == "" || want == "" {
		return false
	}
	entry, ok := pluginCatalogEntry(h.pluginRT(), pid)
	return ok && entry.Status == "enabled" && slices.Contains(entry.Capabilities, want)
}

// ValidateSafeExternalURL 严格校验外链协议，仅放行具备有效 Host 的 http:// 与 https://，
// 拦截 file://、smb://、UNC 与脚本协议。
func ValidateSafeExternalURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("empty external url")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", fmt.Errorf("blocked unsafe external url: %q", trimmed)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid external url: %w", err)
	}
	if scheme := strings.ToLower(strings.TrimSpace(u.Scheme)); scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("blocked unsafe url scheme %q: only http/https allowed", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("invalid external url without host: %q", trimmed)
	}
	return trimmed, nil
}

// DefaultOpenExternalURL 在校验 http/https 安全协议后使用自定义外链回调或原生 Shell 打开外链。
func (h *Host) DefaultOpenExternalURL(rawURL, _ string, _ bool) error {
	cleanURL, err := ValidateSafeExternalURL(rawURL)
	if err != nil {
		return err
	}
	if h != nil && h.deps.App != nil && h.deps.App.OpenExternalURL != nil {
		return h.deps.App.OpenExternalURL(cleanURL)
	}
	if h.mainWindow() != nil {
		return mygo.Shell.OpenExternal(cleanURL)
	}
	return nil
}

// OpenURL 统一执行外链与本地单 .html 协议白名单检查，按优先级路由 extUI.OpenLink，
// 在异步 UI 运行态将插件 RPC 卸载至后台，避免内置浏览器建页 win.NewWebView -> MyGo.onMain 与 UI 主线程互等超时。
func (h *Host) OpenURL(rawURL, sessionID string, forceExternal bool) error {
	_, isLocal, err := deskweb.ValidateOpenURLScheme(rawURL)
	if err != nil {
		return err
	}
	if isLocal && forceExternal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	if extUI := h.extUI(); extUI != nil && !forceExternal && extUI.HasLinkOpener() {
		if rt := h.rt; rt != nil && rt.HasDispatch() {
			rt.Spawn(func() {
				handled, oErr := extUI.OpenLink(rawURL, sessionID, false)
				if handled {
					if oErr != nil {
						h.PushErrorToast(oErr.Error())
					}
					return
				}
				if isLocal {
					h.PushErrorToast((&deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}).Error())
					return
				}
				rt.PostUI(func() {
					if dErr := h.DefaultOpenExternalURL(rawURL, sessionID, false); dErr != nil {
						h.PushErrorToast(dErr.Error())
					}
				})
			})
			return nil
		}
		if handled, oErr := extUI.OpenLink(rawURL, sessionID, false); handled {
			return oErr
		}
	}
	if isLocal {
		return &deskweb.SchemeBlockedError{Scheme: "file", RawURL: rawURL}
	}
	return h.DefaultOpenExternalURL(rawURL, sessionID, forceExternal)
}

// ResolveActiveRailPageID 解析主窗当前激活的插件独立页标识；若处于扩展中心或目标页已注销则清空并返回空串。
// 须在 UI 主线程调用。
func (h *Host) ResolveActiveRailPageID() string {
	if h == nil || h.deps.App == nil {
		return ""
	}
	app := h.deps.App
	mainWin := app.MainWindow()
	if app.AgentRuntime.SidebarNav.IsExtensions() {
		mainWin.ActivePluginRailPage = ""
		return ""
	}
	if extUI := h.extUI(); mainWin.ActivePluginRailPage != "" && extUI != nil && extUI.HasRailPage(mainWin.ActivePluginRailPage) {
		return mainWin.ActivePluginRailPage
	}
	mainWin.ActivePluginRailPage = ""
	return ""
}

// OpenRailPage 切换主窗至指定插件活动栏独立页并广播布局与侧栏变更信号（须在 UI 主线程调用）。
func (h *Host) OpenRailPage(pageID string) {
	clean := strings.TrimSpace(pageID)
	if h == nil || h.deps.App == nil || clean == "" {
		return
	}
	h.deps.App.OpenPluginRailPage(clean)
	h.deps.App.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
}

// OpenPluginSlot 按插件起始页导航优先路由目标槽位；未命中时回落至校验归属的右侧面板槽位（须在 UI 主线程调用）。
func (h *Host) OpenPluginSlot(pluginID, slotID string) {
	slot := strings.TrimSpace(slotID)
	if h == nil || slot == "" {
		return
	}
	if extUI := h.extUI(); extUI != nil {
		nav := pluginui.StartPaneNavigator{
			OpenRailPage: h.OpenRailPage,
			OpenPanelKind: func(kind string) {
				if h.deps.LaunchPanelKind != nil {
					h.deps.LaunchPanelKind(state.PanelTabKind(kind))
				}
			},
			OpenSession: func(sid string) {
				if h.deps.OpenSession != nil {
					h.deps.OpenSession(sid)
				}
			},
			OpenURL: func(rawURL string) {
				// 起始页槽位点击触发外链导航时错误交由外链处理器或静默降级，不阻塞点击回调。
				_ = h.OpenURL(rawURL, h.activeSessionIDOnUI(), false)
			},
		}
		if extUI.NavigateStartPaneTarget(pluginui.StartPaneTarget{PluginID: pluginID, SlotID: slot}, nav) {
			return
		}
	}
	if kind := h.ResolvePanelKind(pluginID, slot); kind != "" && h.deps.LaunchPanelKind != nil {
		h.deps.LaunchPanelKind(kind)
	}
}

// OpenDevicePullRequestSlot 打开 plume.pull-requests 活动栏独立页（须在 UI 主线程调用）。
func (h *Host) OpenDevicePullRequestSlot(_ string) {
	h.OpenPluginSlot(vcspr.PluginID, vcspr.RailPageID)
}

// OpenHostRailPageIfRegistered 仅在目标归属当前 pluginID 且命中已注册独立页（且非面板标签）时导航。
// 须在 UI 主线程调用。
func (h *Host) OpenHostRailPageIfRegistered(pluginID, target string) bool {
	extUI := h.extUI()
	if extUI == nil {
		return false
	}
	extKey, ok := qualifyOwnedExtTarget(pluginID, target)
	if !ok || extUI.HasPanelKind(extKey) || !extUI.HasRailPage(extKey) {
		return false
	}
	h.OpenRailPage(extKey)
	return true
}

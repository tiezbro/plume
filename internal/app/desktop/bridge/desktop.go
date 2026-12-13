// desktop.go 负责桌面端深链接解析、界面语言切换、关窗隐藏托盘与原生系统集成初始化。
package bridge

import (
	"context"
	"net/url"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime"
)

// ParseDeepLinkSessionID 解析 plume://open-session?id=<sessionID>，允许已有会话使用的 ASCII 标识符。
func ParseDeepLinkSessionID(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "plume") || u.User != nil || u.Fragment != "" {
		return "", false
	}
	if !(strings.EqualFold(u.Host, "open-session") && (u.Path == "" || u.Path == "/") || u.Host == "" && strings.EqualFold(u.Path, "/open-session")) {
		return "", false
	}
	query, err := url.ParseQuery(u.RawQuery)
	ids := query["id"]
	if err != nil || len(ids) != 1 || len(ids[0]) == 0 || len(ids[0]) > 256 {
		return "", false
	}
	for _, c := range ids[0] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	return ids[0], true
}

// DeepLinkBuffer 在 MyGo 主线程缓存窗口就绪前的最后一个合法链接，Bind 后立即投递。
// 注册、Receive、Bind 与 Close 均由主线程调用，避免把启动期 Apple Event 丢在窗口装配之前。
type DeepLinkBuffer struct {
	pending string
	open    func(string)
	off     func()
}

// NewDeepLinkBuffer 必须在 App.Run 前调用，使冷启动链接先进入缓存。
func NewDeepLinkBuffer() *DeepLinkBuffer {
	b := &DeepLinkBuffer{}
	b.off = mygo.App.OnOpenURL(b.Receive)
	return b
}

// Receive 校验并投递链接，窗口尚未就绪时仅保留最后一个导航目标。
func (b *DeepLinkBuffer) Receive(raw string) {
	if _, ok := ParseDeepLinkSessionID(raw); !ok {
		return
	}
	if b.open != nil {
		b.open(raw)
		return
	}
	b.pending = raw
}

// Bind 接入窗口导航并重放启动期缓存。
func (b *DeepLinkBuffer) Bind(open func(string)) {
	b.open = open
	if b.pending != "" && open != nil {
		pending := b.pending
		b.pending = ""
		open(pending)
	}
}

// Close 注销 MyGo 订阅，释放窗口导航引用。
func (b *DeepLinkBuffer) Close() {
	if b.off != nil {
		b.off()
		b.off = nil
	}
	b.open = nil
	b.pending = ""
}

// DesktopBridge 集中管理主窗口的 MyGo 原生桌面能力：菜单栏、托盘、深链、文件拖放、系统通知、防休眠、多窗口协调与自动更新停止。
type DesktopBridge struct {
	window           *mygo.Window
	appHost          *state.HostBridgeState
	signals          *kit.UISignals
	mainWindow       func() *state.WindowScope
	sessions         func() []session.Summary
	openSettings     func(state.SettingsSectionID)
	closeSettings    func()
	view             *view
	host             *Host
	tray             *mygo.Tray
	quitting         bool
	hideAfterFS      bool
	stopUpdate       chan struct{}
	stopOnce         sync.Once
	offLocaleChanged func()
	offFocus         func()
	offBlur          func()
	offShow          func()
	offHide          func()
	offMinimize      func()
	offRestore       func()

	awakeMu      sync.Mutex
	awakeRelease func()
	awakeDisplay bool
}

// NewDesktopBridge 构造绑定指定窗口、窄化状态回调与宿主契约的原生桌面桥接器，不持有 *state.App。
func NewDesktopBridge(window *mygo.Window, a *state.App, h *Host) *DesktopBridge {
	host := h.orEmpty()
	b := &DesktopBridge{
		window:     window,
		host:       host,
		view:       newView(a, host),
		stopUpdate: make(chan struct{}),
	}
	if a != nil {
		b.appHost = &a.Host
		b.signals = &a.Signals
		b.mainWindow = a.MainWindow
		b.sessions = func() []session.Summary { return a.Sessions }
		b.openSettings = a.OpenSettings
		b.closeSettings = a.CloseSettings
	}
	return b
}

// shouldPreventMainWindowClose 判定点击关闭按钮时是否拦截为隐藏到托盘：
// 主动退出时直接放行；Windows 若系统托盘创建失败（hasTray == false）也必须放行，防止无托盘入口导致窗口彻底失联。
func shouldPreventMainWindowClose(goos string, quitting, hasTray bool) bool {
	if quitting {
		return false
	}
	if goos == "windows" && !hasTray {
		return false
	}
	return goos == "darwin" || goos == "windows"
}

type windowFocusTarget interface {
	IsFocused() bool
	OnFocus(func()) func()
	OnBlur(func()) func()
	Update(func())
}

// bindMainWindowFocusBridge 同步维护主窗口聚焦状态，并在获焦/失焦瞬间立即触发主窗与弹出窗重绘，
// 确保 ops/ssh、web/preview 等后台状态消费者在失焦当帧立刻感知。
func bindMainWindowFocusBridge(a *state.App, h *Host, win windowFocusTarget) (offFocus, offBlur func()) {
	host := h.orEmpty()
	var focusState atomic.Int32 // 0: 跟随原生 IsFocused, 1: 已获焦, -1: 已失焦
	a.Host.IsWindowFocused = func() bool {
		switch focusState.Load() {
		case 1:
			return true
		case -1:
			return false
		default:
			return win.IsFocused()
		}
	}
	offFocus = win.OnFocus(func() {
		focusState.Store(1)
		win.Update(func() {
			if host.OnMainWindowFocused != nil {
				host.OnMainWindowFocused()
			}
			if host.NotifyPopoutWindows != nil {
				host.NotifyPopoutWindows()
			}
			if a.Host.RefreshTray != nil {
				a.Host.RefreshTray()
			}
			a.Signals.Notify(kit.DomainOverlays)
		})
	})
	offBlur = win.OnBlur(func() {
		focusState.Store(-1)
		win.Update(func() {
			a.MainWindow().ShiftHeld = false
			if host.NotifyPopoutWindows != nil {
				host.NotifyPopoutWindows()
			}
			if a.Host.RefreshTray != nil {
				a.Host.RefreshTray()
			}
			a.Signals.Notify(kit.DomainOverlays)
		})
	})
	return offFocus, offBlur
}

// currentChosenLocale 返回用户手动选定的界面语言标签，跟随系统时返回 ""。
func (a *view) currentChosenLocale() string {
	if a.appHost == nil || a.appHost.ChosenLocale == nil {
		return ""
	}
	return a.appHost.ChosenLocale()
}

// changeLocale 切换界面语言；传 "" 表示跟随系统语言。
func (a *view) changeLocale(tag string) {
	if a.appHost == nil || a.appHost.SetLocale == nil {
		return
	}
	a.appHost.SetLocale(tag)
}

func SetupDesktopBridge(window *mygo.Window, a *state.App, h *Host, pluginRT *pluginruntime.Runtime, deepLinks *DeepLinkBuffer) *DesktopBridge {
	host := h.orEmpty()
	b := NewDesktopBridge(window, a, host)
	v := b.view

	showMain := func() {
		window.Show()
		window.Focus()
		b.refreshTrayMenu()
	}

	a.Host.MainWindowBounds = func() mygo.Rectangle { return window.Bounds() }
	a.Host.FocusMainWindow = showMain
	a.Host.MinimizeMainWindow = window.Minimize
	a.Host.ToggleMaximizeMainWindow = window.ToggleMaximize
	a.Host.CloseMainWindow = window.Close
	a.Host.NewWebView = window.NewWebView
	kit.PrewarmDesktopAppProbes(func() {
		select {
		case <-b.stopUpdate:
			return
		default:
		}
		window.Update(func() {
			a.Signals.Notify(kit.DomainEditors)
			if host.NotifyPopoutWindows != nil {
				host.NotifyPopoutWindows()
			}
		})
	})
	a.Host.OpenAtLogin = mygo.App.OpenAtLogin
	a.Host.SetOpenAtLogin = mygo.App.SetOpenAtLogin
	a.Host.ChosenLocale = mygo.App.ChosenLocale
	resolvePluginLocale := func(chosen string) string {
		if t := strings.TrimSpace(chosen); t != "" {
			return t
		}
		return locales.ActiveLocale()
	}
	if pluginRT != nil {
		pluginRT.SetLocale(resolvePluginLocale(mygo.App.ChosenLocale()))
	}
	a.Host.SetLocale = func(tag string) {
		mygo.App.SetLocale(tag)
		if pluginRT != nil {
			pluginRT.SetLocale(resolvePluginLocale(tag))
		}
	}

	openDeepLink := func(raw string) {
		if sid, ok := ParseDeepLinkSessionID(raw); ok {
			window.Update(func() {
				if _, exists := a.FindSession(sid); !exists {
					return
				}
				if v.hasBlockingNavModal(true, true) {
					showMain()
					return
				}
				a.CloseSettings()
				mainWin := a.MainWindow()
				mainWin.CmdK.Open = false
				mainWin.SyncCmdKSignals()
				mainWin.CloseTransientPopovers()
				a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				host.OpenSession(sid)
				showMain()
			})
		}
	}

	// 1. 窗口文件拖放 -> 按落点分发给终端、文件树或输入框附件。
	window.OnFileDrop(func(e *mygo.FileDropEvent) {
		if len(e.Paths) == 0 {
			return
		}
		paths := append([]string(nil), e.Paths...)
		x, y := float32(e.X), float32(e.Y)
		window.Update(func() { v.dispatchFileDrop(paths, x, y) })
	})
	// 1b. 订阅主窗口获焦/失焦事件：获焦时刷新外部命令与预览缓存，失焦时立即同步聚焦态并触发重绘。
	b.offFocus, b.offBlur = bindMainWindowFocusBridge(a, host, window)

	// 2. 系统通知钩子：遵循用户通知开关，且所有 Plume 窗口均不在前台时发送桌面通知，点击拉起窗口并跳转会话。
	a.Host.NotifyDesktop = func(sessionID, title, body string) {
		if !a.Prefs.NotificationsEnabled() || window.IsFocused() || callBool(host.HasFocusedPopoutWindow) || !mygo.NotificationsSupported() {
			return
		}
		n := mygo.NewNotification(mygo.NotificationOptions{
			ID:    "plume-session-" + sessionID,
			Title: title,
			Body:  body,
			Group: "plume-sessions",
		})
		n.OnClick(func() {
			window.Update(func() {
				if v.hasBlockingNavModal(true, true) {
					showMain()
					return
				}
				a.CloseSettings()
				mainWin := a.MainWindow()
				mainWin.CmdK.Open = false
				mainWin.SyncCmdKSignals()
				mainWin.CloseTransientPopovers()
				a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				host.OpenSession(sessionID)
				showMain()
			})
		})
		go func() { _ = n.Show() }()
	}

	// 3. 防休眠钩子：按策略档位（仅防系统休眠 / 防休眠且保持亮屏）持有或切换 KeepAwake，全部结束后释放。
	a.Host.SetKeepAwake = func(active, keepDisplay bool) {
		b.awakeMu.Lock()
		defer b.awakeMu.Unlock()
		if active {
			if b.awakeRelease != nil && b.awakeDisplay == keepDisplay {
				return
			}
			if b.awakeRelease != nil {
				b.awakeRelease()
				b.awakeRelease = nil
			}
			b.awakeRelease = mygo.Power.KeepAwake(locales.PowerKeepAwakeReason(), keepDisplay)
			b.awakeDisplay = keepDisplay
			return
		}
		if b.awakeRelease != nil {
			b.awakeRelease()
			b.awakeRelease = nil
			b.awakeDisplay = false
		}
	}

	// 4. 原生菜单栏：Windows 不挂应用菜单以防按 Alt 误弹原生菜单栏，由窗口根视图统一接管快捷键。
	if runtime.GOOS != "windows" {
		mygo.App.SetMenu(buildApplicationMenu(window, a, host, showMain))
	} else {
		window.SetAutoHideMenuBar(true)
	}

	// 5. 系统托盘（左键显隐 + 右键完整菜单）与关窗隐藏到托盘（macOS 与 Windows 统一保留后台任务与终端）。
	b.setupTray(showMain)
	b.offShow = window.OnShow(b.refreshTrayMenu)
	b.offHide = window.OnHide(b.refreshTrayMenu)
	b.offMinimize = window.OnMinimize(b.refreshTrayMenu)
	b.offRestore = window.OnRestore(b.refreshTrayMenu)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) { b.quitting = true })
		mygo.App.OnQuitCanceled(func() { b.quitting = false })
		window.OnLeaveFullScreen(func() {
			if b.hideAfterFS {
				b.hideAfterFS = false
				window.Hide()
				b.refreshTrayMenu()
			}
		})
		window.OnClose(func(e *mygo.CloseEvent) {
			if !shouldPreventMainWindowClose(runtime.GOOS, b.quitting, b.tray != nil) {
				return
			}
			e.PreventDefault()
			// macOS 全屏下直接 Hide 会留下黑屏空间，先退出全屏再隐藏。
			if runtime.GOOS == "darwin" && window.IsFullScreen() {
				b.hideAfterFS = true
				window.SetFullScreen(false)
				return
			}
			window.Hide()
			b.refreshTrayMenu()
		})
		if runtime.GOOS == "darwin" {
			mygo.App.OnActivate(func(hasVisibleWindows bool) {
				if !hasVisibleWindows {
					showMain()
				}
			})
		}
	}

	// 6. 语言变化时重建自定义标签的原生菜单栏与系统托盘菜单。
	b.offLocaleChanged = mygo.App.OnLocaleChanged(func(locale string) {
		m := locales.In(locale)
		if runtime.GOOS != "windows" {
			mygo.App.SetMenu(BuildApplicationMenuFor(m, window, a, host, showMain))
		}
		if b.tray != nil {
			b.tray.SetMenu(b.BuildTrayMenuFor(m, showMain))
		}
		window.Update(func() { a.Signals.Notify() })
		host.NotifyPopoutWindows()
	})

	// 7. 深链与二次启动唤醒。
	deepLinks.Bind(openDeepLink)
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		showMain()
		for _, arg := range args {
			if strings.HasPrefix(strings.ToLower(arg), "plume://") {
				openDeepLink(arg)
				break
			}
		}
	})

	window.OnClosed(func() {
		host.SaveCurrentSessionPanelState()
		for _, off := range []func(){
			b.offLocaleChanged, b.offFocus, b.offBlur, b.offShow, b.offHide, b.offMinimize, b.offRestore,
		} {
			if off != nil {
				off()
			}
		}
		b.stopOnce.Do(func() { close(b.stopUpdate) })
		a.Host.SetKeepAwake(false, false)
		host.CloseAllSessionTerminals()
		if pluginRT != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = pluginRT.Close(ctx)
		}
	})
	go host.StartAutoUpdateLoop(b.stopUpdate)
	return b
}

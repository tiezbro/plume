// Package onboarding 实现 Plume 首次启动的极简液态玻璃开始页与 1:1 复刻 LiquidGlass 的全屏波面转场。
// entry.go 定义跨大域最小 Host 契约、首次弹出判定、打开入口及主视图挂载入口。
package onboarding

import (
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

// Host 封装开始页所需的最小跨大域回调，由 internal/app/shell 统一装配。
type Host struct {
	SetGlobalShortcutsSuspended func(suspended bool)
	BuildWindowsCaptionButtons  func(height float32)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	reduceMotion func() bool
	complete     func()
	close        func()
	host         *Host
	st           *State
}

// ShouldAutoShow 判定桌面进程启动时是否应自动展示液态玻璃开始页。
// 支持 PLUME_SHOW_ONBOARDING=1 强制预览与 PLUME_SKIP_ONBOARDING=1 跳过。
func ShouldAutoShow(prefs state.Preferences) bool {
	if envTruthy(os.Getenv("PLUME_SHOW_ONBOARDING")) {
		return true
	}
	if envTruthy(os.Getenv("PLUME_SKIP_ONBOARDING")) {
		return false
	}
	return !prefs.OnboardingCompleted
}

func envTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Open 打开或重放极简液态玻璃开始页。
func Open(a *state.App, st *State, now time.Time) {
	if a == nil || st == nil {
		return
	}
	mainWin := a.MainWindow()
	mainWin.CloseTransientPopovers()
	a.CloseSettings()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	mainWin.OnboardingOpen = true
	st.Reset(now)
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

// IsActive 报告开始页或全屏液态玻璃波面转场是否正在显示。
func IsActive(a *state.App, st *State) bool {
	if a != nil && a.MainWindow().OnboardingOpen {
		return true
	}
	return st != nil && st.Wave.Active
}

// BuildOnboardingLayer 在主窗口最顶层渲染极简液态玻璃开始页与全屏波面转场。
func BuildOnboardingLayer(a *state.App, h *Host, st *State) {
	if a == nil || st == nil {
		return
	}
	host := h.orEmpty()
	ui.Show(func() bool {
		a.Signals.Watch(kit.DomainOverlays)
		return IsActive(a, st)
	}, func() {
		(&view{host: host, st: st, reduceMotion: a.WatchReduceMotion,
			complete: func() {
				if !a.Prefs.OnboardingCompleted {
					a.Prefs.OnboardingCompleted = true
					a.SavePreferences()
				}
			},
			close: func() {
				a.MainWindow().OnboardingOpen = false
				a.Signals.Notify(kit.DomainOverlays)
			},
		}).buildRoot()
	})
}

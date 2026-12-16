// Package onboarding 实现 Plume 首次启动的极简液态玻璃开始页与 1:1 复刻 LiquidGlass 的全屏波面转场。
// entry.go 定义跨大域最小 Host 契约、首次弹出判定、打开入口及主视图挂载入口。
package onboarding

import (
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
)

// Host 封装开始页所需的最小跨大域回调与状态信号，由 internal/app/shell 统一装配。
type Host struct {
	Signals                     *kit.UISignals
	SetGlobalShortcutsSuspended func(suspended bool)
	BuildWindowsCaptionButtons  func(height float32)
	WatchReduceMotion           func() bool
	IsOpen                      func() bool
	SetOpen                     func(open bool)
	PrepareOpen                 func()
	CompleteOnboarding          func()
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
func ShouldAutoShow(onboardingCompleted bool) bool {
	if envTruthy(os.Getenv("PLUME_SHOW_ONBOARDING")) {
		return true
	}
	if envTruthy(os.Getenv("PLUME_SKIP_ONBOARDING")) {
		return false
	}
	return !onboardingCompleted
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
func Open(h *Host, st *State, now time.Time) {
	if h == nil || st == nil {
		return
	}
	if h.PrepareOpen != nil {
		h.PrepareOpen()
	}
	if h.SetOpen != nil {
		h.SetOpen(true)
	}
	st.Reset(now)
	if h.Signals != nil {
		h.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	}
}

// IsActive 报告开始页或全屏液态玻璃波面转场是否正在显示。
func IsActive(h *Host, st *State) bool {
	if h != nil && h.IsOpen != nil && h.IsOpen() {
		return true
	}
	return st != nil && st.Wave.Active
}

// BuildOnboardingLayer 在主窗口最顶层渲染极简液态玻璃开始页与全屏波面转场。
func BuildOnboardingLayer(h *Host, st *State) {
	if st == nil {
		return
	}
	host := h.orEmpty()
	ui.Show(func() bool {
		if host.Signals != nil {
			host.Signals.Watch(kit.DomainOverlays)
		}
		return IsActive(host, st)
	}, func() {
		(&view{
			host: host,
			st:   st,
			reduceMotion: func() bool {
				return host.WatchReduceMotion != nil && host.WatchReduceMotion()
			},
			complete: func() {
				if host.CompleteOnboarding != nil {
					host.CompleteOnboarding()
				}
			},
			close: func() {
				if host.SetOpen != nil {
					host.SetOpen(false)
				}
				if host.Signals != nil {
					host.Signals.Notify(kit.DomainOverlays)
				}
			},
		}).buildRoot()
	})
}

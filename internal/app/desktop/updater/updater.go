// updater.go 封装应用内在线增量更新状态机、真断点续传暂停/继续、差分回退全量、周期性后台巡检、小包预下载与退出刷盘。
package updater

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform/ota"
)

const (
	// AutoPreDownloadMaxBytes 限制后台静默预下载自动触发的最大增量补丁体积（16 MiB）。
	AutoPreDownloadMaxBytes int64 = 16 << 20
	// DefaultShutdownFlushTimeout 是应用退出时等待下载协程刷盘 .part/.meta 的默认上限。
	DefaultShutdownFlushTimeout = 1500 * time.Millisecond
)

type mygoRelease struct {
	up *mygo.Update
}

func (r mygoRelease) Version() string { return r.up.Version }
func (r mygoRelease) Notes() string   { return r.up.Notes }
func (r mygoRelease) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return r.up.Install(ctx, progress)
}

// MygoUpdaterAdapter 适配 MyGo 内置更新器，作为未注入独立 OTA 清单时的兼容回退实现。
type MygoUpdaterAdapter struct{}

func (MygoUpdaterAdapter) Enabled() bool { return mygo.Updater.Enabled() }

func (MygoUpdaterAdapter) Check(ctx context.Context) (state.UpdateRelease, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil || up == nil {
		return nil, err
	}
	return mygoRelease{up: up}, nil
}

func (MygoUpdaterAdapter) Relaunch() {
	mygo.App.Relaunch()
}

func (a *view) resolvedUpdater() state.AppUpdater {
	if a.appHost.Updater != nil {
		return a.appHost.Updater
	}
	return MygoUpdaterAdapter{}
}

func (a *view) lifecycleContext() context.Context {
	if a.rt != nil && a.rt.LifeCtx != nil {
		return a.rt.LifeCtx
	}
	return context.Background()
}

func (a *view) appVersionString() string {
	if v := mygo.App.Version(); v != "" {
		return v
	}
	return "0.3.1"
}

func (a *view) hasUpdateIndicator() bool {
	return a.appHost.Upd.Status == state.UpdateAvailable ||
		a.appHost.Upd.Status == state.UpdateDownloading ||
		a.appHost.Upd.Status == state.UpdatePaused ||
		a.appHost.Upd.Status == state.UpdateReady
}

func (a *view) hasHeaderUpdatePill() bool {
	if a.appHost == nil {
		return false
	}
	if a.hasUpdateIndicator() {
		return true
	}
	// 已发现新版本并在下载或安装阶段出错时保留顶栏胶囊与轻浮层供一键重试；
	// 后台静默检查更新本身失败（无已知新版本）时保持隐藏，避免静默打扰。
	return a.appHost.Upd.Status == state.UpdateError &&
		(a.appHost.Upd.Release != nil || strings.TrimSpace(a.appHost.Upd.Version) != "")
}

func (a *view) updateProgressRatio() float32 {
	total := a.appHost.Upd.EffectiveTotalBytes()
	if total <= 0 {
		return 0
	}
	r := float32(a.appHost.Upd.Downloaded) / float32(total)
	return min(max(r, 0), 1)
}

func (a *view) openAboutAndCheckUpdates() {
	a.openSettings(state.SecAbout)
	a.checkForUpdates(true)
}

func (a *view) setUpdateChannel(channel string) {
	norm := string(ota.NormalizeChannel(channel))
	prev := a.prefs.ResolvedUpdateChannel()
	a.prefs.UpdateChannel = norm
	a.appHost.Upd.Channel = norm
	a.savePreferences()

	if prev == norm {
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		return
	}
	// 正在下载或暂停中切换渠道时先持久化偏好，避免强行中断用户当前下载。
	if a.appHost.Upd.Status == state.UpdateDownloading || a.appHost.Upd.Status == state.UpdatePaused {
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		return
	}
	a.appHost.Upd.OpGen++
	if a.appHost.Upd.Cancel != nil {
		cancel := a.appHost.Upd.Cancel
		a.appHost.Upd.Cancel = nil
		cancel()
	}
	a.clearDiscoveredReleaseState()
	a.appHost.Upd.Status = state.UpdateIdle
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)

	if a.resolvedUpdater().Enabled() {
		a.checkForUpdates(false)
	}
}

func (a *view) clearDiscoveredReleaseState() {
	u := &a.appHost.Upd
	u.Release = nil
	u.Version = ""
	u.Notes = ""
	u.ErrText = ""
	u.Phase = state.UpdatePhaseNone
	u.Downloaded = 0
	u.Total = 0
	u.SpeedBytesPerSec = 0
	u.IsDelta = false
	u.FullSize = 0
	u.DeltaSize = 0
	u.SavedBytes = 0
	u.SavedPercent = 0
	u.Resumed = false
	u.FallbackUsed = false
	u.FallbackReason = ""
	u.PreDownloaded = false
	u.AutoPreDownload = false
	u.Paused = false
}

func (a *view) checkForUpdates(manual bool) {
	if a.appHost.Upd.Status == state.UpdateChecking || a.appHost.Upd.Status == state.UpdateDownloading || a.appHost.Upd.Status == state.UpdatePaused {
		return
	}
	upd := a.resolvedUpdater()
	channel := a.prefs.ResolvedUpdateChannel()
	a.appHost.Upd.Channel = channel
	if !upd.Enabled() {
		a.appHost.Upd.Status = state.UpdateUnsupported
		a.appHost.Upd.Phase = state.UpdatePhaseNone
		a.appHost.Upd.ErrText = ""
		a.appHost.Upd.CheckedAt = time.Now()
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		if manual {
			a.pushToast(ui.Toast{Title: locales.UpdaterUnsupportedToast(), Type: "info"})
		}
		return
	}

	ctx, cancel := context.WithTimeout(a.lifecycleContext(), 20*time.Second)
	a.appHost.Upd.OpGen++
	gen := a.appHost.Upd.OpGen
	a.appHost.Upd.Cancel = cancel
	a.appHost.Upd.Status = state.UpdateChecking
	a.appHost.Upd.Phase = state.UpdatePhaseChecking
	a.appHost.Upd.ErrText = ""
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
	rt := a.rt

	go func() {
		var (
			rel state.UpdateRelease
			err error
		)
		if chUpd, ok := upd.(state.ChannelAppUpdater); ok {
			rel, err = chUpd.CheckForChannel(ctx, channel)
		} else {
			rel, err = upd.Check(ctx)
		}
		cancel()
		rt.PostUI(func() {
			if a.appHost.Upd.OpGen != gen {
				return
			}
			defer a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
			a.appHost.Upd.Cancel = nil
			a.appHost.Upd.CheckedAt = time.Now()
			if err != nil {
				if errors.Is(err, context.Canceled) {
					a.appHost.Upd.Status = state.UpdateIdle
					a.appHost.Upd.Phase = state.UpdatePhaseNone
					return
				}
				if errors.Is(err, mygo.ErrUpdatesDisabled) {
					a.appHost.Upd.Status = state.UpdateUnsupported
					a.appHost.Upd.Phase = state.UpdatePhaseNone
					a.appHost.Upd.ErrText = ""
					return
				}
				a.appHost.Upd.Status = state.UpdateError
				a.appHost.Upd.Phase = state.UpdatePhaseNone
				a.appHost.Upd.ErrText = err.Error()
				if manual {
					a.pushToast(ui.Toast{Title: locales.UpdaterCheckFailedToast(err.Error()), Type: "error"})
				}
				return
			}
			if rel == nil {
				a.clearDiscoveredReleaseState()
				a.appHost.Upd.Status = state.UpdateUpToDate
				if manual {
					a.pushToast(ui.Toast{Title: locales.UpdaterUpToDateToast(), Type: "success"})
				}
				return
			}
			a.applyDiscoveredRelease(rel, manual)
		})
	}()
}

func (a *view) applyDiscoveredRelease(rel state.UpdateRelease, manual bool) {
	u := &a.appHost.Upd
	sameVersion := u.Version != "" && u.Version == rel.Version()
	if sameVersion && u.Status == state.UpdateReady {
		u.Phase = state.UpdatePhaseReady
		return
	}

	var meta state.UpdateReleaseMeta
	if deltaRel, ok := rel.(state.DeltaUpdateRelease); ok {
		meta = deltaRel.Metadata()
	}

	u.Status = state.UpdateAvailable
	u.Phase = state.UpdatePhaseNone
	u.Release = rel
	u.Version = rel.Version()
	u.Notes = rel.Notes()
	u.ErrText = ""
	if meta.Channel != "" {
		u.Channel = meta.Channel
	}
	u.IsDelta = meta.IsDelta
	u.FullSize = meta.FullSize
	u.DeltaSize = meta.DeltaSize
	u.SavedBytes = meta.SavedBytes
	u.SavedPercent = meta.SavedPercent

	if !sameVersion {
		u.Downloaded = 0
		u.SpeedBytesPerSec = 0
		u.Resumed = false
		u.FallbackUsed = false
		u.FallbackReason = ""
		u.PreDownloaded = false
		u.AutoPreDownload = false
	}
	if u.IsDelta && u.DeltaSize > 0 {
		u.Total = u.DeltaSize
	} else if u.FullSize > 0 {
		u.Total = u.FullSize
	} else if !sameVersion {
		u.Total = 0
	}

	// 后台静默巡检命中轻量增量补丁时自动静默预下载，完成后非打扰提示用户重启即可生效。
	if !manual && u.IsDelta && u.DeltaSize > 0 && u.DeltaSize <= AutoPreDownloadMaxBytes {
		a.startPendingDownload(u.Downloaded > 0, true)
		return
	}
	if manual {
		a.pushToast(ui.Toast{Title: locales.SettingsAboutStatusAvailable(u.Version), Type: "info"})
	}
}

func (a *view) pausePendingUpdate() {
	if a.appHost.Upd.Status != state.UpdateDownloading {
		return
	}
	a.appHost.Upd.OpGen++
	a.appHost.Upd.Paused = true
	a.appHost.Upd.Status = state.UpdatePaused
	a.appHost.Upd.SpeedBytesPerSec = 0
	if a.appHost.Upd.Cancel != nil {
		cancel := a.appHost.Upd.Cancel
		a.appHost.Upd.Cancel = nil
		cancel()
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
}

func (a *view) cancelPendingUpdate() {
	if a.appHost.Upd.Status != state.UpdateDownloading && a.appHost.Upd.Status != state.UpdatePaused {
		return
	}
	a.appHost.Upd.OpGen++
	cancelGen := a.appHost.Upd.OpGen
	prevDone := a.appHost.Upd.ActiveDone
	rel := a.appHost.Upd.Release

	a.appHost.Upd.Paused = false
	a.appHost.Upd.AutoPreDownload = false
	a.appHost.Upd.PreDownloaded = false
	if a.appHost.Upd.Cancel != nil {
		cancel := a.appHost.Upd.Cancel
		a.appHost.Upd.Cancel = nil
		cancel()
	}
	a.appHost.Upd.Status = state.UpdateAvailable
	a.appHost.Upd.Phase = state.UpdatePhaseNone
	a.appHost.Upd.ErrText = ""
	a.appHost.Upd.Downloaded = 0
	a.appHost.Upd.SpeedBytesPerSec = 0
	a.appHost.Upd.Resumed = false
	a.appHost.Upd.FallbackUsed = false
	a.appHost.Upd.FallbackReason = ""
	if a.appHost.Upd.DeltaSize > 0 {
		a.appHost.Upd.IsDelta = true
		a.appHost.Upd.Total = a.appHost.Upd.DeltaSize
	} else if a.appHost.Upd.FullSize > 0 {
		a.appHost.Upd.Total = a.appHost.Upd.FullSize
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)

	// 用户显式取消后，在旧下载协程完全退出且无新下载覆盖时清理暂存 .part/.meta 分片。
	if deltaRel, ok := rel.(state.DeltaUpdateRelease); ok {
		rt := a.rt
		go func() {
			if prevDone != nil {
				select {
				case <-prevDone:
				case <-time.After(time.Second):
				}
			}
			shouldReset := true
			if rt != nil {
				shouldReset = false
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				rt.CallUI(ctx, func() {
					shouldReset = a.appHost.Upd.OpGen == cancelGen
				})
				cancel()
			}
			if shouldReset {
				_ = deltaRel.ResetDownloadState()
			}
		}()
	}
}

func (a *view) resumePendingUpdate() {
	if a.appHost.Upd.Release == nil {
		return
	}
	if a.appHost.Upd.Status != state.UpdatePaused && a.appHost.Upd.Status != state.UpdateAvailable {
		return
	}
	a.appHost.Upd.Paused = false
	a.startPendingDownload(true, false)
}

func (a *view) installPendingUpdate() {
	if a.appHost.Upd.Release == nil || a.appHost.Upd.Status == state.UpdateDownloading {
		return
	}
	resume := a.appHost.Upd.Status == state.UpdatePaused || a.appHost.Upd.Downloaded > 0
	a.startPendingDownload(resume, false)
}

func (a *view) startPendingDownload(resume, background bool) {
	if a.appHost.Upd.Release == nil || a.appHost.Upd.Status == state.UpdateDownloading {
		return
	}
	rel := a.appHost.Upd.Release
	prevDone := a.appHost.Upd.ActiveDone
	ctx, cancel := context.WithCancel(a.lifecycleContext())
	done := make(chan struct{})

	a.appHost.Upd.OpGen++
	gen := a.appHost.Upd.OpGen
	a.appHost.Upd.Cancel = cancel
	a.appHost.Upd.ActiveDone = done
	a.appHost.Upd.Paused = false
	a.appHost.Upd.Status = state.UpdateDownloading
	a.appHost.Upd.ErrText = ""
	a.appHost.Upd.SpeedBytesPerSec = 0
	a.appHost.Upd.AutoPreDownload = background
	if !resume {
		a.appHost.Upd.Downloaded = 0
		a.appHost.Upd.Resumed = false
		a.appHost.Upd.FallbackUsed = false
		a.appHost.Upd.FallbackReason = ""
		a.appHost.Upd.PreDownloaded = false
		if a.appHost.Upd.IsDelta && a.appHost.Upd.DeltaSize > 0 {
			a.appHost.Upd.Total = a.appHost.Upd.DeltaSize
			a.appHost.Upd.Phase = state.UpdatePhaseDownloadingPatch
		} else {
			if a.appHost.Upd.FullSize > 0 {
				a.appHost.Upd.Total = a.appHost.Upd.FullSize
			} else {
				a.appHost.Upd.Total = 0
			}
			a.appHost.Upd.Phase = state.UpdatePhaseDownloadingFull
		}
	} else if a.appHost.Upd.Phase == state.UpdatePhaseNone {
		if a.appHost.Upd.IsDelta && !a.appHost.Upd.FallbackUsed {
			a.appHost.Upd.Phase = state.UpdatePhaseDownloadingPatch
		} else {
			a.appHost.Upd.Phase = state.UpdatePhaseDownloadingFull
		}
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
	rt := a.rt

	go func() {
		defer close(done)
		// 若刚执行过暂停并立即继续，等待上一个取消中的下载协程完成 .part/.meta 刷盘，避免并发操作同一分片文件。
		if prevDone != nil {
			select {
			case <-prevDone:
			case <-ctx.Done():
				cancel()
				return
			case <-time.After(time.Second):
			}
		}

		var (
			lastTick  time.Time
			lastPhase state.UpdatePhase
			hadBytes  bool
			err       error
		)
		emitProgress := func(p state.UpdateProgress) {
			now := time.Now()
			if p.Phase == state.UpdatePhaseFallbackFull {
				hadBytes = false
			}
			firstBytes := !hadBytes && p.Downloaded > 0
			phaseChanged := p.Phase != lastPhase || p.FallbackUsed
			finished := p.Total > 0 && p.Downloaded >= p.Total
			if !firstBytes && !phaseChanged && !finished && now.Sub(lastTick) < 80*time.Millisecond {
				return
			}
			lastTick = now
			lastPhase = p.Phase
			if p.Downloaded > 0 {
				hadBytes = true
			}
			snap := p
			rt.PostUI(func() {
				if a.appHost.Upd.OpGen != gen {
					return
				}
				a.applyProgressUpdate(snap)
			})
		}

		if deltaRel, ok := rel.(state.DeltaUpdateRelease); ok {
			err = deltaRel.PrepareWithProgress(ctx, emitProgress)
		} else {
			err = rel.Install(ctx, func(downloaded, total int64) {
				emitProgress(state.UpdateProgress{
					Phase:      state.UpdatePhaseDownloadingFull,
					Downloaded: downloaded,
					Total:      total,
				})
			})
		}
		cancel()
		rt.PostUI(func() {
			if a.appHost.Upd.ActiveDone == done {
				a.appHost.Upd.ActiveDone = nil
			}
			// 仅当世代号仍匹配时结算，彻底杜绝旧下载协程覆盖新继续/取消后的状态与 Cancel 句柄。
			if a.appHost.Upd.OpGen != gen {
				return
			}
			a.finishPendingDownload(err, background)
		})
	}()
}

func (a *view) applyProgressUpdate(p state.UpdateProgress) {
	u := &a.appHost.Upd
	if p.Phase != state.UpdatePhaseNone {
		u.Phase = p.Phase
	}
	if p.FallbackUsed {
		u.FallbackUsed = true
		if p.FallbackReason != "" {
			u.FallbackReason = p.FallbackReason
		}
		u.IsDelta = false
		if p.Total > 0 {
			u.Total = p.Total
		}
		if p.Phase == state.UpdatePhaseFallbackFull {
			u.Downloaded = p.Downloaded
			u.SpeedBytesPerSec = 0
		} else {
			if p.Downloaded > 0 || u.Downloaded == 0 {
				u.Downloaded = p.Downloaded
			}
			u.SpeedBytesPerSec = p.BytesPerSec
		}
	} else {
		if p.Total > 0 {
			u.Total = p.Total
		}
		// 续传首帧 L0 引擎会发送 Downloaded=0 的阶段启动事件，此时保留已下载偏移避免进度闪烁归零。
		if p.Downloaded > 0 || u.Downloaded == 0 {
			u.Downloaded = p.Downloaded
		}
		u.SpeedBytesPerSec = p.BytesPerSec
	}
	if p.Resumed {
		u.Resumed = true
	}
	if p.SavedBytes > 0 {
		u.SavedBytes = p.SavedBytes
	}
	if p.SavedPercent > 0 {
		u.SavedPercent = p.SavedPercent
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
}

func (a *view) finishPendingDownload(err error, background bool) {
	defer a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
	u := &a.appHost.Upd
	u.Cancel = nil
	u.SpeedBytesPerSec = 0
	if err != nil {
		if errors.Is(err, context.Canceled) {
			if u.Paused {
				u.Status = state.UpdatePaused
				u.ErrText = ""
				return
			}
			u.Status = state.UpdateAvailable
			u.Phase = state.UpdatePhaseNone
			u.ErrText = ""
			return
		}
		u.Paused = false
		u.AutoPreDownload = false
		if background {
			// 后台静默预下载偶发网络失败时不打扰用户，静默回落为可手动下载状态。
			u.Status = state.UpdateAvailable
			u.Phase = state.UpdatePhaseNone
			u.ErrText = ""
			return
		}
		u.Status = state.UpdateError
		u.Phase = state.UpdatePhaseNone
		u.ErrText = err.Error()
		a.pushToast(ui.Toast{Title: locales.UpdaterDownloadFailedToast(err.Error()), Type: "error"})
		return
	}
	u.Paused = false
	u.Status = state.UpdateReady
	u.Phase = state.UpdatePhaseReady
	u.PreDownloaded = background
	u.AutoPreDownload = false
	if total := u.EffectiveTotalBytes(); total > 0 {
		u.Total = total
		u.Downloaded = total
	}
	if background {
		a.pushToast(ui.Toast{
			Title:    locales.UpdaterPreDownloadedToast(u.Version),
			Type:     "success",
			Action:   locales.UpdaterButtonRelaunchApply(),
			OnAction: func() { a.relaunchForUpdate() },
		})
		return
	}
	a.pushToast(ui.Toast{
		Title:    locales.SettingsAboutStatusReady(u.Version),
		Type:     "success",
		Action:   locales.SettingsAboutButtonRelaunch(),
		OnAction: func() { a.relaunchForUpdate() },
	})
}

func (a *view) relaunchForUpdate() {
	if deltaRel, ok := a.appHost.Upd.Release.(state.DeltaUpdateRelease); ok {
		if a.appHost.Upd.Phase == state.UpdatePhaseInstalling {
			return
		}
		a.appHost.Upd.Phase = state.UpdatePhaseInstalling
		a.appHost.Upd.ErrText = ""
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		rt := a.rt
		ctx := a.lifecycleContext()
		go func() {
			err := deltaRel.ApplyAndRelaunch(ctx)
			if err != nil {
				rt.PostUI(func() {
					a.appHost.Upd.Status = state.UpdateError
					a.appHost.Upd.Phase = state.UpdatePhaseNone
					a.appHost.Upd.ErrText = err.Error()
					a.pushToast(ui.Toast{Title: locales.UpdaterInstallFailedToast(err.Error()), Type: "error"})
					a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
				})
			}
		}()
		return
	}
	a.resolvedUpdater().Relaunch()
}

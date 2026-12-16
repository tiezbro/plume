// surface_skeleton.go 为冷启动中的隔离 HTML 插件视图提供原生统一骨架屏覆盖层，
// 绘制于 ui.WebView 的 scene.OpHole 之后以彻底消除首帧白框闪烁，就绪后以 180ms 丝滑淡出卸载并严格 0fps 停钟。
package pluginui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	// usageSettingsInitialHeight 贴近使用统计页真实全量高度，避免首次就绪时外层设置滚动条剧烈抽搐。
	usageSettingsInitialHeight float32 = 1180
	surfaceSkeletonFadeDur             = 180 * time.Millisecond
	surfaceReadyFallbackDelay          = 900 * time.Millisecond
	surfaceReadyHardTimeout            = 2500 * time.Millisecond
	nativeSlotReadyGrace               = 1500 * time.Millisecond
)

// IsSurfaceReady 报告指定隔离 HTML 视图是否已完成首帧就绪上报（就绪前由原生统一骨架屏覆盖防白框）。
func (m *Manager) IsSurfaceReady(surfaceID string) bool {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	m.mu.RLock()
	inst := m.st.instances[surfaceID]
	ready := inst != nil && inst.ready
	m.mu.RUnlock()
	return ready
}

// MarkSurfaceReady 标记指定隔离 HTML 视图已完成首帧绘制，解锁后通知 Retained 视图撤除原生骨架遮罩。
func (m *Manager) MarkSurfaceReady(surfaceID string) {
	m.markSurfaceReadyForSeq(surfaceID, 0)
}

func (m *Manager) markSurfaceReadyForSeq(surfaceID string, mountSeq uint64) {
	if surfaceID = strings.TrimSpace(surfaceID); m == nil || m.st == nil || surfaceID == "" {
		return
	}
	changed := false
	m.mu.Lock()
	if !m.st.closed {
		if inst := m.st.instances[surfaceID]; inst != nil && !inst.ready && (mountSeq == 0 || inst.mountSeq == mountSeq) {
			inst.ready = true
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.invalidate()
	}
}

// attachSurfaceReadyGuard 为真实 WebView 挂载安全兜底阀：若页面脚本异常或未主动调用 window.plume.ready()，
// 在加载完成后的短兜底延迟或硬超时到期后自动放行，严防永久停留在原生骨架屏；所有监听与计时器严格随 mountCtx 回收。
func (m *Manager) attachSurfaceReadyGuard(mountCtx context.Context, wv *mygo.WebView, surfaceID string, mountSeq uint64) {
	if wv == nil || mountCtx == nil {
		return
	}
	pg := wv.Page()
	if pg == nil {
		return
	}
	var offFinish, offFail atomic.Pointer[func()]
	cleanup := func() {
		if fn := offFinish.Swap(nil); fn != nil && *fn != nil {
			(*fn)()
		}
		if fn := offFail.Swap(nil); fn != nil && *fn != nil {
			(*fn)()
		}
	}
	scheduleFallback := func(delay time.Duration) {
		if delay <= 0 {
			m.markSurfaceReadyForSeq(surfaceID, mountSeq)
			return
		}
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-mountCtx.Done():
			case <-timer.C:
				m.markSurfaceReadyForSeq(surfaceID, mountSeq)
			}
		}()
	}
	finishUnsub := pg.OnDidFinishLoad(func() {
		cleanup()
		scheduleFallback(surfaceReadyFallbackDelay)
	})
	offFinish.Store(&finishUnsub)
	failUnsub := pg.OnDidFailLoad(func(*mygo.LoadError) {
		cleanup()
		m.markSurfaceReadyForSeq(surfaceID, mountSeq)
	})
	offFail.Store(&failUnsub)
	go func() {
		timer := time.NewTimer(surfaceReadyHardTimeout)
		defer timer.Stop()
		select {
		case <-mountCtx.Done():
			cleanup()
		case <-timer.C:
			cleanup()
			m.markSurfaceReadyForSeq(surfaceID, mountSeq)
		}
	}()
}

func settingsFallbackHeight(pluginID string) float32 {
	if pluginID == "plume.usage" {
		return usageSettingsInitialHeight
	}
	return defaultSettingsHeight
}

// renderSurfaceLoadingOverlay 在 WebView 未就绪时叠加原生骨架屏，并在 IsSurfaceReady 置位后
// 执行 180ms EaseOutCubic 平滑交叉淡出（减弱动效下零帧瞬切），淡出结束彻底卸载确保稳态 0fps。
func renderSurfaceLoadingOverlay(
	r ui.Reader[theme.Palette],
	mgr *Manager,
	ver *ui.Signal[uint64],
	desc SurfaceDescriptor,
) {
	initialReady := mgr.IsSurfaceReady(desc.SurfaceID)
	mounted := ui.NewSignal(!initialReady)
	fadeAlpha := ui.NewSignal(float32(1))
	reducedFn := theme.ReducedOf(r)

	fading := false
	var elapsed time.Duration
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if !fading {
			return false
		}
		if ui.Untrack(reducedFn) {
			fading = false
			fadeAlpha.Set(0)
			mounted.Set(false)
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
		}
		t := float32(elapsed.Seconds() / surfaceSkeletonFadeDur.Seconds())
		inv := max(float32(0), 1-t)
		alpha := inv * inv * inv
		if t >= 1 || alpha <= 0.015 {
			fading = false
			fadeAlpha.Set(0)
			mounted.Set(false)
			return false
		}
		// EaseOutCubic：前段轻快掀开，尾段低于 1.5% 立刻吸附归零并卸载停钟，杜绝残留极微 alpha。
		fadeAlpha.Set(alpha)
		return true
	})
	loop.Stop()

	prevReady := initialReady
	firstWatch := true
	ui.Watch(ver.Get, func(_, _ uint64) {
		if firstWatch {
			firstWatch = false
			return
		}
		nowReady := mgr.IsSurfaceReady(desc.SurfaceID)
		if nowReady == prevReady {
			return
		}
		prevReady = nowReady
		if !nowReady {
			fading = false
			elapsed = 0
			loop.Stop()
			fadeAlpha.Set(1)
			mounted.Set(true)
			return
		}
		if !mounted.Peek() {
			return
		}
		if ui.Untrack(reducedFn) {
			fading = false
			loop.Stop()
			fadeAlpha.Set(0)
			mounted.Set(false)
			return
		}
		fading = true
		elapsed = 0
		loop.Start()
	})
	ui.OnCleanup(func() {
		fading = false
		loop.Stop()
	})

	ui.Show(mounted.Get, func() {
		renderSurfaceLoadingSkeletonWithOpacity(r, desc, fadeAlpha)
	})
}

func renderSurfaceLoadingSkeleton(r ui.Reader[theme.Palette], desc SurfaceDescriptor) {
	renderSurfaceLoadingSkeletonWithOpacity(r, desc, nil)
}

func renderSurfaceLoadingSkeletonWithOpacity(
	r ui.Reader[theme.Palette],
	desc SurfaceDescriptor,
	fadeAlpha *ui.Signal[float32],
) {
	keyPrefix := "ext-wv-sk-" + desc.SurfaceID
	attrs := []s.Attr{
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := cur.Shell
			if desc.Slot == uischema.SlotSettings {
				bg = settingsCanvasColor(cur)
			}
			return s.Background(bg)
		}),
	}
	if fadeAlpha != nil {
		attrs = append(attrs, s.Dynamic(func() s.Attr {
			return s.Opacity(fadeAlpha.Get())
		}))
	}
	ui.Column().Key(keyPrefix).Role(ui.RoleStatus).Style(attrs...).Children(func() {
		if desc.PluginID == "plume.usage" {
			renderUsageNativeSkeleton(r, keyPrefix)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space4, 0), s.Gap(theme.Space12)).Children(func() {
			feedback.SkeletonCard(keyPrefix+"-c1", 3)
			feedback.SkeletonCard(keyPrefix+"-c2", 2)
		})
	})
}

func renderUsageNativeSkeleton(r ui.Reader[theme.Palette], prefix string) {
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		// 骨架卡片略微提清浅色边框对比度，使 5 张 KPI 骨架卡与趋势卡轮廓清晰利落、与真实卡片 1:1 对齐。
		borderCol := s.RGBA(15, 23, 42, 0.075).Mix(cur.LineSoft, cur.DarkMix)
		return s.Of(
			s.Background(surfaceCardColor(cur)),
			s.BorderColor(borderCol),
			s.Radius(cur.RCard),
		)
	})
	btnRad := r.Peek().RBtn

	// 外层精确复刻 usage/ui 的 .usage-root { padding: 2px 2px 12px; gap: 14px; }，实现首屏零位移衔接。
	ui.Column().Style(s.Width(s.Fill), s.Padding(2, 2, 12, 2), s.Gap(14)).Children(func() {
		// 顶部筛选工具条骨架：2 行、31px + 8px + 30px = 69px（与真实 .segmented 精确对齐，使 KPI 顶沿同为 85px）。
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(31), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg1", Shape: feedback.SkeletonRect, Width: s.Px(244), Height: 30, Radius: btnRad})
				ui.Spacer()
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg2", Shape: feedback.SkeletonRect, Width: s.Px(138), Height: 30, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn1", Shape: feedback.SkeletonRect, Width: s.Px(46), Height: 28, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn2", Shape: feedback.SkeletonRect, Width: s.Px(76), Height: 28, Radius: btnRad})
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-sel", Shape: feedback.SkeletonRect, Width: s.Px(140), Height: 30, Radius: btnRad})
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-search", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 30, Radius: btnRad})
				})
			})
		})

		// 5 张等宽 KPI 骨架卡（精确 88px 高，与真实 .kpi-card 像素级对齐）
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			valPcts := []float32{64, 48, 58, 54, 62}
			for i, pct := range valPcts {
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.Height(88), s.Padding(11, 12), s.Justify(s.SpaceBetween), s.BorderWidth(1), cardStyle,
				).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kl-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(48), Height: 11})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kv-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Percent(pct), Height: 22, Radius: 5})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ks-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(72), Height: 10})
				})
			}
		})

		// 用量趋势堆叠柱图骨架卡（header 28px + 柱区 207px + 图例 24px = 精确对齐真实 313px 卡片）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ct", Shape: feedback.SkeletonText, Width: s.Px(68), Height: 14})
				ui.Spacer()
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs1", Shape: feedback.SkeletonRect, Width: s.Px(192), Height: 26, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs2", Shape: feedback.SkeletonRect, Width: s.Px(174), Height: 26, Radius: btnRad})
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(207), s.Align(s.End), s.Justify(s.SpaceAround), s.Padding(14, 24, 22, 48)).Children(func() {
				barHeights := []float32{74, 126, 66, 154, 98, 118, 86}
				for i, h := range barHeights {
					feedback.Skeleton(feedback.SkeletonSpec{
						Key: fmt.Sprintf("%s-bar-%d", prefix, i), Shape: feedback.SkeletonRect,
						Width: s.Px(28), Height: h, Radius: 5,
					})
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Gap(6)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg1", Shape: feedback.SkeletonRect, Width: s.Px(148), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg2", Shape: feedback.SkeletonRect, Width: s.Px(118), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg3", Shape: feedback.SkeletonRect, Width: s.Px(96), Height: 22, Radius: 6})
			})
		})

		// 下方双环形图骨架卡（2 列等高，零分割横线）
		ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			for i := range 2 {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-dt-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Px(116), Height: 14})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14)).Children(func() {
						feedback.Skeleton(feedback.SkeletonSpec{
							Key: fmt.Sprintf("%s-dr-%d", prefix, i), Shape: feedback.SkeletonRing,
							Width: s.Px(120), Height: 120, RingWidth: 16,
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							feedback.SkeletonLines(fmt.Sprintf("%s-dl-%d", prefix, i), 5, 11, 9)
						})
					})
				})
			}
		})

		// 缓存未命中与年度热力图占位卡（撑住完整页面纵深，防止外层滚动条突跳）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-mt", Shape: feedback.SkeletonText, Width: s.Px(168), Height: 14})
			feedback.SkeletonLines(prefix+"-ml", 3, 11, 14)
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ht", Shape: feedback.SkeletonText, Width: s.Px(160), Height: 14})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-hg", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 104, Radius: 8})
		})
	})
}

func (m *Manager) nativeSlotGrace() time.Duration {
	if m != nil && m.nativeSlotGraceDur > 0 {
		return m.nativeSlotGraceDur
	}
	return nativeSlotReadyGrace
}

// scheduleNativeSlotGrace 在 native_settings MountUI 成功后启动受 lifeCtx 绑定的首推宽限计时器，
// 防止插件返回成功但从未推送文档时界面永久滞留骨架屏。
func (m *Manager) scheduleNativeSlotGrace(surfaceID string, mountSeq uint64) {
	if m == nil || m.lifeCtx == nil || surfaceID == "" || mountSeq == 0 {
		return
	}
	dur := m.nativeSlotGrace()
	go func() {
		timer := time.NewTimer(dur)
		defer timer.Stop()
		select {
		case <-m.lifeCtx.Done():
			return
		case <-timer.C:
			m.expireNativeSlotGrace(surfaceID, mountSeq)
		}
	}()
}

func (m *Manager) expireNativeSlotGrace(surfaceID string, mountSeq uint64) {
	if m == nil || m.st == nil {
		return
	}
	expired := false
	m.mu.Lock()
	if !m.st.closed {
		if cur, ok := m.st.nativeMounts[surfaceID]; ok && cur.mountSeq == mountSeq && !cur.pending && !cur.graceExpired {
			cur.graceExpired = true
			m.st.nativeMounts[surfaceID] = cur
			expired = true
		}
	}
	m.mu.Unlock()
	if expired && m.lifeCtx.Err() == nil {
		m.invalidate()
	}
}

// IsNativeSlotLoading 报告指定原生轻槽位是否仍在等待首次 MountUI 返回或首推文档宽限期内。
// 一旦挂载失败进入退避、被撤销，或宽限到期仍无文档，返回 false 以立即撤除加载骨架。
func (m *Manager) IsNativeSlotLoading(surfaceID, generation string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return false
	}
	genKey := firstNonEmptyStr(generation, "gen0")
	m.mu.RLock()
	if m.st.closed {
		m.mu.RUnlock()
		return false
	}
	rec, ok := m.st.nativeMounts[surfaceID]
	m.mu.RUnlock()
	return ok && rec.genKey == genKey && (rec.pending || !rec.graceExpired)
}

// IsNativeSlotUsable 报告指定声明式原生轻槽位当前是否仍可加载或已就绪；
// 当同代际 MountUI 已失败进入退避，或挂载成功且首推宽限期已过仍无文档时返回 false，供详情页隐藏不可用配置区。
func (m *Manager) IsNativeSlotUsable(surfaceID, generation string) bool {
	surfaceID = strings.TrimSpace(surfaceID)
	if m == nil || m.st == nil || surfaceID == "" {
		return true
	}
	genKey := firstNonEmptyStr(generation, "gen0")
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.st.closed {
		return false
	}
	if rec, ok := m.st.nativeMounts[surfaceID]; ok && rec.genKey == genKey {
		return rec.pending || !rec.graceExpired
	}
	if fb, ok := m.st.mountBackoffs[surfaceID]; ok && fb.genKey == genKey && fb.failures > 0 {
		return false
	}
	return true
}

func (a *ExternalUIAdapter) renderNativeSettingsSkeleton(pluginID string, nativeSlots []ExternalSlotEntry) {
	if a == nil || a.cfg.Surfaces == nil || a.cfg.Manager == nil || len(nativeSlots) == 0 {
		return
	}
	mgr := a.cfg.Manager
	ver := ui.NewSignal(mgr.UIVersion())
	ui.OnCleanup(mgr.watchUI(ui.Current(), func() { ver.Set(mgr.UIVersion()) }))
	slots := append([]ExternalSlotEntry(nil), nativeSlots...)
	ui.Show(func() bool {
		_ = a.cfg.Surfaces.Rev()
		_ = ver.Get()
		var docs []pluginsurface.Surface
		if pluginID != "" {
			docs = a.cfg.Surfaces.NativeSettingsFor(pluginID)
		} else {
			docs = a.cfg.Surfaces.SurfacesForSlot(uischema.SlotNativeSettings)
		}
		if len(a.filterDeclarativeSurfaces(pluginapi.UISlotNativeSettings, docs)) > 0 {
			return false
		}
		for _, e := range slots {
			if mgr.IsNativeSlotLoading(externalSlotKey(e.PluginID, e.Slot.ID), e.Generation) {
				return true
			}
		}
		return false
	}, func() {
		feedback.SkeletonCard("ext-native-settings-loading-"+pluginID, 2)
	})
}

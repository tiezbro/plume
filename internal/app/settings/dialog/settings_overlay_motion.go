// settings_overlay_motion.go 管理设置页弹窗的空闲预热、尺寸/导航响应式布局、外部插件动态分组导航、生命周期清理与子浮层嵌套判定。
package dialog

import (
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/storage"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	settingsOverlayEpsilon        = kit.DialogOverlayEpsilon
	externalSettingsSectionPrefix = "ext-settings:"
)

// settingsSectionOrder 返回设置页导航项的线性顺序索引，用于推导上下切换时的方向感知偏移。
func settingsSectionOrder(sec state.SettingsSectionID) int {
	idx := 0
	for _, group := range SettingsNavGroups {
		for _, item := range group.Items {
			if item.ID == sec {
				return idx
			}
			idx++
		}
	}
	if strings.HasPrefix(string(sec), externalSettingsSectionPrefix) {
		return 1000
	}
	return -1
}

// settingsSectionSwitchDir 比较前后两个设置页在左侧导航栏中的位置：下切返回 +1，上切返回 -1，同页返回 0。
func settingsSectionSwitchDir(prev, next state.SettingsSectionID) int {
	if prev == next {
		return 0
	}
	prevIdx := settingsSectionOrder(prev)
	nextIdx := settingsSectionOrder(next)
	if prevIdx >= 0 && nextIdx >= 0 && prevIdx != nextIdx {
		if nextIdx < prevIdx {
			return -1
		}
		return 1
	}
	return 1
}

// settingsSectionSwitchDirFor 结合当前已加载的外部插件设置页顺序推导上下切换方向，消除多插件页同序号错判。
func (a *view) settingsSectionSwitchDirFor(prev, next state.SettingsSectionID, m locales.Messages) int {
	if prev == next {
		return 0
	}
	orderOf := func(sec state.SettingsSectionID) int {
		if strings.HasPrefix(string(sec), externalSettingsSectionPrefix) {
			pid := strings.TrimPrefix(string(sec), externalSettingsSectionPrefix)
			for i, entry := range a.externalSettingsNavEntries(m) {
				if entry.PluginID == pid {
					return 1000 + i
				}
			}
			return 1000
		}
		return settingsSectionOrder(sec)
	}
	prevIdx := orderOf(prev)
	nextIdx := orderOf(next)
	if prevIdx >= 0 && nextIdx >= 0 && prevIdx != nextIdx {
		if nextIdx < prevIdx {
			return -1
		}
		return 1
	}
	return 1
}

// isHTMLWebViewSettingsSection 判定目标设置页是否由原生 WKWebView（OpHole）承载。
// 因为该类页面自带 180ms 原生骨架屏交叉淡出，所以外层不对容器施加 LiveOpacity/LivePose 以免干扰 OpHole。
func isHTMLWebViewSettingsSection(sec state.SettingsSectionID) bool {
	return sec == state.SecUsage || strings.HasPrefix(string(sec), externalSettingsSectionPrefix)
}

// settingsPrewarmDelay 让预热避开启动期的加载帧，又早于用户通常第一次打开设置的时机。
const settingsPrewarmDelay = 3 * time.Second

// useSettingsPrewarm 在关闭态延迟触发一次不可见的单帧预挂载，提前热身文本排版与字形缓存；
// 用户提前打开设置或作用域清理时立即取消定时器；若外部静默改写了 SettingsOpen 却未发信号，触发 onLateOpen 补齐同步。
func useSettingsPrewarm(openReader, rawOpen func() bool, doneFlag *bool, onLateOpen func()) ui.Reader[bool] {
	c := ui.Current()
	prewarmSig := ui.NewSignal(false)
	done := func() bool { return doneFlag != nil && *doneFlag }
	markDone := func() {
		if doneFlag != nil {
			*doneFlag = true
		}
	}
	isRawOpen := func() bool {
		if rawOpen != nil && rawOpen() {
			return true
		}
		return ui.Untrack(openReader)
	}
	if isRawOpen() {
		markDone()
	}
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	if !done() {
		cancel = c.After(settingsPrewarmDelay, func() {
			cancel = nil
			if done() {
				return
			}
			markDone()
			if isRawOpen() {
				if onLateOpen != nil {
					onLateOpen()
				}
				return
			}
			prewarmSig.Set(true)
			c.Post(func() { prewarmSig.Set(false) })
		})
	}
	ui.Watch(openReader, func(nextOpen, _ bool) {
		if nextOpen {
			markDone()
			stop()
			if prewarmSig.Peek() {
				prewarmSig.Set(false)
			}
		}
	})
	return prewarmSig
}

func (a *view) deactivateAllSettingsSections() {
	a.app.Settings.SettingsGeneralActive = false
	a.deactivateDefaultModelsSettings()
	a.deactivateCommandsSettings()
	a.deactivatePersonalizationSettings()
	a.deactivateMotionSettings()
	a.deactivateReadingSettings()
	a.deactivateStreamingSettings()
	a.deactivateScriptsSettings()
	a.deactivateExtSettings()
	a.deactivatePluginsSettings()
	a.app.Settings.ColorPickerKey = ""
	a.app.Settings.StorageDatePickerOpen = false
}

func (a *view) syncSectionLifecycle(open bool, sec state.SettingsSectionID) {
	if open && sec == state.SecGeneral {
		if !a.app.Settings.SettingsGeneralActive {
			// 仅在刚切入常规页（或重开设置页）时失效缓存，避免滚动/悬停每帧触发系统 XPC 或项目配置盘扫描。
			a.app.Settings.SettingsGeneralActive = true
			a.app.Settings.OpenAtLoginLoaded = false
			a.app.Settings.ProjectLayers.Loaded = false
		}
	} else {
		a.app.Settings.SettingsGeneralActive = false
	}
	if !open || sec != state.SecDefaultModels {
		a.deactivateDefaultModelsSettings()
	}
	if !open || sec != state.SecCommands {
		a.deactivateCommandsSettings()
	}
	if !open || sec != state.SecPersonalization {
		a.deactivatePersonalizationSettings()
	}
	if !open || sec != state.SecMotion {
		a.deactivateMotionSettings()
	}
	if !open || sec != state.SecReading {
		a.deactivateReadingSettings()
	}
	if !open || sec != state.SecStreaming {
		a.deactivateStreamingSettings()
	}
	if !open || sec != state.SecScripts {
		a.deactivateScriptsSettings()
	}
	if !open || (sec != state.SecHooks && sec != state.SecWebSearch && sec != state.SecIndex && sec != state.SecMemory) {
		a.deactivateExtSettings()
	}
	if !open || !isPluginSettingsSection(sec) {
		a.deactivatePluginsSettings()
	}
	if open && sec == state.SecStorage && !a.app.Settings.StorageLoaded && !a.app.Settings.StorageLoading {
		storage.RefreshStorageInfo(a.app)
	}
}

func (a *view) externalSettingsNavEntries(m locales.Messages) []stateplugins.SettingsNavEntry {
	if p := a.pluginSlots(); p != nil && p.SettingsNavEntries != nil {
		return p.SettingsNavEntries(m)
	}
	return nil
}

func (a *view) externalSettingsNavByGroup(m locales.Messages) map[string][]stateplugins.SettingsNavEntry {
	entries := a.externalSettingsNavEntries(m)
	if len(entries) == 0 {
		return nil
	}
	grouped := make(map[string][]stateplugins.SettingsNavEntry, len(entries))
	for _, entry := range entries {
		grouped[entry.GroupID] = append(grouped[entry.GroupID], entry)
	}
	return grouped
}

func (a *view) findExternalSettingsNavEntry(m locales.Messages, pluginID string) (stateplugins.SettingsNavEntry, bool) {
	for _, entry := range a.externalSettingsNavEntries(m) {
		if entry.PluginID == pluginID && pluginID != "" {
			return entry, true
		}
	}
	return stateplugins.SettingsNavEntry{}, false
}

func (a *view) buildSettingsNav(winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	r := theme.Reader()
	ss := a.app.SettingsSignals()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	type navKey struct {
		metrics settingsNavMetrics
		loc     string
		extSig  uint64
	}
	ui.DynamicOn(func() navKey {
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		loc := c.Locale()
		extSig := uint64(0)
		for _, e := range a.externalSettingsNavEntries(locales.In(loc)) {
			extSig = kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(extSig, e.GroupID), e.SectionID), e.Title)
		}
		return navKey{
			metrics: computeSettingsNavMetrics(winSize.Get().Width),
			loc:     loc,
			extSig:  extSig,
		}
	}, func(nk navKey) {
		m := locales.In(nk.loc)
		dynByGroup := a.externalSettingsNavByGroup(m)
		navWidth, padX, padTop := float32(240), theme.Space16, theme.Space4
		if nk.metrics.compact {
			navWidth, padX, padTop = 56, theme.Space8, theme.Space12
		} else if nk.metrics.tight {
			navWidth, padX = 168, theme.Space10
		}
		renderNavItem := func(id state.SettingsSectionID, label string, icon *ui.SVG) {
			isSel := func() bool {
				return ss.Section.Get() == id
			}
			hovered := ui.NewSignal(false)
			iconColor := func() s.Color {
				cur := r.Get()
				if isSel() {
					return cur.Accent
				}
				return cur.IconMuted
			}
			spec := primitive.ClickableBoxSpec{
				Key:       "snav-" + string(id),
				Label:     func() string { return label },
				Tone:      primitive.ToneBare,
				Radius:    primitive.RadiusBtn,
				FillWidth: true,
				Height:    theme.HeightForm,
				Active:    isSel,
				FocusRing: &primitive.FocusRingSpec{Disabled: true},
				ExtraStyle: []s.Attr{
					s.Overflow(s.Clip),
					s.Dynamic(func() s.Attr {
						cur := r.Get()
						if isSel() {
							return s.Of(
								s.Background(cur.SettingsNavActive),
								theme.PillShadowAttr(cur.DarkMix),
							)
						}
						return s.Of(
							s.Background(s.RGBA(0, 0, 0, 0)),
							s.Hover(s.Background(cur.SettingsNavHover)),
						)
					}),
					// 因为左侧设置导航的选中态需要与右侧页面内容同帧切齐，避免 MyGo Colors 样式过渡在切页后滞后或双亮残影，
					// 这里仅保留按压微缩放（无颜色/阴影滞后）与 Lucide Animated 悬停部件微动效。
					theme.MotionAttr(motion.ButtonTransitionSpec()),
					theme.LivePressMotionState(),
				},
				OnHover: func(in bool) { hovered.Set(in) },
				OnClick: func() {
					if !a.app.Settings.SettingsOpen {
						return
					}
					if a.app.Settings.SettingsSection != id {
						a.switchSettingsSection(id)
					} else if id == state.SecPlugins && a.pluginsState().InDetail() {
						a.closePluginDetail()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					if nk.metrics.compact {
						ui.Box().Style(s.TextColor(iconColor), s.NoShrink(true)).Children(func() {
							kit.AnimatedIcon("snav-ic-"+string(id), icon, 16, s.Color{}, hovered)
						})
						return
					}
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Box().Style(s.TextColor(iconColor), s.NoShrink(true)).Children(func() {
							kit.AnimatedIcon("snav-ic-"+string(id), icon, 16, s.Color{}, hovered)
						})
						ui.Text(label).Style(
							s.FontSize(ss.FontSize.Get),
							s.TextColor(func() s.Color {
								cur := r.Get()
								if isSel() {
									return cur.Ink
								}
								return cur.InkMuted
							}),
							s.FontWeight(theme.WeightRegular), s.When(isSel, s.FontWeight(theme.WeightMedium)),
							s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
						)
					})
				},
			}
			if nk.metrics.compact {
				spec.Align = s.Center
				spec.Justify = s.Center
			} else {
				spec.Padding = s.Padding(0, theme.Space10)
			}
			if nk.metrics.compact || nk.metrics.tight {
				spec.Tooltip = func() string { return label }
			}
			btn := primitive.ClickableBox(spec)
			if ui.Untrack(isSel) && a.app.Settings.SettingsOpen {
				btn.AutoFocus()
			}
		}
		ui.Column().Key("settings-nav").Style(
			s.Width(navWidth), s.NoShrink(true), s.Height(s.Fill),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Background(cur.SettingsNav)
			}),
		).Children(func() {
			layout.NativeScroll("settings-nav-scroll", nil, layout.NativeScrollOptions{
				TopInset: 4, BottomInset: func() float32 { return 4 },
			}, func() {
				ui.Column().Style(s.Padding(padTop, padX, theme.Space16, padX), s.Gap(theme.Space8)).Children(func() {
					for _, group := range SettingsNavGroups {
						ui.Column().Key("sgrp-" + group.ID).Style(s.Gap(1)).Children(func() {
							if !nk.metrics.compact {
								ui.Text(group.Title(m)).Style(
									s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
									s.LetterSpacing(0.35), s.LineHeight(1.4),
									s.TextColor(inkFaint), s.Padding(theme.Space12, theme.Space10, theme.Space6, theme.Space10),
								)
							}
							for _, item := range group.Items {
								renderNavItem(item.ID, item.Label(m), item.Icon)
							}
							for _, entry := range dynByGroup[group.ID] {
								renderNavItem(state.SettingsSectionID(entry.SectionID), entry.Title, entry.Icon)
							}
						})
					}
				})
			})
		})
	})
}

// hasSettingsChildOverlay 返回当前是否有叠加在设置弹窗之上的子弹窗或浮层，避免外侧点击/Escape 误关设置。
func (a *view) hasSettingsChildOverlay() bool {
	win := a.app.MainWindow()
	cf := &win.Confirms
	return win.HasAnyPaneModelMenuOpen() ||
		(a.app.Settings.SettingsSection == state.SecModels && a.app.HasSettingsModelsOverlay()) ||
		(a.app.Settings.SettingsSection == state.SecCommands && a.commandsState().HasChildOverlay()) ||
		(a.app.Settings.SettingsSection == state.SecPersonalization && a.personalizationState().HasChildOverlay()) ||
		(a.app.Settings.SettingsSection == state.SecMotion && a.motionState().HasInternalOverlay()) ||
		(a.app.Settings.SettingsSection == state.SecScripts && a.app.AgentRuntime.ScriptsSettings.HasChildOverlay()) ||
		a.hasExtSettingsChildOverlay() || a.app.AgentRuntime.HookRunsModal.Open ||
		win.HasSessionDialog() || a.app.HasProjectDialog() ||
		(a.host.HasPluginModalOpen != nil && a.host.HasPluginModalOpen()) ||
		a.app.Settings.ArchivedClearConfirm || cf.StoragePurge != nil || len(cf.ArchivedBatchDeleteIDs) > 0 ||
		cf.TerminalClose != nil || cf.TerminalRename != nil || cf.FileDelete != nil || cf.FileConflict != nil ||
		cf.ModelSwitch != nil || cf.FullAccess || cf.Revert != nil || a.app.RetryConfirmationInWindow(cf.Retry, "") || win.Lightbox.Active != nil ||
		a.app.Settings.ColorPickerKey != "" || a.app.Settings.StorageDatePickerOpen
}

func archivedSessionsSignature(sessions []session.Summary, projects []project.Project, query, projectFilter string) uint64 {
	h := uint64(14695981039346656037)
	h = kit.FnvMixUint64(kit.FnvMixUint64(kit.FnvMixString(kit.FnvMixString(h, query), projectFilter), uint64(len(sessions))), uint64(len(projects)))
	for i := range projects {
		h = kit.FnvMixString(kit.FnvMixString(h, projects[i].ID), projects[i].Name)
	}
	for i := range sessions {
		sess := &sessions[i]
		if !sess.Archived {
			continue
		}
		h = kit.FnvMixString(h, sess.ID)
		h = kit.FnvMixString(h, sess.Title)
		h = kit.FnvMixString(h, sess.ProjectID)
		h = kit.FnvMixBool(h, sess.Pinned)
		h = kit.FnvMixUint64(h, uint64(sess.MessageCount))
		h = kit.FnvMixUint64(h, uint64(sess.UpdatedAt))
	}
	return h
}

func (a *view) archivedGroupKeyFor(sess session.Summary) string {
	if sess.ProjectID != "" {
		if pr, _ := a.app.FindProject(sess.ProjectID); pr != nil {
			return pr.ID
		}
	}
	return archivedLooseGroupKey
}

func (a *view) archivedSessionsCached(query, projectFilter string) (int, []session.Summary) {
	sig := archivedSessionsSignature(a.app.Sessions, a.app.Projects, query, projectFilter)
	if a.app.Settings.ArchivedCacheValid && a.app.Settings.ArchivedCacheSig == sig && a.app.Settings.ArchivedCacheCount == len(a.app.Sessions) {
		return a.app.Settings.ArchivedAllCount, a.app.Settings.ArchivedFiltered
	}
	allArchived := make([]session.Summary, 0)
	for _, sess := range a.app.Sessions {
		if sess.Archived {
			allArchived = append(allArchived, sess)
		}
	}
	sort.SliceStable(allArchived, func(i, j int) bool { return allArchived[i].UpdatedAt > allArchived[j].UpdatedAt })
	matched := make([]session.Summary, 0, len(allArchived))
	for _, sess := range allArchived {
		if projectFilter != "" && a.archivedGroupKeyFor(sess) != projectFilter {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(sess.Title), query) {
			continue
		}
		matched = append(matched, sess)
	}
	a.app.Settings.ArchivedCacheValid = true
	a.app.Settings.ArchivedCacheSig = sig
	a.app.Settings.ArchivedCacheCount = len(a.app.Sessions)
	a.app.Settings.ArchivedAllCount, a.app.Settings.ArchivedFiltered = len(allArchived), matched
	return a.app.Settings.ArchivedAllCount, a.app.Settings.ArchivedFiltered
}

func (a *view) buildArchivedGroups(items []session.Summary, m locales.Messages) []archivedProjectGroup {
	byKey := map[string][]session.Summary{}
	for _, sess := range items {
		k := a.archivedGroupKeyFor(sess)
		byKey[k] = append(byKey[k], sess)
	}
	var groups []archivedProjectGroup
	for _, pr := range a.app.Projects {
		if list := byKey[pr.ID]; len(list) > 0 {
			groups = append(groups, archivedProjectGroup{key: pr.ID, label: pr.Name, sessions: list})
			delete(byKey, pr.ID)
		}
	}
	if list := byKey[archivedLooseGroupKey]; len(list) > 0 {
		groups = append(groups, archivedProjectGroup{key: archivedLooseGroupKey, label: m.SettingsArchivedLooseGroup(), sessions: list})
	}
	return groups
}

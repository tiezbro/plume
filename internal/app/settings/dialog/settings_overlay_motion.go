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
	"plume/internal/ui/tokens/theme"
)

const (
	settingsOverlayEpsilon        = kit.DialogOverlayEpsilon
	externalSettingsSectionPrefix = "ext-settings:"
)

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
	a.Settings.SettingsGeneralActive = false
	a.deactivateDefaultModelsSettings()
	a.deactivateCommandsSettings()
	a.deactivatePersonalizationSettings()
	a.deactivateScriptsSettings()
	a.deactivateExtSettings()
	a.deactivatePluginsSettings()
	a.Settings.ColorPickerKey = ""
	a.Settings.StorageDatePickerOpen = false
}

func (a *view) syncSectionLifecycle(open bool, sec state.SettingsSectionID) {
	if open && sec == state.SecGeneral {
		if !a.Settings.SettingsGeneralActive {
			// 仅在刚切入常规页（或重开设置页）时失效缓存，避免滚动/悬停每帧触发系统 XPC 或项目配置盘扫描。
			a.Settings.SettingsGeneralActive = true
			a.Settings.OpenAtLoginLoaded = false
			a.Settings.ProjectLayers.Loaded = false
		}
	} else {
		a.Settings.SettingsGeneralActive = false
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
	if !open || sec != state.SecScripts {
		a.deactivateScriptsSettings()
	}
	if !open || (sec != state.SecHooks && sec != state.SecWebSearch && sec != state.SecIndex && sec != state.SecMemory) {
		a.deactivateExtSettings()
	}
	if !open || !isPluginSettingsSection(sec) {
		a.deactivatePluginsSettings()
	}
	if open && sec == state.SecStorage && !a.Settings.StorageLoaded && !a.Settings.StorageLoading {
		storage.RefreshStorageInfo(a.App)
	}
}

func (a *view) externalSettingsNavEntries(m locales.Messages) []stateplugins.SettingsNavEntry {
	if a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return nil
	}
	return a.RT.Ext.Plugins.SettingsNavEntries(m)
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
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	r := theme.Reader()
	ss := a.SettingsSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	type navKey struct {
		metrics settingsNavMetrics
		loc     string
		extSig  uint64
	}
	ui.DynamicOn(func() navKey {
		_ = a.Signals.Watch(kit.DomainPlugins)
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
			attrs := []s.Attr{
				s.Height(theme.HeightForm), s.Width(s.Fill), s.Overflow(s.Clip),
				s.Cursor(controlCursor), s.Background(s.Transparent),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)),
						s.When(isSel, s.Background(cur.CardHover)),
						s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating),
					)
				}),
				theme.LivePressMotion(),
			}
			if nk.metrics.compact {
				attrs = append(attrs, s.Align(s.Center), s.Justify(s.Center))
			} else {
				attrs = append(attrs, s.Padding(0, theme.Space8))
			}
			btn := ui.ButtonBase().Key("snav-" + string(id)).Style(attrs...).Label(label).FocusRing(false).
				OnHover(func(in bool) { hovered.Set(in) })
			if ui.Untrack(isSel) && a.Settings.SettingsOpen {
				btn.AutoFocus()
			}
			if nk.metrics.compact || nk.metrics.tight {
				btn.Tooltip(label)
			}
			iconColor := func() s.Color {
				cur := r.Get()
				if isSel() {
					return cur.Ink
				}
				return cur.Icon
			}
			btn.Children(func() {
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
						s.FontSize(ss.FontSize.Get), s.TextColor(ink),
						s.FontWeight(theme.WeightRegular), s.When(isSel, s.FontWeight(theme.WeightMedium)),
						s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
				})
			})
			btn.OnClick(func() {
				if !a.Settings.SettingsOpen {
					return
				}
				if a.Settings.SettingsSection != id {
					a.switchSettingsSection(id)
				} else if id == state.SecPlugins && a.pluginsState().InDetail() {
					a.closePluginDetail()
				}
			})
		}
		ui.Column().Key("settings-nav").Style(
			s.Width(navWidth), s.NoShrink(true), s.Height(s.Fill), s.BorderWidth(0, 1, 0, 0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.Line))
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
									s.FontSize(func() float32 { return ss.FontSize.Get() - 2 }), s.FontWeight(theme.WeightRegular),
									s.LineHeight(1.45), s.TextColor(inkMuted), s.Padding(theme.Space12, 0, theme.Space6, 0),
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
	ov := &a.Overlays
	cf := &ov.Confirms
	return ov.ModelMenu.Open ||
		(a.Settings.SettingsSection == state.SecModels && a.HasSettingsModelsOverlay()) ||
		(a.Settings.SettingsSection == state.SecCommands && a.commandsState().HasChildOverlay()) ||
		(a.Settings.SettingsSection == state.SecPersonalization && a.personalizationState().HasChildOverlay()) ||
		(a.Settings.SettingsSection == state.SecScripts && a.AgentRuntime.ScriptsSettings.HasChildOverlay()) ||
		a.hasExtSettingsChildOverlay() || a.AgentRuntime.HookRunsModal.Open ||
		a.HasSessionDialog() || a.HasProjectDialog() || (a.host.HasSkinStudioDialog != nil && a.host.HasSkinStudioDialog()) ||
		a.Settings.ArchivedClearConfirm || cf.StoragePurge != nil || len(cf.ArchivedBatchDeleteIDs) > 0 ||
		cf.TerminalClose != nil || cf.TerminalRename != nil || cf.FileDelete != nil || cf.FileConflict != nil ||
		cf.ModelSwitch != nil || cf.FullAccess || cf.Revert != nil || a.RetryConfirmationInWindow(cf.Retry, "") || ov.Lightbox.Active != nil ||
		a.Settings.ColorPickerKey != "" || a.Settings.StorageDatePickerOpen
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
		if pr, _ := a.FindProject(sess.ProjectID); pr != nil {
			return pr.ID
		}
	}
	return archivedLooseGroupKey
}

func (a *view) archivedSessionsCached(query, projectFilter string) (int, []session.Summary) {
	sig := archivedSessionsSignature(a.Sessions, a.Projects, query, projectFilter)
	if a.Settings.ArchivedCacheValid && a.Settings.ArchivedCacheSig == sig && a.Settings.ArchivedCacheCount == len(a.Sessions) {
		return a.Settings.ArchivedAllCount, a.Settings.ArchivedFiltered
	}
	allArchived := make([]session.Summary, 0)
	for _, sess := range a.Sessions {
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
	a.Settings.ArchivedCacheValid, a.Settings.ArchivedCacheSig, a.Settings.ArchivedCacheCount = true, sig, len(a.Sessions)
	a.Settings.ArchivedAllCount, a.Settings.ArchivedFiltered = len(allArchived), matched
	return a.Settings.ArchivedAllCount, a.Settings.ArchivedFiltered
}

func (a *view) buildArchivedGroups(items []session.Summary, m locales.Messages) []archivedProjectGroup {
	byKey := map[string][]session.Summary{}
	for _, sess := range items {
		k := a.archivedGroupKeyFor(sess)
		byKey[k] = append(byKey[k], sess)
	}
	var groups []archivedProjectGroup
	for _, pr := range a.Projects {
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

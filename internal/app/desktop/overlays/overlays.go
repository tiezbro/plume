// overlays.go 管理 Cmd+K 快速命令面板的开关与条目检索逻辑（视图渲染见 overlays_cmdk.go，Toast 通知视口见 overlays_toast.go）。
package overlays

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func (a *view) toggleCmdK() {
	if a.Overlays.CmdK.Open {
		a.Overlays.CmdK.Open = false
		a.SyncCmdKSignals()
		return
	}
	a.CloseTransientPopovers()
	a.SkinStudio.DialogOpen = false
	a.Overlays.CmdK.Open = true
	a.Overlays.CmdK.Query = ""
	a.Overlays.CmdK.PrevQuery = ""
	a.Overlays.CmdK.Active = 0
	kit.EnsureScroll(&a.Overlays.CmdK.Scroll).ScrollTo(0, 0)
	a.SyncCmdKSignals()
	if a.Overlays.CmdK.InputHandle.Valid() {
		a.Overlays.CmdK.InputHandle.Focus()
	}
}

// CmdKEntry 描述 Cmd+K 快速命令面板中的单条可执行动作条目。
type CmdKEntry struct {
	ID       string
	Group    string
	Title    string
	Subtitle string
	Icon     *ui.SVG
	Run      func()
}

// isHiddenSubsessionSummary 判断会话是否为插件归属的隐藏子会话或独立会话，供环境卡与通知归并共用。
func isHiddenSubsessionSummary(s session.Summary) bool {
	return s.SessionKind() != session.SessionKindTop
}

// resolveNotificationTarget 将隐藏子会话通知自动归并至其未归档的父顶层会话，绝不把隐藏子会话打开到主聊天舞台。
func (a *view) resolveNotificationTarget(s session.Summary) (session.Summary, bool) {
	if s.Archived {
		return session.Summary{}, false
	}
	if !isHiddenSubsessionSummary(s) {
		return s, true
	}
	return s.TopLevelAncestor(func(id string) (session.Summary, bool) {
		parent, found := a.FindSession(id)
		return parent, found && !parent.Archived
	})
}

type cmdKViewSnap struct {
	entries []CmdKEntry
	keys    []string
	byKey   map[string]int
}

func (s cmdKViewSnap) lookup(key string) (CmdKEntry, int, bool) {
	idx, ok := s.byKey[key]
	if !ok || idx < 0 || idx >= len(s.entries) {
		return CmdKEntry{}, -1, false
	}
	return s.entries[idx], idx, true
}

func (a *view) buildCmdKSnap(m locales.Messages, query string) cmdKViewSnap {
	entries := a.cmdKEntries(m, query)
	keys := make([]string, len(entries))
	byKey := make(map[string]int, len(entries))
	for i, e := range entries {
		k := e.ID
		if k == "" {
			k = fmt.Sprintf("idx-%d", i)
		}
		if _, dup := byKey[k]; dup {
			k = fmt.Sprintf("%s#%d", k, i)
		}
		keys[i] = k
		byKey[k] = i
	}
	return cmdKViewSnap{entries: entries, keys: keys, byKey: byKey}
}

type cmdKEntryCollector struct {
	q       string
	entries []CmdKEntry
}

func (c *cmdKEntryCollector) add(e CmdKEntry, keywords ...string) {
	if c.q == "" {
		c.entries = append(c.entries, e)
		return
	}
	for _, part := range append([]string{e.Title, e.Subtitle, e.Group}, keywords...) {
		if strings.Contains(strings.ToLower(part), c.q) {
			c.entries = append(c.entries, e)
			return
		}
	}
}

func (a *view) leaveStandalonePagesForCmdK() {
	a.AgentRuntime.LeaveExtensions()
	a.LeavePluginRailPage()
	a.Signals.Notify(kit.DomainLayout, kit.DomainOverlays)
}

func (a *view) appendCmdKActionEntries(col *cmdKEntryCollector, m locales.Messages) {
	col.add(CmdKEntry{
		ID: "act-new", Group: m.CmdKGroupAction(), Title: m.MenuNewChat(), Subtitle: kit.ShortcutLabel("N"), Icon: icons.SquarePen,
		Run: func() {
			a.leaveStandalonePagesForCmdK()
			if a.host.OpenSession != nil {
				a.host.OpenSession("")
			}
		},
	}, "new chat")
	if cur, ok := a.FindSession(a.CurrentID); ok && !cur.Archived {
		pinLabel := m.CmdKPinCurrent()
		if cur.Pinned {
			pinLabel = m.CmdKUnpinCurrent()
		}
		col.add(CmdKEntry{
			ID: "act-pin", Group: m.CmdKGroupAction(), Title: pinLabel, Subtitle: cur.Title, Icon: icons.Pin,
			Run: func() {
				if a.host.SetSessionPinned != nil {
					a.host.SetSessionPinned(cur.ID, !cur.Pinned)
				}
			},
		}, "pin")
		col.add(CmdKEntry{
			ID: "act-archive", Group: m.CmdKGroupAction(), Title: m.CmdKArchiveCurrent(), Subtitle: cur.Title, Icon: icons.Archive,
			Run: func() {
				if a.host.SetSessionArchived != nil {
					a.host.SetSessionArchived(cur.ID, true)
				}
			},
		}, "archive")
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		for idx, pe := range a.RT.Ext.Plugins.CmdKEntries(a.ActiveSessionID(), m) {
			if pe.Title == "" {
				continue
			}
			id := fmt.Sprintf("plugin-%d", idx)
			if pe.ID != "" {
				id = "plugin-" + pe.ID
			}
			group := pe.Group
			if group == "" {
				group = m.CmdKGroupAction()
			}
			icon := pe.Icon
			if icon == nil {
				icon = icons.Box
			}
			run := pe.Run
			col.add(CmdKEntry{
				ID: id, Group: group, Title: pe.Title, Subtitle: pe.Subtitle, Icon: icon,
				Run: func() {
					if run != nil {
						run()
					}
				},
			}, pe.Keywords...)
		}
	}
	panelLabel := m.CmdKOpenTerminal()
	if cur := a.ActivePanelTab(); a.Panels.PanelOpen && cur != nil && cur.Kind == state.PanelTerminal {
		panelLabel = m.CmdKCloseTerminal()
	}
	col.add(CmdKEntry{
		ID: "act-panel", Group: m.CmdKGroupPanel(), Title: panelLabel, Subtitle: kit.CtrlShortcutLabel("`"), Icon: icons.SquareTerminal,
		Run: func() {
			a.leaveStandalonePagesForCmdK()
			if a.host.TogglePanelKindShortcut != nil {
				a.host.TogglePanelKindShortcut(state.PanelTerminal)
			}
		},
	}, "terminal")
	hasSession := strings.TrimSpace(a.ActiveSessionID()) != ""
	hasCWD := strings.TrimSpace(a.CurrentSessionCWD()) != ""
	if hasSession && hasCWD {
		col.add(CmdKEntry{
			ID: "act-files-panel", Group: m.CmdKGroupPanel(), Title: m.ProjectMenuOpenFiles(), Subtitle: kit.ShortcutLabel("P"), Icon: icons.FolderOpen,
			Run: func() {
				a.leaveStandalonePagesForCmdK()
				if a.host.OpenFilesPanel != nil {
					a.host.OpenFilesPanel()
				}
			},
		}, "files", "tree", "explorer")
	}
	if hasCWD {
		col.add(CmdKEntry{
			ID: "act-git-panel", Group: m.CmdKGroupPanel(), Title: m.ProjectMenuOpenGit(), Subtitle: kit.ShiftShortcutLabel("R"), Icon: icons.GitBranch,
			Run: func() {
				a.leaveStandalonePagesForCmdK()
				if a.host.OpenGitPanel != nil {
					a.host.OpenGitPanel()
				}
			},
		}, "git", "diff", "commit")
	}
}

func (a *view) appendCmdKPlaceAndProjectEntries(col *cmdKEntryCollector, m locales.Messages) {
	placesGroup := "去处"
	col.add(CmdKEntry{
		ID: "place-extensions", Group: placesGroup, Title: "扩展", Subtitle: "技能、连接器与插件市场", Icon: icons.Puzzle,
		Run: func() {
			a.CloseSettings()
			a.LeavePluginRailPage()
			a.CloseTransientPopovers()
			// 使用无类型常量字面量 "extensions"，遵守 overlays 不导入 state/extensions 的分层白名单。
			a.AgentRuntime.SidebarNav.SwitchTo("extensions")
			a.Signals.Notify(kit.DomainSettings, kit.DomainLayout, kit.DomainOverlays)
		},
	}, "extensions", "plugins", "skills", "connectors", "mcp", "扩展", "插件市场")
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		seenPages := map[string]struct{}{}
		for _, spec := range a.RT.Ext.Plugins.RailPages(m) {
			pageID := strings.TrimSpace(spec.ID)
			if pageID == "" {
				continue
			}
			if _, dup := seenPages[pageID]; dup {
				continue
			}
			seenPages[pageID] = struct{}{}
			title := strings.TrimSpace(spec.Title)
			if title == "" {
				title = pageID
			}
			sub := strings.TrimSpace(spec.Tooltip)
			if sub == title {
				sub = ""
			}
			ic := spec.Icon
			if ic == nil {
				ic = icons.Layers
			}
			pid := pageID
			col.add(CmdKEntry{
				ID: "place-rail-" + pid, Group: placesGroup, Title: title, Subtitle: sub, Icon: ic,
				Run: func() {
					a.OpenPluginRailPage(pid)
					a.Signals.Notify(kit.DomainLayout, kit.DomainOverlays)
				},
			}, "page", pid, title, sub)
		}
	}
	col.add(CmdKEntry{
		ID: "act-skin-studio", Group: placesGroup, Title: m.SkinStudioTitle(), Subtitle: m.SkinStudioDesc(), Icon: icons.Palette,
		Run: func() {
			if a.host.OpenSkinStudio != nil {
				a.host.OpenSkinStudio()
			}
		},
	}, "skin", "studio", "theme", "palette", "换肤", "皮肤")
	col.add(CmdKEntry{
		ID: "place-settings", Group: placesGroup, Title: m.SettingsTitle(), Subtitle: kit.ShortcutLabel(","), Icon: icons.Settings,
		Run: func() {
			a.OpenSettings("")
		},
	}, "settings", "preferences", "设置")
	col.add(CmdKEntry{
		ID: "act-add-project", Group: m.CmdKGroupProject(), Title: m.CmdKAddProject(), Icon: icons.FolderPlus,
		Run: func() {
			if a.host.AddProjectFromDialog != nil {
				a.host.AddProjectFromDialog()
			}
		},
	}, "project", "folder")
	for _, proj := range a.Projects {
		prj := proj
		col.add(CmdKEntry{
			ID: "proj-" + prj.ID, Group: m.CmdKGroupProject(), Title: m.SidebarProjectNewSessionLabel(prj.Name), Subtitle: kit.ShortenHomePath(prj.Path), Icon: icons.FolderOpen,
			Run: func() {
				if a.host.NewChatInProject != nil {
					a.host.NewChatInProject(prj.ID)
				}
			},
		}, prj.Name, prj.Path)
	}
}

func (a *view) appendCmdKRecentSessionEntries(col *cmdKEntryCollector, m locales.Messages) {
	var recent []session.Summary
	for _, sess := range a.Sessions {
		if !sess.Archived && !isHiddenSubsessionSummary(sess) {
			recent = append(recent, sess)
		}
	}
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].UpdatedAt > recent[j].UpdatedAt })
	limit := len(recent)
	if col.q == "" && limit > 8 {
		limit = 8
	}
	for _, sessItem := range recent[:limit] {
		sess := sessItem
		title := sess.Title
		if title == "" {
			title = m.TrayNewSessionFallback()
		}
		sub := m.CmdKMessageCount(sess.MessageCount)
		if a.host.ProjectNameForSession != nil {
			if projName := a.host.ProjectNameForSession(sess); projName != "" {
				sub = projName + " · " + sub
			}
		}
		if sess.Pinned {
			sub = m.CmdKPinnedPrefix(sub)
		}
		col.add(CmdKEntry{
			ID: "sess-" + sess.ID, Group: m.CmdKGroupSession(), Title: title, Subtitle: sub, Icon: icons.MessagesSquare,
			Run: func() {
				if a.host.OpenSession != nil {
					a.host.OpenSession(sess.ID)
				}
			},
		})
	}
}

func (a *view) appendCmdKThemeAndSettingsEntries(col *cmdKEntryCollector, m locales.Messages) {
	// 主题切换（工坊皮肤已接管配色时隐藏系统浅色/深色/跟随系统三项）
	hasStudioSkin := a.host.HasActiveStudioSkin != nil && a.host.HasActiveStudioSkin()
	if !hasStudioSkin {
		themeLabels := kit.ThemeOptionLabels(m)
		for i, src := range kit.ThemeSources {
			source := src
			label := themeLabels[i]
			col.add(CmdKEntry{
				ID: "theme-" + string(source), Group: m.CmdKGroupTheme(), Title: m.CmdKThemePrefix(label), Icon: icons.Palette,
				Run: func() {
					if a.host.ChooseSkinStudioSystemTheme != nil {
						a.host.ChooseSkinStudioSystemTheme(source)
					}
				},
			}, "theme", string(source))
		}
	}
	for _, grp := range state.SettingsNavGroups {
		for _, item := range grp.Items {
			sec := item
			col.add(CmdKEntry{
				ID: "set-" + string(sec.ID), Group: m.CmdKGroupSettings(), Title: m.CmdKSettingsPrefix(sec.Label(m)), Icon: sec.Icon,
				Run: func() {
					a.OpenSettings(sec.ID)
				},
			}, "settings")
		}
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
		for _, dyn := range a.RT.Ext.Plugins.SettingsNavEntries(m) {
			entry := dyn
			col.add(CmdKEntry{
				ID: "set-" + entry.SectionID, Group: m.CmdKGroupSettings(), Title: m.CmdKSettingsPrefix(entry.Title), Icon: entry.Icon,
				Run: func() {
					a.OpenSettings(state.SettingsSectionID(entry.SectionID))
				},
			}, "settings", entry.PluginID, entry.Title)
		}
	}
}

func (a *view) cmdKEntries(m locales.Messages, query string) []CmdKEntry {
	col := &cmdKEntryCollector{q: strings.ToLower(strings.TrimSpace(query))}
	a.appendCmdKActionEntries(col, m)
	a.appendCmdKPlaceAndProjectEntries(col, m)
	a.appendCmdKRecentSessionEntries(col, m)
	a.appendCmdKThemeAndSettingsEntries(col, m)
	return col.entries
}

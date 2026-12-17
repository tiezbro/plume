// page.go 渲染设置页「命令」主页面：项目范围切换胶囊、诊断告警区、已安装命令列表与只读内置命令列表。
package commands

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// BuildPage 渲染设置页「命令」完整主体内容（不含浮层与模态弹窗，弹窗由 BuildOverlays 挂载）。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		return
	}
	st.ensureSignals()
	r := theme.Reader()
	themeReduced := theme.ReducedOf(r)
	reducedFn := func() bool { return host.Reduced || themeReduced() }

	ui.Column().Key("cmd-page").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space16)).Children(func() {
		table.PageHeader(table.PageHeaderSpec{
			Key:      "cmd-header",
			Icon:     icons.SquareTerminal,
			Title:    func() string { return m.SettingsNavCommands() },
			Subtitle: func() string { return m.SettingsCommandsSubtitle() },
			Actions: func() {
				buildScopeButton(r, m, st, host, reducedFn)
			},
		})

		// 诊断告警与已安装列表随 st.pageRev 增量刷新；顶部 ScopeBtn 与已安装工具栏保持常驻，
		// 避免切换项目时反复重建按钮和 Tooltip，且在异步扫盘落地前保留旧列表防高度塌陷闪烁。
		ui.DynamicOn(st.pageRev.Get, func(uint64) {
			failed, warned := partitionDiagnostics(st.Result)
			buildProblemsBox(r, m, "cmd-problems-failed", m.CmdFailedToLoad(uniqueDiagPaths(failed)), failed)
			buildProblemsBox(r, m, "cmd-problems-warned", m.CmdWarnings(uniqueDiagPaths(warned)), warned)
		})

		buildInstalledHeader(r, m, st, host)

		ui.DynamicOn(st.pageRev.Get, func(uint64) {
			activeScope := st.ActiveScope(DeduplicateProjects(host.currentProjects()))
			scopedCmds := filterCommandsByScope(st.Result.Commands, activeScope)
			buildInstalledBody(r, m, st, host, scopedCmds)
		})

		if len(host.Builtins) > 0 {
			buildBuiltinsSection(r, m, host.Builtins)
		}
	})
}

func buildScopeButton(r ui.Reader[theme.Palette], m locales.Messages, st *State, host Host, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	openSig := st.scopeMenuSig
	caretDeg := theme.AnimateToOrJump(func() float32 {
		if openSig.Get() {
			return 180
		}
		return 0
	}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, reducedFn)

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      "cmd-scope-btn",
		Label:    func() string { return m.CmdProjectScope() },
		Tone:     primitive.ToneOutline,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightLG,
		MaxWidth: 240,
		Padding:  s.Padding(0, 14),
		Align:    s.Center,
		Active:   openSig.Get,
		Expanded: openSig.Get,
		Ref:      &st.ScopeBtn,
		OnClick: func() {
			st.setScopeMenuOpen(!st.ScopeMenuOpen)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
				ui.Icon(func() *ui.SVG {
					_ = st.scopeRev.Get()
					if st.ActiveProject(DeduplicateProjects(host.currentProjects())) != nil {
						return icons.Folder
					}
					return icons.Monitor
				}).Style(s.Width(14), s.Height(14), s.TextColor(ink), s.NoShrink(true))

				ui.Text(func() string {
					_ = st.scopeRev.Get()
					if proj := st.ActiveProject(DeduplicateProjects(host.currentProjects())); proj != nil {
						return proj.Name
					}
					return m.CmdSourcePersonal()
				}).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))

				ui.Icon(icons.ChevronDown).Style(
					s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true),
					ui.LivePose(func() s.Transform { return s.Transform{Rotate: caretDeg.Get()} }),
				)
			})
		},
	})
}

func buildProblemsBox(r ui.Reader[theme.Palette], m locales.Messages, key, title string, items []commands.Diagnostic) {
	if len(items) == 0 {
		return
	}
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Margin(theme.Space16, 0, 0, 0), s.Padding(theme.Space12, 14),
		s.Gap(theme.Space4), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(danger))
		for idx, item := range items {
			ui.RichText(func() {
				ui.Text(item.Path).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
				ui.Text(" — "+problemText(item, m)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
			}).Key(fmt.Sprintf("%s-%d", key, idx)).
				Style(s.LineHeight(1.45))
		}
	})
}

func buildInstalledHeader(r ui.Reader[theme.Palette], m locales.Messages, st *State, host Host) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	openDirLabel := func() string {
		_ = st.scopeRev.Get()
		if st.ActiveScope(DeduplicateProjects(host.currentProjects())) == commands.ScopeWorkspace {
			return m.CmdOpenProjectDir()
		}
		return m.CmdOpenPersonalDir()
	}

	ui.Row().Key("cmd-installed-head").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12),
		s.Margin(theme.Space32, 0, theme.Space10, 0),
	).Children(func() {
		ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space6)).Children(func() {
			ui.Text(m.CmdInstalled()).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			ui.Text(func() string {
				_ = st.pageRev.Get()
				activeScope := st.ActiveScope(DeduplicateProjects(host.currentProjects()))
				return strconv.Itoa(len(filterCommandsByScope(st.Result.Commands, activeScope)))
			}).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		})
		ui.Spacer()
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:      "cmd-open-dir",
				Icon:     icons.FolderOpen,
				Label:    openDirLabel,
				Tooltip:  openDirLabel,
				Size:     theme.HeightMD,
				IconSize: 14,
				Tone:     action.IconToneMuted,
				OnClick: func() {
					if host.OnOpenFolder != nil {
						choices := DeduplicateProjects(host.currentProjects())
						host.OnOpenFolder(st.ActiveScope(choices), st.ActiveCWD(choices))
					}
				},
			})
			action.IconButton(action.IconSpec{
				Key:      "cmd-refresh",
				Icon:     icons.RefreshCw,
				Label:    func() string { return m.CmdRefresh() },
				Tooltip:  func() string { return m.CmdRefresh() },
				Size:     theme.HeightMD,
				IconSize: 13.5,
				Tone:     action.IconToneMuted,
				OnClick: func() {
					if host.OnRefresh != nil {
						host.OnRefresh()
					}
				},
			})
			action.Button(action.ButtonSpec{
				Key:      "cmd-new",
				Label:    func() string { return m.CmdNewCommand() },
				Icon:     icons.Plus,
				IconSize: 13,
				Tone:     action.ToneOutline,
				Size:     action.SizeMD,
				OnClick: func() {
					st.OpenCreate(st.ActiveScope(DeduplicateProjects(host.currentProjects())))
				},
			})
		})
	})
}

func buildInstalledBody(r ui.Reader[theme.Palette], m locales.Messages, st *State, host Host, scopedCmds []commands.DiskCommand) {
	if st.Loaded && len(scopedCmds) == 0 {
		display.Card(display.CardSpec{
			Key:  "cmd-empty-card",
			PadY: 40,
			PadX: theme.Space24,
			Gap:  theme.Space8,
		}, func() {
			feedback.EmptyState(feedback.EmptySpec{
				Key:      "cmd-empty-state",
				Title:    func() string { return m.CmdEmptyTitle() },
				Subtitle: func() string { return m.CmdWhatIsIt() },
				SubColor: r.Peek().InkFaint,
				SubSize:  theme.FontCaption,
				Gap:      theme.Space8,
				Actions: func() {
					action.Button(action.ButtonSpec{
						Key:      "cmd-empty-new",
						Label:    func() string { return m.CmdNewCommand() },
						Icon:     icons.Plus,
						IconSize: 13,
						Tone:     action.TonePrimary,
						Size:     action.SizeMD,
						OnClick: func() {
							st.OpenCreate(st.ActiveScope(DeduplicateProjects(host.currentProjects())))
						},
					})
				},
			})
		})
		return
	}
	if len(scopedCmds) == 0 {
		return
	}

	ui.Column().Key("cmd-installed-card").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
		for _, item := range scopedCmds {
			buildInstalledRow(r, m, st, host, item)
		}
	})
}

func buildInstalledRow(r ui.Reader[theme.Palette], m locales.Messages, st *State, host Host, cmd commands.DiskCommand) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	editHovered := ui.NewSignal(false)
	row := ui.Row().Key("cmd-row-"+cmd.Path).Style(
		s.Width(s.Fill), s.Align(s.Center), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.When(editHovered, s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	)

	// 点击编辑区与行尾来源/删除区并列放置，避免嵌套按钮误触打开文件。
	row.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "cmd-edit-" + cmd.Path,
			Label:   func() string { return m.CmdEditNamed(cmd.Name) },
			Tone:    primitive.ToneBare,
			Padding: s.Padding(theme.Space12, theme.Space12, theme.Space12, theme.Space16),
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			},
			OnHover: editHovered.Set,
			OnClick: func() {
				if host.OnOpenPath != nil {
					host.OnOpenPath(cmd.Path)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				desc := cmd.Description
				if desc == "" {
					desc = cmd.Path
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12), s.MinWidth(0)).Children(func() {
					buildCommandMark(r)
					buildCommandBody(r, cmd.Name, cmd.ArgumentHint, desc)
				})
			},
		})

		ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8), s.Padding(0, theme.Space16, 0, theme.Space4)).Children(func() {
			ui.Text(originText(cmd, m)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
			action.IconButton(action.IconSpec{
				Key:      "cmd-del-" + cmd.Path,
				Icon:     icons.Trash2,
				Label:    func() string { return m.CmdDeleteNamed(cmd.Name) },
				Tooltip:  func() string { return m.CmdDeleteNamed(cmd.Name) },
				Size:     theme.HeightMD,
				IconSize: 14,
				Tone:     action.IconToneDangerHover,
				Disabled: func() bool { return st.PendingPaths[cmd.Path] },
				OnClick: func() {
					cp := cmd
					st.setDeleteTarget(&cp)
				},
			})
		})
	})
}

func buildBuiltinsSection(r ui.Reader[theme.Palette], m locales.Messages, builtins []BuiltinItem) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key("cmd-builtin-head").Style(
		s.Width(s.Fill), s.Align(s.Baseline), s.Gap(theme.Space6),
		s.Margin(theme.Space32, 0, theme.Space10, 0),
	).Children(func() {
		ui.Text(m.CmdBuiltin()).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
		ui.Text(strconv.Itoa(len(builtins))).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
	})

	ui.Column().Key("cmd-builtin-card").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
		for _, item := range builtins {
			ui.Row().Key("cmd-builtin-"+item.Name).Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12),
				s.Padding(theme.Space12, theme.Space16),
			).Children(func() {
				buildCommandMark(r)
				buildCommandBody(r, item.Name, item.ArgumentHint, item.Description)
			})
		}
	})
}

func buildCommandMark(r ui.Reader[theme.Palette]) {
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Box().Style(
		s.Width(32), s.Height(32), s.NoShrink(true),
		s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icons.SquareTerminal).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted))
	})
}

func buildCommandBody(r ui.Reader[theme.Palette], name, argHint, desc string) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
		ui.RichText(func() {
			ui.Text("/").Style(s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(inkFaint))
			ui.Text(name).Style(s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(ink))
			if argHint != "" {
				ui.Text(" "+argHint).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			}
		}).Style(s.SingleLine(true))
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true))
		}
	})
}

// page.go 渲染「设置 › 代码与版本控制 › 项目脚本」管理页主体：作用域切换、继承说明与重置入口、.plume/scripts.json 导入反馈与脚本列表。
package scripts

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildPage 渲染「设置 › 代码与版本控制 › 项目脚本」管理页主体内容（子浮层与弹窗由 BuildOverlays 挂载）。
func BuildPage(st *statediag.ScriptsSettingsState, host Host) {
	if st == nil {
		return
	}
	st.EnsureInit()
	sig := bindSignals(st)
	ic := host.Icons.Resolve()
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Column().Key("scripts-settings-page").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		table.PageHeader(table.PageHeaderSpec{
			Key:      "scripts-header",
			Icon:     icons.PlayOutline,
			Title:    locales.ScriptsTitle,
			Subtitle: locales.ScriptsSubtitle,
		})

		// 顶部作用域切换栏保持常驻，稳定 ScopeAnchor 引用。
		buildScopeBar(st, sig, host, ic)

		// 作用域相关的继承说明、导入横幅、脚本列表与仓库候选区随 pageRev 增量更新。
		ui.DynamicOn(sig.pageRev.Get, func(uint64) {
			proj := selectedProject(st, host.Projects)
			if st.Scope == statediag.ScopeProject && proj == nil {
				st.SelectGlobal()
			}
			list, overridden := currentScriptsForScope(host, proj)
			var importable []corescripts.ProjectScript
			if proj != nil && st.Import.Status == corescripts.RepoScriptsOK && len(st.Import.Candidates) > 0 {
				importable = corescripts.FilterImportableScripts(list, st.Import.Candidates)
			}

			if proj != nil {
				note := locales.ScriptsInheritingGlobal
				if overridden {
					note = locales.ScriptsProjectOverride
				}
				ui.Text(note).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkFaint))
			}

			if proj != nil && st.Import.Error != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "scripts-repo-error-banner",
					Tone:   feedback.BannerDanger,
					Icon:   ic.Alert,
					Title:  locales.ScriptsRepoInvalidTitle,
					Detail: func() string { return st.Import.Error },
				})
			}

			if proj != nil && st.Import.Error == "" && st.Import.LastNotice != "" {
				tone := feedback.BannerInfo
				if st.Import.LastImportedCount > 0 {
					tone = feedback.BannerSuccess
				}
				feedback.Banner(feedback.BannerSpec{
					Key:    "scripts-repo-notice-banner",
					Tone:   tone,
					Icon:   ic.Import,
					Detail: func() string { return st.Import.LastNotice },
				})
			}

			if st.ActionError != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "scripts-action-error-banner",
					Tone:   feedback.BannerDanger,
					Icon:   ic.Alert,
					Detail: func() string { return st.ActionError },
				})
			}

			buildScriptsListHeader(st, host, proj, len(list), ic)

			if len(list) == 0 {
				buildEmptyScriptsCard(st, proj != nil, ic)
			} else {
				buildScriptsListCard(st, sig, host, list, ic)
			}

			if proj != nil && len(importable) > 0 {
				buildRepoCandidatesSection(st, host, importable, ic)
			}
		})
	})
}

func buildScopeBar(st *statediag.ScriptsSettingsState, sig *stateSignals, host Host, ic Icons) {
	ui.Row().Key("scripts-scope-bar").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
		form.Select(form.SelectSpec{
			Key: "scripts-scope-select",
			Value: func() string {
				_ = sig.pageRev.Get()
				if proj := selectedProject(st, host.Projects); proj != nil {
					return proj.Name
				}
				return locales.ScriptsGlobalDefaults()
			},
			Width: 220,
			Open:  sig.scopeMenuSig.Get,
			Ref:   &st.ScopeAnchor,
			OnClick: func() {
				setScopeMenuOpen(st, !st.ScopeMenuOpen)
			},
		}).Label(locales.ScriptsScopeLabel)
		ui.Show(func() bool {
			_ = sig.pageRev.Get()
			proj := selectedProject(st, host.Projects)
			if proj == nil {
				return false
			}
			_, overridden := currentScriptsForScope(host, proj)
			return overridden
		}, func() {
			action.Button(action.ButtonSpec{
				Key:   "scripts-reset-global-btn",
				Label: locales.ScriptsResetToGlobal,
				Icon:  ic.Reset,
				Tone:  action.ToneOutline,
				Size:  action.SizeMD,
				OnClick: func() {
					setConfirmReset(st, true)
				},
			})
		})
	})
}

func buildScriptsListHeader(st *statediag.ScriptsSettingsState, host Host, proj *statediag.ProjectChoice, count int, ic Icons) {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key("scripts-list-head").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsTitle).Style(s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			ui.Text(strconv.Itoa(count)).Style(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint))
		})
		ui.Spacer()
		if proj != nil {
			action.Button(action.ButtonSpec{
				Key:   "scripts-import-repo-btn",
				Label: locales.ScriptsImportFromRepoBtn,
				Icon:  ic.Import,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					_, _, _ = ImportFromRepoScripts(st, host, c.Now()) // 错误已在 st.Import.Error 红框展示。
				},
			})
		}
		action.Button(action.ButtonSpec{
			Key:   "scripts-add-btn",
			Label: locales.ScriptsAddScript,
			Icon:  ic.Add,
			Tone:  action.TonePrimary,
			Size:  action.SizeSM,
			OnClick: func() {
				openEditorCreate(st)
			},
		})
	})
}

func buildEmptyScriptsCard(st *statediag.ScriptsSettingsState, isProject bool, ic Icons) {
	r := theme.Reader()
	title, detail := locales.ScriptsEmptyGlobalTitle, locales.ScriptsEmptyGlobalDetail
	if isProject {
		title, detail = locales.ScriptsEmptyProjectTitle, locales.ScriptsEmptyProjectDetail
	}
	ui.Column().Key("scripts-empty-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space24, theme.Space16),
		s.BorderWidth(1), s.Align(s.Center), s.Gap(theme.Space8),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
		ui.Text(detail).Style(
			s.FontSize(theme.FontCaption),
			s.LineHeight(1.45),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.TextAlign(s.Center),
		)
		action.Button(action.ButtonSpec{
			Key:   "scripts-empty-add-btn",
			Label: locales.ScriptsAddScript,
			Icon:  ic.Add,
			Tone:  action.TonePrimary,
			Size:  action.SizeMD,
			OnClick: func() {
				openEditorCreate(st)
			},
		})
	})
}

func buildScriptsListCard(st *statediag.ScriptsSettingsState, sig *stateSignals, host Host, list []corescripts.ProjectScript, ic Icons) {
	r := theme.Reader()
	ui.Column().Key("scripts-list-card").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		for idx, raw := range list {
			sc := raw
			buildScriptRow(r, st, sig, host, sc, idx, len(list), ic)
		}
	})
}

func buildScriptRow(
	r ui.Reader[theme.Palette],
	st *statediag.ScriptsSettingsState,
	sig *stateSignals,
	host Host,
	sc corescripts.ProjectScript,
	idx, total int,
	ic Icons,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	rowAttrs := []s.Attr{
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16),
		s.Align(s.Center), s.Gap(theme.Space12),
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Hover(s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
		}),
	}
	if idx > 0 {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}
	row := ui.Row().Key("scripts-row-" + sc.ID).Style(rowAttrs...)

	row.Children(func() {
		ui.Box().Style(
			s.Width(28), s.Height(28),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated))
			}),
		).Children(func() {
			ui.Icon(ic.ForScript(sc.Icon)).Style(s.Width(15), s.Height(15), s.TextColor(inkMuted))
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
				ui.Text(sc.Name).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				if sc.RunOnWorktreeCreate {
					display.Badge(display.BadgeSpec{Text: locales.ScriptsBadgeInit, Tone: display.BadgeInfo})
				}
				if sc.RunOnWorktreeCreate && sc.WaitForSetup {
					display.Badge(display.BadgeSpec{Text: locales.ScriptsBadgeWait, Tone: display.BadgeWarning})
				}
				if sc.StopOnArchive {
					display.Badge(display.BadgeSpec{
						Text: locales.ScriptsBadgeStopOnArchive,
						Tone: display.BadgeNeutral,
					})
				}
				if sc.PreviewURL != "" && sc.AutoOpenPreview {
					display.Badge(display.BadgeSpec{Text: locales.ScriptsBadgePreview, Tone: display.BadgeSuccess})
				} else if isDevLikeScript(sc) {
					display.Badge(display.BadgeSpec{Text: locales.ScriptsBadgeDev, Tone: display.BadgeNeutral})
				}
			})
			ui.Text(sc.Command).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true), s.Ellipsis("…"))
		})

		ui.Row().Key("scripts-row-acts-"+sc.ID).Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:      "scripts-up-" + sc.ID,
				Icon:     ic.MoveUp,
				Label:    func() string { return locales.ScriptsMoveUp() + " " + sc.Name },
				Tooltip:  locales.ScriptsMoveUp,
				Size:     theme.HeightSM,
				IconSize: 13,
				Disabled: func() bool { return idx == 0 },
				Tone:     action.IconToneMuted,
				OnClick: func() {
					_ = MoveScopeScript(st, host, idx, -1) // 错误写入 st.ActionError 横幅。
				},
			})
			action.IconButton(action.IconSpec{
				Key:      "scripts-down-" + sc.ID,
				Icon:     ic.MoveDown,
				Label:    func() string { return locales.ScriptsMoveDown() + " " + sc.Name },
				Tooltip:  locales.ScriptsMoveDown,
				Size:     theme.HeightSM,
				IconSize: 13,
				Disabled: func() bool { return idx == total-1 },
				Tone:     action.IconToneMuted,
				OnClick: func() {
					_ = MoveScopeScript(st, host, idx, 1) // 错误写入 st.ActionError 横幅。
				},
			})
			action.IconButton(action.IconSpec{
				Key:      "scripts-edit-" + sc.ID,
				Icon:     ic.Edit,
				Label:    func() string { return locales.ScriptsEditNamed(sc.Name) },
				Tooltip:  func() string { return locales.ScriptsEditNamed(sc.Name) },
				Size:     theme.HeightSM,
				IconSize: 13,
				Tone:     action.IconToneMuted,
				OnClick: func() {
					st.Editor.OpenEdit(sc)
					openEditorEdit(st, sig)
				},
			})
			action.IconButton(action.IconSpec{
				Key:      "scripts-del-" + sc.ID,
				Icon:     ic.Delete,
				Label:    func() string { return locales.ScriptsDeleteNamed(sc.Name) },
				Tooltip:  func() string { return locales.ScriptsDeleteNamed(sc.Name) },
				Size:     theme.HeightSM,
				IconSize: 13,
				Tone:     action.IconToneDangerHover,
				OnClick: func() {
					cp := sc
					st.DeleteTarget = &cp
					setDeleteTarget(st, true)
				},
			})
		})
	})
}

func buildRepoCandidatesSection(st *statediag.ScriptsSettingsState, host Host, importable []corescripts.ProjectScript, ic Icons) {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
	ui.Column().Key("scripts-repo-candidates").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ScriptsRepoSectionTitle).Style(s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			ui.Text(strconv.Itoa(len(importable))).Style(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint))
		})
		ui.Text(locales.ScriptsRepoSectionDetail).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		ui.Column().Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			for idx, raw := range importable {
				cand := raw
				rowAttrs := []s.Attr{s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Align(s.Center), s.Gap(theme.Space12)}
				if idx > 0 {
					rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft))
				}
				ui.Row().Key(fmt.Sprintf("scripts-repo-cand-%d", idx)).Style(rowAttrs...).Children(func() {
					ui.Icon(ic.ForScript(cand.Icon)).Style(s.Width(15), s.Height(15), s.TextColor(inkMuted), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(cand.Name).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
						ui.Text(cand.Command).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true), s.Ellipsis("…"))
					})
					action.Button(action.ButtonSpec{
						Key:   fmt.Sprintf("scripts-repo-import-%d", idx),
						Label: locales.ScriptsImportSingleAction,
						Icon:  ic.Import,
						Tone:  action.ToneOutline,
						Size:  action.SizeSM,
						OnClick: func() {
							_, _ = ImportSingleRepoCandidate(st, host, cand, c.Now()) // 错误写入 st.ActionError。
						},
					})
				})
			}
		})
	})
}

func isDevLikeScript(sc corescripts.ProjectScript) bool {
	if sc.Icon != corescripts.IconPlay {
		return false
	}
	lower := strings.ToLower(sc.Name + " " + sc.Command)
	return strings.Contains(lower, "dev") || strings.Contains(lower, "serve") || sc.PreviewURL != ""
}

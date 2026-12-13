// files_section.go 渲染按主仓归属的项目记忆区（含嵌入式项目选择顶栏、learned.md 与 MEMORY.md）
// 及可复用的单行记忆文件查看/清空条目组件。
package memory

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildProjectMemorySection(r ui.Reader[theme.Palette], st *State, host Host, ic Icons, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Key("memory-files-section").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.DynamicOn(st.pageRev.Get, func(uint64) {
			wsRoot, wsName := activeWorkspace(st, host)
			hasProjectData := st.HasProject && (len(st.Project.LearnedEntries) > 0 || strings.TrimSpace(st.Project.SummaryRaw) != "")

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Text(locales.MemProjectSectionTitle).Style(s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				ui.Spacer()
				if st.HasProject {
					action.Button(action.ButtonSpec{
						Key:      "memory-clear-project-all",
						Label:    locales.MemClearAllProjectAction,
						Icon:     ic.Trash,
						Tone:     action.ToneDangerOutline,
						Size:     action.SizeSM,
						Disabled: func() bool { return !hasProjectData },
						OnClick: func() {
							st.setClearTarget(&ClearTarget{
								Kind:        ClearKindProjectAll,
								Title:       locales.MemClearProjectTitle(),
								Detail:      clearProjectDetailText(len(st.Project.LearnedEntries), strings.TrimSpace(st.Project.SummaryRaw) != ""),
								Workspace:   wsRoot,
								ConfirmText: locales.MemConfirmDelete(),
							})
						},
					})
				}
			})

			if wsRoot == "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "memory-no-ws-banner",
					Tone:   feedback.BannerInfo,
					Icon:   ic.Folder,
					Detail: locales.MemNoWorkspaceHint,
				})
				return
			}

			if st.IsWorktree {
				feedback.Banner(feedback.BannerSpec{
					Key:    "memory-worktree-banner",
					Tone:   feedback.BannerInfo,
					Icon:   ic.GitBranch,
					Title:  locales.MemWorktreeMainRepoTitle,
					Detail: func() string { return locales.MemWorktreeMainRepoDetail(st.Project.CanonicalPath) },
				})
			}

			if !st.HasProject {
				return
			}

			ui.Column().Key("memory-files-card").Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				buildProjectContextBar(r, st, host, wsRoot, wsName, ic, reducedFn)

				// 1. 项目 learned.md 文件行
				learnedCount := len(st.Project.LearnedEntries)
				buildMemoryFileRow(r, memoryRowSpec{
					Key:            "memory-file-learned",
					Icon:           ic.FileText,
					Title:          locales.MemLearnedFileTitle,
					Badge:          locales.MemLearnedFileBadge,
					BadgeTone:      display.BadgeSuccess,
					StatusText:     func() string { return locales.MemEntriesCount(learnedCount) },
					Path:           st.Project.LearnedPath,
					LastPromptedAt: st.Project.LearnedLastPromptedAt,
					ClearDisabled:  len(st.Project.LearnedEntries) == 0,
					TopDivider:     false,
					OnView: func() {
						st.setPreview(&PreviewFile{
							Kind:           "learned",
							Title:          locales.MemLearnedFileTitle(),
							Badge:          locales.MemLearnedFileBadge(),
							Path:           st.Project.LearnedPath,
							Content:        st.Project.LearnedRaw,
							LastPromptedAt: st.Project.LearnedLastPromptedAt,
						})
					},
					OnClear: func() {
						st.setClearTarget(&ClearTarget{
							Kind:        ClearKindLearned,
							Title:       locales.MemClearLearnedTitle(),
							Detail:      locales.MemClearLearnedDetail(len(st.Project.LearnedEntries)),
							Workspace:   wsRoot,
							ConfirmText: locales.MemConfirmDelete(),
						})
					},
				}, ic)

				// 2. 项目 MEMORY.md 文件行
				hasSum := strings.TrimSpace(st.Project.SummaryRaw) != ""
				lastSumAt := st.Project.LastSummarizedAt
				sumStatus := func() string {
					if !hasSum {
						return locales.MemSummaryEmpty()
					}
					s := locales.MemSummaryPresent()
					if lastSumAt > 0 {
						s += " · " + locales.MemLastSummarizedPrefix() + formatTimestamp(lastSumAt, "")
					}
					return s
				}
				buildMemoryFileRow(r, memoryRowSpec{
					Key:            "memory-file-summary",
					Icon:           ic.Brain,
					Title:          locales.MemSummaryFileTitle,
					Badge:          locales.MemSummaryFileBadge,
					BadgeTone:      display.BadgeNeutral,
					StatusText:     sumStatus,
					Path:           st.Project.SummaryPath,
					LastPromptedAt: st.Project.SummaryLastPromptedAt,
					ClearDisabled:  !hasSum,
					TopDivider:     true,
					OnView: func() {
						st.setPreview(&PreviewFile{
							Kind:           "summary",
							Title:          locales.MemSummaryFileTitle(),
							Badge:          locales.MemSummaryFileBadge(),
							Path:           st.Project.SummaryPath,
							Content:        st.Project.SummaryRaw,
							LastPromptedAt: st.Project.SummaryLastPromptedAt,
						})
					},
					OnClear: func() {
						st.setClearTarget(&ClearTarget{
							Kind:        ClearKindSummary,
							Title:       locales.MemClearSummaryTitle(),
							Detail:      locales.MemClearSummaryDetail(),
							Workspace:   wsRoot,
							ConfirmText: locales.MemConfirmDelete(),
						})
					},
				}, ic)
			})

			if !st.IsWorktree {
				ui.Row().Key("memory-worktree-hint").Style(s.Width(s.Fill), s.Padding(0, theme.Space4), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Icon(ic.GitBranch).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Text(locales.MemWorktreeGeneralHint).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
				})
			}
		})
	})
}

func buildProjectContextBar(r ui.Reader[theme.Palette], st *State, host Host, wsRoot, wsName string, ic Icons, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ctxIcon := ic.Folder
	if st.IsWorktree {
		ctxIcon = ic.GitBranch
	}
	displayPath := st.Project.CanonicalPath
	if strings.TrimSpace(displayPath) == "" {
		displayPath = wsRoot
	}

	ui.Row().Key("memory-ws-bar").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16),
		s.Align(s.Center), s.Gap(theme.Space10), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Background(cur.Input.Alpha(theme.Lerp(0.55, 0.45, cur.DarkMix))),
				s.BorderColor(cur.LineSoft),
			)
		}),
	).Children(func() {
		if len(host.Projects) > 1 {
			openSig := st.projectMenuSig
			caretDeg := theme.AnimateToOrJump(func() float32 {
				if openSig.Get() {
					return 180
				}
				return 0
			}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, reducedFn)

			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      "memory-ws-select",
				Label:    locales.MemWorkspaceLabel,
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusBtn,
				Height:   theme.HeightMD,
				MaxWidth: 240,
				Padding:  s.Padding(0, theme.Space8, 0, theme.Space10),
				Align:    s.Center,
				Expanded: openSig.Get,
				Ref:      &st.ProjectAnchor,
				ExtraStyle: []s.Attr{
					s.BorderWidth(1),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						openBorder := cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))
						return s.Of(
							s.Background(cur.Card), s.BorderColor(cur.Line),
							s.Hover(s.Background(cur.CardHover)),
							s.When(openSig, s.Background(cur.CardHover), s.BorderColor(openBorder)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				},
				OnClick: func() {
					st.setProjectMenuOpen(!st.ProjectMenuOpen)
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
						ui.Icon(ctxIcon).Style(
							s.Width(13.5), s.Height(13.5), s.NoShrink(true),
							s.TextColor(func() s.Color {
								cur := r.Get()
								if openSig.Get() {
									return cur.Accent
								}
								return cur.InkMuted
							}),
						)
						ui.Text(wsName).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
						ui.Icon(ic.ChevronDown).Style(
							s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true),
							ui.LivePose(func() s.Transform { return s.Transform{Rotate: caretDeg.Get()} }),
						)
					})
				},
			})
		} else {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				ui.Icon(ctxIcon).Style(s.Width(14), s.Height(14), s.TextColor(inkMuted), s.NoShrink(true))
				ui.Text(wsName).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
			})
		}

		if compact := compactDisplayPath(displayPath); compact != "" {
			ui.Text(compact).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
		} else {
			ui.Spacer()
		}

		if st.IsWorktree {
			display.Badge(display.BadgeSpec{
				Text: locales.MemWorktreeSharedBadge,
				Tone: display.BadgeInfo,
			})
		}
	})
}

type memoryRowSpec struct {
	Key            string
	Icon           *ui.SVG
	Title          func() string
	Badge          func() string
	BadgeTone      display.BadgeTone
	StatusText     func() string
	Path           string
	LastPromptedAt int64
	ClearDisabled  bool
	TopDivider     bool
	OnView         func()
	OnClear        func()
}

func buildMemoryFileRow(r ui.Reader[theme.Palette], spec memoryRowSpec, ic Icons) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	viewHovered := ui.NewSignal(false)
	rowAttrs := []s.Attr{
		s.Width(s.Fill), s.Align(s.Center), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.When(viewHovered, s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
		}),
	}
	if spec.TopDivider {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}
	row := ui.Row().Key(spec.Key).Style(rowAttrs...)
	lastPromptedAt := spec.LastPromptedAt
	promptedText := func() string {
		return locales.MemLastPromptedPrefix() + formatTimestamp(lastPromptedAt, locales.MemNeverPrompted())
	}

	// 左侧点击整行打开只读查看弹窗，右侧独立清空按钮，避免按钮嵌套。
	row.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     spec.Key + "-view",
			Label:   func() string { return locales.MemViewNamed(spec.Title()) },
			Tone:    primitive.ToneBare,
			Padding: s.Padding(theme.Space12, theme.Space12, theme.Space12, theme.Space16),
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			},
			OnHover: viewHovered.Set,
			OnClick: spec.OnView,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
					ui.Box().Style(
						s.Width(30), s.Height(30), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated))
						}),
					).Children(func() {
						ui.Icon(spec.Icon).Style(s.Width(15), s.Height(15), s.TextColor(inkMuted))
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
							ui.Text(spec.Title).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
							display.Badge(display.BadgeSpec{Text: spec.Badge, Tone: spec.BadgeTone})
							ui.Text(spec.StatusText).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted))
						})
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
							ui.Icon(ic.Clock).Style(s.Width(11.5), s.Height(11.5), s.TextColor(inkFaint), s.NoShrink(true))
							ui.Text(promptedText).Style(s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.TextColor(inkFaint))
						})
						if spec.Path != "" {
							ui.Text(spec.Path).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"))
						}
					})
				})
			},
		})

		ui.Row().Key(spec.Key+"-acts").Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space4), s.Padding(0, theme.Space16, 0, theme.Space4)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:      spec.Key + "-clear",
				Icon:     ic.Trash,
				Label:    func() string { return locales.MemClearNamed(spec.Title()) },
				Tooltip:  func() string { return locales.MemClearNamed(spec.Title()) },
				Size:     theme.HeightSM,
				IconSize: 13.5,
				Tone:     action.IconToneDangerHover,
				Disabled: func() bool { return spec.ClearDisabled },
				OnClick:  spec.OnClear,
			})
		})
	})
}

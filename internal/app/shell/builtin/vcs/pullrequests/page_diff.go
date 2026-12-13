// page_diff.go 渲染拉取请求独立「代码」Tab：紧凑统计栏（文件数、增删、全部展开/收起、统一/分栏与换行）及无外框文件 Diff 手风琴流。
package pullrequests

import (
	"fmt"
	"path/filepath"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) buildPRDiffSection(
	_ locales.Messages,
	prKey string,
	diff forge.PRDiff,
	paneWidth float32,
	_ func() bool,
) {
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	sec := ui.Column().Key("pr-diff-sec-"+prKey).Style(
		s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	secSize := sec.Size()
	canSplitMemo := ui.NewMemo(func() bool {
		w := secSize.Get().Width
		if w <= 0 {
			w = paneWidth
		}
		// 因为容器未测宽或宽度不足时不适合左右并排，这里按实际容器宽响应式切换分栏能力。
		return w >= diffstream.SplitMinWidth
	})
	sec.Children(func() {
		if len(diff.Files) == 0 {
			ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Padding(theme.Space24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(prLocFn(locales.Messages.PrNoDiff)).Style(s.FontSize(theme.FontSmall), s.TextColor(inkFaint))
			})
			return
		}

		totalAdded, totalRemoved := 0, 0
		for _, f := range diff.Files {
			totalAdded += f.Added
			totalRemoved += f.Removed
		}
		anyExpandedFn := func() bool {
			_ = p.pageRev.Get()
			for _, f := range diff.Files {
				if p.diffOpenFiles[diffFileKey(prKey, f.Path)] {
					return true
				}
			}
			return false
		}

		fileCount := diff.TotalFiles
		if fileCount == 0 {
			fileCount = len(diff.Files)
		}

		// 顶部紧凑统计栏（常驻挂载，切换分栏/换行/展开收起不销毁工具栏与 DiffView）。
		ui.Row().Key("pr-diff-tb-"+prKey).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space6, theme.Space16),
			s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			ui.Text(func() string { return locales.PrMetaFiles(fileCount) }).Style(
				s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
				s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
			)
			if totalAdded > 0 || totalRemoved > 0 {
				display.DiffStat(totalAdded, totalRemoved, theme.FontLabel, 5, false, false)
			}
			ui.Spacer()
			ui.Show(canSplitMemo.Get, func() {
				initSel := 0
				if p.diffSplit {
					initSel = 1
				}
				splitSig := ui.NewSignal(initSel)
				ui.Watch(p.pageRev.Get, func(_, _ uint64) {
					want := 0
					if p.diffSplit {
						want = 1
					}
					if splitSig.Peek() != want {
						splitSig.Set(want)
					}
				})
				opts := []form.SegmentedOption{
					{
						Label:    locales.GitDiffUnified,
						Tooltip:  locales.GitDiffUnified,
						Icon:     icons.Rows3,
						IconSize: 12,
						IconOnly: true,
					},
					{
						Label:    locales.GitDiffSplit,
						Tooltip:  locales.GitDiffSplit,
						Icon:     icons.Columns,
						IconSize: 12,
						IconOnly: true,
					},
				}
				form.SegmentedOptions("pr-diff-layout-"+prKey, splitSig, opts, true, func(next int) {
					p.diffSplit = next == 1
					p.bumpPage()
				})
			})
			action.IconButton(action.IconSpec{
				Key:        "pr-diff-wrap-" + prKey,
				Icon:       icons.WrapText,
				Label:      prLocFn(locales.Messages.PreviewWrapTooltip),
				Tooltip:    prLocFn(locales.Messages.PreviewWrapTooltip),
				Size:       22,
				IconSize:   12.5,
				Active:     p.pageBool(func() bool { return p.diffWrap }),
				ShrinkZero: true,
				OnClick: func() {
					p.diffWrap = !p.diffWrap
					p.bumpPage()
				},
			})
			action.Button(action.ButtonSpec{
				Key: "pr-diff-toggle-all-" + prKey,
				Label: func() string {
					if anyExpandedFn() {
						return locales.GitDiffCollapseAll()
					}
					return locales.GitDiffExpandAll()
				},
				Tone: action.ToneGhost,
				Size: action.SizeXS,
				OnClick: func() {
					nextOpen := !ui.Untrack(anyExpandedFn)
					for _, f := range diff.Files {
						fk := diffFileKey(prKey, f.Path)
						if nextOpen {
							p.diffOpenFiles[fk] = true
							if _, ok := p.diffStates[fk]; !ok && !f.Binary && f.Patch != "" {
								p.diffStates[fk] = buildPREditorDiffState(f)
							}
						} else {
							delete(p.diffOpenFiles, fk)
						}
					}
					p.bumpPage()
				},
			})
		})

		if diff.TruncatedFiles {
			ui.Box().Style(s.NoShrink(true), s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space8, theme.Space16)).Children(func() {
				feedback.Banner(feedback.BannerSpec{
					Key:   "pr-diff-trunc-files-" + prKey,
					Tone:  feedback.BannerWarning,
					Icon:  icons.TriangleAlert,
					Title: func() string { return locales.PrDiffTruncatedFiles(len(diff.Files), diff.TotalFiles) },
				})
			})
		}

		layout.NativeScroll("pr-code-scroll-"+prKey, kit.EnsureScroll(&p.codeScroll), layout.NativeScrollOptions{
			TopInset:    2,
			BottomInset: func() float32 { return 10 },
		}, func() {
			ui.Column().Key("pr-code-body-"+prKey).Style(s.Width(s.Fill), s.Padding(0, theme.Space8, theme.Space16, theme.Space8)).Children(func() {
				for idx, file := range diff.Files {
					f := file
					fk := diffFileKey(prKey, f.Path)
					itemKey := fmt.Sprintf("pr-df-%s-%d", prKey, idx)
					look := icons.FileLookFor(filepath.Base(f.Path), false, false)

					// 每文件独立响应展开态，互不干扰其他已展开文件的 DiffView 实例。
					ui.DynamicOn(func() bool {
						_ = p.pageRev.Get()
						return p.diffOpenFiles[fk]
					}, func(isOpen bool) {
						curP := r.Peek()
						curM := prLocNow()
						badge, badgeCol := prDiffStatusLook(f.Status, curP)
						ds := p.diffStates[fk]
						diffstream.FileItem(diffstream.FileItemSpec{
							Key:         itemKey,
							Path:        f.Path,
							Icon:        look.Icon,
							IconColor:   look.Color(curP.DarkMix),
							Added:       f.Added,
							Removed:     f.Removed,
							StatusBadge: badge,
							StatusColor: badgeCol,
							Deleted:     f.Status == 'D',
							Open:        isOpen,
							ShowDir:     true,
							CopyTip:     curM.GitDiffCopyPath(),
							CopiedTip:   curM.GitDiffCopiedPath(),
							OnCopy: func(path string) {
								if p.app != nil && p.app.Host.WriteClipboardText != nil {
									p.app.Host.WriteClipboardText(path)
								}
							},
							OnToggle: func() {
								if p.diffOpenFiles[fk] {
									delete(p.diffOpenFiles, fk)
								} else {
									p.diffOpenFiles[fk] = true
									if _, ok := p.diffStates[fk]; !ok && !f.Binary && f.Patch != "" {
										p.diffStates[fk] = buildPREditorDiffState(f)
									}
								}
								p.bumpPage()
							},
							Body: func() {
								p.buildPRDiffFileBody(r, fk, f, ds, canSplitMemo.Get)
							},
						})
					})
				}
			})
		})
	})
}

func (p *Plugin) buildPRDiffFileBody(
	r ui.Reader[theme.Palette],

	fk string,
	f forge.DiffFile,
	ds *editor.DiffState,
	canSplitFn func() bool,
) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })

	ui.Column().Key("pr-df-body-"+fk).Style(
		s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.CodeBg })),
	).Children(func() {
		if f.TruncatedLines {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Text(prLocFn(locales.Messages.PrDiffTruncatedLines)).Style(s.FontSize(theme.FontLabel), s.TextColor(warn))
			})
		}
		switch {
		case f.Binary:
			ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(prLocFn(locales.Messages.GitDiffBinary)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			})
		case ds != nil:
			resolveCanSplit := func() bool {
				if canSplitFn == nil {
					return false
				}
				return canSplitFn()
			}
			applyDS := func(curP theme.Palette, canSplit bool) {
				if canSplit && p.diffSplit && f.Status != 'A' && f.Status != 'D' {
					ds.Layout = editor.DiffSplit
				} else {
					ds.Layout = editor.DiffUnified
				}
				ds.Wrap = p.diffWrap
				if p.shellHost.PlumeEditorTheme != nil {
					ds.Theme = p.shellHost.PlumeEditorTheme(curP, curP.CodeBg)
				}
				codeFont, codeSize, codeLH := "monospace", float32(12.5), float32(1.45)
				if p.app != nil {
					codeFont = p.app.ResolvedCodeFont()
					codeSize = p.app.Prefs.CodeFontSizeValue()
					codeLH = p.app.Prefs.CodeLineHeightValue()
				}
				ds.Font = editor.Font{Family: codeFont, Size: codeSize}
				ds.LineHeight = codeLH
			}
			applyDS(r.Peek(), ui.Untrack(resolveCanSplit))
			paneKey := fmt.Sprintf("win-%p-pr-diff-%s", ui.Current(), fk)
			mountedDS := kit.AcquireDiffState(paneKey, ds)
			firstSync := true
			type prDiffKey struct {
				page, settings uint64
				palette        theme.Palette
				canSplit       bool
			}
			ui.Watch(func() prDiffKey {
				key := prDiffKey{page: p.pageRev.Get(), palette: r.Get(), canSplit: resolveCanSplit()}
				if p.app != nil {
					key.settings = p.app.Signals.Watch(kit.DomainSettings)
				}
				return key
			}, func(cur, _ prDiffKey) {
				if firstSync {
					firstSync = false
					return
				}
				applyDS(cur.palette, cur.canSplit)
				kit.RefreshDiffState(ds)
				kit.SyncDiffClones(ds)
			})
			if mountedDS.FitContent {
				kit.DiffView(mountedDS).Key("pr-dv-" + fk).Style(s.Width(s.Fill))
			} else {
				ui.Box().Key("pr-dv-box-"+fk).Style(s.Width(s.Fill), s.Height(360), s.Overflow(s.Clip)).Children(func() {
					kit.DiffView(mountedDS).Key("pr-dv-"+fk).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			}
		default:
			ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(prLocFn(locales.Messages.GitDiffNoLineDiff)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
			})
		}
	})
}

func prDiffStatusLook(st byte, pal theme.Palette) (string, s.Color) {
	switch st {
	case 'A':
		return "A", pal.Ok
	case 'D':
		return "D", pal.Danger
	case 'R':
		return "R", pal.Violet
	default:
		return "M", pal.Accent
	}
}

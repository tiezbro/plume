// panel_git_diff_item.go 渲染改动、历史与分支对比三视图共用的手风琴文件行、内联 Diff 体、状态标与滚动边缘渐隐。
package git

import (
	"cmp"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// gitDiffFileItemSpec 描述改动、历史提交与分支对比共用的文件行渲染参数。
type gitDiffFileItemSpec struct {
	tabID        int
	st           *state.GitPanelState
	item         gitutil.DiffItem
	openFn       func() bool
	indent       float32
	showDir      bool
	canSplitFn   func() bool
	commentable  bool
	onToggle     func()
	extraActions func()
}

// gitDiffTreeSpec 描述目录树递归渲染参数。
type gitDiffTreeSpec struct {
	tabID       int
	st          *state.GitPanelState
	scopeKey    string
	nodes       []*gitutil.TreeNode
	depth       int
	isOpen      func(string) bool
	onToggle    func(gitutil.DiffItem)
	actionsFor  func(gitutil.DiffItem)
	canSplitFn  func() bool
	commentable bool
}

// refFileDiffItem 将提交或分支对比的 RefFileChange 转换为统一手风琴 DiffItem。
func refFileDiffItem(keyPrefix string, fc gitutil.RefFileChange) gitutil.DiffItem {
	return gitutil.DiffItem{
		Key:     keyPrefix + fc.Path,
		Path:    fc.Path,
		OldPath: fc.OldPath,
		Status:  fc.Status,
		Added:   fc.Added,
		Removed: fc.Removed,
		Binary:  fc.Binary,
	}
}

// buildGitDiffFileItem 是改动、历史提交与分支对比三视图共用的手风琴文件行（单文件独立 ui.Show 展开不重建兄弟 DiffView）。
func (a *view) buildGitDiffFileItem(spec gitDiffFileItemSpec) {
	tabID := spec.tabID
	st := spec.st
	item := spec.item
	openFn := spec.openFn
	indent := spec.indent
	showDir := spec.showDir
	canSplitFn := spec.canSplitFn
	commentable := spec.commentable
	onToggle := spec.onToggle
	extraActions := spec.extraActions

	pal, openMemo := theme.Reader(), ui.NewMemo(openFn)
	dir, name := splitGitDisplayPath(item.Path)
	isDir := strings.HasSuffix(item.Path, "/")
	deleted := item.Status == 'D'
	renamed := item.OldPath != "" && item.OldPath != item.Path
	baseBgOf := func(cur theme.Palette, open bool) s.Color {
		if open {
			return cur.CodeBg
		}
		return cur.Shell
	}
	ui.Column().Key(fmt.Sprintf("git-df-%d-%s", tabID, item.Key)).Style(
		s.Width(s.Fill), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(func() s.Color {
			cur := pal.Get()
			if openMemo.Get() {
				return cur.Line
			}
			return cur.LineSoft
		}),
	).Children(func() {
		ui.Box().Key(fmt.Sprintf("git-df-pin-%d-%s", tabID, item.Key)).Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Background(func() s.Color { return baseBgOf(pal.Get(), openMemo.Get()) }),
			s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			s.When(openMemo.Get, s.Position(s.Sticky), s.Top(0), s.ZIndex(10), s.BorderWidth(0, 0, 1, 0)),
		).Children(func() {
			hovered, copied := ui.NewSignal(false), ui.NewSignal(false)
			head := ui.Row().Key(fmt.Sprintf("git-df-hd-%d-%s", tabID, item.Key)).Group().Style(
				s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, 12, 0, indent), s.Gap(6), s.Align(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					bg := baseBgOf(cur, openMemo.Get())
					return s.Of(s.Background(bg), s.Hover(s.Background(bg.MixOklab(cur.Ink, 0.055))), theme.HoverAttr(cur.Animating))
				}),
			)
			head.OnHover(hovered.Set)
			headSize, firstOpen := head.Size(), true
			ui.Watch(openMemo.Get, func(_, _ bool) {
				if firstOpen {
					firstOpen = false
					return
				}
				if head.Valid() {
					head.Repaint()
				}
			})
			theme.RepaintOn(head, pal)
			head.DrawOver(func(painter *ui.Painter, r ui.Rect) {
				cur := pal.Peek()
				if openMemo.Peek() {
					painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: 2, H: r.H}, cur.Accent, 0)
				} else if painter.Hovered() {
					painter.Fill(ui.Rect{X: r.X, Y: r.Y, W: 2, H: r.H}, cur.Ink.Alpha(0.26), 0)
				}
			})
			showActions := func() bool { return hovered.Get() || copied.Get() }
			showMeta := func() bool {
				w := headSize.Get().Width
				return w == 0 || w >= gitWideRowMinW || !showActions()
			}

			head.Children(func() {
				tip := item.Path
				if renamed {
					tip = item.OldPath + " → " + item.Path
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        fmt.Sprintf("git-df-tg-%d-%s", tabID, item.Key),
					Label:      func() string { return item.Path },
					Tooltip:    func() string { return tip },
					Tone:       primitive.ToneBare,
					Align:      s.Center,
					Expanded:   openMemo.Get,
					ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0), s.Height(s.Fill)},
					OnClick:    onToggle,
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
							anim.RotatingChevron(openMemo.Get, 12, func() s.Color {
								cur := pal.Get()
								if openMemo.Get() {
									return cur.InkMuted
								}
								return cur.InkFaint
							}, 0, false).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.GroupHover(s.TextColor(cur.InkMuted)) }))
							fileIcon, _ := gitFileLookFor(name, isDir, pal.Peek())
							ui.Icon(fileIcon).Style(
								s.Width(13), s.Height(13), s.NoShrink(true),
								s.TextColor(func() s.Color {
									_, col := gitFileLookFor(name, isDir, pal.Get())
									return col
								}),
							)
							nameAttrs := []s.Attr{s.FontSize(13), s.FontWeight(500), s.SingleLine(true), s.NoShrink(true)}
							if deleted {
								nameAttrs = append(nameAttrs, s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Strikethrough(true))
							} else {
								nameAttrs = append(nameAttrs, s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })))
							}
							ui.Text(name).Style(nameAttrs...)
							faint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
							if renamed {
								ui.Text(item.OldPath+" → "+item.Path).Style(s.FontSize(12), s.TextColor(faint), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							} else if showDir && dir != "" {
								ui.Text(dir).Style(s.FontSize(12), s.TextColor(faint), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							} else {
								ui.Spacer()
							}
						})
					},
				})
				ui.Show(showActions, func() {
					ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(func() {
						btn, _ := kit.CopyIconButton(kit.CopyButtonSpec{
							Key:      fmt.Sprintf("git-df-cp-%d-%s", tabID, item.Key),
							Label:    locales.GitDiffCopyPath(),
							Text:     func() string { return item.Path },
							Copied:   copied,
							Size:     22,
							IconSize: 12,
							Radius:   pal.Peek().RBtn,
						})
						btn.Tooltip(func() string {
							if copied.Get() {
								return locales.GitDiffCopiedPath()
							}
							return locales.GitDiffCopyPath()
						})
						if extraActions != nil {
							extraActions()
						}
					})
				})
				ui.Show(showMeta, func() {
					ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
						gitDiffStatRow(item.Added, item.Removed, true)
						if item.Status != 0 {
							buildGitStatusBadge(item.Status)
						}
					})
				})
			})
		})
		ui.Show(openMemo.Get, func() { a.buildGitDiffFileBody(tabID, st, item, canSplitFn, commentable) })
	})
}

type gitDiffBodyKey struct {
	kind   uint8
	gen    int
	errTxt string
	size   int64
}

type gitDiffSyncKey struct {
	pal               theme.Palette
	canSplit, s, w    bool
	settingsRev, pRev uint64
}

func buildGitDiffBodyKey(e *state.GitDiffEntry) gitDiffBodyKey {
	switch {
	case e == nil || e.Loading:
		return gitDiffBodyKey{kind: 0}
	case e.ErrText != "":
		return gitDiffBodyKey{kind: 1, gen: e.Gen, errTxt: e.ErrText}
	case e.IsDir:
		return gitDiffBodyKey{kind: 2, gen: e.Gen}
	case e.IsImage:
		return gitDiffBodyKey{kind: 3, gen: e.Gen, size: e.SizeBytes}
	case e.Binary:
		return gitDiffBodyKey{kind: 4, gen: e.Gen, size: e.SizeBytes}
	case e.DiffState == nil:
		return gitDiffBodyKey{kind: 5, gen: e.Gen}
	default:
		return gitDiffBodyKey{kind: 6, gen: e.Gen}
	}
}

func (a *view) buildGitDiffFileBody(tabID int, st *state.GitPanelState, item gitutil.DiffItem, canSplitFn func() bool, commentable bool) {
	c, pal := ui.Current(), theme.Reader()
	panelRev, settingsRev := a.signals.Signal(kit.DomainPanel), a.signals.Signal(kit.DomainSettings)
	bodyKeyMemo := ui.NewMemo(watchRev(panelRev, func() gitDiffBodyKey {
		return buildGitDiffBodyKey(st.DiffCache[item.Key])
	}))
	ui.Column().Key(fmt.Sprintf("git-df-body-%d-%s", tabID, item.Key)).Style(
		s.Width(s.Fill), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.CodeBg })),
	).Children(func() {
		ui.DynamicOn(bodyKeyMemo.Get, func(bk gitDiffBodyKey) {
			entry := st.DiffCache[item.Key]
			if bk.kind == 3 && entry != nil {
				a.buildGitImageDiffBody(tabID, item, entry)
				return
			}
			if bk.kind != 6 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(14, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string {
						if bk.kind == 1 {
							return bk.errTxt
						}
						if bk.kind == 4 && bk.size > 0 {
							return locales.GitDiffBinarySized(kit.FormatByteSize(bk.size))
						}
						return [...]string{locales.GitDiffLoading(), "", locales.GitDiffUntrackedDir(), "", locales.GitDiffBinary(), locales.GitDiffNoLineDiff()}[bk.kind]
					}).Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						if bk.kind == 1 {
							return cur.Danger
						}
						return cur.InkFaint
					})))
				})
				return
			}
			if entry == nil || entry.DiffState == nil {
				return
			}
			srcDS := entry.DiffState
			ds := kit.AcquireDiffState(fmt.Sprintf("win-%p-git-tab-%d-%s", c, tabID, item.Key), srcDS)
			applyDS := func(curP theme.Palette, canSplit bool) {
				mode, wrap, ind := editor.DiffUnified, a.prefs.DiffWrapEnabled(), a.prefs.DiffIndicators()
				if canSplit && a.prefs.DiffSplit && !entry.OldEmpty && !entry.NewEmpty {
					mode = editor.DiffSplit
				}
				var th *editor.Theme
				if a.host.PlumeEditorTheme != nil {
					th = a.host.PlumeEditorTheme(curP, curP.CodeBg)
				}
				font, lh := editor.Font{Family: a.resolvedCodeFont(), Size: a.prefs.CodeFontSizeValue()}, a.prefs.CodeLineHeightValue()
				for _, t := range []*editor.DiffState{srcDS, ds} {
					t.Layout = mode
					t.Wrap = wrap
					t.Indicators = ind
					t.Theme = th
					t.Font = font
					t.LineHeight = lh
				}
				if commentable {
					a.wireGitDiffComments(tabID, st, item, entry, ds)
				} else {
					ds.LineSelection = false
					ds.OnLineSelection = nil
					ds.OnGutterButton = nil
					ds.Annotations = nil
					ds.RenderAnnotation = nil
				}
			}
			applyDS(pal.Peek(), ui.Untrack(canSplitFn))
			firstSync := true
			ui.Watch(func() gitDiffSyncKey {
				return gitDiffSyncKey{pal: pal.Get(), canSplit: canSplitFn(), s: a.prefs.DiffSplit, w: a.prefs.DiffWrapEnabled(), settingsRev: settingsRev.Get(), pRev: panelRev.Get()}
			}, func(cur, _ gitDiffSyncKey) {
				if firstSync {
					firstSync = false
					return
				}
				applyDS(cur.pal, cur.canSplit)
				kit.RefreshDiffState(ds)
				kit.SyncDiffClones(srcDS)
			})
			dvKey := fmt.Sprintf("git-dv-%d-%s-%d", tabID, item.Key, entry.Gen)
			if entry.Fit {
				kit.DiffView(ds).Key(dvKey).Style(s.Width(s.Fill))
			} else {
				box := ui.Box().Key(dvKey+"-box").Style(s.Width(s.Fill), s.Height(420), s.Overflow(s.Clip))
				kit.GuardNestedEditorScroll(box, ds.ScrollY)
				box.Children(func() { kit.DiffView(ds).Key(dvKey).Style(s.Width(s.Fill), s.Height(s.Fill)) })
			}
		})
	})
}

func (a *view) buildGitImageDiffBody(tabID int, item gitutil.DiffItem, entry *state.GitDiffEntry) {
	c, pal := ui.Current(), theme.Reader()
	if entry.ImageTooLarge && entry.OldImage == nil && entry.NewImage == nil {
		ui.Box().Style(s.Width(s.Fill), s.Padding(14, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(locales.GitP8ImageTooLarge).Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		})
		return
	}
	mode, sz := diffstream.ImageDiffSideBySide, max(entry.SizeBytes, max(entry.NewSizeBytes, entry.OldSizeBytes))
	if item.Status == 'A' || item.Status == '?' {
		mode = diffstream.ImageDiffAfterOnly
	} else if item.Status == 'D' {
		mode = diffstream.ImageDiffBeforeOnly
	}
	// 图片对比的标签与兜底文案经 diffstream 组件转进子体，无法被认领：以语言为键只重建这块对比。
	ui.DynamicOn(c.Locale, func(loc string) {
		m := locales.In(loc)
		fallback := m.GitDiffBinary()
		if sz > 0 {
			fallback = m.GitDiffBinarySized(kit.FormatByteSize(sz))
		}
		diffstream.ImageDiff(diffstream.ImageDiffSpec{
			Key: fmt.Sprintf("git-img-%d-%s-%d", tabID, item.Key, entry.Gen), Mode: mode,
			OldBmp: entry.OldImage, OldWidth: entry.OldImgW, OldHeight: entry.OldImgH, OldSizeBytes: entry.OldSizeBytes,
			NewBmp: entry.NewImage, NewWidth: entry.NewImgW, NewHeight: entry.NewImgH, NewSizeBytes: entry.NewSizeBytes,
			BeforeLabel: m.GitP8ImageBefore(), AfterLabel: m.GitP8ImageAfter(), EmptyLabel: m.GitP8ImageEmpty(), BinaryFallbackText: fallback,
		})
	})
}

func gitDiffStatRow(added, removed int, alignEnd bool) {
	diffstream.StatRow(added, removed, alignEnd)
}

func buildGitStatusBadge(code byte) {
	pal := theme.Reader()
	glyph := cmp.Or(map[byte]string{'A': "A", '?': "U", 'D': "D", 'R': "R"}[code], "M")
	fgOf := func(cur theme.Palette) (s.Color, float32) {
		switch code {
		case 'A', '?':
			return cur.Ok, 0.12
		case 'D':
			return cur.Danger, 0.12
		case 'R':
			return cur.Violet, 0.14
		}
		return cur.Accent, 0.12
	}
	ui.Box().Style(
		s.Width(18), s.Height(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			fg, a := fgOf(cur)
			return s.Of(s.Radius(cur.RSM), s.Background(fg.Alpha(a)))
		}),
	).Tooltip(func() string {
		switch code {
		case 'A':
			return locales.GitDiffStatusAdded()
		case '?':
			return locales.GitDiffStatusUntracked()
		case 'D':
			return locales.GitDiffStatusDeleted()
		case 'R':
			return locales.GitDiffStatusRenamed()
		default:
			return locales.GitDiffStatusModified()
		}
	}).Children(func() {
		ui.Text(glyph).Style(
			s.Font("monospace"), s.FontSize(11.5), s.FontWeight(500),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
				fg, _ := fgOf(cur)
				return fg
			})),
			s.SingleLine(true),
		)
	})
}

func (a *view) buildGitDiffTreeNodes(spec gitDiffTreeSpec) {
	pal := theme.Reader()
	panelRev := a.signals.Signal(kit.DomainPanel)
	indent := gitTreeIndentBase + float32(spec.depth)*gitTreeIndentStep
	for _, node := range spec.nodes {
		if node.IsFile && node.File != nil {
			f := *node.File
			a.buildGitDiffFileItem(gitDiffFileItemSpec{
				tabID:       spec.tabID,
				st:          spec.st,
				item:        f,
				openFn:      watchRev(panelRev, func() bool { return spec.isOpen(f.Path) }),
				indent:      indent,
				showDir:     false,
				canSplitFn:  spec.canSplitFn,
				commentable: spec.commentable,
				onToggle:    func() { spec.onToggle(f) },
				extraActions: func() {
					spec.actionsFor(f)
				},
			})
			continue
		}
		n, dirKey := node, spec.scopeKey+":"+node.Path
		expMemo := ui.NewMemo(watchRev(panelRev, func() bool {
			return !spec.st.CollapsedDirs[dirKey]
		}))
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       fmt.Sprintf("git-tree-dir-%d-%s", spec.tabID, dirKey),
			Label:     func() string { return n.Name },
			Tone:      primitive.ToneGhost,
			Radius:    primitive.RadiusNone,
			FillWidth: true,
			Height:    30,
			Padding:   s.Padding(0, 12, 0, indent),
			Expanded:  expMemo.Get,
			ExtraStyle: []s.Attr{
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			},
			OnClick: func() {
				if spec.st.CollapsedDirs[dirKey] {
					delete(spec.st.CollapsedDirs, dirKey)
				} else {
					spec.st.CollapsedDirs[dirKey] = true
				}
				a.signals.Notify(kit.DomainPanel)
			},
			Children: func(primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					chevronColor := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
					anim.RotatingChevron(expMemo.Get, 11, chevronColor, 0, false).Style(
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.GroupHover(s.TextColor(cur.InkMuted))
						}),
					)
					ui.Icon(func() *ui.SVG {
						if expMemo.Get() {
							return icons.FolderOpen
						}
						return icons.Folder
					}).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(func() s.Color {
						if expMemo.Get() {
							return pal.Get().Accent.Alpha(0.80)
						}
						return pal.Get().InkFaint
					}))
					ui.Text(n.Name).Style(s.FontSize(12.5), s.FontWeight(500), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
						}))
					ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
						gitDiffStatRow(n.Added, n.Removed, true)
						ui.Box().Style(s.Width(18), s.NoShrink(true))
					})
				})
			},
		})
		ui.Show(expMemo.Get, func() {
			childSpec := spec
			childSpec.nodes = n.Children
			childSpec.depth = spec.depth + 1
			a.buildGitDiffTreeNodes(childSpec)
		})
	}
}

// buildGitSectionBar 渲染通栏分区头（已暂存 / 未暂存），带计数胶囊、分区增删统计与右侧动作按钮。
func buildGitSectionBar(key, label string, count, added, removed int, actions func()) {
	pal := theme.Reader()
	ui.Row().Key(key).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(32), s.Padding(0, 10, 0, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Shell.MixOklab(cur.Card, 0.55)), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(12), s.FontWeight(500),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.SingleLine(true), s.NoShrink(true),
		)
		ui.Box().Style(s.MinWidth(18), s.Height(18), s.Padding(0, 5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RSM), s.Background(cur.Ink.Alpha(0.06))) }),
		).Children(func() {
			ui.Text(fmt.Sprintf("%d", count)).Style(
				s.FontSize(11.5), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.SingleLine(true),
			)
		})
		if added > 0 || removed > 0 {
			ui.Box().Style(s.Padding(0, 0, 0, 2), s.NoShrink(true)).Children(func() { gitDiffStatRow(added, removed, false) })
		}
		ui.Spacer().Style(s.MinWidth(4))
		if actions != nil {
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(actions)
		}
	})
}

// page_diff.go 渲染拉取请求独立「代码」Tab：紧凑统计栏、按文件懒加载 diff_workspace.patch、
// DiffStateCache 按需取得/释放（折叠文件绝不构造编辑器）与零盲目克隆多窗格同步。
package pullrequests

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildPRDiffSection(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	v pluginsurface.View,
	deps Deps,
	prKey string,
	detail *pluginapi.DiffWorkspaceDetailResponse,
	codeScroll *ui.ScrollState,
	widthFn func() float32,
	isDisposed func() bool,
) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	sec := ui.Column().Key("pr-diff-sec-"+prKey).Style(
		s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	)
	// 构建期单次绑定容器尺寸信号，避免在渲染或滚动闭包内重复分配测量订阅。
	secSize := sec.Size()
	canSplitMemo := ui.NewMemo(func() bool {
		w := secSize.Get().Width
		if w <= 0 {
			w = widthFn()
		}
		return w >= diffstream.SplitMinWidth
	})

	sec.Children(func() {
		files := detail.Files
		if len(files) == 0 {
			ui.Box().Style(
				s.Grow(1), s.Width(s.Fill), s.Padding(theme.Space24), s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Text(prWSLocFn(locales.Messages.PrNoDiff)).Style(
					s.FontSize(theme.FontSmall), s.TextColor(inkFaint),
				)
			})
			return
		}

		totalAdded := 0
		totalRemoved := 0
		for _, f := range files {
			totalAdded += f.Added
			totalRemoved += f.Removed
		}
		anyExpandedFn := func() bool {
			_ = ws.revSig.Get()
			for _, f := range files {
				if ws.isFileOpen(ws.filePatchKey(prKey, f.Path)) {
					return true
				}
			}
			return false
		}

		fileCount := detail.TotalFiles
		if fileCount == 0 {
			fileCount = len(files)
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
				if ws.diffSplit {
					initSel = 1
				}
				splitSig := ui.NewSignal(initSel)
				ui.Watch(ws.revSig.Get, func(_, _ uint64) {
					want := 0
					if ws.diffSplit {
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
					ws.diffSplit = next == 1
					ws.bump()
				})
			})
			action.IconButton(action.IconSpec{
				Key:      "pr-diff-wrap-" + prKey,
				Icon:     icons.WrapText,
				Label:    prWSLocFn(locales.Messages.PreviewWrapTooltip),
				Tooltip:  prWSLocFn(locales.Messages.PreviewWrapTooltip),
				Size:     22,
				IconSize: 12.5,
				Active: func() bool {
					_ = ws.revSig.Get()
					return ws.diffWrap
				},
				ShrinkZero: true,
				OnClick: func() {
					ws.diffWrap = !ws.diffWrap
					ws.bump()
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
					for _, f := range files {
						ws.setFileOpen(prKey, f, nextOpen, v.Call, isDisposed)
					}
					ws.bump()
				},
			})
		})

		if detail.TruncatedFiles {
			ui.Box().Style(
				s.NoShrink(true), s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space8, theme.Space16),
			).Children(func() {
				feedback.Banner(feedback.BannerSpec{
					Key:   "pr-diff-trunc-files-" + prKey,
					Tone:  feedback.BannerWarning,
					Icon:  icons.TriangleAlert,
					Title: func() string { return locales.PrDiffTruncatedFiles(len(files), detail.TotalFiles) },
				})
			})
		}

		layout.NativeScroll("pr-code-scroll-"+prKey, codeScroll, layout.NativeScrollOptions{
			TopInset:    2,
			BottomInset: func() float32 { return 10 },
		}, func() {
			ui.Column().Key("pr-code-body-"+prKey).Style(
				s.Width(s.Fill), s.Padding(0, theme.Space8, theme.Space16, theme.Space8),
			).Children(func() {
				for idx, file := range files {
					f := file
					fk := ws.filePatchKey(prKey, f.Path)
					itemKey := fmt.Sprintf("pr-df-%s-%d", prKey, idx)
					look := icons.FileLookFor(filepath.Base(f.Path), false, false)
					stByte := prDiffStatusByte(f.Status)

					// 每文件独立响应展开态：折叠态零编辑器构建、零补丁拉取，互不干扰其他文件。
					ui.DynamicOn(func() bool {
						_ = ws.revSig.Get()
						return ws.isFileOpen(fk)
					}, func(isOpen bool) {
						curP := r.Peek()
						curM := prWSLocNow()
						badge, badgeCol := prDiffStatusLook(stByte, curP)
						diffstream.FileItem(diffstream.FileItemSpec{
							Key:         itemKey,
							Path:        f.Path,
							Icon:        look.Icon,
							IconColor:   look.Color(curP.DarkMix),
							Added:       f.Added,
							Removed:     f.Removed,
							StatusBadge: badge,
							StatusColor: badgeCol,
							Deleted:     stByte == 'D',
							Open:        isOpen,
							ShowDir:     true,
							CopyTip:     curM.GitDiffCopyPath(),
							CopiedTip:   curM.GitDiffCopiedPath(),
							OnCopy: func(fp string) {
								if c != nil {
									c.WriteClipboard(fp)
								}
							},
							OnToggle: func() {
								ws.toggleFileOpen(prKey, f, v.Call, isDisposed)
							},
							Body: func() {
								buildPRDiffFileBody(r, c, ws, v, deps, prKey, f, stByte, canSplitMemo.Get, isDisposed)
							},
						})
					})
				}
			})
		})
	})
}

func buildPRDiffFileBody(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	v pluginsurface.View,
	deps Deps,
	prKey string,
	f pluginapi.DiffWorkspaceFile,
	stByte byte,
	canSplitFn func() bool,
	isDisposed func() bool,
) {
	fk := ws.filePatchKey(prKey, f.Path)
	ck := ws.fileCacheKey(prKey, f.Path)
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	statusMemo := ui.NewMemo(func() string {
		_ = ws.patchRevSig.Get()
		ent := ws.diffPatches[fk]
		ver := prDiffFileVersion(f, ent)
		_, hasSrc := prDiffSourceFor(f, ent)
		switch {
		case ent != nil && ent.errText != "":
			return "err:" + ent.errText
		case f.Binary || (ent != nil && ent.resp.Binary):
			return "bin"
		case (ws.diffCache != nil && ws.diffCache.Has(ck, ver)) || hasSrc:
			return "ok:" + ver
		case ent != nil && ent.loading:
			return "load"
		default:
			return "empty"
		}
	})

	ui.Column().Key("pr-df-body-"+fk).Style(
		s.Width(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.CodeBg })),
	).Children(func() {
		truncatedFn := func() bool {
			_ = ws.patchRevSig.Get()
			ent := ws.diffPatches[fk]
			return f.TooLarge || (ent != nil && ent.resp.Truncated)
		}
		ui.Show(truncatedFn, func() {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Text(prWSLocFn(locales.Messages.PrDiffTruncatedLines)).Style(
					s.FontSize(theme.FontLabel), s.TextColor(warn),
				)
			})
		})

		ui.DynamicOn(statusMemo.Get, func(st string) {
			if errMsg, isErr := strings.CutPrefix(st, "err:"); isErr {
				ui.Row().Style(
					s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center),
				).Children(func() {
					ui.Text(errMsg).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.Grow(1), s.MinWidth(0))
					action.Button(action.ButtonSpec{
						Key:   "pr-df-retry-" + fk,
						Label: prWSLocFn(locales.Messages.CommonRetry),
						Tone:  action.ToneOutline,
						Size:  action.SizeXS,
						OnClick: func() {
							ent := ws.ensurePatchEntry(fk)
							ent.open = true
							ws.loadFilePatch(prKey, f, ent, v.Call, isDisposed)
							ws.bumpPatch()
						},
					})
				})
				return
			}
			switch st {
			case "bin":
				buildDiffBodyNotice(locales.GitDiffBinary, inkFaint)
				return
			case "load":
				buildDiffBodyNotice(locales.GitDiffLoading, inkFaint)
				return
			case "empty":
				buildDiffBodyNotice(locales.GitDiffNoLineDiff, inkFaint)
				return
			}

			ver, ok := strings.CutPrefix(st, "ok:")
			if !ok {
				buildDiffBodyNotice(locales.GitDiffNoLineDiff, inkFaint)
				return
			}
			ent := ws.diffPatches[fk]
			cache := ws.ensureDiffCache(deps)
			ds, built := cache.GetOrBuild(ck, ver, func() (diffstream.DiffSource, bool) {
				return prDiffSourceFor(f, ent)
			})
			if !built || ds == nil {
				buildDiffBodyNotice(locales.GitDiffNoLineDiff, inkFaint)
				return
			}
			mountPRDiffEditor(r, c, ws, deps, v.SurfaceID, fk, ck, stByte, ds, canSplitFn)
		})
	})
}

func buildDiffBodyNotice(labelFn func() string, fg func() s.Color) {
	ui.Box().Style(
		s.Width(s.Fill), s.Padding(theme.Space12), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.TextColor(fg))
	})
}

func mountPRDiffEditor(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	deps Deps,
	surfaceID string,
	fk string,
	ck string,
	stByte byte,
	ds *editor.DiffState,
	canSplitFn func() bool,
) {
	resolveCanSplit := func() bool {
		if canSplitFn == nil {
			return false
		}
		return canSplitFn()
	}
	applyDS := func(curP theme.Palette, canSplit bool) {
		if canSplit && ws.diffSplit && stByte != 'A' && stByte != 'D' {
			ds.Layout = editor.DiffSplit
		} else {
			ds.Layout = editor.DiffUnified
		}
		ds.Wrap = ws.diffWrap
		if deps.EditorTheme != nil {
			ds.Theme = deps.EditorTheme(curP)
		}
		ds.Font = editor.Font{Family: "monospace", Size: 12.5}
		ds.LineHeight = 1.45
	}
	applyDS(r.Peek(), ui.Untrack(resolveCanSplit))

	paneKey := fmt.Sprintf("surf-%s-pr-diff-%s", surfaceID, fk)
	mountedDS := ws.acquireDiffState(paneKey, ck, ds)
	firstSync := true
	type diffWatchKey struct {
		rev      uint64
		palette  theme.Palette
		canSplit bool
	}
	ui.Watch(func() diffWatchKey {
		return diffWatchKey{
			rev:      ws.revSig.Get(),
			palette:  r.Get(),
			canSplit: resolveCanSplit(),
		}
	}, func(cur, _ diffWatchKey) {
		if firstSync {
			firstSync = false
			return
		}
		applyDS(cur.palette, cur.canSplit)
		ws.refreshDiffState(ds)
		ws.syncDiffClones(ck, ds)
	})

	dvKey := "pr-dv-" + fk
	if mountedDS.FitContent {
		buildLocalizedDiffView(ws, mountedDS, dvKey)
		return
	}
	box := ui.Box().Key(dvKey+"-box").Style(s.Width(s.Fill), s.Height(360), s.Overflow(s.Clip))
	attachNestedDiffScrollGuard(c, box, mountedDS.ScrollY)
	box.Children(func() {
		buildLocalizedDiffView(ws, mountedDS, dvKey)
	})
}

func buildLocalizedDiffView(ws *prWorkspaceState, st *editor.DiffState, key string) {
	if st == nil {
		return
	}
	if st.RenderSeparator == nil {
		// 隔离 MyGo DefaultSeparator 布局期读取 c.Locale()，防止触发整窗语言重建。
		st.RenderSeparator = func(el ui.Element, sep *editor.DiffSeparator) {
			ui.Untrack(func() struct{} {
				editor.DefaultSeparator(el, sep)
				return struct{}{}
			})
		}
	}
	if st.RenderGutterButton == nil {
		st.RenderGutterButton = func(el ui.Element, rng editor.DiffLineRange) {
			ui.Untrack(func() struct{} {
				editor.DefaultGutterButton(el, rng)
				return struct{}{}
			})
		}
	}
	if st.RenderHunkActions == nil {
		st.RenderHunkActions = func(el ui.Element, act *editor.DiffHunkActions) {
			ui.Untrack(func() struct{} {
				editor.DefaultHunkActions(el, act)
				return struct{}{}
			})
		}
	}

	slot := ws.bindDiffLayoutSlot(st)
	type dvKey struct {
		locale string
		rev    uint64
	}
	ui.Box().Key(key).Style(s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(func() dvKey {
			return dvKey{locale: locales.ActiveLocale(), rev: slot.rev.Get()}
		}, func(dvKey) {
			slot.layout = st.Layout
			attrs := []s.Attr{s.Width(s.Fill)}
			if !st.FitContent {
				attrs = append(attrs, s.Height(s.Fill))
			}
			editor.DiffView(st).Style(attrs...)
		})
	})
}

func (ws *prWorkspaceState) bindDiffLayoutSlot(st *editor.DiffState) *prWSDiffLayoutSlot {
	tok := uint64(1)
	if prev := ws.diffLayoutSlots[st]; prev != nil {
		tok = prev.token + 1
	}
	slot := &prWSDiffLayoutSlot{
		layout: st.Layout,
		rev:    ui.NewSignal(uint64(0)),
		token:  tok,
	}
	ws.diffLayoutSlots[st] = slot
	ui.OnCleanup(func() {
		if cur := ws.diffLayoutSlots[st]; cur != nil && cur.token == tok {
			delete(ws.diffLayoutSlots, st)
		}
	})
	return slot
}

func (ws *prWorkspaceState) refreshDiffState(st *editor.DiffState) {
	if st == nil {
		return
	}
	if slot := ws.diffLayoutSlots[st]; slot != nil && slot.layout != st.Layout {
		slot.layout = st.Layout
		slot.rev.Set(slot.rev.Peek() + 1)
		return
	}
	st.Refresh()
}

// acquireDiffState 为单窗格零克隆持有 src；同缓存键的并发第二窗格自动分配共享缓冲的隔离副本。
func (ws *prWorkspaceState) acquireDiffState(paneID, cacheKey string, src *editor.DiffState) *editor.DiffState {
	if src == nil {
		return nil
	}
	if paneID == "" {
		paneID = "default"
	}
	g := ws.diffMounts[cacheKey]
	if g == nil {
		g = &prWSDiffMountGroup{}
		ws.diffMounts[cacheKey] = g
	}
	if g.owner == "" || g.owner == paneID {
		g.owner = paneID
		g.token++
		tok := g.token
		ui.OnCleanup(func() {
			if g.owner == paneID && g.token == tok {
				g.owner = ""
				if len(g.clones) == 0 {
					delete(ws.diffMounts, cacheKey)
				}
			}
		})
		return src
	}

	initY := src.ScrollY()
	clone := prCloneDiffState(src)
	if g.clones == nil {
		g.clones = map[string]*prWSDiffCloneSlot{}
	}
	tok := uint64(1)
	if prev := g.clones[paneID]; prev != nil {
		tok = prev.token + 1
	}
	g.clones[paneID] = &prWSDiffCloneSlot{state: clone, token: tok}
	ui.OnCleanup(func() {
		if y := clone.ScrollY(); y != initY {
			src.SetScrollY(y)
		}
		if slot := g.clones[paneID]; slot != nil && slot.token == tok {
			delete(g.clones, paneID)
		}
		if g.owner == "" && len(g.clones) == 0 {
			delete(ws.diffMounts, cacheKey)
		}
	})
	return clone
}

func (ws *prWorkspaceState) syncDiffClones(cacheKey string, src *editor.DiffState) {
	if src == nil {
		return
	}
	g := ws.diffMounts[cacheKey]
	if g == nil || len(g.clones) == 0 {
		return
	}
	for _, slot := range g.clones {
		dst := slot.state
		if dst == nil {
			continue
		}
		dst.Layout = src.Layout
		dst.Theme = src.Theme
		dst.Font = src.Font
		dst.LineHeight = src.LineHeight
		dst.Wrap = src.Wrap
		ws.refreshDiffState(dst)
	}
}

// panel_preview_view.go 渲染文本/Markdown/图片/PDF 预览窗格及文件图标、体积格式化辅助。
package preview

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	previewRevealHold     = 1400 * time.Millisecond // 跳行高亮停留时长（对齐 Electron .cm-file-reveal 1400ms）
	previewRevealFade     = 360 * time.Millisecond  // 跳行高亮淡出时长
	previewRevealStep     = 16 * time.Millisecond   // 跳行淡出定时器步进周期
	previewRevealMaxAlpha = float32(0.18)           // 跳行强调底色透明度
)

// applyPreviewRevealHighlight 在只读编辑器上渲染跳行强调高亮（停留 1.4s 后平滑淡出，减弱动效时到期瞬清）。
func (a *view) applyPreviewRevealHighlight(st *TabState, pal ui.Reader[theme.Palette]) {
	if st == nil || st.Ed == nil {
		return
	}
	ed := st.Ed
	if st.RevealLine <= 0 || st.TextSlice == SliceTail {
		st.RevealLine = 0
		st.RevealAt = time.Time{}
		ed.LineBackgrounds = nil
		return
	}
	lineIdx := st.RevealLine - 1
	if ed.Buffer != nil && lineIdx >= ed.Buffer.LineCount() {
		st.RevealLine = 0
		st.RevealAt = time.Time{}
		ed.LineBackgrounds = nil
		return
	}
	cur := ui.Current()
	now := cur.Now()
	if st.RevealAt.IsZero() {
		st.RevealAt = now
	}
	computeAlpha := func(t time.Time) (alpha float32, wait time.Duration, done bool) {
		reduced := a.app.ReduceMotion() || pal.Peek().Reduced
		elapsed := max(time.Duration(0), t.Sub(st.RevealAt))
		if (reduced && elapsed >= previewRevealHold) || (!reduced && elapsed >= previewRevealHold+previewRevealFade) {
			return 0, 0, true
		}
		if elapsed < previewRevealHold {
			return previewRevealMaxAlpha, previewRevealHold - elapsed, false
		}
		progress := float32(elapsed-previewRevealHold) / float32(previewRevealFade)
		return previewRevealMaxAlpha * max(float32(0), 1-progress), previewRevealStep, false
	}

	alpha, wait, done := computeAlpha(now)
	if done {
		st.RevealLine = 0
		st.RevealAt = time.Time{}
		ed.LineBackgrounds = nil
		return
	}
	ed.LineBackgrounds = []editor.LineBackground{{First: lineIdx, Last: lineIdx, Color: pal.Peek().Accent.Alpha(alpha)}}

	// 通过定时器异步推进淡出并 Refresh，同时同步所有并发副窗格克隆实例，不在渲染体内写内部信号。
	var cancel func()
	alive := true
	ui.OnCleanup(func() {
		alive = false
		if cancel != nil {
			cancel()
		}
	})
	var step func(time.Duration)
	step = func(d time.Duration) {
		cancel = cur.After(d, func() {
			if !alive || st.Ed != ed {
				return
			}
			a2, nextWait, finished := computeAlpha(cur.Now())
			if finished {
				st.RevealLine = 0
				st.RevealAt = time.Time{}
				ed.LineBackgrounds = nil
				ed.Refresh()
				kit.SyncEditorClones(ed)
				return
			}
			ed.LineBackgrounds = []editor.LineBackground{{First: lineIdx, Last: lineIdx, Color: pal.Peek().Accent.Alpha(a2)}}
			ed.Refresh()
			kit.SyncEditorClones(ed)
			step(nextWait)
		})
	}
	step(wait)
}

// refreshPreviewIfChangedAt 通过单次轻量 os.Stat 比对磁盘 mtime/size，零常驻 FD 实现外部改动热刷新。
func (a *view) refreshPreviewIfChangedAt(tabID int, st *TabState, targetLine int) {
	if st == nil || st.Path == "" || st.Loading {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	prevMode := st.Mode
	switch prevMode {
	case ModeCode, ModeMarkdown, ModeImage, ModeBinary, ModeError:
	default:
		// 加载中、音视频播放与多页 PDF WebView 不自动打断当前状态。
		return
	}
	gen := st.LoadGen
	filePath := st.Path
	prevMod := st.ModTime
	prevSize := st.SizeBytes
	go func() {
		info, err := os.Stat(filePath)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		changed := prevMode == ModeError ||
			(!prevMod.IsZero() && !info.ModTime().Equal(prevMod)) ||
			info.Size() != prevSize
		if !changed {
			return
		}
		update(func() {
			if st.LoadGen != gen || st.Path != filePath || st.Loading || st.Mode == ModeLoading {
				return
			}
			if targetLine > 0 {
				st.TargetLine = targetLine
				st.RevealLine = targetLine
				st.RevealAt = time.Time{}
				st.PendingScrollY = 0
			} else {
				capturePreviewScroll(st)
			}
			a.loadFilePreviewForTab(tabID, st, previewLoadOpts{
				keepTextSlice: true,
				keepContent:   st.Mode != ModeError,
			})
		})
	}()
}

type previewBodyKey struct {
	mode          Mode
	contentGen    int
	showSource    bool
	wrap          bool
	textTruncated bool
	textSlice     TextSlice
	hasEd         bool
	hasBitmap     bool
	revealLine    int
	pdfFailed     bool
	docFailed     bool
	pluginViewer  bool
	textLen       int
}

const (
	previewLargeWrapMinLines = 300
	previewLargeWrapMinBytes = 16 * 1024
)

func isLargeSoftWrapPreview(st *TabState) bool {
	if st == nil || !st.Wrap || st.Ed == nil || st.Ed.Buffer == nil {
		return false
	}
	return st.Ed.Buffer.LineCount() >= previewLargeWrapMinLines || len(st.Text) >= previewLargeWrapMinBytes
}

// buildPreviewPane 渲染右侧「文件预览」标签页：顶栏常驻与下拉树弹层独立挂载，正文仅在内容或视图模式变化时重建。
func (a *view) buildPreviewPane(ref statewf.PanelTabRef) {
	if !ref.Valid() {
		return
	}
	st := a.host.ensureTabState(ref)
	if st == nil {
		return
	}
	tabID := ref.ID
	c := ui.Current()
	pal := theme.Reader()
	ui.Column().Key(fmt.Sprintf("preview-pane-%d", tabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		a.buildPreviewHeader(tabID, st)
		ui.DynamicOn(func() previewBodyKey {
			_ = a.app.Signals.Watch(kit.DomainPanel)
			_ = a.app.Signals.Watch(kit.DomainPlugins)
			return previewBodyKey{
				mode: st.Mode, contentGen: st.ContentGen, showSource: st.ShowSource, wrap: st.Wrap,
				textTruncated: st.TextTruncated, textSlice: st.TextSlice, hasEd: st.Ed != nil, hasBitmap: st.Bitmap != nil,
				revealLine: st.RevealLine, pdfFailed: st.PdfWebViewFailed, docFailed: st.DocWebViewFailed,
				pluginViewer: st.Mode != ModeLoading && st.Mode != ModeError && a.hasPluginDocumentViewer(st),
				textLen:      len(st.Text),
			}
		}, func(_ previewBodyKey) {
			if st.Mode != ModeLoading && st.Mode != ModeError && a.tryBuildPluginDocumentViewer(tabID, st) {
				return
			}
			if st.PluginDocViewerMounted {
				a.cleanupPluginDocumentViewer(tabID, st)
			}
			switch st.Mode {
			case ModeLoading:
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(locales.PreviewLoading).Style(
						s.FontSize(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})
			case ModeError:
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("prev-err-%d", tabID),
					Icon:      icons.TriangleAlert,
					IconSize:  24,
					IconColor: pal.Peek().Danger,
					Title:     locales.PreviewOpenFailedTitle,
					Subtitle:  func() string { return st.ErrText },
					Actions: func() {
						kit.PanelActionButton(fmt.Sprintf("prev-err-retry-%d", tabID), locales.CommonRetry, func() {
							a.loadFilePreviewForTab(tabID, st, previewLoadOpts{})
						})
					},
				})
			case ModeCode:
				if st.TextTruncated {
					a.buildLargeTextBanner(tabID, st)
				}
				if st.Ed != nil {
					a.renderPreviewEditor(tabID, st, fmt.Sprintf("prev-ed-%d-%d", tabID, st.ContentGen))
				}
			case ModeMarkdown:
				if st.ShowSource && st.Ed != nil {
					a.renderPreviewEditor(tabID, st, fmt.Sprintf("prev-md-ed-%d-%d", tabID, st.ContentGen))
				} else {
					a.renderPreviewMarkdown(tabID, st)
				}
			case ModeImage:
				a.buildImagePreviewPane(tabID, st)
			case ModeVideo:
				a.buildVideoPreviewPane(tabID, st)
			case ModeAudio:
				a.buildAudioPreviewPane(tabID, st)
			case ModePDF:
				a.buildPDFPreviewPane(tabID, st)
			case ModeDocument:
				a.buildDocumentPreviewPane(tabID, st)
			default: // ModeBinary
				ui.DynamicOn(c.Locale, func(loc string) {
					fallbackIcon, fallbackSubtitle := previewFallbackPresentation(locales.In(loc), st)
					kit.PanelPlaceholder(kit.PlaceholderSpec{
						Key:      fmt.Sprintf("prev-bin-%d", tabID),
						Icon:     fallbackIcon,
						Title:    func() string { return filepath.Base(st.Path) },
						Subtitle: func() string { return fallbackSubtitle },
						Actions: func() {
							a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-bin-%d", tabID), st.Path, false, nil)
						},
					})
				})
			}
		})
	})
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.TreePopoverOpen && st.TreeKey != "" && a.host.BuildPreviewFileTree != nil && a.host.PreparePreviewFileTree != nil
	}, overlay.PopoverHostOptions{}, func() {
		a.buildPreviewFileTreePopover(tabID, st)
	})
}

func (a *view) renderPreviewEditor(tabID int, st *TabState, key string) {
	c, pal, srcEd := ui.Current(), theme.Reader(), st.Ed
	applyEdProps := func(cur theme.Palette) {
		if a.host.PlumeEditorTheme != nil {
			srcEd.Theme = a.host.PlumeEditorTheme(cur, cur.Shell)
		}
		srcEd.Font = editor.Font{Family: a.app.ResolvedCodeFont(), Size: a.app.Prefs.CodeFontSizeValue()}
		srcEd.LineHeight, srcEd.SoftWrap = a.app.Prefs.CodeLineHeightValue(), st.Wrap
	}
	applyEdProps(pal.Peek())
	a.applyPreviewRevealHighlight(st, pal)

	mountedEd := kit.AcquireEditorState(fmt.Sprintf("win-%p-prev-tab-%d", c, tabID), srcEd)
	if mountedEd != srcEd {
		c.Post(func() {
			if st.Ed == srcEd {
				kit.SyncEditorClones(srcEd)
			}
		})
	}
	settingsRev := a.app.Signals.Signal(kit.DomainSettings)
	type edStyleKey struct {
		pal         theme.Palette
		settingsRev uint64
	}
	firstSync := true
	ui.Watch(func() edStyleKey { return edStyleKey{pal: pal.Get(), settingsRev: settingsRev.Get()} }, func(cur, _ edStyleKey) {
		if firstSync {
			firstSync = false
			return
		}
		if st.Ed != srcEd {
			return
		}
		applyEdProps(cur.pal)
		srcEd.Refresh()
		kit.SyncEditorClones(srcEd)
	})

	if !isLargeSoftWrapPreview(st) {
		kit.EditorViewWithRef(mountedEd, &st.EditorHandle).Key(key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}
	// 大软换行代码/文本文件在分屏拖拽期间冻结排版宽度并由外层实时裁切，松手后一次性重排。
	clip := ui.Row().Key(key+"-clip").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip))
	clipSize := clip.Size()
	var lastStableW float32
	ui.Effect(func() {
		if w := clipSize.Get().Width; w > 0 && !a.isPanelResizing() && !a.app.SidebarResizer.IsDragging() {
			lastStableW = w
		}
	})
	clip.Children(func() {
		kit.EditorViewWithRef(mountedEd, &st.EditorHandle).Key(key).Style(s.Height(s.Fill), s.Dynamic(func() s.Attr {
			if a.isPanelResizing() || a.app.SidebarResizer.IsDragging() {
				w := lastStableW
				if w <= 0 && a.host.PanelBoundsWidth != nil {
					w = a.host.PanelBoundsWidth()
				}
				if w > 0 {
					return s.Of(s.Width(w), s.NoShrink(true))
				}
			}
			return s.Of(s.Grow(1), s.MinWidth(0))
		}))
	})
}

func (a *view) buildLargeTextBanner(tabID int, st *TabState) {
	pal := theme.Reader()
	totalStr, shownStr := kit.FormatByteSize(st.SizeBytes), kit.FormatByteSize(st.TextShownBytes)
	nextSlice := SliceTail
	if st.TextSlice == SliceTail {
		nextSlice = SliceHead
	}
	ui.Row().Key(fmt.Sprintf("prev-large-banner-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Text(func() string {
			if st.TextSlice == SliceTail {
				return locales.PreviewLargeTextTailNote(totalStr, shownStr)
			}
			return locales.PreviewLargeTextHeadNote(totalStr, shownStr)
		}).Style(
			s.FontSize(11.5),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.FontFeatures("tnum"), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		action.Button(action.ButtonSpec{
			Key:  fmt.Sprintf("prev-large-slice-%d", tabID),
			Tone: action.ToneCard,
			Size: action.SizeXS,
			Label: func() string {
				if st.TextSlice == SliceTail {
					return locales.PreviewLargeTextShowHead()
				}
				return locales.PreviewLargeTextShowTail()
			},
			OnClick: func() {
				st.TextSlice, st.TextForceFull = nextSlice, false
				st.RevealLine, st.RevealAt, st.PendingScrollY = 0, time.Time{}, 0
				kit.EnsureScroll(&st.ScrollState).ScrollTo(0, 0)
				a.loadFilePreviewForTab(tabID, st, previewLoadOpts{keepTextSlice: true})
			},
		})
		if st.SizeBytes <= MaxPreviewForceFullTextBytes {
			action.Button(action.ButtonSpec{
				Key:   fmt.Sprintf("prev-large-full-%d", tabID),
				Label: locales.PreviewLargeTextLoadFull,
				Tone:  action.ToneCard,
				Size:  action.SizeXS,
				OnClick: func() {
					st.TextSlice, st.TextForceFull, st.PendingScrollY = SliceFull, true, 0
					kit.EnsureScroll(&st.ScrollState).ScrollTo(0, 0)
					a.loadFilePreviewForTab(tabID, st, previewLoadOpts{keepTextSlice: true})
				},
			})
		}
	})
}

func (a *view) renderPreviewMarkdown(tabID int, st *TabState) {
	pal := theme.Reader()
	if a.host.ReplyMarkdownTheme != nil {
		st.Md.Theme = func() *markdown.Theme { return a.host.ReplyMarkdownTheme(pal.Get()) }
	}
	st.Md.WrapCode = previewMarkdownWrapCode(len(st.Text))
	st.Md.ShareSelection = true
	st.Md.Reveal = nil
	if a.host.ConfigureDocumentMarkdownOptions != nil {
		a.host.ConfigureDocumentMarkdownOptions(&st.Md, pal.Peek(), filepath.Dir(st.Path), st.Text)
	}
	scrollSt := kit.EnsureScroll(&st.ScrollState)
	prep := st.MdPrepared
	if (prep == nil || prep.Source() != st.Text) && len(st.Text) >= previewMdChunkMinBytes {
		prep = preparePreviewMarkdown(st.Text)
		st.MdPrepared = prep
	}
	if prep != nil && prep.ChunkCount() > 1 {
		indices := make([]int, prep.ChunkCount())
		for i := range indices {
			indices[i] = i
		}
		wrap := ui.Box().Key(fmt.Sprintf("prev-md-list-wrap-%d-%d", tabID, st.ContentGen)).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).
			Selectable()
		wrap.Children(func() {
			anchor := layout.NewResizeScrollAnchor()
			var listEl *ui.ListElement[int, int]
			listEl = ui.List(indices, func(i int) int { return i }, func(i int, row ui.ListRow) {
				anchor.TrackRow(row.Index, row.Element())
				topPad, botPad := float32(12), float32(0)
				if i > 0 {
					var mdTheme *markdown.Theme
					if st.Md.Theme != nil {
						mdTheme = ui.Untrack(st.Md.Theme)
					}
					topPad = prep.ChunkTopGap(i, mdTheme)
				}
				if i == prep.ChunkCount()-1 {
					botPad = 12
				}
				ui.Box().Key(fmt.Sprintf("prev-md-chunk-wrap-%d-%d", tabID, i)).Style(
					s.Width(s.Fill), s.MinWidth(0), s.Padding(topPad, 12, botPad, 12),
				).Children(func() {
					markdown.ViewChunk(prep, i, &st.Md).Key(fmt.Sprintf("prev-md-chunk-%d-%d-%d", tabID, st.ContentGen, i))
				})
			}).RowStyle(s.Of(s.Radius(0), s.Padding(0), s.Width(s.Fill))).Overscan(previewMarkdownOverscan(len(st.Text))).OnWidth(anchor.OnWidth)
			listEl.HoldRow(func() (int, float32, bool) {
				return anchor.Resolve(listEl.Bounds, listEl.Visible, func() float32 { return ui.Untrack(scrollSt.Y) }, nil)
			})
			ui.Watch(scrollSt.Scrolling, func(scrolling, _ bool) {
				if scrolling {
					anchor.ClearLock()
				}
			})
			listEl.Key(fmt.Sprintf("prev-md-list-%d-%d", tabID, st.ContentGen)).
				TrackScroll(scrollSt).Scrollbars(false).
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill))
			layout.AttachNativeListPhysics(fmt.Sprintf("prev-md-scroll-%d-%d", tabID, st.ContentGen), wrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
				TopInset: 6, BottomInset: func() float32 { return 6 },
				OnScrollEvent: func(_ ui.ScrollEvent) { anchor.ClearLock() },
			})
		})
		return
	}
	layout.NativeScroll(fmt.Sprintf("prev-md-scroll-%d", tabID), scrollSt, layout.NativeScrollOptions{
		TopInset: 6, BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Box().Key(fmt.Sprintf("prev-md-wrap-%d", tabID)).Style(
			s.Width(s.Fill), s.MinWidth(0), s.Padding(12, 12),
		).Children(func() {
			markdown.View(st.Text, &st.Md).Key(fmt.Sprintf("prev-md-view-%d-%d", tabID, st.ContentGen))
		})
	})
}

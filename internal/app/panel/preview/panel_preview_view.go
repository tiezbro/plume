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

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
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
func (a *view) applyPreviewRevealHighlight(st *state.PreviewPanelState, pal ui.Reader[theme.Palette]) {
	if st == nil || st.Ed == nil {
		return
	}
	ed := st.Ed
	if st.RevealLine <= 0 || st.TextSlice == state.PreviewSliceTail {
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
		reduced := a.ReduceMotion() || pal.Peek().Reduced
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

// refreshPreviewIfChanged 通过单次轻量 os.Stat 比对磁盘 mtime/size，零常驻 FD 实现外部改动热刷新。
func (a *view) refreshPreviewIfChanged(st *state.PreviewPanelState) {
	a.refreshPreviewIfChangedAt(a.tabIDForPreviewState(st), st, 0)
}

func (a *view) refreshPreviewIfChangedAt(tabID int, st *state.PreviewPanelState, targetLine int) {
	if st == nil || st.Path == "" || !a.RT.HasDispatch() || st.Loading {
		return
	}
	prevMode := st.Mode
	switch prevMode {
	case state.PreviewCode, state.PreviewMarkdown, state.PreviewImage, state.PreviewBinary, state.PreviewError:
	default:
		// 加载中、音视频播放与多页 PDF WebView 不自动打断当前状态。
		return
	}
	gen := st.LoadGen
	filePath := st.Path
	prevMod := st.ModTime
	prevSize := st.SizeBytes
	update := a.RT.Dispatch
	go func() {
		info, err := os.Stat(filePath)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		changed := prevMode == state.PreviewError ||
			(!prevMod.IsZero() && !info.ModTime().Equal(prevMod)) ||
			info.Size() != prevSize
		if !changed {
			return
		}
		update(func() {
			if st.LoadGen != gen || st.Path != filePath || st.Loading || st.Mode == state.PreviewLoading {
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
				keepContent:   st.Mode != state.PreviewError,
			})
		})
	}()
}

type previewBodyKey struct {
	mode          state.PreviewMode
	contentGen    int
	showSource    bool
	wrap          bool
	textTruncated bool
	textSlice     state.PreviewTextSlice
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

func isLargeSoftWrapPreview(st *state.PreviewPanelState) bool {
	if st == nil || !st.Wrap || st.Ed == nil || st.Ed.Buffer == nil {
		return false
	}
	return st.Ed.Buffer.LineCount() >= previewLargeWrapMinLines || len(st.Text) >= previewLargeWrapMinBytes
}

// buildPreviewPane 渲染右侧「文件预览」标签页：顶栏常驻与下拉树弹层独立挂载，正文仅在内容或视图模式变化时重建。
func (a *view) buildPreviewPane(tab *state.PanelTab) {
	st := tab.Preview
	if st == nil {
		return
	}
	c := ui.Current()
	pal := theme.Reader()
	ui.Column().Key(fmt.Sprintf("preview-pane-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		a.buildPreviewHeader(tab, st)
		ui.DynamicOn(func() previewBodyKey {
			_ = a.Signals.Watch(kit.DomainPanel)
			_ = a.Signals.Watch(kit.DomainPlugins)
			return previewBodyKey{
				mode: st.Mode, contentGen: st.ContentGen, showSource: st.ShowSource, wrap: st.Wrap,
				textTruncated: st.TextTruncated, textSlice: st.TextSlice, hasEd: st.Ed != nil, hasBitmap: st.Bitmap != nil,
				revealLine: st.RevealLine, pdfFailed: st.PdfWebViewFailed, docFailed: st.DocWebViewFailed,
				pluginViewer: st.Mode != state.PreviewLoading && st.Mode != state.PreviewError && a.hasPluginDocumentViewer(st),
				textLen:      len(st.Text),
			}
		}, func(_ previewBodyKey) {
			if st.Mode != state.PreviewLoading && st.Mode != state.PreviewError && a.tryBuildPluginDocumentViewer(tab, st) {
				return
			}
			if st.PluginDocViewerMounted {
				a.cleanupPluginDocumentViewer(tab, st)
			}
			switch st.Mode {
			case state.PreviewLoading:
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(locales.PreviewLoading).Style(
						s.FontSize(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})
			case state.PreviewError:
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("prev-err-%d", tab.Id),
					Icon:      icons.TriangleAlert,
					IconSize:  24,
					IconColor: pal.Peek().Danger,
					Title:     locales.PreviewOpenFailedTitle,
					Subtitle:  func() string { return st.ErrText },
					Actions: func() {
						kit.PanelActionButton(fmt.Sprintf("prev-err-retry-%d", tab.Id), locales.CommonRetry, func() {
							a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
						})
					},
				})
			case state.PreviewCode:
				if st.TextTruncated {
					a.buildLargeTextBanner(tab, st)
				}
				if st.Ed != nil {
					a.renderPreviewEditor(tab, st, fmt.Sprintf("prev-ed-%d-%d", tab.Id, st.ContentGen))
				}
			case state.PreviewMarkdown:
				if st.ShowSource && st.Ed != nil {
					a.renderPreviewEditor(tab, st, fmt.Sprintf("prev-md-ed-%d-%d", tab.Id, st.ContentGen))
				} else {
					a.renderPreviewMarkdown(tab, st)
				}
			case state.PreviewImage:
				a.buildImagePreviewPane(tab, st)
			case state.PreviewVideo:
				a.buildVideoPreviewPane(tab, st)
			case state.PreviewAudio:
				a.buildAudioPreviewPane(tab, st)
			case state.PreviewPDF:
				a.buildPDFPreviewPane(tab, st)
			case state.PreviewDocument:
				a.buildDocumentPreviewPane(tab, st)
			default: // previewBinary
				ui.DynamicOn(c.Locale, func(loc string) {
					fallbackIcon, fallbackSubtitle := previewFallbackPresentation(locales.In(loc), st)
					kit.PanelPlaceholder(kit.PlaceholderSpec{
						Key:      fmt.Sprintf("prev-bin-%d", tab.Id),
						Icon:     fallbackIcon,
						Title:    func() string { return filepath.Base(st.Path) },
						Subtitle: func() string { return fallbackSubtitle },
						Actions: func() {
							a.buildPreviewOpenRevealActions(fmt.Sprintf("prev-bin-%d", tab.Id), st.Path, false, nil)
						},
					})
				})
			}
		})
	})
	overlay.PopoverHost(func() bool {
		_ = a.Signals.Watch(kit.DomainOverlays)
		return st.TreePopoverOpen && st.TreeState != nil && a.host.BuildPreviewFileTree != nil && a.host.PreparePreviewFileTree != nil
	}, overlay.PopoverHostOptions{}, func() {
		a.buildPreviewFileTreePopover(tab, st)
	})
}

func (a *view) renderPreviewEditor(tab *state.PanelTab, st *state.PreviewPanelState, key string) {
	c, pal, srcEd := ui.Current(), theme.Reader(), st.Ed
	applyEdProps := func(cur theme.Palette) {
		if a.host.PlumeEditorTheme != nil {
			srcEd.Theme = a.host.PlumeEditorTheme(cur, cur.Shell)
		}
		srcEd.Font = editor.Font{Family: a.ResolvedCodeFont(), Size: a.Prefs.CodeFontSizeValue()}
		srcEd.LineHeight, srcEd.SoftWrap = a.Prefs.CodeLineHeightValue(), st.Wrap
	}
	applyEdProps(pal.Peek())
	a.applyPreviewRevealHighlight(st, pal)

	mountedEd := kit.AcquireEditorState(fmt.Sprintf("win-%p-prev-tab-%d", c, tab.Id), srcEd)
	if mountedEd != srcEd {
		c.Post(func() {
			if st.Ed == srcEd {
				kit.SyncEditorClones(srcEd)
			}
		})
	}
	settingsRev := a.Signals.Signal(kit.DomainSettings)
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
		kit.EditorViewWithRef(mountedEd, &tab.Handle).Key(key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		return
	}
	// 大软换行代码/文本文件在分屏拖拽期间冻结排版宽度并由外层实时裁切，松手后一次性重排。
	clip := ui.Row().Key(key+"-clip").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip))
	clipSize := clip.Size()
	var lastStableW float32
	ui.Effect(func() {
		if w := clipSize.Get().Width; w > 0 && !a.Panels.PanelResizer.IsDragging() && !a.SidebarResizer.IsDragging() {
			lastStableW = w
		}
	})
	clip.Children(func() {
		kit.EditorViewWithRef(mountedEd, &tab.Handle).Key(key).Style(s.Height(s.Fill), s.Dynamic(func() s.Attr {
			if a.Panels.PanelResizer.IsDragging() || a.SidebarResizer.IsDragging() {
				w := lastStableW
				if w <= 0 {
					w = a.Panels.PanelLastBodyW
				}
				if w > 0 {
					return s.Of(s.Width(w), s.NoShrink(true))
				}
			}
			return s.Of(s.Grow(1), s.MinWidth(0))
		}))
	})
}

func (a *view) buildLargeTextBanner(tab *state.PanelTab, st *state.PreviewPanelState) {
	pal := theme.Reader()
	totalStr, shownStr := kit.FormatByteSize(st.SizeBytes), kit.FormatByteSize(st.TextShownBytes)
	nextSlice := state.PreviewSliceTail
	if st.TextSlice == state.PreviewSliceTail {
		nextSlice = state.PreviewSliceHead
	}
	ui.Row().Key(fmt.Sprintf("prev-large-banner-%d", tab.Id)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Text(func() string {
			if st.TextSlice == state.PreviewSliceTail {
				return locales.PreviewLargeTextTailNote(totalStr, shownStr)
			}
			return locales.PreviewLargeTextHeadNote(totalStr, shownStr)
		}).Style(
			s.FontSize(11.5),
			s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.FontFeatures("tnum"), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		action.Button(action.ButtonSpec{
			Key:  fmt.Sprintf("prev-large-slice-%d", tab.Id),
			Tone: action.ToneCard,
			Size: action.SizeXS,
			Label: func() string {
				if st.TextSlice == state.PreviewSliceTail {
					return locales.PreviewLargeTextShowHead()
				}
				return locales.PreviewLargeTextShowTail()
			},
			OnClick: func() {
				st.TextSlice, st.TextForceFull = nextSlice, false
				st.RevealLine, st.RevealAt, st.PendingScrollY = 0, time.Time{}, 0
				kit.EnsureScroll(&st.ScrollState).ScrollTo(0, 0)
				a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{keepTextSlice: true})
			},
		})
		if st.SizeBytes <= state.MaxPreviewForceFullTextBytes {
			action.Button(action.ButtonSpec{
				Key:   fmt.Sprintf("prev-large-full-%d", tab.Id),
				Label: locales.PreviewLargeTextLoadFull,
				Tone:  action.ToneCard,
				Size:  action.SizeXS,
				OnClick: func() {
					st.TextSlice, st.TextForceFull, st.PendingScrollY = state.PreviewSliceFull, true, 0
					kit.EnsureScroll(&st.ScrollState).ScrollTo(0, 0)
					a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{keepTextSlice: true})
				},
			})
		}
	})
}

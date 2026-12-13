// panel_preview.go 负责打开文件预览、定位代码行号、异步内容加载与 PDF 首页光栅化。
package preview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

const maxPreviewPDFBytes = 32 * 1024 * 1024 // PDF 首屏光栅化上限 32 MiB

// openFilePreview 打开或复用指定路径的「文件预览」标签页。
func tryPreviewUI() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func (a *view) openFilePreview(filePath string) {
	a.openFilePreviewAtLine(filePath, 0)
}

// openFilePreviewAtLine 打开或复用文件预览标签页，并在 line > 0 时选中并滚动到目标行。
func (a *view) openFilePreviewAtLine(filePath string, line int) {
	if strings.TrimSpace(filePath) == "" {
		return
	}
	clean := filepath.Clean(filePath)
	a.ClosePanelAddMenu()
	wasOpen := a.Panels.PanelOpen
	prevActiveID := a.Panels.ActivePanelTabID
	prevTabCount := len(a.Panels.PanelTabs)
	a.Panels.PanelOpen = true
	for _, tab := range a.Panels.PanelTabs {
		if tab.Kind == state.PanelPreview && tab.Preview != nil && filepath.Clean(tab.Preview.Path) == clean {
			st := tab.Preview
			prevShowSource := st.ShowSource
			a.DropActiveStartTab()
			a.Panels.ActivePanelTabID = tab.Id
			a.Panels.PanelHeader.RevealActiveTab = true
			if line > 0 {
				st.TargetLine = line
				st.RevealLine = line
				st.RevealAt = time.Time{}
				if st.Mode == state.PreviewMarkdown || st.Mode == state.PreviewLoading {
					st.ShowSource = true
				}
			} else {
				st.TargetLine = 0
				st.RevealLine = 0
				st.RevealAt = time.Time{}
			}
			switch st.Mode {
			case state.PreviewError:
				a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
			case state.PreviewLoading:
				if !st.Loading || (line > 0 && st.TextSlice == state.PreviewSliceTail) {
					a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
				}
			default:
				if line > 0 && st.Ed != nil && st.TextSlice != state.PreviewSliceTail {
					jumpEditorToLine(st.Ed, st.Text, line)
					st.Ed.Refresh()
					kit.SyncEditorClones(st.Ed)
					st.TargetLine = 0
					if cur := tryPreviewUI(); cur != nil {
						st.RevealAt = cur.Now()
					}
					a.refreshPreviewIfChangedAt(tab.Id, st, line)
				} else if line > 0 && st.TextSlice == state.PreviewSliceTail {
					a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
				} else {
					st.TargetLine = 0
					a.refreshPreviewIfChangedAt(tab.Id, st, 0)
				}
			}
			if (!wasOpen || prevActiveID != tab.Id || len(a.Panels.PanelTabs) != prevTabCount || st.ShowSource != prevShowSource) &&
				a.host.WindowSyncer != nil {
				a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
			}
			a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
			return
		}
	}
	rel := a.previewRelPath(clean)
	a.Panels.NextPanelTabID++
	st := &state.PreviewPanelState{
		Path: clean, RelPath: rel, Mode: state.PreviewLoading, Wrap: true,
		TargetLine: line, RevealLine: line, ShowSource: line > 0,
	}
	tab := &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelPreview, Preview: st}
	a.InsertPanelTab(tab)
	a.loadFilePreviewForTab(tab.Id, st, previewLoadOpts{})
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

// focusPreviewPanel 聚焦最近打开的文件预览标签（⌥⌘P）。
func (a *view) focusPreviewPanel() {
	a.ClosePanelAddMenu()
	for i := len(a.Panels.PanelTabs) - 1; i >= 0; i-- {
		if a.Panels.PanelTabs[i].Kind == state.PanelPreview {
			target := a.Panels.PanelTabs[i]
			a.DropActiveStartTab()
			a.Panels.PanelOpen = true
			a.Panels.ActivePanelTabID = target.Id
			a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
			return
		}
	}
	if a.host.OpenFilesPanel != nil {
		a.host.OpenFilesPanel()
	}
}

type previewLoadOpts struct {
	keepTextSlice bool
	keepContent   bool // 刷新期间保留旧内容显示，待后台读完后再原子切换，消除「正在读取文件...」闪烁
}

func capturePreviewScroll(st *state.PreviewPanelState) {
	if st == nil || st.TargetLine > 0 {
		return
	}
	if st.Ed != nil && (st.Mode == state.PreviewCode || (st.Mode == state.PreviewMarkdown && st.ShowSource)) {
		st.PendingScrollY = float32(st.Ed.ScrollY())
	} else if st.Mode == state.PreviewMarkdown {
		st.PendingScrollY = kit.ScrollY(st.ScrollState)
	}
}

func (a *view) clearPreviewPayload(tabID int, st *state.PreviewPanelState) {
	if st == nil {
		return
	}
	st.ClearMediaResources()
	DisposeTabDocState(a.host, tabID)
	st.ErrText, st.PdfWebViewFailed, st.PdfFallbackTried = "", false, false
	st.SizeBytes, st.ModTime, st.Text = 0, time.Time{}, ""
	st.Ed = nil
	st.ImgW, st.ImgH, st.ImgScaled = 0, 0, false
	st.FallbackReason = state.PreviewFallbackBinary
	st.TextTruncated, st.TextShownBytes = false, 0
	st.MdPrepared = nil
	st.Md.ClearImages()
}

func (a *view) loadFilePreview(st *state.PreviewPanelState) {
	a.loadFilePreviewForTab(a.tabIDForPreviewState(st), st, previewLoadOpts{})
}

func (a *view) loadFilePreviewForTab(tabID int, st *state.PreviewPanelState, opts previewLoadOpts) {
	if st == nil {
		return
	}
	if tabID <= 0 {
		tabID = a.tabIDForPreviewState(st)
	}
	if st.Path == "" {
		if st.DocMemoryID != "" {
			a.loadMemoryDocumentPreview(tabID, st, "")
		}
		return
	}
	st.StopLoad()
	ctx, cancel := context.WithCancel(context.Background())
	st.LoadCtx, st.LoadCancel = ctx, cancel
	st.LoadGen++
	gen, reqSlice, reqForceFull := st.LoadGen, st.TextSlice, st.TextForceFull
	st.Loading = true
	if !opts.keepTextSlice {
		st.TextSlice, st.TextForceFull = state.PreviewSliceFull, false
		reqSlice, reqForceFull = state.PreviewSliceFull, false
	}
	if !opts.keepContent {
		st.CleanupMedia()
		a.clearPreviewPayload(tabID, st)
		st.Mode = state.PreviewLoading
		st.ContentGen++
	}
	filePath, ownerSID := st.Path, a.ownerSessionForPreviewState(st)
	wsRoots := a.currentWorkspaceRoots()
	if err := workspace.IsSafeLocalPreviewPath(filePath, wsRoots); err != nil {
		st.Loading = false
		a.clearPreviewPayload(tabID, st)
		st.Mode = state.PreviewError
		st.ErrText = err.Error()
		st.ContentGen++
		a.Signals.Notify(kit.DomainPanel)
		return
	}
	a.Signals.Notify(kit.DomainPanel)
	update := func(fn func()) {
		if !a.RT.HasDispatch() {
			return
		}
		a.RT.Dispatch(func() {
			fn()
			a.Signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
	}
	commit := func(onStale func(), apply func(resolvedTabID int)) {
		update(func() {
			if st.LoadGen != gen {
				if onStale != nil {
					onStale()
				}
				return
			}
			resolvedTabID := tabID
			if resolvedTabID <= 0 {
				resolvedTabID = a.tabIDForPreviewState(st)
			}
			st.Loading = false
			if opts.keepContent && st.TargetLine == 0 && st.PendingScrollY == 0 {
				capturePreviewScroll(st)
			}
			a.clearPreviewPayload(resolvedTabID, st)
			apply(resolvedTabID)
			st.ContentGen++
		})
	}
	commitError := func(errText string, size int64, modTime time.Time) {
		commit(nil, func(_ int) {
			st.SizeBytes = size
			st.ModTime = modTime
			st.Mode = state.PreviewError
			st.ErrText = errText
		})
	}

	go func() {
		info, err := os.Stat(filePath)
		if err != nil {
			commitError(err.Error(), 0, time.Time{})
			return
		}
		if info.IsDir() {
			commitError(locales.FilesIsDirectoryError(), 0, time.Time{})
			return
		}
		if !info.Mode().IsRegular() {
			commitError(locales.PreviewUnsafePathError(), 0, time.Time{})
			return
		}
		size := info.Size()
		modTime := info.ModTime()
		ext := strings.ToLower(filepath.Ext(filePath))

		// 视频预览（mygo/ui/video 硬件解码；失败则回落系统打开提示卡）
		if kit.IsPreviewVideoExt(ext) {
			vp, vpErr := openVideoPreview(filePath)
			closeVP := func() {
				if vp != nil {
					vp.Close()
				}
			}
			if ctx.Err() != nil {
				closeVP()
				return
			}
			commit(closeVP, func(_ int) {
				st.SizeBytes = size
				st.ModTime = modTime
				if vpErr == nil && vp != nil {
					st.VideoPlayer = vp
				}
				st.Mode = state.PreviewVideo
			})
			return
		}

		// 纯音频预览（mygo/audio 流式解码 + 原生播控条，避免 ui/video 纯音永不 Ready）
		if kit.IsPreviewAudioExt(ext) {
			ap, af, apErr := openAudioPreview(filePath)
			closeAudio := func() {
				if ap != nil {
					ap.Close()
				}
				if af != nil {
					_ = af.Close() // 已取消或过期加载结果丢弃前释放文件句柄
				}
			}
			if ctx.Err() != nil {
				closeAudio()
				return
			}
			commit(closeAudio, func(_ int) {
				st.SizeBytes = size
				st.ModTime = modTime
				if apErr == nil && ap != nil {
					st.AudioPlayer = ap
					st.AudioFile = af
				}
				st.Mode = state.PreviewAudio
			})
			return
		}

		// 图片预览：统一降采样控制驻留内存，SVG 优先原生矢量，macOS 超大图与 AVIF/ICO 走 sips 通道。
		if kit.IsPreviewImageExt(ext) {
			res := loadImagePreview(ctx, filePath, size)
			if res.Canceled || ctx.Err() != nil {
				return
			}
			commit(nil, func(_ int) {
				st.SizeBytes = size
				st.ModTime = modTime
				st.ImgW, st.ImgH = res.ImgW, res.ImgH
				st.ImgScaled = res.ImgScaled
				if res.Bitmap == nil && res.SVG == nil {
					st.FallbackReason = res.FallbackReason
					st.Mode = state.PreviewBinary
					return
				}
				st.Bitmap = res.Bitmap
				st.ImgView.SVG = res.SVG
				st.FallbackReason = state.PreviewFallbackBinary
				st.Mode = state.PreviewImage
			})
			return
		}

		// PDF 预览：优先走原生 WebView 多页展示，仅在 WebView 不可用时再按需懒降级为 macOS sips 首页位图。
		if ext == ".pdf" {
			commit(nil, func(_ int) {
				st.SizeBytes = size
				st.ModTime = modTime
				st.Mode = state.PreviewPDF
			})
			return
		}
		// 办公文档与 SQLite 只读预览（XLSX/XLSB/XLS/ODS/SQLite 走 docgrid，DOCX/PPTX 走受限只读 WebView）。
		if isPreviewDocumentExt(ext) {
			a.loadDiskDocumentPreview(ctx, tabID, st, ownerSID, filePath, size, modTime, commit, commitError)
			return
		}

		// 文本/代码/Markdown：≤ 4 MiB 全量加载；大文件走 512 KiB 流式首尾窗口（≤ 16 MiB 允许显式全量加载）。
		res, readErr := readTextPreview(filePath, reqSlice, reqForceFull)
		if ctx.Err() != nil {
			return
		}
		if readErr != nil {
			commitError(readErr.Error(), size, modTime)
			return
		}
		if res.Binary {
			commit(nil, func(_ int) {
				st.SizeBytes = res.ActualSize
				st.ModTime = modTime
				st.FallbackReason = state.PreviewFallbackBinary
				st.Mode = state.PreviewBinary
			})
			return
		}

		buf := buildPreviewEditorBuffer(filePath, res.Text)
		isMD := !res.Truncated && res.ActualSize <= state.MaxPreviewFileBytes && (ext == ".md" || ext == ".markdown" || ext == ".mdx")
		var preparedMD *markdown.PreparedDocument
		if isMD {
			preparedMD = preparePreviewMarkdown(res.Text)
		}

		commit(nil, func(_ int) {
			st.SizeBytes, st.ModTime, st.Text = res.ActualSize, modTime, res.Text
			st.TextTruncated, st.TextSlice, st.TextShownBytes = res.Truncated, res.Slice, res.ShownBytes
			if res.Truncated {
				st.TextForceFull = false
			}
			st.MdPrepared = preparedMD
			st.Ed = &editor.State{
				Buffer:          buf,
				ReadOnly:        true,
				SoftWrap:        st.Wrap,
				NoScrollPastEnd: true,
			}
			if st.TargetLine > 0 {
				jumpEditorToLine(st.Ed, res.Text, st.TargetLine)
				st.TargetLine = 0
				st.PendingScrollY = 0
			} else if st.PendingScrollY > 0 {
				st.Ed.SetScrollY(float64(st.PendingScrollY))
				kit.EnsureScroll(&st.ScrollState).ScrollTo(0, st.PendingScrollY)
				st.PendingScrollY = 0
			}
			if isMD {
				st.Mode = state.PreviewMarkdown
			} else {
				st.Mode = state.PreviewCode
			}
		})
	}()
}

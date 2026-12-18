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
	statewf "plume/internal/app/state/workflow"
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
	a.closePanelAddMenu()

	var ref statewf.PanelTabRef
	if a.host.EnsurePreviewTab != nil {
		var ok bool
		ref, ok = a.host.EnsurePreviewTab(clean)
		if !ok || ref.ID <= 0 {
			return
		}
	} else {
		for _, id := range a.host.sortedTabIDs() {
			st := a.host.tabs[id]
			if st != nil && st.Path != "" && filepath.Clean(st.Path) == clean {
				ref = statewf.PanelTabRef{ID: id, Kind: string(state.PanelPreview), Owner: st.Owner}
				break
			}
		}
		if ref.ID <= 0 {
			ref = statewf.PanelTabRef{
				ID:    a.host.allocLocalTabID(),
				Kind:  string(state.PanelPreview),
				Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: a.app.CurrentID},
			}
		}
	}

	if st := a.host.tabState(ref.ID); st != nil {
		if norm := ref.Owner.Normalized(); norm != (statewf.PanelOwnerKey{}) {
			st.Owner = norm
		}
		st.Visible = true
		if st.TreeKey == "" {
			st.TreeKey = previewTreeKey(ref.ID)
		}
		if line > 0 {
			st.TargetLine = line
			st.RevealLine = line
			st.RevealAt = time.Time{}
			if st.Mode == ModeMarkdown || st.Mode == ModeLoading {
				st.ShowSource = true
			}
		} else {
			st.TargetLine = 0
			st.RevealLine = 0
			st.RevealAt = time.Time{}
		}
		switch st.Mode {
		case ModeError:
			a.loadFilePreviewForTab(ref.ID, st, previewLoadOpts{})
		case ModeLoading:
			if !st.Loading || (line > 0 && st.TextSlice == SliceTail) {
				a.loadFilePreviewForTab(ref.ID, st, previewLoadOpts{})
			}
		default:
			if line > 0 && st.Ed != nil && st.TextSlice != SliceTail {
				jumpEditorToLine(st.Ed, st.Text, line)
				st.Ed.Refresh()
				kit.SyncEditorClones(st.Ed)
				st.TargetLine = 0
				if cur := tryPreviewUI(); cur != nil {
					st.RevealAt = cur.Now()
				}
				a.refreshPreviewIfChangedAt(ref.ID, st, line)
			} else if line > 0 && st.TextSlice == SliceTail {
				a.loadFilePreviewForTab(ref.ID, st, previewLoadOpts{})
			} else {
				st.TargetLine = 0
				a.refreshPreviewIfChangedAt(ref.ID, st, 0)
			}
		}
		a.notifyPersistNeeded(ref.ID)
		a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
		return
	}

	owner := ref.Owner.Normalized()
	rel := a.previewRelPathForOwner(clean, owner)
	st := &TabState{
		Owner: owner, Visible: true, TreeKey: previewTreeKey(ref.ID),
		Path: clean, RelPath: rel, Mode: ModeLoading, Wrap: true,
		TargetLine: line, RevealLine: line, ShowSource: line > 0,
	}
	a.host.setTabState(ref.ID, st)
	a.loadFilePreviewForTab(ref.ID, st, previewLoadOpts{})
	a.notifyPersistNeeded(ref.ID)
	a.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

// focusPreviewPanel 聚焦最近打开的文件预览标签（⌥⌘P）。
func (a *view) focusPreviewPanel() {
	a.closePanelAddMenu()
	if a.host.FocusLatestPreviewTab != nil && a.host.FocusLatestPreviewTab() {
		return
	}
	if a.host.OpenFilesPanel != nil {
		a.host.OpenFilesPanel()
	}
}

type previewLoadOpts struct {
	keepTextSlice bool
	keepContent   bool // 刷新期间保留旧内容显示，待后台读完后再原子切换，消除「正在读取文件...」闪烁
}

func capturePreviewScroll(st *TabState) {
	if st == nil || st.TargetLine > 0 {
		return
	}
	if st.Ed != nil && (st.Mode == ModeCode || (st.Mode == ModeMarkdown && st.ShowSource)) {
		st.PendingScrollY = float32(st.Ed.ScrollY())
	} else if st.Mode == ModeMarkdown {
		st.PendingScrollY = kit.ScrollY(st.ScrollState)
	}
}

func (a *view) clearPreviewPayload(st *TabState) {
	if st == nil {
		return
	}
	st.ClearMediaResources()
	st.Doc = nil
	st.ErrText, st.PdfWebViewFailed, st.PdfFallbackTried = "", false, false
	st.SizeBytes, st.ModTime, st.Text = 0, time.Time{}, ""
	st.Ed = nil
	st.ImgW, st.ImgH, st.ImgScaled = 0, 0, false
	st.FallbackReason = FallbackBinary
	st.TextTruncated, st.TextShownBytes = false, 0
	st.MdPrepared = nil
	st.Md.ClearImages()
}

func (a *view) loadFilePreview(st *TabState) {
	a.loadFilePreviewForTab(a.host.tabIDForState(st), st, previewLoadOpts{})
}

func (a *view) loadFilePreviewForTab(tabID int, st *TabState, opts previewLoadOpts) {
	if st == nil {
		return
	}
	if tabID <= 0 {
		tabID = a.host.tabIDForState(st)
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
		st.TextSlice, st.TextForceFull = SliceFull, false
		reqSlice, reqForceFull = SliceFull, false
	}
	if !opts.keepContent {
		st.CleanupMedia()
		a.clearPreviewPayload(st)
		st.Mode = ModeLoading
		st.ContentGen++
	}
	filePath, ownerSID := st.Path, a.ownerSessionForPreviewState(st)
	_, _, wsRoots := a.workspaceForState(st)
	if err := workspace.IsSafeLocalPreviewPath(filePath, wsRoots); err != nil {
		st.Loading = false
		a.clearPreviewPayload(st)
		st.Mode = ModeError
		st.ErrText = err.Error()
		st.ContentGen++
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	a.app.Signals.Notify(kit.DomainPanel)
	dispatch := a.app.RT.DispatchFn()
	if dispatch == nil {
		st.Loading = false
		return
	}
	update := func(fn func()) {
		dispatch(func() {
			fn()
			a.app.Signals.Notify(kit.DomainPanel)
			a.notifyPopoutWindows()
		})
	}
	commit := func(onStale func(), apply func()) {
		update(func() {
			if st.LoadGen != gen {
				if onStale != nil {
					onStale()
				}
				return
			}
			st.Loading = false
			if opts.keepContent && st.TargetLine == 0 && st.PendingScrollY == 0 {
				capturePreviewScroll(st)
			}
			a.clearPreviewPayload(st)
			apply()
			st.ContentGen++
		})
	}
	commitError := func(errText string, size int64, modTime time.Time) {
		commit(nil, func() {
			st.SizeBytes = size
			st.ModTime = modTime
			st.Mode = ModeError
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

		// 视频预览：video.Open 自身异步加载且 Windows 依赖主线程 COM STA，因此后台仅完成 os.Stat，
		// 实际打开在 commit（UI 主线程）中执行，既避免跨线程初始化，也防止过期加载泄漏播放器句柄。
		if kit.IsPreviewVideoExt(ext) {
			if ctx.Err() != nil {
				return
			}
			commit(nil, func() {
				st.SizeBytes = size
				st.ModTime = modTime
				vp, vpErr := openVideoPreview(filePath)
				if vpErr != nil {
					st.MediaErr = vpErr.Error()
				} else if vp != nil {
					vp.SetVolume(defaultVideoVolume)
					st.VideoPlayer = vp
				}
				st.Mode = ModeVideo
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
			commit(closeAudio, func() {
				st.SizeBytes = size
				st.ModTime = modTime
				if apErr == nil && ap != nil {
					st.AudioPlayer = ap
					st.AudioFile = af
				}
				st.Mode = ModeAudio
			})
			return
		}

		// 图片预览：统一降采样控制驻留内存，SVG 优先原生矢量，macOS 超大图与 AVIF/ICO 走 sips 通道。
		if kit.IsPreviewImageExt(ext) {
			res := loadImagePreview(ctx, filePath, size)
			if res.Canceled || ctx.Err() != nil {
				return
			}
			commit(nil, func() {
				st.SizeBytes = size
				st.ModTime = modTime
				st.ImgW, st.ImgH = res.ImgW, res.ImgH
				st.ImgScaled = res.ImgScaled
				if res.Bitmap == nil && res.SVG == nil {
					st.FallbackReason = res.FallbackReason
					st.Mode = ModeBinary
					return
				}
				st.Bitmap = res.Bitmap
				st.ImgView.SVG = res.SVG
				st.FallbackReason = FallbackBinary
				st.Mode = ModeImage
			})
			return
		}

		// PDF 预览：优先走原生 WebView 多页展示，仅在 WebView 不可用时再按需懒降级为 macOS sips 首页位图。
		if ext == ".pdf" {
			commit(nil, func() {
				st.SizeBytes = size
				st.ModTime = modTime
				st.Mode = ModePDF
			})
			return
		}
		// 办公文档与 SQLite 只读预览（XLSX/XLSB/XLS/ODS/SQLite 走 docgrid，DOCX/PPTX 走受限只读 WebView）。
		if isPreviewDocumentExt(ext) {
			a.loadDiskDocumentPreview(ctx, st, ownerSID, filePath, size, modTime, commit, commitError)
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
			commit(nil, func() {
				st.SizeBytes = res.ActualSize
				st.ModTime = modTime
				st.FallbackReason = FallbackBinary
				st.Mode = ModeBinary
			})
			return
		}

		buf := buildPreviewEditorBuffer(filePath, res.Text)
		isMD := !res.Truncated && res.ActualSize <= MaxPreviewFileBytes && (ext == ".md" || ext == ".markdown" || ext == ".mdx")
		var preparedMD *markdown.PreparedDocument
		if isMD {
			preparedMD = preparePreviewMarkdown(res.Text)
		}

		commit(nil, func() {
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
				st.Mode = ModeMarkdown
			} else {
				st.Mode = ModeCode
			}
		})
	}()
}

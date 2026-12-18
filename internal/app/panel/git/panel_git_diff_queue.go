// panel_git_diff_queue.go 维护 Git 面板标签级取消上下文、仓库代际校验与无锁信号量限流 Diff 队列。
package git

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
)

const maxConcurrentGitDiffs = 6

// gitDiffSem 以无锁 buffered channel 限制全仓 Git 面板同时在途的 Diff 加载协程与子进程峰值。
var gitDiffSem = make(chan struct{}, maxConcurrentGitDiffs)

func (a *view) appLifeCtx() context.Context {
	if a != nil && a.app != nil && a.app.RT != nil && a.app.RT.LifeCtx != nil {
		return a.app.RT.LifeCtx
	}
	return context.Background()
}

func (a *view) tabLifeCtx(st *TabState) context.Context {
	if st == nil {
		return a.appLifeCtx()
	}
	if st.disposed {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	if st.lifeCtx == nil {
		st.lifeCtx, st.lifeCancel = context.WithCancel(a.appLifeCtx())
	}
	return st.lifeCtx
}

func (st *TabState) cancelLife(bumpRepoGen bool) {
	if st == nil {
		return
	}
	if st.lifeCancel != nil {
		st.lifeCancel()
		st.lifeCancel = nil
	}
	st.lifeCtx = nil
	if bumpRepoGen {
		st.repoGen++
	}
}

func (a *view) loadGitDiffCacheEntry(
	st *TabState,
	key, displayPath string,
	loader func(ctx context.Context, root string) (gitutil.FileDiffDetail, error),
) {
	if st == nil || st.disposed {
		return
	}
	st.EnsureMaps()
	root := st.Status.Root
	entry := st.DiffCache[key]
	if entry != nil && entry.Loading && entry.LoadingRoot == root {
		return
	}
	if entry == nil {
		entry = &DiffEntry{}
		st.DiffCache[key] = entry
	}
	entry.ErrText = ""
	entry.Gen++
	gen := entry.Gen
	update := a.app.RT.DispatchFn()
	if update == nil {
		entry.Loading = false
		entry.LoadingRoot = ""
		return
	}
	tabCtx := a.tabLifeCtx(st)
	entry.Loading = true
	entry.LoadingRoot = root
	clearLoading := func() {
		update(func() {
			if st.disposed || entry.Gen != gen {
				return
			}
			entry.Loading = false
			entry.LoadingRoot = ""
		})
	}
	go func() {
		// 先等信号量或取消；拿到令牌后二次检查 ctx，防止 select 随机命中令牌导致已取消任务仍拉起 git 进程。
		select {
		case gitDiffSem <- struct{}{}:
			defer func() { <-gitDiffSem }()
		case <-tabCtx.Done():
			clearLoading()
			return
		}
		if tabCtx.Err() != nil {
			clearLoading()
			return
		}
		detail, err := loader(tabCtx, root)
		if tabCtx.Err() != nil {
			clearLoading()
			return
		}
		var oldBmp, newBmp *ui.Bitmap
		var oldW, oldH, newW, newH int
		var oldSz, newSz int64
		var imgTooLarge bool
		if err == nil && detail.IsImage && detail.ImageData != nil {
			img := detail.ImageData
			oldSz, newSz = img.OldSize, img.NewSize
			imgTooLarge = img.OldTooLarge || img.NewTooLarge
			oldBmp, oldW, oldH = decodeGitDiffBitmap(img.OldBytes)
			newBmp, newW, newH = decodeGitDiffBitmap(img.NewBytes)
		}
		update(func() {
			if st.disposed || entry.Gen != gen {
				return
			}
			entry.Loading = false
			entry.LoadingRoot = ""
			if err != nil {
				entry.ErrText = err.Error()
				entry.DiffState = nil
				a.app.Signals.Notify(kit.DomainPanel)
				return
			}
			var ds *editor.DiffState
			fit := true
			if !detail.IsImage {
				ds, fit = buildGitEditorDiff(displayPath, detail)
			}
			entry.Binary, entry.SizeBytes, entry.IsDir = detail.Binary, detail.SizeBytes, detail.IsDir
			entry.IsImage, entry.ImageTooLarge = detail.IsImage, imgTooLarge
			entry.OldImage = oldBmp
			entry.OldImgW = oldW
			entry.OldImgH = oldH
			entry.OldSizeBytes = oldSz
			entry.NewImage = newBmp
			entry.NewImgW = newW
			entry.NewImgH = newH
			entry.NewSizeBytes = newSz
			entry.OldText, entry.NewText = detail.OldText, detail.NewText
			entry.OldEmpty, entry.NewEmpty = detail.OldText == "", detail.NewText == ""
			entry.DiffState, entry.Fit = ds, fit
			if !detail.IsImage && !detail.Binary && (strings.HasPrefix(key, "s:") || strings.HasPrefix(key, "u:")) {
				oldLines, newLines := splitDiffTextLines(detail.OldText), splitDiffTextLines(detail.NewText)
				scopedPath := scopedDiffCommentPath(key, displayPath)
				gitDiffComments.ReconcileFile(root, scopedPath, oldLines, newLines)
				if strings.HasPrefix(key, "u:") {
					gitDiffComments.ReconcileFile(root, displayPath, oldLines, newLines)
				}
			}
			a.app.Signals.Notify(kit.DomainPanel)
			a.notifyPopoutWindows()
		})
	}()
}

func (a *view) finishCommitGenIntoDialog(st *TabState, startRepoGen uint64, msg string, err error) {
	if st == nil || st.disposed || st.repoGen != startRepoGen {
		return
	}
	st.Busy, st.CommitAction = false, ""
	if errors.Is(err, context.Canceled) {
		a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
		return
	}
	if err != nil || strings.TrimSpace(msg) == "" {
		desc := ""
		if err != nil {
			desc = err.Error()
		}
		a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: desc, Type: "error"})
	} else {
		st.CommitMsg = strings.TrimSpace(msg)
	}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
}

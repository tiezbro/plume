// panel_git_actions.go 实现 Git 手风琴 Diff 异步加载与缓存、仓库变更操作、远端拉推与初始化动作。
package git

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	_ "golang.org/x/image/webp"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
)

func (a *view) toggleGitChangeFile(st *TabState, ch gitutil.FileChange, staged bool) {
	st.EnsureMaps()
	target := st.OpenUnstaged
	if staged {
		target = st.OpenStaged
	}
	if target[ch.Path] {
		delete(target, ch.Path)
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	target[ch.Path] = true
	a.loadGitChangeDiff(st, ch, staged)
	a.app.Signals.Notify(kit.DomainPanel)
}

func (a *view) toggleAllGitChanges(st *TabState, staged, unstaged []gitutil.FileChange) {
	st.EnsureMaps()
	anyOpen := false
	for _, ch := range staged {
		if st.OpenStaged[ch.Path] {
			anyOpen = true
			break
		}
	}
	if !anyOpen {
		for _, ch := range unstaged {
			if st.OpenUnstaged[ch.Path] {
				anyOpen = true
				break
			}
		}
	}
	if anyOpen {
		st.OpenStaged = map[string]bool{}
		st.OpenUnstaged = map[string]bool{}
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	for _, ch := range staged {
		st.OpenStaged[ch.Path] = true
		a.loadGitChangeDiff(st, ch, true)
	}
	for _, ch := range unstaged {
		st.OpenUnstaged[ch.Path] = true
		a.loadGitChangeDiff(st, ch, false)
	}
	a.app.Signals.Notify(kit.DomainPanel)
}

const gitDiffImageMaxSide = 1024

// gitDiffImageMaxPixels 限制标准图片解码像素总数上限（64M，防高压缩比解压炸弹 OOM）。
const gitDiffImageMaxPixels = 64 * 1000 * 1000

// isGitDiffImageDimensionsSafe 检查标准格式图片头部的像素尺寸是否处于安全阈值内。
func isGitDiffImageDimensionsSafe(raw []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		// 仅拦截标准解码器可识别但尺寸超限的解压炸弹；WebP/BMP 等交由下游安全解码。
		return true
	}
	return cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= gitDiffImageMaxPixels
}

func decodeGitDiffBitmap(raw []byte) (bmp *ui.Bitmap, w, h int) {
	if len(raw) == 0 || !isGitDiffImageDimensionsSafe(raw) {
		return nil, 0, 0
	}
	b, err := ui.DecodeBitmapScaled(raw, gitDiffImageMaxSide)
	if err != nil || b == nil {
		return nil, 0, 0
	}
	iw, ih := b.Size()
	return b, iw, ih
}

func buildGitEditorDiff(path string, detail gitutil.FileDiffDetail) (*editor.DiffState, bool) {
	if detail.Binary || detail.IsDir || (detail.OldText == "" && detail.NewText == "") {
		return nil, true
	}
	oldBuf := editor.NewBuffer(detail.OldText)
	newBuf := editor.NewBuffer(detail.NewText)
	if lang := editor.LanguageFor(filepath.Base(path)); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	ds := &editor.DiffState{
		Old:          oldBuf,
		New:          newBuf,
		Inline:       editor.DiffInlineWordAlt,
		Indicators:   editor.DiffBars,
		ContextLines: 3,
	}
	added, deleted := ds.Stats()
	fit := added+deleted <= 1200
	ds.FitContent = fit
	return ds, fit
}

func (a *view) loadGitChangeDiff(st *TabState, change gitutil.FileChange, staged bool) {
	if st == nil || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	key := GitChangeDiffKey(change.Path, staged)
	a.loadGitDiffCacheEntry(st, key, change.Path, func(ctx context.Context, root string) (gitutil.FileDiffDetail, error) {
		return gitutil.LoadFileDiffDetail(ctx, root, change, staged)
	})
}

func (a *view) runGitMutation(st *TabState, opName string, fn func(ctx context.Context, root string) error, afterOK func()) {
	if st == nil || st.disposed || st.Busy || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	st.Busy = true
	a.app.Signals.Notify(kit.DomainPanel)
	root := st.Status.Root
	mutCWD := st.Cwd
	startRepoGen := st.repoGen
	lifeCtx := a.appLifeCtx()
	go func() {
		err := fn(lifeCtx, root)
		update(func() {
			if st.disposed {
				return
			}
			if st.repoGen != startRepoGen {
				if err != nil && !errors.Is(err, context.Canceled) {
					a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opName, err.Error()), Type: "error"})
				}
				a.syncAfterEnvOrPanelGitMutation(mutCWD)
				return
			}
			st.Busy = false
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opName, err.Error()), Type: "error"})
				a.app.Signals.Notify(kit.DomainPanel)
				return
			}
			if afterOK != nil {
				afterOK()
			}
			a.syncGitPanelAndWorkspace(st)
		})
	}()
}

func (a *view) runGitRemoteSync(st *TabState, kind, opName string, fn func(ctx context.Context, root string) error) {
	a.runGitRemoteSyncForRoot(st, "", kind, opName, fn)
}

func (a *view) runGitRemoteSyncForRoot(st *TabState, expectedRoot, kind, opName string, fn func(ctx context.Context, root string) error) {
	if st == nil || st.disposed || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	if expectedRoot != "" && filepath.Clean(st.Status.Root) != filepath.Clean(expectedRoot) {
		return
	}
	if st.SyncKind != "" {
		if st.SyncKind == kind {
			a.cancelGitRemoteSync(st)
		}
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	ctx, cancel := context.WithCancel(a.tabLifeCtx(st))
	st.SyncKind = kind
	st.SyncCancel = cancel
	a.app.Signals.Notify(kit.DomainPanel)
	root := st.Status.Root
	syncCWD := st.Cwd
	startRepoGen := st.repoGen
	go func() {
		err := fn(ctx, root)
		update(func() {
			if st.disposed {
				return
			}
			if st.repoGen != startRepoGen {
				if err != nil && !errors.Is(err, context.Canceled) {
					a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opName, err.Error()), Type: "error"})
				}
				a.syncAfterEnvOrPanelGitMutation(syncCWD)
				return
			}
			st.SyncKind = ""
			st.SyncCancel = nil
			if err != nil && !errors.Is(err, context.Canceled) {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opName, err.Error()), Type: "error"})
			}
			a.syncGitPanelAndWorkspace(st)
		})
	}()
}

func (a *view) cancelGitRemoteSync(st *TabState) {
	if st != nil && st.SyncCancel != nil {
		st.SyncCancel()
		st.SyncCancel = nil
		a.app.Signals.Notify(kit.DomainPanel)
	}
}

func (a *view) initGitRepoInPanel(st *TabState) {
	if st == nil || st.disposed || st.Busy || strings.TrimSpace(st.Cwd) == "" {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	st.Busy = true
	a.app.Signals.Notify(kit.DomainPanel)
	dir := st.Cwd
	startRepoGen := st.repoGen
	lifeCtx := a.appLifeCtx()
	go func() {
		err := gitutil.InitRepo(lifeCtx, dir)
		update(func() {
			if st.disposed {
				return
			}
			if st.repoGen != startRepoGen {
				if err != nil && !errors.Is(err, context.Canceled) {
					a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(locales.GitInitRepo(), err.Error()), Type: "error"})
				}
				if a.host.RefreshGitStatusFor != nil {
					a.host.RefreshGitStatusFor(dir, true)
				}
				return
			}
			st.Busy = false
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(locales.GitInitRepo(), err.Error()), Type: "error"})
				a.app.Signals.Notify(kit.DomainPanel)
				return
			}
			a.refreshGitPanel(st)
			if a.host.RefreshGitStatusFor != nil {
				a.host.RefreshGitStatusFor(dir, true)
			}
			a.notifyPopoutWindows()
		})
	}()
}

func (a *view) draftGitPrompt(prompt string) {
	if a.host != nil && a.host.AppendComposerPrompt != nil {
		a.host.AppendComposerPrompt(prompt)
	}
}

func (a *view) runEnvGitCommitFlow(win *state.WindowScope, cwd string, pushAfter bool) {
	if win == nil {
		win = a.app.MainWindow()
	}
	genPlan := a.resolveCommitGenPlan(true)
	runOneshot := a.host.RunOneshotText
	sessionID := a.app.CurrentID
	locale := i18n.Locale()
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	ag := a.app.RT.Agent
	win.EnvCard.GitWork.ProgressLabel = locales.EnvGitCommitting()
	win.NotifyEnvCardChanged()
	a.app.Signals.Notify(kit.DomainOverlays)
	lifeCtx := a.appLifeCtx()

	go func() {
		ctx := lifeCtx
		fallbackDialog := func(reason string) {
			fresh, freshErr := gitutil.Inspect(ctx, cwd)
			update(func() {
				win.EnvCard.GitWork.ProgressLabel = ""
				if freshErr == nil && fresh.IsRepo {
					a.app.SetGitStatusSnapshot(cwd, fresh)
				}
				a.syncAfterEnvOrPanelGitMutation(cwd)
				win.NotifyEnvCardChanged()
				a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: reason, Type: "error"})
				a.openEnvCommitDialog(cwd)
			})
		}
		failToast := func(opLabel string, err error) {
			update(func() {
				win.EnvCard.GitWork.ProgressLabel = ""
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opLabel, err.Error()), Type: "error"})
				a.syncAfterEnvOrPanelGitMutation(cwd)
				win.NotifyEnvCardChanged()
				a.app.Signals.Notify(kit.DomainOverlays)
			})
		}

		st, err := gitutil.Inspect(ctx, cwd)
		if err != nil || !st.IsRepo || st.Root == "" {
			if err == nil {
				err = errors.New(locales.GitNoRepoTitle())
			}
			failToast(locales.GitCommit(), err)
			return
		}
		for _, ch := range st.Changes {
			if ch.Unstaged {
				if err := gitutil.Stage(ctx, st.Root, ""); err != nil {
					failToast(locales.GitCommit(), err)
					return
				}
				break
			}
		}
		patch, ok, err := gitutil.CollectCommitPatch(ctx, st.Root)
		if err != nil || !ok {
			if err == nil {
				err = errors.New(locales.EnvGitCleanReason())
			}
			failToast(locales.GitCommit(), err)
			return
		}
		if !genPlan.canGenerate() {
			fallbackDialog(genPlan.reason)
			return
		}
		setProgress := func(label string) {
			update(func() {
				win.EnvCard.GitWork.ProgressLabel = label
				win.NotifyEnvCardChanged()
				a.app.Signals.Notify(kit.DomainOverlays)
			})
		}
		setProgress(locales.EnvGitGeneratingMsg())
		msg, err := generateCommitMessageThreeTier(ctx, ag, genPlan, runOneshot, sessionID, st.Root, patch.Patch, string(patch.Source), locale)
		if err != nil || strings.TrimSpace(msg) == "" {
			desc := ""
			if err != nil {
				desc = err.Error()
			}
			fallbackDialog(desc)
			return
		}
		setProgress(locales.EnvGitCommitting())
		if err := gitutil.Commit(ctx, st.Root, msg); err != nil {
			failToast(locales.GitCommit(), err)
			return
		}
		if pushAfter {
			setProgress(locales.EnvGitPushing())
			if err := gitutil.Push(ctx, st.Root); err != nil {
				failToast(locales.GitPush(), err)
				return
			}
		}
		doneLabel := locales.EnvGitCommitted()
		if pushAfter {
			doneLabel = locales.EnvGitCommittedAndPushed()
		}
		update(func() {
			win.EnvCard.GitWork.ProgressLabel = ""
			a.syncAfterEnvOrPanelGitMutation(cwd)
			a.setEnvGitInlineSuccessFor(win, cwd, doneLabel)
		})
	}()
}

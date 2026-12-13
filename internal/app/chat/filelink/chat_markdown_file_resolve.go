// chat_markdown_file_resolve.go 负责文件签绝对路径本机识别、git ls-files 模糊查找缓存与流式 300ms 停等。
package filelink

import (
	"context"
	"os"
	"path/filepath"
	"plume/internal/app/state/kit"
	"slices"
	"strings"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/workspace/gitutil"
)

const fileRefStreamingQuietWindow = 300 * time.Millisecond

// ensureGitFilesIndex 异步加载并按 cwd 缓存 git ls-files 受追踪文件列表，供文件名模糊匹配使用。
func (a *view) ensureGitFilesIndex(cwd string) []string {
	if cwd == "" {
		return nil
	}
	entry := a.workspaceCacheEntryFor(cwd)
	if entry == nil {
		return nil
	}
	if entry.GitFilesLoaded {
		return entry.GitFiles
	}
	if entry.GitFilesLoading {
		return nil
	}
	entry.GitFilesLoading = true
	dir := cwd
	rt := a.rt
	run := func(async bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		files, err := gitutil.ListTrackedFiles(ctx, dir)
		if err != nil {
			files = nil
		}
		apply := func() {
			e := a.workspaceCacheEntryFor(dir)
			if e == nil {
				return
			}
			e.GitFiles = files
			e.GitFilesLoaded = true
			e.GitFilesLoading = false
			if a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		}
		if async {
			rt.Dispatch(apply)
			return
		}
		apply()
	}
	if !rt.HasDispatch() {
		run(false)
		return entry.GitFiles
	}
	rt.Spawn(func() { run(true) })
	return nil
}

// isMessageQuietForFuzzyFileRef 流式输出期间若距上次新字符到达不足 300ms，则暂缓模糊文件索引查找，停稳 300ms 后自动放行。
func (a *view) isMessageQuietForFuzzyFileRef(msgID int, now time.Time) bool {
	return a.isMessageQuietForFuzzyFileRefFor(a.activeSessionID(), msgID, now)
}

func (a *view) isMessageQuietForFuzzyFileRefFor(sessionID string, msgID int, now time.Time) bool {
	ok, _ := a.fuzzyFileRefWindowFor(sessionID, msgID, now)
	return ok
}

// fuzzyFileRefWindow 返回是否允许立即模糊匹配，以及若暂缓还需等待的精确剩余时长。
func (a *view) fuzzyFileRefWindow(msgID int, now time.Time) (allow bool, wait time.Duration) {
	return a.fuzzyFileRefWindowFor(a.activeSessionID(), msgID, now)
}

func (a *view) fuzzyFileRefWindowFor(sessionID string, msgID int, now time.Time) (allow bool, wait time.Duration) {
	if msgID <= 0 {
		return true, 0
	}
	view := a.sessionViewFor(sessionID)
	if view == nil {
		return true, 0
	}
	for _, m := range view.Messages {
		if m.Id == msgID {
			if m.Done || m.ProgressAt.IsZero() {
				return true, 0
			}
			elapsed := now.Sub(m.ProgressAt)
			if elapsed >= fileRefStreamingQuietWindow {
				return true, 0
			}
			return false, fileRefStreamingQuietWindow - elapsed
		}
	}
	return true, 0
}

// matchGitFilesFuzzy 在 git ls-files 列表中按完整后缀或文件名精确匹配（大小写敏感优先，唯一或同名候选列表）。
func matchGitFilesFuzzy(cwd string, gitFiles []string, query string) []string {
	q := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(query)), "./")
	if q == "" || strings.HasPrefix(q, "/") || strings.Contains(q, "..") || len(gitFiles) == 0 {
		return nil
	}
	wantSuffix := "/" + q
	var matches []string
	for _, f := range gitFiles {
		if f == q || strings.HasSuffix(f, wantSuffix) {
			matches = append(matches, filepath.Join(cwd, filepath.FromSlash(f)))
			if len(matches) >= 12 {
				break
			}
		}
	}
	slices.Sort(matches)
	return matches
}

// resolveAbsoluteLocalFileRef 允许把回复中提及的本机绝对路径（含 ~/）识别为只读文件签，仍严格拦截密钥与设备路径。
// 在具备主循环 Dispatch 的运行态下走后台异步探测缓存（主线程 0 同步 lstat / os.Stat），无主循环的同步单测回落到缓存同步探测。
func (a *view) resolveAbsoluteLocalFileRef(rawPath string, line, endLine int) state.WorkspaceFileRef {
	abs, ok := expandCleanAbsolutePath(rawPath)
	if !ok {
		return state.WorkspaceFileRef{}
	}
	if a.rt != nil && a.rt.HasDispatch() {
		var onReady func()
		if update := a.rt.DispatchFn(); update != nil {
			var notify func()
			if a.host != nil {
				notify = a.host.NotifyPopoutWindows
			}
			onReady = func() {
				update(func() {
					if notify != nil {
						notify()
					}
				})
			}
		}
		kind, safe, ready := MarkdownWorkspaceIndexes.ProbeExternalLocal(a.dataDir, abs, onReady)
		if !ready || !safe || kind == state.WorkspacePathMissing || (kind == state.WorkspacePathDir && line > 0) {
			return state.WorkspaceFileRef{}
		}
		return buildExternalFileRef(abs, kind, line, endLine)
	}
	return a.resolveAbsoluteLocalFileRefSync(rawPath, line, endLine)
}

// resolveAbsoluteLocalFileRefSync 供点击打开、右键菜单等低频同步路径与无主循环单元测试使用，完整复核真实符号链接与文件状态。
func (a *view) resolveAbsoluteLocalFileRefSync(rawPath string, line, endLine int) state.WorkspaceFileRef {
	abs, ok := expandCleanAbsolutePath(rawPath)
	if !ok {
		return state.WorkspaceFileRef{}
	}
	kind, safe := MarkdownWorkspaceIndexes.ProbeExternalLocalSync(a.dataDir, abs)
	if !safe || kind == state.WorkspacePathMissing || (kind == state.WorkspacePathDir && line > 0) {
		return state.WorkspaceFileRef{}
	}
	return buildExternalFileRef(abs, kind, line, endLine)
}

func expandCleanAbsolutePath(rawPath string) (string, bool) {
	p := rawPath
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		return "", false
	}
	return filepath.Clean(p), true
}

func buildExternalFileRef(abs string, kind state.WorkspacePathKind, line, endLine int) state.WorkspaceFileRef {
	disp := kit.ShortenHomePath(abs)
	if kind == state.WorkspacePathDir {
		disp += string(filepath.Separator)
	}
	return state.WorkspaceFileRef{
		AbsPath:  abs,
		RelPath:  disp,
		Line:     line,
		EndLine:  endLine,
		IsDir:    kind == state.WorkspacePathDir,
		External: true,
		Ok:       true,
	}
}

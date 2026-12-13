// chat_markdown_file_link.go 定义文件链接的安全路径边界与行内标题计算。
package filelink

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/engines/markdown"
)

func (a *view) sessionViewFor(sessionID string) *state.SessionView {
	if a == nil || a.sessionView == nil {
		return nil
	}
	return a.sessionView(sessionID)
}

func (a *view) workspaceResolveRevision() uint64 {
	return a.workspaceResolveRevisionFor(a.activeSessionID())
}

func (a *view) workspaceResolveRevisionFor(sessionID string) uint64 {
	return a.combineResolveRevision(MarkdownWorkspaceIndexes.Revision.Load(), sessionID)
}

func (a *view) workspaceResolveRevisionForCtx(sessionID string, ctx *ui.Context) uint64 {
	return a.combineResolveRevision(MarkdownWorkspaceIndexes.RevisionFor(ctx), sessionID)
}

func (a *view) combineResolveRevision(rev uint64, sessionID string) uint64 {
	touched := 0
	if view := a.sessionViewFor(sessionID); view != nil {
		touched = len(view.TouchedFiles)
	}
	// 最低位保留为 1，确保即便初始 rev=0 && touched=0 也能让 markdown.Options 启用修订跟踪。
	return ((rev + 1) << 20) ^ uint64(touched)
}

func (a *view) resolveWorkspaceFileRef(cwd, raw string, ctx *ui.Context) state.WorkspaceFileRef {
	return a.resolveWorkspaceFileRefFor(cwd, a.activeSessionID(), raw, ctx)
}

func (a *view) resolveWorkspaceFileRefFor(cwd, sessionID, raw string, ctx *ui.Context) state.WorkspaceFileRef {
	if raw == "" || (cwd == "" && !strings.HasPrefix(raw, LocalLinkScheme)) {
		return state.WorkspaceFileRef{}
	}
	rev := MarkdownWorkspaceIndexes.Revision.Load()
	touched := 0
	if view := a.sessionViewFor(sessionID); view != nil {
		touched = len(view.TouchedFiles)
	}
	if cached, ok := a.composer.FileRefCache.Lookup(cwd, rev, sessionID, touched, raw); ok {
		return cached
	}
	ref, ready := a.resolveWorkspaceFileRefUncachedFor(cwd, sessionID, raw, ctx)
	if ready {
		a.composer.FileRefCache.Store(cwd, rev, sessionID, touched, raw, ref)
	}
	return ref
}

func workspaceRelativePath(cwd, path string) (string, bool) {
	if strings.HasPrefix(path, "//") || strings.HasPrefix(path, "\\\\") || strings.HasPrefix(path, "\\\\.\\") || strings.HasPrefix(path, "\\\\?\\") {
		return "", false
	}
	pathFS := filepath.FromSlash(path)
	if !filepath.IsAbs(pathFS) {
		return cleanWorkspaceQuery(path)
	}
	if strings.TrimSpace(cwd) == "" {
		return "", false
	}
	root, rootErr := filepath.Abs(cwd)
	target, targetErr := filepath.Abs(pathFS)
	if rootErr != nil || targetErr != nil {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return cleanWorkspaceQuery(filepath.ToSlash(rel))
}

func WorkspacePathAllowed(cwd, path string) bool {
	_, ok := workspaceRelativePath(cwd, path)
	return ok
}

// isLexicalSubpath 以纯词法方式判断 target 是否落在 dir 之下，供渲染热路径免 I/O 拦截数据目录。
func isLexicalSubpath(dir, target string) bool {
	if dir == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func WorkspacePathHasSymlink(root, rel string) bool {
	clean, ok := cleanWorkspaceQuery(rel)
	if !ok {
		return true
	}
	current := filepath.Clean(root)
	for _, part := range strings.Split(clean, "/") {
		current = filepath.Join(current, filepath.FromSlash(part))
		info, err := os.Lstat(current)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func MarkdownFileLinkCaption(ref state.WorkspaceFileRef, label string) (string, string) {
	pathPart := ref.Written
	if pathPart == "" {
		pathPart = ref.RelPath
	}
	pathPart = strings.TrimRight(pathPart, "/\\")
	labelPath, _, _ := markdown.SplitFilePathAndLine(label)
	labelPath = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(labelPath), "./"))
	relPath := filepath.ToSlash(strings.TrimRight(ref.RelPath, "/\\"))
	pathPath := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(pathPart), "./"))
	if labelPath == "" || labelPath != pathPath && labelPath != relPath {
		return "", ""
	}
	return filepath.Base(filepath.FromSlash(pathPart)), markdown.FormatPathWithLine("", ref.Line, ref.EndLine)
}

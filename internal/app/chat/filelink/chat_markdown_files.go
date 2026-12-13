// chat_markdown_files.go 负责识别与渲染 Markdown 中的工作区文件路径芯片、存在性缓存与文本摘要提取。
package filelink

import (
	"net/url"
	"os"
	"path/filepath"
	"plume/internal/app/state/kit"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/workspace"
	"plume/internal/ui/engines/markdown"
)

// --- Markdown 文件链接芯片、内嵌图片与表格扩展（对齐旧 Plume MarkdownLink / MarkdownImage / MarkdownTable）---

const workspaceFileQueryScheme = "plume-file:"

func EncodeWorkspaceFileQuery(raw string) string {
	return workspaceFileQueryScheme + url.QueryEscape(strings.TrimSpace(raw))
}

func decodeWorkspaceFileQuery(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, workspaceFileQueryScheme) {
		decoded, err := url.QueryUnescape(strings.TrimPrefix(s, workspaceFileQueryScheme))
		return decoded, err == nil
	}
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return s, true
	}
	u, err := url.Parse(s)
	if err != nil || u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	path, err := url.PathUnescape(u.EscapedPath())
	if err != nil {
		return "", false
	}
	if u.Fragment != "" {
		path += "#" + u.Fragment
	}
	return path, true
}

func (a *view) touchedWorkspacePaths(cwd, written string) []state.WorkspacePathMatch {
	return a.touchedWorkspacePathsFor(cwd, a.activeSessionID(), written)
}

func (a *view) touchedWorkspacePathsFor(cwd, sessionID, written string) []state.WorkspacePathMatch {
	view := a.sessionViewFor(sessionID)
	query, ok := workspaceRelativePath(cwd, written)
	if !ok || view == nil || len(view.TouchedFiles) == 0 {
		return nil
	}
	matches := make([]state.WorkspacePathMatch, 0, 1)
	for path := range view.TouchedFiles {
		clean := filepath.Clean(path)
		rel, safe := workspaceRelativePath(cwd, clean)
		if !safe {
			continue
		}
		if rel == query || strings.HasSuffix(rel, "/"+query) {
			matches = append(matches, state.WorkspacePathMatch{AbsPath: clean, RelPath: rel, Kind: state.WorkspacePathFile})
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].RelPath < matches[j].RelPath })
	return matches
}

func (a *view) extraFoldersFor(sessionID, cwd string) []string {
	if sessionID != "" {
		if _, ok := a.findSession(sessionID); ok {
			if p := a.projectForSession(sessionID); p != nil {
				return p.ExtraFolders()
			}
			if cwd != "" {
				if p, _ := a.findProjectByPath(cwd); p != nil {
					return p.ExtraFolders()
				}
			}
			return nil
		}
	}
	if cwd != "" {
		if p, _ := a.findProjectByPath(cwd); p != nil {
			return p.ExtraFolders()
		}
	}
	if sessionID == "" {
		if p := a.currentProject(); p != nil {
			return p.ExtraFolders()
		}
	}
	return nil
}

// parseWorkspaceFileRef 供同步逻辑与单元测试解析可达路径；界面渲染热路径使用后台索引版本 resolveWorkspaceFileRef。
func (a *view) parseWorkspaceFileRef(cwd, raw string) state.WorkspaceFileRef {
	return a.parseWorkspaceFileRefForSession(cwd, a.activeSessionID(), raw, true)
}

func (a *view) parseWorkspaceFileRefFor(cwd, raw string, allowFuzzy bool) state.WorkspaceFileRef {
	return a.parseWorkspaceFileRefForSession(cwd, a.activeSessionID(), raw, allowFuzzy)
}

func (a *view) parseWorkspaceFileRefForSession(cwd, sessionID, raw string, allowFuzzy bool) state.WorkspaceFileRef {
	trimmed := strings.TrimSpace(raw)
	// 内部已鉴权工作区外文件签：仅接受本进程 CodeLink 用随机 Nonce 签发的令牌，彻底阻止恶意 Markdown 伪造。
	if strings.HasPrefix(trimmed, LocalLinkScheme) {
		ref, ok := decodeLocalFileLinkDest(trimmed)
		if !ok {
			return state.WorkspaceFileRef{}
		}
		canonAbs := workspace.Canonical(ref.AbsPath)
		if workspace.IsSecretPath(canonAbs) || workspace.IsDataDirPath(a.dataDir, canonAbs) {
			return state.WorkspaceFileRef{}
		}
		if err := workspace.IsSafeLocalPreviewPath(ref.AbsPath, nil); err != nil {
			return state.WorkspaceFileRef{}
		}
		return ref
	}
	isFileURL := strings.HasPrefix(strings.ToLower(trimmed), "file://")
	s, decoded := decodeWorkspaceFileQuery(trimmed)
	if !decoded || s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "mailto:") {
		return state.WorkspaceFileRef{}
	}
	pathPart, line, endLine := markdown.SplitFilePathAndLine(s)
	if pathPart == "" || strings.ContainsAny(pathPart, "\x00\r\n") {
		return state.WorkspaceFileRef{}
	}
	// 1. 本机绝对路径（含 ~/）：仅允许行内代码纯路径只读查看工作区外非敏感文件；
	//    显式 file:// 链接严格限制在当前工作区（及额外源目录）内，阻止越界穿越。
	if filepath.IsAbs(pathPart) || strings.HasPrefix(pathPart, "~/") || strings.HasPrefix(pathPart, `~\`) {
		ref := a.resolveAbsoluteLocalFileRefSync(pathPart, line, endLine)
		if !ref.Ok {
			return state.WorkspaceFileRef{}
		}
		if cwd != "" {
			canonCWD := workspace.Canonical(cwd)
			canonAbs := workspace.Canonical(ref.AbsPath)
			inWorkspace := workspace.WithinOrIs(canonCWD, canonAbs)
			if !inWorkspace {
				for _, extra := range a.extraFoldersFor(sessionID, cwd) {
					if workspace.WithinOrIs(extra, canonAbs) {
						inWorkspace = true
						break
					}
				}
			}
			if inWorkspace {
				if rel, rErr := filepath.Rel(cwd, ref.AbsPath); rErr == nil && !strings.HasPrefix(rel, "..") && WorkspacePathHasSymlink(cwd, filepath.ToSlash(rel)) {
					return state.WorkspaceFileRef{}
				}
				ref.External = false
				ref.Cwd = cwd
				ref.Written = pathPart
				ref.RelPath = kit.RelativeDisplayPath(canonCWD, canonAbs)
				if ref.IsDir {
					ref.RelPath = strings.TrimRight(ref.RelPath, `/\`) + string(filepath.Separator)
				}
				return ref
			}
		}
		if isFileURL {
			return state.WorkspaceFileRef{}
		}
		return ref
	}
	if cwd == "" || !WorkspacePathAllowed(cwd, pathPart) {
		return state.WorkspaceFileRef{}
	}
	absPath := filepath.Join(cwd, filepath.FromSlash(pathPart))
	rel, relErr := filepath.Rel(cwd, absPath)
	if relErr != nil || WorkspacePathHasSymlink(cwd, filepath.ToSlash(rel)) {
		return state.WorkspaceFileRef{}
	}
	canonAbs := workspace.Canonical(absPath)
	if workspace.IsSecretPath(canonAbs) || workspace.IsDataDirPath(a.dataDir, canonAbs) {
		return state.WorkspaceFileRef{}
	}
	if info, err := os.Lstat(absPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) || (info.IsDir() && line > 0) {
			return state.WorkspaceFileRef{}
		}
		kind := state.WorkspacePathFile
		if info.IsDir() {
			kind = state.WorkspacePathDir
		}
		relDisp := kit.RelativeDisplayPath(cwd, absPath)
		if kind == state.WorkspacePathDir {
			relDisp = strings.TrimRight(relDisp, `/\`) + string(filepath.Separator)
		}
		match := state.WorkspacePathMatch{AbsPath: filepath.Clean(absPath), RelPath: relDisp, Kind: kind}
		ref := state.WorkspaceFileRef{Written: pathPart, Cwd: cwd, Line: line, EndLine: endLine, Ok: true}
		return ref.WithChoice(match)
	}
	// 2. git ls-files 模糊查找：直接路径不存在且允许模糊查找时，按基名/末尾路径段匹配唯一或同名候选。
	if !allowFuzzy || strings.HasPrefix(pathPart, "../") || strings.HasPrefix(pathPart, `..\`) {
		return state.WorkspaceFileRef{}
	}
	canonCWD := workspace.Canonical(cwd)
	rawMatches := matchGitFilesFuzzy(cwd, a.ensureGitFilesIndex(cwd), pathPart)
	matches := make([]string, 0, len(rawMatches))
	for _, mAbs := range rawMatches {
		canonM := workspace.Canonical(mAbs)
		if workspace.IsSecretPath(canonM) || workspace.IsDataDirPath(a.dataDir, canonM) {
			continue
		}
		matches = append(matches, mAbs)
	}
	if len(matches) == 0 {
		return state.WorkspaceFileRef{}
	}
	if len(matches) == 1 {
		mAbs := matches[0]
		return state.WorkspaceFileRef{
			AbsPath: mAbs,
			RelPath: kit.RelativeDisplayPath(canonCWD, workspace.Canonical(mAbs)),
			Written: pathPart,
			Cwd:     cwd,
			Line:    line,
			EndLine: endLine,
			Ok:      true,
		}
	}
	choices := make([]state.WorkspacePathMatch, 0, len(matches))
	for _, mAbs := range matches {
		choices = append(choices, state.WorkspacePathMatch{
			AbsPath: mAbs,
			RelPath: kit.RelativeDisplayPath(canonCWD, workspace.Canonical(mAbs)),
			Kind:    state.WorkspacePathFile,
		})
	}
	return state.WorkspaceFileRef{
		AbsPath:    matches[0],
		RelPath:    pathPart,
		Written:    pathPart,
		Cwd:        cwd,
		Line:       line,
		EndLine:    endLine,
		Candidates: matches,
		Choices:    choices,
		Ok:         true,
	}
}

func (a *view) resolveWorkspaceFileRefUncached(cwd, raw string, ctx *ui.Context) (state.WorkspaceFileRef, bool) {
	return a.resolveWorkspaceFileRefUncachedFor(cwd, a.activeSessionID(), raw, ctx)
}

func (a *view) resolveWorkspaceFileRefUncachedFor(cwd, sessionID, raw string, ctx *ui.Context) (state.WorkspaceFileRef, bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, LocalLinkScheme) {
		ref, ok := decodeLocalFileLinkDest(trimmed)
		if !ok {
			return state.WorkspaceFileRef{}, true
		}
		// 渲染热路径严禁同步 Canonical/lstat：进程随机 Nonce 令牌仅在探测通过后签发，此处做零 I/O 纯词法复核，点击打开时仍会真盘复验。
		if isLexicalUnsafeLocalPath(ref.AbsPath) || workspace.IsSecretPath(ref.AbsPath) || isLexicalSubpath(a.dataDir, ref.AbsPath) {
			return state.WorkspaceFileRef{}, true
		}
		return ref, true
	}
	s, decoded := decodeWorkspaceFileQuery(trimmed)
	if !decoded || cwd == "" || s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "mailto:") {
		return state.WorkspaceFileRef{}, true
	}
	pathPart, line, endLine := markdown.SplitFilePathAndLine(s)
	if pathPart == "" || strings.ContainsAny(pathPart, "\x00\r\n") {
		return state.WorkspaceFileRef{}, true
	}
	matches, query, ready := MarkdownWorkspaceIndexes.LocateWritten(cwd, pathPart, ctx)
	if !ready {
		return state.WorkspaceFileRef{}, false
	}
	if len(matches) == 0 {
		if safe, indexed := MarkdownWorkspaceIndexes.PathSafe(cwd, query); indexed && safe {
			matches = a.touchedWorkspacePathsFor(cwd, sessionID, query)
		}
	}
	if len(matches) > 0 {
		filtered := make([]state.WorkspacePathMatch, 0, len(matches))
		for _, match := range matches {
			if a.dataDir != "" && isLexicalSubpath(a.dataDir, match.AbsPath) {
				continue
			}
			if workspace.IsSecretPath(match.AbsPath) {
				continue
			}
			filtered = append(filtered, match)
		}
		matches = filtered
	}
	if len(matches) == 0 {
		return state.WorkspaceFileRef{}, true
	}
	for _, match := range matches {
		if match.Kind == state.WorkspacePathDir && line > 0 {
			return state.WorkspaceFileRef{}, true
		}
	}
	ref := state.WorkspaceFileRef{Written: pathPart, Cwd: cwd, Line: line, EndLine: endLine, Choices: matches, Ok: true}
	ref.IsDir = matches[0].Kind == state.WorkspacePathDir
	if len(matches) == 1 {
		ref = ref.WithChoice(matches[0])
		if ref.RelPath == "" {
			ref.RelPath = kit.RelativeDisplayPath(cwd, ref.AbsPath)
		}
		if ref.IsDir {
			ref.RelPath = strings.TrimRight(ref.RelPath, `/\`) + string(filepath.Separator)
		}
	}
	return ref, true
}

// isAppBundlePath 识别 macOS 应用包或可执行脚本包，避免通过普通目录/链接点击直接启动外部程序。
func IsAppBundlePath(p string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimRight(p, `/\`))) {
	case ".app", ".pkg", ".dmg", ".command", ".workflow", ".prefpane", ".action":
		return true
	default:
		return false
	}
}

func MarkdownFileRefTooltip(ref state.WorkspaceFileRef) string {
	if len(ref.Choices) <= 1 {
		return markdown.FormatPathWithLine(ref.RelPath, ref.Line, ref.EndLine)
	}
	lines := []string{markdown.FormatPathWithLine(ref.Written, ref.Line, ref.EndLine)}
	for _, choice := range ref.Choices {
		lines = append(lines, choice.RelPath)
	}
	return strings.Join(lines, "\n")
}

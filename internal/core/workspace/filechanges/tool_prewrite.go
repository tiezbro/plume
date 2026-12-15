// tool_prewrite.go 为非 Git 外部引擎提供无锁写前磁盘采样与写后核验提交，统一复用祖先软链、工作区边界、密钥、DataDir、2 MiB 与 UTF-8 安全闸。
package filechanges

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"plume/internal/core/llm"
	"plume/internal/core/workspace"
)

var errObservedFileTooLarge = errors.New("observed file exceeds size limit")

// PreWriteSnapshot 保存外部引擎落盘前在 tool_start 阶段采样的单文件磁盘状态。
type PreWriteSnapshot struct {
	CleanPath  string
	CanonPath  string
	Existed    bool
	Before     *string
	BeforeStat *FileIdentity
	Warning    string
}

// ExtractObservedToolPaths 从外部引擎 edit/write 的 toolInput JSON 中提取去重后的目标文件路径列表（兼容 path 与 changes[].path，受 MaxObservedFiles 约束）。
func ExtractObservedToolPaths(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		Path    string `json:"path"`
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if len(out) >= MaxObservedFiles {
			return
		}
		if t := strings.TrimSpace(p); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, ch := range payload.Changes {
		add(ch.Path)
	}
	add(payload.Path)
	return out
}

func expandPreWriteRawPath(cwd, trimmed string) string {
	rawAbs := strings.TrimSpace(workspace.DecodeFileURI(trimmed))
	if rawAbs == "~" || strings.HasPrefix(rawAbs, "~/") || strings.HasPrefix(rawAbs, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			rawAbs = filepath.Join(home, filepath.FromSlash(rawAbs[1:]))
		}
	} else if !filepath.IsAbs(rawAbs) && strings.TrimSpace(cwd) != "" {
		rawAbs = filepath.Join(cwd, filepath.FromSlash(rawAbs))
	}
	return filepath.Clean(rawAbs)
}

// resolveWithinWorkspaceNoSymlink 核验路径位于 cwd 工作区内、所有中间祖先不含符号链接，且词法路径与规范路径一致。
func resolveWithinWorkspaceNoSymlink(cwd, cleanPath, canon string) (string, bool) {
	if strings.TrimSpace(cwd) == "" {
		return cleanPath, true
	}
	canonCWD := workspace.Canonical(cwd)
	if canonCWD == "" || !workspace.WithinOrIs(cwd, canon) {
		return "", false
	}
	checkPath := ""
	for _, base := range []string{canonCWD, filepath.Clean(cwd)} {
		rel, err := filepath.Rel(base, cleanPath)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			checkPath = filepath.Join(canonCWD, rel)
			break
		}
	}
	if checkPath == "" || !verifyNoSymlinkAncestors(canonCWD, checkPath) || !verifyNoSymlinkAncestors(canonCWD, canon) {
		return "", false
	}
	if workspace.Canonical(checkPath) != canon {
		return "", false
	}
	return checkPath, true
}

func lstatRegularOptional(p string) (os.FileInfo, bool, string) {
	info, err := os.Lstat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, ""
		}
		return nil, false, "读取文件状态失败，未保存快照"
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, true, "目标为符号链接或非普通文件，未保存快照"
	}
	return info, true, ""
}

func readBoundedRegularFile(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // 只读文件句柄关闭失败不影响已校验结果
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errNonRegularFile
	}
	if fi.Size() > limit {
		return nil, errObservedFileTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errObservedFileTooLarge
	}
	return raw, nil
}

// CaptureObservedPreWrite 在外部引擎写盘前对目标路径执行只读安全检查与内容采样（不额外争抢 ChangeLock）。
func CaptureObservedPreWrite(cwd, dataDir, rawPath string) PreWriteSnapshot {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return PreWriteSnapshot{}
	}
	cleanPath := expandPreWriteRawPath(cwd, trimmed)
	canon := workspace.ExpandAndAbs(cwd, trimmed)
	snap := PreWriteSnapshot{CleanPath: cleanPath, CanonPath: canon}

	checkPath, safe := resolveWithinWorkspaceNoSymlink(cwd, cleanPath, canon)
	if !safe {
		snap.Warning = "目标路径超出当前工作区或包含符号链接目录，未保存快照"
		return snap
	}
	snap.CleanPath = checkPath

	if workspace.IsSecretPath(checkPath) || workspace.IsSecretPath(canon) ||
		(dataDir != "" && (workspace.IsDataDirPath(dataDir, checkPath) || workspace.IsDataDirPath(dataDir, canon))) {
		snap.Warning = "涉及敏感凭据文件，未保存可自动撤销快照"
		return snap
	}
	_, cleanExists, warn := lstatRegularOptional(checkPath)
	if warn != "" {
		snap.Warning = warn
		return snap
	}
	canonInfo, canonExists, warn := lstatRegularOptional(canon)
	if warn != "" {
		snap.Warning = warn
		return snap
	}
	if cleanExists != canonExists {
		snap.Warning = "目标路径与规范路径状态不一致，未保存快照"
		return snap
	}
	if !canonExists {
		return snap
	}
	if canonInfo.Size() > MaxObservedFileBytes {
		snap.Warning = "原文件超过 2 MiB，未保存快照"
		return snap
	}
	id, idErr := statFileIdentity(canon)
	if idErr != nil {
		snap.Warning = "目标为符号链接或非普通文件，未保存快照"
		return snap
	}
	if id != nil && id.Nlink > 1 {
		snap.Warning = "目标包含硬链接，未保存可自动撤销快照"
		return snap
	}
	raw, rerr := readBoundedRegularFile(canon, MaxObservedFileBytes)
	if rerr != nil {
		if errors.Is(rerr, errObservedFileTooLarge) {
			snap.Warning = "原文件超过 2 MiB，未保存快照"
		} else if errors.Is(rerr, errNonRegularFile) {
			snap.Warning = "目标为符号链接或非普通文件，未保存快照"
		} else {
			snap.Warning = "读取原文件内容失败，未保存快照"
		}
		return snap
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		snap.Warning = "原文件为二进制内容，未保存快照"
		return snap
	}
	content := string(raw)
	snap.Existed = true
	snap.Before = &content
	snap.BeforeStat = id
	return snap
}

// CommitObservedToolWrite 在外部引擎 tool_done 后核验写后磁盘状态并落盘可撤回 SourceTool 快照。
func CommitObservedToolWrite(
	mgr *Manager,
	sessionID, cwd, dataDir string,
	pre PreWriteSnapshot,
	lastAfter map[string]*FileIdentity,
) *llm.FileChangeRef {
	if mgr == nil || mgr.Store == nil || strings.TrimSpace(sessionID) == "" || pre.CanonPath == "" {
		return nil
	}
	if pre.Warning != "" {
		return &llm.FileChangeRef{Warning: pre.Warning}
	}
	if _, safe := resolveWithinWorkspaceNoSymlink(cwd, pre.CleanPath, pre.CanonPath); !safe {
		return &llm.FileChangeRef{Warning: "目标路径超出当前工作区或包含符号链接目录，未保存快照"}
	}
	if workspace.IsSecretPath(pre.CleanPath) || workspace.IsSecretPath(pre.CanonPath) ||
		(dataDir != "" && (workspace.IsDataDirPath(dataDir, pre.CleanPath) || workspace.IsDataDirPath(dataDir, pre.CanonPath))) {
		return &llm.FileChangeRef{Warning: "涉及敏感凭据文件，未保存可自动撤销快照"}
	}

	statKey := cmp.Or(workspace.Canonical(pre.CanonPath), pre.CanonPath)
	beforeStat := pre.BeforeStat
	if beforeStat == nil && lastAfter != nil {
		beforeStat = lastAfter[statKey]
	}

	_, cleanExists, warn := lstatRegularOptional(pre.CleanPath)
	if warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	postInfo, canonExists, warn := lstatRegularOptional(pre.CanonPath)
	if warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	if cleanExists != canonExists {
		return &llm.FileChangeRef{Warning: "目标路径与规范路径状态不一致，未保存快照"}
	}
	if !canonExists {
		if !pre.Existed {
			return nil
		}
		id, err := mgr.Store.Record(sessionID, pre.CanonPath, pre.Before, nil, SourceTool, beforeStat, nil)
		if err != nil {
			return &llm.FileChangeRef{Warning: "保存文件快照失败：" + err.Error()}
		}
		if id == "" {
			return nil
		}
		if lastAfter != nil {
			lastAfter[statKey] = nil
		}
		return &llm.FileChangeRef{
			IDs:   []string{id},
			Paths: []string{filepath.ToSlash(workspace.DisplayPath(cwd, pre.CanonPath))},
		}
	}
	if postInfo.Size() > MaxObservedFileBytes {
		return &llm.FileChangeRef{Warning: "磁盘文件超过 2 MiB，未保存快照"}
	}
	postID, idErr := statFileIdentity(pre.CanonPath)
	if idErr != nil {
		return &llm.FileChangeRef{Warning: "目标为符号链接或非普通文件，未保存快照"}
	}
	if postID != nil && postID.Nlink > 1 {
		return &llm.FileChangeRef{Warning: "目标包含硬链接，未保存可自动撤销快照"}
	}
	raw, err := readBoundedRegularFile(pre.CanonPath, MaxObservedFileBytes)
	if err != nil {
		if errors.Is(err, errObservedFileTooLarge) {
			return &llm.FileChangeRef{Warning: "磁盘文件超过 2 MiB，未保存快照"}
		}
		if errors.Is(err, errNonRegularFile) {
			return &llm.FileChangeRef{Warning: "目标为符号链接或非普通文件，未保存快照"}
		}
		return &llm.FileChangeRef{Warning: "读取写后文件内容失败，未保存快照"}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return &llm.FileChangeRef{Warning: "变更内容为二进制或非 UTF-8 文本，未保存快照"}
	}
	after := string(raw)
	if pre.Before != nil && *pre.Before == after {
		return nil
	}
	ref := mgr.RecordAfterToolWrite(sessionID, cwd, pre.CanonPath, pre.Before, beforeStat, after, "")
	if ref != nil && len(ref.IDs) == 1 && lastAfter != nil {
		if rec, lerr := mgr.Store.Load(sessionID, ref.IDs[0]); lerr == nil {
			lastAfter[statKey] = rec.AfterStat
		}
	}
	return ref
}

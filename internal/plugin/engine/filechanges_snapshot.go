// filechanges_snapshot.go 提供外部引擎观测快照升级、非 Git 路径/大小/UTF-8 校验、删除落盘与变更引用合并辅助。
package engine

import (
	"cmp"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

func promoteObservedFileChanges(fcMgr *filechanges.Manager, sessionID, cwd string, raw *llm.FileChangeRef) *llm.FileChangeRef {
	if raw == nil {
		return nil
	}
	if fcMgr == nil || fcMgr.Store == nil || len(raw.IDs) == 0 {
		if w := strings.TrimSpace(raw.Warning); w != "" {
			return &llm.FileChangeRef{Warning: w}
		}
		return nil
	}
	type promotedEntry struct{ id, path string }
	var entries []promotedEntry
	var warnings []string
	if w := strings.TrimSpace(raw.Warning); w != "" {
		warnings = append(warnings, w)
	}
	appendRef := func(ref *llm.FileChangeRef) {
		if ref == nil {
			return
		}
		if w := strings.TrimSpace(ref.Warning); w != "" {
			warnings = append(warnings, w)
		}
		for i, newID := range ref.IDs {
			p := ""
			if i < len(ref.Paths) {
				p = ref.Paths[i]
			}
			entries = append(entries, promotedEntry{id: newID, path: p})
		}
	}
	for _, id := range raw.IDs {
		rec, err := fcMgr.Store.Load(sessionID, id)
		if err != nil {
			warnings = append(warnings, "读取文件快照失败，部分变更未记录")
			continue
		}
		if rec.IsImage {
			if len(rec.AfterBytes) > 0 {
				appendRef(fcMgr.RecordAfterImageWrite(sessionID, cwd, rec.Path, rec.BeforeBytes, rec.BeforeStat, rec.AfterBytes))
				continue
			}
			appendRef(recordDeletedEngineImage(fcMgr, sessionID, cwd, rec.Path, rec.BeforeBytes, rec.BeforeStat))
			continue
		}
		if rec.After != nil {
			appendRef(fcMgr.RecordAfterToolWrite(sessionID, cwd, rec.Path, rec.Before, rec.BeforeStat, *rec.After, ""))
			continue
		}
		appendRef(recordDeletedEngineFile(fcMgr, sessionID, cwd, rec.Path, rec.Before, rec.BeforeStat))
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	out := &llm.FileChangeRef{Warning: joinUniqueWarnings(warnings)}
	for _, e := range entries {
		out.IDs = append(out.IDs, e.id)
		if e.path != "" {
			out.Paths = append(out.Paths, e.path)
		}
	}
	if len(out.IDs) == 0 && out.Warning == "" {
		return nil
	}
	return out
}

func recordDeletedEngineFile(fcMgr *filechanges.Manager, sessionID, cwd, canon string, before *string, beforeStat *filechanges.FileIdentity) *llm.FileChangeRef {
	if _, statErr := os.Lstat(canon); !os.IsNotExist(statErr) {
		return &llm.FileChangeRef{Warning: "写后状态核验失败，未保存快照"}
	}
	id, err := fcMgr.Store.Record(sessionID, canon, before, nil, filechanges.SourceTool, beforeStat, nil)
	if err != nil {
		return &llm.FileChangeRef{Warning: "保存文件快照失败：" + err.Error()}
	}
	if id == "" {
		return nil
	}
	return &llm.FileChangeRef{IDs: []string{id}, Paths: []string{filepath.ToSlash(workspace.DisplayPath(cwd, canon))}}
}

func recordDeletedEngineImage(fcMgr *filechanges.Manager, sessionID, cwd, canon string, before []byte, beforeStat *filechanges.FileIdentity) *llm.FileChangeRef {
	if _, statErr := os.Lstat(canon); !os.IsNotExist(statErr) {
		return &llm.FileChangeRef{Warning: "写后状态核验失败，未保存快照"}
	}
	id, err := fcMgr.Store.RecordImage(sessionID, canon, before, nil, filechanges.SourceTool, beforeStat, nil)
	if err != nil {
		return &llm.FileChangeRef{Warning: "保存文件快照失败：" + err.Error()}
	}
	if id == "" {
		return nil
	}
	return &llm.FileChangeRef{IDs: []string{id}, Paths: []string{filepath.ToSlash(workspace.DisplayPath(cwd, canon))}}
}

func validateEngineSnapshotPath(cwd, dataDir, rawPath, canon string) string {
	rawAbs := strings.TrimSpace(workspace.DecodeFileURI(rawPath))
	if !filepath.IsAbs(rawAbs) && strings.TrimSpace(cwd) != "" {
		rawAbs = filepath.Join(cwd, filepath.FromSlash(rawAbs))
	}
	cleanPath := filepath.Clean(rawAbs)
	if preInfo, preErr := os.Lstat(cleanPath); preErr == nil {
		if preInfo.Mode()&os.ModeSymlink != 0 || !preInfo.Mode().IsRegular() {
			return "目标为符号链接或非普通文件，未保存快照"
		}
	}
	if workspace.IsSecretPath(cleanPath) || workspace.IsSecretPath(canon) ||
		(dataDir != "" && (workspace.IsDataDirPath(dataDir, cleanPath) || workspace.IsDataDirPath(dataDir, canon))) {
		return "涉及敏感凭据文件，未保存可自动撤销快照"
	}
	return ""
}

func validateDiffText(s string) string {
	if int64(len(s)) > filechanges.MaxObservedFileBytes {
		return "变更内容超过 2 MiB，未保存快照"
	}
	if strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) {
		return "变更内容为二进制或非 UTF-8 文本，未保存快照"
	}
	if hasDiffTruncationMarker(s) {
		return "变更差异包含截断标记，未保存快照"
	}
	return ""
}

func readVerifiedDiskContent(canon, expected string, strictMatch bool) (string, string) {
	diskInfo, statErr := os.Lstat(canon)
	if statErr != nil || diskInfo.Mode()&os.ModeSymlink != 0 || !diskInfo.Mode().IsRegular() {
		return "", "磁盘文件状态核验失败，未保存快照"
	}
	if diskInfo.Size() > filechanges.MaxObservedFileBytes {
		return "", "磁盘文件超过 2 MiB，未保存快照"
	}
	diskRaw, readErr := os.ReadFile(canon)
	if readErr != nil {
		return "", "磁盘文件状态核验失败，未保存快照"
	}
	content := string(diskRaw)
	if strings.IndexByte(content, 0) >= 0 || !utf8.ValidString(content) {
		return "", "变更内容为二进制或非 UTF-8 文本，未保存快照"
	}
	if strictMatch && content != expected {
		return "", "磁盘内容与工具差异不符，未保存快照"
	}
	return content, ""
}

func readVerifiedAfter(canon, diffNew string) (string, string) {
	if diffNew != "" {
		if warn := validateDiffText(diffNew); warn != "" {
			return "", warn
		}
	}
	return readVerifiedDiskContent(canon, diffNew, diffNew != "")
}

func hasDiffTruncationMarker(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.Contains(s, "内容超出") || strings.Contains(s, "已截断") ||
		strings.Contains(s, "已安全截断") ||
		strings.HasSuffix(trimmed, "[truncated]") ||
		strings.HasSuffix(trimmed, "...[truncated]") ||
		strings.HasSuffix(trimmed, "... (truncated)") ||
		strings.HasSuffix(trimmed, "... (output truncated)") ||
		strings.HasSuffix(trimmed, "[...diff truncated]")
}

// RecordNonGitEngineDiffWithStats 为非 Git 目录下的单条工具 DiffPath 变更记录可撤回快照。
func RecordNonGitEngineDiffWithStats(
	fcMgr *filechanges.Manager,
	sessionID, cwd, dataDir, diffPath, diffOld, diffNew string,
	lastAfterStatByPath map[string]*filechanges.FileIdentity,
) *llm.FileChangeRef {
	if fcMgr == nil || fcMgr.Store == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	rawPath := strings.TrimSpace(diffPath)
	if rawPath == "" || (diffOld == "" && diffNew == "") || diffOld == diffNew {
		return nil
	}
	canon := workspace.ExpandAndAbs(cwd, rawPath)
	if warn := validateEngineSnapshotPath(cwd, dataDir, rawPath, canon); warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	if warn := cmp.Or(validateDiffText(diffOld), validateDiffText(diffNew)); warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	statKey := cmp.Or(workspace.Canonical(canon), canon)
	var beforeStat *filechanges.FileIdentity
	var seenBefore bool
	if lastAfterStatByPath != nil {
		beforeStat, seenBefore = lastAfterStatByPath[statKey]
	}
	var beforePtr *string
	if diffOld != "" || (seenBefore && beforeStat != nil) {
		oldCopy := diffOld
		beforePtr = &oldCopy
	}
	if diffNew == "" {
		if _, err := os.Lstat(canon); os.IsNotExist(err) {
			ref := recordDeletedEngineFile(fcMgr, sessionID, cwd, canon, beforePtr, beforeStat)
			if ref != nil && len(ref.IDs) > 0 && lastAfterStatByPath != nil {
				lastAfterStatByPath[statKey] = nil
			}
			return ref
		}
	}
	if _, warn := readVerifiedDiskContent(canon, diffNew, true); warn != "" {
		return &llm.FileChangeRef{Warning: warn}
	}
	ref := fcMgr.RecordAfterToolWrite(sessionID, cwd, canon, beforePtr, beforeStat, diffNew, "")
	if ref != nil && len(ref.IDs) == 1 && lastAfterStatByPath != nil {
		if rec, err := fcMgr.Store.Load(sessionID, ref.IDs[0]); err == nil {
			lastAfterStatByPath[statKey] = rec.AfterStat
		}
	}
	return ref
}

func mergeFileChangeRefs(refs ...*llm.FileChangeRef) *llm.FileChangeRef {
	var ids, paths, warnings []string
	seenID, seenPath := map[string]bool{}, map[string]bool{}
	for _, r := range refs {
		if r == nil {
			continue
		}
		for _, id := range r.IDs {
			if id != "" && !seenID[id] {
				seenID[id] = true
				ids = append(ids, id)
			}
		}
		for _, p := range r.Paths {
			if p != "" && !seenPath[p] {
				seenPath[p] = true
				paths = append(paths, p)
			}
		}
		if w := strings.TrimSpace(r.Warning); w != "" {
			warnings = append(warnings, w)
		}
	}
	warn := joinUniqueWarnings(warnings)
	if len(ids) == 0 && warn == "" {
		return nil
	}
	return &llm.FileChangeRef{IDs: ids, Paths: paths, Warning: warn}
}

func joinUniqueWarnings(in []string) string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range in {
		for _, part := range strings.Split(raw, "；") {
			if p := strings.TrimSpace(part); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return strings.Join(out, "；")
}

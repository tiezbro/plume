// texts.go 提供 plume.worktree 删除风险提示与操作 Toast 的双语（zh-Hans/en）文案及字符串安全清洗函数。
package worktree

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/uischema"
)

type worktreeTexts struct {
	english             bool
	pluginName          string
	statusConflicted    string
	chipErrorBadge      string
	deleteNoteTitle     string
	deleteNoteClean     string
	toastConfigSaved    string
	toastConfigFailed   string
	toastCleanFailed    string
	toastRefreshFailed  string
	toastPickEnabled    string
	toastPickDisabled   string
	toastPickFailed     string
	toastMergeFailed    string
	toastMergeUpToDate  string
	toastSyncFailed     string
	toastSyncUpToDate   string
	toastSyncAborted    string
	toastRemoveSuccess  string
	toastRemoveFailed   string
	toastClearErrDone   string
	toastClearErrFailed string
	invalidKeepLimit    string
}

func textsForLocale(locale string) worktreeTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return worktreeTexts{
			english:             true,
			pluginName:          "Worktrees",
			statusConflicted:    "Conflicted",
			chipErrorBadge:      "Error",
			deleteNoteTitle:     "Unsaved Worktree Changes",
			deleteNoteClean:     "Worktree is clean",
			toastConfigSaved:    "Worktree settings saved",
			toastConfigFailed:   "Failed to save worktree settings",
			toastCleanFailed:    "Failed to clean idle worktrees",
			toastRefreshFailed:  "Failed to refresh worktree list",
			toastPickEnabled:    "New sessions will start in an isolated worktree",
			toastPickDisabled:   "New sessions will use the main project directory",
			toastPickFailed:     "Failed to update project worktree toggle",
			toastMergeFailed:    "Failed to merge worktree branch",
			toastMergeUpToDate:  "Base branch is already up to date",
			toastSyncFailed:     "Failed to sync worktree from base branch",
			toastSyncUpToDate:   "Worktree is already up to date",
			toastSyncAborted:    "Worktree sync aborted",
			toastRemoveSuccess:  "Worktree removed",
			toastRemoveFailed:   "Failed to remove worktree",
			toastClearErrDone:   "Worktree error cleared",
			toastClearErrFailed: "Failed to clear worktree error",
			invalidKeepLimit:    "Keep limit must be an integer between 1 and 100",
		}
	}
	return worktreeTexts{
		english:             false,
		pluginName:          "工作树",
		statusConflicted:    "冲突",
		chipErrorBadge:      "失败",
		deleteNoteTitle:     "工作树存在未保存改动",
		deleteNoteClean:     "工作树无未保存改动",
		toastConfigSaved:    "工作树配置已保存",
		toastConfigFailed:   "保存工作树配置失败",
		toastCleanFailed:    "清理闲置工作树失败",
		toastRefreshFailed:  "刷新工作树列表失败",
		toastPickEnabled:    "新对话将自动创建独立工作树",
		toastPickDisabled:   "新对话将使用项目主目录",
		toastPickFailed:     "更新项目工作树开关失败",
		toastMergeFailed:    "合并工作树分支失败",
		toastMergeUpToDate:  "基分支已是最新，无需合并",
		toastSyncFailed:     "从基分支同步工作树失败",
		toastSyncUpToDate:   "当前工作树已是最新",
		toastSyncAborted:    "已放弃工作树同步",
		toastRemoveSuccess:  "已移除工作树",
		toastRemoveFailed:   "移除工作树失败",
		toastClearErrDone:   "已清除工作树建树错误",
		toastClearErrFailed: "清除工作树错误失败",
		invalidKeepLimit:    "保留上限须为 1 到 100 之间的整数",
	}
}

func (t worktreeTexts) dirtyBadge(count int) string {
	if t.english {
		return fmt.Sprintf("Dirty (%d)", count)
	}
	return fmt.Sprintf("未提交 %d", count)
}

func (t worktreeTexts) unmergedLabel(count int) string {
	if t.english {
		return fmt.Sprintf("%d unmerged", count)
	}
	return fmt.Sprintf("%d 个未合并提交", count)
}

func (t worktreeTexts) deleteWarnTitle(branch string) string {
	b := strings.TrimSpace(branch)
	if t.english {
		if b == "" {
			return t.deleteNoteTitle
		}
		return fmt.Sprintf("Worktree %s has unsaved work", b)
	}
	if b == "" {
		return t.deleteNoteTitle
	}
	return fmt.Sprintf("工作树 %s 有未保存改动", b)
}

func (t worktreeTexts) deleteWarnDetail(branch string, uncommitted []string, unmerged int, conflicted bool) string {
	var parts []string
	if conflicted {
		if t.english {
			parts = append(parts, "Unresolved merge/sync conflicts remain.")
		} else {
			parts = append(parts, "存在未解决的同步冲突。")
		}
	}
	if len(uncommitted) > 0 {
		if t.english {
			parts = append(parts, fmt.Sprintf("%d uncommitted file(s): %s.", len(uncommitted), formatNamedFiles(uncommitted, true)))
		} else {
			parts = append(parts, fmt.Sprintf("%d 个未提交文件：%s。", len(uncommitted), formatNamedFiles(uncommitted, false)))
		}
	}
	if unmerged > 0 {
		if t.english {
			parts = append(parts, fmt.Sprintf("%d unmerged commit(s) on %s.", unmerged, firstNonEmpty(branch, "worktree")))
		} else {
			parts = append(parts, fmt.Sprintf("分支 %s 上有 %d 个未合并提交。", firstNonEmpty(branch, "worktree"), unmerged))
		}
	}
	if len(parts) == 0 {
		if t.english {
			return "Worktree directory has uncommitted changes."
		}
		return "工作树目录存在未提交改动。"
	}
	return strings.Join(parts, " ")
}

func (t worktreeTexts) toastCleanResult(cleaned, skippedDirty, skippedActive int) string {
	if t.english {
		if cleaned == 0 {
			return fmt.Sprintf("No idle worktrees cleaned (skipped %d dirty, %d active)", skippedDirty, skippedActive)
		}
		return fmt.Sprintf("Cleaned %d idle worktree(s)", cleaned)
	}
	if cleaned == 0 {
		return fmt.Sprintf("没有可清理的闲置工作树（跳过 %d 个脏树、%d 个活跃会话）", skippedDirty, skippedActive)
	}
	return fmt.Sprintf("已清理 %d 个闲置工作树目录", cleaned)
}

func (t worktreeTexts) toastMerged(commits int, base string) string {
	b := firstNonEmpty(base, "main")
	n := max(commits, 1)
	if t.english {
		return fmt.Sprintf("Merged %d commit(s) into %s", n, b)
	}
	return fmt.Sprintf("已将 %d 个提交合并到 %s", n, b)
}

func (t worktreeTexts) toastMergeConflict(base string, files []string) string {
	b := firstNonEmpty(base, "main")
	names := formatNamedFiles(files, t.english)
	if t.english {
		return fmt.Sprintf("Merge into %s conflicted: %s", b, names)
	}
	return fmt.Sprintf("合并到 %s 发生冲突：%s", b, names)
}

func (t worktreeTexts) toastMergeElsewhere(base, path string) string {
	b := firstNonEmpty(base, "main")
	p := strings.TrimSpace(path)
	if t.english {
		return fmt.Sprintf("Cannot merge: %s is checked out in %s", b, p)
	}
	return fmt.Sprintf("无法合并：%s 当前已在 %s 中检出", b, p)
}

func (t worktreeTexts) toastSynced(commits int, base string) string {
	b := firstNonEmpty(base, "main")
	n := max(commits, 1)
	if t.english {
		return fmt.Sprintf("Synced %d commit(s) from %s", n, b)
	}
	return fmt.Sprintf("已从 %s 同步 %d 个提交", b, n)
}

func (t worktreeTexts) toastSyncConflict(base string, files []string) string {
	b := firstNonEmpty(base, "main")
	names := formatNamedFiles(files, t.english)
	if t.english {
		return fmt.Sprintf("Sync from %s has conflicts: %s", b, names)
	}
	return fmt.Sprintf("从 %s 同步产生冲突：%s", b, names)
}

func (t worktreeTexts) toastUncommittedWarn(count int) string {
	n := max(count, 1)
	if t.english {
		return fmt.Sprintf("%d uncommitted change(s) must be committed or stashed first", n)
	}
	return fmt.Sprintf("存在 %d 处未提交改动，请先提交或暂存", n)
}

func formatNamedFiles(files []string, english bool) string {
	if len(files) == 0 {
		return ""
	}
	if len(files) <= maxNamedFilesDisplay {
		return strings.Join(files, ", ")
	}
	head := strings.Join(files[:maxNamedFilesDisplay], ", ")
	rest := len(files) - maxNamedFilesDisplay
	if english {
		return fmt.Sprintf("%s +%d more", head, rest)
	}
	return fmt.Sprintf("%s 等另外 %d 个文件", head, rest)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func sanitizeSingleLine(s string, maxRunes int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	prevSpace := true
	count := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			if !prevSpace && count < maxRunes {
				b.WriteByte(' ')
				prevSpace = true
				count++
			}
			continue
		}
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		prevSpace = false
		count++
	}
	return strings.TrimSpace(b.String())
}

func sanitizeLabel(s, fallback string) string {
	clean := sanitizeSingleLine(s, uischema.MaxLabelRunes)
	if clean != "" {
		return clean
	}
	fb := sanitizeSingleLine(fallback, uischema.MaxLabelRunes)
	if fb != "" {
		return fb
	}
	return "worktree"
}

func sanitizeTooltip(s string) string {
	return sanitizeSingleLine(s, uischema.MaxTooltipRunes)
}

func sanitizeText(s string, maxRunes int) string {
	if maxRunes <= 0 || maxRunes > uischema.MaxTextRunes {
		maxRunes = uischema.MaxTextRunes
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			continue
		}
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func sessionScopedSurfaceID(sessionID, slotID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || strings.ContainsAny(sid, " \t\r\n") {
		return "", false
	}
	scoped := "session:" + sid + ":" + slotID
	if len(scoped) > maxOpaqueSurfaceLen {
		return "", false
	}
	for _, r := range scoped {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return scoped, true
}

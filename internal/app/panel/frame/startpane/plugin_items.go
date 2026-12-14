// plugin_items.go 实现基于通用 StartPaneItem 声明式摘要的分区映射、安全相对路径解析与点击路由（零 PluginID 硬编码）。
package startpane

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
)

func mergePluginStartPaneItems(
	a *state.App,
	sections []SectionSnapshot,
	sid, cwd, scratchRoot string,
	cb CollectCallbacks,
) []SectionSnapshot {
	entries := collectStartPaneEntries(a, sid, cb)
	if len(entries) == 0 {
		return sections
	}

	idxByID := make(map[SectionID]int, len(sections))
	for i, sec := range sections {
		idxByID[sec.ID] = i
	}
	subSeen := collectExistingSubagentIDs(sections, idxByID)
	sideSeen, hasHostSideItems := collectExistingSideChatIDs(sections, idxByID)

	for _, raw := range entries {
		entry := raw
		secID := sectionIDForStartPaneKind(entry.Kind)
		idx, ok := idxByID[secID]
		if !ok {
			continue
		}
		if isDuplicateMergedStartPaneEntry(entry, secID, sid, subSeen, sideSeen, hasHostSideItems) {
			continue
		}
		item := buildPluginStartPaneSectionItem(a, entry, secID, sid, cwd, scratchRoot, cb)
		prevLen := len(sections[idx].Items)
		sections[idx].Items = append(sections[idx].Items, item)
		if sections[idx].TotalCount <= prevLen {
			sections[idx].TotalCount = len(sections[idx].Items)
		} else {
			sections[idx].TotalCount++
		}
	}
	return sections
}

func collectExistingSubagentIDs(sections []SectionSnapshot, idxByID map[SectionID]int) map[string]struct{} {
	seen := map[string]struct{}{}
	idx, ok := idxByID[SectionSubagents]
	if !ok {
		return seen
	}
	for _, it := range sections[idx].Items {
		if id, cut := strings.CutPrefix(it.Key, "sub-sess-"); cut && id != "" {
			seen[normalizeDedupToken(id)] = struct{}{}
			continue
		}
		if id, cut := strings.CutPrefix(it.Key, "sub-"); cut && id != "" {
			seen[normalizeDedupToken(id)] = struct{}{}
		}
	}
	return seen
}

func collectExistingSideChatIDs(sections []SectionSnapshot, idxByID map[SectionID]int) (map[string]struct{}, bool) {
	seen := map[string]struct{}{}
	idx, ok := idxByID[SectionSideQuestions]
	if !ok {
		return seen, false
	}
	for _, it := range sections[idx].Items {
		if id, cut := strings.CutPrefix(it.Key, "side-"); cut && id != "" {
			seen[normalizeDedupToken(id)] = struct{}{}
		}
	}
	return seen, len(seen) > 0
}

func isDuplicateMergedStartPaneEntry(
	entry pluginsurface.StartPaneEntry,
	secID SectionID,
	currentSID string,
	subSeen, sideSeen map[string]struct{},
	hasHostSideItems bool,
) bool {
	switch secID {
	case SectionSubagents:
		cands := subagentEntryDedupTokens(entry, currentSID)
		for _, tok := range cands {
			if _, dup := subSeen[tok]; dup {
				return true
			}
		}
		for _, tok := range cands {
			subSeen[tok] = struct{}{}
		}
	case SectionSideQuestions:
		// 宿主已从会话索引展开全部 side-chat 子会话时，跳过内置插件的汇总占位卡防止重复。
		if hasHostSideItems && entry.Owner == "plume.side-chat" && strings.TrimSpace(entry.ID) == "side-chat-start" {
			return true
		}
		cands := sideChatEntryDedupTokens(entry, currentSID)
		for _, tok := range cands {
			if _, dup := sideSeen[tok]; dup {
				return true
			}
		}
		for _, tok := range cands {
			sideSeen[tok] = struct{}{}
		}
	}
	return false
}

func subagentEntryDedupTokens(entry pluginsurface.StartPaneEntry, currentSID string) []string {
	var out []string
	add := func(raw string) {
		if tok := normalizeDedupToken(raw); tok != "" {
			out = append(out, tok)
		}
	}
	if id := strings.TrimSpace(entry.ID); id != "" {
		add(id)
		for _, pfx := range []string{"sub_", "sub-", "sub-sess-", "sub_sess_"} {
			if stripped, ok := strings.CutPrefix(id, pfx); ok {
				add(stripped)
			}
		}
	}
	if act := strings.TrimSpace(entry.ActionID); act != "" {
		if stripped, ok := strings.CutPrefix(act, "select_"); ok {
			add(stripped)
		}
	}
	if tsid := strings.TrimSpace(entry.TargetSessionID); tsid != "" && tsid != strings.TrimSpace(currentSID) {
		add(tsid)
	}
	return out
}

func sideChatEntryDedupTokens(entry pluginsurface.StartPaneEntry, currentSID string) []string {
	var out []string
	add := func(raw string) {
		if tok := normalizeDedupToken(raw); tok != "" {
			out = append(out, tok)
		}
	}
	if tsid := strings.TrimSpace(entry.TargetSessionID); tsid != "" && tsid != strings.TrimSpace(currentSID) {
		add(tsid)
	}
	if id := strings.TrimSpace(entry.ID); id != "" {
		add(id)
		for _, pfx := range []string{"side-", "side_"} {
			if stripped, ok := strings.CutPrefix(id, pfx); ok {
				add(stripped)
			}
		}
	}
	return out
}

func normalizeDedupToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	return strings.NewReplacer("-", "", "_", "").Replace(s)
}

func extractSubagentTaskID(entry pluginsurface.StartPaneEntry) string {
	if act := strings.TrimSpace(entry.ActionID); act != "" {
		if tid, ok := strings.CutPrefix(act, "select_"); ok && strings.TrimSpace(tid) != "" {
			return strings.TrimSpace(tid)
		}
	}
	if id := strings.TrimSpace(entry.ID); id != "" {
		for _, pfx := range []string{"sub_", "sub-"} {
			if tid, ok := strings.CutPrefix(id, pfx); ok && strings.TrimSpace(tid) != "" {
				return strings.TrimSpace(tid)
			}
		}
	}
	return ""
}

func collectStartPaneEntries(a *state.App, sid string, cb CollectCallbacks) []pluginsurface.StartPaneEntry {
	var fromState []pluginsurface.StartPaneEntry
	if a != nil && a.PluginSurfaces != nil {
		fromState = a.PluginSurfaces.StartPaneItems(sid)
	}
	if len(fromState) == 0 && len(cb.PluginStartItems) == 0 {
		return nil
	}
	if len(cb.PluginStartItems) == 0 {
		return fromState
	}
	if len(fromState) == 0 {
		return cb.PluginStartItems
	}
	seen := make(map[string]struct{}, len(fromState)+len(cb.PluginStartItems))
	out := make([]pluginsurface.StartPaneEntry, 0, len(fromState)+len(cb.PluginStartItems))
	add := func(e pluginsurface.StartPaneEntry) {
		key := e.Owner + "\x00" + e.DocumentID + "\x00" + e.ID
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	for _, e := range fromState {
		add(e)
	}
	for _, e := range cb.PluginStartItems {
		add(e)
	}
	return out
}

func sectionIDForStartPaneKind(kind string) SectionID {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "pr", "pull_request":
		return SectionPullRequests
	case "subagent", "task":
		return SectionSubagents
	case "side_chat":
		return SectionSideQuestions
	case "document", "review":
		return SectionDocuments
	case "link":
		return SectionLinks
	default:
		return SectionArtifacts
	}
}

func mapStartPaneItemTone(tone pluginsurface.SessionMarkTone) ItemTone {
	switch tone {
	case pluginsurface.ToneInfo:
		return ToneAccent
	case pluginsurface.ToneSuccess:
		return ToneOK
	case pluginsurface.ToneWarning:
		return ToneWarn
	case pluginsurface.ToneDanger:
		return ToneDanger
	default:
		return ToneNeutral
	}
}

func resolveStartPaneIcon(name string, secID SectionID) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "search":
		return icons.Search
	case "file-search", "review":
		return icons.FileSearch
	case "file", "file-text", "document":
		return icons.FileText
	case "git-pull-request", "pr":
		return icons.GitPullRequest
	case "bot":
		return icons.Bot
	case "messages-square", "chat":
		return icons.MessagesSquare
	case "globe", "link":
		return icons.Globe
	case "sparkles":
		return icons.Sparkles
	case "terminal":
		return icons.SquareTerminal
	case "image":
		return icons.FileImage
	case "eye":
		return icons.Eye
	case "check", "check-circle":
		return icons.CheckCircle
	case "list-checks":
		return icons.ListChecks
	}
	for _, spec := range SectionCatalog {
		if spec.ID == secID && spec.Icon != nil {
			return spec.Icon
		}
	}
	return icons.Sparkles
}

func buildPluginStartPaneSectionItem(
	a *state.App,
	entry pluginsurface.StartPaneEntry,
	secID SectionID,
	currentSID, cwd, scratchRoot string,
	cb CollectCallbacks,
) SectionItem {
	title := cmp.Or(strings.TrimSpace(entry.Title), strings.TrimSpace(entry.ID))
	subtitle := strings.TrimSpace(entry.Subtitle)
	if subtitle == "" && strings.TrimSpace(entry.TargetPath) != "" {
		subtitle = strings.TrimSpace(entry.TargetPath)
	}
	tooltip := cmp.Or(strings.TrimSpace(entry.Subtitle), strings.TrimSpace(entry.TargetPath), title)
	searchText := strings.TrimSpace(strings.Join([]string{
		title,
		entry.Subtitle,
		entry.Badge,
		entry.TargetPath,
		entry.Kind,
		entry.Owner,
	}, " "))

	return SectionItem{
		Key:        "plugin-sp-" + entry.Owner + "-" + entry.ID,
		Title:      title,
		Subtitle:   subtitle,
		Trailing:   strings.TrimSpace(entry.Badge),
		Tooltip:    tooltip,
		SearchText: searchText,
		Icon:       resolveStartPaneIcon(entry.Icon, secID),
		Tone:       mapStartPaneItemTone(entry.Tone),
		OnClick: func() {
			routeStartPaneEntryClick(a, entry, currentSID, cwd, scratchRoot, cb)
		},
	}
}

func routeStartPaneEntryClick(
	a *state.App,
	entry pluginsurface.StartPaneEntry,
	currentSID, cwd, scratchRoot string,
	cb CollectCallbacks,
) {
	actionID := strings.TrimSpace(entry.ActionID)
	if relPath := strings.TrimSpace(entry.TargetPath); relPath != "" {
		if !isSafeRelativeStartPath(relPath) {
			return
		}
		if cb.OpenFilePreview != nil {
			resolved, blocked := resolveSafeStartPaneTargetPath(relPath, entry.Kind, cwd, scratchRoot)
			if blocked {
				return
			}
			if resolved != "" {
				cb.OpenFilePreview(resolved)
				return
			}
		}
	}
	kindLower := strings.ToLower(strings.TrimSpace(entry.Kind))
	targetSID := strings.TrimSpace(entry.TargetSessionID)
	curSID := strings.TrimSpace(currentSID)
	if kindLower == "side_chat" && targetSID != "" && targetSID != curSID && cb.OpenSideChatSession != nil {
		// 侧聊条目携带子会话 ID 时必须打开右侧侧聊面板并定位该 sideSessionId，绝不劫持主对话区。
		cb.OpenSideChatSession(curSID, targetSID)
		return
	}
	if (kindLower == "subagent" || kindLower == "task") && (targetSID == "" || targetSID == curSID) && cb.OpenSubagentTask != nil {
		if tid := extractSubagentTaskID(entry); tid != "" {
			cb.OpenSubagentTask(curSID, tid)
			return
		}
	}
	if targetSID != "" && cb.OpenSession != nil {
		// 当条目仅将 SessionID 用于当前会话作用域隔离且声明了专属 ActionID 时，让渡给插件动作而非重复打开当前会话。
		if actionID == "" || targetSID != curSID {
			cb.OpenSession(targetSID)
			return
		}
	}
	if slotID := strings.TrimSpace(entry.TargetSlotID); slotID != "" && cb.OpenPluginSlot != nil {
		cb.OpenPluginSlot(strings.TrimSpace(entry.Owner), slotID)
		return
	}
	if actionID != "" {
		if cb.TriggerStartPaneItem != nil {
			// 点击动作派发失败由外层回调/诊断通道处理，不阻断页面交互。
			_ = cb.TriggerStartPaneItem(entry)
		} else if a != nil && a.PluginSurfaces != nil {
			// 旧代际或旧修订触发被 TriggerStartPaneItem 静默拒绝，避免误派发过期快照。
			_ = a.PluginSurfaces.TriggerStartPaneItem(entry)
		}
	}
}

func resolveSafeStartPaneTargetPath(relPath, kind, cwd, scratchRoot string) (string, bool) {
	if !isSafeRelativeStartPath(relPath) {
		return "", true
	}
	joinWithin := func(base string) string {
		base = strings.TrimSpace(base)
		if base == "" {
			return ""
		}
		cleanBase := filepath.Clean(base)
		joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(relPath)))
		if !relPathWithinRoot(cleanBase, joined) {
			return ""
		}
		return joined
	}

	scratchCand := joinWithin(scratchRoot)
	cwdCand := joinWithin(cwd)
	// 先对全部候选做软链/祖先软链/悬空软链校验，任一候选逃逸根外即拦截且禁止回落其他路由分支。
	if scratchCand != "" && !isStartPanePathWithinRoot(scratchCand, scratchRoot) {
		return "", true
	}
	if cwdCand != "" && !isStartPanePathWithinRoot(cwdCand, cwd) {
		return "", true
	}
	if scratchCand != "" {
		if _, err := os.Stat(scratchCand); err == nil {
			return scratchCand, false
		}
	}
	if cwdCand != "" {
		if _, err := os.Stat(cwdCand); err == nil {
			return cwdCand, false
		}
	}
	if strings.EqualFold(strings.TrimSpace(kind), "review") && scratchCand != "" {
		return scratchCand, false
	}
	if cwdCand != "" {
		return cwdCand, false
	}
	return scratchCand, false
}

func isStartPanePathWithinRoot(target, base string) bool {
	base = strings.TrimSpace(base)
	if base == "" {
		return false
	}
	realBase, err := resolveStartPaneSymlinkStrict(base)
	if err != nil {
		return false
	}
	realTarget, err := resolveStartPaneSymlinkStrict(target)
	if err != nil {
		return false
	}
	return relPathWithinRoot(realBase, realTarget)
}

func relPathWithinRoot(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func resolveStartPaneSymlinkStrict(p string) (string, error) {
	cur := filepath.Clean(p)
	if !filepath.IsAbs(cur) {
		abs, err := filepath.Abs(cur)
		if err != nil {
			return "", err
		}
		cur = filepath.Clean(abs)
	}
	const maxSymlinkHops = 40
	for hops := 0; hops <= maxSymlinkHops; hops++ {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(resolved), nil
		}
		expanded, didExpand, err := expandStartPaneFirstSymlink(cur)
		if err != nil {
			return "", err
		}
		if !didExpand {
			return cur, nil
		}
		cur = expanded
	}
	return "", errors.New("symlink loop detected")
}

func expandStartPaneFirstSymlink(absClean string) (string, bool, error) {
	vol := filepath.VolumeName(absClean)
	sep := string(filepath.Separator)
	trimmed := strings.TrimPrefix(strings.TrimPrefix(absClean, vol), sep)
	if trimmed == "" {
		return absClean, false, nil
	}
	parts := strings.Split(trimmed, sep)
	cur := vol + sep
	for i, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return absClean, false, nil
			}
			return "", false, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		linkTarget, err := os.Readlink(cur)
		if err != nil {
			return "", false, err
		}
		resolved := filepath.Clean(linkTarget)
		if !filepath.IsAbs(linkTarget) {
			resolved = filepath.Clean(filepath.Join(filepath.Dir(cur), linkTarget))
		}
		if i+1 < len(parts) {
			resolved = filepath.Clean(filepath.Join(append([]string{resolved}, parts[i+1:]...)...))
		}
		return resolved, true, nil
	}
	return absClean, false, nil
}

func isSafeRelativeStartPath(p string) bool {
	if len(p) == 0 || len(p) > 256 || !utf8.ValidString(p) {
		return false
	}
	if p[0] == '/' || p[len(p)-1] == '/' || strings.ContainsAny(p, `\:`) {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

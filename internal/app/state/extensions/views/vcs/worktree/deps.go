// deps.go 定义工作树原生视图对外依赖契约 Deps、RPC 常量、事件载荷解码及无状态文本/错误映射辅助函数。
package worktree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

// Deps 定义工作树原生视图所需的受控宿主能力回调（仅暴露最小动作边界，不透传后端或全局状态对象）。
type Deps struct {
	// Reveal 在系统文件管理器中定位指定会话关联的受管工作树工作目录（芯片优先打开 CWD）。
	Reveal func(sessionID string) error
	// RevealRoot 在系统文件管理器中定位工作树根目录（设置页列表优先打开 Root，缺失时回退 Reveal）。
	RevealRoot func(sessionID string) error
	// NotifyError 将设置页等无页顶内联横幅区域的错误消息经宿主 Toast 提示给用户。
	NotifyError func(msg string)
	// UIFontSize 读取宿主当前正文基准字号，未配置时回退 theme.FontTitle。
	UIFontSize func() float32
	// ApplyDiffComments 将冲突解决提示或 Diff 评论回填至目标会话的输入草稿（目标与权限由宿主回调校验）。
	ApplyDiffComments func(sessionID, text string) error
	// PickRootDir 打开系统目录选择器供用户选择工作树存放目录，并在 UI 线程回调结果。
	PickRootDir func(done func(string, error))
	// ArchiveSession 将已完成合并的指定会话归档。
	ArchiveSession func(sessionID string) error
}

const (
	rpcWorktreeStatus         = "worktree.status"
	rpcWorktreeList           = "worktree.list"
	rpcWorktreeGetConfig      = "worktree.get_config"
	rpcWorktreeSaveConfig     = "worktree.save_config"
	rpcWorktreeSetProjectPick = "worktree.set_project_pick"
	rpcWorktreeSync           = "worktree.sync"
	rpcWorktreeAbortSync      = "worktree.abort_sync"
	rpcWorktreeMerge          = "worktree.merge"
	rpcWorktreeRemove         = "worktree.remove"
	rpcWorktreeClean          = "worktree.clean"
	rpcWorktreeClearError     = "worktree.clear_error"

	eventWorktreeChanged = "worktree.changed"

	// namedConflictFiles 对齐旧版 NAMED_FILES：优先点名 4 个冲突文件，超出部分汇总计数。
	namedConflictFiles = 4
	defaultKeepLimit   = 15
	minKeepLimit       = 1
	maxKeepLimit       = 100
)

type worktreeChangedEvent struct {
	SessionID string `json:"sessionId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Running   *bool  `json:"running,omitempty"`
	Archived  *bool  `json:"archived,omitempty"`
}

func wtLocFn(fn func(locales.Messages) string) func() string {
	return func() string {
		return fn(locales.In(locales.ActiveLocale()))
	}
}

func wtLocNow() locales.Messages {
	return locales.In(ui.Untrack(locales.ActiveLocale))
}

func buildSlotKey(v pluginsurface.View, fallback string) string {
	pane := strings.TrimSpace(v.PaneID)
	surf := strings.TrimSpace(v.SurfaceID)
	sid := strings.TrimSpace(v.SessionID)
	switch {
	case pane != "" && surf != "":
		return pane + ":" + surf
	case surf != "":
		return surf
	case pane != "" && sid != "":
		return pane + ":" + sid
	case sid != "":
		return sid
	default:
		return fallback
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func marshalArgs(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func decodeJSON[T any](raw json.RawMessage) (T, error) {
	var out T
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return out, err
	}
	return out, nil
}

func decodeChangedEvent(raw json.RawMessage) (worktreeChangedEvent, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return worktreeChangedEvent{}, true
	}
	var ev worktreeChangedEvent
	if err := json.Unmarshal(trimmed, &ev); err != nil {
		return worktreeChangedEvent{}, false
	}
	ev.SessionID = strings.TrimSpace(ev.SessionID)
	ev.ProjectID = strings.TrimSpace(ev.ProjectID)
	return ev, true
}

func formatNamedFiles(list []string, m locales.Messages) string {
	if len(list) <= namedConflictFiles {
		return strings.Join(list, ", ")
	}
	head := strings.Join(list[:namedConflictFiles], ", ")
	return head + " " + m.WtMenuMoreFiles(len(list)-namedConflictFiles)
}

func revealMenuLabel(m locales.Messages) string {
	switch runtime.GOOS {
	case "darwin":
		return m.WtMenuReveal()
	case "windows":
		return m.WtMenuRevealExplorer()
	default:
		return m.WtMenuRevealOther()
	}
}

func baseNameFromPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimRight(trimmed, "/\\")
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndexAny(trimmed, "/\\")
	if idx < 0 || idx >= len(trimmed)-1 {
		return trimmed
	}
	return trimmed[idx+1:]
}

func projectDisplayName(projectName, projectID, repoRoot string) string {
	if name := strings.TrimSpace(projectName); name != "" {
		return name
	}
	if base := baseNameFromPath(repoRoot); base != "" {
		return base
	}
	if pid := strings.TrimSpace(projectID); pid != "" {
		return fmt.Sprintf("Project %s", pid)
	}
	return ""
}

func formatWorktreeRefusal(m locales.Messages, err error, base, elsewherePath string) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	var perr *pluginapi.Error
	if errors.As(err, &perr) && strings.TrimSpace(perr.Message) != "" {
		msg = strings.TrimSpace(perr.Message)
	}
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "session is currently running"):
		return m.WtRefusedRunning()
	case strings.Contains(lower, "worktree is not checked out"):
		return m.WtRefusedGone()
	case strings.Contains(lower, "base branch does not exist"):
		return m.WtRefusedNoBase()
	case strings.Contains(lower, "unresolved sync conflicts"):
		return m.WtWhyConflicts()
	case strings.Contains(lower, "main repository has a merge in progress"):
		return m.WtRefusedBusy()
	case strings.Contains(lower, "checked out in another worktree"):
		path := strings.TrimSpace(elsewherePath)
		if path == "" {
			path = parseRefusalSuffix(msg, "checked out in another worktree")
		}
		if path != "" {
			return m.WtRefusedElsewhere(base, path)
		}
		return m.WtRefusedFailed(msg)
	case strings.Contains(lower, "merge conflict"):
		if files := parseConflictFilesFromMsg(msg); len(files) > 0 {
			return m.WtNoteMergeConflict(formatNamedFiles(files, m), base)
		}
		return m.WtRefusedFailed(msg)
	case strings.Contains(lower, "worktree has uncommitted changes"):
		return m.WtWhyUncommitted(parseUncommittedCountFromMsg(msg))
	default:
		return m.WtRefusedFailed(msg)
	}
}

func parseUncommittedCountFromMsg(msg string) int {
	lower := strings.ToLower(msg)
	if idx := strings.LastIndex(lower, " uncommitted"); idx > 0 {
		prefix := strings.TrimSpace(msg[:idx])
		if open := strings.LastIndex(prefix, "("); open >= 0 {
			if n, err := strconv.Atoi(strings.TrimSpace(prefix[open+1:])); err == nil && n > 0 {
				return n
			}
		}
	}
	return 1
}

func parseRefusalSuffix(msg, marker string) string {
	lower := strings.ToLower(msg)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	rest := msg[idx+len(marker):]
	if colon := strings.Index(rest, ":"); colon >= 0 {
		return strings.TrimSpace(rest[colon+1:])
	}
	return ""
}

func parseConflictFilesFromMsg(msg string) []string {
	tail := parseRefusalSuffix(msg, "merge conflict")
	if tail == "" {
		return nil
	}
	parts := strings.Split(tail, ",")
	files := make([]string, 0, len(parts))
	for _, p := range parts {
		if f := strings.TrimSpace(p); f != "" {
			files = append(files, f)
		}
	}
	return files
}

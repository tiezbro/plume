// deps.go 定义工作树原生视图对外依赖契约 Deps、RPC 常量、事件载荷解码及无状态文本/错误映射辅助函数。
package worktree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

// Deps 定义工作树原生视图所需的受控宿主能力回调（仅暴露最小动作边界，不透传后端或全局状态对象）。
type Deps struct {
	// Reveal 在系统文件管理器中定位指定会话关联的受管工作树目录。
	Reveal func(sessionID string) error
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

func projectDisplayName(projectID, repoRoot string) string {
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
		return m.WtRefusedElsewhere(base, elsewherePath)
	case strings.Contains(lower, "worktree has uncommitted changes"):
		return m.WtWhyUncommitted(1)
	default:
		return m.WtRefusedFailed(msg)
	}
}

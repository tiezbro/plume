// types.go 定义记忆管理页与命令诊断片段的数据模型、可注入图标槽位、宿主契约与本地化格式化辅助。
package memory

import (
	"time"

	"github.com/egoist/mygo/ui"

	corememory "plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// ProjectChoice 描述可供记忆管理页切换查看的项目工作区。
type ProjectChoice struct {
	ID       string
	Name     string
	RootPath string
}

// ClearKind 标识等待二次确认的清空/删除记忆目标类型。
type ClearKind uint8

const (
	ClearKindNone ClearKind = iota
	ClearKindUserAll
	ClearKindLearned
	ClearKindSummary
	ClearKindProjectAll
)

// ClearTarget 描述待清空/删除指定记忆文件的确认载荷。
type ClearTarget struct {
	Kind        ClearKind
	Title       string
	Detail      string
	Workspace   string
	ConfirmText string
}

// PreviewFile 描述当前在只读查看弹窗中展示的记忆文件快照。
type PreviewFile struct {
	Kind           string // "user" | "learned" | "summary"
	Title          string
	Badge          string
	Path           string
	Content        string
	LastPromptedAt int64
}

// Icons 允许总装层覆写记忆管理页与命令诊断区块图标；未提供时自动回退 internal/ui/tokens/icons。
type Icons struct {
	Brain        *ui.SVG
	Book         *ui.SVG
	FileText     *ui.SVG
	Folder       *ui.SVG
	FolderOpen   *ui.SVG
	GitBranch    *ui.SVG
	Clock        *ui.SVG
	Eye          *ui.SVG
	Trash        *ui.SVG
	Plus         *ui.SVG
	Refresh      *ui.SVG
	Alert        *ui.SVG
	Info         *ui.SVG
	Terminal     *ui.SVG
	ExternalLink *ui.SVG
	Lock         *ui.SVG
	ChevronDown  *ui.SVG
}

// Resolve 补齐默认图标。
func (ic Icons) Resolve() Icons {
	pick := func(cur, fallback *ui.SVG) *ui.SVG {
		if cur != nil {
			return cur
		}
		return fallback
	}
	return Icons{
		Brain:        pick(ic.Brain, icons.Brain),
		Book:         pick(ic.Book, icons.BookOpen),
		FileText:     pick(ic.FileText, icons.FileText),
		Folder:       pick(ic.Folder, icons.Folder),
		FolderOpen:   pick(ic.FolderOpen, icons.FolderOpen),
		GitBranch:    pick(ic.GitBranch, icons.GitBranch),
		Clock:        pick(ic.Clock, icons.Clock),
		Eye:          pick(ic.Eye, icons.Eye),
		Trash:        pick(ic.Trash, icons.Trash2),
		Plus:         pick(ic.Plus, icons.Plus),
		Refresh:      pick(ic.Refresh, icons.RefreshCw),
		Alert:        pick(ic.Alert, icons.CircleAlert),
		Info:         pick(ic.Info, icons.Info),
		Terminal:     pick(ic.Terminal, icons.SquareTerminal),
		ExternalLink: pick(ic.ExternalLink, icons.ExternalLink),
		Lock:         pick(ic.Lock, icons.Lock),
		ChevronDown:  pick(ic.ChevronDown, icons.ChevronDown),
	}
}

// Host 注入记忆存储、项目工作区与外部动作回调（零 *state.App 耦合）。
type Host struct {
	Store                       *corememory.Store
	WorkspaceDir                string
	Projects                    []ProjectChoice
	Reduced                     bool
	AutoSummarizeDisabledReason string
	Icons                       Icons
	OnOpenPath                  func(path string)
	OnSettingsChanged           func(cfg corememory.Settings)
	OnChanged                   func()
	// RunAsync 将耗时的磁盘清空动作放到后台协程执行，再把结果回流主线程调用 onDone；未注入时同步执行以兼容无头测试。
	RunAsync func(work func() error, onDone func(error))
}

// CommandDiagnosticsHost 注入命令增强只读诊断片段所需的数据源、缓存 TTL 与可选目录打开回调。
type CommandDiagnosticsHost struct {
	Manager      *skills.CommandManager
	Result       *skills.CommandLoadResult
	AppDataDir   string
	WorkspaceDir func() string // 响应式工作区路径读取器，监听切换自动重扫
	ClaudeHome   string
	CacheTTL     time.Duration
	Icons        Icons
	OnOpenDir    func(dir string)
	OnScan       func()
}

func clearProjectDetailText(learnedCount int, hasSummary bool) string {
	if hasSummary {
		return locales.MemClearProjectDetailWithSummary(learnedCount)
	}
	return locales.MemClearProjectDetailNoSummary(learnedCount)
}

// types.go 定义网页搜索与索引库设置页的数据模型、可注入图标槽位、宿主契约与本地化聚合辅助。
package searchindex

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	corelsp "plume/internal/core/agent/runtime/lsp"
	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/core/commands/symbols"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// ProjectChoice 描述可供索引库页切换的工作区项目。
type ProjectChoice struct {
	ID       string
	Name     string
	RootPath string
}

// LSPProbeStatus 描述单个语言大类的 LSP 服务器本地探测结果与安装指引。
type LSPProbeStatus struct {
	Language    corelsp.Language
	DisplayName string
	Found       bool
	ServerName  string
	BinaryPath  string
	RunningPID  int
	InstallHint string
}

// Icons 允许总装层覆写网页搜索与索引库页面使用的图标；未指定时自动回退至 internal/ui/tokens/icons。
type Icons struct {
	Globe        *ui.SVG
	Search       *ui.SVG
	Code         *ui.SVG
	Database     *ui.SVG
	Refresh      *ui.SVG
	Lock         *ui.SVG
	Check        *ui.SVG
	CheckBold    *ui.SVG
	Alert        *ui.SVG
	Info         *ui.SVG
	Trash        *ui.SVG
	ExternalLink *ui.SVG
	Folder       *ui.SVG
	Eye          *ui.SVG
	EyeOff       *ui.SVG
	ChevronDown  *ui.SVG
	ChevronUp    *ui.SVG
	Close        *ui.SVG
	Copy         *ui.SVG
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
		Globe:        pick(ic.Globe, icons.Globe),
		Search:       pick(ic.Search, icons.Search),
		Code:         pick(ic.Code, icons.Code2),
		Database:     pick(ic.Database, icons.Database),
		Refresh:      pick(ic.Refresh, icons.RefreshCw),
		Lock:         pick(ic.Lock, icons.Lock),
		Check:        pick(ic.Check, icons.CheckCircle),
		CheckBold:    pick(ic.CheckBold, icons.CheckBold),
		Alert:        pick(ic.Alert, icons.CircleAlert),
		Info:         pick(ic.Info, icons.Info),
		Trash:        pick(ic.Trash, icons.Trash2),
		ExternalLink: pick(ic.ExternalLink, icons.ExternalLink),
		Folder:       pick(ic.Folder, icons.Folder),
		Eye:          pick(ic.Eye, icons.Eye),
		EyeOff:       pick(ic.EyeOff, icons.EyeOff),
		ChevronDown:  pick(ic.ChevronDown, icons.ChevronDown),
		ChevronUp:    pick(ic.ChevronUp, icons.ChevronUp),
		Close:        pick(ic.Close, icons.Close),
		Copy:         pick(ic.Copy, icons.Copy),
	}
}

// WebSearchHost 注入网页搜索设置页的加密存储、外部链接回调与变更通知。
type WebSearchHost struct {
	Store     *websearch.SettingsStore
	Reduced   bool
	Icons     Icons
	OnOpenURL func(url string)
	OnChanged func(view websearch.SettingsView)
}

// IndexHost 注入符号索引器、工作区列表、试搜/重建覆盖回调、LSP 探测配置与可选异步主线程回调。
type IndexHost struct {
	Indexer             *symbols.Indexer
	WorkspaceRoot       string
	Projects            []ProjectChoice
	Reduced             bool
	Icons               Icons
	LifeCtx             context.Context
	Update              func(fn func())
	RunAsync            func(fn func())
	QuerySymbols        func(ctx context.Context, workspaceRoot string, opts symbols.QueryOptions) (symbols.SearchResult, error)
	OnRebuildIndex      func(ctx context.Context, workspaceRoot string) (symbols.IndexStats, error)
	OnOpenFileAtLine    func(filePath string, line int)
	OnCopyTextWithToast func(text, toastMsg string)
	ProbeLSP            func(workspaceRoot string) []LSPProbeStatus
	LSPOverrides        map[corelsp.Language]corelsp.ServerSpec
	LSPEnvFunc          func() []string
	LSPLookPath         corelsp.LookPathFunc
	ActiveLSPServers    func() []corelsp.ServerStatus
}

func ambiguousDetailText(names []string) string {
	return locales.SidxAmbiguousDetail(strings.Join(names, locales.SidxListSep()))
}

func searchMatchSummaryText(shown, total int) string {
	if total > shown {
		return locales.SidxSearchMatchSummarySome(shown, total)
	}
	return locales.SidxSearchMatchSummaryAll(total)
}

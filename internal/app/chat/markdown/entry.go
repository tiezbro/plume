// entry.go 定义 markdown 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package markdown

import (
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// Host 定义 Markdown 渲染、选择卡、灯箱与命令执行所需的最小跨大域回调契约。
type Host struct {
	FileLink *filelink.Host

	DismissChoiceCard                 func(sessionID, cardKey string)
	IsPluginEnabled                   func(pluginID string) bool
	MatchCodeBlock                    func(stateplugins.CodeBlockReq) bool
	BuildCodeBlock                    func(stateplugins.CodeBlockReq) bool
	OpenFilePreviewAtLine             func(filePath string, line int)
	OnPluginCodeBlockRendered         func(paneID, blockID string)
	OpenMarkdownImageLightbox         func(sessionID, paneID, cwd string, msgID int, clickedDest, clickedAlt string)
	OpenDocumentMarkdownImageLightbox func(root, docText, clickedDest, clickedAlt string)
	OpenSingleMarkdownImageLightbox   func(root, path, title string)
	OpenURL                           func(rawURL, sessionID string, forceExternal bool) error
	RecordNativeUIDiagnostic          func(sessionID, blockKey, message string)
	RunCommandInTerminal              func(raw string)
	SaveNativeUIState                 func(sessionID, blockKey string, stateJSON json.RawMessage)
	SendChoiceCardMessage             func(sessionID, cardKey, text string)
	SendNativeUIMessage               func(sessionID, blockKey, displayText, modelText string) bool
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                         *state.Runtime
	signals                    *kit.UISignals
	prefs                      *state.Preferences
	composer                   *state.ComposerUIState
	agentRuntime               *state.AgentRuntimeState
	hostBridge                 *state.HostBridgeState
	host                       *Host
	dataDir                    string
	hasOpenExternalURL         func() bool
	resolvedCodeFont           func() string
	skinStudioView             func() skinstudio.View
	reduceMotion               func() bool
	nativeUIEnabled            func() bool
	activeSessionID            func() string
	activePane                 func() *state.ChatPane
	primaryPane                func() *state.ChatPane
	currentView                func() *state.SessionView
	sessionView                func(string) *state.SessionView
	findSession                func(string) (session.Summary, bool)
	currentWindow              func() *state.WindowScope
	windowForPaneID            func(string) *state.WindowScope
	windowPopout               func() *state.SessionPopoutWindow
	windowPopoutPane           func() *state.ChatPane
	windowPopoutPaneID         func() string
	isPopoutPaneID             func(string) bool
	openLocalPath              func(string)
	pushToast                  func(ui.Toast)
	holdTranscript             func(*state.ChatPane, *state.SessionView, time.Time, float32)
	resolveWebViewTarget       func(*state.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView)
	localImageValidator        func(string) func(string) error
	handleFileLinkClick        func(dest, cwd, sessionID string)
	resolveWorkspaceFileRef    func(cwd, sessionID, dest string, ctx *ui.Context) state.WorkspaceFileRef
	parseWorkspaceFileRef      func(cwd, sessionID, dest string, allowFuzzy bool) state.WorkspaceFileRef
	resolveAbsoluteLocalRef    func(rawPath string, line, endLine int) state.WorkspaceFileRef
	filterSafeCandidatePaths   func([]string) []string
	buildFileLinkContextMenu   func(m *ui.Menu, dest, cwd, sessionID string)
	buildFileRefPreviewTooltip func(dest, cwd, sessionID string) func(ui.Element)
	workspaceResolveRevision   func(sessionID string) uint64
	workspaceResolveRevCtx     func(sessionID string, ctx *ui.Context) uint64
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{
			host:                host,
			localImageValidator: func(baseDir string) func(string) error { return localImagePathValidator(nil, baseDir) },
		}
	}
	return &view{
		rt:                 a.RT,
		signals:            &a.Signals,
		prefs:              &a.Prefs,
		composer:           &a.Composer,
		agentRuntime:       &a.AgentRuntime,
		hostBridge:         &a.Host,
		host:               host,
		dataDir:            a.DataDir,
		hasOpenExternalURL: func() bool { return a.OpenExternalURL != nil },
		resolvedCodeFont:   a.ResolvedCodeFont,
		skinStudioView:     func() skinstudio.View { return a.SkinStudio.View },
		reduceMotion:       a.ReduceMotion,
		nativeUIEnabled:    a.NativeUIEnabled,
		activeSessionID:    a.ActiveSessionID,
		activePane:         a.ActivePane,
		primaryPane:        a.PrimaryPane,
		currentView:        a.CurrentView,
		sessionView:        func(id string) *state.SessionView { return a.Views[id] },
		findSession:        a.FindSession,
		currentWindow:      a.CurrentWindow,
		windowForPaneID:    a.WindowForPaneID,
		windowPopout:       a.WindowPopout,
		windowPopoutPane:   a.WindowPopoutPane,
		windowPopoutPaneID: a.WindowPopoutPaneID,
		isPopoutPaneID:     a.IsPopoutPaneID,
		openLocalPath:      a.OpenLocalPath,
		pushToast:          a.PushToast,
		holdTranscript:     a.HoldTranscriptFor,
		resolveWebViewTarget: func(cp *state.ChatPane) (bool, string, func(mygo.WebViewOptions) *mygo.WebView) {
			return state.ResolveSessionWebViewTarget(a, cp)
		},
		localImageValidator: func(baseDir string) func(string) error {
			return localImagePathValidator(a, baseDir)
		},
		handleFileLinkClick: func(dest, cwd, sessionID string) {
			filelink.HandleMarkdownLinkClickFor(a, host.FileLink, dest, cwd, sessionID)
		},
		resolveWorkspaceFileRef: func(cwd, sessionID, dest string, ctx *ui.Context) state.WorkspaceFileRef {
			return filelink.ResolveWorkspaceFileRefFor(a, cwd, sessionID, dest, ctx)
		},
		parseWorkspaceFileRef: func(cwd, sessionID, dest string, allowFuzzy bool) state.WorkspaceFileRef {
			return filelink.ParseWorkspaceFileRefForSession(a, host.FileLink, cwd, sessionID, dest, allowFuzzy)
		},
		resolveAbsoluteLocalRef: func(rawPath string, line, endLine int) state.WorkspaceFileRef {
			return filelink.ResolveAbsoluteLocalFileRef(a, rawPath, line, endLine)
		},
		filterSafeCandidatePaths: func(cands []string) []string {
			return filelink.FilterSafeCandidatePaths(a, cands)
		},
		buildFileLinkContextMenu: func(m *ui.Menu, dest, cwd, sessionID string) {
			filelink.BuildMarkdownLinkContextMenuFor(a, host.FileLink, m, dest, cwd, sessionID)
		},
		buildFileRefPreviewTooltip: func(dest, cwd, sessionID string) func(ui.Element) {
			return filelink.BuildFileRefPreviewTooltipFor(a, dest, cwd, sessionID)
		},
		workspaceResolveRevision: func(sessionID string) uint64 {
			return filelink.WorkspaceResolveRevisionFor(a, sessionID)
		},
		workspaceResolveRevCtx: func(sessionID string, ctx *ui.Context) uint64 {
			return filelink.WorkspaceResolveRevisionForCtx(a, sessionID, ctx)
		},
	}
}

func BubbleMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return newView(a, nil).bubbleMarkdownTheme(p)
}

func BuildDocumentMarkdown(a *state.App, h *Host, key, text, docDir string) {
	newView(a, h).buildDocumentMarkdown(key, text, docDir)
}

func ConfigureDocumentMarkdownOptions(a *state.App, h *Host, opts *markdown.Options, p theme.Palette, docDir, docText string) {
	newView(a, h).configureDocumentMarkdownOptions(opts, p, docDir, docText)
}

func ConfigureMarkdownOptions(a *state.App, h *Host, opts *markdown.Options, cwd string, msgID int) {
	newView(a, h).configureMarkdownOptions(opts, cwd, msgID)
}

// ConfigureMarkdownOptionsForPane 将指定 ChatPane 的会话与窗格上下文装配到给定 opts。
func ConfigureMarkdownOptionsForPane(a *state.App, h *Host, target *state.ChatPane, opts *markdown.Options, cwd string, msgID int, kind OptionKind) {
	newView(a, h).configureMarkdownOptionsForPane(target, opts, cwd, msgID, kind)
}

// ConfigureMarkdownOptionsForSession 以独立绑定上下文把显式 (cwd, sessionID, msgID, kind) 装配到指定 opts。
func ConfigureMarkdownOptionsForSession(a *state.App, h *Host, opts *markdown.Options, cwd, sessionID string, msgID int, kind OptionKind) {
	newView(a, h).configureMarkdownOptionsForSession(opts, cwd, sessionID, msgID, kind)
}

// OptionsForPane 返回绑定到目标 ChatPane 独占槽位的 *markdown.Options，双分屏同帧互不串位。
func OptionsForPane(a *state.App, h *Host, target *state.ChatPane, p theme.Palette, cwd string, msgID int, kind OptionKind) *markdown.Options {
	return newView(a, h).optionsForPane(target, p, cwd, msgID, kind)
}

// OptionsForSession 按显式 (cwd, sessionID, msgID, kind) 返回完全隔离的 *markdown.Options。
func OptionsForSession(a *state.App, h *Host, p theme.Palette, cwd, sessionID string, msgID int, kind OptionKind) *markdown.Options {
	return newView(a, h).optionsForSession(p, cwd, sessionID, msgID, kind)
}

// MeasureMarkdownTable 测量指定 Markdown 表格各列自然宽度并按多维版本键复用缓存（cache 为 nil 时返回新缓存）。
func MeasureMarkdownTable(
	a *state.App,
	h *Host,
	cache *TableMeasureCache,
	d *parser.Document,
	tableIdx int,
	th *markdown.Theme,
	padX, minCellW float32,
	cwd string,
	imageRev uint64,
) *TableMeasureCache {
	return newView(a, h).measureMarkdownTable(cache, d, tableIdx, th, padX, minCellW, cwd, imageRev)
}

func PlumeEditorTheme(a *state.App, p theme.Palette, bg s.Color) *editor.Theme {
	return newView(a, nil).plumeEditorTheme(p, bg)
}

// DocumentMarkdownTheme 返回计划面板与文档卡片使用的文档模式 Markdown 主题（对齐 .markdown-document）。
func DocumentMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return newView(a, nil).documentMarkdownTheme(p)
}

// PreviewMarkdownTheme 供文件面板独立预览，避免套用助手回复的章节与代码间距。
func PreviewMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return newView(a, nil).baseMarkdownTheme(p)
}

func ReplyMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return newView(a, nil).replyMarkdownTheme(p)
}

func ThinkingMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return newView(a, nil).thinkingMarkdownTheme(p)
}

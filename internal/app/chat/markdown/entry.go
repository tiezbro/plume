// entry.go 定义 markdown 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package markdown

import (
	"encoding/json"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// Host 定义 Markdown 渲染、选择卡、灯箱与命令执行所需的最小跨大域回调契约。
type Host struct {
	FileLink *filelink.Host

	DismissChoiceCard                 func(sessionID, cardKey string)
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
	*state.App
	host *Host
}

func BubbleMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return (&view{App: a}).bubbleMarkdownTheme(p)
}

func BuildDocumentMarkdown(a *state.App, h *Host, key, text, docDir string) {
	(&view{App: a, host: h.orEmpty()}).buildDocumentMarkdown(key, text, docDir)
}

func ConfigureDocumentMarkdownOptions(a *state.App, h *Host, opts *markdown.Options, p theme.Palette, docDir, docText string) {
	(&view{App: a, host: h.orEmpty()}).configureDocumentMarkdownOptions(opts, p, docDir, docText)
}

func ConfigureMarkdownOptions(a *state.App, h *Host, opts *markdown.Options, cwd string, msgID int) {
	(&view{App: a, host: h.orEmpty()}).configureMarkdownOptions(opts, cwd, msgID)
}

// ConfigureMarkdownOptionsForPane 将指定 ChatPane 的会话与窗格上下文装配到给定 opts。
func ConfigureMarkdownOptionsForPane(a *state.App, h *Host, target *state.ChatPane, opts *markdown.Options, cwd string, msgID int, kind OptionKind) {
	(&view{App: a, host: h.orEmpty()}).configureMarkdownOptionsForPane(target, opts, cwd, msgID, kind)
}

// ConfigureMarkdownOptionsForSession 以独立绑定上下文把显式 (cwd, sessionID, msgID, kind) 装配到指定 opts。
func ConfigureMarkdownOptionsForSession(a *state.App, h *Host, opts *markdown.Options, cwd, sessionID string, msgID int, kind OptionKind) {
	(&view{App: a, host: h.orEmpty()}).configureMarkdownOptionsForSession(opts, cwd, sessionID, msgID, kind)
}

// OptionsForPane 返回绑定到目标 ChatPane 独占槽位的 *markdown.Options，双分屏同帧互不串位。
func OptionsForPane(a *state.App, h *Host, target *state.ChatPane, p theme.Palette, cwd string, msgID int, kind OptionKind) *markdown.Options {
	return (&view{App: a, host: h.orEmpty()}).optionsForPane(target, p, cwd, msgID, kind)
}

// OptionsForSession 按显式 (cwd, sessionID, msgID, kind) 返回完全隔离的 *markdown.Options。
func OptionsForSession(a *state.App, h *Host, p theme.Palette, cwd, sessionID string, msgID int, kind OptionKind) *markdown.Options {
	return (&view{App: a, host: h.orEmpty()}).optionsForSession(p, cwd, sessionID, msgID, kind)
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
	return (&view{App: a, host: h.orEmpty()}).measureMarkdownTable(cache, d, tableIdx, th, padX, minCellW, cwd, imageRev)
}

func PlumeEditorTheme(a *state.App, p theme.Palette, bg s.Color) *editor.Theme {
	return (&view{App: a}).plumeEditorTheme(p, bg)
}

// DocumentMarkdownTheme 返回计划面板与文档卡片使用的文档模式 Markdown 主题（对齐 .markdown-document）。
func DocumentMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return (&view{App: a}).documentMarkdownTheme(p)
}

func ReplyMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return (&view{App: a}).replyMarkdownTheme(p)
}

func ThinkingMarkdownTheme(a *state.App, p theme.Palette) *markdown.Theme {
	return (&view{App: a}).thinkingMarkdownTheme(p)
}

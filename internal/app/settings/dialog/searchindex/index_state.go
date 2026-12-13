// index_state.go 定义「设置 › 索引库与语言服务」页面的状态树、强类型构造、信号桥接与异步取消控制。
package searchindex

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/lsp"
	"plume/internal/core/commands/symbols"
)

// IndexState 维护符号索引统计快照、试搜输入/结果、FocusBind 焦点与 LSP 探测缓存。
type IndexState struct {
	SelectedWorkspace string
	ProjectMenuOpen   bool
	ProjectAnchor     ui.Element

	LoadedWorkspace string
	Stats           symbols.IndexStats
	HasStats        bool
	StatsError      string
	Rebuilding      bool

	FocusField   string
	Query        string
	SearchHandle ui.Element
	LastQuery    string
	QueryHint    string
	SearchError  string
	Searching    bool
	Result       symbols.SearchResult
	HasResult    bool

	LSPLoaded      bool
	LSPProbing     bool
	LSPStatuses    []LSPProbeStatus
	ExpandedLSP    map[lsp.Language]bool
	LastCopiedText string
	LastCopiedAt   time.Time

	rebuildGen    uint64
	rebuildCancel context.CancelFunc
	searchGen     uint64
	searchCancel  context.CancelFunc
	lspGen        uint64
	lspCancel     context.CancelFunc

	rev             *ui.Signal[uint64]
	resultRev       *ui.Signal[uint64]
	lspRev          *ui.Signal[uint64]
	projectMenuSig  *ui.Signal[bool]
	focusSig        *ui.Signal[string]
	querySig        *ui.Signal[string]
	lspExpandedSigs map[lsp.Language]*ui.Signal[bool]
	copiedTextSig   *ui.Signal[string]
	copiedCancel    func()
}

// NewIndexState 创建「设置 › 索引库与语言服务」页的强类型状态实例。
func NewIndexState() *IndexState {
	return &IndexState{}
}

func (s *IndexState) ensureSignals() {
	if s == nil || s.rev != nil {
		return
	}
	s.rev = ui.NewSignal(uint64(0))
	s.resultRev = ui.NewSignal(uint64(0))
	s.lspRev = ui.NewSignal(uint64(0))
	s.projectMenuSig = ui.NewSignal(s.ProjectMenuOpen)
	s.focusSig = ui.NewSignal(s.FocusField)
	s.querySig = ui.NewSignal(s.Query)
	s.copiedTextSig = ui.NewSignal(s.LastCopiedText)
	s.lspExpandedSigs = make(map[lsp.Language]*ui.Signal[bool], len(AllLSPLanguages))
	for _, lang := range AllLSPLanguages {
		s.lspExpandedSigs[lang] = ui.NewSignal(s.ExpandedLSP != nil && s.ExpandedLSP[lang])
	}
}

func (s *IndexState) lspExpandedSignal(lang lsp.Language) *ui.Signal[bool] {
	s.ensureSignals()
	sig, ok := s.lspExpandedSigs[lang]
	if !ok {
		sig = ui.NewSignal(s.ExpandedLSP != nil && s.ExpandedLSP[lang])
		s.lspExpandedSigs[lang] = sig
	}
	return sig
}

// Notify 将外部直接修改的普通字段同步到 MyGo 1.0 响应式信号并刷新视图。
func (s *IndexState) Notify() {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.projectMenuSig.Set(s.ProjectMenuOpen)
	s.focusSig.Set(s.FocusField)
	s.querySig.Set(s.Query)
	s.copiedTextSig.Set(s.LastCopiedText)
	for lang, sig := range s.lspExpandedSigs {
		sig.Set(s.ExpandedLSP != nil && s.ExpandedLSP[lang])
	}
	s.rev.Set(s.rev.Peek() + 1)
	s.resultRev.Set(s.resultRev.Peek() + 1)
	s.lspRev.Set(s.lspRev.Peek() + 1)
}

func (s *IndexState) notifyIndex() {
	if s == nil || s.rev == nil {
		return
	}
	s.rev.Set(s.rev.Peek() + 1)
}

func (s *IndexState) notifySearch() {
	if s == nil || s.resultRev == nil {
		return
	}
	s.resultRev.Set(s.resultRev.Peek() + 1)
}

func (s *IndexState) notifyLSP() {
	if s == nil || s.lspRev == nil {
		return
	}
	s.lspRev.Set(s.lspRev.Peek() + 1)
}

func (s *IndexState) setProjectMenu(open bool) {
	s.ensureSignals()
	s.ProjectMenuOpen = open
	s.projectMenuSig.Set(open)
}

func (s *IndexState) setFocus(val string) {
	s.ensureSignals()
	s.FocusField = val
	s.focusSig.Set(val)
}

func (s *IndexState) setQuery(val string) {
	s.ensureSignals()
	s.Query = val
	s.querySig.Set(val)
}

func (s *IndexState) markCopied(c *ui.Context, text string) {
	s.ensureSignals()
	s.cancelCopiedTimer()
	s.LastCopiedText = text
	if c != nil {
		s.LastCopiedAt = c.Now()
		s.copiedCancel = c.After(copyFeedbackDuration, func() {
			if s.LastCopiedText == text {
				s.LastCopiedText = ""
				s.LastCopiedAt = time.Time{}
				s.copiedTextSig.Set("")
			}
			s.copiedCancel = nil
		})
	} else {
		s.LastCopiedAt = time.Now()
	}
	s.copiedTextSig.Set(text)
}

func (s *IndexState) cancelCopiedTimer() {
	if s == nil || s.copiedCancel == nil {
		return
	}
	s.copiedCancel()
	s.copiedCancel = nil
}

// SelectWorkspace 切换索引库与 LSP 概览绑定的工作区，并重置旧工作区缓存与试搜结果。
func (s *IndexState) SelectWorkspace(rootPath string) {
	if s == nil {
		return
	}
	clean := strings.TrimSpace(rootPath)
	s.ProjectMenuOpen = false
	if s.projectMenuSig != nil {
		s.projectMenuSig.Set(false)
	}
	if s.SelectedWorkspace == clean {
		return
	}
	s.SelectedWorkspace = clean
	s.cancelAsyncOps()
	s.cancelCopiedTimer()
	s.LoadedWorkspace = ""
	s.HasStats = false
	s.Stats = symbols.IndexStats{}
	s.StatsError = ""
	s.HasResult = false
	s.Result = symbols.SearchResult{}
	s.LastQuery = ""
	s.QueryHint = ""
	s.SearchError = ""
	s.LSPLoaded = false
	s.LSPStatuses = nil
	s.ExpandedLSP = nil
	s.LastCopiedText = ""
	s.LastCopiedAt = time.Time{}
	if s.rev != nil {
		s.Notify()
	}
}

// Invalidate 失效统计与 LSP 探测缓存，并取消在途旧探测。
func (s *IndexState) Invalidate() {
	if s == nil {
		return
	}
	s.LoadedWorkspace = ""
	s.LSPLoaded = false
	s.LSPProbing = false
	s.lspGen++
	if s.lspCancel != nil {
		s.lspCancel()
		s.lspCancel = nil
	}
	if s.rev != nil {
		s.notifyIndex()
		s.notifyLSP()
	}
}

func (s *IndexState) cancelAsyncOps() {
	s.rebuildGen++
	if s.rebuildCancel != nil {
		s.rebuildCancel()
		s.rebuildCancel = nil
	}
	s.Rebuilding = false

	s.searchGen++
	if s.searchCancel != nil {
		s.searchCancel()
		s.searchCancel = nil
	}
	s.Searching = false

	s.lspGen++
	if s.lspCancel != nil {
		s.lspCancel()
		s.lspCancel = nil
	}
	s.LSPProbing = false
}

// HasChildOverlay 报告当前是否打开了工作区下拉菜单。
func (s *IndexState) HasChildOverlay() bool {
	return s != nil && s.ProjectMenuOpen
}

// ResetOverlays 关闭工作区下拉、收起 LSP 安装抽屉并取消试搜框聚焦。
func (s *IndexState) ResetOverlays() {
	if s == nil {
		return
	}
	s.cancelCopiedTimer()
	s.ProjectMenuOpen = false
	s.FocusField = ""
	s.ExpandedLSP = nil
	if s.rev != nil {
		s.projectMenuSig.Set(false)
		s.focusSig.Set("")
		for _, sig := range s.lspExpandedSigs {
			sig.Set(false)
		}
	}
}

// ToggleLSPExpanded 切换指定语言未安装指引抽屉的展开状态。
func (s *IndexState) ToggleLSPExpanded(lang lsp.Language) {
	if s == nil {
		return
	}
	if s.ExpandedLSP == nil {
		s.ExpandedLSP = make(map[lsp.Language]bool)
	}
	next := !s.ExpandedLSP[lang]
	s.ExpandedLSP[lang] = next
	if s.rev != nil {
		s.lspExpandedSignal(lang).Set(next)
	}
}

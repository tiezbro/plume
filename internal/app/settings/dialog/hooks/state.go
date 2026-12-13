// state.go 定义「设置 › 钩子」页面的独立状态树、新建/编辑表单状态与 MyGo 1.0 信号生命周期管理。
package hooks

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
)

// EditorWidth 定义新建/编辑钩子模态弹窗的目标宽度。
const EditorWidth float32 = 540

// HookEntry 是面向界面渲染的单条钩子定位视图（记录所在事件、MatcherGroup 索引与钩子索引）。
type HookEntry struct {
	Scope       corehooks.Scope
	Event       corehooks.Event
	GroupIndex  int
	HookIndex   int
	Matcher     string
	Fingerprint string
	Trust       corehooks.TrustStatus
	Definition  corehooks.HookDefinition
}

// DisplayName 返回钩子的友好标题（优先 Name，其次命令行摘要）。
func (e HookEntry) DisplayName() string {
	if name := strings.TrimSpace(e.Definition.Name); name != "" {
		return name
	}
	cmd := strings.TrimSpace(e.Definition.Command)
	if cmd == "" {
		return string(e.Event)
	}
	runes := []rune(cmd)
	if len(runes) > 36 {
		return string(runes[:35]) + "…"
	}
	return cmd
}

// DeleteTarget 标识等待二次确认删除的目标钩子定位信息。
type DeleteTarget struct {
	Event      corehooks.Event
	GroupIndex int
	HookIndex  int
	Name       string
	Command    string
}

// EditorState 维护新建/编辑钩子模态弹窗的表单草稿与 FocusBind 焦点状态。
type EditorState struct {
	Open           bool
	Editing        bool
	OrigEvent      corehooks.Event
	OrigGroupIndex int
	OrigHookIndex  int
	OrigID         string
	OrigEnv        map[string]string
	OrigStatusMsg  string

	Event       corehooks.Event
	Name        string
	Description string
	Matcher     string
	Mode        corehooks.ExecMode
	Command     string
	ArgsText    string
	TimeoutText string
	Async       bool
	Enabled     bool
	Error       string
	Saving      bool

	FocusField    string
	NameHandle    ui.Element
	MatcherHandle ui.Element
	CommandHandle ui.Element
	ArgsHandle    ui.Element
	TimeoutHandle ui.Element
}

// OpenCreate 打开新建钩子弹窗，默认超时 60s、Shell 模式、启用状态并经 FocusBind 聚焦命令框。
func (e *EditorState) OpenCreate(ev corehooks.Event) {
	if !corehooks.IsValidEvent(ev) {
		ev = corehooks.EventPreToolUse
	}
	*e = EditorState{
		Open:        true,
		Editing:     false,
		Event:       ev,
		Mode:        corehooks.ModeShell,
		TimeoutText: strconv.Itoa(int(corehooks.DefaultTimeout / time.Second)),
		Enabled:     true,
		FocusField:  "command",
	}
}

// OpenEdit 打开编辑既有钩子弹窗，完整保留原始定位、Env 与 StatusMessage 字段。
func (e *EditorState) OpenEdit(entry HookEntry) {
	secs := int(entry.Definition.EffectiveTimeout() / time.Second)
	if secs <= 0 {
		secs = int(corehooks.DefaultTimeout / time.Second)
	}
	var envCopy map[string]string
	if len(entry.Definition.Env) > 0 {
		envCopy = make(map[string]string, len(entry.Definition.Env))
		for k, v := range entry.Definition.Env {
			envCopy[k] = v
		}
	}
	*e = EditorState{
		Open:           true,
		Editing:        true,
		OrigEvent:      entry.Event,
		OrigGroupIndex: entry.GroupIndex,
		OrigHookIndex:  entry.HookIndex,
		OrigID:         entry.Definition.ID,
		OrigEnv:        envCopy,
		OrigStatusMsg:  entry.Definition.StatusMessage,
		Event:          entry.Event,
		Name:           entry.Definition.Name,
		Description:    entry.Definition.Description,
		Matcher:        entry.Matcher,
		Mode:           entry.Definition.EffectiveMode(),
		Command:        entry.Definition.Command,
		ArgsText:       formatArgs(entry.Definition.Args),
		TimeoutText:    strconv.Itoa(secs),
		Async:          entry.Definition.IsAsync(),
		Enabled:        entry.Definition.IsEnabled(),
		FocusField:     "command",
	}
}

// Close 关闭编辑弹窗并清理瞬时错误与焦点。
func (e *EditorState) Close() {
	e.Open = false
	e.Error = ""
	e.Saving = false
	e.FocusField = ""
}

// State 维护「设置 › 钩子」页面的当前作用域、已加载钩子快照、项目审核结果及子浮层状态。
// 外部直接修改导出字段后应调用 Notify()，以同步内部 MyGo 1.0 信号。
type State struct {
	Scope             Scope
	SelectedProjectID string
	ProjectMenuOpen   bool
	ProjectAnchor     ui.Element
	ShowAllEvents     bool

	LoadedKey   string
	UserSet     corehooks.HookSet
	ProjectSet  corehooks.HookSet
	Inspection  corehooks.WorkspaceInspection
	LoadError   string
	ActionError string

	Editor       EditorState
	DeleteTarget *DeleteTarget

	// 内部 MyGo 1.0 细粒度响应式信号（惰性初始化）。
	pageRev        *ui.Signal[uint64]
	scopeSegSig    *ui.Signal[int]
	showAllSig     *ui.Signal[bool]
	projectMenuSig *ui.Signal[bool]
	editorOpenSig  *ui.Signal[bool]
	editorRev      *ui.Signal[uint64]
	editorGen      uint64
	syncEditor     func()
	deleteOpenSig  *ui.Signal[bool]
	deleteRev      *ui.Signal[uint64]
}

// NewState 创建「设置 › 钩子」页的强类型状态实例，默认展示全部事件分组。
func NewState() *State {
	return &State{ShowAllEvents: true}
}

func scopeSegValue(sc Scope) int {
	if sc == ScopeProject {
		return 1
	}
	return 0
}

func (s *State) ensureSignals() {
	if s == nil || s.pageRev != nil {
		return
	}
	s.pageRev = ui.NewSignal(uint64(0))
	s.scopeSegSig = ui.NewSignal(scopeSegValue(s.Scope))
	s.showAllSig = ui.NewSignal(s.ShowAllEvents)
	s.projectMenuSig = ui.NewSignal(s.ProjectMenuOpen)
	s.editorOpenSig = ui.NewSignal(s.Editor.Open)
	s.editorRev = ui.NewSignal(uint64(0))
	s.deleteOpenSig = ui.NewSignal(s.DeleteTarget != nil)
	s.deleteRev = ui.NewSignal(uint64(0))
}

// Notify 将导出字段的最新变更同步到内部响应式信号并触发增量刷新。
func (s *State) Notify() {
	if s == nil || s.pageRev == nil {
		return
	}
	wantSeg := scopeSegValue(s.Scope)
	if s.scopeSegSig.Peek() != wantSeg {
		s.scopeSegSig.Set(wantSeg)
	}
	if s.showAllSig.Peek() != s.ShowAllEvents {
		s.showAllSig.Set(s.ShowAllEvents)
	}
	s.projectMenuSig.Set(s.ProjectMenuOpen)

	wasEditorOpen := s.editorOpenSig.Peek()
	if s.Editor.Open {
		if !wasEditorOpen {
			s.editorRev.Set(s.editorRev.Peek() + 1)
			s.editorOpenSig.Set(true)
		} else if s.syncEditor != nil {
			s.syncEditor()
		}
	} else if wasEditorOpen {
		s.editorOpenSig.Set(false)
	}

	if s.DeleteTarget != nil {
		s.deleteRev.Set(s.deleteRev.Peek() + 1)
		s.deleteOpenSig.Set(true)
	} else {
		s.deleteOpenSig.Set(false)
	}
	s.pageRev.Set(s.pageRev.Peek() + 1)
}

func (s *State) notifyPage() {
	if s == nil || s.pageRev == nil {
		return
	}
	wantSeg := scopeSegValue(s.Scope)
	if s.scopeSegSig.Peek() != wantSeg {
		s.scopeSegSig.Set(wantSeg)
	}
	s.pageRev.Set(s.pageRev.Peek() + 1)
}

func (s *State) setProjectMenuOpen(open bool) {
	if s == nil {
		return
	}
	s.ProjectMenuOpen = open
	if s.projectMenuSig != nil {
		s.projectMenuSig.Set(open)
	}
}

func (s *State) openEditorCreate(ev corehooks.Event) {
	if s == nil {
		return
	}
	s.Editor.OpenCreate(ev)
	if s.editorOpenSig != nil {
		s.editorRev.Set(s.editorRev.Peek() + 1)
		s.editorOpenSig.Set(true)
	}
}

func (s *State) openEditorEdit(entry HookEntry) {
	if s == nil {
		return
	}
	s.Editor.OpenEdit(entry)
	if s.editorOpenSig != nil {
		s.editorRev.Set(s.editorRev.Peek() + 1)
		s.editorOpenSig.Set(true)
	}
}

func (s *State) closeEditor() {
	if s == nil {
		return
	}
	s.Editor.Close()
	if s.editorOpenSig != nil {
		s.editorOpenSig.Set(false)
	}
}

func (s *State) setDeleteTarget(target *DeleteTarget) {
	if s == nil {
		return
	}
	s.DeleteTarget = target
	if s.deleteOpenSig != nil {
		if target != nil {
			s.deleteRev.Set(s.deleteRev.Peek() + 1)
			s.deleteOpenSig.Set(true)
		} else {
			s.deleteOpenSig.Set(false)
		}
	}
}

// SelectGlobal 切换至全局用户钩子作用域并关闭项目下拉。
func (s *State) SelectGlobal() {
	if s == nil {
		return
	}
	s.Scope = ScopeGlobal
	s.ProjectMenuOpen = false
	s.ActionError = ""
	s.LoadedKey = ""
	if s.pageRev != nil {
		s.projectMenuSig.Set(false)
		s.scopeSegSig.Set(0)
	}
}

// SelectProject 切换至指定项目作用域并关闭项目下拉。
func (s *State) SelectProject(projectID string) {
	if s == nil {
		return
	}
	s.Scope = ScopeProject
	s.SelectedProjectID = strings.TrimSpace(projectID)
	s.ProjectMenuOpen = false
	s.ActionError = ""
	s.LoadedKey = ""
	if s.pageRev != nil {
		s.projectMenuSig.Set(false)
		s.scopeSegSig.Set(1)
	}
}

// Invalidate 失效磁盘快照缓存，使下次刷新重新加载配置与信任状态。
func (s *State) Invalidate() {
	if s == nil {
		return
	}
	s.LoadedKey = ""
}

// HasChildOverlay 报告当前是否打开了项目下拉菜单、新建/编辑弹窗或删除确认弹窗。
func (s *State) HasChildOverlay() bool {
	if s == nil {
		return false
	}
	return s.ProjectMenuOpen || s.Editor.Open || s.DeleteTarget != nil
}

// ResetOverlays 在关闭设置页或切换章节时清理全部子浮层。
func (s *State) ResetOverlays() {
	if s == nil {
		return
	}
	s.ProjectMenuOpen = false
	s.Editor.Close()
	s.DeleteTarget = nil
	if s.pageRev != nil {
		s.projectMenuSig.Set(false)
		s.editorOpenSig.Set(false)
		s.deleteOpenSig.Set(false)
	}
}

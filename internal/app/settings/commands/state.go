// state.go 定义命令设置页的视图状态、宿主回调契约与项目范围/弹窗状态辅助方法。
package commands

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/commands"
)

// ProjectChoice 表示范围切换器中的一个已去重项目目录选项。
type ProjectChoice struct {
	Path string
	Name string
}

// BuiltinItem 表示只读「内置」区块中的单条命令。
type BuiltinItem struct {
	Name         string
	Description  string
	ArgumentHint string
}

// State 维护设置页「命令」的查看范围、扫描结果、弹窗与删除防重状态。
// 外部直接修改导出字段后应调用 Notify()，以同步内部 MyGo 1.0 信号并驱动界面增量更新。
type State struct {
	ShownProject  string // 持久记住上次查看的项目路径，空表示「个人」
	Loaded        bool
	Loading       bool
	LoadGen       int
	LoadedKey     string
	Result        commands.LoadResult
	Dir           string // 个人命令目录
	ProjectDir    string // 当前查看项目的命令目录（个人视图为空）
	ScopeMenuOpen bool
	ScopeBtn      ui.Element

	Creating    bool
	CreateName  string
	CreateScope commands.Scope
	CreateError string
	CreateBusy  bool
	CreateInput ui.Element
	CreateFocus bool

	DeleteTarget *commands.DiskCommand
	PendingPaths map[string]bool

	// 内部 MyGo 1.0 细粒度响应式信号（惰性初始化，外部无需显式构造）。
	// resultStale 标记切换项目后、异步扫盘回流前的过渡态，仅阻断新建弹窗误报旧项目重名，不触发列表闪空。
	resultStale       bool
	scopeRev          *ui.Signal[uint64]
	pageRev           *ui.Signal[uint64]
	formRev           *ui.Signal[uint64]
	scopeMenuSig      *ui.Signal[bool]
	creatingSig       *ui.Signal[bool]
	deleteOpenSig     *ui.Signal[bool]
	deleteRev         *ui.Signal[uint64]
	createNameSig     *ui.Signal[string]
	createScopeSegSig *ui.Signal[int]
	focusSeqSig       *ui.Signal[uint64]
}

// Host 注入宿主项目列表、内置命令列表与实际 IO/桌面动作回调。
type Host struct {
	Projects       func() []ProjectChoice
	Builtins       []BuiltinItem
	DataDir        string
	Reduced        bool
	OnRefresh      func()
	OnOpenPath     func(path string)
	OnOpenFolder   func(scope commands.Scope, cwd string)
	OnCreate       func(name string, scope commands.Scope, cwd string)
	OnRemove       func(cmd commands.DiskCommand, cwd string)
	OnScopeChanged func(cwd string)
}

func (h Host) currentProjects() []ProjectChoice {
	if h.Projects != nil {
		return h.Projects()
	}
	return nil
}

func (s *State) ensureSignals() {
	if s == nil {
		return
	}
	if s.pageRev == nil {
		s.scopeRev = ui.NewSignal(uint64(0))
		s.pageRev = ui.NewSignal(uint64(0))
		s.formRev = ui.NewSignal(uint64(0))
		s.scopeMenuSig = ui.NewSignal(s.ScopeMenuOpen)
		s.creatingSig = ui.NewSignal(s.Creating)
		s.deleteOpenSig = ui.NewSignal(s.DeleteTarget != nil)
		s.deleteRev = ui.NewSignal(uint64(0))
		s.createNameSig = ui.NewSignal(s.CreateName)
		s.createScopeSegSig = ui.NewSignal(scopeToSegIndex(s.CreateScope))
		s.focusSeqSig = ui.NewSignal(uint64(0))
	}
}

func scopeToSegIndex(scope commands.Scope) int {
	if scope == commands.ScopeWorkspace {
		return 0
	}
	return 1
}

// Notify 将导出字段的最新变更同步到内部响应式信号并触发增量刷新。
// 在测试或宿主回调中直接修改 State 导出字段后应调用此方法。
func (s *State) Notify() {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.scopeMenuSig.Set(s.ScopeMenuOpen)
	s.creatingSig.Set(s.Creating)
	s.deleteOpenSig.Set(s.DeleteTarget != nil)
	if s.DeleteTarget != nil {
		s.deleteRev.Set(s.deleteRev.Peek() + 1)
	}
	if s.createNameSig.Peek() != s.CreateName {
		s.createNameSig.Set(s.CreateName)
	}
	wantSeg := scopeToSegIndex(s.CreateScope)
	if s.createScopeSegSig.Peek() != wantSeg {
		s.createScopeSegSig.Set(wantSeg)
	}
	if s.CreateFocus && s.Creating && s.CreateInput.Valid() {
		s.CreateFocus = false
		s.focusSeqSig.Set(s.focusSeqSig.Peek() + 1)
	}
	if s.Loaded && !s.Loading {
		s.resultStale = false
	}
	s.scopeRev.Set(s.scopeRev.Peek() + 1)
	s.formRev.Set(s.formRev.Peek() + 1)
	s.pageRev.Set(s.pageRev.Peek() + 1)
}

func (s *State) notifyScope() {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.scopeRev.Set(s.scopeRev.Peek() + 1)
}

func (s *State) notifyForm() {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.formRev.Set(s.formRev.Peek() + 1)
}

func (s *State) setScopeMenuOpen(open bool) {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.ScopeMenuOpen = open
	s.scopeMenuSig.Set(open)
}

func (s *State) setDeleteTarget(target *commands.DiskCommand) {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.DeleteTarget = target
	s.deleteOpenSig.Set(target != nil)
	if target != nil {
		s.deleteRev.Set(s.deleteRev.Peek() + 1)
	}
}

// DeduplicateProjects 按目录路径合并项目选项：同一路径多个项目合并为一项，
// 名称以 " / " 连接并严格保持首次出现顺序。
func DeduplicateProjects(raw []ProjectChoice) []ProjectChoice {
	if len(raw) == 0 {
		return nil
	}
	indexByPath := make(map[string]int, len(raw))
	namesByIdx := make([][]string, 0, len(raw))
	paths := make([]string, 0, len(raw))
	for _, item := range raw {
		path := strings.TrimSpace(item.Path)
		if path == "" {
			continue
		}
		if idx, exists := indexByPath[path]; exists {
			namesByIdx[idx] = append(namesByIdx[idx], item.Name)
			continue
		}
		indexByPath[path] = len(paths)
		paths = append(paths, path)
		namesByIdx = append(namesByIdx, []string{item.Name})
	}
	if len(paths) == 0 {
		return nil
	}
	out := make([]ProjectChoice, len(paths))
	for i, path := range paths {
		out[i] = ProjectChoice{
			Path: path,
			Name: strings.Join(namesByIdx[i], " / "),
		}
	}
	return out
}

// ActiveProject 返回当前查看的项目选项；若 ShownProject 为空或已被移除则返回 nil（自动回落「个人」）。
func (s *State) ActiveProject(choices []ProjectChoice) *ProjectChoice {
	if s == nil || s.ShownProject == "" {
		return nil
	}
	for i := range choices {
		if choices[i].Path == s.ShownProject {
			cp := choices[i]
			return &cp
		}
	}
	return nil
}

// ActiveCWD 返回当前有效查看项目的目录路径；个人视图或项目已移除时返回空串。
func (s *State) ActiveCWD(choices []ProjectChoice) string {
	if proj := s.ActiveProject(choices); proj != nil {
		return proj.Path
	}
	return ""
}

// ActiveScope 返回当前有效查看作用域：有激活项目时为 ScopeWorkspace，否则为 ScopeUser。
func (s *State) ActiveScope(choices []ProjectChoice) commands.Scope {
	if s.ActiveProject(choices) != nil {
		return commands.ScopeWorkspace
	}
	return commands.ScopeUser
}

// HasChildOverlay 报告当前是否有范围浮层、新建弹窗或删除确认弹窗处于打开态。
func (s *State) HasChildOverlay() bool {
	if s == nil {
		return false
	}
	return s.ScopeMenuOpen || s.Creating || s.DeleteTarget != nil
}

// CloseTransient 关闭非模态瞬态浮层（仅范围下拉菜单，不影响模态弹窗）。
func (s *State) CloseTransient() {
	if s == nil {
		return
	}
	s.ScopeMenuOpen = false
	if s.scopeMenuSig != nil {
		s.scopeMenuSig.Set(false)
	}
}

// ResetOverlays 关闭命令设置页全部子浮层与模态弹窗并清理表单瞬态字段，但保留 ShownProject 查看记忆。
func (s *State) ResetOverlays() {
	if s == nil {
		return
	}
	changed := s.ScopeMenuOpen || s.Creating || s.CreateBusy ||
		s.CreateName != "" || s.CreateError != "" || s.CreateFocus || s.DeleteTarget != nil
	s.ScopeMenuOpen = false
	s.Creating = false
	s.CreateBusy = false
	s.CreateName = ""
	s.CreateError = ""
	s.CreateFocus = false
	s.DeleteTarget = nil
	if changed && s.pageRev != nil {
		s.Notify()
	}
}

// OpenCreate 打开新建命令弹窗并重置表单输入、错误提示、忙碌态与聚焦标记。
func (s *State) OpenCreate(defaultScope commands.Scope) {
	if s == nil {
		return
	}
	if defaultScope != commands.ScopeWorkspace && defaultScope != commands.ScopeUser {
		defaultScope = commands.ScopeUser
	}
	s.ScopeMenuOpen = false
	s.Creating = true
	s.CreateName = ""
	s.CreateScope = defaultScope
	s.CreateError = ""
	s.CreateBusy = false
	s.CreateFocus = true
	if s.pageRev != nil {
		s.scopeMenuSig.Set(false)
		s.createNameSig.Set("")
		s.createScopeSegSig.Set(scopeToSegIndex(defaultScope))
		s.formRev.Set(s.formRev.Peek() + 1)
		s.creatingSig.Set(true)
	}
}

// SetPending 更新指定命令文件路径的删除进行中标记，用于禁用对应删除按钮防重复触发。
func (s *State) SetPending(path string, pending bool) {
	if s == nil || path == "" {
		return
	}
	if pending {
		if s.PendingPaths == nil {
			s.PendingPaths = make(map[string]bool)
		}
		s.PendingPaths[path] = true
	} else {
		delete(s.PendingPaths, path)
	}
	if s.pageRev != nil {
		s.pageRev.Set(s.pageRev.Peek() + 1)
	}
}

// NewState 创建命令设置页的强类型状态实例。
func NewState() *State {
	return &State{}
}

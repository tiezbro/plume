// state.go 定义个性化设置页的独立状态树、宿主回调契约、草稿暂存与脏态/子浮层判定。
package personalization

import (
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/prompt"
)

// State 维护个性化设置页的指令编辑草稿、2 秒保存反馈态、预设列表快照及各子弹窗状态。
// 外部直接修改导出字段后应调用 Notify()，以同步内部 MyGo 1.0 信号。
type State struct {
	InstructionsDraft   string
	InstructionsLoaded  bool
	InstructionsSavedAt time.Time
	InstructionsError   string
	InstructionsHandle  ui.Element

	PresetsLoaded bool
	PresetsView   prompt.PresetsView
	PresetsError  string

	ToneMenuOpen bool
	ToneAnchor   ui.Element

	Editor       *EditorSession
	Drafts       map[string]PresetDraft
	DeleteTarget *prompt.PresetItem
	ResetTarget  *prompt.PresetItem

	// 内部 MyGo 1.0 细粒度响应式信号（随视图挂载惰性初始化，全部卸载后回收）。
	activeViews      int
	instDraftSig     *ui.Signal[string]
	instCommittedSig *ui.Signal[string]
	instSavedSig     *ui.Signal[bool]
	instErrSig       *ui.Signal[string]
	cancelSavedTimer func()

	presetsRev      *ui.Signal[uint64]
	presetsLocale   string
	toneSig         *ui.Signal[prompt.Tone]
	toneMenuOpenSig *ui.Signal[bool]

	editorOpenSig *ui.Signal[bool]
	editorRev     *ui.Signal[uint64]
	resetOpenSig  *ui.Signal[bool]
	resetRev      *ui.Signal[uint64]
	deleteOpenSig *ui.Signal[bool]
	deleteRev     *ui.Signal[uint64]
}

// Host 由 settings/dialog 注入的宿主数据与持久化回调，彻底解耦 *state.App。
type Host struct {
	GlobalInstructions string
	Tone               prompt.Tone
	Reduced            bool
	LoadPresets        func() prompt.PresetsView
	SaveInstructions   func(text string) error
	SelectTone         func(tone prompt.Tone)
	SelectPreset       func(id string) error
	SavePreset         func(in prompt.SavePresetInput) (prompt.PresetItem, error)
	ResetPreset        func(id string) error
	RemovePreset       func(id string) error
}

func (s *State) ensureLoaded(host Host) {
	if s == nil {
		return
	}
	if !s.InstructionsLoaded {
		s.InstructionsDraft = host.GlobalInstructions
		s.InstructionsLoaded = true
	}
	if !s.PresetsLoaded && host.LoadPresets != nil {
		s.PresetsView = host.LoadPresets()
		s.PresetsLoaded = true
	}
}

func (s *State) mount(host Host) {
	if s == nil {
		return
	}
	// 内置预设名由 prompt 包按应用语言本地化：放进语言 Watch 加载（apply 不计入构建体读取），
	// 避免构建体读语言触发整窗重建，并让切语言后预设名随之刷新。
	ui.Watch(i18n.Locale, func(loc, _ string) {
		if host.LoadPresets == nil || (s.PresetsLoaded && loc == s.presetsLocale) {
			return
		}
		s.PresetsView, s.PresetsLoaded, s.presetsLocale = host.LoadPresets(), true, loc
		if s.presetsRev != nil {
			s.presetsRev.Set(s.presetsRev.Peek() + 1)
		}
	})
	s.ensureLoaded(host)
	s.ensureSignals(host)
	s.activeViews++
	ui.OnCleanup(func() {
		if s.activeViews > 0 {
			s.activeViews--
		}
		if s.activeViews == 0 {
			s.instDraftSig = nil
			s.instCommittedSig = nil
			s.instSavedSig = nil
			s.instErrSig = nil
			s.presetsRev = nil
			s.toneSig = nil
			s.toneMenuOpenSig = nil
			s.editorOpenSig = nil
			s.editorRev = nil
			s.resetOpenSig = nil
			s.resetRev = nil
			s.deleteOpenSig = nil
			s.deleteRev = nil
		}
	})
}

// SyncHost 在宿主配置或预设缓存刷新时同步已挂载视图的 1.0 信号（请在事件或 Watch 回调中调用）。
func (s *State) SyncHost(host Host) {
	if s == nil {
		return
	}
	reloadedInst := !s.InstructionsLoaded
	reloadedPresets := !s.PresetsLoaded
	s.ensureLoaded(host)
	if s.presetsRev == nil {
		return
	}
	if reloadedInst && s.instDraftSig.Peek() != s.InstructionsDraft {
		s.instDraftSig.Set(s.InstructionsDraft)
	}
	if s.instCommittedSig.Peek() != host.GlobalInstructions {
		s.instCommittedSig.Set(host.GlobalInstructions)
	}
	curTone := host.Tone
	if curTone == "" {
		curTone = prompt.ToneFriendly
	}
	if s.toneSig.Peek() != curTone {
		s.toneSig.Set(curTone)
	}
	if reloadedPresets {
		s.presetsRev.Set(s.presetsRev.Peek() + 1)
	}
}

func (s *State) ensureSignals(host Host) {
	if s == nil {
		return
	}
	if s.presetsRev != nil {
		return
	}
	curTone := host.Tone
	if curTone == "" {
		curTone = prompt.ToneFriendly
	}
	s.instDraftSig = ui.NewSignal(s.InstructionsDraft)
	s.instCommittedSig = ui.NewSignal(host.GlobalInstructions)
	s.instSavedSig = ui.NewSignal(false)
	s.instErrSig = ui.NewSignal(s.InstructionsError)
	s.presetsRev = ui.NewSignal(uint64(0))
	s.toneSig = ui.NewSignal(curTone)
	s.toneMenuOpenSig = ui.NewSignal(s.ToneMenuOpen)
	s.editorOpenSig = ui.NewSignal(s.Editor != nil)
	s.editorRev = ui.NewSignal(uint64(0))
	s.resetOpenSig = ui.NewSignal(s.ResetTarget != nil)
	s.resetRev = ui.NewSignal(uint64(0))
	s.deleteOpenSig = ui.NewSignal(s.DeleteTarget != nil)
	s.deleteRev = ui.NewSignal(uint64(0))
}

func (s *State) cancelSavedFeedback() {
	if s == nil {
		return
	}
	if s.cancelSavedTimer != nil {
		s.cancelSavedTimer()
		s.cancelSavedTimer = nil
	}
	if s.instSavedSig != nil {
		s.instSavedSig.Set(false)
	}
}

// Notify 将导出字段的最新变更同步到内部响应式信号并触发增量刷新。
func (s *State) Notify() {
	if s == nil || s.presetsRev == nil {
		return
	}
	if s.instDraftSig.Peek() != s.InstructionsDraft {
		s.instDraftSig.Set(s.InstructionsDraft)
	}
	if s.instErrSig.Peek() != s.InstructionsError {
		s.instErrSig.Set(s.InstructionsError)
	}
	s.toneMenuOpenSig.Set(s.ToneMenuOpen)
	s.editorOpenSig.Set(s.Editor != nil)
	if s.Editor != nil {
		s.editorRev.Set(s.editorRev.Peek() + 1)
	}
	s.resetOpenSig.Set(s.ResetTarget != nil)
	if s.ResetTarget != nil {
		s.resetRev.Set(s.resetRev.Peek() + 1)
	}
	s.deleteOpenSig.Set(s.DeleteTarget != nil)
	if s.DeleteTarget != nil {
		s.deleteRev.Set(s.deleteRev.Peek() + 1)
	}
	s.presetsRev.Set(s.presetsRev.Peek() + 1)
}

func (s *State) setToneMenuOpen(open bool) {
	if s == nil {
		return
	}
	s.ToneMenuOpen = open
	if s.toneMenuOpenSig != nil {
		s.toneMenuOpenSig.Set(open)
	}
}

func (s *State) closeEditor() {
	if s == nil {
		return
	}
	s.Editor = nil
	if s.editorOpenSig != nil {
		s.editorOpenSig.Set(false)
	}
}

func (s *State) setResetTarget(target *prompt.PresetItem) {
	if s == nil {
		return
	}
	s.ResetTarget = target
	if s.resetOpenSig != nil {
		s.resetOpenSig.Set(target != nil)
		if target != nil {
			s.resetRev.Set(s.resetRev.Peek() + 1)
		}
	}
}

func (s *State) setDeleteTarget(target *prompt.PresetItem) {
	if s == nil {
		return
	}
	s.DeleteTarget = target
	if s.deleteOpenSig != nil {
		s.deleteOpenSig.Set(target != nil)
		if target != nil {
			s.deleteRev.Set(s.deleteRev.Peek() + 1)
		}
	}
}

func (s *State) notifyPresets() {
	if s != nil && s.presetsRev != nil {
		s.presetsRev.Set(s.presetsRev.Peek() + 1)
	}
}

// NewState 创建个性化设置页的强类型状态实例并初始化草稿字典。
func NewState() *State {
	return &State{Drafts: map[string]PresetDraft{}}
}

// HasChildOverlay 报告当前是否打开了语气菜单、预设编辑弹窗或删除/恢复默认确认框。
func (s *State) HasChildOverlay() bool {
	if s == nil {
		return false
	}
	return s.ToneMenuOpen || s.Editor != nil || s.DeleteTarget != nil || s.ResetTarget != nil
}

// ResetOverlays 在关闭设置弹窗或切换至其他设置章节时清理全部子浮层与未保存指令草稿（保留预设编辑弹窗草稿字典）。
func (s *State) ResetOverlays() {
	if s == nil {
		return
	}
	if s.Editor != nil {
		s.StashEditorDraft()
		s.Editor = nil
	}
	s.ToneMenuOpen = false
	s.DeleteTarget = nil
	s.ResetTarget = nil
	s.InstructionsLoaded = false
	s.InstructionsDraft = ""
	s.InstructionsError = ""
	s.PresetsLoaded = false
	s.cancelSavedFeedback()
	if s.presetsRev != nil {
		s.toneMenuOpenSig.Set(false)
		s.editorOpenSig.Set(false)
		s.deleteOpenSig.Set(false)
		s.resetOpenSig.Set(false)
		if s.instDraftSig != nil && s.instDraftSig.Peek() != "" {
			s.instDraftSig.Set("")
		}
		if s.instErrSig != nil && s.instErrSig.Peek() != "" {
			s.instErrSig.Set("")
		}
	}
}

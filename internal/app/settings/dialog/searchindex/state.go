// state.go 定义「设置 › 网页搜索」页面的状态树、强类型构造、信号桥接与焦点管理。
package searchindex

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/websearch"
)

// WebSearchState 维护网页搜索页的脱敏视图缓存、单开密钥编辑抽屉、草稿、FocusBind 焦点与确认弹窗状态。
type WebSearchState struct {
	Loaded       bool
	LoadedPath   string
	View         websearch.SettingsView
	LoadError    string
	ActionError  string
	StatusNotice string

	ExpandedKey     websearch.KeyID
	FocusField      string
	DraftKeys       map[websearch.KeyID]string
	KeyHandles      map[websearch.KeyID]*ui.Element
	ShowPlain       map[websearch.KeyID]bool
	ConfirmClearKey websearch.KeyID
	LastSavedKey    websearch.KeyID
	LastSavedAt     time.Time

	rev           *ui.Signal[uint64]
	expandedSig   *ui.Signal[websearch.KeyID]
	confirmSig    *ui.Signal[websearch.KeyID]
	focusSig      *ui.Signal[string]
	draftSigs     map[websearch.KeyID]*ui.Signal[string]
	showPlainSigs map[websearch.KeyID]*ui.Signal[bool]
	savedKeySig   *ui.Signal[websearch.KeyID]
	savedCancel   func()
}

// NewWebSearchState 创建并初始化「设置 › 网页搜索」页的强类型状态实例。
func NewWebSearchState() *WebSearchState {
	st := &WebSearchState{}
	st.EnsureInit()
	return st
}

// EnsureInit 初始化密钥草稿与元素引用字典，避免零值指针空引用。
func (s *WebSearchState) EnsureInit() {
	if s == nil {
		return
	}
	if s.DraftKeys == nil {
		s.DraftKeys = make(map[websearch.KeyID]string, len(websearch.KeyIDs))
	}
	if s.KeyHandles == nil {
		s.KeyHandles = make(map[websearch.KeyID]*ui.Element, len(websearch.KeyIDs))
	}
	for _, id := range websearch.KeyIDs {
		if s.KeyHandles[id] == nil {
			s.KeyHandles[id] = &ui.Element{}
		}
	}
	if s.ShowPlain == nil {
		s.ShowPlain = make(map[websearch.KeyID]bool, len(websearch.KeyIDs))
	}
}

func (s *WebSearchState) ensureSignals() {
	s.EnsureInit()
	if s.rev != nil {
		return
	}
	syncExpandedKeyFromFocus(s)
	s.rev = ui.NewSignal(uint64(0))
	s.expandedSig = ui.NewSignal(s.ExpandedKey)
	s.confirmSig = ui.NewSignal(s.ConfirmClearKey)
	s.focusSig = ui.NewSignal(s.FocusField)
	s.savedKeySig = ui.NewSignal(s.LastSavedKey)
	s.draftSigs = make(map[websearch.KeyID]*ui.Signal[string], len(websearch.KeyIDs))
	s.showPlainSigs = make(map[websearch.KeyID]*ui.Signal[bool], len(websearch.KeyIDs))
	for _, id := range websearch.KeyIDs {
		s.draftSigs[id] = ui.NewSignal(s.DraftKeys[id])
		s.showPlainSigs[id] = ui.NewSignal(s.ShowPlain[id])
	}
}

// Notify 将外部直接修改的普通字段同步到 MyGo 1.0 响应式信号并触发视图更新。
func (s *WebSearchState) Notify() {
	if s == nil {
		return
	}
	s.ensureSignals()
	syncExpandedKeyFromFocus(s)
	s.expandedSig.Set(s.ExpandedKey)
	s.confirmSig.Set(s.ConfirmClearKey)
	s.focusSig.Set(s.FocusField)
	s.savedKeySig.Set(s.LastSavedKey)
	for _, id := range websearch.KeyIDs {
		s.draftSigs[id].Set(s.DraftKeys[id])
		s.showPlainSigs[id].Set(s.ShowPlain[id])
	}
	s.rev.Set(s.rev.Peek() + 1)
}

func (s *WebSearchState) bumpRev() {
	if s == nil {
		return
	}
	s.ensureSignals()
	s.rev.Set(s.rev.Peek() + 1)
}

func (s *WebSearchState) setExpanded(id websearch.KeyID) {
	s.ensureSignals()
	s.ExpandedKey = id
	s.expandedSig.Set(id)
}

func (s *WebSearchState) setFocus(val string) {
	s.ensureSignals()
	s.FocusField = val
	s.focusSig.Set(val)
}

func (s *WebSearchState) setConfirmClear(id websearch.KeyID) {
	s.ensureSignals()
	s.ConfirmClearKey = id
	s.confirmSig.Set(id)
}

func (s *WebSearchState) setDraft(id websearch.KeyID, val string) {
	s.ensureSignals()
	s.DraftKeys[id] = val
	if sig := s.draftSigs[id]; sig != nil {
		sig.Set(val)
	}
}

func (s *WebSearchState) setShowPlain(id websearch.KeyID, on bool) {
	s.ensureSignals()
	s.ShowPlain[id] = on
	if sig := s.showPlainSigs[id]; sig != nil {
		sig.Set(on)
	}
}

func (s *WebSearchState) markKeySaved(c *ui.Context, id websearch.KeyID) {
	s.ensureSignals()
	s.cancelSavedTimer()
	s.LastSavedKey = id
	if c != nil {
		s.LastSavedAt = c.Now()
		s.savedCancel = c.After(keySavedFeedbackDuration, func() {
			if s.LastSavedKey == id {
				s.LastSavedKey = ""
				s.LastSavedAt = time.Time{}
				s.savedKeySig.Set("")
			}
			s.savedCancel = nil
		})
	} else {
		s.LastSavedAt = time.Now()
	}
	s.savedKeySig.Set(id)
}

func (s *WebSearchState) cancelSavedTimer() {
	if s == nil || s.savedCancel == nil {
		return
	}
	s.savedCancel()
	s.savedCancel = nil
}

// Invalidate 失效脱敏视图缓存，下次渲染重新从 SettingsStore 读取。
func (s *WebSearchState) Invalidate() {
	if s == nil {
		return
	}
	s.Loaded = false
	if s.rev != nil {
		s.bumpRev()
	}
}

// HasChildOverlay 报告当前是否打开了密钥清除确认弹窗。
func (s *WebSearchState) HasChildOverlay() bool {
	return s != nil && s.ConfirmClearKey != ""
}

// ResetOverlays 清理弹窗与输入框焦点状态。
func (s *WebSearchState) ResetOverlays() {
	if s == nil {
		return
	}
	s.cancelSavedTimer()
	s.ConfirmClearKey = ""
	s.FocusField = ""
	s.ExpandedKey = ""
	if s.rev != nil {
		s.Notify()
	}
}

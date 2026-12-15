// presets.go 管理本机 <dataDir>/prompt/ 下的身份与准则预设、内置覆盖副本、跨语言防重名校验与会话首句冻结持久化。
package prompt

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"plume/internal/infra/locales"
)

const (
	// LimitNameRunes 限制自定义预设名称的最大字符数（按 Unicode 码点计）。
	LimitNameRunes = 60
	// LimitIdentityBytes 限制身份描述的最大 UTF-8 字节数（4 KiB）。
	LimitIdentityBytes = 4 * 1024
	// LimitGuidelinesBytes 限制做事准则的最大 UTF-8 字节数（32 KiB）。
	LimitGuidelinesBytes = 32 * 1024
)

var safeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// IsSafePresetID 校验预设或会话 ID 是否仅含字母、数字、下划线与短横线，防路径穿越。
func IsSafePresetID(id string) bool {
	return safeIDPattern.MatchString(id)
}

// PresetItem 是返回给设置页展示的单套身份与准则视图。
type PresetItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Builtin    bool   `json:"builtin"`
	Modified   bool   `json:"modified"`
	Identity   string `json:"identity"`
	Guidelines string `json:"guidelines"`
}

// PresetProblem 描述当前选中的自定义预设损坏或丢失时的回退原因。
type PresetProblem struct {
	ID     string `json:"id"`
	Reason string `json:"reason"` // "missing" | "invalid"
}

// PresetsView 是设置 › 个性化加载预设列表时的完整快照。
type PresetsView struct {
	Selected string         `json:"selected"`
	Presets  []PresetItem   `json:"presets"`
	Problem  *PresetProblem `json:"problem,omitempty"`
}

// SavePresetInput 表示新建或更新一套身份与准则的提交数据。
type SavePresetInput struct {
	ID         string
	Name       string
	Identity   string
	Guidelines string
}

type selectedFile struct {
	ID string `json:"id"`
}

type overrideFile struct {
	Identity   string `json:"identity"`
	Guidelines string `json:"guidelines"`
}

type customPresetFile struct {
	Name       string `json:"name"`
	Identity   string `json:"identity"`
	Guidelines string `json:"guidelines"`
}

// heldPersona 锁定首条消息使用的身份与准则，External 只保存外部引擎需要追加的内容。
type heldPersona struct {
	Persona
	External Persona `json:"external,omitzero"`
}

// PresetStore 线程安全地管理本机 <dataDir>/prompt/ 预设存储与会话首句冻结缓存。
type PresetStore struct {
	mu      sync.Mutex
	root    string
	trashFn func(string) error
	held    map[string]heldPersona
}

// NewPresetStore 在 dataDir/prompt 下构造身份预设存储（trashFn 可选，为空时退回 os.Remove）。
func NewPresetStore(dataDir string, trashFn func(string) error) *PresetStore {
	return &PresetStore{
		root:    filepath.Join(strings.TrimSpace(dataDir), "prompt"),
		trashFn: trashFn,
		held:    map[string]heldPersona{},
	}
}

func (s *PresetStore) selectedPath() string { return filepath.Join(s.root, "selected.json") }
func (s *PresetStore) overridePath(id string) string {
	return filepath.Join(s.root, "overrides", id+".json")
}
func (s *PresetStore) customPath(id string) string {
	return filepath.Join(s.root, "presets", id+".json")
}
func (s *PresetStore) sessionPath(sid string) string {
	return filepath.Join(s.root, "personas", sid+".json")
}

// View 读取当前全部内置（含修改态）与自定义预设列表、选中项及回退问题。
func (s *PresetStore) View() PresetsView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked()
}

// Resolve 解析新会话应当使用的身份与准则，若选中自定义预设缺失或损坏则自动回退 "general"。
func (s *PresetStore) Resolve() (Persona, string, *PresetProblem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.viewLocked()
	for _, it := range v.Presets {
		if it.ID == v.Selected {
			return Persona{Identity: it.Identity, Guidelines: it.Guidelines}, it.ID, v.Problem
		}
	}
	p, _ := BuiltinPersona("general")
	return p, "general", v.Problem
}

// Select 切换新会话默认使用的预设 ID。
func (s *PresetStore) Select(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !IsSafePresetID(id) {
		return errors.New(locales.PromptPresetErrNotFound())
	}
	v := s.viewLocked()
	found := false
	for _, it := range v.Presets {
		if it.ID == id {
			found = true
			break
		}
	}
	if !found {
		return errors.New(locales.PromptPresetErrNotFound())
	}
	return writeJSONAtomic(s.selectedPath(), selectedFile{ID: id})
}

// Save 新建或修改一套预设（内置写 overrides/<id>.json 且改回原文时自动删覆写；自定义写 presets/<id>.json）。
func (s *PresetStore) Save(in SavePresetInput) (PresetItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	identity := strings.TrimSpace(in.Identity)
	guidelines := strings.TrimSpace(in.Guidelines)
	if identity == "" {
		return PresetItem{}, errors.New(locales.PromptPresetErrIdentityEmpty())
	}
	if len(identity) > LimitIdentityBytes {
		return PresetItem{}, errors.New(locales.PromptPresetErrTooLarge(locales.PromptPresetIdentityLabel(), LimitIdentityBytes/1024))
	}
	if len(guidelines) > LimitGuidelinesBytes {
		return PresetItem{}, errors.New(locales.PromptPresetErrTooLarge(locales.PromptPresetGuidelinesLabel(), LimitGuidelinesBytes/1024))
	}

	id := strings.TrimSpace(in.ID)
	if base, isBuiltin := BuiltinPersona(id); isBuiltin {
		if identity == strings.TrimSpace(base.Identity) && guidelines == strings.TrimSpace(base.Guidelines) {
			if err := os.Remove(s.overridePath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return PresetItem{}, err
			}
			it, _ := s.builtinItemLocked(id)
			return it, nil
		}
		if err := writeJSONAtomic(s.overridePath(id), overrideFile{Identity: identity, Guidelines: guidelines}); err != nil {
			return PresetItem{}, err
		}
		it, _ := s.builtinItemLocked(id)
		return it, nil
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return PresetItem{}, errors.New(locales.PromptPresetErrNameEmpty())
	}
	if utf8.RuneCountInString(name) > LimitNameRunes {
		return PresetItem{}, errors.New(locales.PromptPresetErrNameTooLong(LimitNameRunes))
	}
	if s.isNameTakenLocked(name, id) {
		return PresetItem{}, errors.New(locales.PromptPresetErrNameTaken(name))
	}

	if id == "" {
		for range 8 {
			cand := newCustomPresetID()
			if _, err := os.Lstat(s.customPath(cand)); errors.Is(err, os.ErrNotExist) {
				id = cand
				break
			}
		}
		if id == "" {
			id = newCustomPresetID()
		}
	} else {
		if !IsSafePresetID(id) {
			return PresetItem{}, errors.New(locales.PromptPresetErrNotFound())
		}
		if _, err := os.Lstat(s.customPath(id)); err != nil {
			return PresetItem{}, errors.New(locales.PromptPresetErrNotFound())
		}
	}
	if err := writeJSONAtomic(s.customPath(id), customPresetFile{Name: name, Identity: identity, Guidelines: guidelines}); err != nil {
		return PresetItem{}, err
	}
	return PresetItem{ID: id, Name: name, Identity: identity, Guidelines: guidelines}, nil
}

// Reset 删除指定内置预设的覆盖副本，恢复跟随应用内置版本。
func (s *PresetStore) Reset(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := BuiltinPersona(id); !ok {
		return errors.New(locales.PromptPresetErrNotFound())
	}
	err := os.Remove(s.overridePath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Remove 删除自定义预设：若当前正选中它则先回退选中 "general"，放锁后再将文件移入废纸篓或删除避免阻塞。
func (s *PresetStore) Remove(id string) error {
	id = strings.TrimSpace(id)
	s.mu.Lock()
	if _, ok := BuiltinPersona(id); ok {
		s.mu.Unlock()
		return errors.New(locales.PromptPresetErrBuiltinNotRemovable())
	}
	if !IsSafePresetID(id) {
		s.mu.Unlock()
		return errors.New(locales.PromptPresetErrNotFound())
	}
	p := s.customPath(id)
	if _, err := os.Lstat(p); err != nil {
		s.mu.Unlock()
		return errors.New(locales.PromptPresetErrNotFound())
	}
	if curSel, _ := s.readSelectedLocked(); curSel == id {
		if err := writeJSONAtomic(s.selectedPath(), selectedFile{ID: "general"}); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	trashFn := s.trashFn
	s.mu.Unlock()

	if trashFn != nil {
		return trashFn(p)
	}
	return os.Remove(p)
}

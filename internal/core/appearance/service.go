// service.go 实现宿主外观底座的并发安全单一事实源：静态第三方皮肤注册表、单槽运行期覆写、
// 原子落盘冷启动缓存（<DataDir>/appearance/state.json）以及三态插件目录对账。
package appearance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"plume/internal/core/appearance/background"
	"plume/internal/infra/storage/atomicfile"
)

const maxStateFileBytes = 8 * 1024 * 1024

type persistedState struct {
	Version       int                `json:"version"`
	Source        OverrideSourceKind `json:"source"`
	OwnerPluginID string             `json:"ownerPluginId,omitempty"`
	Skin          *ResolvedSkin      `json:"skin,omitempty"`
}

// Service 是 Plume 宿主外观的唯一并发安全事实源。
// 所有持久化写入均在提交内存状态前完成原子落盘，且变更回调严格在释放锁后触发。
type Service struct {
	filePath string

	mu            sync.Mutex
	catalogState  CatalogState
	staticByOwner map[string][]StaticSkin
	staticSkins   []StaticSkin
	active        ActiveState
	loadErr       error
	onChange      func(View)
}

// NewService 在 <dataDir>/appearance/state.json 初始化宿主外观服务；
// 若磁盘文件损坏，返回带 LoadErr 的可用服务且绝不覆盖原文件。
func NewService(dataDir string, onChange func(View)) *Service {
	file := ""
	if strings.TrimSpace(dataDir) != "" {
		file = filepath.Join(strings.TrimSpace(dataDir), "appearance", "state.json")
	}
	s := &Service{
		filePath:     file,
		catalogState: CatalogPending,
		active:       ActiveState{Source: SourceNone},
		onChange:     onChange,
	}
	_ = s.Reload()
	return s
}

// SetOnChange 更新外观状态变更回调。
func (s *Service) SetOnChange(fn func(View)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// LoadErr 返回最近一次读盘错误；正常或文件不存在时为 nil。
func (s *Service) LoadErr() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadErr
}

// View 返回当前外观状态的不可变深拷贝快照。
func (s *Service) View() View {
	if s == nil {
		return View{Active: ActiveState{Source: SourceNone}, CatalogState: CatalogPending}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

// Reload 从磁盘重新读取冷启动覆写快照；缺失视为 SourceNone，损坏时保留原文件并记录 LoadErr。
func (s *Service) Reload() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.filePath == "" {
		s.active = ActiveState{Source: SourceNone}
		s.loadErr = nil
		return nil
	}
	st, err := readPersistedState(s.filePath)
	if err != nil {
		s.loadErr = err
		return err
	}
	s.loadErr = nil
	nextRev := s.active.Revision + 1
	s.active = ActiveState{
		Source:        st.Source,
		OwnerPluginID: st.OwnerPluginID,
		Revision:      nextRev,
		Skin:          st.Skin,
	}
	return nil
}

// SetStaticSkins 原子替换指定外部插件贡献的只读静态皮肤列表（仅内存态，不写盘）。
// 若当前正激活该插件下已被移除的静态皮肤，则自动回退至 SourceNone 并持久化。
func (s *Service) SetStaticSkins(owner string, skins []StaticSkin) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(owner)
	if pid == "" {
		return
	}
	var valid []StaticSkin
	for _, sk := range skins {
		if !IsExternalSkinID(sk.ID) {
			continue
		}
		validated, err := ValidateResolvedSkin(sk.Skin)
		if err != nil {
			continue
		}
		cp := StaticSkin{
			ID:             validated.ID,
			PluginID:       pid,
			ManifestSkinID: strings.TrimSpace(sk.ManifestSkinID),
			Name:           validated.Name,
			Base:           validated.Base,
			Skin:           validated,
		}
		valid = append(valid, cp)
	}

	var (
		snap View
		cb   func(View)
	)
	s.mu.Lock()
	if s.staticByOwner == nil {
		s.staticByOwner = make(map[string][]StaticSkin)
	}
	hadPrev := len(s.staticByOwner[pid]) > 0
	if len(valid) == 0 {
		if !hadPrev {
			s.mu.Unlock()
			return
		}
		delete(s.staticByOwner, pid)
	} else {
		s.staticByOwner[pid] = valid
	}
	s.rebuildStaticLocked()

	if s.active.Source == SourceStatic && s.active.OwnerPluginID == pid && s.active.Skin != nil {
		if refreshed, ok := s.findStaticLocked(s.active.Skin.ID); ok {
			cp := refreshed.Skin.Clone()
			s.active.Skin = &cp
			s.active.Revision++
			// 静态皮肤变体仍在但色板更新时，尽量同步最新缓存快照（忽略失败不阻塞 UI 热更新）。
			_ = s.persistLocked(s.active)
		} else {
			next := ActiveState{Source: SourceNone, Revision: s.active.Revision + 1}
			if err := s.persistLocked(next); err == nil {
				s.active = next
			} else {
				// 即使磁盘不可写也必须在内存中回退失效静态皮肤，避免渲染过期引用。
				s.active = next
			}
		}
	}
	snap = s.snapshotLocked()
	cb = s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// SelectStaticSkin 激活宿主静态皮肤注册表中的指定皮肤 ID，持久化成功后再提交内存并通知订阅方。
func (s *Service) SelectStaticSkin(id string) (View, error) {
	if s == nil {
		return View{}, newCodeError(ErrMissingSkin, nil)
	}
	targetID := strings.TrimSpace(id)
	var (
		snap View
		cb   func(View)
	)
	s.mu.Lock()
	sk, ok := s.findStaticLocked(targetID)
	if !ok {
		s.mu.Unlock()
		return View{}, newCodeError(ErrMissingSkin, nil)
	}
	cp := sk.Skin.Clone()
	next := ActiveState{
		Source:        SourceStatic,
		OwnerPluginID: sk.PluginID,
		Revision:      s.active.Revision + 1,
		Skin:          &cp,
	}
	if err := s.persistLocked(next); err != nil {
		s.mu.Unlock()
		return View{}, err
	}
	s.loadErr = nil
	s.active = next
	snap = s.snapshotLocked()
	cb = s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap, nil
}

// SetRuntimeOverride 校验并提交指定属主插件的运行期外观覆写，持久化成功后再提交内存并递增 Revision。
func (s *Service) SetRuntimeOverride(ownerPluginID string, skin ResolvedSkin) (View, error) {
	if s == nil {
		return View{}, newCodeError(ErrInvalidSkin, fmt.Errorf("appearance service is nil"))
	}
	owner := strings.TrimSpace(ownerPluginID)
	if owner == "" {
		return View{}, newCodeError(ErrInvalidSkin, fmt.Errorf("empty owner plugin id"))
	}
	validated, err := ValidateResolvedSkin(skin)
	if err != nil {
		return View{}, err
	}
	var (
		snap View
		cb   func(View)
	)
	s.mu.Lock()
	cp := validated.Clone()
	next := ActiveState{
		Source:        SourceRuntime,
		OwnerPluginID: owner,
		Revision:      s.active.Revision + 1,
		Skin:          &cp,
	}
	if err := s.persistLocked(next); err != nil {
		s.mu.Unlock()
		return View{}, err
	}
	s.loadErr = nil
	s.active = next
	snap = s.snapshotLocked()
	cb = s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap, nil
}

// ClearOverride 撤下当前静态皮肤或运行期覆写并恢复为 SourceNone。
func (s *Service) ClearOverride() (View, error) {
	if s == nil {
		return View{}, nil
	}
	var (
		snap    View
		cb      func(View)
		changed bool
	)
	s.mu.Lock()
	if s.active.Source != SourceNone || s.active.Skin != nil {
		next := ActiveState{Source: SourceNone, Revision: s.active.Revision + 1}
		if err := s.persistLocked(next); err != nil {
			s.mu.Unlock()
			return View{}, err
		}
		s.loadErr = nil
		s.active = next
		changed = true
	}
	snap = s.snapshotLocked()
	cb = s.onChange
	s.mu.Unlock()
	if changed && cb != nil {
		cb(snap)
	}
	return snap, nil
}

// MarkCatalogFailed 标记外部插件目录加载失败：保留当前已持久化外观快照，绝不误清用户状态。
func (s *Service) MarkCatalogFailed() View {
	if s == nil {
		return View{Active: ActiveState{Source: SourceNone}, CatalogState: CatalogFailed}
	}
	s.mu.Lock()
	s.catalogState = CatalogFailed
	snap := s.snapshotLocked()
	cb := s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap
}

// ReconcileCatalog 在外部插件目录进入 CatalogReady 态后，核对当前激活外观的属主插件与静态变体是否仍然有效。
// 未启用/已卸载插件持有的覆写会自动回退至 SourceNone；正常空闲回收（进程退出但插件仍启用）不会触发回退。
func (s *Service) ReconcileCatalog(installedEnabled map[string]bool) (View, error) {
	if s == nil {
		return View{}, nil
	}
	var (
		snap    View
		cb      func(View)
		changed bool
	)
	s.mu.Lock()
	prevCatalog := s.catalogState
	s.catalogState = CatalogReady
	needRevert := false
	switch s.active.Source {
	case SourceRuntime:
		owner := s.active.OwnerPluginID
		if owner != "" && owner != BuiltinStudioOwner && !installedEnabled[owner] {
			needRevert = true
		}
	case SourceStatic:
		owner := s.active.OwnerPluginID
		if owner == "" || !installedEnabled[owner] || s.active.Skin == nil {
			needRevert = true
		} else if _, ok := s.findStaticLocked(s.active.Skin.ID); !ok {
			needRevert = true
		}
	}
	if needRevert {
		next := ActiveState{Source: SourceNone, Revision: s.active.Revision + 1}
		if err := s.persistLocked(next); err != nil {
			s.mu.Unlock()
			return View{}, err
		}
		s.active = next
		changed = true
	}
	if prevCatalog != CatalogReady {
		changed = true
	}
	snap = s.snapshotLocked()
	cb = s.onChange
	s.mu.Unlock()
	if changed && cb != nil {
		cb(snap)
	}
	return snap, nil
}

// ActiveBackdropFiles 返回当前全局背景与激活皮肤背景共同引用的全部有效壁纸文件名集合，供孤儿清理统一保活。
func (s *Service) ActiveBackdropFiles(globalFile string) []string {
	var skinBG *background.SkinBackground
	if s != nil {
		s.mu.Lock()
		if s.active.Skin != nil {
			skinBG = s.active.Skin.Background.Clone()
		}
		s.mu.Unlock()
	}
	return background.ActiveBackdropFiles(globalFile, skinBG)
}

func (s *Service) snapshotLocked() View {
	out := View{
		Active:       s.active.Clone(),
		CatalogState: s.catalogState,
	}
	if len(s.staticSkins) > 0 {
		out.StaticSkins = make([]StaticSkin, len(s.staticSkins))
		for i, sk := range s.staticSkins {
			out.StaticSkins[i] = sk.Clone()
		}
	}
	return out
}

func (s *Service) rebuildStaticLocked() {
	if len(s.staticByOwner) == 0 {
		s.staticSkins = nil
		return
	}
	owners := make([]string, 0, len(s.staticByOwner))
	total := 0
	for owner, list := range s.staticByOwner {
		owners = append(owners, owner)
		total += len(list)
	}
	sort.Strings(owners)
	out := make([]StaticSkin, 0, total)
	for _, owner := range owners {
		for _, sk := range s.staticByOwner[owner] {
			out = append(out, sk.Clone())
		}
	}
	s.staticSkins = out
}

func (s *Service) findStaticLocked(id string) (StaticSkin, bool) {
	for _, sk := range s.staticSkins {
		if sk.ID == id {
			return sk, true
		}
	}
	return StaticSkin{}, false
}

func (s *Service) persistLocked(next ActiveState) error {
	if s.filePath == "" {
		return nil
	}
	payload := persistedState{
		Version:       1,
		Source:        next.Source,
		OwnerPluginID: next.OwnerPluginID,
	}
	if next.Skin != nil {
		cp := next.Skin.Clone()
		payload.Skin = &cp
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o700); err != nil {
		return err
	}
	return atomicfile.WritePrivate(s.filePath, raw)
}

func readPersistedState(path string) (persistedState, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return persistedState{Version: 1, Source: SourceNone}, nil
		}
		return persistedState{}, newCodeError(ErrInvalidStateFile, err)
	}
	if info.Size() > maxStateFileBytes {
		return persistedState{}, newCodeError(ErrInvalidStateFile, fmt.Errorf("state file exceeds %d bytes", maxStateFileBytes))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return persistedState{}, newCodeError(ErrInvalidStateFile, err)
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return persistedState{}, newCodeError(ErrInvalidStateFile, err)
	}
	if st.Version != 1 {
		return persistedState{}, newCodeError(ErrInvalidStateFile, fmt.Errorf("unsupported version %d", st.Version))
	}
	switch st.Source {
	case SourceNone, "":
		return persistedState{Version: 1, Source: SourceNone}, nil
	case SourceStatic, SourceRuntime:
		if st.Skin == nil {
			return persistedState{}, newCodeError(ErrInvalidStateFile, fmt.Errorf("missing skin payload for source %q", st.Source))
		}
		validated, err := ValidateResolvedSkin(*st.Skin)
		if err != nil {
			return persistedState{}, newCodeError(ErrInvalidStateFile, err)
		}
		st.Skin = &validated
		return st, nil
	default:
		return persistedState{}, newCodeError(ErrInvalidStateFile, fmt.Errorf("unknown source %q", st.Source))
	}
}

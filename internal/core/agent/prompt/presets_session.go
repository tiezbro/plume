// presets_session.go 实现会话首句身份锁定、子/分叉沿用、孤儿清理以及预设目录扫描与原子落盘辅助。
package prompt

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"plume/internal/infra/locales"
	"plume/internal/infra/storage/atomicfile"
)

// ForRequest 返回会话当前应使用的身份与准则：优先内存/磁盘锁定副本，其次沿用来源会话，最后取默认预设；persist=true 时落盘锁定。
func (s *PresetStore) ForRequest(sessionID, parentID string, persist bool) Persona {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveForRequestLocked(sessionID, parentID, persist).Persona
}

func (s *PresetStore) resolveForRequestLocked(sessionID, parentID string, persist bool) heldPersona {
	if held, ok := s.readSessionPersonaLocked(sessionID); ok {
		return held
	}

	chosen, inherited := s.readSessionPersonaLocked(parentID)
	if !inherited {
		v := s.viewLocked()
		for _, it := range v.Presets {
			if it.ID != v.Selected {
				continue
			}
			chosen.Persona = Persona{Identity: it.Identity, Guidelines: it.Guidelines}
			if !it.Builtin || it.Modified {
				chosen.External = chosen.Persona
			}
			break
		}
		if chosen.Identity == "" {
			chosen.Persona, _ = BuiltinPersona("general")
		}
	}

	if persist && sessionID != "" && IsSafePresetID(sessionID) {
		s.held[sessionID] = chosen
		if err := writeJSONAtomic(s.sessionPath(sessionID), chosen); err != nil {
			log.Printf("plume: persist session persona %q failed: %v", sessionID, err)
		}
	}
	return chosen
}

// Forget 在删除会话或撤回首条消息时清理对应的首句冻结身份文件与内存缓存。
func (s *PresetStore) Forget(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.held, sessionID)
	if IsSafePresetID(sessionID) {
		if err := os.Remove(s.sessionPath(sessionID)); err != nil && !os.IsNotExist(err) {
			log.Printf("plume: remove session persona %q failed: %v", sessionID, err)
		}
	}
}

// KeepOnly 在应用启动加载完会话列表后清理不再存在的孤儿会话身份文件（保留内存已持有项）。
func (s *PresetStore) KeepOnly(alive map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.root, "personas")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		sid := strings.TrimSuffix(e.Name(), ".json")
		if alive[sid] {
			continue
		}
		if _, inMem := s.held[sid]; inMem {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !os.IsNotExist(err) {
			log.Printf("plume: prune orphan persona %q failed: %v", sid, err)
		}
	}
}

func (s *PresetStore) viewLocked() PresetsView {
	items := make([]PresetItem, 0, len(BuiltinIDs)+4)
	brokenOverrides := map[string]bool{}
	for _, id := range BuiltinIDs {
		it, broken := s.builtinItemLocked(id)
		items = append(items, it)
		if broken {
			brokenOverrides[id] = true
		}
	}
	customs := s.listCustomLocked()
	items = append(items, customs...)

	rawSel, selBroken := s.readSelectedLocked()
	if selBroken {
		return PresetsView{
			Selected: "general",
			Presets:  items,
			Problem:  &PresetProblem{ID: "selected.json", Reason: "invalid"},
		}
	}
	if rawSel == "" {
		rawSel = "general"
	}
	if _, ok := BuiltinPersona(rawSel); ok {
		var prob *PresetProblem
		if brokenOverrides[rawSel] {
			prob = &PresetProblem{ID: rawSel, Reason: "invalid"}
		}
		return PresetsView{Selected: rawSel, Presets: items, Problem: prob}
	}
	for _, c := range customs {
		if c.ID == rawSel {
			return PresetsView{Selected: rawSel, Presets: items}
		}
	}
	reason := "missing"
	if IsSafePresetID(rawSel) {
		if _, err := os.Stat(s.customPath(rawSel)); err == nil {
			reason = "invalid"
		}
	} else {
		reason = "invalid"
	}
	return PresetsView{
		Selected: "general",
		Presets:  items,
		Problem:  &PresetProblem{ID: rawSel, Reason: reason},
	}
}

func (s *PresetStore) builtinItemLocked(id string) (PresetItem, bool) {
	base, _ := BuiltinPersona(id)
	name := locales.PromptPresetGeneral()
	if id == "coding" {
		name = locales.PromptPresetCoding()
	}
	item := PresetItem{
		ID:         id,
		Name:       name,
		Builtin:    true,
		Identity:   base.Identity,
		Guidelines: base.Guidelines,
	}
	raw, err := os.ReadFile(s.overridePath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return item, false
		}
		return item, true
	}
	var ov overrideFile
	if err := json.Unmarshal(raw, &ov); err != nil {
		return item, true
	}
	ovID := strings.TrimSpace(ov.Identity)
	ovG := strings.TrimSpace(ov.Guidelines)
	if ovID == "" || len(ovID) > LimitIdentityBytes || len(ovG) > LimitGuidelinesBytes {
		return item, true
	}
	item.Identity = ovID
	item.Guidelines = ovG
	item.Modified = ovID != strings.TrimSpace(base.Identity) || ovG != strings.TrimSpace(base.Guidelines)
	return item, false
}

func (s *PresetStore) listCustomLocked() []PresetItem {
	dir := filepath.Join(s.root, "presets")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []PresetItem
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if !IsSafePresetID(id) {
			continue
		}
		if _, isBuiltin := BuiltinPersona(id); isBuiltin {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var cf customPresetFile
		if err := json.Unmarshal(raw, &cf); err != nil {
			continue
		}
		name := strings.TrimSpace(cf.Name)
		identity := strings.TrimSpace(cf.Identity)
		guidelines := strings.TrimSpace(cf.Guidelines)
		if name == "" || utf8.RuneCountInString(name) > LimitNameRunes || identity == "" || len(identity) > LimitIdentityBytes || len(guidelines) > LimitGuidelinesBytes {
			continue
		}
		out = append(out, PresetItem{ID: id, Name: name, Identity: identity, Guidelines: guidelines})
	}
	slices.SortFunc(out, func(a, b PresetItem) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *PresetStore) isNameTakenLocked(name, exceptID string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	reserved := []string{"通用", "general", "编程", "coding"}
	for _, r := range reserved {
		if norm == r {
			return true
		}
	}
	for _, c := range s.listCustomLocked() {
		if c.ID == exceptID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(c.Name)) == norm {
			return true
		}
	}
	return false
}

func (s *PresetStore) readSelectedLocked() (string, bool) {
	raw, err := os.ReadFile(s.selectedPath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", false
		}
		return "", true
	}
	var sf selectedFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return "", true
	}
	return strings.TrimSpace(sf.ID), false
}

func (s *PresetStore) readSessionPersonaLocked(sid string) (heldPersona, bool) {
	if held, ok := s.held[sid]; ok {
		return held, true
	}
	if !IsSafePresetID(sid) {
		return heldPersona{}, false
	}
	raw, err := os.ReadFile(s.sessionPath(sid))
	if err != nil {
		return heldPersona{}, false
	}
	var sp heldPersona
	if err := json.Unmarshal(raw, &sp); err != nil {
		return heldPersona{}, false
	}
	sp.Identity = strings.TrimSpace(sp.Identity)
	sp.Guidelines = strings.TrimSpace(sp.Guidelines)
	if sp.Identity == "" {
		return heldPersona{}, false
	}
	s.held[sid] = sp
	return sp, true
}

func newCustomPresetID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return "custom-" + hex.EncodeToString(buf[:])
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return atomicfile.WritePrivate(path, body)
}

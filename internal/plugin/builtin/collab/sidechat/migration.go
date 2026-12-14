// migration.go 负责侧边聊天启动期旧版 Settings/bindings.json/marks.json 一次性迁入插件 KV，
// 以及按存活会话列表对账清理已失效的绑定与阅读水位（始终保证已有 KV 优先不覆盖）。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *sideChatService) loadOrMigrateSettings(ctx context.Context, host *pluginsdk.Host) {
	var stored Settings
	found, err := loadKVJSON(ctx, host, kvKeySettings, &stored)
	if err == nil && found {
		stored.DefaultModelID = strings.TrimSpace(stored.DefaultModelID)
		s.mu.Lock()
		s.settings = stored
		s.mu.Unlock()
		return
	}

	var migrated Settings
	shouldPersist := false
	if s.seed != nil {
		migrated = Settings{
			DefaultModelID: strings.TrimSpace(s.seed.DefaultModelID),
		}
		if s.seed.ConfirmCloseTab != nil {
			v := *s.seed.ConfirmCloseTab
			migrated.ConfirmCloseTab = &v
		}
		shouldPersist = migrated.DefaultModelID != "" || migrated.ConfirmCloseTab != nil
	}
	s.mu.Lock()
	s.settings = migrated
	s.mu.Unlock()

	if shouldPersist && err == nil {
		// 首次启动且 KV 尚无设置记录时，仅迁移设置字段到插件持久化 KV，Seed* 字段标记 json:"-" 绝不入库。
		_ = saveKVJSON(ctx, host, kvKeySettings, migrated)
	}
}

func (s *sideChatService) restorePersistedState(ctx context.Context, host *pluginsdk.Host) {
	migratedBindings := s.loadOrMigrateBindings(ctx, host)
	migratedMarks := s.loadOrMigrateMarks(ctx, host)
	prunedBindings, prunedMarks := s.reconcileAgainstLiveSessions(ctx, host)

	if migratedBindings || prunedBindings > 0 {
		_ = s.persistBindings(ctx, host)
	}
	if migratedMarks || prunedMarks > 0 {
		_ = s.persistMarks(ctx, host)
	}
}

func (s *sideChatService) loadOrMigrateBindings(ctx context.Context, host *pluginsdk.Host) bool {
	var bindSnap persistedBindings
	found, err := loadKVJSON(ctx, host, kvKeyBindings, &bindSnap)
	if err == nil && found {
		s.mu.Lock()
		s.bindings.restore(bindSnap)
		s.mu.Unlock()
		return false
	}
	if err != nil || s.seed == nil || len(bytes.TrimSpace(s.seed.SeedBindingsJSON)) == 0 {
		return false
	}
	parsed, ok := decodeSeedBindingsJSON(s.seed.SeedBindingsJSON)
	if !ok {
		return false
	}
	s.mu.Lock()
	s.bindings.restore(parsed)
	s.mu.Unlock()
	return true
}

func (s *sideChatService) loadOrMigrateMarks(ctx context.Context, host *pluginsdk.Host) bool {
	var markSnap map[string]ReadMark
	found, err := loadKVJSON(ctx, host, kvKeyMarks, &markSnap)
	if err == nil && found {
		s.mu.Lock()
		for sid, mk := range markSnap {
			if strings.TrimSpace(sid) != "" && strings.TrimSpace(mk.ParentID) != "" {
				s.marks[strings.TrimSpace(sid)] = mk
			}
		}
		s.mu.Unlock()
		return false
	}
	if err != nil || s.seed == nil || len(bytes.TrimSpace(s.seed.SeedMarksJSON)) == 0 {
		return false
	}
	var seedMarks map[string]ReadMark
	if json.Unmarshal(s.seed.SeedMarksJSON, &seedMarks) != nil {
		return false
	}
	s.mu.Lock()
	for sid, mk := range seedMarks {
		sid = strings.TrimSpace(sid)
		mk.ParentID = strings.TrimSpace(mk.ParentID)
		if sid != "" && mk.ParentID != "" {
			s.marks[sid] = mk
		}
	}
	s.mu.Unlock()
	return true
}

// decodeSeedBindingsJSON 兼容解析旧版 c9e681b7 bindings.json（map[tabID]{side,parent}）
// 以及新版 persistedBindings 快照结构。
func decodeSeedBindingsJSON(raw []byte) (persistedBindings, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return persistedBindings{}, false
	}

	var modern persistedBindings
	if json.Unmarshal(trimmed, &modern) == nil && len(modern.Items) > 0 {
		return modern, true
	}

	type legacyBinding struct {
		Side   *string `json:"side"`
		Parent string  `json:"parent"`
	}
	var legacy map[string]legacyBinding
	if json.Unmarshal(trimmed, &legacy) != nil {
		return persistedBindings{}, false
	}
	keys := make([]string, 0, len(legacy))
	for k := range legacy {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := persistedBindings{
		Order:        make([]string, 0, len(keys)),
		Items:        make(map[string]tabBinding, len(keys)),
		ActiveParent: make(map[string]string),
	}
	for _, tid := range keys {
		ent := legacy[tid]
		tid = strings.TrimSpace(tid)
		pid := strings.TrimSpace(ent.Parent)
		if tid == "" || pid == "" {
			continue
		}
		sideID := ""
		if ent.Side != nil {
			sideID = strings.TrimSpace(*ent.Side)
		}
		out.Order = append(out.Order, tid)
		out.Items[tid] = tabBinding{
			TabID:    tid,
			ParentID: pid,
			SideID:   sideID,
		}
		if _, exists := out.ActiveParent[pid]; !exists {
			out.ActiveParent[pid] = tid
		}
	}
	return out, true
}

func (s *sideChatService) reconcileAgainstLiveSessions(ctx context.Context, host *pluginsdk.Host) (prunedBindings, prunedMarks int) {
	s.mu.Lock()
	hasBindings := len(s.bindings.items) > 0
	hasMarks := len(s.marks) > 0
	s.mu.Unlock()
	if !hasBindings && !hasMarks {
		return 0, 0
	}

	sessions, err := listAllSessions(ctx, host)
	if err != nil {
		return 0, 0
	}
	live := make(map[string]sessionMeta, len(sessions))
	for _, sm := range sessions {
		if id := strings.TrimSpace(sm.ID); id != "" {
			live[id] = sm
		}
	}

	owner := s.ownerID()
	s.mu.Lock()
	prunedBindings = s.bindings.keepOnly(live, owner)
	for sideID, mk := range s.marks {
		sm, sideOK := live[sideID]
		_, parentOK := live[mk.ParentID]
		if !sideOK || !parentOK || !sm.isSideChatChild(owner) {
			delete(s.marks, sideID)
			prunedMarks++
		}
	}
	s.mu.Unlock()
	return prunedBindings, prunedMarks
}

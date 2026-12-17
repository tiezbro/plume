// session_scope.go 实现基于 SurfaceID 前缀（session:<sessionId>:<key>）的原生轻槽位会话作用域解析与按会话合批发布。
package uibatch

import (
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

const sessionSurfacePrefix = "session:"

// ParseSessionScopeFromSurfaceID 从 ui.publish 的 surfaceId 中解析可选会话作用域：
// 非 "session:" 前缀返回 ("", true) 表示全局作用域；
// 带 "session:" 前缀时仅接受严格合法的 "session:<sessionId>:<surfaceKey>" 格式（两段均非空且不含空白或控制字符），
// 格式非法时返回 ("", false)，由调用方拒收而绝不静默降级为全局作用域。
func ParseSessionScopeFromSurfaceID(surfaceID string) (string, bool) {
	trimmed := strings.TrimSpace(surfaceID)
	if !strings.HasPrefix(trimmed, sessionSurfacePrefix) {
		return "", true
	}
	if trimmed != surfaceID {
		return "", false
	}
	rest := surfaceID[len(sessionSurfacePrefix):]
	sid, tail, ok := strings.Cut(rest, ":")
	if !ok || sid == "" || tail == "" {
		return "", false
	}
	if hasWhitespaceOrControl(sid) || hasWhitespaceOrControl(tail) {
		return "", false
	}
	return sid, true
}

func hasWhitespaceOrControl(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

func clearedEntryBytes(k docKey, rawBytes int) int {
	keyBytes := len(k.pluginID) + len(k.generation) + len(k.surfaceID) + len(k.sessionID) + len(k.docID) + 32
	if rawBytes > 0 && rawBytes < keyBytes {
		return rawBytes
	}
	return keyBytes
}

// PublishForSession 按精确五元键合并或插入经验证 UI 文档，保留原始 surfaceID 与 slotID。
// 当会话私有文档（sessionID 非空）或全局 SlotComposerAbove 文档标记为 Disabled 且无节点时，
// 视作清空该槽位：删除活跃文档并在同代际内记住清空 revision，防止旧版本复活；
// 保留的清空水位记录计入每插件配额与总字节预算，在 InvalidatePlugin 或 Close 时一并回收。
func (b *UIBatch) PublishForSession(
	pluginID, displayName, generation, surfaceID, sessionID, slotID string,
	revision uint64,
	doc uischema.Document,
	rawBytes int,
) bool {
	if pluginID == "" || generation == "" || revision < 1 || revision > uischema.MaxRevision || rawBytes <= 0 || rawBytes > uischema.MaxDocumentBytesForSlot(doc.Slot) {
		b.recordDrop()
		return false
	}
	if err := doc.Validate(); err != nil {
		b.recordDrop()
		return false
	}
	sid := strings.TrimSpace(sessionID)
	parsedSID, scopeOK := ParseSessionScopeFromSurfaceID(surfaceID)
	if !scopeOK || (parsedSID != "" && parsedSID != sid) {
		b.recordDrop()
		return false
	}
	surfID := strings.TrimSpace(surfaceID)
	slID := strings.TrimSpace(slotID)

	b.mu.Lock()
	if b.closed {
		b.dropped++
		b.mu.Unlock()
		return false
	}
	if gens := b.revokedGen[pluginID]; gens != nil {
		if _, dead := gens[generation]; dead {
			b.dropped++
			b.mu.Unlock()
			return false
		}
	}

	k := docKey{
		pluginID:   pluginID,
		generation: generation,
		surfaceID:  surfID,
		sessionID:  sid,
		docID:      doc.ID,
	}
	// 因为全局 composer_above、modal、sidebar_footer_item 与会话私有槽位均以 Disabled=true 且空 Nodes 表达清空，
	// 而 welcome_line/行内芯片仍依赖保留 Disabled 文档区分就绪或灰态，所以仅对上述槽位记为清空墓碑防旧版复活。
	clearDoc := (sid != "" || doc.Slot == uischema.SlotComposerAbove || doc.Slot == uischema.SlotModal || doc.Slot == uischema.SlotSidebarFooter) &&
		doc.Disabled && len(doc.Nodes) == 0

	if prev, exists := b.docs[k]; exists {
		if revision <= prev.pub.Revision {
			b.dropped++
			b.mu.Unlock()
			return false
		}
		if clearDoc {
			tombSize := clearedEntryBytes(k, rawBytes)
			nextTotal := b.totalBytes - prev.size + tombSize
			if nextTotal > MaxTotalPendingUIBytes {
				b.dropped++
				b.mu.Unlock()
				return false
			}
			delete(b.docs, k)
			b.clearedDocs[k] = clearedDoc{revision: revision, size: tombSize}
			b.totalBytes = nextTotal
			b.dirty = true
			dispatchNow := b.scheduleLocked()
			b.mu.Unlock()
			if dispatchNow {
				b.deliver(b.flush)
			}
			return true
		}
		nextTotal := b.totalBytes - prev.size + rawBytes
		if nextTotal > MaxTotalPendingUIBytes {
			b.dropped++
			b.mu.Unlock()
			return false
		}
		b.docs[k] = storedDoc{
			pub: PublishedDocument{
				PluginID:    pluginID,
				DisplayName: displayName,
				Generation:  generation,
				SurfaceID:   surfID,
				SlotID:      slID,
				SessionID:   sid,
				Revision:    revision,
				Document:    doc.Clone(),
			},
			size: rawBytes,
		}
		b.totalBytes = nextTotal
	} else if prevCleared, wasCleared := b.clearedDocs[k]; wasCleared {
		if revision <= prevCleared.revision {
			b.dropped++
			b.mu.Unlock()
			return false
		}
		if clearDoc {
			b.clearedDocs[k] = clearedDoc{revision: revision, size: prevCleared.size}
			b.mu.Unlock()
			return true
		}
		nextTotal := b.totalBytes - prevCleared.size + rawBytes
		if nextTotal > MaxTotalPendingUIBytes {
			b.dropped++
			b.mu.Unlock()
			return false
		}
		delete(b.clearedDocs, k)
		b.docs[k] = storedDoc{
			pub: PublishedDocument{
				PluginID:    pluginID,
				DisplayName: displayName,
				Generation:  generation,
				SurfaceID:   surfID,
				SlotID:      slID,
				SessionID:   sid,
				Revision:    revision,
				Document:    doc.Clone(),
			},
			size: rawBytes,
		}
		b.totalBytes = nextTotal
	} else {
		if clearDoc {
			tombSize := clearedEntryBytes(k, rawBytes)
			if b.perPluginCount[pluginID] >= MaxDocsPerPlugin || b.totalBytes+tombSize > MaxTotalPendingUIBytes {
				b.dropped++
				b.mu.Unlock()
				return false
			}
			b.clearedDocs[k] = clearedDoc{revision: revision, size: tombSize}
			b.perPluginCount[pluginID]++
			b.totalBytes += tombSize
			b.mu.Unlock()
			return true
		}
		if b.perPluginCount[pluginID] >= MaxDocsPerPlugin || b.totalBytes+rawBytes > MaxTotalPendingUIBytes {
			b.dropped++
			b.mu.Unlock()
			return false
		}
		b.docs[k] = storedDoc{
			pub: PublishedDocument{
				PluginID:    pluginID,
				DisplayName: displayName,
				Generation:  generation,
				SurfaceID:   surfID,
				SlotID:      slID,
				SessionID:   sid,
				Revision:    revision,
				Document:    doc.Clone(),
			},
			size: rawBytes,
		}
		b.perPluginCount[pluginID]++
		b.totalBytes += rawBytes
	}

	b.dirty = true
	dispatchNow := b.scheduleLocked()
	b.mu.Unlock()

	if dispatchNow {
		b.deliver(b.flush)
	}
	return true
}

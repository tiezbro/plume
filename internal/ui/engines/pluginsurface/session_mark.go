// session_mark.go 暴露纯 L2 值类型的侧栏会话行装饰快照查询（SessionRowDecoration），
// 兼容带 SessionMarkSpec 的新声明式文档与既有外部 session_mark 插件文档，避免 L3 侧栏直引 pkg/uischema。
package pluginsurface

import (
	"hash/fnv"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

// SessionMarkTone 表示侧栏会话行装饰的纯 L2 语义色调等级，与 theme.Palette 语义色阶一一对应。
type SessionMarkTone string

// ToneNeutral 等常量定义侧栏会话行装饰支持的语义色调枚举。
const (
	ToneNeutral SessionMarkTone = "neutral"
	ToneInfo    SessionMarkTone = "info"
	ToneSuccess SessionMarkTone = "success"
	ToneWarning SessionMarkTone = "warning"
	ToneDanger  SessionMarkTone = "danger"
)

// SessionRowDecoration 是侧栏单条会话行从 session_mark 原生轻槽位解析出的纯 L2 值快照。
type SessionRowDecoration struct {
	Active            bool
	Owner             string
	Tone              SessionMarkTone
	HasPill           bool
	PillText          string
	PillIcon          string
	PillTooltip       string
	PillMono          bool
	TrailingIcon      string
	TrailingTooltip   string
	HideLeadingStatus bool
	HideUpdatedAt     bool
	HideDefaultBadges bool
	RefreshAfterMs    int
}

// SessionRowDecoration 按优先级顺序查找匹配目标 sessionID 的有效 session_mark 侧栏行装饰快照。
// 匹配规则为 Document.ID == "row:"+sessionID 或 strings.TrimSpace(Document.Subtitle) == sessionID；
// 若文档携带 SessionMarkSpec 则按其精确映射，否则回落沿用既有外部 session_mark 插件映射语义。
func (st *State) SessionRowDecoration(sessionID string) (SessionRowDecoration, bool) {
	if st == nil {
		return SessionRowDecoration{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionRowDecoration{}, false
	}
	src := st.bySlot[uischema.SlotSessionMark]
	if len(src) == 0 {
		return SessionRowDecoration{}, false
	}
	rowDocID := "row:" + sid
	for _, surf := range src {
		if surf.Document.Disabled {
			continue
		}
		if surf.SessionID != "" && surf.SessionID != sid {
			continue
		}
		if surf.Document.ID != rowDocID && strings.TrimSpace(surf.Document.Subtitle) != sid {
			continue
		}
		return buildSessionRowDecoration(surf), true
	}
	return SessionRowDecoration{}, false
}

// SurfaceChange 描述一次 SetSurfaces 替换后各关注槽位的变化标记，供宿主按需通知 UI 域。
type SurfaceChange struct {
	SessionMarkChanged bool
	StartPaneChanged   bool
	AnySurfaceChanged  bool
}

// SetSurfacesWithChange 替换快照并返回 session_mark、start_pane 与非空轻槽位变更标记。
// 因为 rail_meter、environment_section、session_badge、composer_* 与 native_settings 等槽位
// 经 ExternalUIAdapter.surfaceSnapshot(RevPeek) 缓存并由 DomainPlugins 驱动重绘，
// 所以非空快照更新或清空后须把 AnySurfaceChanged 置为 true，避免宿主漏发刷新信号。
func (st *State) SetSurfacesWithChange(surfaces []Surface) SurfaceChange {
	if st == nil {
		return SurfaceChange{}
	}
	hadAny := len(st.surfaces) > 0
	prevMarkFP := st.SessionMarkFingerprint()
	prevStartFP := st.StartPaneFingerprint()
	st.SetSurfaces(surfaces)
	return SurfaceChange{
		SessionMarkChanged: st.SessionMarkFingerprint() != prevMarkFP,
		StartPaneChanged:   st.StartPaneFingerprint() != prevStartFP,
		AnySurfaceChanged:  hadAny || len(surfaces) > 0,
	}
}

// SessionMarkFingerprint 返回当前全部 session_mark 快照的确定性内容指纹，
// 供应用壳层在 SetSurfaces 更新后精确判定侧栏行装饰是否变化，避免无变更时误刷侧栏。
func (st *State) SessionMarkFingerprint() uint64 {
	if st == nil {
		return 0
	}
	src := st.bySlot[uischema.SlotSessionMark]
	if len(src) == 0 {
		return 0
	}
	h := fnv.New64a()
	writeStr := func(s string) {
		var b [8]byte
		n := uint64(len(s))
		for i := range b {
			b[i] = byte(n >> (i * 8))
		}
		_, _ = h.Write(b[:]) // hash.Hash.Write 永不返回错误
		_, _ = h.Write([]byte(s))
	}
	writeU64 := func(v uint64) {
		var b [8]byte
		for i := range b {
			b[i] = byte(v >> (i * 8))
		}
		_, _ = h.Write(b[:]) // hash.Hash.Write 永不返回错误
	}
	writeBool := func(v bool) {
		if v {
			_, _ = h.Write([]byte{1}) // hash.Hash.Write 永不返回错误
			return
		}
		_, _ = h.Write([]byte{0}) // hash.Hash.Write 永不返回错误
	}
	writeU64(uint64(len(src)))
	for _, surf := range src {
		doc := surf.Document
		writeStr(surf.Owner)
		writeStr(surf.Generation)
		writeStr(surf.SurfaceID)
		writeStr(surf.SessionID)
		writeU64(surf.Revision)
		writeStr(doc.ID)
		writeBool(doc.Disabled)
		writeStr(doc.Title)
		writeStr(doc.Subtitle)
		writeStr(doc.Badge)
		writeStr(doc.Icon)
		writeStr(doc.Tooltip)
		if sm := doc.SessionMark; sm != nil {
			writeBool(true)
			writeStr(string(sm.Tone))
			writeStr(sm.PillText)
			writeStr(sm.PillIcon)
			writeStr(sm.PillTooltip)
			writeBool(sm.PillMono)
			writeStr(sm.TrailingIcon)
			writeStr(sm.TrailingTooltip)
			writeBool(sm.HideLeadingStatus)
			writeBool(sm.HideUpdatedAt)
			writeBool(sm.HideDefaultBadges)
			writeU64(uint64(sm.RefreshAfterMs))
		} else {
			writeBool(false)
			if len(doc.Nodes) > 0 {
				writeStr(string(doc.Nodes[0].EffectiveTone()))
			}
		}
	}
	return h.Sum64()
}

func buildSessionRowDecoration(surf Surface) SessionRowDecoration {
	doc := surf.Document
	if sm := doc.SessionMark; sm != nil {
		return SessionRowDecoration{
			Active:            true,
			Owner:             surf.Owner,
			Tone:              mapSessionMarkTone(sm.Tone),
			HasPill:           sm.PillText != "" || sm.PillIcon != "",
			PillText:          sm.PillText,
			PillIcon:          sm.PillIcon,
			PillTooltip:       sm.PillTooltip,
			PillMono:          sm.PillMono,
			TrailingIcon:      sm.TrailingIcon,
			TrailingTooltip:   sm.TrailingTooltip,
			HideLeadingStatus: sm.HideLeadingStatus,
			HideUpdatedAt:     sm.HideUpdatedAt,
			HideDefaultBadges: sm.HideDefaultBadges,
			RefreshAfterMs:    sm.RefreshAfterMs,
		}
	}

	tone := ToneInfo
	if len(doc.Nodes) > 0 {
		tone = mapSessionMarkTone(doc.Nodes[0].EffectiveTone())
	}
	pillText := strings.TrimSpace(doc.Badge)
	if pillText == "" {
		pillText = strings.TrimSpace(doc.Title)
	}
	pillIcon := strings.TrimSpace(doc.Icon)
	hasPill := pillText != "" || pillIcon != ""
	dec := SessionRowDecoration{
		Active:            true,
		Owner:             surf.Owner,
		Tone:              tone,
		HasPill:           hasPill,
		HideLeadingStatus: true,
		HideUpdatedAt:     true,
	}
	if hasPill {
		dec.PillText = pillText
		dec.PillIcon = pillIcon
		dec.PillTooltip = doc.Tooltip
		dec.PillMono = true
	}
	return dec
}

func mapSessionMarkTone(tone uischema.Tone) SessionMarkTone {
	switch tone {
	case uischema.ToneInfo:
		return ToneInfo
	case uischema.ToneSuccess:
		return ToneSuccess
	case uischema.ToneWarning:
		return ToneWarning
	case uischema.ToneDanger:
		return ToneDanger
	default:
		return ToneNeutral
	}
}

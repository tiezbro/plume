// session_mark_test.go 验证 L2 SessionRowDecoration 快照查询对新式 SessionMarkSpec 与旧式外部 session_mark 文档的双形态映射。
package pluginsurface

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestSessionRowDecorationWithSpecAndLegacyExternalDocs(t *testing.T) {
	var nilState *State
	if _, ok := nilState.SessionRowDecoration("s1"); ok {
		t.Fatal("nil state must return ok=false")
	}

	st := NewState(nil)
	if _, ok := st.SessionRowDecoration(""); ok {
		t.Fatal("empty sessionID must return ok=false")
	}
	if _, ok := st.SessionRowDecoration("missing"); ok {
		t.Fatal("empty store must return ok=false")
	}

	st.SetSurfaces([]Surface{
		{
			Owner:      "plume.session-status-cards",
			Generation: "g1",
			SessionID:  "sess-wait",
			Revision:   2,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:sess-wait",
				Priority:      10,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneWarning,
					PillText:          "01:43",
					PillIcon:          "clock",
					PillTooltip:       "等待审批",
					PillMono:          true,
					TrailingIcon:      "circle-help",
					TrailingTooltip:   "需要人工确认",
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
					HideDefaultBadges: true,
					RefreshAfterMs:    1000,
				},
			},
		},
		{
			Owner:      "com.vendor.legacy",
			Generation: "g1",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:sess-done",
				Badge:         "02:27",
				Icon:          "check",
				Tooltip:       "已完成",
				Nodes:         []uischema.Node{{Kind: uischema.NodeBadge, Text: "done", Tone: uischema.ToneSuccess}},
			},
		},
		{
			Owner:      "com.vendor.subtitle",
			Generation: "g1",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "mark_by_sub",
				Title:         "同步中",
				Subtitle:      "  sess-sub  ",
				Tooltip:       "按 Subtitle 匹配",
			},
		},
		{
			Owner:      "com.vendor.disabled",
			Generation: "g1",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:sess-disabled",
				Disabled:      true,
				SessionMark:   &uischema.SessionMarkSpec{Tone: uischema.ToneDanger, PillText: "off"},
			},
		},
		{
			Owner:      "com.vendor.other-scope",
			Generation: "g1",
			SessionID:  "sess-other",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:sess-scoped-mismatch",
				SessionMark:   &uischema.SessionMarkSpec{Tone: uischema.ToneDanger, PillText: "wrong"},
			},
		},
	})

	// 1. 带 SessionMarkSpec 的新式文档精确映射。
	waitDec, ok := st.SessionRowDecoration("sess-wait")
	if !ok {
		t.Fatal("expected SessionRowDecoration hit for sess-wait")
	}
	if !waitDec.Active || waitDec.Owner != "plume.session-status-cards" || waitDec.Tone != ToneWarning ||
		!waitDec.HasPill || waitDec.PillText != "01:43" || waitDec.PillIcon != "clock" ||
		waitDec.PillTooltip != "等待审批" || !waitDec.PillMono ||
		waitDec.TrailingIcon != "circle-help" || waitDec.TrailingTooltip != "需要人工确认" ||
		!waitDec.HideLeadingStatus || !waitDec.HideUpdatedAt || !waitDec.HideDefaultBadges ||
		waitDec.RefreshAfterMs != 1000 {
		t.Fatalf("unexpected spec decoration: %+v", waitDec)
	}

	// 2. 旧式外部 session_mark（无 SessionMarkSpec，带 Nodes[0] 语义色与 Badge/Icon/Tooltip）。
	doneDec, ok := st.SessionRowDecoration("sess-done")
	if !ok {
		t.Fatal("expected SessionRowDecoration hit for legacy sess-done")
	}
	if !doneDec.Active || doneDec.Owner != "com.vendor.legacy" || doneDec.Tone != ToneSuccess ||
		!doneDec.HasPill || doneDec.PillText != "02:27" || doneDec.PillIcon != "check" ||
		doneDec.PillTooltip != "已完成" || !doneDec.PillMono ||
		!doneDec.HideLeadingStatus || !doneDec.HideUpdatedAt || doneDec.HideDefaultBadges ||
		doneDec.RefreshAfterMs != 0 {
		t.Fatalf("unexpected legacy decoration: %+v", doneDec)
	}

	// 3. 旧式外部 session_mark（按 Subtitle 匹配且无 Nodes 时默认 info/accent，Title 回退为 PillText）。
	subDec, ok := st.SessionRowDecoration("sess-sub")
	if !ok {
		t.Fatal("expected SessionRowDecoration hit for subtitle-matched sess-sub")
	}
	if !subDec.Active || subDec.Owner != "com.vendor.subtitle" || subDec.Tone != ToneInfo ||
		!subDec.HasPill || subDec.PillText != "同步中" || subDec.PillTooltip != "按 Subtitle 匹配" || !subDec.PillMono ||
		!subDec.HideLeadingStatus || !subDec.HideUpdatedAt {
		t.Fatalf("unexpected subtitle legacy decoration: %+v", subDec)
	}

	// 4. Disabled 文档与会话作用域不匹配的文档均不得命中。
	if _, ok := st.SessionRowDecoration("sess-disabled"); ok {
		t.Fatal("disabled session_mark document must not match")
	}
	if _, ok := st.SessionRowDecoration("sess-scoped-mismatch"); ok {
		t.Fatal("mismatched session scope must not match")
	}

	// 5. 原有 SurfacesForSlot(SlotSessionMark) 行为不受破坏。
	if got := st.SurfacesForSlot(uischema.SlotSessionMark); len(got) != 5 {
		t.Fatalf("expected 5 raw SlotSessionMark surfaces, got %d", len(got))
	}
}

func TestSessionRowDecorationPriorityAndNoPillSpec(t *testing.T) {
	st := NewState(nil)
	st.SetSurfaces([]Surface{
		{
			Owner: "plugin.low", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s1",
				Priority:      20,
				SessionMark:   &uischema.SessionMarkSpec{Tone: uischema.ToneDanger, PillText: "low"},
			},
		},
		{
			Owner: "plugin.high", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s1",
				Priority:      5,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneWarning,
					TrailingIcon:      "circle-help",
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
				},
			},
		},
	})

	dec, ok := st.SessionRowDecoration("s1")
	if !ok {
		t.Fatal("expected hit for s1")
	}
	if dec.Owner != "plugin.high" || dec.Tone != ToneWarning || dec.HasPill || dec.TrailingIcon != "circle-help" {
		t.Fatalf("expected higher-priority (lower number) no-pill spec to win, got %+v", dec)
	}

	fp1 := st.SessionMarkFingerprint()
	if fp1 == 0 {
		t.Fatal("expected non-zero fingerprint when session_mark surfaces exist")
	}
	// 无关槽位变化不应改变 session_mark 指纹。
	st.SetSurfaces(append(st.Surfaces(), Surface{
		Owner: "plugin.other", Generation: "g1", Revision: 1,
		Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotWelcomeLine, ID: "w1", Title: "hi"},
	}))
	if fp2 := st.SessionMarkFingerprint(); fp2 != fp1 {
		t.Fatalf("unrelated slot change must not alter session_mark fingerprint: %d != %d", fp2, fp1)
	}
	// 修改 session_mark 内容必须改变指纹。
	st.SetSurfaces([]Surface{{
		Owner: "plugin.high", Generation: "g1", Revision: 2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotSessionMark,
			ID:            "row:s1",
			Priority:      5,
			SessionMark:   &uischema.SessionMarkSpec{Tone: uischema.ToneSuccess, PillText: "00:12"},
		},
	}})
	if fp3 := st.SessionMarkFingerprint(); fp3 == fp1 {
		t.Fatalf("session_mark update must alter fingerprint: %d", fp3)
	}
}

func TestSetSurfacesWithChangeDetectsRailMeterAndNoopEmpty(t *testing.T) {
	st := NewState(nil)

	// 1. 空 -> 空：不得标记任何变更，避免无谓通知 DomainPlugins。
	if ch := st.SetSurfacesWithChange(nil); ch.SessionMarkChanged || ch.StartPaneChanged || ch.AnySurfaceChanged {
		t.Fatalf("empty -> empty must not report change, got %+v", ch)
	}

	// 2. 推送 rail_meter：不扰动 session_mark / start_pane，但必须标记 AnySurfaceChanged。
	meterRev1 := Surface{
		Owner: "com.plumeai.codex", Generation: "g1", SurfaceID: "codex-quota", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotRailMeter,
			ID:            "codex-quota",
			Title:         "Codex CLI",
			Nodes:         []uischema.Node{{Kind: uischema.NodeProgress, Label: "5h", Value: 80, Max: 100}},
		},
	}
	ch1 := st.SetSurfacesWithChange([]Surface{meterRev1})
	if ch1.SessionMarkChanged || ch1.StartPaneChanged || !ch1.AnySurfaceChanged {
		t.Fatalf("rail_meter insert must set only AnySurfaceChanged, got %+v", ch1)
	}

	// 3. 更新 rail_meter 与清空：均必须标记 AnySurfaceChanged。
	meterRev2 := meterRev1
	meterRev2.Revision = 2
	meterRev2.Document.Nodes = []uischema.Node{{Kind: uischema.NodeProgress, Label: "5h", Value: 55, Max: 100}}
	ch2 := st.SetSurfacesWithChange([]Surface{meterRev2})
	if ch2.SessionMarkChanged || ch2.StartPaneChanged || !ch2.AnySurfaceChanged {
		t.Fatalf("rail_meter update must set only AnySurfaceChanged, got %+v", ch2)
	}
	chClear := st.SetSurfacesWithChange(nil)
	if chClear.SessionMarkChanged || chClear.StartPaneChanged || !chClear.AnySurfaceChanged {
		t.Fatalf("rail_meter clear must set only AnySurfaceChanged, got %+v", chClear)
	}
	if chIdle := st.SetSurfacesWithChange(nil); chIdle.AnySurfaceChanged {
		t.Fatalf("subsequent empty -> empty must stay idle, got %+v", chIdle)
	}
}

package pluginsurface

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/tokens/theme"
)

func testPalette(dark bool) theme.Palette {
	return theme.Compute(dark, s.Hex("#339cff"), 0.6)
}

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("owned writes: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

type recordedSubmission struct {
	owner     string
	gen       string
	surfaceID string
	sessionID string
	ev        uischema.ActionEvent
}

func attachTestGestureIssuer(st *State) *int {
	var count int
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		count++
		return "host-gesture-" + actionID, nil
	})
	return &count
}

func findSingleDraftForDoc(t *testing.T, st *State, owner, docID string) *draftState {
	t.Helper()
	var found *draftState
	for id, d := range st.drafts {
		if id.owner == owner && id.docID == docID {
			if found != nil {
				t.Fatalf("expected single draft for %s/%s, found multiple", owner, docID)
			}
			found = d
		}
	}
	return found
}

func testAllSlotsView(st *State, settingsOwner string, dark bool, rendered *map[string]bool) func() {
	return func() {
		c := ui.Current()
		p := testPalette(dark)
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Key("test-slots-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space6)).Children(func() {
			mark := func(name string, ok bool) {
				if rendered != nil {
					(*rendered)[name] = ok
				}
			}
			mark("session_mark", st.BuildSlot(uischema.SlotSessionMark))
			mark("welcome_line", st.BuildSlot(uischema.SlotWelcomeLine))
			mark("session_toolbar", st.BuildSlot(uischema.SlotSessionToolbar))
			mark("composer_above", st.BuildSlot(uischema.SlotComposerAbove))
			mark("composer_chip", st.BuildSlot(uischema.SlotComposerChip))
			mark("composer_item", st.BuildSlot(uischema.SlotComposerItem))
			mark("composer_hint", st.BuildSlot(uischema.SlotComposerHint))
			mark("turn_footer", st.BuildSlot(uischema.SlotTurnFooter))
			mark("reply_action", st.BuildSlot(uischema.SlotReplyAction))
			mark("delete_note", st.BuildSlot(uischema.SlotDeleteNote))
			mark("env_top", st.BuildEnvSections(uischema.EnvPositionTop))
			mark("env_after_tools", st.BuildEnvSections(uischema.EnvPositionAfterTools))
			mark("native_settings", st.BuildNativeSettings(settingsOwner))
		})
	}
}

func TestSlotIndexingSortingAndFiltering(t *testing.T) {
	var nilState *State
	if nilState.HasSurfaces() || nilState.HasSlot(uischema.SlotComposerChip) {
		t.Fatal("nil state must report empty")
	}
	if nilState.Surfaces() != nil || nilState.SurfacesForSlot(uischema.SlotComposerChip) != nil ||
		nilState.EnvSectionsForPosition(uischema.EnvPositionTop) != nil || nilState.NativeSettingsFor("a") != nil {
		t.Fatal("nil state queries must return nil")
	}
	if nilState.RevPeek() != 0 {
		t.Fatal("nil state RevPeek must be 0")
	}

	st := NewState(nil)
	if st.HasSurfaces() || st.HasSlot(uischema.SlotComposerAbove) {
		t.Fatal("fresh state must report empty")
	}
	rev0 := st.RevPeek()

	st.SetSurfaces([]Surface{
		{
			Owner: "plugin.b", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotComposerChip, ID: "chip_z", Title: "Z", Priority: 10},
		},
		{
			Owner: "plugin.a", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotComposerChip, ID: "chip_b", Title: "B", Priority: 10},
		},
		{
			Owner: "plugin.a", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotComposerChip, ID: "chip_a", Title: "A", Priority: 10},
		},
		{
			Owner: "plugin.c", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotComposerChip, ID: "chip_first", Title: "First", Priority: -5},
		},
		{
			Owner: "plugin.env", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotEnvSection, ID: "env_default", Title: "默认位置"},
		},
		{
			Owner: "plugin.env", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotEnvSection, ID: "env_top", Title: "顶部位置", Position: uischema.EnvPositionTop},
		},
		{
			Owner: "plugin.env", Generation: "g1", Revision: 1,
			Document: uischema.Document{SchemaVersion: 2, Slot: uischema.SlotEnvSection, ID: "env_after", Title: "工具后", Position: uischema.EnvPositionAfterTools, Priority: -1},
		},
		{
			Owner: "plugin.a", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: 2, Slot: uischema.SlotNativeSettings, ID: "cfg_a", Title: "A 设置",
				Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: "a"}},
			},
		},
		{
			Owner: "plugin.b", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: 2, Slot: uischema.SlotNativeSettings, ID: "cfg_b", Title: "B 设置",
				Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: "b"}},
			},
		},
	})

	if st.RevPeek() <= rev0 {
		t.Fatalf("SetSurfaces must advance Rev: before=%d after=%d", rev0, st.RevPeek())
	}
	if !st.HasSurfaces() || !st.HasSlot(uischema.SlotComposerChip) || st.HasSlot(uischema.SlotReplyAction) {
		t.Fatal("HasSurfaces / HasSlot mismatch")
	}

	chips := st.SurfacesForSlot(uischema.SlotComposerChip)
	wantChipOrder := []string{"chip_first", "chip_a", "chip_b", "chip_z"}
	if len(chips) != len(wantChipOrder) {
		t.Fatalf("expected %d chips, got %d", len(wantChipOrder), len(chips))
	}
	for i, wantID := range wantChipOrder {
		if chips[i].Document.ID != wantID {
			t.Fatalf("chip[%d] = %q, want %q", i, chips[i].Document.ID, wantID)
		}
	}

	// 验证返回副本不可污染内部状态。
	chips[0].Document.Title = "mutated"
	if st.SurfacesForSlot(uischema.SlotComposerChip)[0].Document.Title != "First" {
		t.Fatal("SurfacesForSlot must return cloned snapshots")
	}

	// 验证 EnvPosition 筛选与缺省归入 after_tools。
	topEnv := st.EnvSectionsForPosition(uischema.EnvPositionTop)
	if len(topEnv) != 1 || topEnv[0].Document.ID != "env_top" {
		t.Fatalf("unexpected top env sections: %+v", topEnv)
	}
	afterEnv := st.EnvSectionsForPosition(uischema.EnvPositionAfterTools)
	if len(afterEnv) != 2 || afterEnv[0].Document.ID != "env_after" || afterEnv[1].Document.ID != "env_default" {
		t.Fatalf("unexpected after_tools env sections: %+v", afterEnv)
	}
	if st.EnvSectionsForPosition(uischema.EnvPosition("invalid")) != nil {
		t.Fatal("invalid EnvPosition must return nil")
	}

	// 验证 NativeSettingsFor 按插件隔离。
	cfgA := st.NativeSettingsFor("plugin.a")
	if len(cfgA) != 1 || cfgA[0].Document.ID != "cfg_a" {
		t.Fatalf("unexpected plugin.a settings: %+v", cfgA)
	}
	if len(st.NativeSettingsFor("plugin.missing")) != 0 {
		t.Fatal("unknown owner must return empty settings")
	}
}

func TestNativeSlotsLightDarkDraftValidationAndActions(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			var submitted []recordedSubmission
			dataDir := t.TempDir()
			st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
				submitted = append(submitted, recordedSubmission{
					owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
				})
				return nil
			})
			attachTestGestureIssuer(st)

			rendered := map[string]bool{}
			tester := ui.NewTester(testAllSlotsView(st, "fixture.ui", dark, &rendered), 1240, 1400)
			tester.SetDark(dark)
			tester.Frame()

			// 空快照时所有槽位返回 false 且零节点输出。
			for name, ok := range rendered {
				if ok {
					t.Fatalf("empty state must not render slot %q", name)
				}
			}
			if tester.HasText("插件 ·") {
				t.Fatalf("empty plugin snapshots must produce zero nodes: %q", tester.Texts())
			}

			rawScript := "<script>alert('xss')</script>"
			st.SetSurfaces([]Surface{
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotSessionMark, ID: "mark_1",
						Title: "已同步", Tooltip: "会话同步标记",
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotWelcomeLine, ID: "welcome_1",
						Title: "欢迎提示", Subtitle: "连接就绪",
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotSessionToolbar, ID: "toolbar_1",
						Nodes: []uischema.Node{
							{Kind: uischema.NodeButton, ID: "sync_now", Label: "立即同步", Style: uischema.StyleSecondary},
						},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "card_1", Title: "卡片摘要",
						Nodes: []uischema.Node{
							{Kind: uischema.NodeText, Text: rawScript},
							{Kind: uischema.NodeBadge, Text: "状态正常", Tone: uischema.ToneSuccess},
							{Kind: uischema.NodeButton, ID: "ack", Label: "确认卡片", Style: uischema.StylePrimary},
						},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 3,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "form_1", Title: "过滤表单",
						Nodes: []uischema.Node{
							{Kind: uischema.NodeInput, ID: "keyword", Label: "关键词", Required: true, Value: "plume"},
							{Kind: uischema.NodeToggle, ID: "strict", Label: "严格匹配", Value: true},
							{Kind: uischema.NodeSelect, ID: "scope", Label: "范围", Value: "all", Options: []uischema.Option{
								{ID: "all", Label: "全部"},
								{ID: "open", Label: "仅打开"},
							}},
							{Kind: uischema.NodeButton, ID: "apply", Label: "应用过滤", Style: uischema.StylePrimary},
						},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerChip, ID: "chip_quick",
						Title: "快捷模式", Badge: "Beta",
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotTurnFooter, ID: "footer_1",
						Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: "由插件校验通过", Muted: true}},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotReplyAction, ID: "reply_copy",
						Nodes: []uischema.Node{{Kind: uischema.NodeButton, ID: "send_ticket", Label: "转存工单", Style: uischema.StyleGhost}},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 1,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotDeleteNote, ID: "del_warn",
						Title: "外部引用提醒", Subtitle: "删除会话将同时清理远端缓存",
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 2,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotEnvSection, ID: "env_1",
						Title: "诊断面板", Position: uischema.EnvPositionTop,
						Nodes: []uischema.Node{
							{Kind: uischema.NodeBadge, Text: "告警提示", Tone: uischema.ToneWarning},
							{Kind: uischema.NodeText, Text: "只读诊断文本"},
						},
					},
				},
				{
					Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: 4,
					Document: uischema.Document{
						SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "settings_1", Title: "插件设置",
						Nodes: []uischema.Node{
							{Kind: uischema.NodeToggle, ID: "compact", Label: "紧凑模式", Value: false},
							{Kind: uischema.NodeButton, ID: "save", Label: "保存插件设置", Style: uischema.StylePrimary},
						},
					},
				},
			})
			tester.Frame()

			for _, want := range []string{
				"已同步", "欢迎提示", "连接就绪", "立即同步",
				"插件 · 示例插件", "卡片摘要", rawScript, "状态正常",
				"过滤表单", "快捷模式 · Beta", "由插件校验通过",
				"转存工单", "外部引用提醒", "诊断面板", "告警提示", "插件设置",
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing expected slot text %q in %q", want, tester.Texts())
				}
			}
			if st.HasSlot(uischema.SlotComposerItem) || st.HasSlot(uischema.SlotComposerHint) || len(st.EnvSectionsForPosition(uischema.EnvPositionAfterTools)) > 0 {
				t.Fatalf("unpopulated slots must remain empty")
			}

			// 推进多帧与 hover 不得误触发动作提交。
			for range 5 {
				tester.Advance(16 * time.Millisecond)
				tester.MoveTo(ui.Point{X: 300, Y: 260})
				tester.Frame()
			}
			if len(submitted) != 0 {
				t.Fatalf("rebuilds/hover must never trigger actions, got %d", len(submitted))
			}

			// 点击极简无 Nodes 的 composer_chip：应以 doc.ID 作为 actionID 提交。
			if err := tester.Click("快捷模式 · Beta"); err != nil {
				t.Fatalf("click composer chip failed: %v", err)
			}
			if len(submitted) != 1 || submitted[0].ev.Slot != uischema.SlotComposerChip ||
				submitted[0].ev.DocumentID != "chip_quick" || submitted[0].ev.ActionID != "chip_quick" {
				t.Fatalf("unexpected chip submission: %+v", submitted)
			}

			// 点击卡片动作按钮与工具栏/回复动作按钮。
			if err := tester.Click("确认卡片"); err != nil {
				t.Fatalf("click card action failed: %v", err)
			}
			if err := tester.Click("转存工单"); err != nil {
				t.Fatalf("click reply_action failed: %v", err)
			}
			if len(submitted) != 3 || submitted[1].ev.ActionID != "ack" || submitted[2].ev.ActionID != "send_ticket" {
				t.Fatalf("unexpected action submissions: %+v", submitted)
			}

			// 旧代际拒投。
			staleGenSurf := Surface{
				Owner: "fixture.ui", Generation: "g0-stale", Revision: 1,
				Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "card_1"},
			}
			if err := st.SubmitActionForRevision(staleGenSurf, "", "ack"); err == nil {
				t.Fatal("stale generation submission must be rejected")
			}
			if len(submitted) != 3 {
				t.Fatalf("stale generation must not invoke callback, got %d", len(submitted))
			}

			// 修改表单 toggle/select 并提交。
			if err := tester.Click("严格匹配"); err != nil {
				t.Fatalf("click toggle failed: %v", err)
			}
			if err := tester.Click("仅打开"); err != nil {
				t.Fatalf("click select option failed: %v", err)
			}
			if err := tester.Click("应用过滤"); err != nil {
				t.Fatalf("click form submit failed: %v", err)
			}
			if len(submitted) != 4 {
				t.Fatalf("expected 4 submissions, got %d", len(submitted))
			}
			ev := submitted[3].ev
			if ev.DocumentID != "form_1" || ev.Revision != 3 || ev.ActionID != "apply" ||
				string(ev.Values["strict"]) != "false" || string(ev.Values["scope"]) != `"open"` || string(ev.Values["keyword"]) != `"plume"` {
				t.Fatalf("unexpected form submission: %+v", ev)
			}

			// 必填文本置空白提交：本地拦截并响应式显示内联与汇总错误提示。
			draft := findSingleDraftForDoc(t, st, "fixture.ui", "form_1")
			if draft == nil {
				t.Fatal("expected mounted draft for form_1")
			}
			kwKey := draftFieldKey{id: "keyword", kind: uischema.NodeInput}
			draft.fields[kwKey].textSig.Set("  \t ")
			draft.markFieldEdited(kwKey)
			tester.Frame()
			if err := tester.Click("应用过滤"); err != nil {
				t.Fatalf("click invalid form submit failed: %v", err)
			}
			tester.Frame()
			if len(submitted) != 4 {
				t.Fatalf("blank required text must NOT dispatch action, got %d", len(submitted))
			}
			if !tester.HasText("请检查必填字段与有效选项") || !tester.HasText("此项为必填") {
				t.Fatalf("expected inline and summary validation errors, texts=%q", tester.Texts())
			}

			// native_settings 提交且绝不触碰 preferences.json。
			settingsSurf := Surface{
				Owner: "fixture.ui", Generation: "g1", Revision: 4,
				Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "settings_1"},
			}
			if err := st.SubmitActionForRevision(settingsSurf, "", "save"); err != nil {
				t.Fatalf("settings submit failed: %v", err)
			}
			if len(submitted) != 5 || string(submitted[4].ev.Values["compact"]) != "false" {
				t.Fatalf("unexpected settings submission: %+v", submitted)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "preferences.json")); !os.IsNotExist(err) {
				t.Fatalf("plugin settings must not touch preferences.json: err=%v", err)
			}

			// 校验发出的 ActionEvent 严格符合 uischema 契约。
			rawEv, err := json.Marshal(submitted[3].ev)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := uischema.DecodeActionEvent(rawEv); err != nil {
				t.Fatalf("emitted action event failed strict decode: %v", err)
			}

			// 清空快照后所有槽位与草稿归零。
			st.SetSurfaces(nil)
			tester.Frame()
			if tester.HasText("插件 · 示例插件") || len(st.drafts) != 0 {
				t.Fatalf("clearing surfaces must remove all slots and drafts: texts=%q drafts=%d", tester.Texts(), len(st.drafts))
			}
			clearedForm := Surface{
				Owner: "fixture.ui", Generation: "g1", Revision: 3,
				Document: uischema.Document{SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "form_1"},
			}
			if err := st.SubmitActionForRevision(clearedForm, "", "apply"); err == nil {
				t.Fatal("submitting cleared surface must fail")
			}

			assertCleanReactive(t, tester)
		})
	}
}

func TestAllTwelveNodeKindsAndAttributes(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			var submitted []recordedSubmission
			st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
				submitted = append(submitted, recordedSubmission{
					owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
				})
				return nil
			})

			surface := Surface{
				Owner: "fixture.nodes", OwnerName: "全节点插件", Generation: "g2", Revision: 7,
				Document: uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotNativeSettings,
					ID:            "all_nodes",
					Title:         "全量节点展示",
					Subtitle:      "覆盖 12 类节点与属性",
					Badge:         "v2",
					Nodes: []uischema.Node{
						{Kind: uischema.NodeText, Text: "等宽语义文本", Mono: true, Tone: uischema.ToneInfo, Tooltip: "文本提示"},
						{Kind: uischema.NodeText, Text: "柔和静音说明", Muted: true},
						{Kind: uischema.NodeBadge, Text: "危险徽标", Tone: uischema.ToneDanger},
						{
							Kind: uischema.NodeRow, Gap: 10, Align: "between", Wrap: true,
							Children: []uischema.Node{
								{Kind: uischema.NodeButton, ID: "btn_disabled", Label: "禁用动作", Style: uischema.StyleDanger, Disabled: true},
								{Kind: uischema.NodeButton, ID: "btn_gesture", Label: "手势提交", Style: uischema.StylePrimary, RequiresGesture: true},
								{Kind: uischema.NodeButton, ID: "btn_ghost", Label: "轻操作", Style: uischema.StyleGhost},
							},
						},
						{
							Kind: uischema.NodeStack, Gap: 6, Align: "start",
							Children: []uischema.Node{
								{Kind: uischema.NodeInput, ID: "api_secret", Label: "访问密钥", Placeholder: "sk-...", Secret: true, Value: "sec-123"},
								{Kind: uischema.NodeInput, ID: "notes", Label: "备注内容", Placeholder: "输入多行备注", Multiline: true, Value: "第一行"},
								{Kind: uischema.NodeToggle, ID: "locked_flag", Label: "只读开关", Value: true, Disabled: true},
								{Kind: uischema.NodeSelect, ID: "env", Label: "环境", Value: "prod", Options: []uischema.Option{
									{ID: "dev", Label: "开发"},
									{ID: "prod", Label: "生产"},
								}},
							},
						},
						{Kind: uischema.NodeProgress, Label: "同步进度", Value: 42, Max: 100, Tone: uischema.ToneSuccess},
						{Kind: uischema.NodeProgress, Label: "扫描任务", Indeterminate: true, Tone: uischema.ToneInfo},
						{
							Kind: uischema.NodeCallout, Title: "风险提示", Text: "操作将同步远端索引", Tone: uischema.ToneWarning,
							Children: []uischema.Node{
								{Kind: uischema.NodeText, Text: "提示块子说明", Muted: true},
							},
						},
						{Kind: uischema.NodeDivider},
						{Kind: uischema.NodeDivider, Label: "元数据"},
						{Kind: uischema.NodeKV, Key: "提交哈希", Value: "9f86d08", Mono: true, Tone: uischema.ToneSuccess},
					},
				},
			}
			st.SetSurfaces([]Surface{surface})

			tester := ui.NewTester(func() {
				c := ui.Current()
				p := testPalette(dark)
				c.Root().Style(s.Background(p.Shell))
				ui.Column().Key("nodes-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space12, theme.Space12)).Children(func() {
					st.BuildSurfaceCard(surface)
				})
			}, 960, 1200)
			tester.SetDark(dark)
			tester.Frame()

			for _, want := range []string{
				"全量节点展示", "覆盖 12 类节点与属性", "等宽语义文本", "柔和静音说明",
				"危险徽标", "禁用动作", "手势提交", "轻操作",
				"访问密钥", "备注内容", "只读开关", "环境",
				"同步进度", "42%", "扫描任务", "进行中",
				"风险提示", "操作将同步远端索引", "提示块子说明",
				"元数据", "提交哈希", "9f86d08",
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing expected node text %q in %q", want, tester.Texts())
				}
			}

			// 禁用按钮点击与直接提交均不得触发回调。
			_ = tester.Click("禁用动作")
			if err := st.SubmitActionForRevision(surface, "", "btn_disabled"); err == nil {
				t.Fatal("disabled button submission must fail")
			}
			if len(submitted) != 0 {
				t.Fatalf("disabled button must not submit, got %+v", submitted)
			}

			// RequiresGesture 按钮未注入宿主手势签发器时必须被拒；注入后 UI 点击通过宿主签发真实手势令牌提交。
			if err := st.SubmitActionForRevision(surface, "", "btn_gesture"); err == nil {
				t.Fatal("requiresGesture button without host gesture issuer must fail")
			}
			attachTestGestureIssuer(st)
			if err := tester.Click("手势提交"); err != nil {
				t.Fatalf("click gesture button failed: %v", err)
			}
			if len(submitted) != 1 || submitted[0].ev.GestureToken != "host-gesture-btn_gesture" {
				t.Fatalf("expected UI click to use host-issued gestureToken, got %+v", submitted)
			}
			rawEv, err := json.Marshal(submitted[0].ev)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := uischema.DecodeActionEvent(rawEv); err != nil {
				t.Fatalf("gesture action event failed strict decode: %v", err)
			}

			assertCleanReactive(t, tester)
		})
	}
}

func TestPluginSurfaceActionUsesDisplayedRevision(t *testing.T) {
	var submitted []recordedSubmission
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		submitted = append(submitted, recordedSubmission{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
		})
		return nil
	})

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := testPalette(false)
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Key("rev-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space12, theme.Space12)).Children(func() {
			st.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 960, 640)

	makeCard := func(rev uint64, text string) []Surface {
		return []Surface{{
			Owner: "fixture.ui", OwnerName: "示例插件", Generation: "g1", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "card_1",
				Title:         "卡片摘要",
				Nodes: []uischema.Node{
					{Kind: uischema.NodeText, Text: text},
					{Kind: uischema.NodeButton, ID: "ack", Label: "确认操作", Style: uischema.StylePrimary},
				},
			},
		}}
	}

	// 1. 屏幕绘制第 1 版并按下按钮，但不松手。
	st.SetSurfaces(makeCard(1, "第 1 版内容"))
	tester.Frame()
	btnRect, ok := tester.Find("确认操作")
	if !ok {
		t.Fatalf("cannot find rev=1 action button, texts=%q", tester.Texts())
	}
	pt := ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2}
	tester.Press(pt, 0)

	// 2. 后台合批将同一实例同一文档更新到第 2 版，此时松开旧按下位置不得误派发。
	st.SetSurfaces(makeCard(2, "第 2 版内容"))
	tester.Release(pt)

	if len(submitted) != 0 {
		t.Fatalf("old rendered rev=1 button must not dispatch background rev=2, got %+v", submitted)
	}

	// 直接携带过时 revision=1 提交也必须被拒绝且不触发回调。
	if err := st.SubmitActionForRevision(makeCard(1, "第 1 版内容")[0], "", "ack"); err == nil {
		t.Fatal("stale revision=1 submission must be rejected")
	}
	if len(submitted) != 0 {
		t.Fatalf("stale revision submission must not invoke callback, got %+v", submitted)
	}

	// 3. 重绘第 2 版后再点击新按钮，必须恰提交一次 revision=2。
	tester.Frame()
	if !tester.HasText("第 2 版内容") {
		t.Fatalf("expected rev=2 content rendered after Frame, texts=%q", tester.Texts())
	}
	if err := tester.Click("确认操作"); err != nil {
		t.Fatalf("click fresh rev=2 button failed: %v", err)
	}
	if len(submitted) != 1 {
		t.Fatalf("expected exactly 1 submission from fresh rev=2 button, got %+v", submitted)
	}
	got := submitted[0]
	if got.owner != "fixture.ui" || got.gen != "g1" || got.ev.DocumentID != "card_1" || got.ev.Revision != 2 || got.ev.ActionID != "ack" {
		t.Fatalf("unexpected fresh rev=2 submission: %+v", got)
	}

	assertCleanReactive(t, tester)
}

func TestPageSidebarPaneReactiveMount(t *testing.T) {
	st := NewState(nil)
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildPageSidebarPane("sb-test", "pre-", "fixture.page", "nav", func() {
				ui.Text("等待插件侧栏")
			})
		})
	}, 320, 480)
	tester.Frame()
	if !tester.HasText("等待插件侧栏") {
		t.Fatalf("expected fallback text before surface arrives, got %q", tester.Texts())
	}

	st.SetSurfaces([]Surface{{
		Owner: "fixture.page", OwnerName: "独立页", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotPageSidebar,
			ID:            "nav",
			Title:         "导航面板",
			Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "侧栏导航项"}},
		},
	}})
	tester.Frame()
	if tester.HasText("等待插件侧栏") || !tester.HasText("导航面板") || !tester.HasText("侧栏导航项") {
		t.Fatalf("expected sidebar to reactively switch to plugin surface, got %q", tester.Texts())
	}

	assertCleanReactive(t, tester)
}

func TestComposerAboveHiddenDisabledAndReactiveBanner(t *testing.T) {
	st := NewState(nil)
	st.SetSurfaces([]Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Title:         "定时任务状态",
			Icon:          "clock",
			Disabled:      true,
		},
	}})

	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 640, 320)
	defer tester.Close()
	tester.Frame()

	if tester.HasText("定时任务状态") || tester.HasText("插件 · 定时任务") {
		t.Fatalf("disabled empty composer_above must render nothing, got %q", tester.Texts())
	}

	// 切为活跃失败提醒后应响应式出现，且走紧凑横幅样式（不显示「插件 · 定时任务」卡片头）。
	st.SetSurfaces([]Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Title:         "定时任务状态",
			Badge:         "1",
			Icon:          "clock",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: "定时任务失败：每日构建 — timeout", Tone: uischema.ToneDanger},
			},
		},
	}})
	tester.Frame()
	if !tester.HasText("定时任务状态") || !tester.HasText("定时任务失败：每日构建 — timeout") {
		t.Fatalf("expected active composer_above banner to render reactively, got %q", tester.Texts())
	}
	if tester.HasText("插件 · 定时任务") {
		t.Fatalf("composer_above banner must not render heavy plugin card meta header, got %q", tester.Texts())
	}

	// 再次清空回 Disabled + 空 Nodes：非减动效下先保留最近快照平稳折叠，260ms 收起完成后完全卸载。
	st.SetSurfaces([]Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 3,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Title:         "定时任务状态",
			Icon:          "clock",
			Disabled:      true,
		},
	}})
	tester.Frame()
	if !tester.HasText("定时任务失败：每日构建 — timeout") {
		t.Fatalf("collapsing composer_above should preserve last snapshot before animation ends, got %q", tester.Texts())
	}
	tester.Advance(260 * time.Millisecond)
	tester.Frame()
	if tester.HasText("定时任务状态") || tester.HasText("定时任务失败：每日构建 — timeout") {
		t.Fatalf("cleared composer_above must disappear after collapse finishes, got %q", tester.Texts())
	}

	assertCleanReactive(t, tester)
}

func TestComposerAboveReduceMotionCollapsesImmediately(t *testing.T) {
	st := NewState(nil)
	st.SetSurfaces([]Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Icon:          "clock",
			Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "定时任务失败：每日巡检", Tone: uischema.ToneDanger}},
		},
	}})

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 640, 320)
	defer tester.Close()
	tester.Frame()
	if !tester.HasText("定时任务失败：每日巡检") {
		t.Fatalf("expected active composer_above banner, got %q", tester.Texts())
	}

	st.SetSurfaces([]Surface{{
		Owner: "plume.scheduled", OwnerName: "定时任务", Generation: "g1", SurfaceID: "alert", Revision: 2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "alert",
			Icon:          "clock",
			Disabled:      true,
		},
	}})
	tester.Frame()
	if tester.HasText("定时任务失败：每日巡检") {
		t.Fatalf("ReduceMotion composer_above must disappear immediately in 1 frame, got %q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}

package pluginsurface

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/tokens/theme"
)

func TestSettingsModelHelpers(t *testing.T) {
	t.Run("extractInlineCommand", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"请在终端运行 `codex login` 完成授权", "codex login"},
			{"先检查 `HOME` 再执行 `agy auth login` 重试", "agy auth login"},
			{"忽略太短 `ab` 与多行 `line1\nline2` 后命中 `plume status`", "plume status"},
			{"代码块 ```codex login``` 不应误提取", ""},
			{"超长命令 `" + strings.Repeat("a", 81) + "` 应忽略", ""},
			{"无命令纯说明文本", ""},
		}
		for _, tc := range cases {
			if got := extractInlineCommand(tc.in); got != tc.want {
				t.Errorf("extractInlineCommand(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("splitModelKV", func(t *testing.T) {
		id, tags, ok := splitModelKV(uischema.Node{
			Kind:  uischema.NodeKV,
			Key:   "GPT-5 Codex",
			Value: "gpt-5-codex · 200k · 思考: low/medium/high",
		})
		if !ok || id != "gpt-5-codex" || len(tags) != 2 || tags[0] != "200k" || tags[1] != "思考: low/medium/high" {
			t.Fatalf("unexpected model split: ok=%v id=%q tags=%v", ok, id, tags)
		}
		if _, _, ok := splitModelKV(uischema.Node{
			Kind: uischema.NodeKV, Key: "配置路径", Value: "/Users/dev/.codex/config.toml", Mono: true,
		}); ok {
			t.Fatal("plain file path KV must not match as model entry")
		}
		if _, _, ok := splitModelKV(uischema.Node{
			Kind: uischema.NodeKV, Key: "说明", Value: "含 空格 · 标签",
		}); ok {
			t.Fatal("first segment containing whitespace must not match as model ID")
		}
	})

	t.Run("draftDirtyAndReset", func(t *testing.T) {
		nodes := []uischema.Node{
			{Kind: uischema.NodeInput, ID: "endpoint", Label: "地址", Value: "https://api.example.com"},
			{Kind: uischema.NodeToggle, ID: "stream", Label: "流式输出", Value: true},
			{Kind: uischema.NodeSelect, ID: "effort", Label: "思考强度", Value: "medium", Options: []uischema.Option{
				{ID: "low", Label: "低"}, {ID: "medium", Label: "中"}, {ID: "high", Label: "高"},
			}},
		}
		draft := newDraftState(draftIdentity{owner: "demo", generation: "g1", docID: "cfg"}, Surface{
			Revision: 1, Document: uischema.Document{Nodes: nodes},
		})
		epKey := draftFieldKey{id: "endpoint", kind: uischema.NodeInput}
		stKey := draftFieldKey{id: "stream", kind: uischema.NodeToggle}
		efKey := draftFieldKey{id: "effort", kind: uischema.NodeSelect}
		draft.setFieldError(epKey, "必填")
		if draftIsDirty(nodes, draft) {
			t.Fatal("freshly initialized draft must not be dirty")
		}

		origSig := draft.fields[epKey].textSig
		origSig.Set("https://changed.example.com")
		draft.markFieldEdited(epKey)
		draft.fields[stKey].boolSig.Set(false)
		draft.markFieldEdited(stKey)
		draft.fields[efKey].textSig.Set("high")
		draft.markFieldEdited(efKey)
		draft.validationError.Set("err")
		if !draftIsDirty(nodes, draft) {
			t.Fatal("mutated draft must report dirty")
		}

		resetDraftToDoc(nodes, draft)
		if draftIsDirty(nodes, draft) {
			t.Fatal("reset draft must be clean")
		}
		if draft.fields[epKey].textSig != origSig || origSig.Peek() != "https://api.example.com" {
			t.Fatalf("reset must restore input signal in place, got %q", origSig.Peek())
		}
		if !draft.fields[stKey].boolSig.Peek() || draft.fields[efKey].textSig.Peek() != "medium" {
			t.Fatalf("reset did not restore toggle/select: bool=%v select=%q", draft.fields[stKey].boolSig.Peek(), draft.fields[efKey].textSig.Peek())
		}
		if draft.fields[epKey].errSig.Peek() != "" || draft.validationError.Peek() != "" {
			t.Fatal("reset must clear validation errors")
		}
	})
}

func makeDashboardSettingsSurface(rev uint64) Surface {
	return Surface{
		Owner:      "com.plume.codex",
		OwnerName:  "Codex 引擎",
		Generation: "g1",
		Revision:   rev,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotNativeSettings,
			ID:            "codex_settings",
			Title:         "Codex 引擎配置",
			Subtitle:      "此重复副标题在仪表盘模式下应隐藏",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeKV, Key: "账号状态", Value: "已登录", Tone: uischema.ToneSuccess, Tooltip: "Pro 订阅 · team@example.com"},
				{Kind: uischema.NodeKV, Key: "默认模型", Value: "gpt-5-codex", Mono: true, Tooltip: "200k 上下文"},
				{Kind: uischema.NodeKV, Key: "CLI 版本", Value: "0.42.0", Mono: true, Tooltip: "二进制已就绪"},
				{Kind: uischema.NodeCallout, Tone: uischema.ToneWarning, Title: "会话即将过期", Text: "如遇 401 请运行 `codex login` 刷新凭证"},
				{Kind: uischema.NodeRow, Children: []uischema.Node{
					{Kind: uischema.NodeButton, ID: "refresh_all", Label: "刷新状态", Style: uischema.StyleSecondary},
				}},
				{Kind: uischema.NodeDivider, Label: "配置"},
				{Kind: uischema.NodeToggle, ID: "auto_compact", Label: "自动压缩上下文", Tooltip: "接近窗口上限时自动整理历史消息", Value: false},
				{Kind: uischema.NodeSelect, ID: "effort", Label: "思考深度", Tooltip: "控制默认推理投入", Value: "medium", Options: []uischema.Option{
					{ID: "low", Label: "低"},
					{ID: "medium", Label: "中"},
					{ID: "high", Label: "高"},
				}},
				{Kind: uischema.NodeSelect, ID: "sandbox", Label: "沙箱策略", Value: "workspace", Options: []uischema.Option{
					{ID: "workspace", Label: "仅当前工作区读写权限"},
					{ID: "readonly", Label: "严格只读安全沙箱模式"},
				}},
				{Kind: uischema.NodeInput, ID: "api_base", Label: "代理地址", Placeholder: "https://...", Tooltip: "留空使用官方端点", Value: "https://api.openai.com", Required: true},
				{Kind: uischema.NodeInput, ID: "extra_args", Label: "附加参数", Placeholder: "每行一个参数", Multiline: true, Value: ""},
				{Kind: uischema.NodeButton, ID: "save_cfg", Label: "保存设置", Style: uischema.StylePrimary},
				{Kind: uischema.NodeDivider, Label: "配额与模型"},
				{Kind: uischema.NodeRow, Children: []uischema.Node{
					{Kind: uischema.NodeBadge, Text: "实时配额", Tone: uischema.ToneInfo},
					{Kind: uischema.NodeButton, ID: "fetch_quota", Label: "查询配额", Style: uischema.StyleSecondary},
				}},
				{Kind: uischema.NodeProgress, Label: "5 小时窗口", Value: 35, Max: 100, Tone: uischema.ToneSuccess, Tooltip: "2 小时 15 分后重置"},
				{Kind: uischema.NodeProgress, Label: "7 天窗口", Value: 78, Max: 100, Tone: uischema.ToneWarning, Tooltip: "周日 00:00 重置"},
				{Kind: uischema.NodeDivider},
				{Kind: uischema.NodeRow, Children: []uischema.Node{
					{Kind: uischema.NodeBadge, Text: "可用模型", Tone: uischema.ToneNeutral},
					{Kind: uischema.NodeButton, ID: "refresh_models", Label: "刷新模型", Style: uischema.StyleSecondary},
				}},
				{Kind: uischema.NodeKV, Key: "GPT-5 Codex", Value: "gpt-5-codex · 200k · 思考: low/medium/high"},
				{Kind: uischema.NodeKV, Key: "GPT-5 Mini", Value: "gpt-5-mini · 128k · 极速"},
				{Kind: uischema.NodeKV, Key: "o3 Pro", Value: "o3-pro · 200k · 思考: high"},
				{Kind: uischema.NodeKV, Key: "Claude Sonnet", Value: "claude-sonnet-4-5 · 200k · 代码推荐"},
				{Kind: uischema.NodeDivider, Label: "诊断"},
				{Kind: uischema.NodeKV, Key: "配置文件", Value: "/Users/dev/.codex/config.toml", Mono: true},
				{Kind: uischema.NodeKV, Key: "连接延迟", Value: "42 ms", Tone: uischema.ToneSuccess, Mono: true},
			},
		},
	}
}

func TestDashboardNativeSettingsLightDarkAndInteractions(t *testing.T) {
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
			st.SetSurfaces([]Surface{makeDashboardSettingsSurface(1)})

			tester := ui.NewTester(func() {
				c := ui.Current()
				p := testPalette(dark)
				c.Root().Style(s.Background(p.Shell))
				ui.Column().Key("dash-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space12, theme.Space16)).Children(func() {
					st.BuildNativeSettings("com.plume.codex")
				})
			}, 960, 1400)
			tester.SetDark(dark)
			tester.Frame()

			// 仪表盘模式移除重复卡片头，渲染 KPI 指标条、告警横幅与 3 个标签页。
			if tester.HasText("插件 · Codex 引擎") || tester.HasText("此重复副标题在仪表盘模式下应隐藏") {
				t.Fatalf("dashboard mode must suppress duplicate plugin/title header: %q", tester.Texts())
			}
			for _, want := range []string{
				"账号状态", "已登录", "Pro 订阅 · team@example.com",
				"默认模型", "gpt-5-codex", "CLI 版本", "0.42.0",
				"会话即将过期", "复制命令", "刷新状态",
				"配置", "配额与模型", "诊断",
				"自动压缩上下文", "思考深度", "沙箱策略", "代理地址", "保存设置",
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing dashboard text %q in %q", want, tester.Texts())
				}
			}
			// 初始干净态不显示未保存提示条。
			if tester.HasText("有未保存的更改") || tester.HasText("还原") {
				t.Fatalf("clean state must not show dirty dock: %q", tester.Texts())
			}

			// 点击告警内联复制按钮与顶部工具栏动作按钮。
			if err := tester.Click("复制命令"); err != nil {
				t.Fatalf("click copy command failed: %v", err)
			}
			if err := tester.Click("刷新状态"); err != nil {
				t.Fatalf("click header refresh failed: %v", err)
			}
			if len(submitted) != 1 || submitted[0].ev.ActionID != "refresh_all" {
				t.Fatalf("unexpected header action submission: %+v", submitted)
			}

			// 切换开关与分段选择器 -> 触发脏态保存栏 -> 点击「还原」恢复干净态。
			if err := tester.Click("自动压缩上下文"); err != nil {
				t.Fatalf("click toggle row failed: %v", err)
			}
			if err := tester.Click("高"); err != nil {
				t.Fatalf("click segmented option failed: %v", err)
			}
			tester.Frame()
			if !tester.HasText("有未保存的更改") || !tester.HasText("还原") {
				t.Fatalf("expected dirty save dock after edits, texts=%q", tester.Texts())
			}
			if err := tester.Click("还原"); err != nil {
				t.Fatalf("click revert failed: %v", err)
			}
			tester.Frame()
			if tester.HasText("有未保存的更改") {
				t.Fatalf("dirty dock must disappear after revert, texts=%q", tester.Texts())
			}

			// 再次修改并提交保存，校验 ActionEvent 严格符合契约。
			if err := tester.Click("自动压缩上下文"); err != nil {
				t.Fatalf("click toggle again failed: %v", err)
			}
			if err := tester.Click("高"); err != nil {
				t.Fatalf("click segmented again failed: %v", err)
			}
			if err := tester.Click("严格只读安全沙箱模式"); err != nil {
				t.Fatalf("click chip select failed: %v", err)
			}
			tester.Frame()
			if err := tester.Click("保存设置"); err != nil {
				t.Fatalf("click save failed: %v", err)
			}
			if len(submitted) != 2 {
				t.Fatalf("expected 2 submissions, got %d", len(submitted))
			}
			ev := submitted[1].ev
			if ev.ActionID != "save_cfg" || string(ev.Values["auto_compact"]) != "true" ||
				string(ev.Values["effort"]) != `"high"` || string(ev.Values["sandbox"]) != `"readonly"` {
				t.Fatalf("unexpected saved values: %+v", ev)
			}
			rawEv, err := json.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := uischema.DecodeActionEvent(rawEv); err != nil {
				t.Fatalf("saved event failed strict decode: %v", err)
			}

			// 切换到第 2 页「配额与模型」：验证进度条网格、分组头动作按钮与模型搜索过滤。
			if err := tester.Click("配额与模型"); err != nil {
				t.Fatalf("switch to quota/models tab failed: %v", err)
			}
			tester.Frame()
			for _, want := range []string{
				"实时配额", "查询配额", "5 小时窗口", "35%", "2 小时 15 分后重置",
				"7 天窗口", "78%", "周日 00:00 重置",
				"可用模型", "刷新模型", "GPT-5 Codex", "gpt-5-codex", "200k", "Claude Sonnet",
				"会话即将过期", // 顶部告警跨页签常驻可见
			} {
				if !tester.HasText(want) {
					t.Fatalf("missing quota/models text %q in %q", want, tester.Texts())
				}
			}
			if err := tester.Click("查询配额"); err != nil {
				t.Fatalf("click quota header button failed: %v", err)
			}
			if len(submitted) != 3 || submitted[2].ev.ActionID != "fetch_quota" {
				t.Fatalf("unexpected quota action: %+v", submitted)
			}

			// 模拟模型搜索实时过滤、空匹配状态与清除筛选。
			uiKey := surfaceIdentityOf(makeDashboardSettingsSurface(1))
			st.settingsUI[uiKey].modelQuery.Set("claude")
			tester.Frame()
			if !tester.HasText("Claude Sonnet") || !tester.HasText("1 / 4") || tester.HasText("GPT-5 Codex") {
				t.Fatalf("model search filter mismatch, texts=%q", tester.Texts())
			}
			st.settingsUI[uiKey].modelQuery.Set("not-found-xyz")
			tester.Frame()
			if !tester.HasText("未找到匹配的模型") {
				t.Fatalf("expected empty model match state, texts=%q", tester.Texts())
			}
			if err := tester.Click("清除筛选"); err != nil {
				t.Fatalf("click clear filter failed: %v", err)
			}
			tester.Frame()
			if !tester.HasText("GPT-5 Codex") {
				t.Fatalf("models must reappear after clearing filter, texts=%q", tester.Texts())
			}

			// 跨 Revision 刷新必须保留当前标签页与模型搜索词。
			st.settingsUI[uiKey].modelQuery.Set("codex")
			st.SetSurfaces([]Surface{makeDashboardSettingsSurface(2)})
			tester.Frame()
			if st.settingsUI[uiKey].activeTab.Peek() != 1 || st.settingsUI[uiKey].modelQuery.Peek() != "codex" {
				t.Fatalf("settingsUI must survive Revision refresh: tab=%d query=%q", st.settingsUI[uiKey].activeTab.Peek(), st.settingsUI[uiKey].modelQuery.Peek())
			}
			if !tester.HasText("GPT-5 Codex") || tester.HasText("Claude Sonnet") {
				t.Fatalf("expected persisted tab and filter after revision bump, texts=%q", tester.Texts())
			}

			// 切换到第 3 页「诊断」：验证等宽路径键值行。
			if err := tester.Click("诊断"); err != nil {
				t.Fatalf("switch to diagnostics tab failed: %v", err)
			}
			tester.Frame()
			if !tester.HasText("配置文件") || !tester.HasText("/Users/dev/.codex/config.toml") || !tester.HasText("42 ms") {
				t.Fatalf("missing diagnostics KV texts: %q", tester.Texts())
			}

			// 文档移除后 settingsUI 必须自动回收。
			st.SetSurfaces(nil)
			if len(st.settingsUI) != 0 {
				t.Fatalf("settingsUI must be pruned when surface disappears, got %d", len(st.settingsUI))
			}
			assertCleanReactive(t, tester)
		})
	}
}

func TestSimpleNativeSettingsCompat(t *testing.T) {
	var submitted []recordedSubmission
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		submitted = append(submitted, recordedSubmission{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
		})
		return nil
	})
	st.SetSurfaces([]Surface{{
		Owner: "com.demo.simple", OwnerName: "简单插件", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotNativeSettings,
			ID:            "simple_cfg",
			Title:         "基础设置",
			Subtitle:      "单卡片兼容模式",
			Badge:         "v1",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeToggle, ID: "enabled", Label: "启用同步", Tooltip: "自动同步远端记录", Value: false},
				{Kind: uischema.NodeButton, ID: "save", Label: "保存", Style: uischema.StylePrimary},
			},
		},
	}})

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := testPalette(false)
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Key("simple-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space12, theme.Space16)).Children(func() {
			st.BuildNativeSettings("com.demo.simple")
		})
	}, 840, 640)
	tester.Frame()

	for _, want := range []string{"基础设置", "单卡片兼容模式", "v1", "启用同步", "自动同步远端记录", "保存"} {
		if !tester.HasText(want) {
			t.Fatalf("simple mode missing %q in %q", want, tester.Texts())
		}
	}
	if err := tester.Click("启用同步"); err != nil {
		t.Fatalf("click simple toggle failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("有未保存的更改") {
		t.Fatalf("simple mode should also show dirty dock on change, texts=%q", tester.Texts())
	}
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click simple save failed: %v", err)
	}
	if len(submitted) != 1 || string(submitted[0].ev.Values["enabled"]) != "true" {
		t.Fatalf("unexpected simple submission: %+v", submitted)
	}
	assertCleanReactive(t, tester)
}

func TestNativeSettingsSegmentedShowsCurrentValueBadgeAndFillsWidth(t *testing.T) {
	st := NewState(nil)
	st.SetSurfaces([]Surface{{
		Owner: "plume.review", OwnerName: "代码审阅", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotNativeSettings,
			ID:            "review_settings",
			Title:         "代码审阅",
			Nodes: []uischema.Node{{
				Kind:    uischema.NodeSelect,
				ID:      "defaultEffort",
				Label:   "默认审阅力度",
				Tooltip: "控制审查深度",
				Value:   "medium",
				Options: []uischema.Option{
					{ID: "low", Label: "轻量"},
					{ID: "medium", Label: "标准"},
					{ID: "high", Label: "深度"},
				},
			}},
		},
	}})

	p := testPalette(false)
	p.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildNativeSettings("plume.review")
		})
	}, 640, 420)
	defer tester.Close()
	tester.Frame()

	// 当前值徽标「标准」应与分段选项并存展示。
	stdCount := 0
	for _, txt := range tester.Texts() {
		if txt == "标准" {
			stdCount++
		}
	}
	if stdCount < 2 {
		t.Fatalf("expected current-value badge plus segmented option for 标准, got count=%d texts=%q", stdCount, tester.Texts())
	}
	if err := tester.Click("深度"); err != nil {
		t.Fatalf("click 深度 failed: %v", err)
	}
	tester.Frame()
	deepCount := 0
	for _, txt := range tester.Texts() {
		if txt == "深度" {
			deepCount++
		}
	}
	if deepCount < 2 {
		t.Fatalf("expected current-value badge to update to 深度, got count=%d texts=%q", deepCount, tester.Texts())
	}
	assertCleanReactive(t, tester)
}

func TestGeneralSettingsInlineRenderToggleAndHide(t *testing.T) {
	var gotEv uischema.ActionEvent
	var gotOwner string
	st := NewState(func(owner, _, _, _ string, ev uischema.ActionEvent) error {
		gotOwner = owner
		gotEv = ev
		return nil
	})
	st.SetSurfaces([]Surface{{
		Owner:      "plume.spawn-session",
		OwnerName:  "开新会话与移交",
		Generation: "g1",
		SurfaceID:  "general-settings",
		SlotID:     "general-settings",
		Revision:   1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotGeneralSettings,
			ID:            "general-settings",
			Title:         "不应渲染的冗余标题",
			Icon:          "git-fork",
			Nodes: []uischema.Node{
				{
					Kind:           uischema.NodeToggle,
					ID:             "offers_enabled",
					Label:          "另开会话前先问我",
					Tooltip:        "你在对话里提了一件和手上的事无关的新任务时，先问你要另开一个会话。",
					Value:          true,
					SubmitOnChange: true,
				},
			},
		},
	}})

	p := testPalette(false)
	p.Reduced = true
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildSlot(uischema.SlotGeneralSettings)
		})
	}, 640, 260)
	defer tester.Close()
	tester.Frame()

	if !tester.HasText("另开会话前先问我") || !tester.HasText("你在对话里提了一件和手上的事无关的新任务时，先问你要另开一个会话。") {
		t.Fatalf("general_settings 行文案未渲染: texts=%q", tester.Texts())
	}
	if tester.HasText("不应渲染的冗余标题") {
		t.Fatalf("general_settings 嵌入式行不应渲染卡片标题头: texts=%q", tester.Texts())
	}
	// 点击左侧文案不应触发开关切换，与常规页原生设置行交互一致。
	if err := tester.Click("你在对话里提了一件和手上的事无关的新任务时，先问你要另开一个会话。"); err != nil {
		t.Fatalf("点击左侧说明文案失败: %v", err)
	}
	tester.Frame()
	if gotOwner != "" {
		t.Fatalf("点击 general_settings 左侧说明文案不应触发开关回调: owner=%q ev=%+v", gotOwner, gotEv)
	}
	// 仅点击右侧 Switch 控件本身才触发切换回调。
	var swBounds ui.Rect
	foundSwitch := false
	for _, n := range tester.AccessAll() {
		if n.Role == ui.RoleSwitch && n.Name == "另开会话前先问我" {
			swBounds = n.Bounds
			foundSwitch = true
			break
		}
	}
	if !foundSwitch || swBounds.W <= 0 || swBounds.H <= 0 {
		t.Fatalf("未找到 general_settings Switch 无障碍节点: accessible=%+v", tester.AccessAll())
	}
	tester.ClickAt(ui.Point{X: swBounds.X + swBounds.W/2, Y: swBounds.Y + swBounds.H/2})
	tester.Frame()
	if gotOwner != "plume.spawn-session" || gotEv.Slot != uischema.SlotGeneralSettings || gotEv.ActionID != "offers_enabled" || string(gotEv.Values["offers_enabled"]) != "false" {
		t.Fatalf("general_settings 动作回传异常: owner=%q ev=%+v", gotOwner, gotEv)
	}

	// 动态隐藏：Disabled=true 且空 Nodes 时清空占位。
	st.SetSurfaces([]Surface{{
		Owner:      "plume.spawn-session",
		OwnerName:  "开新会话与移交",
		Generation: "g1",
		SurfaceID:  "general-settings",
		SlotID:     "general-settings",
		Revision:   2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotGeneralSettings,
			ID:            "general-settings",
			Icon:          "git-fork",
			Disabled:      true,
		},
	}})
	tester.Frame()
	if tester.HasText("另开会话前先问我") {
		t.Fatalf("Disabled 空节点 general_settings 应隐藏行: texts=%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}

func TestNativeSettingsVisualSnapshots(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_PLUGINSURFACE_SNAPSHOT_DIR"))
	if outDir == "" {
		t.Skip("仅在设置 PLUME_PLUGINSURFACE_SNAPSHOT_DIR 时输出插件原生设置页真渲染快照")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir snapshot dir failed: %v", err)
	}

	renderSnap := func(name string, dark bool, surf Surface, activeTab int, mutate func(*State)) {
		t.Helper()
		st := NewState(nil)
		st.SetSurfaces([]Surface{surf})
		st.settingsUIState(surf).activeTab.Set(activeTab)
		if mutate != nil {
			mutate(st)
		}
		p := theme.Compute(dark, theme.AccentBlue, 0.5)
		p.Reduced = true
		tester := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(24, 28, 32, 28)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
					st.BuildNativeSettings(surf.Owner)
				})
			})
		}, 780, 860)
		tester.SetDark(dark)
		tester.Frame()
		tester.Frame()

		f, err := os.Create(filepath.Join(outDir, name+".png"))
		if err != nil {
			t.Fatalf("create %s.png failed: %v", name, err)
		}
		encErr := png.Encode(f, tester.Image())
		closeErr := f.Close()
		if encErr != nil || closeErr != nil {
			t.Fatalf("encode %s.png failed: enc=%v close=%v", name, encErr, closeErr)
		}
	}

	surf := makeDashboardSettingsSurface(1)
	renderSnap("01_dark_tab0_prefs", true, surf, 0, func(st *State) {
		d := st.ensureDraft(surf, "")
		efKey := draftFieldKey{id: "effort", kind: uischema.NodeSelect}
		d.fields[efKey].textSig.Set("high")
		d.markFieldEdited(efKey)
	})
	renderSnap("02_dark_tab1_quota_models", true, surf, 1, nil)
	renderSnap("03_light_tab2_diagnostics", false, surf, 2, nil)
}

// settings_page_test.go 提供子智能体角色设置页测试桩（覆盖全部 5 项 RPC 与 scope/cwd 透传）
// 并验证三类作用域筛选、项目去重、搜索过滤、内置覆盖与模型/思考强度联动。
package subagents

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func settingsAssertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", ow)
	}
}

func settingsTestModels() []settingsModelOption {
	return []settingsModelOption{
		{
			ID:               "anthropic/claude-sonnet",
			ModelID:          "claude-sonnet",
			Name:             "Claude Sonnet",
			Provider:         "anthropic",
			SupportsThinking: true,
			ThinkingOptions: []settingsThinkingOpt{
				{ID: "off"},
				{ID: "low"},
				{ID: "medium", IsDefault: true},
				{ID: "high"},
			},
		},
		{
			ID:               "openai/gpt-5",
			ModelID:          "gpt-5",
			Name:             "GPT-5",
			Provider:         "openai",
			SupportsThinking: false,
		},
		{
			ID:               "codex/gpt-5.4",
			ModelID:          "gpt-5.4",
			Name:             "GPT-5.4",
			Provider:         "codex",
			AgentID:          "codex",
			SupportsThinking: true,
		},
	}
}

func settingsTestBuiltinRoles() []settingsRoleSpec {
	roTools := []string{"read", "glob", "grep", "ls"}
	return []settingsRoleSpec{
		{
			Name: "general", Label: "General", LabelZH: "通用",
			Description: "General research and code modifications.", DescriptionZH: "通用研究与代码修改",
			Avatar: "pebble-blue", AllTools: true, Source: settingsSourceBuiltin,
			Prompt: "General subagent prompt.",
		},
		{
			Name: "explore", Label: "Explore", LabelZH: "探索",
			Description: "Read-only search and codebase navigation.", DescriptionZH: "只读搜索与代码定位",
			Avatar: "ghost-green", ReadOnly: true, Tools: roTools, Source: settingsSourceBuiltin,
			Prompt: "Explore read-only prompt.",
		},
		{
			Name: "review", Label: "Review", LabelZH: "审阅",
			Description: "Inspect code changes for concrete defects.", DescriptionZH: "检查代码缺陷与风险",
			Avatar: "pixel-pink", ReadOnly: true, Tools: roTools, Source: settingsSourceBuiltin,
			Prompt: "Review read-only prompt.",
		},
		{
			Name: "verify", Label: "Verify", LabelZH: "验证",
			Description: "Run verification checks and report results.", DescriptionZH: "执行检查并报告结果",
			Avatar: "pebble-teal", Tools: []string{"read", "bash", "bash_output"}, Source: settingsSourceBuiltin,
			Prompt: "Verify prompt.",
		},
		{
			Name: "plan", Label: "Plan", LabelZH: "规划",
			Description: "Read-only analysis and planning.", DescriptionZH: "只读分析与实施规划",
			Avatar: "cube-violet", ReadOnly: true, Tools: roTools, Source: settingsSourceBuiltin,
			Prompt: "Plan read-only prompt.",
		},
		{
			Name: "plan-review", Label: "Plan Review", LabelZH: "审方案",
			Description: "Read-only verification of plans.", DescriptionZH: "只读核实一份实施计划能否照做",
			Avatar: "cube-indigo", ReadOnly: true, Tools: roTools, Source: settingsSourceBuiltin,
			Prompt: "Plan review prompt.",
		},
		{
			Name: "simple", Label: "Simple", LabelZH: "轻量",
			Description: "Mechanical well-bounded edits.", DescriptionZH: "量大但机械、边界清楚的改动",
			Avatar: "pixel-brown", AllTools: true, Source: settingsSourceBuiltin,
			Prompt: "Simple prompt.",
		},
		{
			Name: "reason", Label: "Reason", LabelZH: "深思",
			Description: "Hard problems requiring deep thought.", DescriptionZH: "先想清楚再动手的难题",
			Avatar: "ghost-orange", AllTools: true, Source: settingsSourceBuiltin,
			Prompt: "Reason prompt.",
		},
	}
}

type settingsDeleteRPCReq struct {
	Name  string `json:"name"`
	Scope string `json:"scope,omitempty"`
	CWD   string `json:"cwd,omitempty"`
}

type settingsTestBackend struct {
	builtins       []settingsRoleSpec
	userRoles      map[string]settingsCustomRolePayload
	workspaceRoles []settingsRoleSpec
	disabled       map[string]bool
	choices        map[string]settingsChoice
	calls          []string
	lastSaved      *settingsCustomRolePayload
	lastDeleted    string
	lastDeleteReq  *settingsDeleteRPCReq
	saveErr        error
	deleteErr      error
	disableErr     error
	listErr        error
	subscriber     func(topic string, payload json.RawMessage)
	unsubCount     int
	deferListCalls bool
	pendingLists   []func()
}

func newSettingsTestBackend() *settingsTestBackend {
	return &settingsTestBackend{
		builtins:  settingsTestBuiltinRoles(),
		userRoles: map[string]settingsCustomRolePayload{},
		disabled:  map[string]bool{},
		choices:   map[string]settingsChoice{},
	}
}

func (b *settingsTestBackend) mergedRoles() []settingsRoleSpec {
	byName := make(map[string]settingsRoleSpec)
	order := make([]string, 0, len(b.builtins)+len(b.userRoles)+len(b.workspaceRoles))
	for _, r := range b.builtins {
		order = append(order, r.Name)
		byName[r.Name] = r.clone()
	}
	userNames := make([]string, 0, len(b.userRoles))
	for k := range b.userRoles {
		userNames = append(userNames, k)
	}
	slices.Sort(userNames)
	for _, k := range userNames {
		rec := b.userRoles[k]
		base, exists := byName[rec.Name]
		if !exists {
			order = append(order, rec.Name)
		}
		ro := rec.ReadOnly || settingsIsBuiltinReadOnlyRole(rec.Name)
		byName[rec.Name] = settingsRoleSpec{
			Name:        rec.Name,
			Label:       settingsChooseStr(rec.Label != "", rec.Label, base.Label),
			Description: settingsChooseStr(rec.Description != "", rec.Description, base.Description),
			Avatar:      settingsChooseStr(rec.Avatar != "", rec.Avatar, base.Avatar),
			AllTools:    rec.AllTools && !ro,
			Tools:       slices.Clone(rec.Tools),
			ReadOnly:    ro,
			Model:       settingsChooseStr(rec.Model != "", rec.Model, base.Model),
			Prompt:      settingsChooseStr(rec.Prompt != "", rec.Prompt, base.Prompt),
			Source:      settingsSourceUser,
		}
	}
	for _, ws := range b.workspaceRoles {
		if _, exists := byName[ws.Name]; !exists {
			order = append(order, ws.Name)
		}
		byName[ws.Name] = ws.clone()
	}
	out := make([]settingsRoleSpec, 0, len(order))
	for _, n := range order {
		out = append(out, byName[n])
	}
	return out
}

func (b *settingsTestBackend) listPayload() json.RawMessage {
	return marshalJSON(map[string]any{
		"roles":    b.mergedRoles(),
		"disabled": b.disabled,
		"choices":  b.choices,
	})
}

func (b *settingsTestBackend) newView(initCtx settingsInitialContext) pluginsurface.View {
	return b.newViewWithShown(initCtx, nil)
}

func (b *settingsTestBackend) newViewWithShown(initCtx settingsInitialContext, shown ui.Reader[bool]) pluginsurface.View {
	return pluginsurface.View{
		PluginID:       "plume.subagents",
		SlotID:         "settings",
		SurfaceID:      "ext:plume.subagents:settings",
		MountSeq:       1,
		Shown:          shown,
		InitialContext: marshalJSON(initCtx),
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			b.calls = append(b.calls, method)
			switch method {
			case settingsRPCListRoles:
				if b.deferListCalls {
					b.pendingLists = append(b.pendingLists, func() {
						if b.listErr != nil {
							done(nil, b.listErr)
							return
						}
						done(b.listPayload(), nil)
					})
					return
				}
				if b.listErr != nil {
					done(nil, b.listErr)
					return
				}
				done(b.listPayload(), nil)

			case settingsRPCSaveRole:
				var in settingsCustomRolePayload
				if decodeJSON(args, &in) {
					cp := in
					cp.Tools = slices.Clone(in.Tools)
					b.lastSaved = &cp
				}
				if b.saveErr != nil {
					done(nil, b.saveErr)
					return
				}
				if b.lastSaved == nil || strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Prompt) == "" {
					done(nil, errors.New("invalid save_role args"))
					return
				}
				cp := *b.lastSaved
				src := settingsSourceUser
				if cp.Scope == settingsSourceWorkspace {
					src = settingsSourceWorkspace
					wsRole := settingsRoleSpec{
						Name: cp.Name, Description: cp.Description, Avatar: cp.Avatar,
						AllTools: cp.AllTools, Tools: slices.Clone(cp.Tools),
						ReadOnly: cp.ReadOnly, Prompt: cp.Prompt, Source: settingsSourceWorkspace,
					}
					idx := slices.IndexFunc(b.workspaceRoles, func(r settingsRoleSpec) bool { return r.Name == cp.Name })
					if idx >= 0 {
						b.workspaceRoles[idx] = wsRole
					} else {
						b.workspaceRoles = append(b.workspaceRoles, wsRole)
					}
				} else {
					b.userRoles[cp.Name] = cp
				}
				done(marshalJSON(map[string]any{"ok": true, "role": settingsRoleSpec{Name: cp.Name, Source: src}}), nil)

			case settingsRPCDeleteRole:
				var in settingsDeleteRPCReq
				_ = decodeJSON(args, &in)
				cp := in
				b.lastDeleteReq = &cp
				if b.deleteErr != nil {
					done(nil, b.deleteErr)
					return
				}
				b.lastDeleted = in.Name
				if in.Scope == settingsSourceWorkspace {
					b.workspaceRoles = slices.DeleteFunc(b.workspaceRoles, func(r settingsRoleSpec) bool {
						return r.Name == in.Name
					})
				} else {
					delete(b.userRoles, in.Name)
				}
				done(marshalJSON(map[string]any{"ok": true, "deleted": in.Name}), nil)

			case settingsRPCSetChoice:
				var in settingsChoice
				_ = decodeJSON(args, &in)
				if in.Model == "" && in.Thinking == "" {
					delete(b.choices, in.Agent)
				} else {
					b.choices[in.Agent] = in
				}
				done(marshalJSON(map[string]any{"ok": true, "agent": in.Agent}), nil)

			case settingsRPCSetDisabled:
				if b.disableErr != nil {
					done(nil, b.disableErr)
					return
				}
				var in struct {
					Agent    string `json:"agent"`
					Disabled bool   `json:"disabled"`
				}
				_ = decodeJSON(args, &in)
				if in.Disabled {
					b.disabled[in.Agent] = true
				} else {
					delete(b.disabled, in.Agent)
				}
				done(marshalJSON(map[string]any{"ok": true, "agent": in.Agent, "disabled": in.Disabled}), nil)

			default:
				done(nil, errors.New("unknown method: "+method))
			}
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			b.subscriber = receive
			return func() {
				b.unsubCount++
				b.subscriber = nil
			}
		},
	}
}

func newSettingsViewTester(
	t *testing.T,
	v pluginsurface.View,
	deps Deps,
	darkSig *ui.Signal[bool],
) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		r := theme.Reader()
		ui.ScrollView().Key("settings-test-scroll").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Background(settingsShell(r)),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
				BuildSettings(v, deps)
			})
		})
	}, 960, 760)
	tester.SetLocale("zh-Hans")
	return tester
}

func TestSettingsScopeFilteringOverridesAndModelThinking(t *testing.T) {
	be := newSettingsTestBackend()
	be.userRoles["explore"] = settingsCustomRolePayload{
		Name:        "explore",
		Description: "Custom explorer",
		Tools:       []string{"read", "grep"},
		ReadOnly:    true,
		Prompt:      "Explore carefully.",
	}
	be.workspaceRoles = []settingsRoleSpec{
		{
			Name:        "proj-helper",
			Description: "Project helper",
			Tools:       []string{"read"},
			Prompt:      "Help this project.",
			Source:      settingsSourceWorkspace,
			SourcePath:  ".plume/agents/proj-helper.md",
		},
	}

	v := be.newView(settingsInitialContext{
		Projects: []settingsProjectChoice{
			{ID: "p1", Name: "Alpha", Path: "/ws/shared"},
			{ID: "p2", Name: "Beta", Path: "/ws/shared"},
		},
		Models:          settingsTestModels(),
		DefaultModel:    "anthropic/claude-sonnet",
		DefaultThinking: "medium",
	})

	darkSig := ui.NewSignal(false)
	tester := newSettingsViewTester(t, v, Deps{}, darkSig)
	tester.Frame()
	tester.Frame()

	// 1. 用户作用域下：explore 归入「已安装」并带「内置 · 已自定义」，行内无多余「只读」标签。
	for _, want := range []string{"已安装", "内置智能体", "内置 · 已自定义", "Custom explorer"} {
		if !tester.HasText(want) {
			t.Fatalf("user scope missing %q; texts=%q", want, tester.Texts())
		}
	}
	if slices.Contains(tester.Texts(), "只读") {
		t.Fatalf("row metadata should match c9e681b7 without extra Read-only tag; texts=%q", tester.Texts())
	}
	joinedUser := strings.Join(tester.Texts(), "\n")
	if strings.Index(joinedUser, "explore") > strings.Index(joinedUser, "内置智能体") {
		t.Fatalf("expected user-customized explore under Installed before Built-in; order:\n%s", joinedUser)
	}

	// 2. 打开作用域下拉菜单：验证同路径项目去重合并为 "Alpha / Beta"，切换至内置与项目作用域。
	if err := tester.Click("查看的项目"); err != nil {
		t.Fatalf("click scope button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Alpha / Beta") || !tester.HasText("内置") {
		t.Fatalf("expected merged project 'Alpha / Beta' and Built-in scope; texts=%q", tester.Texts())
	}

	if err := tester.Click("内置"); err != nil {
		t.Fatalf("select builtin scope failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("已安装") || tester.HasText("proj-helper") {
		t.Fatalf("builtin scope should hide Installed section and workspace custom role; texts=%q", tester.Texts())
	}
	if !tester.HasText("内置智能体") || !tester.HasText("explore") {
		t.Fatalf("builtin scope should list builtin roles; texts=%q", tester.Texts())
	}

	if err := tester.Click("查看的项目"); err != nil {
		t.Fatalf("reopen scope button failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Alpha / Beta"); err != nil {
		t.Fatalf("select merged project scope failed: %v", err)
	}
	tester.Frame()
	tester.Frame()

	joinedProj := strings.Join(tester.Texts(), "\n")
	if !tester.HasText("proj-helper") || !tester.HasText("项目") || !tester.HasText("内置 · 已自定义") {
		t.Fatalf("project scope missing expected entries; texts=%q", tester.Texts())
	}
	if strings.Index(joinedProj, "proj-helper") > strings.Index(joinedProj, "内置智能体") {
		t.Fatalf("expected proj-helper in Installed section; order:\n%s", joinedProj)
	}
	if strings.Index(joinedProj, "explore") < strings.Index(joinedProj, "内置智能体") {
		t.Fatalf("expected user-customized explore moved into Built-in section on project scope; order:\n%s", joinedProj)
	}

	// 3. 搜索过滤：按工具名 grep 搜索命中含 grep 的角色，无结果展示空态。
	if err := tester.Click("搜索智能体..."); err != nil {
		t.Fatalf("focus search input failed: %v", err)
	}
	tester.Type("grep")
	tester.Frame()
	if !tester.HasText("explore") || tester.HasText("verify") {
		t.Fatalf("tool-name search filter mismatch; texts=%q", tester.Texts())
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatalf("clear search failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("搜索智能体..."); err != nil {
		t.Fatalf("refocus search input failed: %v", err)
	}
	tester.Type("no-such-agent-xyz")
	tester.Frame()
	if !tester.HasText("没有找到智能体") {
		t.Fatalf("expected empty search state; texts=%q", tester.Texts())
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatalf("clear empty search failed: %v", err)
	}
	tester.Frame()

	// 4. 思考强度选择：默认 · 中 -> 选「高」触发 subagents.set_choice。
	if !tester.HasText("默认 · 中") {
		t.Fatalf("expected thinking trigger for thinking-capable inherited model; texts=%q", tester.Texts())
	}
	if err := tester.Click("general 默认 · 中"); err != nil {
		t.Fatalf("open thinking menu failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("高"); err != nil {
		t.Fatalf("select high thinking failed: %v", err)
	}
	tester.Frame()
	if ch := be.choices["general"]; ch.Thinking != "high" {
		t.Fatalf("expected general thinking=high persisted via RPC, got %+v", ch)
	}

	// 5. 切换模型为不支持思考的 GPT-5：持久化 model 且清空 thinking，并隐藏思考按钮。
	if err := tester.Click("general 跟随主会话 · Claude Sonnet"); err != nil {
		t.Fatalf("open general model menu failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("GPT-5"); err != nil {
		t.Fatalf("select GPT-5 failed: %v", err)
	}
	tester.Frame()
	if ch := be.choices["general"]; ch.Model != "openai/gpt-5" || ch.Thinking != "" {
		t.Fatalf("expected model=openai/gpt-5 and thinking cleared, got %+v", ch)
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "general 默认 · 中"); ok {
		t.Fatalf("non-thinking model GPT-5 should hide thinking trigger")
	}

	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	settingsAssertCleanReactive(t, tester)
}

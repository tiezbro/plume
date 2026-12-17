// settings_narrow_test.go 回归验证子智能体角色设置页在窄容器下编辑区与右侧模型/思考/开关控件零重叠、无溢出。
package subagents

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func settingsRectsOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W-1 && a.X+a.W > b.X+1 && a.Y < b.Y+b.H-1 && a.Y+a.H > b.Y+1
}

func TestSettingsAgentRowsNoOverlapOnNarrowWidth(t *testing.T) {
	for _, width := range []int{400, 520, 640} {
		be := newSettingsTestBackend()
		v := be.newView(settingsInitialContext{
			Models:          settingsTestModels(),
			DefaultModel:    "anthropic/claude-sonnet",
			DefaultThinking: "medium",
		})

		tester := ui.NewTester(func() {
			pal := theme.Compute(true, theme.AccentBlue, 0.6)
			pal.Reduced = true
			palSig := ui.NewSignal(pal)
			theme.Bind(palSig)
			r := theme.Reader()
			ui.ScrollView().Key("narrow-subagents-scroll").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Background(settingsShell(r)),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
					BuildSettings(v, Deps{})
				})
			})
		}, float32(width), 720)
		tester.SetLocale("zh-Hans")
		tester.Frame()
		tester.Frame()

		maxRight := float32(width) - 15
		searchIn, okS := tester.AccessByRole(ui.RoleTextField, "搜索智能体...")
		if !okS || searchIn.Bounds.W < 100 || searchIn.Bounds.W > 220 || searchIn.Bounds.X+searchIn.Bounds.W > maxRight {
			t.Fatalf("width=%d 工具栏搜索框异常：ok=%v bounds=%#v maxRight=%.1f", width, okS, searchIn.Bounds, maxRight)
		}

		editBtn, okE := tester.AccessByRole(ui.RoleButton, "编辑 general")
		modelBtn, okM := tester.AccessByRole(ui.RoleButton, "general 跟随主会话 · Claude Sonnet")
		thinkBtn, okT := tester.AccessByRole(ui.RoleButton, "general 默认 · 中")
		swCtrl, okSw := tester.AccessByRole(ui.RoleSwitch, "启用 general")
		copyBtn, okC := tester.AccessByRole(ui.RoleButton, "将 general 复制为新智能体")
		if !okE || !okM || !okT || !okSw || !okC {
			t.Fatalf("width=%d 缺少智能体行控件：okE=%v okM=%v okT=%v okSw=%v okC=%v texts=%q",
				width, okE, okM, okT, okSw, okC, tester.Texts())
		}
		if editBtn.Bounds.W < 180 {
			t.Fatalf("width=%d 智能体左侧编辑区被挤压过窄：%#v", width, editBtn.Bounds)
		}
		for name, rect := range map[string]ui.Rect{
			"model": modelBtn.Bounds, "think": thinkBtn.Bounds, "switch": swCtrl.Bounds, "copy": copyBtn.Bounds,
		} {
			if settingsRectsOverlap(editBtn.Bounds, rect) {
				t.Fatalf("width=%d 智能体编辑区与 %s 重叠：edit=%#v ctrl=%#v", width, name, editBtn.Bounds, rect)
			}
			if rect.X+rect.W > maxRight {
				t.Fatalf("width=%d 智能体行控件 %s 溢出容器右边界：ctrl=%#v maxRight=%.1f", width, name, rect, maxRight)
			}
		}
		settingsAssertCleanReactive(t, tester)
	}

	t.Run("en_long_project_400", func(t *testing.T) {
		be := newSettingsTestBackend()
		v := be.newView(settingsInitialContext{
			Projects: []settingsProjectChoice{
				{ID: "p1", Name: "Very Long Multi-Word Enterprise Workspace Name", Path: "/ws/enterprise"},
			},
			Models:          settingsTestModels(),
			DefaultModel:    "anthropic/claude-sonnet",
			DefaultThinking: "medium",
		})
		tester := ui.NewTester(func() {
			pal := theme.Compute(true, theme.AccentBlue, 0.6)
			pal.Reduced = true
			palSig := ui.NewSignal(pal)
			theme.Bind(palSig)
			r := theme.Reader()
			ui.ScrollView().Key("narrow-subagents-en-scroll").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Background(settingsShell(r)),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
					BuildSettings(v, Deps{})
				})
			})
		}, 400, 720)
		tester.SetLocale("en")
		tester.Frame()
		tester.Frame()

		if err := tester.Click("Project shown"); err != nil {
			t.Fatalf("open scope menu failed: %v", err)
		}
		tester.Frame()
		if err := tester.Click("Very Long Multi-Word Enterprise Workspace Name"); err != nil {
			t.Fatalf("select long project failed: %v", err)
		}
		tester.Frame()
		tester.Frame()

		maxRight := float32(400) - 15
		editBtn, okE := tester.AccessByRole(ui.RoleButton, "Edit general")
		copyBtn, okC := tester.AccessByRole(ui.RoleButton, "Duplicate general as a new subagent")
		if !okE || !okC {
			t.Fatalf("en 400px missing controls: okE=%v okC=%v texts=%q", okE, okC, tester.Texts())
		}
		if settingsRectsOverlap(editBtn.Bounds, copyBtn.Bounds) || copyBtn.Bounds.X+copyBtn.Bounds.W > maxRight {
			t.Fatalf("en 400px row overlap or overflow: edit=%#v copy=%#v maxRight=%.1f", editBtn.Bounds, copyBtn.Bounds, maxRight)
		}
		settingsAssertCleanReactive(t, tester)
	})

	t.Run("host_model_picker_400", func(t *testing.T) {
		be := newSettingsTestBackend()
		be.choices["general"] = settingsChoice{Agent: "general", Model: "codex/gpt-5.4"}
		v := be.newView(settingsInitialContext{
			Models:          settingsTestModels(),
			DefaultModel:    "anthropic/claude-sonnet",
			DefaultThinking: "medium",
		})
		deps := Deps{
			ModelPicker: func(opts ModelPickerOptions) {
				action.Button(action.ButtonSpec{
					Key: opts.Key,
					Label: func() string {
						if opts.Selected != "" {
							return opts.Selected
						}
						if opts.FollowDefaultLabel != nil {
							if lbl := opts.FollowDefaultLabel(); lbl != "" {
								return lbl
							}
						}
						return "跟随主会话"
					},
					Tone: action.ToneOutline,
					Size: action.SizeSM,
					OnClick: func() {
						if opts.OnSelect != nil {
							opts.OnSelect("openai/gpt-5")
						}
					},
				})
			},
			EngineMeta: func(provider string) (string, string, bool) {
				if provider == "codex" {
					return "Codex", "terminal", true
				}
				return "", "", false
			},
		}
		var mounted pluginsurface.View = v
		tester := ui.NewTester(func() {
			pal := theme.Compute(true, theme.AccentBlue, 0.6)
			pal.Reduced = true
			palSig := ui.NewSignal(pal)
			theme.Bind(palSig)
			r := theme.Reader()
			ui.ScrollView().Key("narrow-subagents-picker-scroll").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Background(settingsShell(r)),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
					BuildSettings(mounted, deps)
				})
			})
		}, 400, 720)
		tester.SetLocale("zh-Hans")
		tester.Frame()
		tester.Frame()

		maxRight := float32(400) - 15
		editBtn, okE := tester.AccessByRole(ui.RoleButton, "编辑 general")
		pickerBtn, okP := tester.AccessByRole(ui.RoleButton, "codex/gpt-5.4")
		if !okE || !okP {
			t.Fatalf("host picker 400px missing controls: okE=%v okP=%v texts=%q", okE, okP, tester.Texts())
		}
		if settingsRectsOverlap(editBtn.Bounds, pickerBtn.Bounds) || pickerBtn.Bounds.X+pickerBtn.Bounds.W > maxRight {
			t.Fatalf("host picker 400px overlap/overflow: edit=%#v picker=%#v maxRight=%.1f", editBtn.Bounds, pickerBtn.Bounds, maxRight)
		}
		settingsAssertCleanReactive(t, tester)
	})
}

package running_test

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

// TestThinkingOrbMonochromeRenderAndMotion 验证 9 种 Mood 在深/浅色下均为严格纯单色灰白、
// breathing 为中空圆环、时间推进产生运动且 ReduceMotion 冻结在代表帧。
func TestThinkingOrbMonochromeRenderAndMotion(t *testing.T) {
	moods := []string{"breathing", "working", "searching", "solving", "listening", "connecting", "weaving", "composing", "shaping"}
	for _, dark := range []bool{true, false} {
		_ = kit.PlumePalette(dark, s.Hex("#339cff"), 0)
		bg := s.Hex("#191919")
		if !dark {
			bg = s.Hex("#ffffff")
		}
		for _, mood := range moods {
			tt := ui.NewTester(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					anim.DrawThinkingOrbForMood(20, mood, false)
				})
			}, 28, 28)
			tt.SetScale(2)
			img0 := tt.Image()

			var litPixels int
			bgR := uint8(25)
			if !dark {
				bgR = 255
			}
			for y := 0; y < img0.Bounds().Dy(); y++ {
				for x := 0; x < img0.Bounds().Dx(); x++ {
					off := img0.PixOffset(x, y)
					r, g, b := img0.Pix[off], img0.Pix[off+1], img0.Pix[off+2]
					if r != g || g != b {
						t.Fatalf("dark=%v mood=%s (%d,%d) 出现非单色像素 rgb=(%d,%d,%d)", dark, mood, x, y, r, g, b)
					}
					if r != bgR {
						litPixels++
					}
				}
			}
			if litPixels == 0 {
				t.Fatalf("dark=%v mood=%s 渲染结果为空白", dark, mood)
			}

			// breathing 对应 ring 模式，中心点应保持中空背景色。
			if mood == "breathing" {
				cx, cy := img0.Bounds().Dx()/2, img0.Bounds().Dy()/2
				off := img0.PixOffset(cx, cy)
				if img0.Pix[off] != bgR {
					t.Errorf("dark=%v breathing(ring) 中心应中空（背景 %d），实际 %d", dark, bgR, img0.Pix[off])
				}
			}

			tt.Advance(300 * time.Millisecond)
			img1 := tt.Image()
			diff := 0
			for i := range img0.Pix {
				if img0.Pix[i] != img1.Pix[i] {
					diff++
				}
			}
			if diff == 0 {
				t.Errorf("dark=%v mood=%s 推进 300ms 后像素未发生变化", dark, mood)
			}
			assertCleanReactiveExt(t, tt)
		}
	}

	// ReduceMotion 下应冻结在 0.6s 代表帧，推进时间像素不变。
	_ = kit.PlumePalette(true, s.Hex("#339cff"), 0)
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#191919")), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			anim.DrawThinkingOrbForMood(20, "working", true)
		})
	}, 28, 28)
	tt.SetScale(2)
	a := append([]byte(nil), tt.Image().Pix...)
	tt.Advance(500 * time.Millisecond)
	b := tt.Image().Pix
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("ReduceMotion 下思考球不应随时间变化（字节 %d: %d != %d）", i, a[i], b[i])
		}
	}
	assertCleanReactiveExt(t, tt)
}

// TestRunningMoodAndSpinnerAlignment 验证 9 种 Mood 映射（含 weaving 与词边界测试识别）
// 及 StatusSpinner / ActionSpinner 在正常与 ReduceMotion 下的渲染。
func TestRunningMoodAndSpinnerAlignment(t *testing.T) {
	moodCases := []struct {
		tool, summary     string
		retrying, writing bool
		want              string
	}{
		{"bash", "go test ./...", true, false, "connecting"},
		{"bash", "go test ./...", false, false, "solving"},
		{"bash", "pnpm vitest run", false, false, "solving"},
		{"bash", "pytest -q", false, false, "solving"},
		{"bash", "go build ./cmd/latest", false, false, "working"}, // latest 不应误判为 test
		{"bash", "npm run coverage", false, false, "solving"},
		{"todo_write", "拆分步骤", false, false, "weaving"},
		{"checklist", "", false, false, "weaving"},
		{"read", "motion.go", false, false, "listening"},
		{"write", "thinking_orb.go", false, false, "composing"},
		{"edit", "chat.go", false, false, "shaping"},
		{"grep", "drawThinkingOrb", false, false, "searching"},
		{"unknown_tool", "", false, true, "breathing"},
		{"", "", false, true, "composing"},
		{"", "", false, false, "breathing"},
	}
	for _, tc := range moodCases {
		if got := chatrun.RunningMood(tc.tool, tc.summary, tc.retrying, tc.writing); got != tc.want {
			t.Errorf("runningMood(%q, %q, %v, %v) = %q, want %q", tc.tool, tc.summary, tc.retrying, tc.writing, got, tc.want)
		}
	}
	if len(chatrun.MoodPhrases["weaving"]) == 0 {
		t.Fatal("moodPhrases 缺少 weaving 词表")
	}

	// 验证 StatusSpinner 与 ActionSpinner 在正常与 ReduceMotion 下都能正常绘制且 ReduceMotion 静止。
	for _, reduced := range []bool{false, true} {
		tt := ui.NewTester(func() {
			ui.Row().Style(s.Gap(8), s.Padding(4), s.Background(s.Hex("#191919"))).Children(func() {
				anim.DrawStatusSpinner(14, s.Hex("#eeeeee"), reduced)
				anim.DrawActionSpinner(14, s.Hex("#eeeeee"), reduced)
			})
		}, 48, 24)
		tt.SetScale(2)
		before := append([]byte(nil), tt.Image().Pix...)
		tt.Advance(200 * time.Millisecond)
		after := tt.Image().Pix
		diff := 0
		for i := range before {
			if before[i] != after[i] {
				diff++
			}
		}
		if reduced && diff != 0 {
			t.Errorf("reduced=true 时加载器不应继续旋转（diff=%d）", diff)
		}
		if !reduced && diff == 0 {
			t.Error("reduced=false 时加载器应随时间旋转")
		}
		assertCleanReactiveExt(t, tt)
	}
}

// TestRunningIndicatorAndEffortMenuReactiveLifecycle 实测运行状态指示行（运行态→计时→等待审批→结束）
// 与推理强度按钮/点阵滑杆弹层在 MyGo 1.0 Retained 下的完整交互及零信号违规。
func TestRunningIndicatorAndEffortMenuReactiveLifecycle(t *testing.T) {
	a := &state.App{
		CurrentID: "s-run-smoke",
		Models: []state.ComposerModel{{
			Id: "anthropic/claude-sonnet-4", ModelID: "claude-sonnet-4", Name: "Claude Sonnet",
			Provider: "Anthropic", SupportsThinking: true,
		}},
		ModelIdx: 0,
	}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s-run-smoke"
	sv := &state.SessionView{Id: "s-run-smoke"}
	msg := &state.ChatMessage{Id: 101, Thinking: "analyzing problem"}
	turnSig := ui.NewSignalFunc([]*state.ChatMessage{msg}, nil)
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
				chatrun.BuildRunningIndicatorForLive(a, sv, cp, turnSig.Get, func() *state.ChatMessage { return msg })
				chatrun.BuildThinkingTriggerFor(a, &chatrun.Host{}, false, cp)
				chatrun.BuildThinkingMenu(a, &chatrun.Host{})
			})
		})
	}, 640, 480)
	tt.Frame()
	tt.Advance(1500 * time.Millisecond)

	// 推进时钟后应渲染估算 token 或秒表，且点击思考触发器可打开点阵滑杆弹层。
	if !tt.HasText("tokens") && !tt.HasText("1s") {
		t.Fatalf("运行指示行推进 1.5s 后应显示计时或 token，实际 texts=%q", tt.Texts())
	}
	if err := tt.Click("推理强度"); err != nil {
		// 触发器无障碍标签含当前档位名，改按前缀按钮查找。
		for _, acc := range tt.AccessAll() {
			if acc.Role == ui.RoleButton && acc.Bounds.W > 0 {
				tt.ClickAt(acc.Bounds.Center())
				break
			}
		}
	}
	tt.Advance(160 * time.Millisecond)
	if !a.PaneScopeFor(cp).ThinkingOpen {
		t.Fatalf("点击推理强度按钮后应打开思考档位菜单")
	}

	// 消息结束后应切换为透明占位槽且不残留运行读数。
	msg.Done = true
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	if tt.HasText("tokens") {
		t.Fatalf("消息完成后运行指示行应隐藏为透明槽，实际 texts=%q", tt.Texts())
	}
	assertCleanReactiveExt(t, tt)
}

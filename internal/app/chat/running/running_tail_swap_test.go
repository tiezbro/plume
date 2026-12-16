// running_tail_swap_test.go 回归验证流式指示行「实时速率/心电图」与「静候下文」互斥切换原地淡切零横飞。
package running_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func TestRunningTailStallAndResumeInPlaceSwap(t *testing.T) {
	for _, rowW := range []float32{640, 440} {
		t.Run(fmt.Sprintf("w=%.0f", rowW), func(t *testing.T) {
			a := &state.App{CurrentID: "sess-tail-swap"}
			a.Prefs.ReduceMotion = "off"
			cp := a.EnsurePanes().Primary
			cp.SessionID = "sess-tail-swap"

			var msg *state.ChatMessage
			sv := &state.SessionView{
				Id:     "sess-tail-swap",
				Cancel: func() {},
			}
			p := kit.PlumePalette(false, s.Hex("#339cff"), 0)

			tt := ui.NewTester(func() {
				c := ui.Current()
				if msg == nil {
					now := c.Now()
					msg = &state.ChatMessage{
						Id:        200,
						Seq:       1,
						Done:      false,
						CreatedAt: now,
						StartedAt: now,
						Thinking:  "开始思考",
					}
					sv.Messages = []*state.ChatMessage{msg}
				}
				theme.With(p, func() {
					ui.Column().Style(s.Width(rowW), s.Height(60), s.Padding(8), s.Background(p.Shell)).Children(func() {
						chatrun.BuildRunningIndicatorForLive(
							a,
							sv,
							cp,
							func() []*state.ChatMessage { return sv.Messages },
							func() *state.ChatMessage { return msg },
						)
					})
				})
			}, rowW, 60)
			tt.SetLocale("zh-Hans")
			tt.Frame()

			// 1. 持续流式思考建立稳定的 tok/s 速率与心电图脉冲。
			for range 6 {
				msg.Thinking += "持续输出思考内容以便建立稳定的实时输出速率和心电图脉冲记录。"
				msg.SyncStream(true)
				a.Signals.Notify(kit.DomainChat)
				tt.Frame()
				tt.Advance(350 * time.Millisecond)
			}
			tt.Advance(250 * time.Millisecond)

			rateBefore, okRate := findRunningTextRect(tt, func(tx string) bool { return strings.Contains(tx, "tok/s") })
			if !okRate {
				t.Fatalf("停顿前应稳定显示 tok/s，实际 texts=%q", tt.Texts())
			}
			anchorX := rateBefore.X

			// 2. 推进至断流 4 秒前夕，再逐帧（16ms）跨过 4 秒阈值触发「静候下文」。
			tt.Advance(3250 * time.Millisecond)

			type frameSample struct {
				step      int
				stageRect ui.Rect
				hasStage  bool
				stageInk  int
				rateInk   int
			}
			var stallSamples []frameSample
			for step := 0; step < 36; step++ {
				tt.Frame()
				stRect, hasSt := findRunningTextRect(tt, func(tx string) bool { return strings.HasPrefix(tx, "静候下文") })
				stInk := 0
				if hasSt {
					stInk, _ = measureTextInk(tt, stRect)
				}
				rRect, hasR := findRunningTextRect(tt, func(tx string) bool { return strings.Contains(tx, "tok/s") })
				rInk := 0
				if hasR {
					rInk, _ = measureTextInk(tt, rRect)
				}
				stallSamples = append(stallSamples, frameSample{
					step:      step,
					stageRect: stRect,
					hasStage:  hasSt,
					stageInk:  stInk,
					rateInk:   rInk,
				})
			}

			finalStage, okStage := findRunningTextRect(tt, func(tx string) bool { return strings.HasPrefix(tx, "静候下文") })
			if !okStage {
				t.Fatalf("断流满 4 秒后应稳定显示「静候下文」，实际 texts=%q", tt.Texts())
			}
			if math.Abs(float64(finalStage.X-anchorX)) > 16 {
				t.Fatalf("「静候下文」落点应与原 tok/s 锚点对齐（允许短语微调）：anchorX=%.1f finalStage.X=%.1f", anchorX, finalStage.X)
			}

			sawStageVisible := false
			sawCleanHandoffDip := false
			firstStageStep := -1
			for _, smp := range stallSamples {
				if !smp.hasStage {
					continue
				}
				if firstStageStep < 0 {
					firstStageStep = smp.step
				}
				dx := smp.stageRect.X - finalStage.X
				if math.Abs(float64(dx)) > 4.5 {
					t.Fatalf("停顿第 %d 帧「静候下文」发生横向飞入：curX=%.1f finalX=%.1f dx=%.1fpx ink=%d",
						smp.step, smp.stageRect.X, finalStage.X, dx, smp.stageInk)
				}
				if smp.step >= firstStageStep+2 && smp.step <= firstStageStep+8 && smp.stageInk < 25 {
					sawCleanHandoffDip = true
				}
				if smp.stageInk > 200 && smp.step > firstStageStep+4 {
					sawStageVisible = true
				}
				if smp.stageInk > 0 && smp.rateInk > 0 {
					t.Fatalf("停顿第 %d 帧出现 tok/s 与「静候下文」同帧并存：rateInk=%d stageInk=%d",
						smp.step, smp.rateInk, smp.stageInk)
				}
			}
			if !sawCleanHandoffDip {
				t.Fatal("停顿切换应在旧态 70ms 退尽处出现低墨水错峰交接谷值，避免新旧原地叠字")
			}
			if !sawStageVisible {
				t.Fatal("停顿过渡窗口内未观测到「静候下文」可见像素")
			}

			// 3. 恢复流式输出：验证「静候下文」原地淡出不被向右推飞，且 tok/s 原地回归。
			rightOvershootX := finalStage.X + finalStage.W + 50
			msg.Thinking += "恢复流式输出，确认「静候下文」原地淡出且不向右推飞。"
			msg.SyncStream(true)
			a.Signals.Notify(kit.DomainChat)

			sawRateReturn := false
			sawResumeDip := false
			for step := 0; step < 24; step++ {
				tt.Frame()
				if stRect, ok := findRunningTextRect(tt, func(tx string) bool { return strings.HasPrefix(tx, "静候下文") }); ok {
					if ink, _ := measureTextInk(tt, stRect); ink > 0 {
						dx := stRect.X - finalStage.X
						if math.Abs(float64(dx)) > 4.5 {
							t.Fatalf("恢复流式第 %d 帧「静候下文」被向右推飞：curX=%.1f finalX=%.1f dx=%.1fpx ink=%d",
								step, stRect.X, finalStage.X, dx, ink)
						}
					}
				}
				if rightOvershootX+40 < rowW-8 {
					if strayInk, _ := measureTextInk(tt, ui.Rect{X: rightOvershootX, Y: 8, W: rowW - 8 - rightOvershootX, H: 28}); strayInk > 12 {
						t.Fatalf("恢复流式第 %d 帧在右侧越界区 [%.1f..%.1f] 检出被右推的残影像素：ink=%d",
							step, rightOvershootX, rowW-8, strayInk)
					}
				}
				if rRect, ok := findRunningTextRect(tt, func(tx string) bool { return strings.Contains(tx, "tok/s") }); ok {
					ink, _ := measureTextInk(tt, rRect)
					if step >= 2 && step <= 8 && ink < 25 {
						sawResumeDip = true
					}
					if ink > 100 && step > 4 {
						sawRateReturn = true
					}
					dx := rRect.X - finalStage.X
					if math.Abs(float64(dx)) > 4.5 {
						t.Fatalf("恢复流式第 %d 帧 tok/s 回归锚点偏移：curX=%.1f wantX=%.1f dx=%.1fpx",
							step, rRect.X, finalStage.X, dx)
					}
				}
			}
			if !sawResumeDip {
				t.Fatal("恢复流式切换应在「静候下文」70ms 退尽处出现错峰交接谷值，避免新旧原地叠字")
			}
			if !sawRateReturn {
				t.Fatalf("恢复流式后应切回 tok/s，实际 texts=%q", tt.Texts())
			}

			// 4. 宽屏下继续静默满 15 秒：验证两位数「静候下文 1x 秒」告警态不裁切且零信号异常。
			if rowW >= 600 {
				tt.Advance(15500 * time.Millisecond)
				warnRect, okWarn := findRunningTextRect(tt, func(tx string) bool { return strings.HasPrefix(tx, "静候下文 1") })
				if !okWarn {
					t.Fatalf("静默满 15 秒后应更新为两位数「静候下文 1x 秒」，实际 texts=%q", tt.Texts())
				}
				if warnRect.X+warnRect.W > rowW-4 {
					t.Fatalf("静候两位数文本越出容器右边界：rect=%+v rowW=%.0f", warnRect, rowW)
				}
			}
			assertCleanReactiveExt(t, tt)
		})
	}
}

func TestRunningTailFirstTokenSyncAndReducedMotion(t *testing.T) {
	// 1. 首字同时打开 tokens 与 trace 时，零未追踪信号且平稳落位。
	a := &state.App{CurrentID: "sess-tail-first"}
	a.Prefs.ReduceMotion = "off"
	cp := a.EnsurePanes().Primary
	cp.SessionID = "sess-tail-first"

	var msg *state.ChatMessage
	sv := &state.SessionView{Id: "sess-tail-first", Cancel: func() {}}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0)

	tt := ui.NewTester(func() {
		c := ui.Current()
		if msg == nil {
			now := c.Now()
			msg = &state.ChatMessage{Id: 210, Seq: 1, Done: false, CreatedAt: now, StartedAt: now}
			sv.Messages = []*state.ChatMessage{msg}
		}
		theme.With(p, func() {
			ui.Column().Style(s.Width(640), s.Height(60), s.Padding(8), s.Background(p.Shell)).Children(func() {
				chatrun.BuildRunningIndicatorForLive(
					a,
					sv,
					cp,
					func() []*state.ChatMessage { return sv.Messages },
					func() *state.ChatMessage { return msg },
				)
			})
		})
	}, 640, 60)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Advance(220 * time.Millisecond)

	msg.Thinking = "首段流式思考内容到达，同时打开 tokens 与心电图轨迹。"
	msg.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
	for range 16 {
		tt.Frame()
	}
	if _, ok := findRunningTextRect(tt, func(tx string) bool { return strings.Contains(tx, "tokens") }); !ok {
		t.Fatalf("首字到达后应显示 tokens，实际 texts=%q", tt.Texts())
	}
	assertCleanReactiveExt(t, tt)

	// 2. ReduceMotion 下停顿与恢复均首帧瞬切到位，无 70ms AfterExits 等待。
	aRed := &state.App{CurrentID: "sess-tail-red"}
	aRed.Prefs.ReduceMotion = "on"
	cpRed := aRed.EnsurePanes().Primary
	cpRed.SessionID = "sess-tail-red"

	var msgRed *state.ChatMessage
	svRed := &state.SessionView{Id: "sess-tail-red", Cancel: func() {}}
	ttRed := ui.NewTester(func() {
		c := ui.Current()
		if msgRed == nil {
			now := c.Now()
			msgRed = &state.ChatMessage{Id: 220, Seq: 1, Done: false, CreatedAt: now, StartedAt: now, Thinking: "初始思考"}
			svRed.Messages = []*state.ChatMessage{msgRed}
		}
		theme.With(p, func() {
			ui.Column().Style(s.Width(640), s.Height(60), s.Padding(8), s.Background(p.Shell)).Children(func() {
				chatrun.BuildRunningIndicatorForLive(
					aRed,
					svRed,
					cpRed,
					func() []*state.ChatMessage { return svRed.Messages },
					func() *state.ChatMessage { return msgRed },
				)
			})
		})
	}, 640, 60)
	ttRed.SetLocale("zh-Hans")
	ttRed.Frame()

	for range 5 {
		msgRed.Thinking += "持续流式思考建立速率样本。"
		msgRed.SyncStream(true)
		aRed.Signals.Notify(kit.DomainChat)
		ttRed.Frame()
		ttRed.Advance(350 * time.Millisecond)
	}
	ttRed.Advance(4100 * time.Millisecond)
	stRect, ok := findRunningTextRect(ttRed, func(tx string) bool { return strings.HasPrefix(tx, "静候下文") })
	if !ok {
		t.Fatalf("ReduceMotion 下断流满 4 秒应立即显示「静候下文」，实际 texts=%q", ttRed.Texts())
	}
	if ink, _ := measureTextInk(ttRed, stRect); ink < 50 {
		t.Fatalf("ReduceMotion 下「静候下文」应满亮渲染：ink=%d", ink)
	}
	msgRed.Thinking += "恢复输出。"
	msgRed.SyncStream(true)
	aRed.Signals.Notify(kit.DomainChat)
	ttRed.Frame()
	if rRect, ok := findRunningTextRect(ttRed, func(tx string) bool { return strings.Contains(tx, "tok/s") }); !ok {
		t.Fatalf("ReduceMotion 下恢复流式首帧应立即显示 tok/s，实际 texts=%q", ttRed.Texts())
	} else if ink, _ := measureTextInk(ttRed, rRect); ink < 30 {
		t.Fatalf("ReduceMotion 下 tok/s 首帧应满亮渲染：ink=%d", ink)
	}
	assertCleanReactiveExt(t, ttRed)
}

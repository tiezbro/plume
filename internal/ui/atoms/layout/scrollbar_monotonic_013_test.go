// scrollbar_monotonic_013_test.go 回归验证 #013 跨未测量大块行向上滚动时
// OverlayScrollbar 滑块绝不骤缩反向下跳，且滚到顶归 0、滚到底归底、调头不瞬移、拖拽 1:1 跟手。
package layout

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

// buildUnmeasuredTallHistoryListHarness 构造与 #013 同构的变高虚拟列表：
// 上方为超高未测量历史大块，底部为短消息（初始 FollowEnd 停在底端）。
func buildUnmeasuredTallHistoryListHarness(t *testing.T, key string, totalRows, shortTail int, tallBase, tallStep, shortH, viewH float32) (*ui.Tester, *ui.ScrollState, **ui.ListElement[int, int]) {
	t.Helper()
	st := ui.NewScrollState()
	rows := make([]int, totalRows)
	for i := range rows {
		rows[i] = i
	}
	var listEl *ui.ListElement[int, int]
	p := testLayoutPalette(false)

	tt := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			wrap := ui.Box().Key(key+"-wrap").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
			wrap.Children(func() {
				listEl = ui.List(
					func() []int { return rows },
					func(id int) int { return id },
					func(id int, _ ui.ListRow) {
						h := shortH
						if id < totalRows-shortTail {
							h = tallBase + float32(id%4)*tallStep
						} else if id%2 == 1 {
							h = max(float32(28), shortH-6)
						}
						ui.Box().Key(fmt.Sprintf("%s-row-%d", key, id)).Style(
							s.Width(s.Fill), s.Height(h),
						).Label(fmt.Sprintf("HIST-%03d", id))
					},
				).Overscan(2).FollowEnd().Style(s.Width(s.Fill), s.Height(s.Fill))
				listEl.TrackScroll(st).Scrollbars(false)
				AttachNativeListPhysics(key, wrap, listEl.Element, st, NativeScrollOptions{
					TopInset:      6,
					BottomInset:   func() float32 { return 10 },
					AlwaysShowBar: true,
					OnScrollEvent: func(ev ui.ScrollEvent) {
						if ev.DY < 0 && listEl != nil {
							listEl.HoldPlace()
						}
					},
					OnUserDrag: func() {
						if listEl != nil {
							listEl.HoldPlace()
						}
					},
				})
			})
		})
	}, 480, viewH)
	tt.Frame()
	tt.Frame()
	return tt, st, &listEl
}

// TestScrollbar013UpScrollAcrossUnmeasuredTallRowsNeverJumpsDown 复现并验证 #013 滑块骤缩与反跳：
// 覆盖两组同构压力配置：
// 1. 013 录屏同构大滑块场景（初始滑块约 110~150 DIP，跨入未测量大块行时旧代码会骤缩并反向下跳 +30~+60 DIP）；
// 2. 120 行超长会话场景（即使接近最小滑块高，跨未测量行时同样 0 反向下跳）；
// 同时验证：滚到顶部必然归 0、滚回底部必然精确贴底、调头向下滚不瞬移、拖拽 1:1 跟手。
func TestScrollbar013UpScrollAcrossUnmeasuredTallRowsNeverJumpsDown(t *testing.T) {
	cases := []struct {
		name      string
		totalRows int
		shortTail int
		tallBase  float32
		tallStep  float32
		shortH    float32
		viewH     float32
		stepDY    float32
		steps     int
	}{
		// 对齐 013 录屏 f_0136->f_0141：初始滑块长 ~130 DIP (260px)，上滚跨入大块后估算暴涨。
		{"tall_thumb_shrink_and_reverse_jump", 70, 22, 340, 120, 42, 760, -40, 55},
		// 120 行长会话极端场景。
		{"long_120_rows_unmeasured_history", 120, 18, 240, 100, 42, 640, -48, 60},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt, st, listPtr := buildUnmeasuredTallHistoryListHarness(t, "sb-mono-"+tc.name, tc.totalRows, tc.shortTail, tc.tallBase, tc.tallStep, tc.shortH, tc.viewH)
			listEl := *listPtr
			if listEl == nil || !listEl.AtEnd() {
				t.Fatalf("初始列表应在底端：AtEnd=%v Y=%.1f MaxY=%.1f", listEl != nil && listEl.AtEnd(), st.Y(), st.MaxY())
			}

			// 直接扫描真实渲染帧右侧滑块列像素（x = 480 - 4），精确读取肉眼可见滑块的顶边与高度。
			bg := testLayoutPalette(false).Shell
			pillRect := func() (ui.Rect, bool) {
				img := tt.Image()
				if img == nil {
					return ui.Rect{}, false
				}
				x := 480 - 4
				topY, botY := -1, -1
				for y := 6; y < int(tc.viewH)-10; y++ {
					off := img.PixOffset(x, y)
					r, g, b := img.Pix[off], img.Pix[off+1], img.Pix[off+2]
					dr, dg, db := int(r)-int(bg.R), int(g)-int(bg.G), int(b)-int(bg.B)
					if dr < 0 {
						dr = -dr
					}
					if dg < 0 {
						dg = -dg
					}
					if db < 0 {
						db = -db
					}
					if dr+dg+db >= 90 {
						if topY < 0 {
							topY = y
						}
						botY = y
					}
				}
				if topY < 0 {
					return ui.Rect{}, false
				}
				return ui.Rect{X: float32(x), Y: float32(topY), W: 4, H: float32(botY - topY + 1)}, true
			}

			initPill, ok := pillRect()
			if !ok {
				t.Fatal("未找到渲染中的 OverlayScrollbar 滑块像素")
			}
			prevTop, prevH := initPill.Y, initPill.H
			prevMaxY := st.MaxY()
			maxYJumpCount := 0
			maxReverseDownJump := float32(0)
			maxSingleFrameShrink := float32(0)

			midPt := ui.Point{X: 200, Y: tc.viewH / 2}
			for step := 1; step <= tc.steps; step++ {
				tt.Wheel(midPt, 0, tc.stepDY, true, 0)
				tt.Advance(16 * time.Millisecond)
				curMaxY := st.MaxY()
				if curMaxY-prevMaxY > 100 {
					maxYJumpCount++
				}
				prevMaxY = curMaxY

				curPill, ok := pillRect()
				if !ok {
					t.Fatalf("第 %d 步上滚后滑块消失", step)
				}
				if curPill.Y-prevTop > maxReverseDownJump {
					maxReverseDownJump = curPill.Y - prevTop
				}
				if prevH-curPill.H > maxSingleFrameShrink {
					maxSingleFrameShrink = prevH - curPill.H
				}
				if curPill.Y > prevTop+0.5 || prevH-curPill.H > 12 {
					t.Logf("[%s] step=%02d JUMP/SHRINK: prevTop=%.1f -> curTop=%.1f (%+.1f DIP) prevH=%.1f -> curH=%.1f (%+.1f DIP) Y=%.1f MaxY=%.1f",
						tc.name, step, prevTop, curPill.Y, curPill.Y-prevTop, prevH, curPill.H, curPill.H-prevH, st.Y(), st.MaxY())
				}
				prevTop, prevH = curPill.Y, curPill.H
			}
			t.Logf("[%s] 上滚 %d 步汇总: initH=%.1f maxYJumpCount=%d maxReverseDownJump=%.1f DIP maxSingleFrameShrink=%.1f DIP finalTop=%.1f finalH=%.1f Y=%.1f MaxY=%.1f",
				tc.name, tc.steps, initPill.H, maxYJumpCount, maxReverseDownJump, maxSingleFrameShrink, prevTop, prevH, st.Y(), st.MaxY())

			if maxYJumpCount == 0 {
				t.Fatal("测试前置未触发未测量大块行导致的 MaxY 暴涨，场景构造无效")
			}
			if maxReverseDownJump > 0.5 {
				t.Fatalf("向上滚动跨未测量大块行时滑块发生反向下跳！maxReverseDownJump=%.1f DIP（应 <= 0.5）", maxReverseDownJump)
			}
			if maxSingleFrameShrink > 12 {
				t.Fatalf("向上滚动跨未测量大块行时滑块单帧骤缩过猛！maxSingleFrameShrink=%.1f DIP（应 <= 12）", maxSingleFrameShrink)
			}
			// 验证滑块并非卡死不动：持续上滚 55-60 步后，滑块顶边必须相对初始位明显上移。
			if initPill.Y-prevTop < 20 {
				t.Fatalf("滑块在上滚期间疑似卡死：initTop=%.1f finalTop=%.1f", initPill.Y, prevTop)
			}

			// 验证调头向下滚不出现瞬间猛跳，再滚至最顶部必然归 0，滚回最底部必然精确贴底。
			beforeDown, _ := pillRect()
			tt.Wheel(midPt, 0, 40, true, 0)
			tt.Advance(16 * time.Millisecond)
			afterDown, _ := pillRect()
			if afterDown.Y < beforeDown.Y-0.5 {
				t.Fatalf("调头向下滚滑块反向跳跃：before=%.1f after=%.1f", beforeDown.Y, afterDown.Y)
			}
			if afterDown.Y-beforeDown.Y > 36 {
				t.Fatalf("调头向下滚首帧滑块猛跳突兀：before=%.1f after=%.1f (+%.1f DIP)", beforeDown.Y, afterDown.Y, afterDown.Y-beforeDown.Y)
			}

			for range 160 {
				if st.Y() <= 0.5 {
					break
				}
				tt.Wheel(midPt, 0, -450, true, 0)
				tt.Advance(16 * time.Millisecond)
			}
			topPill, ok := pillRect()
			if !ok || topPill.Y > 7.5 {
				t.Fatalf("滚至顶部后滑块顶边必须归 0（含 topInset=6）：ok=%v topY=%.1f stY=%.1f", ok, topPill.Y, st.Y())
			}

			listEl.ScrollToEnd()
			tt.Frame()
			tt.Frame()
			botPill, ok := pillRect()
			trackBot := tc.viewH - 10
			if !ok || abs32((botPill.Y+botPill.H)-trackBot) > 1.5 {
				t.Fatalf("滚回底部后滑块底边必须精确贴底：ok=%v bot=%.1f want=%.1f Y=%.1f MaxY=%.1f",
					ok, botPill.Y+botPill.H, trackBot, st.Y(), st.MaxY())
			}

			// 验证稳定器介入后拖拽滑块仍 1:1 跟手、按下不跳位、松手不瞬移。
			for range 15 {
				tt.Wheel(midPt, 0, -48, true, 0)
				tt.Advance(16 * time.Millisecond)
			}
			beforePress, ok := pillRect()
			if !ok {
				t.Fatal("拖拽前滑块不可见")
			}
			grabX := float32(480 - 4)
			grabY := beforePress.Y + beforePress.H/2
			tt.MoveTo(ui.Point{X: grabX, Y: grabY})
			tt.Press(ui.Point{X: grabX, Y: grabY}, 0)
			afterPress, _ := pillRect()
			if abs32(afterPress.Y-beforePress.Y) > 1.5 {
				t.Fatalf("稳定器介入后按下滑块不应瞬移跳位：before=%.1f after=%.1f", beforePress.Y, afterPress.Y)
			}
			tt.MoveTo(ui.Point{X: grabX, Y: grabY - 60})
			tt.Advance(16 * time.Millisecond)
			afterDrag, _ := pillRect()
			if abs32((beforePress.Y-afterDrag.Y)-60) > 2.5 {
				t.Fatalf("拖拽滑块上移 60 DIP 应 1:1 跟手：before=%.1f after=%.1f moved=%.1f", beforePress.Y, afterDrag.Y, beforePress.Y-afterDrag.Y)
			}
			tt.Release(ui.Point{X: grabX, Y: grabY - 60})
			tt.Advance(16 * time.Millisecond)
			afterRelease, _ := pillRect()
			if abs32(afterRelease.Y-afterDrag.Y) > 1.5 {
				t.Fatalf("拖拽松手后滑块不应跳变：drag=%.1f release=%.1f", afterDrag.Y, afterRelease.Y)
			}
			assertCleanReactive(t, tt)
		})
	}
}

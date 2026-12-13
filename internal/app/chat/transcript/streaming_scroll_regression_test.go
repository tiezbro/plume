// streaming_scroll_regression_test.go 回归验证 #012 对话流 4 种流式滚动交互与离底暂停 60fps 追高重排：
// 1. 滑块拖拽：流式持续输出期间按压即解绑 FollowEnd、零抓空、不反拉、不比例漂移、松手停稳、回底恢复跟随；
// 2. 轨道点击：流式期间点击上方轨道平滑翻页离底、不被吸回；
// 3. 触控板滚轮：流式期间精准向上滚动首帧挣脱 FollowEnd、顶部阅读锚点零漂移、回底恢复跟随；
// 4. 外接鼠标滚轮：流式期间 150ms 惯性滑行完整走完不被误杀、停稳不反拉；
// 5. 离底暂停 buildGrowingReply：滚离底部或拖拽滑块后零每帧 pinnedHSig 高度改写重排，回底无缝恢复。
package transcript

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func setupStreaming012Transcript(t *testing.T, id string) (*state.App, *state.SessionView, *state.ChatMessage, *state.TranscriptViewport, *ui.Tester) {
	t.Helper()
	sv := makeMultiRoundView(id, 8, false)
	now := time.Unix(1_700_000_000, 0)
	for i, msg := range sv.Messages {
		if msg != nil && msg.Mine {
			msg.Text = fmt.Sprintf("HISTORY-ANCHOR-%02d 请详细分析架构并给出分步方案。", i)
		}
	}
	user := &state.ChatMessage{Id: 801, Seq: 801, Mine: true, Done: true, CreatedAt: now, Text: "请持续流式输出长篇分析报告。"}
	reply := &state.ChatMessage{
		Id: 802, Seq: 802, Mine: false, Done: false, CreatedAt: now, StartedAt: now, ModelID: "model-a",
		Text: "## 流式分析报告\n\n第一段初始化正文，确保回复行立即挂载并开始平滑长高。\n",
	}
	sv.Messages = append(sv.Messages, user, reply)
	sv.Cancel = func() {}

	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "off"
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "流式滚动回归", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = 820
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	p := theme.Compute(false, s.RGB(59, 130, 246), 0.5)
	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			BuildTranscriptFor(a, &Host{}, sv, cp)
		})
	}, 820, 480)
	tt.SetLocale("zh-Hans")
	for i := 0; i < 6; i++ {
		reply.Text += fmt.Sprintf("\n- 初始段落条目 %02d：保证列表在测试开始时已经充分溢出并处于贴底跟随态。", i)
		reply.SyncStream(true)
		a.Signals.Notify(kit.DomainChat)
		tt.Advance(32 * time.Millisecond)
	}
	vp := a.TranscriptViewportFor(cp, sv)
	if vp == nil || vp.ListEl == nil || vp.ScrollState == nil || vp.ScrollState.MaxY() < 300 {
		t.Fatalf("对话流未正确溢出挂载：vp=%v MaxY=%.1f", vp != nil, kit.ScrollMaxY(vp.ScrollState))
	}
	return a, sv, reply, vp, tt
}

func appendStreamChunk(a *state.App, reply *state.ChatMessage, seq int) {
	reply.Text += fmt.Sprintf("\n%d. 流式增量输出行：持续拉高对话流内容，用于验证滚动稳定性与零反拉体验（chunk-%03d）。", seq, seq)
	reply.SyncStream(true)
	a.Signals.Notify(kit.DomainChat)
}

func firstVisibleHistoryAnchor(tt *ui.Tester, listRect ui.Rect) (string, ui.Rect, bool) {
	for _, acc := range tt.AccessAll() {
		if strings.Contains(acc.Name, "HISTORY-ANCHOR-") && acc.Bounds.H > 0 &&
			acc.Bounds.Y >= listRect.Y+4 && acc.Bounds.Y+acc.Bounds.H <= listRect.Y+listRect.H-4 {
			if r, ok := tt.Find(acc.Name); ok {
				return acc.Name, r, true
			}
		}
	}
	return "", ui.Rect{}, false
}

// TestStreaming012TranscriptScrollbarDragTrackClickTrackpadAndWheel 端到端覆盖对话流 4 种流式滚动交互。
func TestStreaming012TranscriptScrollbarDragTrackClickTrackpadAndWheel(t *testing.T) {
	t.Run("scrollbar_drag_no_fight_no_drift_and_resume_at_bottom", func(t *testing.T) {
		a, _, reply, vp, tt := setupStreaming012Transcript(t, "sess-012-drag")
		st := vp.ScrollState
		listRect := vp.ListEl.Bounds()
		if !vp.ListEl.AtEnd() {
			t.Fatalf("前置应在底部跟随态：Y=%.1f MaxY=%.1f", st.Y(), st.MaxY())
		}

		// 先等滚动条彻底淡出隐藏，验证右缘移入即刻抓中（零抓空）。
		tt.MoveTo(ui.Point{X: 200, Y: 200})
		for range 70 {
			tt.Advance(16 * time.Millisecond)
		}

		// 移入右缘靠近底端滑块中心并立刻按下（不额外 Advance 等淡入）。
		edgeX := listRect.X + listRect.W - 4
		grabY := listRect.Y + listRect.H - 28
		tt.MoveTo(ui.Point{X: edgeX, Y: grabY})
		tt.Press(ui.Point{X: edgeX, Y: grabY}, 0)

		// 流式高速追加多行 Markdown，同时向上拖动滑块 108px，验证可视顶部行单调向上不反拉。
		prevFirst, _ := vp.ListEl.Visible()
		for step := 1; step <= 6; step++ {
			appendStreamChunk(a, reply, step)
			appendStreamChunk(a, reply, step+100)
			tt.MoveTo(ui.Point{X: edgeX, Y: grabY - float32(step*18)})
			tt.Advance(16 * time.Millisecond)
			curFirst, _ := vp.ListEl.Visible()
			if curFirst > prevFirst {
				t.Fatalf("拖拽滑块第 %d 步发生向下反拉：prevFirst=%d curFirst=%d", step, prevFirst, curFirst)
			}
			prevFirst = curFirst
		}

		// 松手后继续高速流式输出 25 帧：顶部可见历史锚点屏幕纵坐标与 scrollY 纹丝不动，绝不被拉回底。
		tt.Release(ui.Point{X: edgeX, Y: grabY - 108})
		tt.Frame()
		anchorName, _, hasAnchor := firstVisibleHistoryAnchor(tt, listRect)
		if !hasAnchor {
			t.Fatalf("向上拖拽后应显示历史消息锚点，texts=%q", tt.Texts())
		}
		anchorRect, ok := tt.Find(anchorName)
		if !ok {
			t.Fatalf("未定位到松手锚点 %q", anchorName)
		}
		for step := 7; step <= 31; step++ {
			appendStreamChunk(a, reply, step)
			tt.Advance(32 * time.Millisecond)
			curRect, ok := tt.Find(anchorName)
			if !ok || math.Abs(float64(curRect.Y-anchorRect.Y)) > 1.5 {
				t.Fatalf("松手后流式第 %d 帧阅读锚点漂移或被反拉：anchor=%q baseY=%.1f curY=%.1f ok=%v Y=%.1f MaxY=%.1f AtEnd=%v", step, anchorName, anchorRect.Y, curRect.Y, ok, st.Y(), st.MaxY(), vp.ListEl.AtEnd())
			}
		}
		if vp.ListEl.AtEnd() {
			t.Fatalf("离底阅读期间绝不应被吸回底部：Y=%.1f MaxY=%.1f", st.Y(), st.MaxY())
		}

		// 主动滚回底部后应自动恢复贴底跟随。
		vp.ListEl.ScrollToEnd()
		tt.Frame()
		for step := 32; step <= 38; step++ {
			appendStreamChunk(a, reply, step)
			tt.Advance(32 * time.Millisecond)
		}
		if !vp.ListEl.AtEnd() && st.MaxY()-st.Y() > 8 {
			t.Fatalf("滚回底部后应自动恢复贴底跟随：AtEnd=%v Y=%.1f MaxY=%.1f", vp.ListEl.AtEnd(), st.Y(), st.MaxY())
		}
		assertTranscriptCleanReactive(t, tt)
	})

	t.Run("track_click_page_up_stays_away_during_streaming", func(t *testing.T) {
		a, _, reply, vp, tt := setupStreaming012Transcript(t, "sess-012-track")
		st := vp.ScrollState
		listRect := vp.ListEl.Bounds()
		startFirst, _ := vp.ListEl.Visible()

		edgeX := listRect.X + listRect.W - 4
		trackUpY := listRect.Y + 40
		tt.MoveTo(ui.Point{X: edgeX, Y: trackUpY})
		tt.ClickAt(ui.Point{X: edgeX, Y: trackUpY})
		for step := 1; step <= 20; step++ {
			appendStreamChunk(a, reply, step)
			tt.Advance(24 * time.Millisecond)
		}
		endFirst, _ := vp.ListEl.Visible()
		if endFirst >= startFirst || st.MaxY()-st.Y() < 150 {
			t.Fatalf("流式期间点击上方轨道应明显上翻且不被吸回：startFirst=%d endFirst=%d dist=%.1f", startFirst, endFirst, st.MaxY()-st.Y())
		}
		if vp.ListEl.AtEnd() {
			t.Fatalf("轨道上翻后不应被 FollowEnd 吸回底部")
		}
		assertTranscriptCleanReactive(t, tt)
	})

	t.Run("trackpad_precise_scroll_up_releases_immediately_and_resumes", func(t *testing.T) {
		a, _, reply, vp, tt := setupStreaming012Transcript(t, "sess-012-trackpad")
		st := vp.ScrollState
		listRect := vp.ListEl.Bounds()
		midPt := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}

		// 先触发流式长高让 FollowAnimation 处于活跃滑行中，紧接着发触控板精准向上滚。
		appendStreamChunk(a, reply, 1)
		tt.Frame()
		beforeDist := st.MaxY() - st.Y()
		for i := 0; i < 4; i++ {
			tt.Wheel(midPt, 0, -48, true, 0)
			appendStreamChunk(a, reply, 2+i)
		}
		tt.Frame()
		awayDist := st.MaxY() - st.Y()
		anchorName, anchorRect, hasAnchor := firstVisibleHistoryAnchor(tt, listRect)
		if !hasAnchor || awayDist-beforeDist < 100 {
			t.Fatalf("触控板向上滚应立即挣脱 FollowEnd 离底并显露历史锚点：beforeDist=%.1f awayDist=%.1f hasAnchor=%v", beforeDist, awayDist, hasAnchor)
		}
		for step := 10; step <= 30; step++ {
			appendStreamChunk(a, reply, step)
			tt.Advance(32 * time.Millisecond)
			curRect, ok := tt.Find(anchorName)
			if !ok || math.Abs(float64(curRect.Y-anchorRect.Y)) > 1.5 {
				t.Fatalf("触控板停手后流式第 %d 帧历史锚点漂移或反拉：baseY=%.1f curY=%.1f ok=%v", step, anchorRect.Y, curRect.Y, ok)
			}
			if vp.ListEl.AtEnd() {
				t.Fatalf("触控板停手后第 %d 帧不应被吸回底部", step)
			}
		}
		assertTranscriptCleanReactive(t, tt)
	})

	t.Run("mouse_wheel_150ms_glide_completes_during_streaming", func(t *testing.T) {
		a, _, reply, vp, tt := setupStreaming012Transcript(t, "sess-012-wheel")
		st := vp.ScrollState
		listRect := vp.ListEl.Bounds()
		midPt := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}

		// 定位当前视口顶部附近的已知用户提问锚点，直接以屏幕纵坐标推进量衡量 150ms 滑行完整性。
		anchorBefore, ok := tt.Find("请持续流式输出长篇分析报告。")
		if !ok {
			t.Fatalf("未找到提问锚点，texts=%q", tt.Texts())
		}

		// 外接鼠标向上滚一格（Precise=false），并在 150ms 滑行全过程持续流式追加内容。
		tt.Wheel(midPt, 0, -140, false, 0)
		anchorF1, ok := tt.Find("请持续流式输出长篇分析报告。")
		if !ok {
			t.Fatal("首帧后提问锚点丢失")
		}
		movedF1 := anchorF1.Y - anchorBefore.Y
		for step := 1; step <= 12; step++ {
			appendStreamChunk(a, reply, step)
			tt.Frame()
		}
		anchorAfter, ok := tt.Find("请持续流式输出长篇分析报告。")
		if !ok {
			t.Fatal("滑行后提问锚点丢失")
		}
		movedTotal := anchorAfter.Y - anchorBefore.Y
		if movedTotal < 110 || movedTotal-movedF1 < 55 {
			t.Fatalf("流式期间外接鼠标滚轮 150ms 滑行被腰斩：movedF1=%.1f movedTotal=%.1f AtEnd=%v", movedF1, movedTotal, vp.ListEl.AtEnd())
		}
		// 滑行结束后继续流式输出 15 帧，锚点纹丝不动且绝不被拉回底。
		settledY := anchorAfter.Y
		for step := 13; step <= 27; step++ {
			appendStreamChunk(a, reply, step)
			tt.Advance(32 * time.Millisecond)
			cur, ok := tt.Find("请持续流式输出长篇分析报告。")
			if !ok || math.Abs(float64(cur.Y-settledY)) > 1.5 {
				t.Fatalf("外接滚轮滑行结束后流式第 %d 帧发生反拉漂移：settledY=%.1f curY=%.1f ok=%v", step, settledY, cur.Y, ok)
			}
		}
		if vp.ListEl.AtEnd() || st.MaxY()-st.Y() < 100 {
			t.Fatalf("外接滚轮滑行结束后不应被吸回底部：AtEnd=%v dist=%.1f", vp.ListEl.AtEnd(), st.MaxY()-st.Y())
		}
		assertTranscriptCleanReactive(t, tt)
	})
}

// TestStreaming012GrowingReplyPausesPinnedHeightWhenAway 验证离底回看或按住滑块期间
// buildGrowingReply 立即释放 pinnedHSig(-1) 并停止 60fps 高度改写重排，滚回底部后无缝恢复平滑跟读。
func TestStreaming012GrowingReplyPausesPinnedHeightWhenAway(t *testing.T) {
	posWrites, negWrites := 0, 0
	prevHook := onGrowingReplyPinWrite
	onGrowingReplyPinWrite = func(_ string, h float32) {
		if h >= 0 {
			posWrites++
		} else {
			negWrites++
		}
	}
	t.Cleanup(func() { onGrowingReplyPinWrite = prevHook })

	a, _, reply, vp, tt := setupStreaming012Transcript(t, "sess-012-pin-pause")
	if posWrites == 0 {
		t.Fatal("贴底流式阶段 buildGrowingReply 应正常执行两级弹簧高度平滑写入")
	}

	// 1. 滚离底部后，应立刻释放 pinnedHSig(-1)，且后续 25 帧持续流式追加期间零正值 pinnedHSig 写入。
	listRect := vp.ListEl.Bounds()
	midPt := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}
	tt.Wheel(midPt, 0, -240, true, 0)
	tt.Frame()
	if vp.ListEl.AtEnd() {
		t.Fatal("向上滚动后应处于离底态")
	}
	posBeforeAway := posWrites
	negBeforeAway := negWrites
	for step := 1; step <= 25; step++ {
		appendStreamChunk(a, reply, step)
		tt.Advance(32 * time.Millisecond)
	}
	if posWrites != posBeforeAway {
		t.Fatalf("离底回看期严禁 60fps 改写 pinnedHSig 引发整列重排：before=%d after=%d（新增 %d 次）", posBeforeAway, posWrites, posWrites-posBeforeAway)
	}
	if negBeforeAway == 0 && negWrites == 0 {
		t.Fatal("离底后应将 pinnedHSig 释放为 -1（自然高度）")
	}

	// 2. 主动滚回底部恢复跟读后，继续流式追加应自动恢复平滑追高写入。
	vp.ListEl.ScrollToEnd()
	tt.Frame()
	posBeforeResume := posWrites
	for step := 26; step <= 32; step++ {
		appendStreamChunk(a, reply, step)
		tt.Advance(32 * time.Millisecond)
	}
	if posWrites <= posBeforeResume {
		t.Fatalf("滚回底部恢复跟读后 buildGrowingReply 应自动恢复平滑追高：before=%d after=%d", posBeforeResume, posWrites)
	}
	assertTranscriptCleanReactive(t, tt)
}

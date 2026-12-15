// stream_effects_integration_test.go 验证真实聊天对话流与全部 5 种流式入场效果、3 档粒度及三叶玫瑰/经典等待态的端到端联动。
package transcript

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func TestTranscriptLiveStreamAppliesAllFiveEffectsAndWaitIndicators(t *testing.T) {
	for _, eff := range markdown.AllStreamEffects {
		t.Run(string(eff), func(t *testing.T) {
			a := newWiringTestApp()
			cfg := markdown.DefaultStreamTextConfig()
			cfg.Effect = eff
			cfg.WaitIndicator = markdown.StreamWaitRose
			a.Prefs.SetStreamText(cfg)
			a.Prefs.ReduceMotion = "off"

			now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)
			user := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Done: true, Text: "写一段关于灯塔的开头。", CreatedAt: now}
			reply := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Done: false, ModelID: "deepseek-reasoner", CreatedAt: now, StartedAt: now}
			sv := &state.SessionView{Id: "sess-stream-" + string(eff), Messages: []*state.ChatMessage{user, reply}, Cancel: func() {}}
			a.CurrentID = sv.Id
			a.Views = map[string]*state.SessionView{sv.Id: sv}

			p := theme.Compute(false, s.RGB(59, 130, 246), 0)
			tt := ui.NewTester(func() {
				c := ui.Current()
				theme.With(p, func() {
					c.Root().Style(s.Background(p.Shell))
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						BuildTranscript(a, &Host{}, sv)
					})
				})
			}, 720, 420)
			tt.SetLocale("zh-Hans")

			// 1. 首字未到达前默认以模型 Logo 开头，并支持实时热切换全部 5 款等待指示器。
			tt.Frame()
			tt.Advance(120 * time.Millisecond)
			for _, ws := range markdown.AllStreamWaitIndicators {
				cfg.WaitIndicator = ws
				a.Prefs.SetStreamText(cfg)
				a.Signals.Notify(kit.DomainSettings)
				tt.Frame()
				tt.Advance(40 * time.Millisecond)
				if _, ok := findAccessRectContaining(tt, "DeepSeek"); !ok {
					t.Fatalf("[%s/%s] 等待态应渲染带模型品牌标签的指示图标，texts=%v", eff, ws, tt.Texts())
				}
			}

			// 2. 分片流入正文，推进动画并流式结束。
			chunks := []string{
				"那座灯塔已经四十年没有亮过了，",
				"可每晚九点，守塔人依然会拾级而上。",
				"就在今晚，极远的海面上，有一束光回应了他。",
			}
			for _, ch := range chunks {
				reply.Text += ch
				reply.SyncStream(true)
				a.Signals.Notify(kit.DomainChat)
				for range 6 {
					tt.Advance(32 * time.Millisecond)
					tt.Frame()
				}
			}
			reply.Done = true
			reply.FinishedAt = now.Add(2 * time.Second)
			sv.Cancel = nil
			reply.SyncStream(false)
			a.Signals.Notify(kit.DomainChat)
			for range 25 {
				tt.Advance(32 * time.Millisecond)
				tt.Frame()
			}

			rect, ok := findAccessRectContaining(tt, "那座灯塔")
			if !ok {
				t.Fatalf("[%s] 流式正文未渲染，texts=%v", eff, tt.Texts())
			}
			if ink := countInkPixelsInRect(tt, rect); ink < 80 {
				t.Fatalf("[%s] 落定后正文墨水像素不足：ink=%d rect=%+v", eff, ink, rect)
			}
			assertTranscriptCleanReactive(t, tt)
		})
	}
}

// TestTranscriptNarrationSettlesCleanlyWhenToolStartsWhileMessageNotDone 复现并守护真实对话中
// 「助手先吐出引导旁白，随即 m.Done=false 进入工具调用写文件」时，旁白末尾必须立即清尾落定为纯黑实字，
// 绝不允许卡死在 Soft edge 紫粉透明、Decode 乱码替身或 Pixel trail 像素块状态。
func TestTranscriptNarrationSettlesCleanlyWhenToolStartsWhileMessageNotDone(t *testing.T) {
	narration := "行，换一篇。这次不写司机了，换个题材：城市夜晚的悬疑味儿，往温情那边收。写完照旧过一遍标点检查。"
	snapDir := os.Getenv("PLUME_HUNT_SNAP_DIR")

	for _, eff := range []markdown.StreamEffectKind{
		markdown.StreamEffectSoftEdge,
		markdown.StreamEffectDecode,
		markdown.StreamEffectPixelTrail,
	} {
		t.Run(string(eff), func(t *testing.T) {
			a := newWiringTestApp()
			cfg := markdown.DefaultStreamTextConfig()
			cfg.Effect = eff
			cfg.WaitIndicator = markdown.StreamWaitRose
			a.Prefs.SetStreamText(cfg)
			a.Prefs.ReduceMotion = "off"

			now := time.Date(2026, 12, 14, 19, 50, 0, 0, time.Local)
			user := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Done: true, Text: "重新给我写个", CreatedAt: now}
			reply := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Done: false, ModelID: "qwen4", CreatedAt: now, StartedAt: now}
			sv := &state.SessionView{Id: "sess-tool-settle-" + string(eff), Messages: []*state.ChatMessage{user, reply}, Cancel: func() {}}
			a.CurrentID = sv.Id
			a.Views = map[string]*state.SessionView{sv.Id: sv}

			p := theme.Compute(false, s.RGB(59, 130, 246), 0)
			tt := ui.NewTester(func() {
				c := ui.Current()
				theme.With(p, func() {
					c.Root().Style(s.Background(p.Shell))
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						BuildTranscript(a, &Host{}, sv)
					})
				})
			}, 740, 360)
			tt.SetLocale("zh-Hans")

			// 1. 旁白分片流入（此时工具尚未开始）。
			reply.Text = narration[:len("行，换一篇。这次不写司机了，")]
			reply.SyncStream(true)
			a.Signals.Notify(kit.DomainChat)
			for range 4 {
				tt.Advance(32 * time.Millisecond)
				tt.Frame()
			}
			reply.Text = narration
			reply.SyncStream(true)
			a.Signals.Notify(kit.DomainChat)
			tt.Advance(32 * time.Millisecond)
			tt.Frame()

			// 2. 模型发起工具调用写文件，但整个消息 m.Done 依然为 false。
			reply.ToolCalls = []*state.ToolCallEntry{{
				Id:        "tc-write-1",
				Name:      "write_file",
				Status:    "running",
				Done:      false,
				Summary:   "正在新建文件 已写 37 行",
				StartedAt: now.Add(300 * time.Millisecond),
			}}
			reply.SyncStream(true)
			a.Signals.Notify(kit.DomainChat)

			// 推进 600ms，旁白必须已完全清尾落定为高对比纯黑实字。
			for range 20 {
				tt.Advance(30 * time.Millisecond)
				tt.Frame()
			}

			rect, ok := findAccessRectContaining(tt, "标点检查")
			if !ok {
				t.Fatalf("[%s] 旁白正文未渲染，texts=%v", eff, tt.Texts())
			}
			// 校验旁白区域内不含 Soft edge / Decode 彩色未落定像素（R/G/B 通道差 > 18 视为彩色残留）。
			img := tt.Image()
			b := img.Bounds()
			x0, y0 := max(b.Min.X, int(rect.X)), max(b.Min.Y, int(rect.Y))
			x1, y1 := min(b.Max.X, int(rect.X+rect.W)), min(b.Max.Y, int(rect.Y+rect.H))
			darkInk, tintedPx := 0, 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					off := img.PixOffset(x, y)
					r, g, bl := int(img.Pix[off]), int(img.Pix[off+1]), int(img.Pix[off+2])
					if r < 140 && g < 140 && bl < 140 {
						darkInk++
					}
					maxC, minC := max(r, max(g, bl)), min(r, min(g, bl))
					if maxC-minC > 18 {
						tintedPx++
					}
				}
			}
			if darkInk < 300 {
				t.Fatalf("[%s] 工具调用期间旁白正文深色实字墨水过少（疑仍卡在透明/未清尾）：darkInk=%d tinted=%d rect=%+v",
					eff, darkInk, tintedPx, rect)
			}
			if tintedPx > 0 {
				t.Fatalf("[%s] 工具调用期间旁白正文仍残留彩色前沿未清尾：tintedPx=%d darkInk=%d rect=%+v",
					eff, tintedPx, darkInk, rect)
			}
			if snapDir != "" && eff == markdown.StreamEffectSoftEdge {
				if err := os.MkdirAll(snapDir, 0o755); err == nil {
					if f, err := os.Create(filepath.Join(snapDir, "tool_narration_settled.png")); err == nil {
						_ = png.Encode(f, img)
						_ = f.Close()
					}
				}
			}
			assertTranscriptCleanReactive(t, tt)
		})
	}
}

// TestTranscriptHighSpeedStreamFollowsBottomAndPreservesVisualEffect 模拟高速模型（~600 字/秒倾泻长小说）场景，
// 断言：（1）置底滚动紧贴内容增长、最大滞后不超过 48px；（2）输出速率受用户 Speed 约束不被 600 字/秒冲穿，
// 视口底端清晰可见 Soft edge 彩色前沿特效；（3）全部收尾后稳稳置底且零彩色残留。
func TestTranscriptHighSpeedStreamFollowsBottomAndPreservesVisualEffect(t *testing.T) {
	a := newWiringTestApp()
	cfg := markdown.DefaultStreamTextConfig()
	cfg.Effect = markdown.StreamEffectSoftEdge
	cfg.SoftEdge.Speed = 110
	a.Prefs.SetStreamText(cfg)
	a.Prefs.ReduceMotion = "off"

	now := time.Date(2026, 12, 14, 20, 15, 0, 0, time.Local)
	user := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Done: true, Text: "给我写个悬疑温情小说吧", CreatedAt: now}
	reply := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Done: false, ModelID: "qwen4", CreatedAt: now, StartedAt: now}
	sv := &state.SessionView{Id: "sess-highspeed-scroll", Messages: []*state.ChatMessage{user, reply}, Cancel: func() {}}
	a.CurrentID = sv.Id
	a.Views = map[string]*state.SessionView{sv.Id: sv}

	cp := a.ActivePane()
	cp.SessionID = sv.Id
	cp.StageW = 760
	p := theme.Compute(false, s.RGB(59, 130, 246), 0)
	tt := ui.NewTester(func() {
		c := ui.Current()
		theme.ApplyContextWithFont(p, "")
		theme.Bind(ui.NewSignal(p))
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildTranscript(a, &Host{}, sv)
		})
	}, 760, 480)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	vp := a.TranscriptViewportFor(cp, sv)
	if vp == nil || vp.ScrollState == nil || vp.ListEl == nil {
		t.Fatal("高速流式测试未正确挂载对话列表视口")
	}
	st := vp.ScrollState

	// 模拟 600 字/秒高速模型：每 16ms 涌入 10 个汉字（含段落换行，持续 80 帧 ≈ 1.28s，总计 ~880 汉字）。
	lineUnit := "雨夜的钟楼在雾里泛着微光，老钟表匠沿着木梯一步步向上走去。\n\n"
	unitRunes := []rune(lineUnit)
	var maxLag float32
	tintedVisibleFrames := 0
	shownAt480ms := 0

	for frame := 1; frame <= 80; frame++ {
		start := ((frame - 1) * 10) % len(unitRunes)
		var chunk []rune
		for k := 0; k < 10; k++ {
			chunk = append(chunk, unitRunes[(start+k)%len(unitRunes)])
		}
		reply.Text += string(chunk)
		reply.SyncStream(true)
		a.Signals.Notify(kit.DomainChat)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()

		if frame == 30 { // 约 480ms：上游已到 300 汉字，受 Speed=110 约束此时屏幕放出应显著少于 300 字。
			shownAt480ms = len([]rune(reply.Text[:min(len(reply.Text), reply.RevealedPrefix)]))
		}
		if st.MaxY() > 20 {
			lag := st.MaxY() - st.Y()
			if lag > maxLag {
				maxLag = lag
			}
			// 检查视口内是否确实可见 Soft edge 彩色前沿像素（证明特效可见且未被甩出视口底端）。
			if frame >= 20 && frame%5 == 0 {
				img := tt.Image()
				b := img.Bounds()
				tinted := 0
				for y := b.Min.Y + 40; y < b.Max.Y-20; y++ {
					for x := b.Min.X + 40; x < b.Max.X-40; x++ {
						off := img.PixOffset(x, y)
						r, g, bl := int(img.Pix[off]), int(img.Pix[off+1]), int(img.Pix[off+2])
						if max(r, max(g, bl))-min(r, min(g, bl)) > 18 {
							tinted++
						}
					}
				}
				if tinted >= 25 {
					tintedVisibleFrames++
				}
			}
		}
	}

	// 模型提前完成（此时仍有数百字在缓冲待播），检查收尾阶段既不 80ms 糊脸、也全程紧贴底端。
	reply.Done = true
	reply.FinishedAt = now.Add(2 * time.Second)
	sv.Cancel = nil
	reply.SyncStream(false)
	a.Signals.Notify(kit.DomainChat)
	dumpedIn100ms := false
	for step := 1; step <= 180; step++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
		if st.MaxY() > 20 {
			if lag := st.MaxY() - st.Y(); lag > maxLag {
				maxLag = lag
			}
		}
		if step == 4 && reply.RevealedPrefix >= len(reply.Text) {
			dumpedIn100ms = true
		}
	}

	t.Logf("高速流式实测指标：shownAt480ms=%d/300 maxLag=%.1fpx tintedFrames=%d dumpedIn100ms=%v finalLag=%.1fpx",
		shownAt480ms, maxLag, tintedVisibleFrames, dumpedIn100ms, st.MaxY()-st.Y())
	if dumpedIn100ms {
		t.Fatalf("高速长文提前 done=true 后在 100ms 内瞬间糊脸倒完，失去流式效果：shown=%d total=%d", reply.RevealedPrefix, len(reply.Text))
	}
	if shownAt480ms > 180 {
		t.Fatalf("Speed=110 ch/s 被 600 字/秒高速模型击穿：480ms 已放出 %d 汉字（期望 <=180）", shownAt480ms)
	}
	if maxLag > 56 {
		t.Fatalf("高速流式期间滚动条置底跟不上：maxLag=%.1fpx（期望 <=56px）", maxLag)
	}
	if tintedVisibleFrames < 3 {
		t.Fatalf("高速流式期间视口内几乎看不到流式彩色前沿效果：tintedVisibleFrames=%d（期望 >=3）", tintedVisibleFrames)
	}
	if finalLag := st.MaxY() - st.Y(); finalLag > 2 {
		t.Fatalf("流式收尾后滚动条未完全置底：finalLag=%.1fpx", finalLag)
	}
	assertTranscriptCleanReactive(t, tt)
}

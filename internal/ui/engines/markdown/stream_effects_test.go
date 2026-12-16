// stream_effects_test.go 验证 5 种流式入场效果（Soft edge / Decode / Pixel trail / Blur in / Rise）的无头渲染与清尾落定。
package markdown

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMarkdownAllFiveStreamEffectsRenderAndSettle(t *testing.T) {
	sample := "The lighthouse had not been lit in forty years, yet every night at nine the keeper climbed the stairs. Tonight, far out, a light answered."
	for _, kind := range AllStreamEffects {
		t.Run(string(kind), func(t *testing.T) {
			cfg := DefaultStreamTextConfig()
			cfg.Effect = kind
			srcSig := ui.NewSignal("")
			doneSig := ui.NewSignal(false)
			var viewEl *ViewElement
			tt := ui.NewTester(func() {
				opts := &Options{
					Reveal: &Reveal{
						CompleteTail: true,
						StreamEffect: func() StreamTextConfig { return cfg },
					},
				}
				ui.Box().Style(style.Width(420), style.Padding(12), style.Background(style.RGB(255, 255, 255))).Children(func() {
					viewEl = Stream(srcSig, doneSig, opts)
				})
			}, 460, 260)
			defer tt.Close()

			// 分三批模拟不均匀流式到达。
			srcSig.Set(sample[:48])
			tt.Advance(220 * time.Millisecond)
			srcSig.Set(sample[:102])
			tt.Advance(260 * time.Millisecond)
			srcSig.Set(sample)
			doneSig.Set(true)

			settled := false
			for i := 0; i < 120; i++ {
				tt.Advance(25 * time.Millisecond)
				if viewEl != nil && viewEl.Revealed() != nil && ui.Untrack(viewEl.Revealed().Get) {
					settled = true
					break
				}
			}
			if !settled {
				t.Fatalf("效果 %s 流结束后未在预期时间内完成落定", kind)
			}
			if len(tt.Untracked()) > 0 {
				t.Fatalf("效果 %s 存在未追踪信号: %v", kind, tt.Untracked())
			}
			if len(tt.StaticEffects()) > 0 {
				t.Fatalf("效果 %s 存在静态 Effect: %v", kind, tt.StaticEffects())
			}
		})
	}
}

func TestMarkdownFrontDrivenTailClearsAfterIdlePauseBeforeDone(t *testing.T) {
	// 模拟流式停顿使前沿先追平文本末尾，随后才收到 done=true；前沿仍须滑出末尾清尾并完整落定。
	for _, kind := range []StreamEffectKind{StreamEffectSoftEdge, StreamEffectDecode, StreamEffectPixelTrail} {
		t.Run(string(kind), func(t *testing.T) {
			cfg := DefaultStreamTextConfig()
			cfg.Effect = kind
			srcSig := ui.NewSignal("Short pause before stream finishes.")
			doneSig := ui.NewSignal(false)
			var viewEl *ViewElement
			tt := ui.NewTester(func() {
				opts := &Options{
					Reveal: &Reveal{
						CompleteTail: true,
						StreamEffect: func() StreamTextConfig { return cfg },
					},
				}
				ui.Box().Style(style.Width(400)).Children(func() {
					viewEl = Stream(srcSig, doneSig, opts)
				})
			}, 420, 160)
			defer tt.Close()

			// 充分推进让流式前沿追平当前全部字符（期间流未结束）。
			for i := 0; i < 60; i++ {
				tt.Advance(25 * time.Millisecond)
			}
			// 此时关闭流，检验尾距清尾能否顺利走完并落定。
			doneSig.Set(true)
			settled := false
			for i := 0; i < 80; i++ {
				tt.Advance(25 * time.Millisecond)
				if viewEl != nil && viewEl.Revealed() != nil && ui.Untrack(viewEl.Revealed().Get) {
					settled = true
					break
				}
			}
			if !settled {
				t.Fatalf("停顿追平后再结束流时，效果 %s 未完成清尾落定", kind)
			}
		})
	}
}

func TestMarkdownFrontDrivenClearsWhileStreamingPausedAndResumesWithoutRefade(t *testing.T) {
	firstPart := "行，换一篇。这次不写司机了，换个题材：城市夜晚的悬疑味儿，往温情那边收。写完照旧过一遍标点检查。"
	secondPart := "夜色落下来时，旧钟楼的灯忽然亮了。"
	for _, direct := range []bool{true, false} {
		for _, kind := range []StreamEffectKind{StreamEffectSoftEdge, StreamEffectDecode, StreamEffectPixelTrail} {
			name := string(kind)
			if direct {
				name += "/direct"
			} else {
				name += "/buffered"
			}
			t.Run(name, func(t *testing.T) {
				cfg := DefaultStreamTextConfig()
				cfg.Effect = kind
				srcSig := ui.NewSignal("")
				doneSig := ui.NewSignal(false)
				var viewEl *ViewElement
				tt := ui.NewTester(func() {
					opts := &Options{
						Reveal: &Reveal{
							Direct:       direct,
							CompleteTail: true,
							StreamEffect: func() StreamTextConfig { return cfg },
						},
					}
					ui.Box().Style(style.Width(520), style.Padding(12), style.Background(style.RGB(255, 255, 255))).Children(func() {
						viewEl = Stream(srcSig, doneSig, opts)
					})
				}, 560, 220)
				defer tt.Close()

				// 分两片送入第一段旁白，但保持 doneSig=false（模拟模型转去调用工具或流式停顿）。
				srcSig.Set(firstPart[:len("行，换一篇。这次不写司机了，")])
				tt.Advance(80 * time.Millisecond)
				srcSig.Set(firstPart)

				// 推进 1.2s（流未结束），验证前沿自动滑过末尾清尾且彻底停钟 0fps。
				for range 48 {
					tt.Advance(25 * time.Millisecond)
				}
				if viewEl.st.streamEffect != nil {
					t.Fatalf("[%s] 流暂停期间（streaming=true）前沿未自动清尾，仍停留在活跃特效态（front=%.1f）", name, viewEl.st.reveal.FrontRunes())
				}
				if viewEl.st.streamOverlayActive {
					t.Fatalf("[%s] 流暂停清尾后叠加层未关闭", name)
				}
				if viewEl.st.ticking {
					t.Fatalf("[%s] 流暂停清尾后未停钟 0fps，仍在空转", name)
				}

				// 停顿结束后若又有新字到达：已落定的 firstPart 绝不能回退重淡/闪回替身，新句应继续平滑入场并最终清尾。
				srcSig.Set(firstPart + secondPart)
				tt.Advance(25 * time.Millisecond)
				if viewEl.st.streamEffect != nil {
					tailOfFirst := len(firstPart) - len("。")
					fx := viewEl.st.streamEffect(tailOfFirst, style.RGB(20, 20, 20), 14)
					if !fx.Settled {
						t.Fatalf("[%s] 停顿恢复来新字时，已清尾的前文发生闪回重淡：fx=%+v", name, fx)
					}
				}
				for range 48 {
					tt.Advance(25 * time.Millisecond)
				}
				if viewEl.st.streamEffect != nil || viewEl.st.ticking {
					t.Fatalf("[%s] 恢复来新字后的第二段在停顿后未完成清尾停钟：effect=%v ticking=%v",
						name, viewEl.st.streamEffect != nil, viewEl.st.ticking)
				}
			})
		}
	}
}

func TestMarkdownStreamEffectsWithDynamicThemeHeadingsAndTablesNeverPanic(t *testing.T) {
	// 精确复现生产配置：启用动态 Options.Theme 回调（st.themeTick != nil，st.themeColor 返回响应式闭包），
	// 流式输出一级/二级标题、列表内标题、引用与对齐表格，验证全部 5 种特效（重点 pixel_trail 与 decode）零 panic 且完整清尾落定。
	sample := "# 项目巡检总览\n\n先检查核心服务状态与资源水位。\n\n## 一、关键发现\n\n- ### 列表内三级标题\n  详情与恢复建议如下。\n\n> 引用提示：所有指标均已核对完成。\n\n| 模块 | 耗时 | 状态 |\n| :--- | :---: | ---: |\n| 引擎 | 12ms | 正常 |\n| 网关 | 28ms | 正常 |\n"
	for _, kind := range AllStreamEffects {
		t.Run(string(kind), func(t *testing.T) {
			cfg := DefaultStreamTextConfig()
			cfg.Effect = kind
			srcSig := ui.NewSignal("")
			doneSig := ui.NewSignal(false)
			darkSig := ui.NewSignal(false)
			var viewEl *ViewElement
			tt := ui.NewTester(func() {
				opts := &Options{
					Theme: func() *Theme {
						if darkSig.Get() {
							return DefaultTheme(ui.DarkTheme())
						}
						return DefaultTheme(ui.LightTheme())
					},
					Reveal: &Reveal{
						CompleteTail: true,
						StreamEffect: func() StreamTextConfig { return cfg },
					},
				}
				ui.Box().Style(style.Width(480), style.Padding(12), style.Background(style.RGB(255, 255, 255))).Children(func() {
					viewEl = Stream(srcSig, doneSig, opts)
				})
			}, 520, 420)
			defer tt.Close()

			// 分批流式送入标题、列表内标题、引用和表格，并在流式中切换一次明暗主题模拟动态主题响应。
			chunks := []int{24, 72, 136, 210, len(sample)}
			for idx, end := range chunks {
				if end > len(sample) {
					end = len(sample)
				}
				srcSig.Set(sample[:end])
				if idx == 2 {
					darkSig.Set(true)
				}
				tt.Advance(80 * time.Millisecond)
				tt.Frame()
			}
			doneSig.Set(true)

			settled := false
			for i := 0; i < 160; i++ {
				tt.Advance(25 * time.Millisecond)
				tt.Frame()
				if viewEl != nil && viewEl.Revealed() != nil && ui.Untrack(viewEl.Revealed().Get) {
					settled = true
					break
				}
			}
			if !settled {
				t.Fatalf("动态主题 + 标题/表格下，效果 %s 未在预期时间内完成清尾落定", kind)
			}
			if len(tt.Untracked()) > 0 {
				t.Fatalf("效果 %s 存在未追踪信号: %v", kind, tt.Untracked())
			}
			if len(tt.StaticEffects()) > 0 {
				t.Fatalf("效果 %s 存在静态 Effect: %v", kind, tt.StaticEffects())
			}
		})
	}
}

// market_tab_slide.go 实现插件市场一级分类（插件 / 技能 / 连接器）切换的「物理滑轨」左右方向感过渡动画，
// 复用与侧栏主体一致的 280ms 临界阻尼弹簧参数、透明度曲线、连点打断无缝承接及减弱动效瞬切（MyGo 1.0 Retained Mode）。
package market

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const marketTabSlideSettleThreshold = float64(0.9985)

var (
	// marketTabSlideSpring 与一/二级滑动指示器同频：240ms 临界阻尼弹簧（零过冲），推拉干脆利落。
	marketTabSlideSpring = ui.SpringOptions{
		Duration: 240 * time.Millisecond,
		Bounce:   0,
	}
	marketTabSlideSettle = marketTabSlideSpring.SettleTime()
)

// marketTabSlideState 归属单次挂载实例的滑轨状态机，确保不同窗口实例互不串扰。
type marketTabSlideState struct {
	initialized    bool
	current        stateext.HubTab
	leaving        stateext.HubTab
	leavingActive  bool
	leavingStartTx float32
	enterFromTx    float32
	direction      float32
	startedAt      time.Time
	lastInTx       float32
}

type tabSlidePair struct {
	current stateext.HubTab
	leaving stateext.HubTab
	active  bool
}

func (st *marketTabSlideState) clearTransition() {
	st.leaving = ""
	st.leavingActive = false
	st.leavingStartTx = 0
	st.enterFromTx = 0
	st.direction = 0
	st.startedAt = time.Time{}
	st.lastInTx = 0
}

func hubTabOrder(tab stateext.HubTab) int {
	switch stateext.NormalizeHubTab(tab) {
	case stateext.TabSkills:
		return 1
	case stateext.TabConnectors:
		return 2
	default:
		return 0
	}
}

// syncTarget 同步当前一级分类页签并在页签真正切换时启动或平滑打断过渡动画。
func (st *marketTabSlideState) syncTarget(next stateext.HubTab, slideW float32, reduced bool, now time.Time) {
	if prof := motion.Peek(); prof.Reduced || prof.Instant {
		reduced = true
	}
	norm := stateext.NormalizeHubTab(next)
	if !st.initialized {
		st.initialized = true
		st.current = norm
		return
	}
	if norm == st.current {
		if reduced || slideW <= 0 {
			st.clearTransition()
		}
		return
	}
	if reduced || slideW <= 0 {
		st.current = norm
		st.clearTransition()
		return
	}

	dir := float32(1)
	if hubTabOrder(norm) < hubTabOrder(st.current) {
		dir = -1
	}

	prevCurrent := st.current
	wasActive := st.leavingActive

	st.leaving = prevCurrent
	st.current = norm
	st.direction = dir
	st.leavingActive = true
	// startedAt 留空，在首个真实渲染帧到达时锚定 f.Now，避免点击事件与首帧之间跳过 16ms 产生跳位。
	st.startedAt = time.Time{}

	if wasActive {
		// 连点打断或折返：退场层从当前中段承接滑出，新入场层紧贴其外缘，恒满足 |inTx(p)-outTx(p)| == slideW。
		st.leavingStartTx = st.lastInTx
		st.enterFromTx = st.leavingStartTx + dir*slideW
		return
	}
	st.leavingStartTx = 0
	st.enterFromTx = dir * slideW
}

// BuildTabSlideLayout 渲染插件市场列表页的固定顶头（居中 1040px）与下方全宽裁剪物理滑轨视口；
// 切换「插件 / 技能 / 连接器」时顶头静止不动，下方筛选条与卡片主体按左右位置顺序并排推拉过渡。
func BuildTabSlideLayout(
	activeTabSig ui.Reader[stateext.HubTab],
	fallbackWFn, scrollViewHFn func() float32,
	reduced bool,
	renderHeader func(),
	renderTab func(tab stateext.HubTab, interactive bool),
) {
	headerWrap := ui.Column().Key("ext-hub-header-wrap").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space24, 0, theme.Space24),
	)
	hdrSize := headerWrap.Size()
	headerWrap.Children(func() {
		ui.Column().Key("ext-hub-container").Style(s.Width(s.Fill), s.MaxWidth(1040)).Children(func() {
			if renderHeader != nil {
				renderHeader()
			}
		})
	})

	initTab := stateext.TabPlugins
	if activeTabSig != nil {
		initTab = stateext.NormalizeHubTab(activeTabSig.Peek())
	}
	st := &marketTabSlideState{initialized: true, current: initTab}
	pairSig := ui.NewSignal(tabSlidePair{current: initTab})
	inTxSig := ui.NewSignal(float32(0))
	outTxSig := ui.NewSignal(float32(0))
	inAlphaSig := ui.NewSignal(float32(1))
	outAlphaSig := ui.NewSignal(float32(1))

	viewport := ui.Box().Key("ext-hub-tab-viewport").Style(
		s.Width(s.Fill), s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			if !pairSig.Get().active {
				return s.MinHeight(0)
			}
			scrollH := float32(0)
			if scrollViewHFn != nil {
				scrollH = scrollViewHFn()
			}
			minSlideH := max(float32(0), scrollH-hdrSize.Get().Height)
			return s.MinHeight(minSlideH)
		}),
	)
	vpSize := viewport.Size()

	currentSlideW := func() float32 {
		if w := vpSize.Peek().Width; w > 0 {
			return w
		}
		if fallbackWFn != nil {
			return fallbackWFn()
		}
		return 0
	}

	r := theme.Reader()
	themeReduced := theme.ReducedOf(r)
	isReduced := func() bool {
		// 因为 isReduced 在 ui.OnFrame 与 ui.Watch 回调（非追踪上下文）中调用，所以用 ui.Untrack 读取避免 Untracked 告警。
		return reduced || ui.Untrack(themeReduced)
	}

	stepFrame := func(now time.Time) bool {
		if !st.leavingActive {
			return false
		}
		slideW := currentSlideW()
		if isReduced() || slideW <= 0 {
			st.clearTransition()
			inTxSig.Set(0)
			outTxSig.Set(0)
			inAlphaSig.Set(1)
			outAlphaSig.Set(1)
			pairSig.Set(tabSlidePair{current: st.current})
			return false
		}
		if st.startedAt.IsZero() {
			st.startedAt = now
		}
		elapsed := now.Sub(st.startedAt)
		rawP := marketTabSlideSpring.Progress(elapsed)
		if elapsed >= marketTabSlideSettle || rawP >= marketTabSlideSettleThreshold {
			st.clearTransition()
			inTxSig.Set(0)
			outTxSig.Set(0)
			inAlphaSig.Set(1)
			outAlphaSig.Set(1)
			pairSig.Set(tabSlidePair{current: st.current})
			return false
		}
		prog := float32(max(0.0, min(1.0, rawP)))
		outTarget := -st.direction * slideW
		// 整数像素对齐滑轨位移并在位移未归零前保持 fade < 1，避免后 29% 帧过早 dropGroup 或超 4096px 退回 flat 时破坏 integerClip。
		outTx := float32(math.Round(float64(st.leavingStartTx + (outTarget-st.leavingStartTx)*prog)))
		inTx := float32(math.Round(float64(st.enterFromTx * (1 - prog))))
		inAlpha := min(float32(1), 0.72+0.28*min(float32(1), prog*1.4))
		if inTx != 0 && inAlpha > 0.996 {
			inAlpha = 0.996
		}
		// 退场层在滑行 74% 前彻底淡出归零，避免末段归位期旧页卡片边框露在视口左缘。
		outAlpha := max(float32(0), 1-1.35*prog)
		st.lastInTx = inTx
		outTxSig.Set(outTx)
		inTxSig.Set(inTx)
		outAlphaSig.Set(outAlpha)
		inAlphaSig.Set(inAlpha)
		return true
	}

	loop := ui.OnFrame(func(f ui.Frame) bool {
		return stepFrame(f.Now)
	})

	if activeTabSig != nil {
		firstWatch := true
		ui.Watch(activeTabSig.Get, func(next, _ stateext.HubTab) {
			if firstWatch {
				firstWatch = false
				return
			}
			slideW := currentSlideW()
			st.syncTarget(next, slideW, isReduced(), time.Time{})
			if st.leavingActive {
				pairSig.Set(tabSlidePair{current: st.current, leaving: st.leaving, active: true})
				outTxSig.Set(st.leavingStartTx)
				inTxSig.Set(st.enterFromTx)
				outAlphaSig.Set(1)
				inAlphaSig.Set(0.72)
				st.lastInTx = st.enterFromTx
				loop.Start()
				return
			}
			inTxSig.Set(0)
			outTxSig.Set(0)
			inAlphaSig.Set(1)
			outAlphaSig.Set(1)
			pairSig.Set(tabSlidePair{current: st.current})
		})
	}

	renderPaneInner := func(tab stateext.HubTab, interactive bool) {
		ui.Column().Key("ext-hub-pane-center-"+string(tab)).Style(
			s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space24, theme.Space32+theme.Space16, theme.Space24),
		).Children(func() {
			ui.Column().Key("ext-hub-pane-inner-"+string(tab)).Style(s.Width(s.Fill), s.MaxWidth(1040)).Children(func() {
				if renderTab != nil {
					renderTab(tab, interactive)
				}
			})
		})
	}

	viewport.Children(func() {
		ui.DynamicOn(func() tabSlidePair {
			pair := pairSig.Get()
			if !pair.active {
				return tabSlidePair{}
			}
			return pair
		}, func(pair tabSlidePair) {
			if !pair.active {
				return
			}
			outPane := ui.Column().Key("ext-hub-tab-out-"+string(pair.leaving)).Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.ZIndex(1),
				s.X(outTxSig.Get), s.Opacity(outAlphaSig.Get),
			).IgnoreInput(true)
			outPane.Children(func() {
				renderPaneInner(pair.leaving, false)
			})
		})

		ui.DynamicOn(func() stateext.HubTab {
			return pairSig.Get().current
		}, func(curTab stateext.HubTab) {
			inPane := ui.Column().Key("ext-hub-tab-in-"+string(curTab)).Style(
				s.Width(s.Fill),
				s.When(func() bool { return pairSig.Get().active }, s.ZIndex(2)),
				s.X(inTxSig.Get), s.Opacity(inAlphaSig.Get),
			)
			inPane.Children(func() {
				renderPaneInner(curTab, true)
			})
		})
	})
}

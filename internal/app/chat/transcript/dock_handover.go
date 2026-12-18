// dock_handover.go 实现右侧面板与右侧停靠栏（EnvCard / 计划卡）的单调零碰撞交接几何计算：
// 面板开关滑行期间，保证 curPanelW + effectiveDockW 严格单调变化，杜绝双栏叠加挤压与聊天区 V 字折返。
package transcript

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/tokens/motion"
)

const (
	dockHandoverIdle   int8 = 0  // 常规独立弹簧态（面板未参与互斥交接）
	dockHandoverReveal int8 = 1  // 关面板揭示右侧停靠栏：前段面板退至 laneW 不露面，后段顺位原位显影
	dockHandoverYield  int8 = -1 // 开面板让位右侧停靠栏：前段原位轻盈淡出，面板过 laneW 后彻底卸载
)

type effectiveDockLayout struct {
	width        float32 // 停靠栏相对 stage 实际额外占用的横向宽度
	reveal       float32 // 纯 GPU 内容显影进度 [0, 1]（驱动 Opacity 与微幅 X 位移）
	shellShown   bool    // 是否需要挂载停靠栏外层占位壳
	contentShown bool    // 是否需要渲染内部 EnvCard / 右侧计划卡内容
}

// computeEffectiveDockLayout 按当前互斥交接模式计算停靠栏额外占位宽与纯 GPU 显影进度。
func computeEffectiveDockLayout(
	mode int8,
	laneW float32,
	dockProg float32,
	dockWant bool,
	ho pane.PanelHandoverState,
) effectiveDockLayout {
	if laneW <= 0 {
		return effectiveDockLayout{}
	}
	if mode == dockHandoverIdle || !ho.Active {
		p := dockProg
		if dockWant && p > 0.995 {
			p = 1
		} else if !dockWant && p < 0.005 {
			p = 0
		}
		w := kit.SplitShellWidth(laneW, p)
		shown := dockWant || w >= 0.5
		return effectiveDockLayout{
			width:        w,
			reveal:       p,
			shellShown:   shown,
			contentShown: shown && p > 0.005,
		}
	}
	// 统一单调公式：常规面板（TargetPanelW >= laneW）时 handoffLaneW == laneW，
	// 窄面板（TargetPanelW < laneW）时随 PanelProgress 线性收敛至 TargetPanelW，
	// 确保任意宽度下 curPanelW + effectiveW == max(curPanelW, handoffLaneW) 严格单调无回弹。
	targetPW := ho.TargetPanelW
	if targetPW <= 0 {
		targetPW = laneW
	}
	handoffLaneW := min(laneW, max(targetPW, laneW*(1-ho.PanelProgress)))
	eff := max(float32(0), handoffLaneW-ho.CurPanelW)
	if eff < 0.5 {
		return effectiveDockLayout{}
	}
	frac := min(float32(1), max(float32(0), eff/laneW))
	if mode == dockHandoverReveal {
		rev := motion.EaseOutStrong(frac)
		return effectiveDockLayout{
			width:        eff,
			reveal:       rev,
			shellShown:   true,
			contentShown: rev > 0.005,
		}
	}
	// mode == dockHandoverYield（开面板让位）：在面板滑过前 65% of laneW 时轻盈淡尽，
	// 随后内容立即卸载以让底部计划卡无双影接力，仅保留空占位宽维持聊天区宽度平稳至面板越过 laneW。
	u := min(float32(1), max(float32(0), (frac-0.35)/0.65))
	rev := u * u
	return effectiveDockLayout{
		width:        eff,
		reveal:       rev,
		shellShown:   true,
		contentShown: rev > 0.005,
	}
}

// bindDockHandoverController 协调右侧停靠栏独立弹簧与主窗口右侧面板的互斥交接状态机。
func bindDockHandoverController(
	initSID string,
	readSID func() string,
	ownsEnvMemo, canDockMemo, dockWantMemo *ui.Memo[bool],
	panelHandoverSig *ui.Signal[pane.PanelHandoverState],
	envState *envview.State,
	readRed func() bool,
	dockAnim ui.Animation,
) *ui.Memo[effectiveDockLayout] {
	dockProgress := ui.NewAnimated(boolFloat(ui.Untrack(dockWantMemo.Get)), dockAnim)
	handoverModeSig := ui.NewSignal(dockHandoverIdle)
	type dockWatchKey struct {
		sid  string
		want bool
	}
	lastDockSID := initSID
	firstDockWatch := true
	ui.Watch(func() dockWatchKey {
		return dockWatchKey{sid: readSID(), want: dockWantMemo.Get()}
	}, func(cur, prev dockWatchKey) {
		if firstDockWatch {
			firstDockWatch = false
			return
		}
		switched := cur.sid != lastDockSID
		lastDockSID = cur.sid
		reduced := ui.Untrack(readRed)
		owns := ui.Untrack(ownsEnvMemo.Get)
		ho := pane.PanelHandoverState{}
		if panelHandoverSig != nil {
			ho = panelHandoverSig.Peek()
		}
		if !switched && !reduced && owns && ho.Active {
			if cur.want && !prev.want && !ho.PanelOpen && ho.CurPanelW > 0.5 {
				handoverModeSig.Set(dockHandoverReveal)
				dockProgress.Jump(1)
				return
			}
			if !cur.want && prev.want && ho.PanelOpen && (dockProgress.Peek() > 0.005 || handoverModeSig.Peek() != dockHandoverIdle) {
				handoverModeSig.Set(dockHandoverYield)
				return
			}
		}
		handoverModeSig.Set(dockHandoverIdle)
		instant := switched || reduced || !owns || (envState != nil && !ui.Untrack(canDockMemo.Get) && envState.OverlayOpen)
		anim.JumpOrAnimate(dockProgress, boolFloat(cur.want), dockAnim, instant)
	})
	firstHandoverSettle := true
	ui.Watch(func() pane.PanelHandoverState {
		if panelHandoverSig == nil {
			return pane.PanelHandoverState{}
		}
		return panelHandoverSig.Get()
	}, func(ho, _ pane.PanelHandoverState) {
		if firstHandoverSettle {
			firstHandoverSettle = false
			return
		}
		mode := handoverModeSig.Peek()
		if mode == dockHandoverIdle {
			return
		}
		if !ho.Active || ui.Untrack(readRed) {
			handoverModeSig.Set(dockHandoverIdle)
			dockProgress.Jump(boolFloat(ui.Untrack(dockWantMemo.Get)))
			return
		}
		if mode == dockHandoverReveal && !ho.PanelOpen && ho.CurPanelW <= 0.5 && ho.PanelProgress <= 0.001 {
			dockProgress.Jump(1)
			handoverModeSig.Set(dockHandoverIdle)
			return
		}
		if mode == dockHandoverYield && ho.PanelOpen {
			laneW := float32(0)
			if envState != nil {
				laneW = envState.DockLaneWidth()
			}
			eff := computeEffectiveDockLayout(mode, laneW, dockProgress.Peek(), false, ho)
			if !eff.shellShown || ho.PanelProgress >= 0.999 {
				dockProgress.Jump(0)
				handoverModeSig.Set(dockHandoverIdle)
			}
		}
	})
	return ui.NewMemo(func() effectiveDockLayout {
		if !ownsEnvMemo.Get() || envState == nil {
			return effectiveDockLayout{}
		}
		ho := pane.PanelHandoverState{}
		if panelHandoverSig != nil {
			ho = panelHandoverSig.Get()
		}
		return computeEffectiveDockLayout(
			handoverModeSig.Get(),
			envState.DockLaneWidth(),
			dockProgress.Get(),
			dockWantMemo.Get(),
			ho,
		)
	})
}

func (a *view) buildTranscriptFloatEnvCard(view *state.SessionView, cp *pane.ChatPane, floatingComposer bool, dockHSig, listW *ui.Signal[float32]) {
	envState := a.app.EnvCardStateFor(cp)
	ui.Box().Key(paneScopedKey(cp, "transcript-float-cards")).Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
		floatingDockBottom(floatingComposer, dockHSig, 0, 0), s.ZIndex(25),
	).PassThrough(true).Children(func() {
		ui.DynamicOn(func() [3]bool {
			a.watchDomains(kit.DomainLayout, kit.DomainOverlays)
			if envState != nil {
				_ = envState.Version()
			}
			ap := a.app.ActivePane()
			owns := envState != nil && (cp.IsPopout() || !a.app.Composer.Panes.IsSplit() || ap == nil || ap.ID == cp.ID)
			return [3]bool{owns, owns && envState.DockedActive, owns && envState.OverlayOpen}
		}, func(st [3]bool) {
			if st[1] {
				return
			}
			curWin := a.app.CurrentWindow()
			prev := curWin.RenderPane
			curWin.RenderPane = cp
			if st[0] && a.host.BuildEnvironmentCard != nil {
				w := a.paneInitialWidth(cp, 0)
				if w <= 0 {
					w = listW.Peek()
				}
				a.host.BuildEnvironmentCard(view, w)
			}
			curWin.RenderPane = prev
		})
	})
}

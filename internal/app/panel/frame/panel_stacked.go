// panel_stacked.go 负责单屏窄窗下的「对话在上、面板在下」上下排判定、纵向拖拽调高与竖向全屏展开/折叠过渡。
package frame

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// MainStageLayout 描述主舞台与底部堆叠面板的响应式几何与状态源，
// 使横排/上下排切换、面板开合与竖向全屏展开/折叠期间仅更新样式与底部面板子树，chatContent 始终零重挂载。
type MainStageLayout struct {
	StageH        func() float32
	PanelProgress func() float32
	MaxProgress   func() float32
	Stacked       func() bool
	Compact       func() bool
}

type stackedStageSnap struct {
	stageH        float32
	panelProgress float32
	maxProgress   float32
	stacked       bool
	compact       bool
	panelOpen     bool
	panelH        float32
	targetH       float32
	shownH        float32
	bodyH         float32
	baseChatH     float32
	chatH         float32
	stackGap      float32
	chatStageH    float32
	showPanel     bool
	canVertResize bool
}

// ShouldStackSinglePanel 判断单屏主窗口工作区宽度不足以同时容纳最小对话列与最小面板列时，是否应采用对话在上、面板在下的上下排轴向。
// 判定仅依赖几何尺寸与非全屏态，不绑定面板展开态，确保面板在窄窗执行关闭动画期间仍留在底部平滑收起。
func ShouldStackSinglePanel(a *state.App, availableW, stageH float32, maximized bool) bool {
	if a == nil || maximized {
		return false
	}
	if availableW <= 0 || availableW >= kit.ContentMinWidth+kit.PanelMinWidth {
		return false
	}
	return stageH <= 0 || stageH >= paneStackedChatMin+paneStackedPanelMin+paneStackedGap
}

// SingleStackedPanelHeight 按当前会话 VerticalShare 计算单屏上下排时的面板高度并夹紧到安全上下界。
func SingleStackedPanelHeight(a *state.App, h *Host, stageH float32) float32 {
	return h.Controller(a).singleStackedPanelHeight(stageH)
}

func (c *Controller) singleStackedPanelHeight(stageH float32) float32 {
	if stageH <= 0 {
		return paneStackedPanelMin
	}
	share := paneDefaultShare
	if c != nil {
		if layout := c.layouts[c.activeScope.SessionID]; layout != nil && layout.VerticalShare > 0 {
			share = min(paneMaxShare, max(paneMinShare, layout.VerticalShare))
		}
	}
	maxH := max(paneStackedPanelMin, stageH-paneStackedChatMin-paneStackedGap)
	return min(maxH, max(paneStackedPanelMin, float32(math.Round(float64(stageH*share)))))
}

func (c *Controller) computeStackedStageSnap(cfg MainStageLayout) stackedStageSnap {
	_ = c.signals.Watch(kit.DomainPanel)
	_ = c.signals.Watch(kit.DomainLayout)
	var snap stackedStageSnap
	if cfg.StageH != nil {
		snap.stageH = cfg.StageH()
	}
	if cfg.PanelProgress != nil {
		snap.panelProgress = cfg.PanelProgress()
	}
	if cfg.MaxProgress != nil {
		snap.maxProgress = cfg.MaxProgress()
	}
	if cfg.Stacked != nil {
		snap.stacked = cfg.Stacked()
	}
	if cfg.Compact != nil {
		snap.compact = cfg.Compact()
	}
	snap.panelOpen = c.IsPanelOpen()
	if snap.stacked {
		snap.panelH = c.singleStackedPanelHeight(snap.stageH)
		fullH := max(snap.panelH, snap.stageH)
		snap.targetH = kit.LerpFloat32(snap.panelH, fullH, snap.maxProgress)
		if snap.maxProgress > 0 && snap.maxProgress < 1 {
			snap.targetH = float32(math.Round(float64(snap.targetH)))
		}
		snap.shownH = kit.SplitShellWidth(snap.targetH, snap.panelProgress)
		snap.bodyH = max(float32(0), kit.SplitShellWidth(snap.targetH, 1)-1)
		snap.baseChatH = max(float32(0), snap.stageH-snap.panelH-paneStackedGap)
		snap.chatH = snap.baseChatH
	}
	snap.showPanel = snap.stacked && snap.shownH >= 1
	if snap.showPanel {
		snap.stackGap = float32(math.Round(float64(paneStackedGap * max(float32(0), 1-snap.maxProgress))))
	}
	snap.chatStageH = snap.stageH
	if snap.stacked {
		if snap.maxProgress > 0 && snap.baseChatH > 0 {
			snap.chatStageH = snap.baseChatH
		} else if snap.showPanel {
			snap.chatStageH = max(float32(0), snap.stageH-snap.shownH-snap.stackGap)
		}
	}
	snap.canVertResize = snap.stacked && snap.panelOpen && !c.header.Maximized &&
		snap.panelProgress >= 0.99 && snap.maxProgress <= 0.01 &&
		snap.stageH >= paneStackedChatMin+paneStackedPanelMin+paneStackedGap
	return snap
}

// BuildMainStageLayout 在主卡片内维护稳定的「对话舞台 + 可选底部堆叠面板」槽位树：
// 无论横排与上下排切换、面板开合还是窄窗竖向全屏展开/折叠，chatContent 始终留在同一父节点路径下，避免重挂载导致入场动效重播或输入框丢焦。
func BuildMainStageLayout(a *state.App, h *Host, cfg MainStageLayout, chatContent func()) {
	c := h.Controller(a)
	pal := theme.Reader()
	snapMemo := ui.NewMemo(func() stackedStageSnap {
		return c.computeStackedStageSnap(cfg)
	})

	ui.Effect(func() {
		snap := snapMemo.Get()
		if snap.stacked {
			c.panelLastBodyW = 0
		}
		if (snap.stacked || snap.chatStageH > 0) && c.chatSplit != nil {
			c.chatSplit.StageH = snap.chatStageH
		}
		if !snap.canVertResize {
			if layout := c.layouts[c.activeScope.SessionID]; layout != nil {
				layout.VertDragActive = false
				layout.VertDragDeltaY = 0
			}
		}
	})

	host := ui.Box().Key("single-stacked-host").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
	host.Children(func() {
		col := ui.Column().Key("single-stacked-col").Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				return s.Gap(snapMemo.Get().stackGap)
			}),
		)
		col.Children(func() {
			chatClip := ui.Row().Key("single-stacked-chat").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch),
				s.When(func() bool {
					snap := snapMemo.Get()
					return snap.stacked && snap.maxProgress > 0
				}, s.Overflow(s.Clip)),
			).IgnoreInput(func() bool {
				snap := snapMemo.Get()
				return snap.stacked && snap.maxProgress > 0
			}).Hidden(func() bool {
				snap := snapMemo.Get()
				return snap.stacked && snap.maxProgress >= 1 && snap.panelOpen
			})
			chatClip.Children(func() {
				chatInner := ui.Row().Key("single-stacked-chat-inner").Style(
					s.Width(s.Fill), s.Align(s.Stretch),
					s.Dynamic(func() s.Attr {
						snap := snapMemo.Get()
						if snap.stacked && snap.maxProgress > 0 && snap.baseChatH > 0 {
							return s.Of(s.Height(snap.baseChatH), s.NoShrink(true))
						}
						return s.Of(s.Grow(1), s.MinHeight(0))
					}),
				)
				chatInner.DrawOver(func(painter *ui.Painter, r ui.Rect) {
					snap := snapMemo.Peek()
					if snap.stacked && snap.maxProgress > 0 && snap.baseChatH > 0 {
						painter.Fill(r, pal.Peek().Shell.Alpha(min(float32(1), snap.maxProgress)), 0)
					}
				})
				firstChatVeil := true
				ui.Watch(func() float32 {
					snap := snapMemo.Get()
					if snap.stacked && snap.baseChatH > 0 {
						return snap.maxProgress
					}
					return 0
				}, func(_, _ float32) {
					if firstChatVeil {
						firstChatVeil = false
						return
					}
					chatInner.Repaint()
				})
				theme.RepaintOn(chatInner, pal)
				initSnap := snapMemo.Peek()
				var prevStageH float32
				if c.chatSplit != nil {
					prevStageH = c.chatSplit.StageH
					if initSnap.stacked || initSnap.chatStageH > 0 {
						c.chatSplit.StageH = initSnap.chatStageH
					}
				}
				chatInner.Children(chatContent)
				if c.chatSplit != nil {
					c.chatSplit.StageH = prevStageH
				}
			})

			ui.Show(func() bool { return snapMemo.Get().showPanel }, func() {
				c.buildStackedBottomPanel(snapMemo)
			})
		})

		ui.Show(func() bool { return snapMemo.Get().canVertResize }, func() {
			c.buildStackedVertResizer(snapMemo)
		})
	})
}

func (c *Controller) buildStackedBottomPanel(snapMemo *ui.Memo[stackedStageSnap]) {
	pal := theme.Reader()
	shellBg := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })
	lineFloat := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineFloat })
	shell := ui.Column().Key("panel-shell").Ref(&c.panelHandle).Style(
		s.Height(func() s.Length { return s.Px(snapMemo.Get().shownH) }),
		s.NoShrink(true), s.Width(s.Fill), s.Background(shellBg),
		s.BorderWidth(1, 0, 0, 0),
		s.BorderColor(func() s.Color {
			return pal.Get().LineFloat.Alpha(max(float32(0), 1-snapMemo.Get().maxProgress))
		}),
		s.Overflow(s.Clip),
	).IgnoreInput(func() bool { return !snapMemo.Get().panelOpen })

	shell.Children(func() {
		// 内部保持目标定高并由外层按 shownH 裁切，避免开合滑行期间开始页居中抖动或终端逐帧触发 SIGWINCH。
		body := ui.Column().Key("panel-body").Style(
			s.Height(func() s.Length { return s.Px(snapMemo.Get().bodyH) }),
			s.NoShrink(true), s.Width(s.Fill), s.Background(shellBg),
		).IgnoreInput(func() bool { return !snapMemo.Get().panelOpen })
		body.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			if prog := snapMemo.Peek().panelProgress; prog < 0.999 {
				painter.Fill(r, pal.Peek().Shell.Alpha(1-prog), 0)
			}
		})
		firstBodyVeil := true
		ui.Watch(func() float32 { return snapMemo.Get().panelProgress }, func(_, _ float32) {
			if firstBodyVeil {
				firstBodyVeil = false
				return
			}
			body.Repaint()
		})
		theme.RepaintOn(body, pal)
		body.Children(func() {
			ui.Row().Key("panel-stacked-header").Style(
				s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill),
				s.Align(s.Center), s.Padding(0, 8, 0, 10),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineFloat),
			).Children(func() {
				c.buildPanelHeaderControlsLive(func() bool { return snapMemo.Get().compact }, true, func() bool { return snapMemo.Get().maxProgress > 0 })
			})
			c.buildPanelPane(nil, nil)
		})
	})
}

func (c *Controller) buildStackedVertResizer(snapMemo *ui.Memo[stackedStageSnap]) {
	uiCtx := currentUIContext()
	labelFn := func() string {
		if uiCtx != nil {
			return locales.PanelResizeLabel()
		}
		return locales.In("").PanelResizeLabel()
	}
	var dragStartWinY float32
	var dragLayout *scopeLayout
	hit := ui.Box().Key("single-panel-vert-resizer").Role(ui.RoleSplitter).Label(labelFn).Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0),
		s.Top(func() s.Length { return s.Px(max(float32(0), snapMemo.Get().chatH-2)) }),
		s.Height(paneSplitterHit), s.ZIndex(20), s.Cursor(s.CursorResizeRow),
	)
	hit.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			st := c.currentLayout()
			if ev.Clicks == 2 {
				st.VertDragActive = false
				st.VertDragDeltaY = 0
				st.VerticalShare = paneDefaultShare
				dragLayout = nil
				c.signals.Notify(kit.DomainLayout)
				return
			}
			dragLayout = st
			st.VertDragActive = true
			st.VertDragStartH = snapMemo.Peek().panelH
			st.VertDragDeltaY = 0
			dragStartWinY = ev.Window.Y
		case ui.PointerMove:
			st := dragLayout
			if st == nil || !st.VertDragActive {
				return
			}
			st.VertDragDeltaY = ev.Window.Y - dragStartWinY
			stageH := snapMemo.Peek().stageH
			if math.Abs(float64(st.VertDragDeltaY)) > 1 && stageH > 0 {
				maxH := max(paneStackedPanelMin, stageH-paneStackedChatMin-paneStackedGap)
				nextH := min(maxH, max(paneStackedPanelMin, st.VertDragStartH-st.VertDragDeltaY))
				st.VerticalShare = min(paneMaxShare, max(paneMinShare, nextH/stageH))
				c.signals.Notify(kit.DomainLayout)
			}
		case ui.PointerRelease, ui.PointerCancel:
			if dragLayout != nil && dragLayout.VertDragActive {
				dragLayout.VertDragActive = false
				dragLayout.VertDragDeltaY = 0
			}
			dragLayout = nil
		}
	})
	ui.OnCleanup(func() {
		if dragLayout != nil {
			dragLayout.VertDragActive = false
			dragLayout.VertDragDeltaY = 0
			dragLayout = nil
		}
	})
}

// BuildSingleStackedLayout 在单屏窄窗下渲染「对话在上、面板在下」的上下排容器（4px 间距、自带标签行与纵向拖拽调高）。
func BuildSingleStackedLayout(a *state.App, h *Host, stageH, panelProgress float32, compact bool, chatContent func()) {
	BuildMainStageLayout(a, h, MainStageLayout{
		StageH:        func() float32 { return stageH },
		PanelProgress: func() float32 { return panelProgress },
		MaxProgress:   func() float32 { return 0 },
		Stacked:       func() bool { return true },
		Compact:       func() bool { return compact },
	}, chatContent)
}

// BuildFrozenStageSlot 为主舞台或 macOS 顶行包一层稳定键控槽位：全屏展开/折叠途中定宽裁剪并柔和淡隐，全程零重挂 content。
func BuildFrozenStageSlot(
	clipKey, innerKey string,
	baseW func() float32,
	freeze, clipCond func() bool,
	maxProgress func() float32,
	veilColor func() (s.Color, bool),
	content func(),
) {
	clip := ui.Row().Key(clipKey).Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch),
		s.When(clipCond, s.Overflow(s.Clip)),
	).IgnoreInput(clipCond).Hidden(func() bool {
		return maxProgress != nil && maxProgress() >= 1
	})
	clip.Children(func() {
		inner := ui.Row().Key(innerKey).Style(
			s.Height(s.Fill), s.Align(s.Stretch),
			s.Dynamic(func() s.Attr {
				if freeze() {
					if w := baseW(); w > 0 {
						return s.Of(s.Width(w), s.NoShrink(true))
					}
				}
				return s.Of(s.Grow(1), s.MinWidth(0))
			}),
		)
		inner.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			var (
				col s.Color
				ok  bool
				mp  float32
			)
			ui.Untrack(func() int {
				if veilColor != nil {
					col, ok = veilColor()
				}
				if maxProgress != nil {
					mp = maxProgress()
				}
				return 0
			})
			if ok && mp > 0 {
				painter.Fill(r, col.Alpha(min(float32(1), mp)), 0)
			}
		})
		if maxProgress != nil {
			firstMP := true
			ui.Watch(maxProgress, func(_, _ float32) {
				if firstMP {
					firstMP = false
					return
				}
				inner.Repaint()
			})
		}
		theme.RepaintOnTheme(inner)
		inner.Children(content)
	})
}

// toprow.go 在 macOS 窗口顶行绘制双会话分屏的双侧标题栏与 20px 居中竖向分隔线。
package stage

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildStageTopRow 在 macOS 窗口顶行绘制左右双屏标题栏与居中 20px 竖向分隔线；
// 窄屏退化单屏时返回 false，由宿主回落到标准单屏顶行（避免出现双层标题栏）。
func (c *Controller) BuildStageTopRow(
	width, stageH, leftPad, rightPad float32,
	renderTitle func(req StagePaneTopRowReq),
) bool {
	if !c.IsStageActive() {
		return false
	}
	winW := c.windowWidth()
	if winW <= 0 {
		winW = width
	}
	ctrl := c.app.EnsureSplitStage()
	initLay := ctrl.ComputeLayout(c.app.CurrentID, winW, width)
	if !initLay.SplitRendered || len(initLay.Panes) < 2 {
		return false
	}
	r := theme.Reader()
	readMsgs := c.messagesReader()
	lineFloatCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineFloat })
	rev := c.ensureRev()
	layMemo := ui.NewMemoFunc(func() pane.SplitLayout {
		rev.Get()
		ww := c.reactiveWindowWidth(width)
		w := width
		if ww > 0 && ww < w {
			w = ww
		}
		return c.app.EnsureSplitStage().ComputeLayout(c.app.CurrentID, ww, w)
	}, layoutEqual)
	ui.Show(func() bool {
		return c.IsStageActive() && layMemo.Get().SplitRendered
	}, func() {
		ui.Row().Key("split-top-row").Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Align(s.Stretch),
		).Children(func() {
			c.buildTopRowPane(r, readMsgs, pane.SplitSideLeft, layMemo, stageH, leftPad, 10, renderTitle)
			ui.Box().Key("split-top-divider").Style(
				s.Width(pane.SplitDividerWidth), s.NoShrink(true), s.Height(s.Fill),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Box().Style(s.Width(pane.SplitDividerWidth), s.Height(splitTopDividerHeight), s.Background(lineFloatCol))
			})
			c.buildTopRowPane(r, readMsgs, pane.SplitSideRight, layMemo, stageH, 10, rightPad, renderTitle)
		})
	})
	return true
}

func (c *Controller) buildTopRowPane(
	r ui.Reader[theme.Palette],
	readMsgs func() locales.Messages,
	side pane.SplitSide,
	layMemo *ui.Memo[pane.SplitLayout],
	stageH, padLeft, padRight float32,
	renderTitle func(req StagePaneTopRowReq),
) {
	slotMemo := ui.NewMemo(func() pane.SplitPaneSlot {
		sl, _ := slotForSide(layMemo.Get(), side)
		return sl
	})
	initSlot := ui.Untrack(slotMemo.Get)
	slotID := initSlot.PaneID
	if slotID == "" {
		slotID = side.PaneID()
	}
	attrs := []s.Attr{
		s.Height(s.Fill), s.Align(s.Stretch),
		s.Opacity(func() float32 {
			if !slotMemo.Get().Focused {
				return splitHeaderDimOpacity
			}
			return 1
		}),
	}
	if side == pane.SplitSideLeft {
		attrs = append(attrs, s.Width(func() s.Length { return s.Px(slotMemo.Get().Width) }), s.NoShrink(true))
	} else {
		attrs = append(attrs, s.Grow(1), s.MinWidth(0))
	}
	if renderTitle == nil {
		attrs = append(attrs, s.Align(s.Center), s.Gap(theme.Space6), s.Padding(0, padRight, 0, padLeft))
	}
	row := ui.Row().Key("split-top-" + slotID).Style(attrs...)
	if renderTitle == nil {
		row.DragWindow()
	}
	focusPane := func() {
		c.FocusPane(slotID)
	}
	row.ObserveInput(func(ev ui.InputEvent) {
		if !ui.Untrack(slotMemo.Get).Focused && (ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputKeyDown) {
			focusPane()
		}
	})
	row.Children(func() {
		ui.DynamicOn(func() string {
			return slotMemo.Get().SessionID
		}, func(string) {
			sl := ui.Untrack(slotMemo.Get)
			sid := sl.SessionID
			req := StagePaneTopRowReq{
				PaneID:    sideToPaneID(side),
				SessionID: sid,
				Focused:   sl.Focused,
				Split:     true,
				Side:      side.String(),
				Width:     sl.Width,
				Height:    stageH,
				PadLeft:   padLeft,
				PadRight:  padRight,
				CloseTip:  locales.SplitClosePane,
				OnClose: func() {
					c.CloseScreen(sid)
				},
				OnFocus: focusPane,
			}
			if renderTitle != nil {
				renderTitle(req)
				return
			}
			c.buildFallbackTopTitle(r, readMsgs, sl, req)
		})
	})
}

func (c *Controller) buildFallbackTopTitle(
	r ui.Reader[theme.Palette],
	readMsgs func() locales.Messages,
	slot pane.SplitPaneSlot,
	req StagePaneTopRowReq,
) {
	if slot.SessionID != "" {
		ui.Icon(icons.Folder).Style(
			s.Width(15), s.Height(15),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })),
			s.NoShrink(true),
		)
	}
	ui.Text(func() string {
		return c.resolveSessionTitle(slot.SessionID, readMsgs())
	}).Style(
		s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		s.MaxLines(1), s.Shrink(1), s.MinWidth(0),
	)
	ui.Spacer().Style(s.MinWidth(4))
	closeTipFn := func() string { return readMsgs().SplitClosePane() }
	action.IconButton(action.IconSpec{
		Key:        "split-close-" + slot.PaneID,
		Icon:       icons.Close,
		Label:      closeTipFn,
		Tooltip:    closeTipFn,
		Size:       28,
		IconSize:   13,
		ShrinkZero: true,
		OnClick: func() {
			if req.OnClose != nil {
				req.OnClose()
			}
		},
	})
}

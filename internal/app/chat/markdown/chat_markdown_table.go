// chat_markdown_table.go 实现支持流式列宽生长、右对齐数值与自定义横向滚动条的 Markdown 表格渲染。
package markdown

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

type tableGrowState struct {
	wasStreaming  bool
	peakCols      []float32
	displayCols   []float32
	lastWrapped   bool
	lastAvailable float32
}

type tableColAnimOpts struct {
	cols      int
	colWidths []float32
	curAvail  float32
	wrapped   bool
	reduced   bool
	streaming bool
}

func resolveTableColAnims(gs *tableGrowState, opts tableColAnimOpts) []*ui.Animated {
	prevAvail := gs.lastAvailable
	resized := opts.curAvail > 0 && prevAvail > 0 && math.Abs(float64(opts.curAvail-prevAvail)) > 1
	if resized {
		gs.peakCols = nil
		gs.wasStreaming = false
	}
	if opts.curAvail > 0 {
		gs.lastAvailable = opts.curAvail
	}

	targetWidths := opts.colWidths
	animating := false
	if opts.wrapped || opts.reduced {
		gs.wasStreaming = false
		gs.peakCols = nil
	} else if opts.streaming || gs.wasStreaming {
		if gs.lastWrapped != opts.wrapped {
			gs.peakCols = nil
		}
		if opts.streaming {
			gs.wasStreaming = true
			if len(gs.peakCols) != opts.cols {
				gs.peakCols = append(gs.peakCols[:0], opts.colWidths...)
			} else {
				for k := range opts.colWidths {
					gs.peakCols[k] = max(gs.peakCols[k], opts.colWidths[k])
				}
			}
			targetWidths = gs.peakCols
		}
		animating = !resized
	}
	gs.lastWrapped = opts.wrapped

	colAnims := make([]*ui.Animated, opts.cols)
	animSpec := ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut}
	anyMoving := false
	if cap(gs.displayCols) < opts.cols {
		gs.displayCols = make([]float32, opts.cols)
	} else {
		gs.displayCols = gs.displayCols[:opts.cols]
	}
	for k := range opts.cols {
		target := targetWidths[k]
		startW := target
		if animating && k < len(gs.displayCols) && gs.displayCols[k] > 0 && math.Abs(float64(gs.displayCols[k]-target)) > 0.5 {
			startW = gs.displayCols[k]
			anyMoving = true
		}
		ca := ui.NewAnimated(startW, animSpec)
		if startW != target {
			ca.Animate(target, animSpec)
		}
		colAnims[k] = ca
		gs.displayCols[k] = target
	}
	if !opts.streaming && !anyMoving {
		gs.wasStreaming = false
		gs.peakCols = nil
	}
	return colAnims
}

type mdTableGridCtx struct {
	tableKey     string
	isReplyBody  bool
	pal          ui.Reader[theme.Palette]
	aligns       []parser.Align
	mc           *TableMeasureCache
	colAnims     []*ui.Animated
	fontSize     float32
	padX, padY   float32
	readProf     func() markdownstyle.Profile
	wrappedSig   *ui.Signal[bool]
	availWMemo   *ui.Memo[float32]
	naturalWMemo *ui.Memo[float32]
	overflowMemo *ui.Memo[bool]
}

// wrappedMinWidth 同时约束单元格与滚动内容的最小宽度，末列为折行开关预留空间。
func (ctx mdTableGridCtx) wrappedMinWidth(index int, natural float32) float32 {
	width := min(float32(84), natural)
	if index == len(ctx.aligns)-1 {
		width = max(width, ctx.padX+44+12)
	}
	return width
}

func buildMarkdownTableGrid(ctx mdTableGridCtx, hscroll *ui.ScrollState, headRowSize *ui.Reader[ui.Size]) {
	cols := len(ctx.aligns)
	sc := ui.ScrollView().Key("mdtbl-sc-"+ctx.tableKey).Style(
		s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill),
	).TrackScroll(hscroll).Scrollbars(false)
	overX := layout.AttachNativeHorizontalPhysics(sc, hscroll, layout.NativeScrollHorizontalOptions{})

	sc.Children(func() {
		grid := ui.Column().Key("mdtbl-grid-"+ctx.tableKey).Role(ui.RoleTable).Style(
			s.Dynamic(func() s.Attr {
				if ctx.wrappedSig.Get() || !ctx.overflowMemo.Get() {
					if aw := ctx.availWMemo.Get(); aw > 0 {
						width := aw
						if ctx.wrappedSig.Get() {
							minWidth := float32(0)
							for i, col := range ctx.colAnims {
								minWidth += ctx.wrappedMinWidth(i, col.Get())
							}
							// ScrollView 以直接子元素布局宽计算滚动上限，必须把折行列最小总宽计入 grid。
							width = max(width, minWidth)
						}
						return s.Of(s.Width(s.Px(width)), s.NoShrink(true))
					}
					return s.Width(s.Fill)
				}
				if nw := ctx.naturalWMemo.Get(); nw > 0 {
					return s.Of(s.Width(s.Px(nw)), s.NoShrink(true))
				}
				return s.NoShrink(true)
			}),
			ui.LivePose(func() s.Transform {
				if !ctx.overflowMemo.Get() {
					return s.Transform{}
				}
				if ox := overX.Get(); ox != 0 {
					return s.Transform{X: -ox}
				}
				return s.Transform{}
			}),
		)
		grid.Children(func() {
			for rowIdx, rd := range ctx.mc.rows {
				rowAttrs := []s.Attr{
					s.Align(s.Stretch),
					s.Dynamic(func() s.Attr {
						if ctx.wrappedSig.Get() || !ctx.overflowMemo.Get() {
							return s.Width(s.Fill)
						}
						return s.Attr{}
					}),
				}
				if rd.header {
					rowAttrs = append(rowAttrs, s.BorderWidth(0, 0, 1, 0), theme.StyleOf(ctx.pal, func(cur theme.Palette) s.Attr {
						bg := cur.Card
						if ctx.isReplyBody {
							bg = bg.Mix(cur.Ink, 0.02)
						}
						return s.Of(s.Background(bg), s.BorderColor(cur.Line))
					}))
				} else {
					idx := rowIdx
					isNotLast := ctx.isReplyBody && idx < len(ctx.mc.rows)-1
					rowAttrs = append(rowAttrs, theme.StyleOf(ctx.pal, func(cur theme.Palette) s.Attr {
						var attr s.Attr
						if isNotLast {
							attr = s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(cur.LineSoft))
						}
						if idx%2 == 0 && ctx.readProf != nil && ctx.readProf().Params.TableZebra {
							attr = s.Of(attr, s.Background(cur.Ink.Alpha(theme.Lerp(0.036, 0.048, cur.DarkMix))))
						}
						return attr
					}))
				}
				rowEl := ui.Row().Role(ui.RoleRow).Style(rowAttrs...)
				if rd.header && rowIdx == 0 {
					*headRowSize = rowEl.Size()
				}
				rowEl.Children(func() {
					for k := range cols {
						buildMarkdownTableCell(ctx, rd, k, cols)
					}
				})
			}
		})
	})
}

func buildMarkdownTableCell(ctx mdTableGridCtx, rd tableRowData, colIdx, cols int) {
	role := ui.RoleCell
	if rd.header {
		role = ui.RoleColumnHeader
	}
	cellEl := ui.Column().Role(role).Style(s.Dynamic(func() s.Attr {
		wrapCells := ctx.wrappedSig.Get()
		fillParent := wrapCells || !ctx.overflowMemo.Get()
		colW := ctx.colAnims[colIdx].Get()
		padX, padY := ctx.padX, ctx.padY
		if ctx.readProf != nil && ctx.fontSize > 0 {
			em := markdownstyle.TableCellPaddingEm(ctx.readProf().Params.TableDensity)
			padX = ctx.fontSize * em[0]
			padY = ctx.fontSize * em[1]
		}
		rightPad := padX
		if rd.header && wrapCells && colIdx == cols-1 {
			// 换行态按钮常驻表头右上角，为末列表头文字留出避让空间。
			rightPad = 44
		}
		base := s.Padding(padY, rightPad, padY, padX)
		if !ctx.colAnims[colIdx].Settled() {
			base = s.Of(base, s.Overflow(s.Clip))
		}
		switch {
		case wrapCells:
			minW := ctx.wrappedMinWidth(colIdx, colW)
			return s.Of(base, s.Basis(minW), s.Grow(max(float32(1), colW)), s.MinWidth(minW))
		case fillParent:
			return s.Of(base, s.Basis(colW), s.MinWidth(colW), s.Grow(max(float32(1), colW)))
		default:
			return s.Of(base, s.Width(colW), s.NoShrink(true))
		}
	}))
	align := s.Start
	switch ctx.aligns[colIdx] {
	case parser.AlignCenter:
		align = s.Center
	case parser.AlignRight:
		align = s.End
	}
	cellIdx := ctx.mc.cellsFlat[rd.cellsStart+colIdx]
	cellEl.Children(func() {
		if cellIdx >= 0 {
			if txtEl := ui.Untrack(func() ui.Element { return markdown.RenderCell(cellIdx, rd.header, align, true) }); txtEl != (ui.Element{}) {
				txtEl.Style(s.Dynamic(func() s.Attr {
					return s.NoWrap(!ctx.wrappedSig.Get())
				}))
			}
		}
	})
}

func (a *view) buildMarkdownTableWrapOverlay(
	c *ui.Context, pal ui.Reader[theme.Palette], tableKey string, defaultH float32,
	headRowSize *ui.Reader[ui.Size], hscroll *ui.ScrollState,
	wrappedSig, hoveredSig, actionsHoveredSig *ui.Signal[bool], readRed func() bool,
) {
	actions := ui.Row().Key("mdtbl-act-"+tableKey).Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Width(44),
		s.Height(func() s.Length {
			if *headRowSize != nil {
				if h := (*headRowSize).Get().Height; h > 1 {
					return s.Px(h - 1)
				}
			}
			return s.Px(defaultH)
		}),
		s.Justify(s.End), s.Align(s.Center), s.Padding(0, 6, 0, 0),
	).OnHover(actionsHoveredSig.Set)
	theme.RepaintOn(actions, pal)
	actions.Draw(func(painter *ui.Painter, r ui.Rect) {
		bg := pal.Peek().Card
		painter.FillGradient(r, ui.LinearGradient{
			From: bg.Alpha(0), To: bg, Angle: 90, End: 16.0 / 44.0,
		}, 0)
	})
	actionOpacity := theme.AnimateToOrJump(func() float32 {
		if wrappedSig.Get() || hoveredSig.Get() || actionsHoveredSig.Get() || actions.FocusWithin() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut, NonMotion: true}, readRed)
	actions.Style(ui.LiveOpacity(actionOpacity))
	actions.Children(func() {
		ui.DynamicOn(wrappedSig.Get, func(wrapped bool) {
			ic := icons.WrapText
			tipFn := func() string {
				loc := ""
				if cur := activeUICtx(c); cur != nil {
					loc = cur.Locale()
				}
				m := locales.In(loc)
				if wrapped {
					return m.MdTableScrollX()
				}
				return m.PreviewWrapTooltip()
			}
			if wrapped {
				ic = icons.MoveHorizontal
			}
			action.IconButton(action.IconSpec{
				Key:      "mdtbl-wrapbtn-" + tableKey,
				Icon:     ic,
				Label:    tipFn,
				Size:     24,
				IconSize: 13,
				Tone:     action.IconToneMuted,
				Active:   func() bool { return wrapped },
				OnClick: func() {
					next := !wrappedSig.Peek()
					if a.app.Composer.MdTableWrap == nil {
						a.app.Composer.MdTableWrap = map[string]bool{}
					}
					a.app.Composer.MdTableWrap[tableKey] = next
					hscroll.ScrollTo(0, 0)
					wrappedSig.Set(next)
				},
			})
		})
	})
}

// buildMarkdownTable 对齐旧 Plume MarkdownTable.tsx + growing-width.ts + markdown.css：
// - 外框由外层容器绘制，助手回复的表体行之间另加细横线；
// - 默认不换行，未溢出时按比例铺满外框，溢出时在框内横向滚动并绘制底边悬停细横滚滑块；
// - 单元格交由 markdown.MeasureCell / RenderCell 渲染，保留完整行内格式、可点击链接、文件芯片、悬停预览、右键菜单与流式逐字淡入，数值用 tabular-nums；
// - 流式阶段列宽只增不缩并按 200ms easePlumeOut 平滑过渡，外栏 resize 直接落位，静态历史表格直接按计算宽排版不播动画。
func (a *view) buildMarkdownTable(
	d *parser.Document, tableIdx int, opts *markdown.Options, msgID int, cwd, sessionID, paneID string,
	pal ui.Reader[theme.Palette], isReplyBody bool,
) {
	b := d.Block(tableIdx)
	cols := len(b.Align)
	if cols == 0 {
		return
	}
	c := ui.Current()
	// 自定义块延迟构建时可能已退出 theme.With，沿用装配正文时捕获的色板读取器。
	var th *markdown.Theme
	if isReplyBody {
		th = a.replyMarkdownTheme(pal.Peek())
	} else {
		th = a.baseMarkdownTheme(pal.Peek())
	}
	tableKey := formatTableKey(paneID, sessionID, msgID, b.Start)
	initWrapped := a.app.Composer.MdTableWrap[tableKey]
	readRed := func() bool { return a.app.ReduceMotion() || theme.ReducedOf(pal)() }
	reduced := ui.Untrack(readRed)

	padX := th.FontSize * th.TableCellPadding[0]
	padY := th.FontSize * th.TableCellPadding[1]
	rt := lookupTableRuntime(tableKey, msgID, opts)
	mc := a.measureMarkdownTableFor(&rt.measure, d, tableIdx, th, padX, 2*padX+2, cwd, sessionID, opts.ImageRevision())
	if len(mc.rows) == 0 {
		return
	}

	wrappedSig := ui.NewSignal(initWrapped)
	hoveredSig := ui.NewSignal(false)
	actionsHoveredSig := ui.NewSignal(false)

	wrapBox := ui.Box().Key("mdtbl-wrap-"+tableKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RXS), s.BorderColor(cur.Line))
		}),
	).OnHover(hoveredSig.Set)

	wrapSize := wrapBox.Size()
	availWMemo := ui.NewMemo(func() float32 {
		if w := wrapSize.Get().Width - 2; w > 0 {
			rt.grow.lastAvailable = w
			return w
		}
		return rt.grow.lastAvailable
	})
	curAvail := ui.Untrack(func() float32 { return max(float32(0), wrapSize.Peek().Width-2) })
	colAnims := resolveTableColAnims(&rt.grow, tableColAnimOpts{
		cols:      cols,
		colWidths: mc.ColWidths,
		curAvail:  curAvail,
		wrapped:   initWrapped,
		reduced:   reduced,
		streaming: markdown.StreamingActive(),
	})

	naturalWMemo := ui.NewMemo(func() float32 {
		var sum float32
		for _, ca := range colAnims {
			sum += ca.Get()
		}
		return sum
	})
	overflowMemo := ui.NewMemo(func() bool {
		if wrappedSig.Get() {
			return false
		}
		aw := availWMemo.Get()
		return aw > 0 && naturalWMemo.Get() > aw+1
	})
	showActionsMemo := ui.NewMemo(func() bool { return overflowMemo.Get() || wrappedSig.Get() })

	hscroll := kit.EnsureScroll(&rt.scroll)
	var headRowSize ui.Reader[ui.Size]
	gridCtx := mdTableGridCtx{
		tableKey: tableKey, isReplyBody: isReplyBody, pal: pal, aligns: b.Align, mc: mc, colAnims: colAnims,
		fontSize: th.FontSize, padX: padX, padY: padY, readProf: a.watchMarkdownProfile, wrappedSig: wrappedSig,
		availWMemo: availWMemo, naturalWMemo: naturalWMemo, overflowMemo: overflowMemo,
	}

	wrapBox.Children(func() {
		buildMarkdownTableGrid(gridCtx, hscroll, &headRowSize)
		thumbContentW := func() float32 {
			if wrappedSig.Get() {
				return 0
			}
			return naturalWMemo.Get()
		}
		table.HorizontalScrollThumb("mdtbl-hthumb-"+tableKey, hscroll, availWMemo, thumbContentW, hoveredSig, reduced)
		ui.Show(showActionsMemo, func() {
			defaultH := th.FontSize*th.LineHeight + 2*padY
			a.buildMarkdownTableWrapOverlay(c, pal, tableKey, defaultH, &headRowSize, hscroll, wrappedSig, hoveredSig, actionsHoveredSig, readRed)
		})
	})
}

func formatTableKey(paneID, sessionID string, msgID, start int) string {
	if paneID != "" {
		return fmt.Sprintf("%s:%d:%d", paneID, msgID, start)
	}
	if sessionID != "" {
		return fmt.Sprintf("%s:%d:%d", sessionID, msgID, start)
	}
	return fmt.Sprintf("%d:%d", msgID, start)
}

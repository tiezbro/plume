// Package diffstream 提供零业务依赖的通用 Diff 流分子组件（固定工具栏 + 吸顶文件手风琴行），
// 供 Git 面板与文件交付审核面板共同复用。
package diffstream

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	// SplitMinWidth 容器宽小于 720px 时隐藏并禁用分栏切换，强制统一视图。
	SplitMinWidth float32 = 720
	// WideRowMinWidth 行宽小于 380px 且悬停展示操作钮时临时隐藏统计，避免挤压文件名。
	WideRowMinWidth float32 = 380
)

// ToolbarSpec 描述 34px 固定 Diff 工具栏的参数与回调。
type ToolbarSpec struct {
	Key            string
	FileCountText  string
	TotalAdded     int
	TotalRemoved   int
	AnyExpanded    bool
	CanSplit       bool
	Split          func() bool // 分栏态读取器（nil 默认 false；供外层同步更新 SegmentedOptions）
	Wrap           bool
	Reduced        bool
	ExpandAllTip   string
	CollapseAllTip string
	UnifiedLabel   string
	SplitLabel     string
	WrapTip        string
	OnToggleAll    func()
	OnSplitChange  func(split bool)
	OnWrapToggle   func()
	TailSlot       func()
}

// FileItemSpec 描述单个 32px 吸顶文件手风琴行的展示数据与插槽。
type FileItemSpec struct {
	Key          string
	Path         string
	Icon         *ui.SVG
	IconColor    s.Color
	Added        int
	Removed      int
	StatusBadge  string
	StatusColor  s.Color
	Deleted      bool
	Open         bool
	Indent       float32
	ShowDir      bool
	CopyTip      string
	CopiedTip    string
	OnToggle     func()
	OnCopy       func(path string)
	OnRightClick func(x, y float32)
	ExtraActions func()
	Body         func()
}

// FormatStatCount 格式化增删行数：小于 10000 显示原数字，否则紧凑显示为 12.3k / 1.2m。
func FormatStatCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fm", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// StatRow 渲染等宽数字对齐的 +Added / −Removed 统计。
func StatRow(added, removed int, alignEnd bool) {
	if added <= 0 && removed <= 0 {
		if alignEnd {
			ui.Box().Style(s.MinWidth(44), s.NoShrink(true))
		}
		return
	}
	attrs := []s.Attr{s.NoShrink(true), s.Align(s.Center), s.Gap(5)}
	if alignEnd {
		attrs = append(attrs, s.MinWidth(44), s.Justify(s.End), s.Gap(6))
	}
	ui.Row().Style(attrs...).Children(func() {
		if added > 0 {
			renderDiffStatDelta("+"+FormatStatCount(added), s.Palette.Success)
		}
		if removed > 0 {
			renderDiffStatDelta("−"+FormatStatCount(removed), s.Palette.Danger)
		}
	})
}

func renderDiffStatDelta(label string, col s.Color) {
	ui.Text(label).Style(
		s.Font("monospace"),
		s.FontSize(12),
		s.FontFeatures("tnum"),
		s.TextColor(col),
		s.SingleLine(true),
	)
}

// Toolbar 渲染 34px 固定工具栏：文件数、总增删统计、全展/全折、统一/分栏切换（<720px 自动隐藏）、自动换行与尾部扩展槽。
func Toolbar(spec ToolbarSpec) {
	r := theme.Reader()
	initP := r.Peek()
	ui.Row().Key(spec.Key).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(34),
		s.Padding(0, 10, 0, 12), s.Gap(8), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Text(spec.FileCountText).Style(
			s.FontSize(12),
			s.FontFeatures("tnum"),
			s.TextColor(s.Palette.TextMuted),
			s.SingleLine(true),
			s.NoShrink(true),
		)
		StatRow(spec.TotalAdded, spec.TotalRemoved, false)

		ui.Spacer().Style(s.MinWidth(4))

		ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Children(func() {
			toggleTip := spec.ExpandAllTip
			toggleIcon := icons.ChevronsUpDown
			if spec.AnyExpanded {
				toggleTip = spec.CollapseAllTip
				toggleIcon = icons.ChevronsDownUp
			}
			action.IconButton(action.IconSpec{
				Key:        spec.Key + "-toggle-all",
				Icon:       toggleIcon,
				Label:      func() string { return toggleTip },
				Tooltip:    func() string { return toggleTip },
				Size:       22,
				IconSize:   13,
				Radius:     initP.RBtn,
				ShrinkZero: true,
				OnClick:    spec.OnToggleAll,
			})

			if spec.CanSplit {
				initSplit := false
				if spec.Split != nil {
					initSplit = ui.Untrack(spec.Split)
				}
				initSel := 0
				if initSplit {
					initSel = 1
				}
				selSig := ui.NewSignal(initSel)
				if spec.Split != nil {
					prevWant := initSel
					ui.Watch(func() [2]int {
						want := 0
						if spec.Split() {
							want = 1
						}
						// 同时依赖 selSig 确保调用方传入静态闭包时也零 StaticEffects。
						return [2]int{want, selSig.Get()}
					}, func(cur, _ [2]int) {
						if cur[0] != prevWant {
							prevWant = cur[0]
							if selSig.Peek() != cur[0] {
								selSig.Set(cur[0])
							}
						}
					})
				}
				opts := []form.SegmentedOption{
					{
						Label:    func() string { return spec.UnifiedLabel },
						Tooltip:  func() string { return spec.UnifiedLabel },
						Icon:     icons.Rows3,
						IconSize: 12.5,
						IconOnly: true,
					},
					{
						Label:    func() string { return spec.SplitLabel },
						Tooltip:  func() string { return spec.SplitLabel },
						Icon:     icons.Columns,
						IconSize: 12.5,
						IconOnly: true,
					},
				}
				form.SegmentedOptions(spec.Key+"-layout", selSig, opts, true, func(idx int) {
					if spec.OnSplitChange != nil {
						spec.OnSplitChange(idx == 1)
					}
				})
			}

			action.IconButton(action.IconSpec{
				Key:        spec.Key + "-wrap",
				Icon:       icons.WrapText,
				Label:      func() string { return spec.WrapTip },
				Tooltip:    func() string { return spec.WrapTip },
				Size:       22,
				IconSize:   13,
				Radius:     initP.RBtn,
				Active:     func() bool { return spec.Wrap },
				ShrinkZero: true,
				OnClick:    spec.OnWrapToggle,
			})

			if spec.TailSlot != nil {
				spec.TailSlot()
			}
		})
	})
}

// FileItem 渲染 32px 吸顶手风琴文件行：展开时贴顶、不透明底、左缘 2px 状态边、悬停复制与扩展动作、右键菜单及正文槽。
func FileItem(spec FileItemSpec) {
	r := theme.Reader()
	dir, name := splitDisplayPath(spec.Path)
	indent := spec.Indent
	if indent <= 0 {
		indent = 12
	}
	section := ui.Column().Key(spec.Key).Style(
		s.Width(s.Fill), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
			if spec.Open {
				return cur.Line
			}
			return cur.LineSoft
		})),
	)
	section.Children(func() {
		baseBgOf := func(cur theme.Palette) s.Color {
			if spec.Open {
				return cur.CodeBg
			}
			return cur.Shell
		}
		pinAttrs := []s.Attr{s.Width(s.Fill), s.NoShrink(true), s.Background(theme.ColorOf(r, baseBgOf))}
		if spec.Open {
			pinAttrs = append(
				pinAttrs,
				s.Position(s.Sticky),
				s.Top(0),
				s.ZIndex(10),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			)
		}
		pin := ui.Box().Key(spec.Key + "-pin").Style(pinAttrs...)
		pin.Children(func() {
			hovered := ui.NewSignal(false)
			copied := ui.NewSignal(false)

			head := ui.Row().Key(spec.Key+"-hd").Style(
				s.Width(s.Fill), s.Height(32), s.NoShrink(true),
				s.Padding(0, 12, 0, indent), s.Gap(6), s.Align(s.Center),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg := baseBgOf(cur)
					return s.Of(s.Background(bg), s.Hover(s.Background(bg.MixOklab(cur.Ink, 0.055))), theme.HoverAttr(cur.Animating))
				}),
			)
			head.OnHover(hovered.Set)

			if spec.Open {
				head.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
					painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: 2, H: rect.H}, r.Peek().Accent, 0)
				})
			} else {
				ui.Effect(func() {
					_ = hovered.Get()
					head.Repaint()
				})
				head.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
					if hovered.Peek() {
						painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: 2, H: rect.H}, r.Peek().Ink.Alpha(0.26), 0)
					}
				})
			}
			theme.RepaintOn(head, r)

			onRightPress := func(ev ui.PointerEvent) {
				if spec.OnRightClick != nil && ev.Kind == ui.PointerPress && ev.Button == 1 {
					spec.OnRightClick(ev.Window.X, ev.Window.Y)
				}
			}
			if spec.OnRightClick != nil {
				head.OnPointer(onRightPress)
			}

			headSize := head.Size()
			showActions := func() bool { return hovered.Get() || copied.Get() }
			showMeta := func() bool {
				w := headSize.Get().Width
				return w == 0 || w >= WideRowMinWidth || !showActions()
			}

			head.Children(func() {
				chev := icons.Chevron
				if spec.Open {
					chev = icons.ChevronDown
				}
				toggle := primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:      spec.Key + "-tg",
					Label:    func() string { return spec.Path },
					Tooltip:  func() string { return spec.Path },
					Tone:     primitive.ToneBare,
					Radius:   primitive.RadiusNone,
					Expanded: func() bool { return spec.Open },
					ExtraStyle: []s.Attr{
						s.Grow(1),
						s.MinWidth(0),
						s.Height(s.Fill),
					},
					OnClick: spec.OnToggle,
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Icon(chev).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(func() s.Color {
								cur := r.Get()
								if spec.Open || hovered.Get() {
									return cur.InkMuted
								}
								return cur.InkFaint
							}))
							if spec.Icon != nil {
								ui.Icon(spec.Icon).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(func() s.Color {
									if spec.IconColor.IsSet() && spec.IconColor.A > 0 {
										return spec.IconColor
									}
									return r.Get().InkMuted
								}))
							}
							nameAttrs := []s.Attr{s.FontSize(13), s.FontWeight(500), s.SingleLine(true), s.NoShrink(true)}
							if spec.Deleted {
								nameAttrs = append(nameAttrs, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Strikethrough(true))
							} else {
								nameAttrs = append(nameAttrs, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
							}
							ui.Text(name).Style(nameAttrs...)
							if spec.ShowDir && dir != "" {
								ui.Text(dir).Style(s.FontSize(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							} else {
								ui.Spacer()
							}
						})
					},
				})
				if spec.OnRightClick != nil {
					toggle.OnPointer(onRightPress)
				}

				ui.Show(showActions, func() {
					ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(func() {
						if spec.OnCopy != nil {
							action.CopyButton(action.CopySpec{
								Key:      spec.Key + "-cp",
								Label:    spec.CopyTip,
								Tooltip:  spec.CopyTip,
								Text:     func() string { return spec.Path },
								Copied:   copied,
								Size:     22,
								IconSize: 12,
								Radius:   r.Peek().RBtn,
								OnWrite:  spec.OnCopy,
							})
						}
						if spec.ExtraActions != nil {
							spec.ExtraActions()
						}
					})
				})

				ui.Show(showMeta, func() {
					ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
						StatRow(spec.Added, spec.Removed, true)
						if spec.StatusBadge != "" {
							ui.Box().Style(s.MinWidth(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
								ui.Text(spec.StatusBadge).Style(s.Font("monospace"), s.FontSize(11), s.FontWeight(600), s.TextColor(func() s.Color {
									if spec.StatusColor.IsSet() && spec.StatusColor.A > 0 {
										return spec.StatusColor
									}
									return r.Get().InkMuted
								}), s.SingleLine(true))
							})
						}
					})
				})
			})
		})

		if spec.Open && spec.Body != nil {
			spec.Body()
		}
	})
}

func splitDisplayPath(raw string) (dir, name string) {
	slash := filepath.ToSlash(strings.TrimSuffix(raw, "/"))
	idx := strings.LastIndexByte(slash, '/')
	if idx < 0 {
		return "", slash
	}
	return slash[:idx+1], slash[idx+1:]
}

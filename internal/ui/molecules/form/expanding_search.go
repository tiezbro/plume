// expanding_search.go 复刻 Arc UI（uiarc.dev/components/expanding-search）的展开式搜索原语：
// 常态为 34×34 正圆放大镜按钮，点击后以 300ms 临界阻尼弹簧向左生长为圆角输入框（圆角 17↔10px 同源变形），
// 文本遵循 80ms 延迟入场 / 80ms 先行淡出错拍微动效，聚焦展开时在正下方同宽浮现带底层滑动高亮的建议/结果面板。
package form

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	expandingSearchMorphDur  = 300 * time.Millisecond
	expandingSearchSmoothDur = 280 * time.Millisecond
	expandingSearchInDelay   = 80 * time.Millisecond
	expandingSearchInDur     = 200 * time.Millisecond
	expandingSearchOutDur    = 80 * time.Millisecond
	expandingSearchListDur   = 200 * time.Millisecond
)

var (
	expandingSearchMorphAnim  = ui.Animation{Spring: ui.SpringOptions{Duration: expandingSearchMorphDur, Bounce: 0}}
	expandingSearchSmoothAnim = ui.Animation{Spring: ui.SpringOptions{Duration: expandingSearchSmoothDur, Bounce: 0}}
	expandingSearchListSpring = ui.SpringOptions{Duration: expandingSearchListDur, Bounce: 0}
	expandingSearchListSettle = expandingSearchListSpring.SettleTime()
)

// ExpandingSearchItem 描述展开式搜索下方结果浮层中的单条建议或匹配项。
type ExpandingSearchItem struct {
	ID       string
	Title    string
	Meta     string
	Icon     *ui.SVG
	Bitmap   *ui.Bitmap
	Keywords []string
}

// ExpandingSearchSpec 配置复刻 Arc UI 的展开式搜索控件。
type ExpandingSearchSpec struct {
	Key                   string
	InputKey              string
	ClearKey              string
	Query                 *ui.Signal[string]
	Label                 func() string
	Placeholder           func() string
	ClearLabel            func() string
	SuggestionsTitle      func() string
	EmptyTitle            func() string
	EmptyHint             func() string
	Height                float32
	ExpandedWidth         float32
	MaxResults            int
	Items                 func() []ExpandingSearchItem
	Suggestions           func() []ExpandingSearchItem
	InputRef              *ui.Element
	FocusSignal           *ui.Signal[string]
	FocusTag              string
	PreserveQueryOnEscape bool // 为 true 且查询词非空时，Esc 仅失焦并收起浮层、保留查询词维持外部列表过滤态
	OnInputElement        func(ui.Element)
	OnChange              func(string)
	OnSelect              func(ExpandingSearchItem)
	OnExpandedChange      func(bool)
}

func readSearchLabel(fn func() string, fallback string) string {
	if fn != nil {
		if v := fn(); v != "" {
			return v
		}
	}
	return fallback
}

// ExpandingSearch 渲染复刻 Arc UI 的展开式搜索框。
func ExpandingSearch(spec ExpandingSearchSpec) ui.Element {
	r := theme.Reader()
	isReducedFn := theme.ReducedOf(r)

	h := spec.Height
	if h <= 0 {
		h = theme.HeightLG
	}
	collapsedW := h
	expandedW := spec.ExpandedWidth
	if expandedW <= collapsedW {
		expandedW = 256
	}
	maxResults := spec.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	querySig := spec.Query
	if querySig == nil {
		querySig = ui.NewSignal("")
	}
	labelFn := func() string { return readSearchLabel(spec.Label, readSearchLabel(spec.Placeholder, "Search")) }
	placeholderFn := func() string { return readSearchLabel(spec.Placeholder, labelFn()) }
	clearLabelFn := func() string { return readSearchLabel(spec.ClearLabel, "Clear search") }

	initExpanded := strings.TrimSpace(querySig.Peek()) != ""
	expandedSig := ui.NewSignal(initExpanded)
	focusedSig := ui.NewSignal(false)
	activeIdxSig := ui.NewSignal(-1)
	listKeyboard := false
	focusSig := spec.FocusSignal
	focusTag := spec.FocusTag
	if focusSig == nil || focusTag == "" {
		focusSig = ui.NewSignal("")
		focusTag = "input"
	}

	initW := collapsedW
	initAlpha := float32(0)
	if initExpanded {
		initW = expandedW
		initAlpha = 1
	}
	widthAnim := ui.NewAnimated(initW, expandingSearchMorphAnim)
	inputAlphaSig := ui.NewSignal(initAlpha)

	var (
		alphaRunning bool
		alphaOpening bool
		alphaElapsed time.Duration
	)
	alphaLoop := ui.OnFrame(func(f ui.Frame) bool {
		if !alphaRunning {
			return false
		}
		if ui.Untrack(isReducedFn) {
			alphaRunning = false
			if alphaOpening {
				inputAlphaSig.Set(1)
			} else {
				inputAlphaSig.Set(0)
			}
			return false
		}
		if f.Delta > 0 {
			alphaElapsed += f.Delta
		}
		if alphaOpening {
			if alphaElapsed < expandingSearchInDelay {
				inputAlphaSig.Set(0)
				return true
			}
			t := float32((alphaElapsed - expandingSearchInDelay).Seconds() / expandingSearchInDur.Seconds())
			if t >= 1 {
				alphaRunning = false
				inputAlphaSig.Set(1)
				return false
			}
			inv := float64(1 - t)
			inputAlphaSig.Set(float32(1 - math.Pow(inv, 3.6)))
			return true
		}
		t := float32(alphaElapsed.Seconds() / expandingSearchOutDur.Seconds())
		if t >= 1 {
			alphaRunning = false
			inputAlphaSig.Set(0)
			return false
		}
		inv := 1 - t
		inputAlphaSig.Set(inv * inv)
		return true
	})
	alphaLoop.Stop()
	ui.OnCleanup(func() {
		alphaRunning = false
		alphaLoop.Stop()
	})

	startTextFade := func(opening bool) {
		if ui.Untrack(isReducedFn) {
			alphaRunning = false
			alphaLoop.Stop()
			if opening {
				inputAlphaSig.Set(1)
			} else {
				inputAlphaSig.Set(0)
			}
			return
		}
		alphaOpening = opening
		alphaElapsed = 0
		alphaRunning = true
		if opening {
			inputAlphaSig.Set(0)
		}
		alphaLoop.Start()
	}

	var (
		shellEl, inputEl, triggerEl ui.Element
		pendingFocus                bool
		panelHovered                bool
	)
	ctx := ui.Current()

	setExpanded := func(want bool, focusInput, returnFocus, clearQuery bool) {
		if clearQuery && querySig.Peek() != "" {
			querySig.Set("")
			if spec.OnChange != nil {
				spec.OnChange("")
			}
		}
		was := expandedSig.Peek()
		if want == was {
			if want && focusInput && inputEl.Valid() {
				inputEl.Focus()
			}
			return
		}
		expandedSig.Set(want)
		if !want {
			pendingFocus = false
			focusedSig.Set(false)
			activeIdxSig.Set(-1)
		}
		reduced := ui.Untrack(isReducedFn)
		if want {
			if reduced {
				widthAnim.Jump(expandedW)
			} else {
				widthAnim.Animate(expandedW, expandingSearchMorphAnim)
			}
			startTextFade(true)
			if focusInput {
				pendingFocus = true
				focusedSig.Set(true)
				focusSig.Set(focusTag)
				if inputEl.Valid() {
					inputEl.Focus()
					pendingFocus = false
				} else if ctx != nil {
					ctx.Post(func() {
						if pendingFocus && expandedSig.Peek() && inputEl.Valid() {
							pendingFocus = false
							inputEl.Focus()
						}
					})
				}
			}
		} else {
			if reduced {
				widthAnim.Jump(collapsedW)
			} else {
				widthAnim.Animate(collapsedW, expandingSearchSmoothAnim)
			}
			startTextFade(false)
			if focusSig.Peek() == focusTag {
				focusSig.Set("")
			}
			if returnFocus && triggerEl.Valid() {
				triggerEl.Focus()
			}
		}
		if spec.OnExpandedChange != nil {
			spec.OnExpandedChange(want)
		}
	}

	// 响应外部搜索词变更（如切换页签带入已有查询词自动展开，清空失焦后自动收起）。
	firstQWatch := true
	ui.Watch(querySig.Get, func(q, _ string) {
		if firstQWatch {
			firstQWatch = false
			return
		}
		if strings.TrimSpace(q) != "" && !expandedSig.Peek() {
			setExpanded(true, false, false, false)
		} else if strings.TrimSpace(q) == "" && expandedSig.Peek() && !focusedSig.Peek() {
			setExpanded(false, false, false, false)
		}
	})

	// 响应外部 FocusBind 信号（如快捷键或跨页签程序化获焦）：切入目标 tag 时立即展开并聚焦输入框。
	if spec.FocusSignal != nil && spec.FocusTag != "" {
		firstFWatch := true
		ui.Watch(focusSig.Get, func(tag, _ string) {
			if firstFWatch {
				firstFWatch = false
				if tag == focusTag && !expandedSig.Peek() {
					setExpanded(true, true, false, false)
				}
				return
			}
			if tag == focusTag {
				if !expandedSig.Peek() {
					setExpanded(true, true, false, false)
				} else if inputEl.Valid() && !inputEl.Focused() {
					inputEl.Focus()
				}
			}
		})
	}

	readDisplayItems := func() (mode string, list []ExpandingSearchItem) {
		q := strings.TrimSpace(querySig.Get())
		if q == "" {
			if spec.Suggestions != nil {
				if sug := spec.Suggestions(); len(sug) > 0 {
					return "suggestions", sug
				}
			}
			return "", nil
		}
		var all []ExpandingSearchItem
		if spec.Items != nil {
			all = spec.Items()
		}
		if ranked := rankExpandingSearchItems(all, q, maxResults); len(ranked) > 0 {
			return "results", ranked
		}
		return "empty", nil
	}

	panelOpenFn := func() bool {
		if !expandedSig.Get() || !focusedSig.Get() {
			return false
		}
		// 仅在搜索框展开过半（或减动效直达终态）后再挂载固定终态宽的结果浮层，避免展开初期窄宽挤压「推荐」竖排换行。
		openP := (widthAnim.Get() - collapsedW) / max(float32(1), expandedW-collapsedW)
		if !ui.Untrack(isReducedFn) && openP < 0.55 {
			return false
		}
		mode, _ := readDisplayItems()
		return mode != ""
	}

	chooseItem := func(item ExpandingSearchItem) {
		setExpanded(false, false, true, true)
		if spec.OnSelect != nil {
			spec.OnSelect(item)
		}
	}

	shellKey := spec.Key
	if shellKey == "" {
		shellKey = "expanding-search"
	}
	inKey := spec.InputKey
	if inKey == "" {
		inKey = shellKey + "-input"
	}
	clrKey := spec.ClearKey
	if clrKey == "" {
		clrKey = shellKey + "-clear"
	}

	shell := ui.Box().Key(shellKey).Ref(&shellEl).Style(
		s.Width(widthAnim.Get), s.Height(h), s.NoShrink(true),
		s.Position(s.Relative), s.Overflow(s.Clip), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			w := widthAnim.Get()
			openP := max(float32(0), min(float32(1), (w-collapsedW)/max(float32(1), expandedW-collapsedW)))
			collapsedR := h * 0.5
			expandedR := float32(10)
			curR := collapsedR - (collapsedR-expandedR)*openP

			exp := expandedSig.Get()
			foc := focusedSig.Get()
			bg := cur.Float.MixOklab(cur.Card, cur.DarkMix)
			border := cur.Line.MixOklab(cur.Ink.Alpha(0.15), cur.DarkMix)
			shadowCol := s.RGBA(0, 0, 0, theme.Lerp(0.04, 0.22, cur.DarkMix))
			shadowAttr := s.Shadow(s.BoxShadow{Y: 1, Blur: theme.Lerp(2.5, 4, cur.DarkMix), Color: shadowCol})
			if foc {
				border = cur.Ink.Alpha(theme.Lerp(0.76, 0.72, cur.DarkMix))
				shadowAttr = s.Shadow(s.BoxShadow{Spread: 3, Color: cur.Ink.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))})
			} else if exp {
				border = cur.Line.MixOklab(cur.Ink.Alpha(0.24), cur.DarkMix)
			}
			attrs := []s.Attr{s.Radius(curR), s.Background(bg), s.BorderColor(border), shadowAttr}
			if !exp {
				attrs = append(attrs,
					s.Hover(s.Background(cur.CardHover.MixOklab(cur.Elevated.Alpha(0.65), cur.DarkMix))),
					theme.HoverAttr(cur.Animating || isReducedFn()),
				)
			}
			return s.Of(attrs...)
		}),
	)

	iconInset := (h - 14) * 0.5
	shell.Children(func() {
		ui.Show(func() bool { return !expandedSig.Get() }, func() {
			triggerEl = primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        shellKey + "-trigger",
				Label:      labelFn,
				Tooltip:    labelFn,
				Tone:       primitive.ToneBare,
				Radius:     primitive.RadiusPill,
				Width:      h - 2,
				Height:     h - 2,
				Justify:    s.Center,
				Align:      s.Center,
				PressScale: 0.97,
				OnClick:    func() { setExpanded(true, true, false, false) },
				Children:   func(_ primitive.InteractiveState) {},
			})
		})

		ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute), s.Left(iconInset-1), s.Top(iconInset-1),
			s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Icon(icons.Search).Style(
				s.Width(14), s.Height(14),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if expandedSig.Get() || focusedSig.Get() {
						return cur.Ink
					}
					return cur.InkMuted
				})),
			)
		})

		ui.Show(func() bool { return expandedSig.Get() || inputAlphaSig.Get() > 0.01 }, func() {
			ui.Row().Style(
				s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(32), s.Right(6),
				s.Align(s.Center), s.Gap(theme.Space4),
				s.Dynamic(func() s.Attr { return s.Opacity(inputAlphaSig.Get()) }),
			).Children(func() {
				ti := ui.TextInputBase(querySig).
					Placeholder(placeholderFn).
					OnChange(func() {
						v := querySig.Peek()
						if strings.TrimSpace(v) != "" {
							activeIdxSig.Set(0)
						} else {
							activeIdxSig.Set(-1)
						}
						listKeyboard = false
						if spec.OnChange != nil {
							spec.OnChange(v)
						}
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyEscape:
							if spec.PreserveQueryOnEscape && strings.TrimSpace(querySig.Peek()) != "" {
								focusedSig.Set(false)
								activeIdxSig.Set(-1)
								if focusSig.Peek() == focusTag {
									focusSig.Set("")
								}
								return true
							}
							setExpanded(false, false, true, true)
							return true
						case ui.KeyDown, ui.KeyUp:
							_, list := readDisplayItems()
							if len(list) == 0 {
								return false
							}
							listKeyboard = true
							cur := activeIdxSig.Peek()
							if k.Key == ui.KeyDown {
								if cur < 0 || cur >= len(list)-1 {
									activeIdxSig.Set(0)
								} else {
									activeIdxSig.Set(cur + 1)
								}
							} else {
								if cur <= 0 {
									activeIdxSig.Set(len(list) - 1)
								} else {
									activeIdxSig.Set(cur - 1)
								}
							}
							return true
						case ui.KeyEnter:
							_, list := readDisplayItems()
							idx := activeIdxSig.Peek()
							if idx >= 0 && idx < len(list) {
								chooseItem(list[idx])
								return true
							}
						}
						return false
					}).
					Key(inKey).
					Ref(&inputEl).
					Label(labelFn).
					Style(
						s.FontSize(theme.FontTitle), s.Grow(1), s.MinWidth(0),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.PlaceholderColor(cur.InkFaint), s.TextColor(cur.Ink))
						}),
					).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
				if spec.InputRef != nil {
					ti.Ref(spec.InputRef)
				}
				if spec.OnInputElement != nil {
					spec.OnInputElement(inputEl)
					ui.OnCleanup(func() { spec.OnInputElement(ui.Element{}) })
				}
				if pendingFocus {
					ti.AutoFocus()
				}
				ti.FocusBind(focusSig, focusTag)
				ti.OnFocus(func(f bool) {
					if !f && panelHovered {
						// 鼠标正停留在建议/结果浮层内点击结果项时，暂不因输入框失焦抢先销毁面板。
						return
					}
					focusedSig.Set(f)
					if f && !expandedSig.Peek() {
						setExpanded(true, false, false, false)
					} else if !f && expandedSig.Peek() && strings.TrimSpace(querySig.Peek()) == "" {
						setExpanded(false, false, false, false)
					}
				})
				ui.Show(func() bool { return expandedSig.Get() && querySig.Get() != "" }, func() {
					action.IconButton(action.IconSpec{
						Key:      clrKey,
						Icon:     icons.Close,
						Label:    clearLabelFn,
						Size:     20,
						IconSize: 12,
						Radius:   10,
						Tone:     action.IconToneGhost,
						OnClick: func() {
							querySig.Set("")
							activeIdxSig.Set(-1)
							if spec.OnChange != nil {
								spec.OnChange("")
							}
							if inputEl.Valid() {
								inputEl.Focus()
							}
						},
					})
				})
			})
		})
	})

	overlay.Popover(overlay.PopoverSpec{
		Key:          shellKey + "-panel",
		Open:         panelOpenFn,
		Anchor:       shellEl,
		Placement:    overlay.PlacementBottom,
		Align:        overlay.AlignEnd,
		WidthMode:    overlay.WidthFixed,
		Width:        expandedW,
		MaxWidth:     expandedW,
		MaxHeight:    292,
		HandleEscape: false,
		OnCard: func(card ui.Element) {
			card.OnHover(func(h bool) { panelHovered = h })
			ui.OnCleanup(func() { panelHovered = false })
		},
		OnClose: func() {
			panelHovered = false
			focusedSig.Set(false)
			if strings.TrimSpace(querySig.Peek()) == "" {
				setExpanded(false, false, false, false)
			}
		},
		Body: func(_ ui.Element) {
			buildExpandingSearchPanelBody(
				shellKey, r, isReducedFn,
				readDisplayItems, spec.SuggestionsTitle, spec.EmptyTitle, spec.EmptyHint,
				activeIdxSig, &listKeyboard, chooseItem,
			)
		},
	})

	return shell
}

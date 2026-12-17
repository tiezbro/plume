// render_shortcut.go 实现原生轻槽位的实时快捷键录制控件（NodeShortcut）、
// 纯图标 composer_item 圆形按钮以及 native_settings 的 Satin 左右分栏动作行（NodeRow align=between）。
package pluginsurface

import (
	"cmp"
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var surfaceIconMap = map[string]*ui.SVG{
	"camera": icons.Camera, "scissors": icons.Scissors, "folder": icons.FolderOpen,
	"pin": icons.Pin, "download": icons.Download, "eraser": icons.Eraser,
	"rotate-ccw": icons.RotateCcw, "grid": icons.LayoutGrid, "code": icons.Code2,
	"terminal": icons.Terminal, "git": icons.GitBranch, "git-fork": icons.GitFork, "settings": icons.Settings,
	"search": icons.Search, "bell": icons.Bell, "clock": icons.Clock,
	"file": icons.FileText, "globe": icons.Globe, "sparkles": icons.Sparkles,
	"wrench": icons.Wrench, "house": icons.House, "home": icons.House,
	"server": icons.Server, "images": icons.Images,
	"palette": icons.Palette, "paintbrush": icons.Paintbrush,
	"clipboard-paste": icons.ClipboardPaste, "copy": icons.Copy,
	"trash": icons.Trash2, "trash-2": icons.Trash2, "plus": icons.Plus,
	"puzzle": icons.Puzzle, "file-image": icons.FileImage, "image": icons.Image,
	"info": icons.Info, "check": icons.Check, "close": icons.Close, "x": icons.Close,
	"sun": icons.Sun, "moon": icons.Moon, "monitor": icons.Monitor,
	"sliders": icons.Sliders, "layers": icons.Layers, "upload": icons.CloudUpload,
	"chevron-right": icons.Chevron, "refresh": icons.RefreshCw,
	"bot": icons.Bot, "messages-square": icons.MessagesSquare,
	"activity": icons.Activity, "book-open": icons.BookOpen,
}

func resolveSurfaceIcon(name string) *ui.SVG {
	return cmp.Or(surfaceIconMap[strings.ToLower(strings.TrimSpace(name))], icons.Puzzle)
}

// ResolveSurfaceIcon 将声明式图标名解析为宿主共享 SVG 图标（未知名称回退为 Puzzle）。
func ResolveSurfaceIcon(name string) *ui.SVG {
	return resolveSurfaceIcon(name)
}

func isIconOnlySurface(doc uischema.Document) bool {
	return len(doc.Nodes) == 0 &&
		strings.TrimSpace(doc.Title) == "" &&
		strings.TrimSpace(doc.Badge) == "" &&
		strings.TrimSpace(doc.Icon) != ""
}

func (st *State) renderIconOnlyComposerButtonReactive(keyPrefix string, ms *mountedSurface) {
	guard := newActionPressGuard()
	actionIDFn := func() string { return ms.surfPeek().Document.ID }
	disabledFn := func() bool { return ms.surf().Document.Disabled }
	tipFn := func() string { return inlineTooltip(ms.surf()) }
	lblFn := func() string {
		surf := ms.surf()
		if lbl := strings.TrimSpace(inlineTooltip(surf)); lbl != "" {
			return lbl
		}
		return surf.Document.ID
	}
	iconMemo := ui.NewMemo(func() string {
		return strings.ToLower(strings.TrimSpace(ms.surf().Document.Icon))
	})

	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          keyPrefix + "-icon-btn",
		Label:        lblFn,
		Tooltip:      tipFn,
		Tone:         primitive.ToneSubtle,
		CustomRadius: 14,
		Width:        28,
		Height:       28,
		ShrinkZero:   true,
		Align:        s.Center,
		Justify:      s.Center,
		Disabled:     disabledFn,
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				if disabledFn() {
					return s.Opacity(0.45)
				}
				return s.Of()
			}),
		},
		OnClick: func() { guard.submitClick(ms, actionIDFn) },
		Children: func(primitive.InteractiveState) {
			ui.DynamicOn(iconMemo.Get, func(name string) {
				ui.Icon(resolveSurfaceIcon(name)).Style(s.Width(15), s.Height(15))
			})
		},
	})
	guard.attachPress(el, ms, actionIDFn)
	bindDisplayedSurface(el, ms)
}

func (st *State) renderShortcutNodeReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node) {
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeShortcut}
	errSig := ms.draft.errorSignal(fieldKey)
	var errFn func() string
	if errSig != nil {
		errFn = errSig.Get
	}
	initSurf := ms.surfPeek()
	stableKey := fmt.Sprintf("ps-hk-%s-%s-%s", surfaceKeyPrefix(initSurf), initSurf.Document.ID, initNode.ID)
	renderReactiveField(
		key+"-fld-"+initNode.ID,
		func() string { return nodeFn().Label },
		func() bool { return nodeFn().Required },
		func() string { return nodeFn().Tooltip },
		errFn,
		func() {
			st.renderShortcutControlReactive(key, stableKey, ms, initNode, nodeFn)
		},
	)
}

func (st *State) renderSettingsShortcutRowReactive(
	key, stableKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeShortcut}
	errSig := ms.draft.errorSignal(fieldKey)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }

	ui.Row().Key(key+"-hk-row-"+initNode.ID).Style(
		s.Width(s.Fill), s.Padding(13, theme.Space16), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space12),
		s.Dynamic(func() s.Attr {
			if disabledFn() {
				return s.Opacity(0.50)
			}
			return s.Of()
		}),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space2)).Children(func() {
				ui.Text(func() string { return nodeFn().Label }).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)),
				)
				ui.Show(func() bool { return nodeFn().Required }, func() {
					ui.Text("*").Style(s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(r, colorDanger)))
				})
			})
			ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return nodeTextColor(cur, nodeFn().Tone, true) })),
				)
			})
			renderInlineFieldError(errSig)
		})
		st.renderShortcutControlReactive(key, stableKey+"-hk-"+initNode.ID, ms, initNode, nodeFn)
	})
}

func (st *State) renderShortcutControlReactive(
	key, stableKey string,
	ms *mountedSurface,
	initNode uischema.Node,
	nodeFn func() uischema.Node,
) {
	r := theme.Reader()
	fieldKey := draftFieldKey{id: initNode.ID, kind: uischema.NodeShortcut}
	valSig := ms.draft.textSignal(initNode)
	disabledFn := func() bool { return ms.surf().Document.Disabled || nodeFn().Disabled }
	recording := ui.NewSignal(false)

	placeholderFn := func() string {
		if p := strings.TrimSpace(nodeFn().Placeholder); p != "" {
			return p
		}
		return "点击录制快捷键"
	}
	recordingHintFn := func() string {
		if isASCIIOnly(placeholderFn()) {
			return "Press shortcut..."
		}
		return "按下快捷键…"
	}
	clearTipFn := func() string {
		if isASCIIOnly(placeholderFn()) {
			return "Clear shortcut"
		}
		return "清除快捷键"
	}

	commitField := st.fieldChangeCommitter(ms, fieldKey, nodeFn)
	applyNext := func(next string) {
		valSig.Set(next)
		commitField()
	}

	ui.Row().Key(stableKey+"-wrap").Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:      stableKey + "-btn",
			Label:    func() string { return nodeFn().Label },
			Tone:     primitive.ToneBare,
			Radius:   primitive.RadiusBtn,
			MinWidth: 148,
			Height:   30,
			Padding:  s.Padding(0, 12),
			Align:    s.Center,
			Justify:  s.Center,
			Disabled: disabledFn,
			ExtraStyle: []s.Attr{
				s.BorderWidth(1),
				theme.HoverOf(r),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					if recording.Get() {
						return s.Of(s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
					}
					if disabledFn() {
						return s.Of(s.Background(cur.Input), s.BorderColor(cur.Line))
					}
					return s.Of(s.Background(cur.Input), s.BorderColor(cur.Line), s.Hover(s.Background(cur.CardHover)))
				}),
			},
			OnClick: func() {
				if !ui.Untrack(disabledFn) {
					recording.Set(true)
				}
			},
			Children: func(primitive.InteractiveState) {
				ui.Text(func() string {
					if recording.Get() {
						return recordingHintFn()
					}
					if v := strings.TrimSpace(valSig.Get()); v != "" {
						return formatShortcutDisplay(v, runtime.GOOS)
					}
					return placeholderFn()
				}).Style(
					s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
					s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					s.TextColor(func() s.Color {
						cur := r.Get()
						if recording.Get() {
							return cur.Accent
						}
						if strings.TrimSpace(valSig.Get()) != "" {
							return cur.Ink
						}
						return cur.InkMuted
					}),
				)
			},
		}).FocusBind(recording, true)

		btn.OnKey(func(ev ui.KeyEvent) bool {
			if !recording.Peek() || ui.Untrack(disabledFn) {
				return false
			}
			if ev.Key == ui.KeyEscape {
				recording.Set(false)
				return true
			}
			if ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete {
				recording.Set(false)
				applyNext("")
				return true
			}
			acc := recordAcceleratorFromEvent(ev)
			if acc == "" {
				return true
			}
			recording.Set(false)
			applyNext(acc)
			return true
		})

		ui.Show(func() bool { return !disabledFn() && strings.TrimSpace(valSig.Get()) != "" }, func() {
			action.Button(action.ButtonSpec{
				Key:     key + "-hk-clr-" + initNode.ID,
				Icon:    icons.Eraser,
				Tooltip: clearTipFn,
				Tone:    action.ToneOutline,
				Size:    action.SizeXS,
				OnClick: func() {
					recording.Set(false)
					applyNext("")
				},
			})
		})
	})
}

func (st *State) renderSettingsActionRowReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node) {
	r := theme.Reader()
	leftIsStack := ui.NewMemo(func() bool {
		ch := nodeFn().Children
		return len(ch) > 0 && ch[0].Kind == uischema.NodeStack
	})
	ui.Row().Key(key+"-act-row").Style(
		s.Width(s.Fill), s.Padding(13, theme.Space16), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space12),
	).Children(func() {
		ui.Show(func() bool { return len(nodeFn().Children) > 0 }, func() {
			ui.Show(leftIsStack.Get, func() {
				ui.Column().Key(key+"-act-l").Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
					forKeyedNodes(func() []uischema.Node {
						ch := nodeFn().Children
						if len(ch) == 0 {
							return nil
						}
						return ch[0].Children
					}, func(nk string, initCh uischema.Node, chFn func() uischema.Node, isFirst func() bool) {
						if initCh.Kind == uischema.NodeText {
							ui.Text(func() string { return chFn().Text }).Key(key + "-l-" + nk).Style(
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									ch := chFn()
									if isFirst() && !ch.Muted && ch.Tone == "" {
										return s.Of(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
									}
									attrs := []s.Attr{
										s.FontSize(theme.FontCaption),
										s.LineHeight(1.4),
										s.TextColor(nodeTextColor(cur, ch.Tone, true)),
									}
									if ch.Mono {
										attrs = append(attrs, s.Font("monospace"))
									}
									return s.Of(attrs...)
								}),
							)
							return
						}
						st.renderKeyedNode(key+"-l-"+nk, ms, initCh, chFn, nodeRenderMode{})
					})
				})
			}, func() {
				ui.Box().Key(key+"-act-l").Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					st.buildNodesReactive(key+"-l", ms, func() []uischema.Node {
						ch := nodeFn().Children
						if len(ch) == 0 {
							return nil
						}
						return ch[:1]
					}, nodeRenderMode{})
				})
			})
		})

		ui.Show(func() bool { return len(nodeFn().Children) > 1 }, func() {
			ui.Row().Key(key+"-act-r").Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				forKeyedNodes(func() []uischema.Node {
					ch := nodeFn().Children
					if len(ch) <= 1 {
						return nil
					}
					return ch[1:]
				}, func(nk string, initCh uischema.Node, chFn func() uischema.Node, _ func() bool) {
					st.renderSettingsRowTrailingReactive(key+"-r-"+nk, ms, initCh, chFn)
				})
			})
		})
	})
}

func keyedNodeKeys(list []keyedNode) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	for i, kn := range list {
		out[i] = kn.key
	}
	return out
}

func (st *State) renderSettingsRowTrailingReactive(key string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node) {
	switch initNode.Kind {
	case uischema.NodeButton:
		st.renderSettingsToolbarButtonReactive(key, ms, initNode, nodeFn)
	case uischema.NodeBadge:
		renderBadgeNodeReactive(key, nodeFn)
	case uischema.NodeRow:
		ui.Row().Key(key).Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
			forKeyedNodes(func() []uischema.Node { return nodeFn().Children }, func(nk string, initCh uischema.Node, chFn func() uischema.Node, _ func() bool) {
				st.renderSettingsRowTrailingReactive(key+"-"+nk, ms, initCh, chFn)
			})
		})
	default:
		st.renderKeyedNode(key, ms, initNode, nodeFn, nodeRenderMode{compact: true})
	}
}

func isASCIIOnly(str string) bool {
	for i := 0; i < len(str); i++ {
		if str[i] >= 0x80 {
			return false
		}
	}
	return str != ""
}

func formatShortcutDisplay(acc, goos string) string {
	parts := strings.Split(strings.TrimSpace(acc), "+")
	out := make([]string, 0, len(parts))
	for _, raw := range parts {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if goos == "darwin" {
			switch strings.ToLower(tok) {
			case "cmdorctrl", "cmd", "command", "meta", "super":
				out = append(out, "⌘")
			case "ctrl", "control":
				out = append(out, "⌃")
			case "alt", "option", "opt":
				out = append(out, "⌥")
			case "shift":
				out = append(out, "⇧")
			default:
				out = append(out, tok)
			}
		} else {
			if strings.EqualFold(tok, "cmdorctrl") {
				out = append(out, "Ctrl")
			} else {
				out = append(out, tok)
			}
		}
	}
	if goos == "darwin" {
		return strings.Join(out, " ")
	}
	return strings.Join(out, "+")
}

// recordAcceleratorFromEvent 将真实键盘按下事件转换为规范全局热键字符串（至少含一个修饰键，或 F1-F12 功能键）。
func recordAcceleratorFromEvent(ev ui.KeyEvent) string {
	key := ev.Physical
	if key == ui.KeyUnknown {
		key = ev.Key
	}
	keyName, isFuncKey := keyToAcceleratorName(key)
	if keyName == "" {
		return ""
	}
	var parts []string
	if ev.Mods&ui.Cmd != 0 {
		parts = append(parts, "CmdOrCtrl")
	}
	if ev.Mods&ui.Ctrl != 0 && ev.Mods&ui.Cmd == 0 {
		parts = append(parts, "Ctrl")
	}
	if ev.Mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if ev.Mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if len(parts) == 0 && !isFuncKey {
		return ""
	}
	parts = append(parts, keyName)
	return strings.Join(parts, "+")
}

func keyToAcceleratorName(k ui.Key) (string, bool) {
	if k >= ui.KeyA && k <= ui.KeyZ {
		return string(rune('A' + (k - ui.KeyA))), false
	}
	if k >= ui.Key0 && k <= ui.Key9 {
		return string(rune('0' + (k - ui.Key0))), false
	}
	if k >= ui.KeyF1 && k <= ui.KeyF12 {
		return fmt.Sprintf("F%d", int(k-ui.KeyF1)+1), true
	}
	keyNames := map[ui.Key]string{
		ui.KeySpace: "Space", ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",",
		ui.KeyPeriod: ".", ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'",
		ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: `\`,
		ui.KeyBackquote: "`", ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
	}
	return keyNames[k], false
}

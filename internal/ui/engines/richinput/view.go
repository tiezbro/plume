// view.go 提供富文本对话输入框组件入口 View 与 MyGo 1.0 Retained 高度/双向同步/链接装配。
// 本文件仅依赖 mygo/ui、mygo/ui/richtext 与 theme.Palette，零业务层耦合。
package richinput

import (
	"cmp"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/richtext"

	"plume/internal/ui/tokens/theme"
)

const (
	defaultFontSize   float32 = 14
	defaultLineHeight float32 = 20.0 / 14.0
	defaultMinLines           = 2
	defaultMaxLines           = 8
)

// Options 配置富文本输入框的视觉参数、高度约束、响应式词元/芯片/幽灵建议与交互回调。
type Options struct {
	Key               string
	Label             func() string // 可选无障碍标签读取器（nil 视为空串；随语言切换零重建更新）
	Placeholder       func() string // 可选占位文案读取器（nil 视为空串；按列宽与运行态实时切换）
	FontSize          float32
	LineHeight        float32
	CodeFont          string
	CodeFontSize      float32
	MinLines          int
	MaxLines          int
	MaxHeight         func() float32 // 可选最大高度上限读取器（nil 或 <=0 回退 MaxLines 计算值）
	PadTop            float32
	PadRight          float32
	PadBottom         float32
	PadLeft           float32
	AutoFocus         bool
	Ref               *ui.Element // 持有挂载后的底层 richtext 编辑器元素
	TokenMatcher      TokenMatcher
	TokensVersion     func() int          // 可选响应式词元版本号
	Chips             func() []InlineChip // 可选响应式内联芯片清单
	ChipsVersion      func() int          // 可选响应式芯片版本号
	OnChipClick       func(id string, rect ui.Rect)
	OnChipContextMenu func(id string, m *ui.Menu)
	OnKey             func(key ui.Key, mods ui.Modifiers) bool
	OnComposeChange   func(preedit string) // 可选 IME 预编辑文本变更回调（空串表示退出组合态）
	BuildChipCopyData func(plain, markdown string, chipIDs []string) (transfer.Data, bool)
	OnPasteImage      func() bool
	OnSubmit          func(later bool)
	Menu              func(m *ui.Menu)
	GhostSuggestion   func() string // 可选响应式幽灵建议文案
	GhostHint         func() string // 可选幽灵提示文案读取器（nil 或空白回退 "Tab"）
	OnAcceptGhost     func(suggestion string)
}

// MyGo richtext.resolve 将 Padding[1]==0 回退为默认 10px；用精确二进制极小值保留横向 padX（全宽与右滚动条槽），
// 上下留白交由外层 wrap，使裁剪盒紧贴纯文本视口、滚动时不侵入顶部圆角边框或底部留白。
const editorMinPadY float32 = 1.0 / 256.0

type richInputLayout struct {
	fontSize         float32
	lineHeight       float32
	minH             float32
	lineMaxH         float32
	initMaxH         float32
	padX             float32
	useEditorPadX    bool
	key              string
	resolvedCodeFont string
}

func resolveRichInputLayout(opts Options) richInputLayout {
	fontSize := opts.FontSize
	if fontSize <= 0 {
		fontSize = defaultFontSize
	}
	lineHeight := opts.LineHeight
	if lineHeight <= 0 {
		lineHeight = defaultLineHeight
	}
	minLines := max(1, opts.MinLines)
	if opts.MinLines <= 0 {
		minLines = defaultMinLines
	}
	maxLines := opts.MaxLines
	if maxLines <= 0 {
		maxLines = defaultMaxLines
	}
	maxLines = max(maxLines, minLines)
	lineH := fontSize * lineHeight
	minH := float32(minLines) * lineH
	lineMaxH := float32(maxLines) * lineH
	padX := min(opts.PadLeft, opts.PadRight)
	return richInputLayout{
		fontSize:         fontSize,
		lineHeight:       lineHeight,
		minH:             minH,
		lineMaxH:         lineMaxH,
		initMaxH:         ui.Untrack(func() float32 { return opts.maxHeight(minH, lineMaxH) }),
		padX:             padX,
		useEditorPadX:    padX > 0,
		key:              cmp.Or(opts.Key, "richinput"),
		resolvedCodeFont: cmp.Or(opts.CodeFont, "monospace"),
	}
}

type richInputViewCtx struct {
	c                 *ui.Context
	st                *State
	doc               *richtext.Document
	value             *ui.Signal[string]
	pal               ui.Reader[theme.Palette]
	opts              Options
	layout            richInputLayout
	myViewGen         uint64
	initPal           theme.Palette
	heightSig         *ui.Signal[float32]
	composingSig      *ui.Signal[bool]
	hoverChipRev      *ui.Signal[int]
	themeRev          *ui.Signal[int]
	wrap              ui.Element
	ed                ui.Element
	modsDown          ui.Modifiers
	modsUp            ui.Modifiers
	curMaxH           float32
	heightPostPending bool
}

func newRichInputViewCtx(c *ui.Context, st *State, value *ui.Signal[string], pal ui.Reader[theme.Palette], opts Options) *richInputViewCtx {
	layout := resolveRichInputLayout(opts)
	doc := st.EnsureDoc()
	st.ensureSignals()
	st.viewGen++
	myViewGen := st.viewGen
	st.imeGen++
	if st.Composing() || st.PreeditText() != "" {
		mountGen := st.imeGen
		c.Post(func() {
			if st.viewGen == myViewGen && st.imeGen == mountGen {
				st.setIMEPreedit("")
			}
		})
	}
	initPal := pal.Peek()
	st.renderPalette = initPal
	syncInitialRichInputState(c, st, value, opts, layout, myViewGen)

	initH := layout.minH
	if st.LastHeight >= layout.minH && st.LastHeight <= layout.initMaxH {
		initH = st.LastHeight
	} else {
		st.LastHeight = initH
	}
	st.onComposeChange = opts.OnComposeChange
	return &richInputViewCtx{
		c:            c,
		st:           st,
		doc:          doc,
		value:        value,
		pal:          pal,
		opts:         opts,
		layout:       layout,
		myViewGen:    myViewGen,
		initPal:      initPal,
		heightSig:    ui.NewSignal(initH),
		composingSig: st.composingSig,
		hoverChipRev: ui.NewSignal(0),
		themeRev:     ui.NewSignal(0),
		curMaxH:      layout.initMaxH,
	}
}

func syncInitialRichInputState(c *ui.Context, st *State, value *ui.Signal[string], opts Options, layout richInputLayout, myViewGen uint64) {
	initAvailW := st.lastAvailW
	st.rememberChipMetrics(initAvailW, layout.fontSize, layout.lineHeight)
	initChips := ui.Untrack(opts.chips)
	var pendingInitSync bool
	ui.Untrack(func() struct{} {
		if !st.initialized {
			var initVal string
			if value != nil {
				initVal = value.Peek()
			}
			st.SyncExternalWithChips(&initVal, initChips, initAvailW, layout.fontSize, layout.lineHeight)
		}
		if len(initChips) > 0 {
			var syncVal string
			if value != nil {
				syncVal = value.Peek()
			}
			if st.SyncChipsInDoc(initChips, false, initAvailW, layout.fontSize, layout.lineHeight, &syncVal) && value != nil && value.Peek() != syncVal {
				pendingInitSync = true
			}
		}
		return struct{}{}
	})
	if pendingInitSync && value != nil {
		c.Post(func() {
			if st.viewGen != myViewGen {
				return
			}
			if value.Peek() != st.LastSyncedMD {
				value.Set(st.LastSyncedMD)
			}
		})
	}
}

func (v *richInputViewCtx) currentAvailW() float32 {
	if v.wrap.Valid() {
		if wb := v.wrap.Bounds(); wb.W > 0 {
			w := max(float32(1), wb.W-v.opts.PadLeft-v.opts.PadRight)
			v.st.rememberChipMetrics(w, v.layout.fontSize, v.layout.lineHeight)
			return w
		}
	}
	return v.st.lastAvailW
}

func (v *richInputViewCtx) syncDocToValue() {
	ver := ui.Untrack(v.doc.Version)
	if ver == v.st.LastDocVersion {
		if v.value != nil && v.st.initialized && v.value.Peek() != v.st.LastSyncedMD {
			v.value.Set(v.st.LastSyncedMD)
		}
		return
	}
	v.st.pruneDrawnChips()
	md := SerializeMarkdown(ui.Untrack(v.doc.Text))
	v.st.LastSyncedMD = md
	v.st.LastDocVersion = ver
	v.st.initialized = true
	if v.value != nil && v.value.Peek() != md {
		v.value.Set(md)
	}
}

func (v *richInputViewCtx) measureTargetHeight() (float32, bool) {
	ch, ok := v.doc.ContentHeight()
	if !ok {
		return 0, false
	}
	if v.layout.useEditorPadX {
		ch -= 2 * editorMinPadY
	}
	return max(v.layout.minH, min(ch, v.curMaxH)), true
}

func (v *richInputViewCtx) syncHeightNow() {
	next, ok := v.measureTargetHeight()
	if !ok {
		return
	}
	v.st.LastHeight = next
	if math.Abs(float64(next-v.heightSig.Peek())) > 0.5 {
		v.heightSig.Set(next)
	}
}

func (v *richInputViewCtx) scheduleHeightFromDrawOver(_ *ui.Painter, _ ui.Rect) {
	next, ok := v.measureTargetHeight()
	if !ok {
		return
	}
	v.st.LastHeight = next
	if !v.heightPostPending && math.Abs(float64(next-v.heightSig.Peek())) > 0.5 {
		v.heightPostPending = true
		v.c.Post(func() {
			v.heightPostPending = false
			if v.st.viewGen != v.myViewGen {
				return
			}
			v.heightSig.Set(next)
		})
	}
}

func (v *richInputViewCtx) buildEditorOptions() richtext.EditorOptions {
	menuFn := v.opts.Menu
	if menuFn == nil {
		menuFn = func(m *ui.Menu) { m.EditItems() }
	}
	resolvedMenu := func(m *ui.Menu) {
		if v.st.contextChipID != "" && v.opts.OnChipContextMenu != nil {
			v.opts.OnChipContextMenu(v.st.contextChipID, m)
			return
		}
		menuFn(m)
	}

	var rtTheme *richtext.Theme
	if theme.IsBound() {
		rtTheme = LiveComposerTheme(v.layout.fontSize, v.layout.resolvedCodeFont, v.opts.CodeFontSize)
	} else {
		rtTheme = ComposerTheme(v.initPal, v.layout.fontSize, v.layout.resolvedCodeFont, v.opts.CodeFontSize)
	}
	if v.layout.useEditorPadX {
		rtTheme.Padding = [2]float32{v.layout.padX, editorMinPadY}
	}

	type spansVerKey struct{ tokens, chips, stChips, hover, theme int }
	var lastSpansKey spansVerKey
	spansMonVer := 0
	return richtext.EditorOptions{
		FontSize: v.layout.fontSize, LineHeight: v.layout.lineHeight,
		Theme: rtTheme, Menu: resolvedMenu,
		OnChange: func() {
			_ = TryConvertInlineLink(v.doc)
			v.syncDocToValue()
			v.syncHeightNow()
		},
		OnKey: func(k ui.Key, mods ui.Modifiers) bool {
			return handleEditorKey(v.c, v.st, v.doc, v.value, v.composingSig, v.opts, v.currentAvailW, v.layout.fontSize, v.layout.lineHeight, v.syncDocToValue, k, mods)
		},
		OnCommand: func(name string) bool {
			if (name == "copy" || name == "cut") && handleChipCopyOrCut(v.doc, v.c, name == "cut", v.opts.BuildChipCopyData) {
				v.syncDocToValue()
				return true
			}
			return name == "paste" && v.opts.OnPasteImage != nil && v.opts.OnPasteImage()
		},
		OnLink: func(url string) {
			if id, ok := strings.CutPrefix(url, chipLinkPrefix); ok {
				if v.opts.OnChipClick != nil {
					v.opts.OnChipClick(id, v.st.chipRectByID(id))
				}
				return
			}
			if (v.modsDown|v.modsUp)&ui.Cmd != 0 && isAllowedLinkURL(url) {
				v.c.OpenURL(url)
			}
		},
		Spans: func(paraIndex int, pStyle richtext.ParagraphStyle, spans []ui.Span) []ui.Span {
			return styleEditorSpans(v.c, v.doc, v.st, v.initPal, v.pal.Peek(), v.layout.resolvedCodeFont, v.opts.TokenMatcher, paraIndex, pStyle, spans)
		},
		SpansVersion: func() int {
			cur := spansVerKey{v.opts.tokensVersion(), v.opts.chipsVersion(), v.st.chipsVersion(), v.hoverChipRev.Get(), v.themeRev.Get()}
			if cur != lastSpansKey {
				lastSpansKey = cur
				spansMonVer++
			}
			return spansMonVer
		},
	}
}

func (v *richInputViewCtx) renderChildren(editorOpts richtext.EditorOptions) {
	ui.Box().Key(v.layout.key+"-clip").Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		if v.layout.useEditorPadX {
			v.ed = richtext.Editor(v.doc, editorOpts).Key(v.layout.key).Style(
				s.Radius(0), s.Background(s.Transparent), s.BorderWidth(0), s.MinHeight(0),
				s.Width(s.Fill),
				s.Height(func() s.Length { return s.Px(v.heightSig.Get() + 2*editorMinPadY) }),
			)
		} else {
			v.ed = richtext.EditorBase(v.doc, editorOpts).Key(v.layout.key).FocusRing(false).Style(
				s.Width(s.Fill),
				s.Height(func() s.Length { return s.Px(v.heightSig.Get()) }),
			)
		}
		if v.opts.Label != nil {
			v.ed.Label(v.opts.Label)
		}
		if v.opts.AutoFocus {
			v.ed.AutoFocus()
		}
		v.ed.Ref(&v.st.editorEl)
		if v.opts.Ref != nil {
			v.ed.Ref(v.opts.Ref)
		}
		// 严禁覆写 ed.OnFocus：MyGo 1.0 Element.OnFocus 为单槽覆盖，会冲掉 richtext.Editor 内置的焦点与光标闪烁回调。
		ui.Watch(v.ed.Focused, func(in, _ bool) {
			if v.st.viewGen != v.myViewGen {
				return
			}
			if !in && (v.composingSig.Peek() || v.st.PreeditText() != "") {
				v.st.setIMEPreedit("")
			}
		})
	})

	ui.Show(func() bool {
		return canShowGhostOrPlaceholder(v.doc, v.value, v.opts, v.composingSig.Get())
	}, func() {
		buildGhostSuggestionOverlay(v.layout.key, v.pal, v.opts, v.layout.fontSize, v.layout.lineHeight)
	})

	ui.Show(func() bool {
		return !v.composingSig.Get() && !canShowGhostSuggestion(v.doc, v.value, v.opts, false) &&
			v.ed.Focused() && ActiveMarkdownSyntaxHint(v.doc) != ""
	}, func() {
		buildActiveSyntaxBadge(v.layout.key, func() string { return ActiveMarkdownSyntaxHint(v.doc) }, v.pal, v.opts.PadRight, v.opts.PadBottom)
	})
}

func (v *richInputViewCtx) bindWatchers() {
	// 响应式监听主题、外部字符串、文档版本、芯片清单与容器尺寸变化。
	theme.WatchOn(v.pal, func(next, _ theme.Palette) {
		v.st.renderPalette = next
		v.themeRev.Set(v.themeRev.Peek() + 1)
	})
	if v.value != nil {
		ui.Watch(v.value.Get, func(next, _ string) {
			if next != v.st.LastSyncedMD {
				v.st.SetMarkdownWithChips(next, nil, ui.Untrack(v.opts.chips), v.currentAvailW(), v.layout.fontSize, v.layout.lineHeight)
				v.syncHeightNow()
			}
		})
	}
	type docHeightKey struct {
		ver  uint64
		maxH float32
	}
	ui.Watch(func() docHeightKey {
		return docHeightKey{ver: v.doc.Version(), maxH: v.opts.maxHeight(v.layout.minH, v.layout.lineMaxH)}
	}, func(next, _ docHeightKey) {
		v.curMaxH = next.maxH
		v.syncDocToValue()
		v.syncHeightNow()
	})
	ui.Watch(v.st.chipsVersion, func(_, _ int) {
		if v.value != nil && v.st.initialized && v.value.Peek() != v.st.LastSyncedMD {
			v.value.Set(v.st.LastSyncedMD)
		}
	})
	if v.opts.Chips != nil || v.opts.ChipsVersion != nil {
		type chipsSyncKey struct {
			ver, count, availW int
		}
		wrapSize := v.wrap.Size()
		ui.Watch(func() chipsSyncKey {
			w := int(math.Round(float64(wrapSize.Get().Width)))
			chips := v.opts.chips()
			return chipsSyncKey{ver: v.opts.chipsVersion(), count: len(chips), availW: w}
		}, func(_, _ chipsSyncKey) {
			chips := ui.Untrack(v.opts.chips)
			if len(chips) > 0 {
				var out string
				if v.value != nil {
					out = v.value.Peek()
				}
				if v.st.SyncChipsInDoc(chips, false, v.currentAvailW(), v.layout.fontSize, v.layout.lineHeight, &out) && v.value != nil && v.value.Peek() != out {
					v.value.Set(out)
				}
			}
		})
	}
	ui.OnCleanup(func() { v.st.detachView(v.c, v.myViewGen) })
}

// View 渲染自适应高度的富文本对话输入框并返回底层 richtext 编辑器元素。
func View(st *State, value *ui.Signal[string], pal ui.Reader[theme.Palette], opts Options) ui.Element {
	c := ui.Current()
	if st == nil {
		st = &State{}
	}
	if pal == nil {
		pal = theme.Reader()
	}
	v := newRichInputViewCtx(c, st, value, pal, opts)

	wrapPad := s.Padding(opts.PadTop, opts.PadRight, opts.PadBottom, opts.PadLeft)
	if v.layout.useEditorPadX {
		wrapPad = s.Padding(opts.PadTop, opts.PadRight-v.layout.padX, opts.PadBottom, opts.PadLeft-v.layout.padX)
	}
	v.wrap = ui.Box().Key(v.layout.key+"-wrap").Ref(&v.wrap).Ref(&st.wrapEl).Style(s.Width(s.Fill), wrapPad)
	wireWrapInteractions(st, v.wrap, &v.ed, v.hoverChipRev, &v.modsDown, &v.modsUp)
	v.wrap.DrawOver(v.scheduleHeightFromDrawOver)

	editorOpts := v.buildEditorOptions()
	v.wrap.Children(func() { v.renderChildren(editorOpts) })
	v.bindWatchers()
	return v.ed
}

// dialog.go 提供零业务耦合的常驻模态宿主、标准模态弹窗与确认弹窗。
// 遵循 Satin 弹窗规范：只在必须打断用户做决定时使用，主动作按钮固定在右下角最右侧。
package overlay

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// DialogActionTone 定义弹窗底部操作按钮的语义色档位。
type DialogActionTone uint8

const (
	DialogToneSecondary DialogActionTone = iota
	DialogTonePrimary
	DialogToneDanger
)

// ModalDialogSpec 描述居中模态弹窗的尺寸、遮罩与关闭回调。
type ModalDialogSpec struct {
	BackdropKey string
	DialogKey   string
	Label       func() string // 无障碍标签读取器（nil 视为空串；支持语言切换原地更新）
	Width       float32
	MinWidth    float32
	EstHeight   float32
	BlockClose  func() bool // 可选阻断关闭回调（nil 默认 false；如子浮层打开期间返回 true）
	BlockEscape func() bool // 可选阻断 Escape 关闭回调（nil 默认 false；如输入框聚焦时先退焦）
	OnEscape    func() bool // 可选 Escape 拦截回调（返回 true 表示已消费，如输入框退焦；false 则继续走默认关闭）
	OnClose     func()
	Body        func()
}

// ConfirmDialogSpec 描述标准确认弹窗（标题、可选警示图标、说明/自定义体与取消/确认按钮）。
type ConfirmDialogSpec struct {
	BackdropKey       string
	DialogKey         string
	Label             string
	Width             float32
	MinWidth          float32
	EstHeight         float32
	BlockClose        func() bool // 可选阻断关闭回调（nil 默认 false）
	Icon              *ui.SVG
	IconSize          float32
	IconColor         s.Color
	Title             string
	TitleSize         float32
	Detail            string
	DetailSize        float32
	DetailLH          float32
	Body              func()
	CancelKey         string
	CancelLabel       func() string // 可选取消按钮文案读取器（nil 或返回空串时默认 "Cancel"）
	CancelDisabled    bool
	AlternateKey      string // 可选次确认按钮（如「只撤回对话」与「连文件一起撤回」并列）
	AlternateLabel    string
	AlternateTone     DialogActionTone
	AlternateDisabled bool
	ConfirmKey        string
	ConfirmLabel      string
	ConfirmTone       DialogActionTone
	ConfirmDisabled   bool
	OnCancel          func()
	OnAlternate       func()
	OnConfirm         func()
}

// BlockBackdropPointerAttr 返回用于浮层卡片拦截指针穿透至下层暗幕（或底层交互控件）的样式属性。
// 因为 MyGo 的命中检测 hitIn 仅命中带 flagClickable / flagHovers / flagFocusable / flagTextInput / flagDragWindow 的节点，
// 普通布局容器默认对指针透明；显式设置 CursorDefault 会稳定置位 flagHovers 拦截卡片空白与静态文本的点击穿透，
// 同时不置位 flagClickable，确保不会向 RoleDialog / RoleNavigation / RoleStatus 等容器无障碍树误暴露 ActionPress。
// MyGo 的 Style 按图层叠加，后续 s.Dynamic / theme.StyleOf 仅更新颜色、圆角或阴影时不会清除 Cursor 与 flagHovers。
func BlockBackdropPointerAttr() s.Attr {
	return s.Cursor(s.CursorDefault)
}

// ModalDialog 渲染带半透明暗幕的居中模态卡片，支持暗幕按下与 Escape 关闭。
// 动效统一消费 tokens/motion（OverlayBackdrop 遮罩 + OverlayDialog 外层非裁切宿主原位微缩淡入/淡出），
// 零纵向位移与零 CPU ClipMask，整屏暗幕拦截点击穿透并实时遵循应用内三态 ReduceMotion。
func ModalDialog(spec ModalDialogSpec) {
	c := ui.Current()
	winSize := c.Size()
	minW := spec.MinWidth
	if minW <= 0 {
		minW = 300
	}
	targetW := spec.Width
	if targetW <= 0 {
		targetW = 400
	}

	pal := theme.Reader()
	backdropAttr := theme.LiveDialogBackdrop()
	surfaceAttr := theme.LiveDialogSurface()

	backdropKey := spec.BackdropKey
	if backdropKey == "" {
		backdropKey = spec.DialogKey + "-backdrop"
	}

	isCloseBlocked := func() bool {
		return spec.BlockClose != nil && spec.BlockClose()
	}
	isEscapeBlocked := func() bool {
		return spec.BlockEscape != nil && spec.BlockEscape()
	}

	ui.Overlay(func() {
		// 整屏暗幕主动消费指针按下，阻止点击/悬停/顶部标题栏拖动穿透底层窗口，并按 mousedown 立即关闭。
		// 严禁在 card 上叠写 OnPressOutside，避免点击浮在更上层的 Toast 时误关弹窗。
		suppressPress := false
		backdrop := ui.Box().Key(backdropKey).Style(
			s.Position(s.Absolute),
			s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			s.Background(func() s.Color {
				return s.RGBA(0, 0, 0, theme.Lerp(0.40, 0.50, pal.Get().DarkMix))
			}),
			backdropAttr,
		)
		backdrop.OnPress(func(down bool) {
			if !down {
				suppressPress = false
				return
			}
			if isCloseBlocked() {
				// 当次按下瞬间若存在子浮层/禁用态，锁存至松手，避免子浮层关闭后穿透关闭主弹窗。
				suppressPress = true
				return
			}
			if !suppressPress && spec.OnClose != nil {
				spec.OnClose()
			}
		})

		// 外层非裁切居中宿主承载 motion.OverlayDialog（Scale + Opacity），作为 ui.Overlay 直接子节点
		// 同时满足 enters(host)==true 与退场完整保留 card 内容，且与内层圆角裁切分离实现零 CPU ClipMask。
		host := ui.Box().Key(spec.DialogKey+"-host").Style(
			s.Position(s.Absolute),
			s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
			s.Overflow(s.Visible),
			surfaceAttr,
		).PassThrough(true)
		host.Children(func() {
			// 使用统一护盾置位 flagHovers 拦截卡片内点击穿透到暗幕，且不置位 flagClickable 以免给 RoleDialog 误暴露 ActionPress。
			card := ui.Column().Key(spec.DialogKey).Style(
				s.Width(func() s.Length {
					return s.Px(min(targetW, max(minW, winSize.Get().Width-32)))
				}),
				s.MaxHeight(func() s.Length {
					return s.Px(max(float32(200), winSize.Get().Height-32))
				}),
				s.Radius(func() float32 { return pal.Get().RDialog }),
				s.Background(func() s.Color { return pal.Get().Float }),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color { return pal.Get().LineFloat }),
				s.Overflow(s.Clip),
				BlockBackdropPointerAttr(),
				s.Dynamic(func() s.Attr { return theme.DialogShadowAttr(pal.Get().DarkMix) }),
			).Modal().Role(ui.RoleDialog)
			if spec.Label != nil {
				card.Label(spec.Label)
			} else {
				card.Label("")
			}

			// 统一在此处承接弹窗内 Escape：先交由 OnEscape 处理（如输入框退焦），未消费再按阻断条件关闭弹窗。
			card.OverlayShortcut(0, ui.KeyEscape, func() {
				if spec.OnEscape != nil && spec.OnEscape() {
					return
				}
				if !isCloseBlocked() && !isEscapeBlocked() && spec.OnClose != nil {
					spec.OnClose()
				}
			})
			if spec.Body != nil {
				card.Children(spec.Body)
			}
		})
	})
}

// ConfirmDialog 渲染标准确认弹窗，取消按钮居左、确认按钮固定居右。
func ConfirmDialog(spec ConfirmDialogSpec) {
	label := spec.Label
	if label == "" {
		label = spec.Title
	}
	titleSize := spec.TitleSize
	if titleSize <= 0 {
		titleSize = theme.FontTitle
	}
	detailSize := spec.DetailSize
	if detailSize <= 0 {
		detailSize = theme.FontControl
	}
	detailLH := spec.DetailLH
	if detailLH <= 0 {
		detailLH = 1.5
	}
	cancelLabelFn := func() string {
		if spec.CancelLabel != nil {
			if v := spec.CancelLabel(); v != "" {
				return v
			}
		}
		return "Cancel"
	}
	gap := theme.Space8
	if spec.Icon != nil || spec.Body != nil {
		gap = theme.Space12
	}

	ModalDialog(ModalDialogSpec{
		BackdropKey: spec.BackdropKey,
		DialogKey:   spec.DialogKey,
		Label:       func() string { return label },
		Width:       spec.Width,
		MinWidth:    spec.MinWidth,
		EstHeight:   spec.EstHeight,
		BlockClose:  spec.BlockClose,
		OnClose:     spec.OnCancel,
		Body: func() {
			r := theme.Reader()
			inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
			mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20, theme.Space20, 0, theme.Space20), s.Gap(gap)).Children(func() {
				if spec.Icon != nil {
					iconSize := spec.IconSize
					if iconSize <= 0 {
						iconSize = 18
					}
					iconColorFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
						if spec.IconColor.IsSet() && spec.IconColor.A > 0 {
							return spec.IconColor
						}
						return cur.Danger
					})
					rowGap := theme.Space8
					if iconSize >= 20 {
						rowGap = theme.Space10
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(rowGap), s.Align(s.Center)).Children(func() {
						ui.Icon(spec.Icon).Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(iconColorFn), s.NoShrink(true))
						ui.Text(spec.Title).Style(s.FontSize(titleSize), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol))
					})
				} else {
					ui.Text(spec.Title).Style(s.FontSize(titleSize), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol))
				}
				if spec.Detail != "" {
					ui.Text(spec.Detail).Style(s.FontSize(detailSize), s.LineHeight(detailLH), s.TextColor(mutedCol))
				}
				if spec.Body != nil {
					spec.Body()
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Justify(s.End), s.Padding(theme.Space20), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:      spec.CancelKey,
					Label:    cancelLabelFn,
					Tone:     action.ToneSecondary,
					Size:     action.SizeXL,
					Disabled: func() bool { return spec.CancelDisabled },
					OnClick:  spec.OnCancel,
				})
				if spec.AlternateLabel != "" {
					DialogActionButton(spec.AlternateKey, spec.AlternateLabel, spec.AlternateTone, spec.AlternateDisabled, spec.OnAlternate)
				}
				DialogActionButton(spec.ConfirmKey, spec.ConfirmLabel, spec.ConfirmTone, spec.ConfirmDisabled, spec.OnConfirm)
			})
		},
	})
}

func stringValueReader[L ui.StringValue](v L) func() string {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }
	case func() string:
		if x == nil {
			return func() string { return "" }
		}
		return x
	case *ui.Signal[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	case *ui.Memo[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	case *ui.Async[string]:
		if x == nil {
			return func() string { return "" }
		}
		return x.Get
	default:
		return func() string { return "" }
	}
}

// DialogActionButton 渲染弹窗底部的 34px 标准主/次/危险操作按钮，label 支持静态字符串与响应式读取器。
func DialogActionButton[L ui.StringValue](key string, label L, tone DialogActionTone, disabled bool, onClick func()) {
	btnTone := action.ToneSecondary
	switch tone {
	case DialogTonePrimary:
		btnTone = action.TonePrimary
	case DialogToneDanger:
		btnTone = action.ToneDanger
	}
	action.Button(action.ButtonSpec{
		Key:      key,
		Label:    stringValueReader(label),
		Tone:     btnTone,
		Size:     action.SizeXL,
		Disabled: func() bool { return disabled },
		OnClick:  onClick,
	})
}

const dialogHostEpsilon float32 = 0.001

// DialogHost 统一常驻模态窗的挂载、遮罩、退场效果和焦点生命周期。
// Track 由窗口宿主持有，重挂载时继续原轨迹。
type DialogHost struct {
	Track     *theme.DialogMotionTrack
	Open      func() bool
	Mounted   ui.Reader[bool]
	Animating ui.Reader[bool]
}

// DialogHostSpec 描述业务遮罩策略及设置页的不可交互预热分支。
type DialogHostSpec struct {
	BackdropKey     string
	HostKey         string
	Prewarm         bool
	OnBackdropPress func(bool)
	DrawBackdrop    func(*ui.Painter, ui.Rect, float32)
}

// BindDialogHost 将持久化动效轨迹绑定到当前窗口作用域。
func BindDialogHost(track *theme.DialogMotionTrack, open, reduced func() bool) *DialogHost {
	if track == nil {
		track = &theme.DialogMotionTrack{}
	}
	mounted, animating := bindDialogMotion(track, open, reduced)
	return &DialogHost{Track: track, Open: open, Mounted: mounted, Animating: animating}
}

// Build 在当前挂载分支创建整屏遮罩和非裁切内容宿主。
// 预热分支保持透明与可穿透，焦点门控只覆盖实际打开态。
func (d *DialogHost) Build(spec DialogHostSpec, body func()) {
	pal := theme.Reader()
	leaving := func() bool { return !d.Open() }
	ui.Overlay(func() {
		backdrop := ui.Box().Key(spec.BackdropKey).Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		).IgnoreInput(leaving).AccessHidden(leaving)
		if spec.OnBackdropPress != nil {
			backdrop.OnPress(spec.OnBackdropPress)
		}
		backdrop.Draw(func(p *ui.Painter, rect ui.Rect) {
			progress, moving, _ := d.Track.Sample(p.Now())
			if moving {
				p.RepaintNext()
			}
			if progress <= dialogHostEpsilon {
				return
			}
			if spec.DrawBackdrop != nil {
				spec.DrawBackdrop(p, rect, progress)
				return
			}
			alpha := theme.Lerp(0.40, 0.50, pal.Peek().DarkMix)
			p.Fill(rect, s.RGBA(0, 0, 0, alpha*progress), 0)
		})
		theme.RepaintOn(backdrop, pal)
		bindDialogBackdropRepaint(backdrop, d.Open, d.Animating)
		host := ui.Box().Key(spec.HostKey).Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center),
		).PassThrough(true).IgnoreInput(leaving).AccessHidden(leaving)
		if !spec.Prewarm {
			bindDialogModalGate(leaving, backdrop, host)
		}
		host.Children(body)
	})
}

// BindCard 将卡片输入、无障碍可见性和微缩淡变效果绑定到宿主。
func (d *DialogHost) BindCard(card ui.Element) {
	leaving := func() bool { return !d.Open() }
	// 独立样式层挂载 BlockBackdropPointerAttr 置位 flagHovers，确保在 Prewarm、深浅主题动态重算或无 DragWindow 标题栏下均不穿透到 backdrop.OnPress。
	card.Style(BlockBackdropPointerAttr()).IgnoreInput(leaving).AccessHidden(leaving)
	ui.Effect(func() {
		if d.Animating.Get() || !d.Open() {
			card.Effect(theme.DialogScaleFadeEffect(d.Track, theme.DialogEffectMargin))
		} else {
			card.Effect(nil)
		}
	})
}

// bindDialogMotion 将常驻模态浮层的持久化 theme.DialogMotionTrack 绑定到当前作用域，
// 每次开关边沿实时读取 reduced，并在主题重挂载时延续原轨迹进度避免已开弹窗闪隐；
// 定时器仅做非破坏性 Status 查询，首帧绘制锚定起点后自动顺延，绝不提前腰斩 animating。
func bindDialogMotion(track *theme.DialogMotionTrack, open, reduced func() bool) (mounted ui.Reader[bool], animating ui.Reader[bool]) {
	if track == nil {
		track = &theme.DialogMotionTrack{}
	}
	c := ui.Current()
	mr := motion.Reader()
	readReduced := func() bool { return reduced != nil && reduced() }
	syncTrack := func(now time.Time, nextOpen, isRed bool, prof motion.Profile) (float32, bool, time.Duration) {
		instant := isRed || prof.Reduced || prof.Instant
		return track.SyncWithSurface(now, nextOpen, instant, prof.Dialog.Enter, prof.Dialog.Exit, prof.Dialog.StartScale)
	}
	initOpen := ui.Untrack(open)
	initProf := mr.Peek()
	prog, moving, rem := syncTrack(c.Now(), initOpen, ui.Untrack(readReduced), initProf)
	initMounted := initOpen || moving || prog > dialogHostEpsilon
	mountedSig := ui.NewSignal(initMounted)
	animatingSig := ui.NewSignal(initMounted && (moving || prog < 1-dialogHostEpsilon))
	curOpen := initOpen
	var cancel func()
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stopTimer)
	var scheduleTimer func(d time.Duration)
	scheduleTimer = func(d time.Duration) {
		stopTimer()
		if d <= 0 {
			d = 16 * time.Millisecond
		}
		cancel = c.After(d, func() {
			cancel = nil
			now := c.Now()
			pNow, stillMoving, nextRem, pending := track.Status(now)
			if pending {
				if track.AwaitingFirstPaint(now) {
					scheduleTimer(32 * time.Millisecond)
					return
				}
				pNow, stillMoving, nextRem = track.Sample(now)
			}
			if stillMoving {
				scheduleTimer(nextRem)
				return
			}
			animatingSig.Set(curOpen && pNow < 1-dialogHostEpsilon)
			if !curOpen && pNow <= dialogHostEpsilon {
				mountedSig.Set(false)
			}
		})
	}
	if moving {
		scheduleTimer(rem)
	}
	type dialogWatchState struct {
		open    bool
		instant bool
	}
	firstWatch := true
	ui.Watch(func() dialogWatchState {
		prof := mr.Get()
		isOpen := open()
		return dialogWatchState{
			open:    isOpen,
			instant: ui.Untrack(readReduced) || prof.IsInstant(),
		}
	}, func(next, prev dialogWatchState) {
		if firstWatch {
			firstWatch = false
			return
		}
		curOpen = next.open
		stopTimer()
		prof := mr.Peek()
		pNow, isMoving, nextRem := syncTrack(c.Now(), next.open, next.instant, prof)
		if !next.open && !isMoving && pNow <= dialogHostEpsilon {
			mountedSig.Set(false)
			animatingSig.Set(false)
			return
		}
		mountedSig.Set(true)
		animatingSig.Set(isMoving || pNow < 1-dialogHostEpsilon)
		if isMoving {
			scheduleTimer(nextRem)
		}
	})
	return mountedSig, animatingSig
}

// bindDialogBackdropRepaint 监听常驻模态遮罩的开关与动画态变化，
// 在进入退场、半途折返或动画落定时唤醒 backdrop.Repaint()，稳态与减弱动效期间零空转。
func bindDialogBackdropRepaint(backdrop ui.Element, open func() bool, animating ui.Reader[bool]) {
	if !backdrop.Valid() || (open == nil && animating == nil) {
		return
	}
	type watchState struct{ open, animating bool }
	ui.Watch(func() watchState {
		var st watchState
		if open != nil {
			st.open = open()
		}
		if animating != nil {
			st.animating = animating.Get()
		}
		return st
	}, func(_, _ watchState) {
		if backdrop.Valid() {
			backdrop.Repaint()
		}
	})
}

// bindDialogModalGate 托管常驻模态 Overlay 的模态锁：
// 打开期保持 layerModal 拦截底层交互，进入退场（leaving=true）瞬间释放 layerModal 让底层界面立即可点；
// 仅在键盘触发关闭时借零尺寸焦点锚点保留卸载后的焦点归还，避免指针点击关闭污染 focusVisible。
func bindDialogModalGate(leaving func() bool, surfaces ...ui.Element) {
	c := ui.Current()
	ui.Box().Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).
		Hidden(leaving).PassThrough(true).IgnoreInput(true).AccessHidden(true).Modal()
	anchor := ui.Box().Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).
		Hidden(func() bool { return !leaving() }).PassThrough(true).AccessHidden(true).Focusable().FocusRing(false)
	pointerClose := false
	for _, el := range surfaces {
		if !el.Valid() {
			continue
		}
		el.ObserveInput(func(ev ui.InputEvent) {
			switch ev.Kind {
			case ui.InputPointerDown:
				pointerClose = true
			case ui.InputKeyDown:
				pointerClose = false
			}
		})
	}
	ui.Watch(leaving, func(isLeaving, prev bool) {
		if !isLeaving {
			pointerClose = false
			return
		}
		if !prev && !pointerClose {
			c.Post(func() {
				if anchor.Valid() && ui.Untrack(leaving) {
					anchor.Focus()
				}
			})
		}
	})
}

// render_modal_body.go 渲染 sidebar_footer_item 悬停浮层内容体与 modal / subDialog 原生内容体（纯 L2 零 overlay 依赖）。
package pluginsurface

import (
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildFooterPopoverBody 在宿主浮层内渲染 sidebar_footer_item 文档：
// 顶部为图标、标题与可选右侧动作链接（如「更多 >」），下方以零重建响应式渲染文档声明式节点。
func (st *State) BuildFooterPopoverBody(surf Surface, onDismiss func()) {
	ms := st.mountDirectSurface("footer-popover", surf)
	st.buildFooterPopoverBodyReactive(ms, onDismiss)
}

func (st *State) buildFooterPopoverBodyReactive(ms *mountedSurface, _ func()) {
	pal := theme.Reader()
	initSurf := ms.surfPeek()
	kp := surfaceKeyPrefix(initSurf)

	root := ui.Column().Key(kp+"-footer-pop").Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	)
	root.Children(func() {
		st.buildFooterPopoverHeader(kp, pal, ms)
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(pal, colorLine)))
		ui.Column().Key(kp+"-footer-body").Style(s.Width(s.Fill), s.Padding(10), s.Gap(10)).Children(func() {
			st.buildNodesReactive(kp, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{popover: true})
			st.buildValidationSummary(ms)
		})
	})
	bindDisplayedSurface(root, ms)
}

func (st *State) buildFooterPopoverHeader(kp string, pal ui.Reader[theme.Palette], ms *mountedSurface) {
	iconMemo := ui.NewMemo(func() string {
		doc := ms.surf().Document
		if doc.Footer != nil && doc.Footer.Icon != "" {
			return doc.Footer.Icon
		}
		return doc.Icon
	})
	titleFn := func() string {
		surf := ms.surf()
		if surf.Document.Footer != nil && strings.TrimSpace(surf.Document.Footer.PopoverTitle) != "" {
			return strings.TrimSpace(surf.Document.Footer.PopoverTitle)
		}
		if t := strings.TrimSpace(surf.Document.Title); t != "" {
			return t
		}
		return surfaceOwnerLabel(surf)
	}
	hasHeaderAct := ui.NewMemo(func() bool {
		f := ms.surf().Document.Footer
		return f != nil && f.HeaderActionLabel != "" && f.HeaderActionID != ""
	})

	ui.Row().Key(kp+"-footer-hd").Style(
		s.Width(s.Fill), s.Padding(8, 8, 8, 12), s.Align(s.Center), s.Gap(6),
	).Children(func() {
		ui.DynamicOn(iconMemo.Get, func(iconName string) {
			if iconName == "" {
				return
			}
			ui.Icon(resolveSurfaceIcon(iconName)).Style(
				s.Width(14), s.Height(14),
				s.TextColor(theme.ColorOf(pal, colorInkMuted)),
				s.NoShrink(true),
			)
		})
		ui.Text(titleFn).Style(
			s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(pal, colorInk)),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		ui.Show(hasHeaderAct, func() {
			guard := newActionPressGuard()
			actIDFn := func() string {
				if f := ms.surfPeek().Document.Footer; f != nil {
					return f.HeaderActionID
				}
				return ""
			}
			lblFn := func() string {
				if f := ms.surf().Document.Footer; f != nil {
					return f.HeaderActionLabel
				}
				return ""
			}
			btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      kp + "-footer-more",
				Label:    lblFn,
				Tone:     primitive.ToneGhost,
				Radius:   primitive.RadiusSM,
				Height:   24,
				Padding:  s.Padding(0, 6),
				Align:    s.Center,
				Justify:  s.Center,
				Disabled: func() bool { return ms.surf().Document.Disabled },
				OnClick:  func() { guard.submitClick(ms, actIDFn) },
				Children: func(primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(2)).Children(func() {
						fgDyn := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(
								s.TextColor(cur.InkMuted),
								s.GroupHover(s.TextColor(cur.Ink)),
								s.GroupPressed(s.TextColor(cur.Ink)),
							)
						})
						ui.Text(lblFn).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), fgDyn)
						ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.NoShrink(true), fgDyn)
					})
				},
			})
			guard.attachPress(btn, ms, actIDFn)
		})
	})
}

// BuildModalBody 在宿主模态弹窗卡片内渲染 modal 槽位文档的标题栏、可滚动主体区与校验反馈；
// 点击关闭按钮先派发异步 DismissActionID（绕过表单必填校验）并立即触发 onDismiss 释放 UI。
func (st *State) BuildModalBody(surf Surface, onDismiss func()) {
	ms := st.mountDirectSurface("modal-body", surf)
	st.buildModalBodyReactive(ms, onDismiss)
}

func (st *State) buildModalBodyReactive(ms *mountedSurface, onDismiss func()) {
	pal := theme.Reader()
	initSurf := ms.surfPeek()
	kp := surfaceKeyPrefix(initSurf)
	scrollSt := ui.NewScrollState()

	root := ui.Column().Key(kp+"-modal-root").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	)
	root.Children(func() {
		st.buildModalHeader(kp, pal, ms, onDismiss)
		layout.NativeScroll(kp+"-modal-scroll", scrollSt, layout.NativeScrollOptions{
			TopInset:    6,
			BottomInset: func() float32 { return 6 },
		}, func() {
			ui.Column().Key(kp+"-modal-content").Style(
				s.Width(s.Fill), s.Padding(14, 16, 24, 16), s.Gap(14),
			).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.45),
						s.TextColor(theme.ColorOf(pal, colorInkMuted)),
					)
				})
				st.buildNodesReactive(kp, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{})
				st.buildValidationSummary(ms)
			})
		})
	})
	bindDisplayedSurface(root, ms)
}

func (st *State) buildModalHeader(kp string, pal ui.Reader[theme.Palette], ms *mountedSurface, onDismiss func()) {
	iconMemo := ui.NewMemo(func() string { return ms.surf().Document.Icon })
	titleFn := func() string {
		surf := ms.surf()
		if t := strings.TrimSpace(surf.Document.Title); t != "" {
			return t
		}
		return surfaceOwnerLabel(surf)
	}
	hasHeaderActions := ui.NewMemo(func() bool {
		m := ms.surf().Document.Modal
		return m != nil && len(m.HeaderActions) > 0
	})

	header := ui.Row().Key(kp+"-modal-hd").Style(
		s.Height(48), s.NoShrink(true), s.Width(s.Fill),
		s.Align(s.Center), s.Padding(0, 10, 0, 16), s.Gap(8),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, colorLine)),
	)
	if runtime.GOOS == "darwin" {
		header.DragWindow()
	}
	header.Children(func() {
		ui.DynamicOn(iconMemo.Get, func(iconName string) {
			if iconName == "" {
				return
			}
			ui.Icon(resolveSurfaceIcon(iconName)).Style(
				s.Width(16), s.Height(16),
				s.TextColor(theme.ColorOf(pal, colorInkMuted)),
				s.NoShrink(true),
			)
		})
		ui.Text(titleFn).Style(
			s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(pal, colorInk)),
			s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
		)
		ui.Spacer()
		ui.Show(hasHeaderActions, func() {
			ui.Row().Key(kp+"-modal-hd-acts").Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				st.buildNodesReactive(kp+"-hdr", ms, func() []uischema.Node {
					if m := ms.surf().Document.Modal; m != nil {
						return m.HeaderActions
					}
					return nil
				}, nodeRenderMode{compact: true})
			})
		})
		action.IconButton(action.IconSpec{
			Key:      kp + "-modal-close",
			Icon:     icons.Close,
			Label:    func() string { return "关闭" },
			Tooltip:  func() string { return "关闭" },
			Size:     30,
			IconSize: 15,
			Tone:     action.IconToneMuted,
			OnClick: func() {
				snap := ms.displayed
				if m := ms.surfPeek().Document.Modal; m != nil && m.DismissActionID != "" {
					_ = st.SubmitDismissAction(snap, m.DismissActionID)
				}
				if onDismiss != nil {
					onDismiss()
				}
			},
		})
	})
}

// BuildSubDialogBody 在宿主二级弹窗卡片内渲染当前 modal 文档声明的 SubDialog 内容体：
// 取消按钮走独立取消通道（绕过所有必填字段预校验）并立即调用 onDismiss 释放界面，
// 确认按钮仅校验并提交 SubDialog.Nodes 作用域内的草稿字段。
func (st *State) BuildSubDialogBody(surf Surface, onDismiss func()) {
	ms := st.mountDirectSurface("subdialog-body", surf)
	st.buildSubDialogBodyReactive(ms, onDismiss)
}

func (st *State) buildSubDialogBodyReactive(ms *mountedSurface, onDismiss func()) {
	pal := theme.Reader()
	initSurf := ms.surfPeek()
	kp := surfaceKeyPrefix(initSurf)

	subFn := func() *uischema.SubDialogSpec {
		return ms.surf().Document.SubDialog
	}
	dismissNow := func() {
		snap := ms.displayed
		if sd := ms.surfPeek().Document.SubDialog; sd != nil && sd.DismissActionID != "" {
			_ = st.SubmitDismissAction(snap, sd.DismissActionID)
		}
		if onDismiss != nil {
			onDismiss()
		}
	}

	root := ui.Column().Key(kp+"-subdlg-root").Style(
		s.Width(s.Fill), s.Padding(16, 18, 16, 18), s.Gap(12),
	)
	root.Children(func() {
		ui.Row().Key(kp+"-subdlg-hd").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(func() string {
				if sd := subFn(); sd != nil {
					return sd.Title
				}
				return ""
			}).Style(
				s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(pal, colorInk)), s.Grow(1), s.MinWidth(0),
			)
			action.IconButton(action.IconSpec{
				Key:      kp + "-subdlg-close",
				Icon:     icons.Close,
				Label:    func() string { return "关闭" },
				Tooltip:  func() string { return "关闭" },
				Size:     26,
				IconSize: 13,
				Tone:     action.IconToneMuted,
				OnClick:  dismissNow,
			})
		})

		ui.Column().Key(kp+"-subdlg-nodes").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			st.buildNodesReactive(kp+"-sub", ms, func() []uischema.Node {
				if sd := subFn(); sd != nil {
					return sd.Nodes
				}
				return nil
			}, nodeRenderMode{})
		})
		st.buildValidationSummary(ms)

		st.buildSubDialogFooter(kp, ms, subFn, dismissNow)
	})
	bindDisplayedSurface(root, ms)
}

func (st *State) buildSubDialogFooter(
	kp string,
	ms *mountedSurface,
	subFn func() *uischema.SubDialogSpec,
	dismissNow func(),
) {
	cancelLabelFn := func() string {
		if sd := subFn(); sd != nil && strings.TrimSpace(sd.CancelLabel) != "" {
			return sd.CancelLabel
		}
		return "取消"
	}
	confirmLabelFn := func() string {
		if sd := subFn(); sd != nil && strings.TrimSpace(sd.ConfirmLabel) != "" {
			return sd.ConfirmLabel
		}
		return "确定"
	}
	hasSubmit := ui.NewMemo(func() bool {
		sd := subFn()
		return sd != nil && sd.SubmitActionID != ""
	})
	dangerMemo := ui.NewMemo(func() bool {
		sd := subFn()
		return sd != nil && sd.Danger
	})

	ui.Row().Key(kp+"-subdlg-foot").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0),
	).Children(func() {
		action.Button(action.ButtonSpec{
			Key:     kp + "-subdlg-cancel",
			Label:   cancelLabelFn,
			Tone:    action.ToneSecondary,
			Size:    action.SizeMD,
			OnClick: dismissNow,
		})
		ui.Show(hasSubmit, func() {
			ui.DynamicOn(dangerMemo.Get, func(danger bool) {
				tone := action.TonePrimary
				if danger {
					tone = action.ToneDanger
				}
				guard := newActionPressGuard()
				actIDFn := func() string {
					if sd := ms.surfPeek().Document.SubDialog; sd != nil {
						return sd.SubmitActionID
					}
					return ""
				}
				btn := action.Button(action.ButtonSpec{
					Key:      kp + "-subdlg-confirm",
					Label:    confirmLabelFn,
					Tone:     tone,
					Size:     action.SizeMD,
					Disabled: func() bool { return ms.surf().Document.Disabled },
					OnClick:  func() { guard.submitClick(ms, actIDFn) },
				})
				guard.attachPress(btn, ms, actIDFn)
			})
		})
	})
}

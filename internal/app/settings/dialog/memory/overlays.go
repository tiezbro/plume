// overlays.go 挂载「设置 › 个性化 › 记忆」的全部子浮层：
// 项目工作区选择 Popover、记忆文件只读查看弹窗与清空/删除指定记忆文件的二次确认弹窗。
package memory

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// BuildMemoryOverlays 挂载记忆管理页的全部响应式下拉浮层、只读查看弹窗与二次确认弹窗。
func BuildMemoryOverlays(st *State, host Host) {
	if st == nil {
		return
	}
	st.mount(host)
	ic := host.Icons.Resolve()

	overlay.PopoverHost(st.projectMenuSig.Get, overlay.PopoverHostOptions{}, func() {
		buildWorkspacePopover(st, host, ic)
	})
	ui.Show(st.previewOpenSig, func() {
		ui.DynamicOn(st.previewRev.Get, func(uint64) {
			buildReadOnlyPreviewDialog(st, host, ic)
		})
	})
	ui.Show(st.clearOpenSig, func() {
		ui.DynamicOn(st.clearRev.Get, func(uint64) {
			buildClearConfirmDialog(st, host, ic)
		})
	})
}

func buildWorkspacePopover(st *State, host Host, ic Icons) {
	wsRoot, _ := activeWorkspace(st, host)
	overlay.Popover(overlay.PopoverSpec{
		Key:       "memory-ws-popover",
		Anchor:    st.ProjectAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     300,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     locales.MemWorkspaceLabel,
		OnClose: func() {
			st.setProjectMenuOpen(false)
		},
		Body: func(ui.Element) {
			for _, raw := range host.Projects {
				pr := raw
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "memory-ws-opt-" + pr.ID,
					Title:            pr.Name,
					Subtitle:         compactDisplayPath(pr.RootPath),
					Label:            locales.MemWorkspaceLabel() + " · " + pr.Name,
					Icon:             ic.Folder,
					IconSize:         14,
					Selected:         func() bool { return pr.RootPath == wsRoot },
					ReserveCheckSlot: true,
					OnClick: func() {
						st.SelectWorkspace(pr.RootPath)
						Reload(st, host)
					},
				})
			}
		},
	})
}

func buildReadOnlyPreviewDialog(st *State, host Host, ic Icons) {
	pv := st.Preview
	if pv == nil {
		return
	}
	prompted := locales.MemLastPromptedPrefix() + formatTimestamp(pv.LastPromptedAt, locales.MemNeverPrompted())
	bodyText := strings.TrimSpace(pv.Content)
	if bodyText == "" {
		bodyText = locales.MemPreviewEmptyContent()
	}

	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "memory-preview-backdrop",
		DialogKey:   "memory-preview-dialog",
		Label:       func() string { return pv.Title },
		Width:       600,
		BlockClose:  func() bool { return st.ClearTarget != nil },
		OnClose: func() {
			st.setPreview(nil)
		},
		Body: func() {
			ui.Column().Key("memory-preview-shell").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				// 标题与只读元信息
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
						ui.Icon(ic.Eye).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted), s.NoShrink(true))
						ui.Text(pv.Title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
						if pv.Badge != "" {
							display.Badge(display.BadgeSpec{Text: func() string { return pv.Badge }, Tone: display.BadgeInfo})
						}
						display.Badge(display.BadgeSpec{
							Text: locales.MemCmdReadOnlyBadge,
							Tone: display.BadgeNeutral,
						})
					})
					ui.Text(prompted).Style(s.FontSize(theme.FontLabel), s.FontFeatures("tnum"), s.TextColor(inkFaint))
					if pv.Path != "" {
						ui.Text(pv.Path).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.SingleLine(true), s.Ellipsis("…"))
					}
				})

				// 可滚动只读内容区
				layout.NativeScroll("memory-preview-scroll", nil, layout.NativeScrollOptions{
					MinHeight:   180,
					MaxHeight:   400,
					Grow:        true,
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				}, func() {
					ui.Box().Style(
						s.Width(s.Fill), s.Padding(theme.Space12), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Text(bodyText).Style(s.Font("monospace"), s.FontSize(theme.FontSmall), s.LineHeight(1.5), s.TextColor(ink))
					})
				})

				// 底部按钮区
				ui.Row().Key("memory-preview-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					if pv.Path != "" && host.OnOpenPath != nil {
						action.Button(action.ButtonSpec{
							Key:   "memory-preview-open-file",
							Label: locales.MemPreviewOpenFile,
							Icon:  ic.ExternalLink,
							Tone:  action.ToneOutline,
							Size:  action.SizeMD,
							OnClick: func() {
								host.OnOpenPath(pv.Path)
							},
						})
					}
					ui.Spacer()
					overlay.DialogActionButton("memory-preview-close", locales.MemClose(), overlay.DialogTonePrimary, false, func() {
						st.setPreview(nil)
					})
				})
			})
		},
	})
}

func buildClearConfirmDialog(st *State, host Host, ic Icons) {
	target := st.ClearTarget
	if target == nil {
		return
	}
	confirmLabel := target.ConfirmText
	if confirmLabel == "" {
		confirmLabel = locales.MemConfirmDelete()
	}
	r := theme.Reader()
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:     "memory-clear-backdrop",
		DialogKey:       "memory-clear-confirm",
		Icon:            ic.Trash,
		IconColor:       r.Peek().Danger,
		Title:           target.Title,
		Detail:          target.Detail,
		CancelKey:       "memory-clear-cancel",
		CancelLabel:     locales.MemCancel,
		ConfirmKey:      "memory-clear-ok",
		ConfirmLabel:    confirmLabel,
		ConfirmTone:     overlay.DialogToneDanger,
		ConfirmDisabled: st.ClearBusy,
		OnCancel: func() {
			st.setClearTarget(nil)
		},
		OnConfirm: func() {
			if st.ClearBusy {
				return
			}
			_ = ExecuteClear(st, host) // 错误写入 st.ActionError 横幅。
		},
	})
}

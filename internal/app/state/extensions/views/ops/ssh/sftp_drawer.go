// sftp_drawer.go 1:1 复刻 c9e681b7 SFTP 抽屉面板（含展开收起动效、目录工具栏、文件列表、
// 原位改名、按任务 ID 定向传输进度与取消按钮、拖入上传及删除确认弹窗）。
package ssh

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildSFTPDrawer(ctrl *pageCtrl, heightFn func() float32) {
	c := ui.Current()
	r := theme.Reader()
	reducedFn := theme.ReducedOf(r)
	dragOver := ui.NewSignal(false)

	drawerHeight := func() s.Length {
		totalH := heightFn()
		h := float32(236)
		if totalH > 0 {
			h = min(float32(280), max(float32(180), totalH*0.36))
		}
		return s.Px(h)
	}

	drawer := ui.Column().Key("ssh-sftp-drawer").Style(
		s.Width(s.Fill), s.Height(drawerHeight), s.NoShrink(true),
		s.BorderWidth(1, 0, 0, 0), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.Line))
		}),
		// 使用 theme.MotionAttr(motion.CollapseSpec()) 驱动展开/收起过渡，主题渐变自动去色滞，减弱动效单帧瞬切。
		s.Dynamic(func() s.Attr {
			if reducedFn() {
				return ui.Animate(nil)
			}
			return theme.MotionAttr(motion.CollapseSpec())
		}),
	)

	drawer.OnFileDragOver(func(over bool) {
		dragOver.Set(over)
	}).OnFileDrop(func(files []string) {
		dragOver.Set(false)
		if len(files) > 0 {
			ctrl.uploadDroppedPaths(files)
		}
	})

	triggerDelete := func() {
		if ctrl.sftp.renamingPath != "" || ctrl.sftp.connID == "" {
			return
		}
		if sel, ok := ctrl.sftp.selectedEntry(); ok {
			ctrl.requestDeleteSFTPEntry(sel)
		}
	}
	drawer.OnShortcut(0, ui.KeyF2, func() {
		if ctrl.sftp.renamingPath != "" {
			return
		}
		if sel, ok := ctrl.sftp.selectedEntry(); ok {
			ctrl.beginSFTPRename(sel)
		}
	})
	drawer.OnShortcut(0, ui.KeyDelete, triggerDelete)
	drawer.OnShortcut(0, ui.KeyBackspace, triggerDelete)

	entryMapMemo := ui.NewMemo(func() *map[string]pluginapi.SSHFileEntry {
		_ = ctrl.sftp.rev.Get()
		out := make(map[string]pluginapi.SSHFileEntry, len(ctrl.sftp.entries))
		for _, ent := range ctrl.sftp.entries {
			out[ent.Path] = ent
		}
		return &out
	})
	entryPathsMemo := ui.NewMemoFunc(func() []string {
		_ = ctrl.sftp.rev.Get()
		showHidden := ctrl.sftp.showHidden
		out := make([]string, 0, len(ctrl.sftp.entries))
		for _, ent := range ctrl.sftp.entries {
			if !showHidden && strings.HasPrefix(ent.Name, ".") {
				continue
			}
			out = append(out, ent.Path)
		}
		return out
	}, slices.Equal)

	drawer.Children(func() {
		buildSFTPToolbar(ctrl, r)

		ui.Show(func() bool {
			_ = ctrl.sftp.rev.Get()
			return ctrl.sftp.creatingDir
		}, func() {
			dirSig := ui.NewSignal(ctrl.sftp.newDirDraft)
			ui.Row().Key("ssh-sftp-mkdir-row").Style(
				s.Width(s.Fill), s.Padding(theme.Space4, theme.Space10), s.Gap(theme.Space6), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(themeLineSoft(r)),
			).Children(func() {
				box, _ := form.TextField(form.TextFieldSpec{
					InputKey:    "ssh-sftp-mkdir-in",
					Value:       dirSig,
					Placeholder: locales.SshSftpNewFolderPlaceholder,
					Height:      theme.HeightXS,
					AutoFocus:   true,
					OnChange:    func(v string) { ctrl.sftp.newDirDraft = v },
					OnSubmit:    ctrl.commitSFTPMkdir,
					OnTextKey: func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							ctrl.cancelSFTPMkdir()
							return true
						}
						return false
					},
				})
				box.Style(s.Grow(1), s.MinWidth(0))
				action.Button(action.ButtonSpec{
					Key:     "ssh-sftp-mkdir-ok",
					Label:   locales.CommonCreate,
					Tone:    action.TonePrimary,
					Size:    action.SizeXS,
					OnClick: ctrl.commitSFTPMkdir,
				})
				action.IconButton(action.IconSpec{
					Key:      "ssh-sftp-mkdir-cancel",
					Icon:     icons.Close,
					Label:    func() string { return liveMessages(c).CommonCancel() },
					Size:     20,
					IconSize: 12,
					OnClick:  ctrl.cancelSFTPMkdir,
				})
			})
		})

		ui.Show(func() bool {
			_ = ctrl.sftp.rev.Get()
			return ctrl.sftp.errText != ""
		}, func() {
			ui.Text(func() string {
				_ = ctrl.sftp.rev.Get()
				return ctrl.sftp.errText
			}).Key("ssh-sftp-err").Style(
				s.FontSize(theme.FontMicro), s.Padding(theme.Space4, theme.Space10),
				s.TextColor(themeDanger(r)),
			)
		})

		ui.Show(dragOver, func() {
			ui.Row().Key("ssh-sftp-drop-banner").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.AccentDim })),
			).Children(func() {
				ui.Text(locales.SshSftpDropHint).Style(
					s.FontSize(theme.FontCaption),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
			})
		})

		// 2. 文件列表（ui.For 按路径保活，选行与原位改名零全列表重建）
		layout.NativeScroll("ssh-sftp-scroll", ensureScroll(&ctrl.sftp.scroll), layout.NativeScrollOptions{}, func() {
			ui.Column().Key("ssh-sftp-list").Style(s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space2)).Children(func() {
				ui.Show(func() bool {
					_ = ctrl.sftp.rev.Get()
					return len(ctrl.sftp.entries) == 0 && !ctrl.sftp.busy
				}, func() {
					ui.Text(locales.SshSftpEmpty).Style(
						s.FontSize(theme.FontCaption), s.Padding(theme.Space8, 0),
						s.TextColor(themeFaint(r)),
					)
				})
				ui.For(entryPathsMemo, func(ep string) string { return ep }, func(entPath string) {
					buildSFTPRow(ctrl, c, r, entPath, entryMapMemo)
				})
			})
		})

		// 3. 按任务 ID 定向的传输进度列表（支持进行中任务取消，取消后迟到进度绝不覆盖终态）
		buildSFTPTransferStrip(ctrl, r)
	})
}

func buildSFTPToolbar(ctrl *pageCtrl, r ui.Reader[theme.Palette]) {
	ui.Row().Key("ssh-sftp-bar").Style(
		s.Width(s.Fill), s.Height(34), s.NoShrink(true),
		s.Padding(0, theme.Space10), s.Gap(theme.Space6),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(themeLineSoft(r)),
	).Children(func() {
		ui.Text(locales.SshSftpTitle).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold),
			s.TextColor(themeInk(r)), s.SingleLine(true), s.NoShrink(true),
		)
		cwdReader := func() string {
			_ = ctrl.sftp.rev.Get()
			return ctrl.sftp.cwd
		}
		ui.Text(cwdReader).Key("ssh-sftp-cwd").Style(
			s.FontSize(theme.FontMicro), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			s.TextColor(themeMuted(r)),
		).TruncateStart().Tooltip(cwdReader)

		action.Button(action.ButtonSpec{
			Key:     "ssh-sftp-home",
			Label:   locales.SshSftpHome,
			Tone:    action.ToneGhost,
			Size:    action.SizeXS,
			OnClick: ctrl.goHomeSFTP,
		})
		action.Button(action.ButtonSpec{
			Key:     "ssh-sftp-up",
			Label:   locales.SshSftpUp,
			Tone:    action.ToneGhost,
			Size:    action.SizeXS,
			OnClick: ctrl.goParentSFTP,
		})
		ui.DynamicOn(func() bool {
			_ = ctrl.sftp.rev.Get()
			return ctrl.sftp.showHidden
		}, func(showHidden bool) {
			ic := icons.EyeOff
			tone := action.ToneGhost
			if showHidden {
				ic = icons.Eye
				tone = action.ToneSoft
			}
			action.Button(action.ButtonSpec{
				Key:     "ssh-sftp-hidden",
				Label:   locales.SshSftpShowHidden,
				Icon:    ic,
				Tone:    tone,
				Size:    action.SizeXS,
				OnClick: ctrl.toggleSFTPHidden,
			})
		})
		action.Button(action.ButtonSpec{
			Key:     "ssh-sftp-mkdir",
			Label:   locales.SshSftpNewFolder,
			Icon:    icons.FolderPlus,
			Tone:    action.ToneGhost,
			Size:    action.SizeXS,
			OnClick: ctrl.beginSFTPMkdir,
		})
		action.Button(action.ButtonSpec{
			Key:     "ssh-sftp-refresh",
			Label:   locales.SshSftpRefresh,
			Icon:    icons.RefreshCw,
			Tone:    action.ToneGhost,
			Size:    action.SizeXS,
			OnClick: func() { ctrl.refreshSFTPDir(ctrl.sftp.cwd) },
		})
		action.Button(action.ButtonSpec{
			Key:     "ssh-sftp-upload",
			Label:   locales.SshSftpUpload,
			Icon:    icons.CloudUpload,
			Tone:    action.ToneOutline,
			Size:    action.SizeXS,
			OnClick: ctrl.pickAndUploadSFTP,
		})
	})
}

func buildSFTPRow(
	ctrl *pageCtrl,
	c *ui.Context,
	r ui.Reader[theme.Palette],
	entPath string,
	entryMapMemo *ui.Memo[*map[string]pluginapi.SSHFileEntry],
) {
	readEnt := func() pluginapi.SSHFileEntry { return (*entryMapMemo.Get())[entPath] }
	peekEnt := func() pluginapi.SSHFileEntry { return (*entryMapMemo.Peek())[entPath] }
	initEnt := peekEnt()
	isRenaming := func() bool {
		_ = ctrl.sftp.rev.Get()
		return ctrl.sftp.renamingPath == entPath
	}

	var row ui.Element
	row = ui.Row().Key("ssh-sftp-row-"+entPath).Ref(&row).Focusable().FocusRing(false).Style(
		s.Width(s.Fill), s.Height(theme.HeightMD), s.Padding(0, theme.Space8),
		s.Gap(theme.Space8), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		s.Dynamic(func() s.Attr {
			_ = ctrl.sftp.rev.Get()
			cur := r.Get()
			if ctrl.sftp.selectedPath == entPath {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.AccentDim))
			}
			return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)))
		}),
		theme.HoverOf(r),
	)
	row.OnClick(func() {
		if row.Valid() {
			row.Focus()
		}
		ctrl.sftp.selectedPath = entPath
		ctrl.sftp.bump()
	})
	if initEnt.IsDir {
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
				ctrl.refreshSFTPDir(entPath)
			}
		})
	}

	row.Children(func() {
		ic := icons.File
		icCol := themeMuted(r)
		if initEnt.IsDir {
			ic = icons.Folder
			icCol = theme.ColorOf(r, func(cur theme.Palette) s.Color { return theme.FolderIconColor(cur.DarkMix) })
		}
		ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(icCol), s.NoShrink(true))

		ui.Show(isRenaming, func() {
			renSig := ui.NewSignal(ctrl.sftp.renameDraft)
			box, _ := form.TextField(form.TextFieldSpec{
				InputKey:  "ssh-sftp-ren-in",
				Value:     renSig,
				Height:    theme.HeightXS,
				AutoFocus: true,
				Ref:       &ctrl.sftp.renameEl,
				OnChange:  func(v string) { ctrl.sftp.renameDraft = v },
				OnSubmit:  func() { ctrl.commitSFTPRename(peekEnt()) },
				OnTextKey: func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						ctrl.cancelSFTPRename()
						return true
					}
					return false
				},
			})
			box.Style(s.Grow(1), s.MinWidth(0))
		})
		ui.Show(func() bool { return !isRenaming() }, func() {
			ui.Text(func() string { return readEnt().Name }).Style(
				s.FontSize(theme.FontSmall), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(themeInk(r)),
			)
		})
		if !initEnt.IsDir {
			ui.Text(func() string { return formatBytes(readEnt().Size) }).Style(
				s.FontSize(theme.FontMicro), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(themeFaint(r)),
			)
			action.IconButton(action.IconSpec{
				Key:      "ssh-sftp-dl-" + entPath,
				Icon:     icons.Download,
				Label:    func() string { return liveMessages(c).SshSftpDownload() },
				Size:     20,
				IconSize: 12,
				OnClick:  func() { ctrl.downloadSFTPEntry(peekEnt()) },
			})
		}
		action.IconButton(action.IconSpec{
			Key:      "ssh-sftp-ren-" + entPath,
			Icon:     icons.Pencil,
			Label:    func() string { return liveMessages(c).SshSftpRename() },
			Size:     20,
			IconSize: 11.5,
			OnClick:  func() { ctrl.beginSFTPRename(peekEnt()) },
		})
		action.IconButton(action.IconSpec{
			Key:      "ssh-sftp-del-" + entPath,
			Icon:     icons.Trash2,
			Label:    func() string { return liveMessages(c).SshSftpDelete() },
			Size:     20,
			IconSize: 11.5,
			Tone:     action.IconToneDangerHover,
			OnClick:  func() { ctrl.requestDeleteSFTPEntry(peekEnt()) },
		})
	})
}

func buildSFTPTransferStrip(ctrl *pageCtrl, r ui.Reader[theme.Palette]) {
	xferMapMemo := ui.NewMemo(func() *map[string]pluginapi.SSHTransferView {
		cid := ctrl.ws.ActiveConnectionID()
		list := ctrl.ws.TransfersSnapshot(cid)
		out := make(map[string]pluginapi.SSHTransferView, len(list))
		for _, item := range list {
			out[item.TransferID] = item
		}
		return &out
	})
	xferIDsMemo := ui.NewMemoFunc(func() []string {
		cid := ctrl.ws.ActiveConnectionID()
		list := ctrl.ws.TransfersSnapshot(cid)
		ids := make([]string, len(list))
		for i, item := range list {
			ids[i] = item.TransferID
		}
		return ids
	}, slices.Equal)

	ui.Show(func() bool { return len(xferIDsMemo.Get()) > 0 }, func() {
		ui.Column().Key("ssh-sftp-transfers").Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space10), s.Gap(theme.Space4),
			s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(themeLineSoft(r)),
		).Children(func() {
			ui.For(xferIDsMemo, func(id string) string { return id }, func(tid string) {
				readXfer := func() pluginapi.SSHTransferView { return (*xferMapMemo.Get())[tid] }
				ui.Row().Key("ssh-sftp-xf-"+tid).Style(
					s.Width(s.Fill), s.Height(24), s.Gap(theme.Space6), s.Align(s.Center),
				).Children(func() {
					dirIcon := icons.Download
					if ui.Untrack(readXfer).Direction == "upload" {
						dirIcon = icons.CloudUpload
					}
					ui.Icon(dirIcon).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(themeMuted(r)))
					ui.Text(func() string {
						x := readXfer()
						name := lastPathSegment(firstNonEmpty(x.RemotePath, x.LocalPath, x.TransferID))
						if x.State == transferStateFailed && strings.TrimSpace(x.Error) != "" {
							return fmt.Sprintf("%s · %s", name, strings.TrimSpace(x.Error))
						}
						if x.TotalBytes > 0 {
							pct := min(100, int((x.BytesDone*100)/x.TotalBytes))
							return fmt.Sprintf("%s · %s/%s (%d%%)", name, formatSignedBytes(x.BytesDone), formatSignedBytes(x.TotalBytes), pct)
						}
						return fmt.Sprintf("%s · %s", name, formatSignedBytes(x.BytesDone))
					}).Tooltip(func() string {
						x := readXfer()
						if strings.TrimSpace(x.Error) != "" {
							return strings.TrimSpace(x.Error)
						}
						return firstNonEmpty(x.RemotePath, x.LocalPath)
					}).Style(
						s.FontSize(theme.FontMicro), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							if readXfer().State == transferStateFailed {
								return cur.Danger
							}
							return cur.Ink
						})),
					)
					ui.DynamicOn(func() string { return readXfer().State }, func(st string) {
						labelFn, tone := transferStateBadge(st)
						display.Badge(display.BadgeSpec{
							Key:  "ssh-sftp-xf-st-" + tid,
							Text: labelFn,
							Tone: tone,
						})
					})
					ui.Show(func() bool {
						st := readXfer().State
						return st == transferStatePending || st == transferStateRunning
					}, func() {
						action.Button(action.ButtonSpec{
							Key:     "ssh-sftp-xf-cancel-" + tid,
							Label:   locales.CommonCancel,
							Icon:    icons.Close,
							Tone:    action.ToneDangerOutline,
							Size:    action.SizeXS,
							OnClick: func() { ctrl.cancelSFTPTransfer(tid) },
						})
					})
				})
			})
		})
	})
}

func transferStateBadge(st string) (func() string, display.BadgeTone) {
	switch st {
	case transferStateCompleted:
		return locales.NotifyStatusDone, display.BadgeSuccess
	case transferStateFailed:
		return locales.ToolStatusFailed, display.BadgeDanger
	case transferStateCancelled:
		return locales.ToolStatusCanceled, display.BadgeWarning
	case transferStateRunning:
		return locales.NotifyStatusRunning, display.BadgeInfo
	default:
		return locales.CommonLoading, display.BadgeInfo
	}
}

func lastPathSegment(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	if trimmed == "" {
		return raw
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

func buildSFTPDeleteModal(ctrl *pageCtrl) {
	c := ui.Current()
	type deleteKey struct {
		connID string
		path   string
		isDir  bool
		loc    string
	}
	ui.DynamicOn(func() deleteKey {
		_ = ctrl.sftp.rev.Get()
		p := ctrl.sftp.pendingDelete
		if p == nil || p.connID != ctrl.sftp.connID {
			return deleteKey{}
		}
		loc := "zh-Hans"
		if c != nil {
			loc = c.Locale()
		}
		return deleteKey{
			connID: p.connID,
			path:   p.entry.Path,
			isDir:  p.entry.IsDir,
			loc:    loc,
		}
	}, func(k deleteKey) {
		if k.path == "" {
			return
		}
		lm := locales.In(k.loc)
		target := pendingSFTPDelete{
			connID: k.connID,
			entry:  pluginapi.SSHFileEntry{Path: k.path, IsDir: k.isDir},
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:    "ssh-sftp-delete-dialog",
			Width:        420,
			Title:        lm.SshSftpDelete(),
			Detail:       k.path,
			CancelKey:    "ssh-sftp-delete-cancel",
			CancelLabel:  func() string { return lm.CommonCancel() },
			ConfirmKey:   "ssh-sftp-delete-confirm",
			ConfirmLabel: lm.SshSftpDelete(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel: func() {
				ctrl.sftp.pendingDelete = nil
				ctrl.sftp.bump()
			},
			OnConfirm: func() {
				ctrl.confirmDeleteSFTPEntry(target)
			},
		})
	})
}

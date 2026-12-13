// sftp_drawer.go 实现 SFTP 抽屉面板 UI（工具栏、取消按钮、文件列表、原位改名、快捷键与拖入上传）。
package ssh

import (
	"path"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) buildSFTPDrawer(m locales.Messages, totalH float32) {
	drawerH := float32(236)
	if totalH > 0 {
		drawerH = min(float32(280), max(float32(180), totalH*0.36))
	}
	c := ui.Current()
	r := theme.Reader()
	dragOver := ui.NewSignal(false)

	drawer := ui.Column().Key("ssh-sftp-drawer").Style(
		s.Width(s.Fill), s.Height(drawerH), s.NoShrink(true),
		s.BorderWidth(1, 0, 0, 0), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.Line))
		}),
	)

	// 支持从本地文件系统直接拖入文件上传（覆盖远端同名文件，拒绝文件夹与非常规文件）。
	drawer.OnFileDragOver(func(over bool) {
		dragOver.Set(over)
	}).OnFileDrop(func(files []string) {
		dragOver.Set(false)
		if len(files) > 0 {
			p.uploadLocalPathsAsync(files)
		}
	})

	// F2 触发选中条目原位改名；Delete / Backspace 删除选中文件或空目录。
	triggerDelete := func() {
		if p.sftpState.renamingPath != "" || p.sftpState.client == nil {
			return
		}
		if sel, ok := p.selectedSFTPEntry(); ok {
			p.sftpState.pendingDelete = &pendingSFTPDelete{
				sessionID: p.sftpState.sessionID,
				client:    p.sftpState.client,
				entry:     sel,
			}
			p.notifyModals()
		}
	}
	drawer.OnShortcut(0, ui.KeyF2, func() {
		if p.sftpState.renamingPath != "" {
			return
		}
		if sel, ok := p.selectedSFTPEntry(); ok {
			p.sftpState.renamingPath = sel.Path
			p.sftpState.renameDraft = sel.Name
			p.notifySFTP()
		}
	})
	drawer.OnShortcut(0, ui.KeyDelete, triggerDelete)
	drawer.OnShortcut(0, ui.KeyBackspace, triggerDelete)

	entryMapMemo := ui.NewMemo(func() *map[string]domain.SFTPEntry {
		_ = p.watchSFTP()
		out := make(map[string]domain.SFTPEntry, len(p.sftpState.entries))
		for _, ent := range p.sftpState.entries {
			out[ent.Path] = ent
		}
		return &out
	})
	entryPathsMemo := ui.NewMemoFunc(func() []string {
		_ = p.watchSFTP()
		out := make([]string, len(p.sftpState.entries))
		for i, ent := range p.sftpState.entries {
			out[i] = ent.Path
		}
		return out
	}, slices.Equal)

	drawer.Children(func() {
		// 1. 顶部工具栏
		ui.Row().Key("ssh-sftp-bar").Style(
			s.Width(s.Fill), s.Height(34), s.NoShrink(true),
			s.Padding(0, theme.Space10), s.Gap(theme.Space6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(func() string { return liveMessages(c, m).SshSftpTitle() }).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true), s.NoShrink(true),
			)
			cwdReader := func() string {
				_ = p.watchSFTP()
				return p.sftpState.cwd
			}
			ui.Text(cwdReader).Style(
				s.FontSize(theme.FontMicro), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			).TruncateStart().Tooltip(cwdReader)
			action.Button(action.ButtonSpec{
				Key:     "ssh-sftp-home",
				Label:   func() string { return liveMessages(c, m).SshSftpHome() },
				Tone:    action.ToneGhost,
				Size:    action.SizeXS,
				OnClick: func() { p.openSFTPForActiveTab() },
			})
			action.Button(action.ButtonSpec{
				Key:   "ssh-sftp-up",
				Label: func() string { return liveMessages(c, m).SshSftpUp() },
				Tone:  action.ToneGhost,
				Size:  action.SizeXS,
				OnClick: func() {
					if p.sftpState.cwd != "" && p.sftpState.cwd != "/" {
						p.refreshSFTPDir(path.Dir(p.sftpState.cwd))
					}
				},
			})
			action.Button(action.ButtonSpec{
				Key:     "ssh-sftp-refresh",
				Label:   func() string { return liveMessages(c, m).SshSftpRefresh() },
				Icon:    icons.RefreshCw,
				Tone:    action.ToneGhost,
				Size:    action.SizeXS,
				OnClick: func() { p.refreshSFTPDir(p.sftpState.cwd) },
			})
			action.Button(action.ButtonSpec{
				Key:     "ssh-sftp-upload",
				Label:   func() string { return liveMessages(c, m).SshSftpUpload() },
				Icon:    icons.CloudUpload,
				Tone:    action.ToneOutline,
				Size:    action.SizeXS,
				OnClick: func() { p.pickAndUploadSFTP(peekMessages(c, m)) },
			})
			ui.Show(func() bool {
				_ = p.watchSFTP()
				return p.sftpState.transferring && p.sftpState.opCancel != nil
			}, func() {
				action.Button(action.ButtonSpec{
					Key:     "ssh-sftp-cancel",
					Label:   func() string { return liveMessages(c, m).CommonCancel() },
					Icon:    icons.Close,
					Tone:    action.ToneDangerOutline,
					Size:    action.SizeXS,
					OnClick: func() { p.cancelSFTPOperation() },
				})
			})
		})

		ui.Show(func() bool {
			_ = p.watchSFTP()
			return p.sftpState.errText != ""
		}, func() {
			ui.Text(func() string {
				_ = p.watchSFTP()
				return p.sftpState.errText
			}).Style(
				s.FontSize(theme.FontMicro), s.Padding(theme.Space4, theme.Space10),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		})

		ui.Show(dragOver, func() {
			ui.Row().Key("ssh-sftp-drop-banner").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.AccentDim })),
			).Children(func() {
				ui.Text(func() string { return liveMessages(c, m).SshSftpDropHint() }).Style(
					s.FontSize(theme.FontCaption),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
			})
		})

		// 2. 文件列表（ui.For 按路径保活，选行与改名零全列表重建）
		layout.NativeScroll("ssh-sftp-scroll", kit.EnsureScroll(&p.sftpScroll), layout.NativeScrollOptions{}, func() {
			ui.Column().Key("ssh-sftp-list").Style(s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space2)).Children(func() {
				ui.Show(func() bool {
					_ = p.watchSFTP()
					return len(p.sftpState.entries) == 0 && !p.sftpState.busy
				}, func() {
					ui.Text(func() string { return liveMessages(c, m).SshSftpEmpty() }).Style(
						s.FontSize(theme.FontCaption), s.Padding(theme.Space8, 0),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})
				ui.For(entryPathsMemo, func(ep string) string { return ep }, func(entPath string) {
					p.buildSFTPRow(m, entPath, entryMapMemo)
				})
			})
		})
	})
}

func (p *Plugin) buildSFTPRow(m locales.Messages, entPath string, entryMapMemo *ui.Memo[*map[string]domain.SFTPEntry]) {
	c := ui.Current()
	r := theme.Reader()
	readEnt := func() domain.SFTPEntry { return (*entryMapMemo.Get())[entPath] }
	peekEnt := func() domain.SFTPEntry { return (*entryMapMemo.Peek())[entPath] }
	initEnt := peekEnt()
	isRenaming := func() bool {
		_ = p.watchSFTP()
		return p.sftpState.renamingPath == entPath
	}

	row := ui.Row().Key("ssh-sftp-row-"+entPath).Style(
		s.Width(s.Fill), s.Height(theme.HeightMD), s.Padding(0, theme.Space8),
		s.Gap(theme.Space8), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		s.Dynamic(func() s.Attr {
			_ = p.watchSFTP()
			cur := r.Get()
			if p.sftpState.selectedPath == entPath {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.AccentDim))
			}
			return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)))
		}),
		theme.HoverOf(r),
	)
	row.OnClick(func() {
		p.sftpState.selectedPath = entPath
		p.notifySFTP()
	})
	if initEnt.IsDir {
		row.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
				p.refreshSFTPDir(entPath)
			}
		})
	}

	row.Children(func() {
		ic := icons.File
		icCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
		if initEnt.IsDir {
			ic = icons.Folder
			icCol = theme.ColorOf(r, func(cur theme.Palette) s.Color { return theme.FolderIconColor(cur.DarkMix) })
		}
		ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(icCol), s.NoShrink(true))
		ui.Show(isRenaming, func() {
			renSig := ui.NewSignal(p.sftpState.renameDraft)
			box, _ := form.TextField(form.TextFieldSpec{
				InputKey:  "ssh-sftp-ren-in",
				Value:     renSig,
				Height:    theme.HeightXS,
				AutoFocus: true,
				Ref:       &p.sftpState.renameEl,
				OnChange:  func(v string) { p.sftpState.renameDraft = v },
				OnSubmit:  func() { p.commitSFTPRename(peekEnt()) },
				OnTextKey: func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						p.sftpState.renamingPath = ""
						p.notifySFTP()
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
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			)
		})
		if !initEnt.IsDir {
			ui.Text(func() string { return formatBytes(readEnt().Size) }).Style(
				s.FontSize(theme.FontMicro), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
			action.IconButton(action.IconSpec{
				Key:      "ssh-sftp-dl-" + entPath,
				Icon:     icons.Download,
				Label:    func() string { return liveMessages(c, m).SshSftpDownload() },
				Size:     20,
				IconSize: 12,
				OnClick:  func() { p.downloadSFTPEntryAsync(peekEnt()) },
			})
		}
		action.IconButton(action.IconSpec{
			Key:      "ssh-sftp-ren-" + entPath,
			Icon:     icons.Pencil,
			Label:    func() string { return liveMessages(c, m).SshSftpRename() },
			Size:     20,
			IconSize: 11.5,
			OnClick: func() {
				ent := peekEnt()
				p.sftpState.renamingPath = ent.Path
				p.sftpState.renameDraft = ent.Name
				p.notifySFTP()
			},
		})
		action.IconButton(action.IconSpec{
			Key:      "ssh-sftp-del-" + entPath,
			Icon:     icons.Trash2,
			Label:    func() string { return liveMessages(c, m).SshSftpDelete() },
			Size:     20,
			IconSize: 11.5,
			Tone:     action.IconToneDangerHover,
			OnClick: func() {
				if p.sftpState.client != nil {
					p.sftpState.pendingDelete = &pendingSFTPDelete{
						sessionID: p.sftpState.sessionID,
						client:    p.sftpState.client,
						entry:     peekEnt(),
					}
					p.notifyModals()
				}
			},
		})
	})
}

func (p *Plugin) buildSFTPDeleteModal(m locales.Messages) {
	pending := p.sftpState.pendingDelete
	if pending == nil {
		return
	}
	// 若期间连接切换或断开，立刻失效弹窗防止跨主机误删同名路径。
	if pending.client == nil || p.sftpState.sessionID != pending.sessionID || p.sftpState.client != pending.client {
		p.sftpState.pendingDelete = nil
		return
	}
	c := ui.Current()
	target := *pending
	render := func(lm locales.Messages) {
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:    "ssh-sftp-delete-dialog",
			Width:        420,
			Title:        lm.SshSftpDelete(),
			Detail:       target.entry.Path,
			CancelKey:    "ssh-sftp-delete-cancel",
			CancelLabel:  func() string { return lm.CommonCancel() },
			ConfirmKey:   "ssh-sftp-delete-confirm",
			ConfirmLabel: lm.SshSftpDelete(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel: func() {
				p.sftpState.pendingDelete = nil
				p.notifyModals()
			},
			OnConfirm: func() {
				p.sftpState.pendingDelete = nil
				p.notifyModals()
				p.deleteSFTPEntryAsync(target.sessionID, target.client, target.entry)
			},
		})
	}
	if c != nil {
		ui.DynamicOn(c.Locale, func(loc string) { render(locales.In(loc)) })
		return
	}
	render(m)
}

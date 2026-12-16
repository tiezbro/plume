// host_form_modal.go 实现 SSH 新建与编辑主机模态表单弹窗、删除二次确认弹窗及收藏/删除 RPC，
// 1:1 复刻 c9e681b7 单密码框并严格执行密码零回显与成功/取消/卸载即时清零。
package ssh

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type hostModalMountKey struct {
	open      bool
	editingID string
	groupHint string
}

type deleteConfirmKey struct {
	hostID   string
	deleting bool
	loc      string
}

func (st *sidebarState) connectOrFocusHost(hostID string, forceNew bool) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || st.disposed {
		return
	}
	if !forceNew {
		if connID, focused := st.ws.SelectHostOrFocusConnection(hid); focused {
			callRPC(st.view, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
				ActionID:     actionFocusSession,
				ConnectionID: connID,
				HostID:       hid,
			}, nil)
			return
		}
	}
	// 主舞台已挂载在同一工作区时，由 BuildPage 统一发起 connect RPC，避免双端重复建连。
	if st.ws.pageMounted {
		st.ws.RequestConnectHost(hid, forceNew)
		return
	}
	st.ws.SetSelectedHostID(hid)
	callRPC(st.view, pluginapi.TerminalSessionRPCConnect, pluginapi.SSHConnectRequest{
		HostID: hid,
		Cols:   100,
		Rows:   30,
	}, func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		if err != nil {
			st.ws.ReportError(err.Error())
			return
		}
		var resp pluginapi.SSHConnectResponse
		if !decodeJSON(raw, &resp) {
			return
		}
		if resp.HostKeyUnknown {
			st.ws.SetPendingTofu(&pluginapi.SSHTrustHostKeyRequest{
				HostID:      hid,
				Addr:        resp.Addr,
				KeyType:     resp.KeyType,
				Fingerprint: resp.Fingerprint,
			})
			return
		}
		if resp.Session.ConnectionID != "" {
			st.ws.UpsertSession(resp.Session)
			st.ws.SetActiveConnection(resp.Session.ConnectionID)
		}
	})
}

func (st *sidebarState) openContextMenu(hostID string, pt ui.Point) {
	if strings.TrimSpace(hostID) == "" || st.disposed {
		return
	}
	st.ws.SetSelectedHostID(hostID)
	st.ctxMenuSig.Set(hostContextMenu{HostID: hostID, Point: pt})
}

func (st *sidebarState) closeContextMenu() {
	if st.ctxMenuSig.Peek().HostID != "" {
		st.ctxMenuSig.Set(hostContextMenu{})
	}
}

func (st *sidebarState) navigateVisibleHosts(snap *sidebarHostsSnap, delta int) bool {
	if snap == nil || len(snap.Visible) == 0 || delta == 0 {
		return false
	}
	idx := slices.Index(snap.Visible, st.ws.selectedHostID)
	nextIdx := 0
	if idx < 0 {
		if delta < 0 {
			nextIdx = len(snap.Visible) - 1
		}
	} else {
		nextIdx = max(0, min(len(snap.Visible)-1, idx+delta))
	}
	st.ws.SetSelectedHostID(snap.Visible[nextIdx])
	return true
}

func (st *sidebarState) connectSelectedHost(snap *sidebarHostsSnap) bool {
	if snap == nil || len(snap.Visible) == 0 {
		return false
	}
	target := st.ws.selectedHostID
	if !slices.Contains(snap.Visible, target) {
		target = snap.Visible[0]
	}
	st.connectOrFocusHost(target, false)
	return true
}

func (st *sidebarState) handleListKey(snap *sidebarHostsSnap, ev ui.KeyEvent) bool {
	if ev.Mods != 0 {
		return false
	}
	switch ev.Key {
	case ui.KeyDown:
		return st.navigateVisibleHosts(snap, 1)
	case ui.KeyUp:
		return st.navigateVisibleHosts(snap, -1)
	case ui.KeyEnter:
		return st.connectSelectedHost(snap)
	default:
		return false
	}
}

func (st *sidebarState) toggleFavorite(hostID string) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || st.disposed {
		return
	}
	callRPC(st.view, pluginapi.TerminalSessionRPCToggleFavorite, pluginapi.SSHHostFavoriteRequest{
		HostID: hid,
	}, func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		if err != nil {
			st.ws.ReportError(err.Error())
			return
		}
		var updated pluginapi.SSHHostView
		if decodeJSON(raw, &updated) && updated.ID != "" {
			st.ws.ApplyHostSaved(updated)
		}
	})
}

func (st *sidebarState) requestDeleteHost(host pluginapi.SSHHostView) {
	if strings.TrimSpace(host.ID) == "" || st.disposed {
		return
	}
	st.closeContextMenu()
	st.deleteTarget = host
	st.deleteErrSig.Set("")
	st.deletingSig.Set(false)
	st.deleteTargetIDSig.Set(host.ID)
}

func (st *sidebarState) closeDeleteConfirm() {
	st.deleteTarget = pluginapi.SSHHostView{}
	st.deletingSig.Set(false)
	st.deleteErrSig.Set("")
	if st.deleteTargetIDSig.Peek() != "" {
		st.deleteTargetIDSig.Set("")
	}
}

// buildHostFormModalHost 监听工作区主机表单开关并按表单实例身份挂载独立模态弹窗。
// 每次关闭、切换目标主机或卸载侧栏都会触发内层 ui.OnCleanup 立即清零密码/私钥信号。
func buildHostFormModalHost(st *sidebarState) {
	ui.DynamicOn(func() hostModalMountKey {
		req := st.ws.HostForm()
		return hostModalMountKey{
			open:      req.Open,
			editingID: req.EditingID,
			groupHint: req.GroupHint,
		}
	}, func(mk hostModalMountKey) {
		if !mk.open {
			return
		}
		buildHostFormModal(st, st.ws.hostForm)
	})
}

func buildHostFormModal(st *sidebarState, req hostFormRequest) {
	c := st.ctx
	r := theme.Reader()
	kp := st.keyPrefix

	isEdit := strings.TrimSpace(req.EditingID) != ""
	initPort := "22"
	initGroup := req.GroupHint
	initAuth := sshAuthAuto
	var initName, initAddr, initUser, initKeyPath, initProxyJump, initTags, initNotes string
	initFav := false
	if isEdit {
		initName = req.Initial.Name
		initGroup = req.Initial.Group
		initAddr = req.Initial.Address
		if req.Initial.Port > 0 {
			initPort = strconv.Itoa(req.Initial.Port)
		}
		initUser = req.Initial.User
		initAuth = normalizeFormAuthType(req.Initial.AuthType)
		initKeyPath = req.Initial.KeyPath
		initProxyJump = req.Initial.ProxyJump
		initTags = strings.Join(req.Initial.Tags, ", ")
		initNotes = req.Initial.Notes
		initFav = req.Initial.Favorite
	}

	nameSig := ui.NewSignal(initName)
	addrSig := ui.NewSignal(initAddr)
	portSig := ui.NewSignal(initPort)
	userSig := ui.NewSignal(initUser)
	authSig := ui.NewSignal(initAuth)
	// 密码与密钥口令仅短暂驻留于局部安全信号，编辑已有主机永远初始化为空串（严禁回显旧密文）。
	secretSig := ui.NewSignal("")
	keyPathSig := ui.NewSignal(initKeyPath)
	passphraseSig := ui.NewSignal("")
	proxyJumpSig := ui.NewSignal(initProxyJump)
	groupSig := ui.NewSignal(initGroup)
	tagsSig := ui.NewSignal(initTags)
	notesSig := ui.NewSignal(initNotes)
	errSig := ui.NewSignal("")
	savingSig := ui.NewSignal(false)
	testingSig := ui.NewSignal(false)
	testMsgSig := ui.NewSignal("")
	testOKSig := ui.NewSignal(false)
	if st.onFormSecretSignal != nil {
		st.onFormSecretSignal(secretSig)
	}

	wipeSecret := func() {
		if secretSig.Peek() != "" {
			secretSig.Set("")
		}
		if passphraseSig.Peek() != "" {
			passphraseSig.Set("")
		}
	}
	// 卸载、切换目标或侧栏销毁时强制清零内存中的秘密信号，防止敏感文本残留。
	ui.OnCleanup(wipeSecret)

	closeFn := func() {
		if savingSig.Peek() || testingSig.Peek() {
			return
		}
		wipeSecret()
		st.ws.CloseHostForm()
	}

	titleFn := func() string {
		m := sidebarMessages(c)
		if isEdit {
			return m.SshHostEditTitle()
		}
		return m.SshHostNewTitle()
	}

	var onSave func()
	addField := func(key string, sig *ui.Signal[string], labelFn, placeholderFn func() string) ui.Element {
		box, _ := form.TextField(form.TextFieldSpec{
			InputKey:    kp + key,
			Value:       sig,
			Label:       labelFn,
			Placeholder: placeholderFn,
			OnSubmit:    func() { onSave() },
		})
		return box
	}

	onSave = func() {
		if savingSig.Peek() || st.disposed {
			return
		}
		m := peekSidebarMessages(c)
		name := strings.TrimSpace(nameSig.Peek())
		addr := strings.TrimSpace(addrSig.Peek())
		user := strings.TrimSpace(userSig.Peek())
		authType := normalizeFormAuthType(authSig.Peek())
		port, err := strconv.Atoi(strings.TrimSpace(portSig.Peek()))
		if err != nil || port < 1 || port > 65535 {
			errSig.Set(fmt.Sprintf("%s: 1-65535", m.SshHostFieldPort()))
			return
		}
		if name == "" {
			errSig.Set(m.PromptPresetErrNameEmpty())
			return
		}
		secret := secretSig.Peek()
		needPwd := authType == sshAuthPassword && !isEdit && secret == ""
		if addr == "" || user == "" || needPwd {
			errSig.Set(formatMissingHostFieldsError(m, addr == "", user == "", needPwd))
			return
		}
		errSig.Set("")
		savingSig.Set(true)

		saveReq := pluginapi.SSHHostSaveRequest{
			ID:         req.EditingID,
			Name:       name,
			Group:      strings.TrimSpace(groupSig.Peek()),
			Address:    addr,
			Port:       port,
			User:       user,
			AuthType:   authType,
			Password:   secret,
			KeyPath:    strings.TrimSpace(keyPathSig.Peek()),
			Passphrase: passphraseSig.Peek(),
			ProxyJump:  strings.TrimSpace(proxyJumpSig.Peek()),
			Tags:       normalizeHostTags(tagsSig.Peek()),
			Favorite:   initFav,
			Notes:      strings.TrimSpace(notesSig.Peek()),
		}
		callRPC(st.view, pluginapi.TerminalSessionRPCSaveHost, saveReq, func(raw json.RawMessage, callErr error) {
			if st.disposed {
				wipeSecret()
				return
			}
			savingSig.Set(false)
			if callErr != nil {
				errSig.Set(callErr.Error())
				return
			}
			var saved pluginapi.SSHHostView
			if decodeJSON(raw, &saved) && saved.ID != "" {
				st.ws.ApplyHostSaved(saved)
				st.ws.SetSelectedHostID(saved.ID)
			}
			wipeSecret()
			st.ws.CloseHostForm()
		})
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: kp + "ssh-host-form-dialog",
		Label:     titleFn,
		Width:     480,
		BlockClose: func() bool {
			return savingSig.Get() || testingSig.Get() || st.deleteTargetIDSig.Get() != ""
		},
		OnClose: closeFn,
		Body: func() {
			ui.Column().Key(kp+"ssh-host-form-body").Style(
				s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space8),
			).Children(func() {
				ui.Text(titleFn).Style(
					s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				nameLbl := func() string { return sidebarMessages(c).SshHostFieldName() }
				addField("ssh-f-name", nameSig, nameLbl, nameLbl)
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
					addField(
						"ssh-f-addr", addrSig,
						func() string { return sidebarMessages(c).SshHostFieldAddress() },
						func() string { return "10.0.0.10" },
					).Style(s.Grow(3), s.MinWidth(0))
					addField(
						"ssh-f-port", portSig,
						func() string { return sidebarMessages(c).SshHostFieldPort() },
						func() string { return "22" },
					).Style(s.Grow(1), s.MinWidth(68))
				})
				addField(
					"ssh-f-user", userSig,
					func() string { return sidebarMessages(c).SshHostFieldUser() },
					func() string { return "root" },
				)

				buildAuthTypeSelector(kp, c, authSig)

				ui.Show(func() bool {
					at := authSig.Get()
					return at == sshAuthAuto || at == sshAuthPassword
				}, func() {
					pwdLabelFn := func() string { return sidebarMessages(c).SshHostFieldPassword() }
					pwdPlaceholderFn := func() string {
						if isEdit {
							return sidebarMessages(c).SshHostPasswordKeepHint()
						}
						return sidebarMessages(c).SshHostFieldPassword()
					}
					buildSecretTextField(kp+"ssh-f-pwd", c, secretSig, pwdLabelFn, pwdPlaceholderFn, onSave)
				})

				ui.Show(func() bool {
					at := authSig.Get()
					return at == sshAuthAuto || at == sshAuthKey
				}, func() {
					keyLbl := func() string { return sidebarMessages(c).SshHostFieldKeyPath() }
					addField("ssh-f-keypath", keyPathSig, keyLbl, keyLbl)
					passLbl := func() string { return sidebarMessages(c).SshHostFieldPassphrase() }
					buildSecretTextField(kp+"ssh-f-passphrase", c, passphraseSig, passLbl, passLbl, onSave)
				})

				jumpLbl := func() string { return sidebarMessages(c).SshHostFieldProxyJump() }
				addField("ssh-f-proxyjump", proxyJumpSig, jumpLbl, jumpLbl)

				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
					grpLbl := func() string { return sidebarMessages(c).SshHostFieldGroup() }
					addField("ssh-f-group", groupSig, grpLbl, grpLbl).Style(s.Grow(1), s.MinWidth(0))
					addField(
						"ssh-f-tags", tagsSig,
						func() string { return sidebarMessages(c).SshHostFieldTags() },
						func() string { return "web, prod" },
					).Style(s.Grow(1), s.MinWidth(0))
				})
				notesLbl := func() string { return sidebarMessages(c).SshHostFieldNotes() }
				addField("ssh-f-notes", notesSig, notesLbl, notesLbl)

				ui.Show(func() bool { return testMsgSig.Get() != "" }, func() {
					ui.Text(testMsgSig).Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							if testOKSig.Get() {
								return cur.Ok
							}
							if testingSig.Get() {
								return cur.InkMuted
							}
							return cur.Danger
						})),
					)
				})

				ui.Show(func() bool { return errSig.Get() != "" }, func() {
					ui.Text(errSig).Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
				})

				ui.Row().Style(
					s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Padding(theme.Space6, 0, 0, 0),
				).Children(func() {
					if isEdit {
						overlay.DialogActionButton(
							kp+"ssh-host-del",
							func() string { return sidebarMessages(c).SshHostDelete() },
							overlay.DialogToneDanger,
							false,
							func() { st.requestDeleteHost(req.Initial) },
						)
					}
					action.Button(action.ButtonSpec{
						Key:      kp + "ssh-host-test",
						Label:    func() string { return sidebarMessages(c).SshHostTestConnection() },
						Icon:     icons.Plug,
						Tone:     action.ToneOutline,
						Size:     action.SizeMD,
						Disabled: func() bool { return savingSig.Get() || testingSig.Get() },
						OnClick: func() {
							st.runHostFormTest(
								req.EditingID, addrSig.Peek(), portSig.Peek(), userSig.Peek(), authSig.Peek(),
								secretSig.Peek(), keyPathSig.Peek(), passphraseSig.Peek(), proxyJumpSig.Peek(),
								testingSig, testMsgSig, testOKSig, errSig,
							)
						},
					})
					ui.Box().Style(s.Grow(1))
					overlay.DialogActionButton(
						kp+"ssh-host-cancel",
						func() string { return sidebarMessages(c).CommonCancel() },
						overlay.DialogToneSecondary,
						false,
						closeFn,
					)
					action.Button(action.ButtonSpec{
						Key:      kp + "ssh-host-save",
						Label:    func() string { return sidebarMessages(c).SshHostSave() },
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: savingSig.Get,
						OnClick:  onSave,
					})
				})
			})
		},
	})
}

func buildDeleteConfirmModal(st *sidebarState) {
	c := st.ctx
	r := theme.Reader()
	kp := st.keyPrefix
	ui.DynamicOn(func() deleteConfirmKey {
		hostID := st.deleteTargetIDSig.Get()
		if hostID == "" {
			return deleteConfirmKey{}
		}
		return deleteConfirmKey{
			hostID:   hostID,
			deleting: st.deletingSig.Get(),
			loc:      sidebarLocale(c),
		}
	}, func(dk deleteConfirmKey) {
		if dk.hostID == "" {
			return
		}
		target := st.deleteTarget
		m := locales.In(dk.loc)
		title := m.SshHostDelete()
		detail := formatDeleteHostDetail(m, target)
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:       kp + "ssh-host-delete-confirm",
			Label:           title,
			Icon:            icons.Trash2,
			Title:           title,
			Detail:          detail,
			CancelKey:       kp + "ssh-host-del-cancel",
			CancelLabel:     func() string { return m.CommonCancel() },
			CancelDisabled:  dk.deleting,
			ConfirmKey:      kp + "ssh-host-del-confirm",
			ConfirmLabel:    m.SshHostDelete(),
			ConfirmTone:     overlay.DialogToneDanger,
			ConfirmDisabled: dk.deleting,
			Body: func() {
				ui.Show(func() bool { return st.deleteErrSig.Get() != "" }, func() {
					ui.Text(st.deleteErrSig).Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
				})
			},
			OnCancel: func() {
				if !st.deletingSig.Peek() {
					st.closeDeleteConfirm()
				}
			},
			OnConfirm: func() {
				if st.deletingSig.Peek() || st.disposed {
					return
				}
				st.deletingSig.Set(true)
				st.deleteErrSig.Set("")
				delID := target.ID
				callRPC(st.view, pluginapi.TerminalSessionRPCRemoveHost, pluginapi.SSHHostRemoveRequest{
					HostID: delID,
				}, func(_ json.RawMessage, err error) {
					if st.disposed {
						return
					}
					if err != nil {
						st.deletingSig.Set(false)
						st.deleteErrSig.Set(err.Error())
						st.ws.ReportError(err.Error())
						return
					}
					st.ws.ApplyHostRemoved(delID)
					if st.ws.hostForm.Open && st.ws.hostForm.EditingID == delID {
						st.ws.CloseHostForm()
					}
					st.closeDeleteConfirm()
				})
			},
		})
	})
}

func normalizeHostTags(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		t := strings.TrimSpace(part)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func formatMissingHostFieldsError(m locales.Messages, missAddr, missUser, missPwd bool) string {
	var fields []string
	if missAddr {
		fields = append(fields, m.SshHostFieldAddress())
	}
	if missUser {
		fields = append(fields, m.SshHostFieldUser())
	}
	if missPwd {
		fields = append(fields, m.SshHostFieldPassword())
	}
	return strings.Join(fields, " / ")
}

func formatDeleteHostDetail(m locales.Messages, host pluginapi.SSHHostView) string {
	target := fmt.Sprintf("%s (%s@%s)", host.Name, host.User, formatEndpoint(host.Address, host.Port))
	return m.SkinStudioRemoveTitle(target)
}

// host_form_auth.go 提供主机表单的认证方式切换、可切换显隐的密码/口令框、私钥与跳板机字段及实时测试连接。
package ssh

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	sshAuthAuto     = "auto"
	sshAuthPassword = "password"
	sshAuthKey      = "key"
	sshAuthAgent    = "agent"

	actionTestHost          = "test_host"
	actionImportLocalConfig = "import_local_config"
	actionSFTPMkdir         = "sftp_mkdir"
)

func normalizeFormAuthType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case sshAuthPassword:
		return sshAuthPassword
	case sshAuthKey:
		return sshAuthKey
	case sshAuthAgent:
		return sshAuthAgent
	default:
		return sshAuthAuto
	}
}

func buildAuthTypeSelector(kp string, c *ui.Context, authSig *ui.Signal[string]) {
	options := []struct {
		id    string
		label func(locales.Messages) string
	}{
		{sshAuthAuto, func(m locales.Messages) string { return m.SshHostAuthAuto() }},
		{sshAuthPassword, func(m locales.Messages) string { return m.SshHostAuthPassword() }},
		{sshAuthKey, func(m locales.Messages) string { return m.SshHostAuthKey() }},
		{sshAuthAgent, func(m locales.Messages) string { return m.SshHostAuthAgent() }},
	}
	ui.Row().Key(kp+"ssh-f-auth-row").Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
		for _, opt := range options {
			id := opt.id
			lblFn := opt.label
			ui.DynamicOn(func() bool { return authSig.Get() == id }, func(active bool) {
				tone := action.ToneOutline
				if active {
					tone = action.TonePrimary
				}
				action.Button(action.ButtonSpec{
					Key:     kp + "ssh-f-auth-" + id,
					Label:   func() string { return lblFn(sidebarMessages(c)) },
					Tone:    tone,
					Size:    action.SizeXS,
					OnClick: func() { authSig.Set(id) },
				})
			})
		}
	})
}

// buildSecretTextField 渲染带显隐眼睛图标切换的秘密输入框（默认强制掩码，编辑已有主机绝不回显旧密文）。
func buildSecretTextField(
	inputKey string,
	c *ui.Context,
	val *ui.Signal[string],
	labelFn, placeholderFn func() string,
	onSubmit func(),
) {
	r := theme.Reader()
	revealSig := ui.NewSignal(false)
	ui.OnCleanup(func() {
		if revealSig.Peek() {
			revealSig.Set(false)
		}
	})
	ui.Row().Key(inputKey+"-box").Style(
		s.Width(s.Fill), s.Height(theme.HeightDefault), s.Padding(0, theme.Space8), s.Gap(theme.Space6),
		s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
			)
		}),
		theme.HoverWithOf(r, motion.FieldFocusSpec()),
	).Children(func() {
		ui.DynamicOn(revealSig.Get, func(revealed bool) {
			ti := ui.TextInputBase(val).Placeholder(placeholderFn).Password(!revealed)
			if onSubmit != nil {
				ti = ti.OnSubmit(onSubmit)
			}
			ti.Key(inputKey).Label(labelFn).Style(
				s.FontSize(theme.FontControl), s.Grow(1), s.MinWidth(0),
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			).ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		})
		ui.DynamicOn(revealSig.Get, func(revealed bool) {
			ic := icons.Eye
			tip := func() string { return sidebarMessages(c).SshHostShowPassword() }
			if revealed {
				ic = icons.EyeOff
				tip = func() string { return sidebarMessages(c).SshHostHidePassword() }
			}
			action.IconButton(action.IconSpec{
				Key:      inputKey + "-eye",
				Icon:     ic,
				Label:    tip,
				Tooltip:  tip,
				Size:     22,
				IconSize: 13,
				OnClick:  func() { revealSig.Set(!revealSig.Peek()) },
			})
		})
	})
}

func (st *sidebarState) runHostFormTest(
	editingID, addr, portStr, user, authType, pwd, keyPath, passphrase, proxyJump string,
	testingSig *ui.Signal[bool],
	testMsgSig *ui.Signal[string],
	testOKSig *ui.Signal[bool],
	errSig *ui.Signal[string],
) {
	if testingSig.Peek() || st.disposed {
		return
	}
	m := peekSidebarMessages(st.ctx)
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port < 1 || port > 65535 {
		errSig.Set(fmt.Sprintf("%s: 1-65535", m.SshHostFieldPort()))
		return
	}
	if strings.TrimSpace(addr) == "" || strings.TrimSpace(user) == "" {
		errSig.Set(formatMissingHostFieldsError(m, strings.TrimSpace(addr) == "", strings.TrimSpace(user) == "", false))
		return
	}
	errSig.Set("")
	testOKSig.Set(false)
	testMsgSig.Set(m.SshHostTesting())
	testingSig.Set(true)

	payload, _ := json.Marshal(pluginapi.SSHTestHostRequest{
		HostID:     strings.TrimSpace(editingID),
		Address:    strings.TrimSpace(addr),
		Port:       port,
		User:       strings.TrimSpace(user),
		AuthType:   normalizeFormAuthType(authType),
		Password:   pwd,
		KeyPath:    strings.TrimSpace(keyPath),
		Passphrase: passphrase,
		ProxyJump:  strings.TrimSpace(proxyJump),
	})
	callRPC(st.view, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: actionTestHost,
		HostID:   strings.TrimSpace(editingID),
		Text:     string(payload),
	}, func(raw json.RawMessage, rpcErr error) {
		if st.disposed {
			return
		}
		testingSig.Set(false)
		if rpcErr != nil {
			testOKSig.Set(false)
			testMsgSig.Set(rpcErr.Error())
			return
		}
		var actResp pluginapi.TerminalSessionActionResponse
		if !decodeJSON(raw, &actResp) {
			return
		}
		var res pluginapi.SSHTestHostResponse
		if decodeJSON([]byte(actResp.DraftText), &res) {
			if res.OK {
				testOKSig.Set(true)
				testMsgSig.Set(peekSidebarMessages(st.ctx).SshHostTestSuccess(fmt.Sprintf("%d", res.LatencyMs)))
				return
			}
			testOKSig.Set(false)
			testMsgSig.Set(firstNonEmpty(res.Message, actResp.Message))
			return
		}
		testOKSig.Set(actResp.OK)
		testMsgSig.Set(actResp.Message)
	})
}

func (st *sidebarState) importLocalSSHConfig() {
	if st.disposed || st.importingConfigSig.Peek() {
		return
	}
	isEn := st.ctx != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.ctx.Locale())), "en")
	if st.view.Call == nil {
		msg := "SSH 服务尚未就绪，请稍后重试"
		if isEn {
			msg = "SSH service is not ready yet"
		}
		st.ws.ReportError(msg)
		return
	}
	st.importingConfigSig.Set(true)
	callRPC(st.view, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: actionImportLocalConfig,
	}, func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.importingConfigSig.Set(false)
		if err != nil {
			st.ws.ReportError(err.Error())
			return
		}
		var resp pluginapi.TerminalSessionActionResponse
		if !decodeJSON(raw, &resp) {
			msg := "导入 ~/.ssh/config 返回结果异常"
			if isEn {
				msg = "Invalid response while importing ~/.ssh/config"
			}
			st.ws.ReportError(msg)
			return
		}
		if !resp.OK {
			fallback := "导入 ~/.ssh/config 失败"
			if isEn {
				fallback = "Failed to import ~/.ssh/config"
			}
			st.ws.ReportError(firstNonEmpty(resp.Message, fallback))
			return
		}
		if resp.Refresh {
			st.loadState()
		}
		if msg := strings.TrimSpace(resp.Message); msg != "" {
			st.ws.NotifyToast(msg, false)
		}
	})
}

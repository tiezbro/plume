// accounts_page.go 实现 V16「设置 › 代码托管」原生视图 BuildAccounts：
// 1:1 还原 c9e681b7 账户列表、零回显令牌徽标、启停开关、编辑/删除入口及引导空态。
package pullrequests

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildAccounts 渲染「设置 › 代码托管」原生账户管理视图（V16，无宿主 Deps 依赖）。
// 覆盖账户列表、添加/编辑弹窗、平台与 BaseURL 配置、连接验证保存、启停开关与删除确认，
// 凭据零回显并在关闭、取消、保存成功或视图卸载时立即清空内存秘密草稿。
func BuildAccounts(v pluginsurface.View) {
	BuildAccountsWithDeps(v, AccountsDeps{})
}

// BuildAccountsWithDeps 渲染「设置 › 代码托管」原生账户管理视图，并注入受控企业实例验证域名临时放行钩子。
func BuildAccountsWithDeps(v pluginsurface.View, deps AccountsDeps) {
	c := ui.Current()
	r := theme.Reader()
	st := newAccountsViewState(v)
	st.deps = deps

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, _ json.RawMessage) {
			if st.disposed {
				return
			}
			t := strings.TrimSpace(topic)
			if t == acctEventChanged || t == acctEventAccountsSync {
				st.loadAccounts()
			}
		})
	}
	ui.OnCleanup(func() {
		st.dispose()
		if unsub != nil {
			unsub()
		}
	})

	// 延后到构建体之外拉取权威账号列表，防止同步测试替身在构建期写信号触发 OwnedWrites。
	if c != nil {
		c.Post(func() {
			if !st.disposed {
				st.loadAccounts()
			}
		})
	}

	snapMemo := ui.NewMemo(func() *[]acctAccountView {
		_ = st.revSig.Get()
		cp := append([]acctAccountView(nil), st.accounts...)
		return &cp
	})
	idsMemo := ui.NewMemoFunc(func() []string {
		list := *snapMemo.Get()
		ids := make([]string, len(list))
		for i, a := range list {
			ids[i] = a.ID
		}
		return ids
	}, slices.Equal)
	lookupAcct := func(id string) (acctAccountView, bool) {
		for _, a := range *snapMemo.Get() {
			if a.ID == id {
				return a, true
			}
		}
		return acctAccountView{}, false
	}

	ui.Column().Key("pr-settings-body").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		ui.DynamicOn(st.errSig.Get, func(errMsg string) {
			if errMsg == "" {
				return
			}
			feedback.Banner(feedback.BannerSpec{
				Key:   "pr-settings-err",
				Tone:  feedback.BannerDanger,
				Icon:  icons.CircleAlert,
				Title: func() string { return errMsg },
			})
		})

		// 顶部操作栏：添加账号按钮 + 前往拉取请求页（有账号时展示）。
		ui.Row().Key("pr-settings-top-actions").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:     "pr-settings-add-btn",
				Label:   acctLocFn(locales.Messages.PrSettingsAddAccount),
				Icon:    icons.Plus,
				Tone:    action.TonePrimary,
				Size:    action.SizeMD,
				OnClick: func() { st.openAccountEditor(nil) },
			})
			ui.Show(func() bool { return len(idsMemo.Get()) > 0 }, func() {
				action.Button(action.ButtonSpec{
					Key:     "pr-settings-open-page-btn",
					Label:   acctLocFn(locales.Messages.PrCmdOpenTitle),
					Icon:    icons.GitPullRequestArrow,
					Tone:    action.ToneOutline,
					Size:    action.SizeMD,
					OnClick: st.openPullRequestsPage,
				})
			})
			ui.Spacer()
		})

		ui.Show(func() bool { return len(idsMemo.Get()) == 0 }, func() {
			display.Card(display.CardSpec{Key: "pr-settings-empty-card"}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(acctLocFn(locales.Messages.PrSettingsNoAccounts)).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.5),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
				})
			})
		})

		ui.Show(func() bool { return len(idsMemo.Get()) > 0 }, func() {
			ui.Column().Key("pr-settings-acct-list").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
				ui.For(idsMemo, func(id string) string { return id }, func(acctID string) {
					st.buildAccountCard(r, acctID, lookupAcct)
				})
			})
		})
	})

	st.buildAccountOverlays(r)
}

func (st *accountsViewState) buildAccountCard(
	r ui.Reader[theme.Palette],
	acctID string,
	lookup func(string) (acctAccountView, bool),
) {
	var initAcct acctAccountView
	found := ui.Untrack(func() bool {
		var ok bool
		initAcct, ok = lookup(acctID)
		return ok
	})
	if !found {
		return
	}
	readAcct := func() acctAccountView {
		if cur, ok := lookup(acctID); ok {
			return cur
		}
		return initAcct
	}

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	enabledSig := ui.NewSignal(initAcct.Enabled)
	firstSync := true
	ui.Watch(func() bool { return readAcct().Enabled }, func(next, _ bool) {
		// 因为 ui.Watch 挂载首帧同步触发一次，所以首帧跳过以避免在构建期触发多余写信号。
		if firstSync {
			firstSync = false
			return
		}
		if enabledSig.Peek() != next {
			enabledSig.Set(next)
		}
	})

	display.Card(display.CardSpec{Key: "pr-acct-card-" + acctID}, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space12), s.Align(s.Center)).Children(func() {
			acctBuildInitialAvatar(r, func() string { return readAcct().Username }, 32)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
					ui.Text(func() string { return readAcct().displayTitle() }).Style(
						s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true),
					)
					display.Badge(display.BadgeSpec{
						Key:  "pr-acct-plat-" + acctID,
						Text: func() string { return acctPlatformMetaFor(readAcct().Platform).DisplayName },
						Tone: display.BadgeNeutral,
					})
					ui.Show(func() bool { return readAcct().HasToken }, func() {
						display.Badge(display.BadgeSpec{
							Key:  "pr-acct-tok-ok-" + acctID,
							Text: acctLocFn(locales.Messages.PrSettingsTokenSaved),
							Tone: display.BadgeSuccess,
							Dot:  true,
						})
					}, func() {
						display.Badge(display.BadgeSpec{
							Key:  "pr-acct-tok-miss-" + acctID,
							Text: acctLocFn(locales.Messages.PrSettingsTokenMissing),
							Tone: display.BadgeWarning,
							Dot:  true,
						})
					})
				})
				ui.Text(func() string { return readAcct().subtitle() }).Style(
					s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.SingleLine(true),
				)
			})

			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				form.Switch("pr-acct-sw-"+acctID, func() string { return readAcct().displayTitle() }, enabledSig, func(next bool) {
					st.setAccountEnabled(acctID, next, enabledSig)
				})
				action.IconButton(action.IconSpec{
					Key:        "pr-acct-edit-" + acctID,
					Icon:       icons.Pencil,
					Label:      acctLocFn(locales.Messages.PrSettingsEditAccount),
					Tooltip:    acctLocFn(locales.Messages.PrSettingsEditAccount),
					Size:       28,
					IconSize:   14,
					ShrinkZero: true,
					OnClick: func() {
						if cur, ok := st.findAccount(acctID); ok {
							cp := cur
							st.openAccountEditor(&cp)
						}
					},
				})
				action.IconButton(action.IconSpec{
					Key:        "pr-acct-del-" + acctID,
					Icon:       icons.Trash2,
					Label:      acctLocFn(locales.Messages.PrSettingsDeleteBtn),
					Tooltip:    acctLocFn(locales.Messages.PrSettingsDeleteBtn),
					Size:       28,
					IconSize:   14,
					Tone:       action.IconToneGhost,
					ShrinkZero: true,
					OnClick: func() {
						if cur, ok := st.findAccount(acctID); ok {
							cp := cur
							st.deleteTarget = &cp
							st.bumpOverlay()
						}
					},
				})
			})
		})
	})
}

func acctBuildInitialAvatar(r ui.Reader[theme.Palette], nameFn func() string, size float32) {
	initialFn := func() string {
		if nameFn != nil {
			if trimmed := strings.TrimSpace(nameFn()); trimmed != "" {
				rn, _ := utf8.DecodeRuneInString(trimmed)
				return strings.ToUpper(string(rn))
			}
		}
		return "?"
	}
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Card })),
	).Children(func() {
		ui.Text(initialFn).Style(
			s.FontSize(max(float32(9), size*0.54)), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
	})
}

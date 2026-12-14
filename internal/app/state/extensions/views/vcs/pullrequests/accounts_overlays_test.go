// accounts_overlays_test.go 无头测试 V16 秘密草稿即时清零（取消/关闭/卸载）、飞行期 Escape 保护、
// 明暗主题与双语热切，以及安全建令牌 URL 归一化逻辑。
package pullrequests

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestAccountsSecretDraftClearedOnCancelCloseAndUnmount(t *testing.T) {
	const secretInFlight = "ghp_secret_must_wipe_on_unmount_777"
	var pendingSaveDone func(json.RawMessage, error)

	h := &acctMockHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case acctRPCList:
			done(acctMustJSON(t, acctListResp{}), nil)
		case acctRPCSave:
			pendingSaveDone = done
		}
	}

	mounted := ui.NewSignal(true)
	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.pull-requests",
		SlotID:    "settings",
		SurfaceID: "plume.pull-requests:settings",
		MountSeq:  3,
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true

	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			ui.Show(mounted.Get, func() {
				BuildAccounts(view)
			})
		})
	}, 840, 680)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")

	// 1. 输入秘密后点取消再重开弹窗：密码输入框必须彻底归空。
	if err := tester.Click(m.PrSettingsAddAccount()); err != nil {
		t.Fatalf("打开添加弹窗失败：%v", err)
	}
	tester.Frame()
	acctClickTextInputByLabel(t, tester, m.PrSettingsToken())
	tester.Frame()
	tester.Type("ghp_cancel_wipe_111")
	tester.Frame()
	if err := tester.Click(m.PrConfirmCancel()); err != nil {
		t.Fatalf("点击取消失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.PrSettingsAddAccount()); err != nil {
		t.Fatalf("再次打开添加弹窗失败：%v", err)
	}
	tester.Frame()
	if got := acctInputValueByLabel(tester, m.PrSettingsToken()); got != "" {
		t.Fatalf("取消重开后密码框必须为空，got=%q", got)
	}

	// 2. 验证飞行期按 Escape 不得关闭弹窗；卸载视图立即清空内存秘密并注销订阅，迟到回调安全丢弃。
	acctClickTextInputByLabel(t, tester, m.PrSettingsToken())
	tester.Frame()
	tester.Type(secretInFlight)
	tester.Frame()
	if err := tester.Click(m.PrSettingsVerifyAndSave()); err != nil {
		t.Fatalf("提交保存失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText(m.PrSettingsVerifying()) {
		t.Fatalf("保存飞行期应展示正在验证凭据，texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !tester.HasText(m.PrSettingsVerifying()) {
		t.Fatal("验证飞行期按 Escape 不应关闭弹窗")
	}

	c.Post(func() { mounted.Set(false) })
	tester.Frame()
	if h.unsubscribed != 1 {
		t.Fatalf("视图卸载必须经 ui.OnCleanup 注销订阅，got=%d", h.unsubscribed)
	}
	if pendingSaveDone != nil {
		c.Post(func() {
			pendingSaveDone(acctMustJSON(t, acctListResp{}), nil)
		})
		tester.Frame()
	}

	// 3. 白盒直验内存秘密草稿在 resetOverlays（取消/关闭）与 dispose（卸载）时立即清零，绝不滞留引用。
	st := newAccountsViewState(pluginsurface.View{})
	st.openAccountEditor(nil)
	edCancel := st.editor
	edCancel.token = "ghp_mem_cancel_secret"
	edCancel.tokenSig.Set("ghp_mem_cancel_secret")
	st.resetOverlays()
	if edCancel.token != "" || edCancel.tokenSig.Peek() != "" || st.editor != nil {
		t.Fatalf("resetOverlays 后必须立即清零内存秘密草稿，token=%q sig=%q editor=%v", edCancel.token, edCancel.tokenSig.Peek(), st.editor)
	}
	st.openAccountEditor(nil)
	edDispose := st.editor
	edDispose.token = "ghp_mem_dispose_secret"
	edDispose.tokenSig.Set("ghp_mem_dispose_secret")
	st.dispose()
	if edDispose.token != "" || edDispose.tokenSig.Peek() != "" || st.editor != nil {
		t.Fatalf("dispose 卸载后必须立即清零内存秘密草稿，token=%q sig=%q editor=%v", edDispose.token, edDispose.tokenSig.Peek(), st.editor)
	}
	assertCleanAccountsSignals(t, tester)
}

func TestAccountsReactiveThemeAndLocaleHotSwitch(t *testing.T) {
	h := &acctMockHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == acctRPCList {
			done(acctMustJSON(t, acctListResp{Accounts: []acctAccountView{{
				ID:       "acc-i18n",
				Platform: acctPlatformGitHub,
				BaseURL:  "https://github.com",
				Username: "octo",
				Enabled:  true,
				HasToken: true,
			}}}), nil)
		}
	}

	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.pull-requests",
		SlotID:    "settings",
		SurfaceID: "plume.pull-requests:settings",
		MountSeq:  4,
	})
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.Bind(palSig)
		BuildAccounts(view)
	}, 840, 680)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if !tester.HasText(locales.In("zh-Hans").PrSettingsTokenSaved()) {
		t.Fatalf("初始中文应渲染已加密存储徽标，texts=%v", tester.Texts())
	}

	c.Post(func() {
		dark := theme.Compute(true, theme.AccentBlue, 0.5)
		dark.Reduced = true
		palSig.Set(dark)
	})
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(locales.In("en").PrSettingsTokenSaved()) || !tester.HasText(locales.In("en").PrSettingsAddAccount()) {
		t.Fatalf("热切英文后徽标与按钮应原地切换，texts=%v", tester.Texts())
	}
	assertCleanAccountsSignals(t, tester)
}

func TestAccountsTokenCreateURLNormalization(t *testing.T) {
	cases := []struct {
		plat string
		raw  string
		want string
	}{
		{
			plat: acctPlatformGitHub,
			raw:  "",
			want: "https://github.com/settings/tokens/new?description=Plume+Pull+Requests&scopes=repo",
		},
		{
			plat: acctPlatformGitLab,
			raw:  "git.corp.example/subpath/?a=1#frag",
			want: "https://git.corp.example/subpath/-/user_settings/personal_access_tokens",
		},
		{
			plat: acctPlatformGitea,
			raw:  "https://user:pass@gitea.example.com:8443/",
			want: "https://gitea.example.com:8443/user/settings/applications",
		},
		{
			plat: acctPlatformGitHub,
			raw:  "javascript:alert(1)",
			want: "https://github.com/settings/tokens/new?description=Plume+Pull+Requests&scopes=repo",
		},
	}
	for _, tc := range cases {
		if got := acctTokenCreateURL(tc.plat, tc.raw); got != tc.want {
			t.Fatalf("acctTokenCreateURL(%q, %q) = %q, want %q", tc.plat, tc.raw, got, tc.want)
		}
	}
}

// accounts_page_test.go 无头测试 V16 BuildAccounts 主列表交互：先验后存、PAT 零回显、
// 失败保留普通草稿、编辑态锁定平台并留空令牌更新，以及启停回滚、删除确认与宿主手势导航。
package pullrequests

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type acctRecordedCall struct {
	method string
	args   map[string]any
}

type acctRecordedGesture struct {
	actionID string
	targetID string
}

type acctMockHarness struct {
	calls        []acctRecordedCall
	gestures     []acctRecordedGesture
	unsubscribed int
	receive      func(topic string, payload json.RawMessage)
	handler      func(method string, args json.RawMessage, done func(json.RawMessage, error))
	gestureFn    func(actionID, targetID string) (string, error)
}

func (h *acctMockHarness) makeView(base pluginsurface.View) pluginsurface.View {
	base.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		rec := acctRecordedCall{method: method}
		if len(args) > 0 {
			_ = json.Unmarshal(args, &rec.args)
		}
		h.calls = append(h.calls, rec)
		if h.handler != nil {
			h.handler(method, args, done)
		}
	}
	base.Subscribe = func(receive func(topic string, payload json.RawMessage)) func() {
		h.receive = receive
		return func() {
			h.unsubscribed++
			h.receive = nil
		}
	}
	base.Gesture = func(actionID, targetID string) (string, error) {
		h.gestures = append(h.gestures, acctRecordedGesture{actionID: actionID, targetID: targetID})
		if h.gestureFn != nil {
			return h.gestureFn(actionID, targetID)
		}
		return "gst-acct-test-token", nil
	}
	return base
}

func acctMustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

func assertCleanAccountsSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("BuildAccounts 出现未跟踪响应式读取：%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("BuildAccounts 出现构建期信号写入：%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("BuildAccounts 出现静态副作用：%v", se)
	}
}

func acctClickAccessByRoleAndName(t *testing.T, tester *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	for _, nd := range tester.AccessAll() {
		if nd.Role == role && nd.Name == name && nd.Bounds.W > 0 && nd.Bounds.H > 0 {
			cx := nd.Bounds.X + nd.Bounds.W/2
			cy := nd.Bounds.Y + nd.Bounds.H/2
			tester.ClickAt(ui.Point{X: cx, Y: cy})
			return
		}
	}
	t.Fatalf("未找到 role=%v name=%q 的可点击无障碍节点，当前节点=%+v", role, name, tester.AccessAll())
}

func acctClickTextInputByLabel(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	var matches []ui.AccessInfo
	for _, nd := range tester.AccessAll() {
		if nd.Name == label && nd.Bounds.W > 0 && nd.Bounds.H > 0 {
			matches = append(matches, nd)
		}
	}
	if len(matches) == 0 {
		t.Fatalf("未找到输入框 %q，当前节点=%+v", label, tester.AccessAll())
	}
	// 同名字段标签在输入框之前，取最后一个命中项即为实际 TextInputBase 控件。
	b := matches[len(matches)-1].Bounds
	tester.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
}

func acctInputValueByLabel(tester *ui.Tester, label string) string {
	var val string
	for _, nd := range tester.AccessAll() {
		if nd.Name == label && nd.Value != "" {
			val = nd.Value
		}
	}
	return val
}

func TestAccountsVerifyBeforeSaveZeroEchoAndDraftPreservation(t *testing.T) {
	const secretPAT = "ghp_secret_never_echo_999"
	var (
		accounts []acctAccountView
		allowOK  bool
	)

	h := &acctMockHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case acctRPCList:
			done(acctMustJSON(t, acctListResp{Accounts: accounts}), nil)
		case acctRPCSave:
			var in struct {
				ID       string `json:"id"`
				Platform string `json:"platform"`
				BaseURL  string `json:"baseUrl"`
				Label    string `json:"label"`
				Token    string `json:"token"`
				Enabled  bool   `json:"enabled"`
			}
			_ = json.Unmarshal(args, &in)
			if !allowOK {
				done(nil, errors.New("401 unauthorized "+in.Token))
				return
			}
			accounts = []acctAccountView{{
				ID:       "acc-1",
				Platform: in.Platform,
				BaseURL:  in.BaseURL,
				Label:    in.Label,
				Username: "me",
				Enabled:  in.Enabled,
				HasToken: true,
			}}
			done(acctMustJSON(t, acctListResp{Accounts: accounts}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.pull-requests",
		SlotID:    "settings",
		SurfaceID: "plume.pull-requests:settings",
		MountSeq:  1,
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildAccounts(view)
		})
	}, 840, 680)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")
	if !tester.HasText(m.PrSettingsNoAccounts()) {
		t.Fatalf("空列表应展示引导空态，texts=%v", tester.Texts())
	}
	if tester.HasText(m.PrCmdOpenTitle()) {
		t.Fatal("无账号时不应展示「打开拉取请求」按钮")
	}

	// 1. 打开添加账号弹窗并测试平台切换自动更新默认 BaseURL 与权限说明。
	if err := tester.Click(m.PrSettingsAddAccount()); err != nil {
		t.Fatalf("点击添加账号失败：%v", err)
	}
	tester.Frame()
	acctClickAccessByRoleAndName(t, tester, ui.RoleButton, m.PrSettingsPlatform())
	tester.Frame()
	if err := tester.Click("GitLab"); err != nil {
		t.Fatalf("选择 GitLab 失败：%v", err)
	}
	tester.Frame()
	if !strings.Contains(strings.Join(tester.Texts(), "\n"), "read_api") {
		t.Fatalf("切到 GitLab 应更新权限说明与默认地址，texts=%v", tester.Texts())
	}
	if gotURL := acctInputValueByLabel(tester, m.PrSettingsBaseURL()); gotURL != "https://gitlab.com" {
		t.Fatalf("切到 GitLab 应自动将默认 BaseURL 切换为 https://gitlab.com，got=%q", gotURL)
	}
	acctClickAccessByRoleAndName(t, tester, ui.RoleButton, m.PrSettingsPlatform())
	tester.Frame()
	if err := tester.Click("GitHub"); err != nil {
		t.Fatalf("切回 GitHub 失败：%v", err)
	}
	tester.Frame()

	// 2. 填写标签与 PAT，模拟验证失败：不得保存、错误脱敏零回显明文、且保留普通草稿（label/baseURL）。
	acctClickTextInputByLabel(t, tester, m.PrSettingsLabel())
	tester.Frame()
	tester.Type("测试号")
	tester.Frame()

	acctClickTextInputByLabel(t, tester, m.PrSettingsToken())
	tester.Frame()
	tester.Type(secretPAT)
	tester.Frame()

	if err := tester.Click(m.PrSettingsVerifyAndSave()); err != nil {
		t.Fatalf("点击验证并保存失败：%v", err)
	}
	tester.Frame()
	if len(accounts) != 0 {
		t.Fatal("验证失败时绝不能保存账号")
	}
	if tester.HasText(secretPAT) {
		t.Fatal("验证失败后的界面或错误文案严禁回显明文 PAT")
	}
	if !tester.HasText("401 unauthorized [REDACTED]") {
		t.Fatalf("验证失败应展示脱敏后的内联错误，texts=%v", tester.Texts())
	}
	labelVal := acctInputValueByLabel(tester, m.PrSettingsLabel())
	urlVal := acctInputValueByLabel(tester, m.PrSettingsBaseURL())
	if labelVal != "测试号" || urlVal != "https://github.com" {
		t.Fatalf("验证失败后应保留普通草稿，label=%q url=%q", labelVal, urlVal)
	}

	// 3. 允许验证通过后重新点击保存：弹窗关闭、卡片呈现已加密存储徽标、界面零明文 PAT、顶栏出现「打开拉取请求」。
	allowOK = true
	if err := tester.Click(m.PrSettingsVerifyAndSave()); err != nil {
		t.Fatalf("重试验证并保存失败：%v", err)
	}
	tester.Frame()
	if tester.HasText(secretPAT) {
		t.Fatal("保存成功后界面严禁回显明文 PAT")
	}
	if !tester.HasText("测试号") || !tester.HasText(m.PrSettingsTokenSaved()) || !tester.HasText(m.PrCmdOpenTitle()) {
		t.Fatalf("保存后应展示账号卡、加密存储徽标与打开拉取请求按钮，texts=%v", tester.Texts())
	}

	// 4. 再次点击编辑：表单回填 label/baseURL，平台选择锁定，密码框严格为空（零回显），留空令牌可直接保存更新。
	acctClickAccessByRoleAndName(t, tester, ui.RoleButton, m.PrSettingsEditAccount())
	tester.Frame()
	if tester.HasText(secretPAT) {
		t.Fatal("再次编辑账号严禁回显明文 PAT")
	}
	if got := acctInputValueByLabel(tester, m.PrSettingsToken()); got != "" {
		t.Fatalf("再次编辑账号时 PAT 输入框必须为空，got=%q", got)
	}
	for _, nd := range tester.AccessAll() {
		if nd.Role == ui.RoleButton && nd.Name == m.PrSettingsPlatform() && !nd.Disabled {
			t.Fatal("编辑已有账号时平台选择按钮必须处于禁用锁定态")
		}
	}
	if err := tester.Click(m.PrSettingsVerifyAndSave()); err != nil {
		t.Fatalf("编辑态留空令牌保存失败：%v", err)
	}
	tester.Frame()
	lastCall := h.calls[len(h.calls)-1]
	if lastCall.method != acctRPCSave || lastCall.args["id"] != "acc-1" {
		t.Fatalf("编辑态保存应携带原账号 id=acc-1，got=%+v", lastCall)
	}
	if rawTok, hasTok := lastCall.args["token"]; hasTok && rawTok != "" {
		t.Fatalf("编辑态留空令牌不得回传非空 token，got=%#v", rawTok)
	}
	assertCleanAccountsSignals(t, tester)
}

func TestAccountsSwitchToggleRollbackDeleteConfirmAndGestures(t *testing.T) {
	accounts := []acctAccountView{
		{
			ID:       "acc-1",
			Platform: acctPlatformGitHub,
			BaseURL:  "https://github.com",
			Label:    "Work GH",
			Username: "alice",
			Enabled:  true,
			HasToken: true,
		},
		{
			ID:       "acc-2",
			Platform: acctPlatformGitea,
			BaseURL:  "https://gitea.example.com",
			Username: "bob",
			Enabled:  false,
			HasToken: false,
		},
	}
	failToggleOnce := true
	deleteCalls := 0

	h := &acctMockHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case acctRPCList:
			done(acctMustJSON(t, acctListResp{Accounts: accounts}), nil)
		case acctRPCSetEnabled:
			if failToggleOnce {
				failToggleOnce = false
				done(nil, errors.New("kv write denied"))
				return
			}
			var in struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}
			_ = json.Unmarshal(args, &in)
			for i := range accounts {
				if accounts[i].ID == in.ID {
					accounts[i].Enabled = in.Enabled
				}
			}
			done(acctMustJSON(t, acctListResp{Accounts: accounts}), nil)
		case acctRPCDelete:
			deleteCalls++
			var in struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(args, &in)
			var kept []acctAccountView
			for _, a := range accounts {
				if a.ID != in.ID {
					kept = append(kept, a)
				}
			}
			accounts = kept
			done(acctMustJSON(t, acctListResp{Accounts: accounts}), nil)
		case acctRPCOpenPage, acctRPCOpenTokenURL:
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.pull-requests",
		SlotID:    "settings",
		SurfaceID: "plume.pull-requests:settings",
		MountSeq:  2,
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildAccounts(view)
		})
	}, 840, 680)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")
	if !tester.HasText(m.PrSettingsTokenSaved()) || !tester.HasText(m.PrSettingsTokenMissing()) {
		t.Fatalf("应分别展示已加密存储与缺失令牌徽标，texts=%v", tester.Texts())
	}

	// 1. 启停开关失败自动回滚并展示错误横幅，再次切换成功。
	acctClickAccessByRoleAndName(t, tester, ui.RoleSwitch, "Work GH")
	tester.Frame()
	if !tester.HasText("kv write denied") {
		t.Fatalf("开关保存失败应展示错误横幅，texts=%v", tester.Texts())
	}
	for _, nd := range tester.AccessAll() {
		if nd.Role == ui.RoleSwitch && nd.Name == "Work GH" && !nd.Checked {
			t.Fatal("开关保存失败后 UI 必须回滚为开启态")
		}
	}
	acctClickAccessByRoleAndName(t, tester, ui.RoleSwitch, "Work GH")
	tester.Frame()
	if accounts[0].Enabled {
		t.Fatal("二次切换成功后账号应已停用")
	}

	// 2. 删除二次确认：取消不调用 delete，确认后调用 pr.accounts.delete 并移除卡片。
	acctClickAccessByRoleAndName(t, tester, ui.RoleButton, m.PrSettingsDeleteBtn())
	tester.Frame()
	if !tester.HasText(m.PrSettingsDeleteTitle()) {
		t.Fatalf("点击删除应弹出确认框，texts=%v", tester.Texts())
	}
	if err := tester.Click(m.PrConfirmCancel()); err != nil {
		t.Fatalf("点击取消删除失败：%v", err)
	}
	tester.Frame()
	if deleteCalls != 0 {
		t.Fatalf("取消删除不得触发 pr.accounts.delete，calls=%d", deleteCalls)
	}
	acctClickAccessByRoleAndName(t, tester, ui.RoleButton, m.PrSettingsDeleteBtn())
	tester.Frame()
	if err := tester.Click(m.PrSettingsDeleteBtn()); err != nil {
		t.Fatalf("确认删除失败：%v", err)
	}
	tester.Frame()
	if deleteCalls != 1 || len(accounts) != 1 {
		t.Fatalf("确认删除后应移除目标账号，deleteCalls=%d len=%d", deleteCalls, len(accounts))
	}

	// 3. 顶栏「打开拉取请求」与弹窗内「前往创建令牌」均须先签发宿主手势再调用后端 RPC。
	if err := tester.Click(m.PrCmdOpenTitle()); err != nil {
		t.Fatalf("点击打开拉取请求失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.PrSettingsAddAccount()); err != nil {
		t.Fatalf("点击添加账号失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.PrSettingsCreateTokenLink()); err != nil {
		t.Fatalf("点击前往创建令牌失败：%v", err)
	}
	tester.Frame()
	if len(h.gestures) != 2 ||
		h.gestures[0].actionID != acctGestureOpenPanel || h.gestures[0].targetID != acctRailPageID ||
		h.gestures[1].actionID != acctGestureOpenExt || !strings.HasPrefix(h.gestures[1].targetID, "https://github.com/settings/tokens/new") {
		t.Fatalf("手势签发不匹配，got=%+v", h.gestures)
	}
	assertCleanAccountsSignals(t, tester)
}

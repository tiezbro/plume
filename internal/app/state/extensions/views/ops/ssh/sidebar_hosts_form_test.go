// sidebar_hosts_form_test.go 覆盖 1:1 c9e681b7 新建/编辑主机模态表单校验、单密码输入框零回显与成功/取消/删除/卸载即时清零断言。
package ssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func TestHostFormCreateValidationSaveAndZeroEcho(t *testing.T) {
	mZH := locales.In("zh-Hans")
	winID := "win-host-form-create"
	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})

	hosts := []pluginapi.SSHHostView{}
	var savedReqs []pluginapi.SSHHostSaveRequest
	failNextSave := true

	sideH.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts:      hosts,
				TotalHosts: len(hosts),
			}), nil
		case pluginapi.TerminalSessionRPCSaveHost:
			var req pluginapi.SSHHostSaveRequest
			if err := json.Unmarshal(args, &req); err != nil {
				return nil, err
			}
			savedReqs = append(savedReqs, req)
			if failNextSave {
				failNextSave = false
				return nil, errors.New("vault write temporarily failed")
			}
			saved := pluginapi.SSHHostView{
				ID:          "h-created-1",
				Name:        req.Name,
				Group:       req.Group,
				Address:     req.Address,
				Port:        req.Port,
				User:        req.User,
				HasPassword: req.Password != "",
				Tags:        req.Tags,
				Notes:       req.Notes,
			}
			hosts = append(hosts, saved)
			return marshalJSON(saved), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(960, 720, func() {
		bindSidebarTestTheme(darkSig, true)
		BuildSidebar(sideH.view())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 点击顶部「新建主机」胶囊打开模态弹窗，核验密码控件严格启用 .Password(true)。
	if err := tt.Click(mZH.SshHostsAdd()); err != nil {
		t.Fatalf("点击新建主机失败: %v", err)
	}
	tt.Frame()
	pwdNode, ok := tt.AccessNamed(mZH.SshHostFieldPassword())
	if !ok || !pwdNode.Password {
		t.Fatalf("密码输入框必须启用 Password 掩码语义，ok=%v node=%+v", ok, pwdNode)
	}

	// 2. 填写非法端口触发客户端内联报错且不发 RPC。
	if err := tt.Click(mZH.SshHostFieldName()); err != nil {
		t.Fatalf("聚焦主机名失败: %v", err)
	}
	tt.Type("canary-01")
	if err := tt.Click(mZH.SshHostFieldAddress()); err != nil {
		t.Fatalf("聚焦地址失败: %v", err)
	}
	tt.Type("10.88.0.1")
	if err := tt.Click(mZH.SshHostFieldPort()); err != nil {
		t.Fatalf("聚焦端口失败: %v", err)
	}
	tt.Type("99999")
	if err := tt.Click(mZH.SshHostFieldUser()); err != nil {
		t.Fatalf("聚焦用户名失败: %v", err)
	}
	tt.Type("ops")
	if err := tt.Click(mZH.SshHostSave()); err != nil {
		t.Fatalf("点击保存失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.SshHostFieldPort()+": 1-65535") || len(savedReqs) != 0 {
		t.Fatalf("非法端口应内联报错并阻止 RPC，reqs=%d texts=%v", len(savedReqs), tt.Texts())
	}

	// 3. 修正端口并填写密码（先验证 RPC 失败保留草稿并展示错误，再点保存成功落盘且绝不回显明文密码）。
	if err := tt.Click(mZH.SshHostFieldPort()); err != nil {
		t.Fatalf("再次聚焦端口失败: %v", err)
	}
	for range 12 {
		tt.Key(0, ui.KeyDelete)
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("22")
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("ultra-secret-form-pw")
	tt.Frame()
	if tt.HasText("ultra-secret-form-pw") {
		t.Fatal("输入密码期间界面文本绝不得回显明文密码")
	}

	// 首次保存模拟后端报错：弹窗保持打开并显示后端错误。
	if err := tt.Click(mZH.SshHostSave()); err != nil {
		t.Fatalf("点击保存失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("vault write temporarily failed") {
		t.Fatalf("保存失败应在表单内展示错误信息，texts=%v", tt.Texts())
	}

	// 再次点击保存成功：弹窗关闭，canary-01 即时出现在侧栏，且绝不泄露明文密码。
	if err := tt.Click(mZH.SshHostSave()); err != nil {
		t.Fatalf("二次点击保存失败: %v", err)
	}
	tt.Frame()
	if tt.HasText(mZH.SshHostSave()) {
		t.Fatalf("保存成功后应关闭新建主机弹窗，texts=%v", tt.Texts())
	}
	if !tt.HasText("canary-01") {
		t.Fatalf("保存成功后侧栏应即时显示 canary-01，texts=%v", tt.Texts())
	}
	if tt.HasText("ultra-secret-form-pw") {
		t.Fatal("保存后界面绝不得回显明文密码")
	}
	if len(savedReqs) != 2 || savedReqs[1].Password != "ultra-secret-form-pw" || savedReqs[1].Port != 22 {
		t.Fatalf("保存请求载荷不符: %+v", savedReqs)
	}
	assertSidebarCleanSignals(t, tt)
}

func TestHostFormEditZeroEchoSinglePasswordAndImmediateSecretWipe(t *testing.T) {
	mZH := locales.In("zh-Hans")
	winID := "win-host-form-wipe"
	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})

	existing := pluginapi.SSHHostView{
		ID:          "h-edit-1",
		Name:        "prod-db-01",
		Group:       "生产",
		Address:     "10.0.1.12",
		Port:        22,
		User:        "dba",
		HasPassword: true,
		Tags:        []string{"pg"},
	}
	var savedReqs []pluginapi.SSHHostSaveRequest
	var removedIDs []string
	sideH.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts:      []pluginapi.SSHHostView{existing},
				TotalHosts: 1,
			}), nil
		case pluginapi.TerminalSessionRPCSaveHost:
			var req pluginapi.SSHHostSaveRequest
			_ = json.Unmarshal(args, &req)
			savedReqs = append(savedReqs, req)
			updated := existing
			updated.Name = req.Name
			return marshalJSON(updated), nil
		case pluginapi.TerminalSessionRPCRemoveHost:
			var req pluginapi.SSHHostRemoveRequest
			_ = json.Unmarshal(args, &req)
			removedIDs = append(removedIDs, req.HostID)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	ws, releaseWS := acquireWorkspace(sideH.view())
	defer releaseWS()
	ws.ApplyHostSaved(existing)

	var observedSecrets []*ui.Signal[string]
	var st *sidebarState

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(960, 720, func() {
		bindSidebarTestTheme(darkSig, true)
		st = newSidebarState(sideH.view(), ui.Current(), ws)
		st.onFormSecretSignal = func(sig *ui.Signal[string]) {
			observedSecrets = append(observedSecrets, sig)
		}
		buildHostFormModalHost(st)
		buildDeleteConfirmModal(st)
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. 打开编辑已有主机弹窗：密码信号必须为空串（零回显），留空直接保存应发送 Password=="" 保留原密码。
	ws.OpenEditHostForm(existing)
	tt.Frame()
	if len(observedSecrets) != 1 || observedSecrets[0].Peek() != "" {
		t.Fatalf("编辑已有主机时秘密信号必须初始化为空，count=%d", len(observedSecrets))
	}
	editPwdNode, ok := tt.AccessNamed(mZH.SshHostFieldPassword())
	if !ok || !editPwdNode.Password || editPwdNode.Placeholder != mZH.SshHostPasswordKeepHint() || editPwdNode.Value != "" {
		t.Fatalf("编辑态密码框必须掩码、零回显且提示保留原密码，ok=%v node=%+v", ok, editPwdNode)
	}
	if err := tt.Click(mZH.SshHostSave()); err != nil {
		t.Fatalf("点击编辑保存失败: %v", err)
	}
	tt.Frame()
	if len(savedReqs) != 1 || savedReqs[0].ID != "h-edit-1" || savedReqs[0].Password != "" {
		t.Fatalf("编辑留空密码保存应透传空 Password，got=%+v", savedReqs)
	}

	// 2. 确认编辑表单支持自动/密码/私钥/Agent 认证切换，输入临时密码后默认掩码且点取消立即清零。
	ws.OpenEditHostForm(existing)
	tt.Frame()
	if !tt.HasText(mZH.SshHostAuthAuto()) || !tt.HasText(mZH.SshHostAuthKey()) || !tt.HasText(mZH.SshHostAuthAgent()) {
		t.Fatalf("编辑表单应提供完整认证方式切换，texts=%v", tt.Texts())
	}
	curSecret := observedSecrets[len(observedSecrets)-1]
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("temp-cancel-secret")
	tt.Frame()
	if curSecret.Peek() != "temp-cancel-secret" {
		t.Fatalf("期望写入临时密码信号，got=%q", curSecret.Peek())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "temp-cancel-secret") {
			t.Fatal("密码输入绝不得明文回显到界面文本")
		}
	}
	if err := tt.Click(mZH.CommonCancel()); err != nil {
		t.Fatalf("点击取消按钮失败: %v", err)
	}
	tt.Frame()
	if curSecret.Peek() != "" {
		t.Fatalf("点击取消后密码信号应立即清零，got=%q", curSecret.Peek())
	}

	// 3. 再次打开表单并键入秘密后触发成功保存，验证保存成功回调立即清零秘密信号。
	ws.OpenEditHostForm(existing)
	tt.Frame()
	saveSecret := observedSecrets[len(observedSecrets)-1]
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("rotated-secret-pass")
	tt.Frame()
	if err := tt.Click(mZH.SshHostSave()); err != nil {
		t.Fatalf("保存新密码失败: %v", err)
	}
	tt.Frame()
	if saveSecret.Peek() != "" {
		t.Fatalf("保存成功后秘密信号必须立即清零，got=%q", saveSecret.Peek())
	}

	// 4. 在编辑弹窗内输入秘密后点击删除 → 弹出二次确认并确认删除，弹窗自动关闭且秘密信号立即清零。
	ws.OpenEditHostForm(existing)
	tt.Frame()
	delSecret := observedSecrets[len(observedSecrets)-1]
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("delete-wiped-secret")
	tt.Frame()
	if err := tt.Click(mZH.SshHostDelete()); err != nil {
		t.Fatalf("点击编辑弹窗删除按钮失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.SshHostDelete()); err != nil {
		t.Fatalf("点击删除确认框确认按钮失败: %v", err)
	}
	tt.Frame()
	if len(removedIDs) != 1 || removedIDs[0] != "h-edit-1" {
		t.Fatalf("编辑弹窗确认删除应调用 remove_host(h-edit-1)，got=%v", removedIDs)
	}
	if delSecret.Peek() != "" || ws.hostForm.Open {
		t.Fatalf("删除主机后编辑表单应关闭且秘密信号清零，open=%v secret=%q", ws.hostForm.Open, delSecret.Peek())
	}

	// 5. 再次打开表单并键入秘密，在未取消/未保存情况下直接卸载视图，验证 ui.OnCleanup 强制清零。
	ws.ApplyHostSaved(existing)
	ws.OpenEditHostForm(existing)
	tt.Frame()
	unmountSecret := observedSecrets[len(observedSecrets)-1]
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("unmount-wiped-secret")
	tt.Frame()
	if unmountSecret.Peek() != "unmount-wiped-secret" {
		t.Fatalf("卸载前信号未写入，got=%q", unmountSecret.Peek())
	}
	assertSidebarCleanSignals(t, tt)
	unmount()
	if unmountSecret.Peek() != "" {
		t.Fatalf("卸载视图时 ui.OnCleanup 必须立即清零秘密信号，got=%q", unmountSecret.Peek())
	}
}

func TestHostFormConnectionTestUsesSSHTestHostRPC(t *testing.T) {
	mZH := locales.In("zh-Hans")
	sideH := newFakeSidebarHarness("win-host-form-test-rpc")
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})

	var (
		testReqs   []pluginapi.SSHTestHostRequest
		actionHits int
		testCallNo int
	)
	sideH.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{}), nil
		case pluginapi.TerminalSessionRPCAction:
			actionHits++
			return nil, errors.New("form test must not call terminal_session.action")
		case rpcMethodSSHTestHost:
			var req pluginapi.SSHTestHostRequest
			dec := json.NewDecoder(bytes.NewReader(args))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				t.Fatalf("decode ssh.test_host args failed: %v raw=%s", err, string(args))
			}
			if err := dec.Decode(&struct{}{}); err != io.EOF {
				t.Fatalf("unexpected trailing data in ssh.test_host args: %v", err)
			}
			testReqs = append(testReqs, req)
			testCallNo++
			switch testCallNo {
			case 1:
				return marshalJSON(pluginapi.SSHTestHostResponse{
					OK:        true,
					LatencyMs: 37,
				}), nil
			case 2:
				return marshalJSON(pluginapi.SSHTestHostResponse{
					OK:      false,
					Message: "permission denied (publickey)",
				}), nil
			default:
				return nil, errors.New("dial tcp timeout")
			}
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(960, 720, func() {
		bindSidebarTestTheme(darkSig, true)
		BuildSidebar(sideH.view())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if err := tt.Click(mZH.SshHostsAdd()); err != nil {
		t.Fatalf("打开新建主机弹窗失败: %v", err)
	}
	tt.Frame()

	if err := tt.Click(mZH.SshHostFieldAddress()); err != nil {
		t.Fatalf("聚焦地址框失败: %v", err)
	}
	tt.Type("198.51.100.44")
	if err := tt.Click(mZH.SshHostFieldPort()); err != nil {
		t.Fatalf("聚焦端口框失败: %v", err)
	}
	for range 6 {
		tt.Key(0, ui.KeyDelete)
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("2222")
	if err := tt.Click(mZH.SshHostFieldUser()); err != nil {
		t.Fatalf("聚焦用户名框失败: %v", err)
	}
	tt.Type("ops")
	if err := tt.Click(mZH.SshHostFieldPassword()); err != nil {
		t.Fatalf("聚焦密码框失败: %v", err)
	}
	tt.Type("test-only-secret")
	if err := tt.Click(mZH.SshHostFieldProxyJump()); err != nil {
		t.Fatalf("聚焦跳板机框失败: %v", err)
	}
	tt.Type("bastion")
	tt.Frame()

	// 1. 首次测试直调 ssh.test_host 并直接渲染延迟成功提示，绝不回显密码。
	if err := tt.Click(mZH.SshHostTestConnection()); err != nil {
		t.Fatalf("点击测试连接失败: %v", err)
	}
	tt.Frame()
	if actionHits != 0 || len(testReqs) != 1 {
		t.Fatalf("表单测试必须直调 ssh.test_host 而非 terminal_session.action: actionHits=%d testReqs=%d", actionHits, len(testReqs))
	}
	got := testReqs[0]
	if got.Address != "198.51.100.44" || got.Port != 2222 || got.User != "ops" ||
		got.AuthType != sshAuthAuto || got.Password != "test-only-secret" || got.ProxyJump != "bastion" {
		t.Fatalf("ssh.test_host 请求字段不符: %+v", got)
	}
	if !tt.HasText(mZH.SshHostTestSuccess("37")) {
		t.Fatalf("测试连接成功应直接展示延迟文案，texts=%v", tt.Texts())
	}
	if tt.HasText("test-only-secret") {
		t.Fatal("测试连接期间界面绝不得回显明文密码")
	}

	// 2. 服务端返回 OK=false 的强类型响应，直接展示失败消息。
	if err := tt.Click(mZH.SshHostTestConnection()); err != nil {
		t.Fatalf("二次点击测试连接失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("permission denied (publickey)") {
		t.Fatalf("应展示 SSHTestHostResponse.Message，texts=%v", tt.Texts())
	}

	// 3. RPC 报错时直接展示错误消息。
	if err := tt.Click(mZH.SshHostTestConnection()); err != nil {
		t.Fatalf("三次点击测试连接失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("dial tcp timeout") {
		t.Fatalf("RPC 报错应展示在表单测试反馈区，texts=%v", tt.Texts())
	}

	assertSidebarCleanSignals(t, tt)
}

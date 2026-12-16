// sidebar_import_config_test.go 验证 SSH 侧栏导入本机 ~/.ssh/config 的 Toast 反馈、防连点与 ReportError 透出。
package ssh

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

func TestSidebarImportLocalSSHConfigToastsAndGuard(t *testing.T) {
	type toast struct {
		msg   string
		isErr bool
	}
	var toasts []toast
	ws := newSSHWorkspace("win:test-import-cfg")
	ws.notifyToast = func(text string, isError bool) {
		toasts = append(toasts, toast{msg: text, isErr: isError})
	}

	var st *sidebarState
	var pendingDone func(json.RawMessage, error)
	var calls int
	tt := ui.NewTester(func() {
		st = newSidebarState(pluginsurface.View{}, ui.Current(), ws)
	}, 320, 480)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. v.Call == nil 弹出错误提示。
	st.importLocalSSHConfig()
	if len(toasts) != 1 || !toasts[0].isErr {
		t.Fatalf("v.Call 为 nil 应弹出错误 Toast，got=%+v", toasts)
	}

	// 2. 防连点 + 成功导入触发轻提示。
	st.view.Call = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == pluginapi.TerminalSessionRPCAction {
			calls++
			pendingDone = done
			return
		}
		if done != nil {
			done(marshalJSON(pluginapi.TerminalSessionStateResponse{Hosts: []pluginapi.SSHHostView{}}), nil)
		}
	}
	st.importLocalSSHConfig()
	st.importLocalSSHConfig()
	if calls != 1 {
		t.Fatalf("导入进行中连点不得重复发起 RPC，calls=%d", calls)
	}
	pendingDone(marshalJSON(pluginapi.TerminalSessionActionResponse{
		OK: true, Refresh: true, Message: "已从 ~/.ssh/config 导入 3 台主机",
	}), nil)
	if len(toasts) != 2 || toasts[1].isErr || !strings.Contains(toasts[1].msg, "3 台主机") {
		t.Fatalf("成功导入应弹出非错误 Toast，got=%+v", toasts)
	}

	// 3. 无新主机 / 全部跳过弹出轻提示。
	st.importLocalSSHConfig()
	pendingDone(marshalJSON(pluginapi.TerminalSessionActionResponse{
		OK: true, Message: "未导入新主机（2 台已存在或被跳过）",
	}), nil)
	if len(toasts) != 3 || toasts[2].isErr || !strings.Contains(toasts[2].msg, "已存在或被跳过") {
		t.Fatalf("全部跳过应弹出提示 Toast，got=%+v", toasts)
	}

	// 4. RPC 报错与非法响应均弹出错误 Toast。
	st.importLocalSSHConfig()
	pendingDone(nil, errors.New("permission denied"))
	if len(toasts) != 4 || !toasts[3].isErr || !strings.Contains(toasts[3].msg, "permission denied") {
		t.Fatalf("RPC 报错应弹出错误 Toast，got=%+v", toasts)
	}
	st.importLocalSSHConfig()
	pendingDone(json.RawMessage("{bad"), nil)
	if len(toasts) != 5 || !toasts[4].isErr {
		t.Fatalf("解码失败应弹出错误 Toast，got=%+v", toasts)
	}

	// 5. ws.ReportError 直接透出到 Toast，不再石沉大海。
	ws.ReportError("save host failed")
	if len(toasts) != 6 || !toasts[5].isErr || toasts[5].msg != "save host failed" {
		t.Fatalf("ReportError 应触发错误 Toast，got=%+v", toasts)
	}
}

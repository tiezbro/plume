// skeleton_test.go 验证 SSH 主机独立页与左侧主机树在首次状态拉取前展示统一原生骨架屏（零误闪空态），
// 状态返回后 180ms 交叉淡出卸载并严格 0fps 停钟。
package ssh

import (
	"encoding/json"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func hasSSHStatusNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestSSHInitialLoadShowsSkeletonWithoutEmptyFlash(t *testing.T) {
	var stateDone func(json.RawMessage, error)
	view := pluginsurface.View{
		PluginID:  "plume.ssh",
		SlotID:    "ssh",
		SurfaceID: "ext:plume.ssh:sk-test",
		WindowID:  "win-ssh-sk-test",
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == pluginapi.TerminalSessionRPCState {
				stateDone = done
			}
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(240), s.Height(s.Fill)).Children(func() {
				BuildSidebar(view)
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				BuildPage(view, Deps{})
			})
		})
	}, 960, 640)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	m := locales.In("zh-Hans")

	tester.Frame()
	if !hasSSHStatusNode(tester) {
		t.Fatal("SSH 首屏加载期应展示原生骨架屏")
	}
	if tester.HasText(m.SshHostsEmpty()) || tester.HasText(m.SshTermEmpty()) {
		t.Fatalf("SSH 首屏拉取完成前不得误闪空态，texts=%v", tester.Texts())
	}
	if stateDone == nil {
		t.Fatal("首帧后应经 c.Post 触发 terminal_session.state")
	}

	raw, _ := json.Marshal(pluginapi.TerminalSessionStateResponse{
		Hosts: []pluginapi.SSHHostView{
			{ID: "h-1", Name: "prod-web-01", Address: "10.0.0.10", Port: 22, User: "ops"},
		},
		TotalHosts: 1,
	})
	stateDone(raw, nil)
	for range 26 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasSSHStatusNode(tester) {
		t.Fatal("SSH 首屏状态返回且交叉淡出结束后骨架屏应彻底卸载")
	}
	if !tester.HasText("prod-web-01") {
		t.Fatalf("侧栏应渲染主机 prod-web-01，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("SSH 骨架淡出收敛后应严格 0fps 停钟")
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

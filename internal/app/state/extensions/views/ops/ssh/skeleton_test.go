// skeleton_test.go 验证 SSH 主机独立页与左侧主机树的首屏宽限期防快闪、慢加载零双曝光原位交接、
// 以及通过宿主 ViewCache 跨切页重进首帧直出缓存（SWR）与稳态 0fps 停钟。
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

func assertSSHSkeletonClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

func TestSSHFastInitialLoadSkipsSkeletonAndRevisitUsesViewCache(t *testing.T) {
	var pending []func(json.RawMessage, error)
	cache := pluginsurface.NewMemoryViewCache()
	view := pluginsurface.View{
		PluginID:  "plume.ssh",
		SlotID:    "ssh",
		SurfaceID: "ext:plume.ssh:fast-sk-test",
		WindowID:  "win-ssh-fast-sk-test",
		Cache:     cache,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == pluginapi.TerminalSessionRPCState {
				pending = append(pending, done)
			}
		},
	}

	darkSig := ui.NewSignal(true)
	mountedSig := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		ui.Show(mountedSig.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Box().Style(s.Width(240), s.Height(s.Fill)).Children(func() {
					BuildSidebar(view)
				})
				ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
					BuildPage(view, Deps{})
				})
			})
		})
	}, 960, 640)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	m := locales.In("zh-Hans")

	// 1. 首屏宽限期内（<120ms）：既不误闪空态，也不快闪骨架屏，且 0fps。
	tester.Frame()
	tester.Advance(32 * time.Millisecond)
	if hasSSHStatusNode(tester) {
		t.Fatal("SSH 本地快加载在 120ms 宽限期内不应快闪骨架屏")
	}
	if tester.HasText(m.SshHostsEmpty()) || tester.HasText(m.SshTermEmpty()) {
		t.Fatalf("SSH 首屏拉取完成前不得误闪空态，texts=%v", tester.Texts())
	}
	if len(pending) == 0 {
		t.Fatal("首帧后应经 c.Post 触发 terminal_session.state")
	}

	// 2. 本地 RPC 返回空主机列表：直接展示空态，不播放任何骨架退场遮罩。
	emptyRaw, _ := json.Marshal(pluginapi.TerminalSessionStateResponse{})
	for _, done := range pending {
		done(emptyRaw, nil)
	}
	pending = nil
	tester.Frame()
	if hasSSHStatusNode(tester) {
		t.Fatal("快加载完成后绝不应出现骨架退场遮罩")
	}
	if !tester.HasText(m.SshHostsEmpty()) || !tester.HasText(m.SshTermEmpty()) {
		t.Fatalf("空主机列表返回后应直接呈现空态，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("快加载直达空态后应严格 0fps 停钟")
	}

	// 3. 模拟切离 SSH 页面（完全卸载释放 sshWorkspace），再切回：首帧直出缓存空态且绝不重播骨架。
	mountedSig.Set(false)
	tester.Frame()
	mountedSig.Set(true)
	tester.Frame()
	if hasSSHStatusNode(tester) {
		t.Fatal("切回已加载过的 SSH 页不应重播骨架屏")
	}
	if !tester.HasText(m.SshHostsEmpty()) || !tester.HasText(m.SshTermEmpty()) {
		t.Fatalf("切回 SSH 页首帧应命中 ViewCache 直接展示空态，texts=%v", tester.Texts())
	}
	if len(pending) == 0 {
		t.Fatal("切回 SSH 页后仍应在后台静默触发权威状态校验")
	}
	assertSSHSkeletonClean(t, tester)
}

func TestSSHSlowLoadShowsSkeletonAndTransitionsWithoutDoubleExposure(t *testing.T) {
	var stateDone func(json.RawMessage, error)
	view := pluginsurface.View{
		PluginID:  "plume.ssh",
		SlotID:    "ssh",
		SurfaceID: "ext:plume.ssh:slow-sk-test",
		WindowID:  "win-ssh-slow-sk-test",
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

	// 1. 超过 120ms 宽限期仍未返回：挂载原生骨架屏且不误闪空态。
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	if !hasSSHStatusNode(tester) {
		t.Fatal("SSH 超过 120ms 慢加载应展示原生骨架屏")
	}
	if tester.HasText(m.SshHostsEmpty()) || tester.HasText(m.SshTermEmpty()) {
		t.Fatalf("SSH 慢加载期不得误闪空态，texts=%v", tester.Texts())
	}
	if stateDone == nil {
		t.Fatal("首帧后应经 c.Post 触发 terminal_session.state")
	}

	// 2. 放行响应：先原位退净骨架再显影真实内容，严禁任何一帧骨架与真实主机/空态同框重影。
	raw, _ := json.Marshal(pluginapi.TerminalSessionStateResponse{
		Hosts: []pluginapi.SSHHostView{
			{ID: "h-1", Name: "prod-web-01", Address: "10.0.0.10", Port: 22, User: "ops"},
		},
		TotalHosts: 1,
	})
	stateDone(raw, nil)
	for range 24 {
		tester.Advance(16 * time.Millisecond)
		if hasSSHStatusNode(tester) && (tester.HasText("prod-web-01") || tester.HasText(m.SshTermEmpty())) {
			t.Fatal("SSH 骨架退场与内容显影严禁同帧重叠产生双曝光重影")
		}
	}
	if hasSSHStatusNode(tester) {
		t.Fatal("SSH 首屏状态返回且串行交接结束后骨架屏应彻底卸载")
	}
	if !tester.HasText("prod-web-01") {
		t.Fatalf("侧栏应渲染主机 prod-web-01，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("SSH 骨架收敛后应严格 0fps 停钟")
	}
	assertSSHSkeletonClean(t, tester)
}

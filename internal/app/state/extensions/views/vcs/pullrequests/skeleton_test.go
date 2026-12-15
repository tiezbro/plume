// skeleton_test.go 验证拉取请求首屏侧栏与主舞台在初始 RPC 挂起期间展示原生骨架屏（零误闪未登录引导），
// 数据返回后经 180ms 交叉淡出彻底卸载并严格 0fps 停钟。
package pullrequests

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

func hasPRStatusNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestPullRequestsInitialLoadShowsSkeletonWithoutSignedOutFlash(t *testing.T) {
	type pendingRPC struct {
		method string
		done   func(json.RawMessage, error)
	}
	var pending []pendingRPC
	view := pluginsurface.View{
		PluginID:  "plume.pull-requests",
		SlotID:    "pull-requests",
		SurfaceID: "ext:plume.pull-requests:sk-test",
		WindowID:  "win-pr-sk-test",
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			pending = append(pending, pendingRPC{method: method, done: done})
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

	// 首帧 RPC 尚未返回：侧栏与主舞台应展示骨架屏，绝不误闪未连接账号引导。
	tester.Frame()
	if !hasPRStatusNode(tester) {
		t.Fatal("拉取请求首帧加载期应展示原生骨架屏")
	}
	if tester.HasText(m.PrEmptyNoAccountsTitle()) {
		t.Fatalf("首屏拉取未返回前绝不得误闪未连接账号引导，texts=%v", tester.Texts())
	}

	// 放行账号、列表与自动选中后的 PR 详情响应：经 180ms 交叉淡出后骨架彻底卸载并停钟。
	acctRaw, _ := json.Marshal(prWSAccountsListResp{
		Accounts: []prWSAccountView{{ID: "gh-1", Platform: "github", BaseURL: "https://github.com", Username: "alice", Enabled: true}},
	})
	listRaw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{
		Items: []pluginapi.DiffWorkspaceItem{
			{ID: "pr-1", Title: "Fix Arc Tabs", Repo: "acme/plume", Number: 42, Author: "alice", State: "open"},
		},
	})
	detailRaw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{
		Item: pluginapi.DiffWorkspaceItem{ID: "pr-1", Title: "Fix Arc Tabs", Repo: "acme/plume", Number: 42, Author: "alice", State: "open"},
		Body: "PR 详情正文已就绪。",
	})
	flushPending := func() {
		batch := pending
		pending = nil
		for _, p := range batch {
			switch p.method {
			case prRPCAccountsList:
				p.done(acctRaw, nil)
			case pluginapi.DiffWorkspaceRPCList:
				p.done(listRaw, nil)
			case pluginapi.DiffWorkspaceRPCDetail:
				p.done(detailRaw, nil)
			}
		}
	}
	flushPending()
	tester.Advance(16 * time.Millisecond)
	flushPending()
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasPRStatusNode(tester) {
		t.Fatal("首屏数据返回且 180ms 交叉淡出完成后骨架屏必须彻底卸载")
	}
	if !tester.HasText("Fix Arc Tabs") {
		t.Fatalf("数据返回后应渲染 PR 列表项 Fix Arc Tabs，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("PR 骨架淡出收敛后应严格 0fps 停钟")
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

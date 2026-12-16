// sidebar_hosts_test.go 覆盖 V20 SSH 单列主机树侧栏的全部交互、搜索焦点保活、键盘导航、右键菜单与主舞台联动断言。
package ssh

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type sidebarRPCRecord struct {
	method string
	args   json.RawMessage
}

type fakeSidebarHarness struct {
	windowID string
	shownSig *ui.Signal[bool]
	initCtx  json.RawMessage

	calls      []sidebarRPCRecord
	rpcHandler func(method string, args json.RawMessage) (json.RawMessage, error)
	sub        func(topic string, payload json.RawMessage)
}

func newFakeSidebarHarness(windowID string) *fakeSidebarHarness {
	return &fakeSidebarHarness{
		windowID: windowID,
		shownSig: ui.NewSignal(true),
	}
}

func (h *fakeSidebarHarness) view() pluginsurface.View {
	return pluginsurface.View{
		PluginID:       "plume.ssh",
		SlotID:         "ssh-hosts",
		SurfaceID:      "sidebar-ssh-" + h.windowID,
		WindowID:       h.windowID,
		Shown:          h.shownSig,
		InitialContext: h.initCtx,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			h.calls = append(h.calls, sidebarRPCRecord{
				method: method,
				args:   append(json.RawMessage(nil), args...),
			})
			var resp json.RawMessage
			var err error
			if h.rpcHandler != nil {
				resp, err = h.rpcHandler(method, args)
			}
			if done != nil {
				done(resp, err)
			}
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.sub = receive
			return func() { h.sub = nil }
		},
	}
}

func (h *fakeSidebarHarness) emit(topic string, payload any) {
	if h.sub != nil {
		h.sub(topic, marshalJSON(payload))
	}
}

func (h *fakeSidebarHarness) findCalls(method string) []sidebarRPCRecord {
	var out []sidebarRPCRecord
	for _, c := range h.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func assertSidebarCleanSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖 Effect StaticEffects=%v", se)
	}
}

func mountSidebarTestView(w, h float32, body func()) (*ui.Tester, func()) {
	alive := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(alive, body)
	}, w, h)
	return tt, func() {
		alive.Set(false)
		tt.Frame()
	}
}

func bindSidebarTestTheme(darkSig *ui.Signal[bool], reduced bool) {
	res := theme.NewResolver(func() theme.Target {
		return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reduced}
	})
	theme.Bind(res)
}

func TestSidebarSingleColumnTreeSectionsCollapseAndNoDuplicateColumn(t *testing.T) {
	mZH := locales.In("zh-Hans")
	winID := "win-sidebar-single-col"
	darkSig := ui.NewSignal(false)

	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})
	pageH := newFakeSSHPageHarness(winID)

	hosts := []pluginapi.SSHHostView{}
	sessions := []pluginapi.SSHConnectionRef{}
	pinnedSet := map[string]bool{"h-pin": true}
	collapsedSet := map[string]bool{}
	var collapsedCalls []string
	stateHandler := func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts:      hosts,
				TotalHosts: len(hosts),
				Sessions:   sessions,
			}), nil
		case rpcMethodSSHUIPrefs:
			var req sshUIPrefsRequest
			_ = json.Unmarshal(args, &req)
			if req.Op == "set_group_collapsed" && req.Collapsed != nil {
				collapsedCalls = append(collapsedCalls, req.GroupKey)
				if *req.Collapsed {
					collapsedSet[req.GroupKey] = true
				} else {
					delete(collapsedSet, req.GroupKey)
				}
			}
			return marshalJSON(sshUIPrefsResponse{
				PinnedHostIDs:   setToSlice(pinnedSet),
				CollapsedGroups: setToSlice(collapsedSet),
			}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}
	sideH.rpcHandler = stateHandler
	pageH.rpcHandler = stateHandler

	// 1. 仅挂载 BuildPage，确认主舞台绝不自绘二级主机栏（主机树严格单列）。
	stageOnly, unmountStage := mountSidebarTestView(1032, 760, func() {
		bindSidebarTestTheme(darkSig, true)
		BuildPage(pageH.view(), pageH.deps())
	})
	stageOnly.SetLocale("zh-Hans")
	stageOnly.Frame()
	if stageOnly.HasText(mZH.SshHostsAdd()) || stageOnly.HasText(mZH.SshHostsSearchPlaceholder()) {
		t.Fatalf("BuildPage 严禁重复渲染主机侧栏控件，texts=%v", stageOnly.Texts())
	}
	assertSidebarCleanSignals(t, stageOnly)
	unmountStage()

	// 2. 联合挂载左侧 BuildSidebar + 右侧 BuildPage，先验证空态。
	tt, unmount := mountSidebarTestView(1280, 760, func() {
		bindSidebarTestTheme(darkSig, true)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
				BuildSidebar(sideH.view())
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				BuildPage(pageH.view(), pageH.deps())
			})
		})
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !tt.HasText(mZH.SshHostsEmpty()) {
		t.Fatalf("空主机库应展示空态提示，texts=%v", tt.Texts())
	}
	// 确认顶部「新建主机」与「导入本机 ~/.ssh/config」均仅出现一次（空态不得重复渲染导入按钮）。
	addCount, importCfgCount := 0, 0
	for _, txt := range tt.Texts() {
		if txt == mZH.SshHostsAdd() {
			addCount++
		}
		if txt == mZH.SshHostImportLocalConfig() {
			importCfgCount++
		}
	}
	if addCount != 1 {
		t.Fatalf("单列主机树应仅渲染 1 份「新建主机」入口，实际=%d texts=%v", addCount, tt.Texts())
	}
	if importCfgCount != 1 {
		t.Fatalf("空状态下「导入本机 ~/.ssh/config」仅应保留顶部操作栏 1 份，实际=%d texts=%v", importCfgCount, tt.Texts())
	}

	// 3. 推送收藏、分组与未分组主机及一条活跃连接，验证分组展示、在线统计 1/1、折叠与展开。
	hosts = []pluginapi.SSHHostView{
		{ID: "h-pin", Name: "prod-web-01", Group: "生产", Address: "10.0.1.11", Port: 22, User: "ops", HasPassword: true, Tags: []string{"nginx"}},
		{ID: "h-grp", Name: "prod-db-01", Group: "生产", Address: "10.0.1.12", Port: 22, User: "dba", HasPassword: true},
		{ID: "h-ung", Name: "dev-box", Address: "192.168.1.9", Port: 2222, User: "dev", HasPassword: true},
	}
	sessions = []pluginapi.SSHConnectionRef{
		{ConnectionID: "conn-pin", HostID: "h-pin", HostName: "prod-web-01", User: "ops", Addr: "10.0.1.11:22", Connected: true},
	}
	sideH.emit(topicRefresh, map[string]any{"refresh": true})
	tt.Frame()

	for _, want := range []string{mZH.SidebarSectionPinned(), "prod-web-01", "1/1", "生产", "prod-db-01", "未分组", "dev-box"} {
		if !tt.HasText(want) {
			t.Fatalf("主机侧栏缺少预期分组/主机/在线统计 %q，texts=%v", want, tt.Texts())
		}
	}
	// 悬停已连主机 prod-web-01 时，新建连接图标提示必须显示「新建连接」。
	if pinRect, ok := tt.Find("prod-web-01"); ok {
		tt.MoveTo(ui.Point{X: pinRect.X + pinRect.W/2, Y: pinRect.Y + pinRect.H/2})
		tt.Frame()
		if _, found := tt.AccessNamed("新建连接"); !found {
			t.Fatalf("已连主机悬停图标文案应为「新建连接」")
		}
	}

	// 折叠「生产」分组再展开，校验 prod-db-01 隐藏与恢复。
	if err := tt.Click("生产"); err != nil {
		t.Fatalf("点击「生产」分组折叠失败: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if tt.HasText("prod-db-01") {
		t.Fatalf("折叠「生产」分组后 prod-db-01 应隐藏，texts=%v", tt.Texts())
	}
	if err := tt.Click("生产"); err != nil {
		t.Fatalf("点击「生产」分组展开失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("prod-db-01") {
		t.Fatalf("重新展开「生产」分组后 prod-db-01 应恢复可见，texts=%v", tt.Texts())
	}
	if len(collapsedCalls) != 2 || collapsedCalls[0] != "grp-生产" || collapsedCalls[1] != "grp-生产" {
		t.Fatalf("折叠/展开分组应通过 ssh.ui_prefs 持久化 grp-生产，实际=%v", collapsedCalls)
	}

	// 点击工具条「导入 Excel」通过 workspace_state 触发主舞台打开导入弹窗。
	if err := tt.Click(mZH.SshHostsImport()); err != nil {
		t.Fatalf("点击导入按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.SshImportTitle()) {
		t.Fatalf("点击侧栏导入按钮应触发主舞台打开导入弹窗，texts=%v", tt.Texts())
	}
	assertSidebarCleanSignals(t, tt)
}

func TestSidebarSearchPreservesFocusAcrossRefreshConnectThemeAndLocale(t *testing.T) {
	mZH := locales.In("zh-Hans")
	winID := "win-sidebar-search-focus"
	sideH := newFakeSidebarHarness(winID)

	hosts := []pluginapi.SSHHostView{
		{ID: "h-1", Name: "prod-api-01", Group: "生产", Address: "10.0.1.10", Port: 22, User: "ops", HasPassword: true},
		{ID: "h-2", Name: "prod-db-01", Group: "生产", Address: "10.0.1.11", Port: 22, User: "ops", HasPassword: true},
		{ID: "h-3", Name: "staging-web-01", Group: "预发", Address: "10.0.2.20", Port: 22, User: "dev", HasPassword: true},
	}
	sessions := []pluginapi.SSHConnectionRef{}
	sideH.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		if method == pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts:      hosts,
				TotalHosts: len(hosts),
				Sessions:   sessions,
			}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	mounts := 0

	tt, unmount := mountSidebarTestView(320, 760, func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		mounts++
		BuildSidebar(sideH.view())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if mounts != 1 {
		t.Fatalf("期望首帧仅挂载 1 次，实际=%d", mounts)
	}
	if !tt.HasText("prod-api-01") || !tt.HasText("staging-web-01") {
		t.Fatalf("初始主机列表未渲染，texts=%v", tt.Texts())
	}

	// 聚焦搜索框并连续输入，验证实时过滤且绝不丢焦。
	if err := tt.Click(mZH.SshHostsSearchPlaceholder()); err != nil {
		t.Fatalf("聚焦搜索框失败: %v", err)
	}
	tt.Frame()
	if node, ok := tt.AccessNamed(mZH.SshHostsSearchPlaceholder()); !ok || !node.Focused {
		t.Fatalf("搜索框应处于聚焦状态，ok=%v node=%+v", ok, node)
	}

	tt.Type("prod")
	tt.Frame()
	if !tt.HasText("prod-api-01") || !tt.HasText("prod-db-01") || tt.HasText("staging-web-01") {
		t.Fatalf("输入 prod 后过滤结果不符，texts=%v", tt.Texts())
	}
	if node, ok := tt.AccessNamed(mZH.SshHostsSearchPlaceholder()); !ok || !node.Focused {
		t.Fatalf("输入 prod 后搜索框丢失焦点，ok=%v node=%+v", ok, node)
	}

	// 模拟后台列表刷新 + 新主机保存 + 连接状态变更，验证搜索框绝不重建、绝不丢失焦点。
	hosts = append(hosts, pluginapi.SSHHostView{
		ID: "h-4", Name: "prod-cache-01", Group: "生产", Address: "10.0.1.12", Port: 22, User: "ops", HasPassword: true,
	})
	sessions = []pluginapi.SSHConnectionRef{
		{ConnectionID: "conn-api", HostID: "h-1", HostName: "prod-api-01", User: "ops", Addr: "10.0.1.10:22", Connected: true},
	}
	sideH.emit(topicConnected, map[string]any{
		"activeConnectionId": "conn-api",
		"session":            sessions[0],
		"refresh":            true,
	})
	tt.Frame()

	if mounts != 1 {
		t.Fatalf("刷新列表与连接状态变更不得重建侧栏，mounts=%d", mounts)
	}
	if !tt.HasText("prod-cache-01") {
		t.Fatalf("刷新后新增匹配主机 prod-cache-01 应即时出现，texts=%v", tt.Texts())
	}
	if node, ok := tt.AccessNamed(mZH.SshHostsSearchPlaceholder()); !ok || !node.Focused {
		t.Fatalf("列表刷新与连接状态变更后搜索框丢失焦点，ok=%v node=%+v", ok, node)
	}

	// 继续追加关键字精确匹配并触发明暗渐变、减弱动效与英文热切，验证零重建且焦点持续保持。
	tt.Type("-db")
	tt.Frame()
	if !tt.HasText("prod-db-01") || tt.HasText("prod-api-01") {
		t.Fatalf("追加 -db 后过滤结果不符，texts=%v", tt.Texts())
	}

	darkSig.Set(true)
	tt.Advance(60 * time.Millisecond)
	tt.Advance(240 * time.Millisecond)
	reducedSig.Set(true)
	tt.Frame()

	if mounts != 1 {
		t.Fatalf("明暗主题与减弱动效热切不得重建侧栏，mounts=%d", mounts)
	}
	if node, ok := tt.AccessNamed(mZH.SshHostsSearchPlaceholder()); !ok || !node.Focused {
		t.Fatalf("主题切换期间搜索框丢失焦点，ok=%v node=%+v", ok, node)
	}

	tt.SetLocale("en")
	tt.Frame()
	if mounts != 1 {
		t.Fatalf("语言热切不得重建侧栏，mounts=%d", mounts)
	}
	enSearchPh := locales.In("en").SshHostsSearchPlaceholder()
	if node, ok := tt.AccessNamed(enSearchPh); !ok || !node.Focused {
		t.Fatalf("切换英文后搜索框应保留焦点且占位符同步更新，ok=%v node=%+v", ok, node)
	}

	// 输入无命中关键字展示本地化无匹配提示，再按 Esc 清空并恢复列表。
	tt.Type("zzz-none")
	tt.Frame()
	if !tt.HasText(locales.In("en").ToolSummaryMatchNotFound()) {
		t.Fatalf("英文无命中应显示 %q，texts=%v", locales.In("en").ToolSummaryMatchNotFound(), tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !tt.HasText("staging-web-01") {
		t.Fatalf("按 Esc 清空搜索后应恢复全部主机，texts=%v", tt.Texts())
	}
	assertSidebarCleanSignals(t, tt)
}

func TestSidebarKeyboardNavWorkspaceSyncContextMenuAndDeleteConfirm(t *testing.T) {
	mZH := locales.In("zh-Hans")
	winID := "win-sidebar-kb-sync"
	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})
	pageH := newFakeSSHPageHarness(winID)

	hosts := []pluginapi.SSHHostView{
		{ID: "h-a", Name: "alpha-node", Group: "核心", Address: "10.1.0.1", Port: 22, User: "ops", HasPassword: true},
		{ID: "h-b", Name: "beta-node", Group: "核心", Address: "10.1.0.2", Port: 22, User: "ops", HasPassword: true},
	}
	sessions := []pluginapi.SSHConnectionRef{
		{ConnectionID: "conn-a", HostID: "h-a", HostName: "alpha-node", User: "ops", Addr: "10.1.0.1:22", Connected: true},
	}
	var removedIDs []string
	var toggledIDs []string
	var connectedHostIDs []string
	pinnedHosts := map[string]bool{}
	collapsedGroups := map[string]bool{}

	handler := func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts:              hosts,
				TotalHosts:         len(hosts),
				Sessions:           sessions,
				ActiveConnectionID: sessions[0].ConnectionID,
			}), nil
		case pluginapi.TerminalSessionRPCConnect:
			var req pluginapi.SSHConnectRequest
			_ = json.Unmarshal(args, &req)
			connectedHostIDs = append(connectedHostIDs, req.HostID)
			newSess := pluginapi.SSHConnectionRef{
				ConnectionID: "conn-" + req.HostID,
				HostID:       req.HostID,
				HostName:     "beta-node",
				User:         "ops",
				Addr:         "10.1.0.2:22",
				Connected:    true,
			}
			sessions = append(sessions, newSess)
			return marshalJSON(pluginapi.SSHConnectResponse{Session: newSess}), nil
		case rpcMethodSSHUIPrefs:
			var req sshUIPrefsRequest
			_ = json.Unmarshal(args, &req)
			switch req.Op {
			case "toggle_pin":
				toggledIDs = append(toggledIDs, req.HostID)
				if pinnedHosts[req.HostID] {
					delete(pinnedHosts, req.HostID)
				} else {
					pinnedHosts[req.HostID] = true
				}
			case "set_group_collapsed":
				if req.Collapsed != nil {
					if *req.Collapsed {
						collapsedGroups[req.GroupKey] = true
					} else {
						delete(collapsedGroups, req.GroupKey)
					}
				}
			}
			return marshalJSON(sshUIPrefsResponse{
				PinnedHostIDs:   setToSlice(pinnedHosts),
				CollapsedGroups: setToSlice(collapsedGroups),
			}), nil
		case pluginapi.TerminalSessionRPCRemoveHost:
			var req pluginapi.SSHHostRemoveRequest
			_ = json.Unmarshal(args, &req)
			removedIDs = append(removedIDs, req.HostID)
			var next []pluginapi.SSHHostView
			for _, item := range hosts {
				if item.ID != req.HostID {
					next = append(next, item)
				}
			}
			hosts = next
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true, Refresh: true}), nil
		case pluginapi.TerminalSessionRPCAction:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}
	sideH.rpcHandler = handler
	pageH.rpcHandler = handler

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(1280, 760, func() {
		bindSidebarTestTheme(darkSig, true)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
				BuildSidebar(sideH.view())
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				BuildPage(pageH.view(), pageH.deps())
			})
		})
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	ws := sshWorkspaces["win:"+winID]
	if ws == nil {
		t.Fatal("共享工作区未按 WindowID 创建")
	}

	// 1. 聚焦搜索框，使用方向键 Down 导航到 beta-node，按 Enter 经共享工作区通知 BuildPage 建连并实时同步主舞台终端。
	if err := tt.Click(mZH.SshHostsSearchPlaceholder()); err != nil {
		t.Fatalf("聚焦搜索框失败: %v", err)
	}
	tt.Frame()
	// 初始活跃连接对应 h-a，向下一次选中未连接主机 h-b：严禁出现两行同时高亮。
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if ws.selectedHostID != "h-b" {
		t.Fatalf("按 Down 应选中 h-b，实际=%q", ws.selectedHostID)
	}
	if !isHostRowActive(ws, "h-b") || isHostRowActive(ws, "h-a") {
		t.Fatalf("键盘选中未连接主机 h-b 时仅 h-b 应高亮，h-a=%v h-b=%v", isHostRowActive(ws, "h-a"), isHostRowActive(ws, "h-b"))
	}
	// 向上回到 h-a，再向下回到 h-b，按 Enter 连接 h-b。
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if ws.selectedHostID != "h-a" {
		t.Fatalf("按 Up 应回到 h-a，实际=%q", ws.selectedHostID)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()

	if len(connectedHostIDs) != 1 || connectedHostIDs[0] != "h-b" {
		t.Fatalf("按 Enter 应仅发起 1 次对 h-b 的建连，实际=%v", connectedHostIDs)
	}
	if ws.activeConnID != "conn-h-b" || !tt.HasText("TERM:conn-h-b") {
		t.Fatalf("主舞台应实时切换至新连接 conn-h-b，active=%q texts=%v", ws.activeConnID, tt.Texts())
	}

	// 2. 点击已连主机 alpha-node，直接切回主舞台已有连接而不重复 connect。
	if err := tt.Click("alpha-node"); err != nil {
		t.Fatalf("点击 alpha-node 失败: %v", err)
	}
	tt.Frame()
	if len(connectedHostIDs) != 1 {
		t.Fatalf("点击已连接主机不应重复触发 connect，connected=%v", connectedHostIDs)
	}
	if ws.activeConnID != "conn-a" || !tt.HasText("TERM:conn-a") {
		t.Fatalf("点击已连接主机应同步切焦至 conn-a，active=%q texts=%v", ws.activeConnID, tt.Texts())
	}

	// 3. 悬停 beta-node，测试行内收藏按钮（稳定按钮切换收藏）与右键上下文菜单（删除二次确认取消与确认）。
	rRow, ok := tt.Find("beta-node")
	if !ok {
		t.Fatalf("未找到 beta-node 行，texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: rRow.X + rRow.W/2, Y: rRow.Y + rRow.H/2})
	tt.Frame()
	if err := tt.Click(mZH.ModelMenuFavoriteTooltip()); err != nil {
		t.Fatalf("点击行内收藏按钮失败: %v", err)
	}
	tt.Frame()
	if len(toggledIDs) != 1 || toggledIDs[0] != "h-b" {
		t.Fatalf("行内收藏应调用 ssh.ui_prefs toggle_pin(h-b)，实际=%v", toggledIDs)
	}
	if !tt.HasText(mZH.SidebarSectionPinned()) {
		t.Fatalf("收藏后应出现置顶/收藏分组，texts=%v", tt.Texts())
	}

	// 右键在 beta-node 弹出上下文菜单并点击「删除主机」→ 先取消不删，再确认删除。
	if err := tt.RightClick("beta-node"); err != nil {
		t.Fatalf("右键 beta-node 弹出上下文菜单失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.SshHostDelete()) || !tt.HasText(mZH.SshHostEditTitle()) {
		t.Fatalf("右键上下文菜单应包含编辑与删除项，texts=%v", tt.Texts())
	}
	if err := tt.Click(mZH.SshHostDelete()); err != nil {
		t.Fatalf("点击上下文菜单删除项失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.CommonCancel()) {
		t.Fatalf("删除主机必须先弹二次确认框，texts=%v", tt.Texts())
	}
	// 先点取消：不触发 remove_host。
	if err := tt.Click(mZH.CommonCancel()); err != nil {
		t.Fatalf("点击删除确认取消失败: %v", err)
	}
	tt.Frame()
	if len(removedIDs) != 0 || !tt.HasText("beta-node") {
		t.Fatalf("取消删除不应调用 remove_host，removed=%v texts=%v", removedIDs, tt.Texts())
	}

	// 再次右键打开删除确认并确认删除。
	if err := tt.RightClick("beta-node"); err != nil {
		t.Fatalf("再次右键 beta-node 失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.SshHostDelete()); err != nil {
		t.Fatalf("再次点击上下文菜单删除项失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.SshHostDelete()); err != nil {
		t.Fatalf("点击确认删除按钮失败: %v", err)
	}
	tt.Frame()
	if len(removedIDs) != 1 || removedIDs[0] != "h-b" {
		t.Fatalf("确认删除应调用 remove_host(h-b)，实际=%v", removedIDs)
	}
	if _, stillInVault := ws.FindHost("h-b"); stillInVault {
		t.Fatal("删除后工作区主机库不应再包含 h-b")
	}
	if tt.HasText("ops@10.1.0.2:22") || tt.HasText(mZH.SidebarSectionPinned()) {
		t.Fatalf("删除后 beta-node 应立即从主机树与收藏分组移除，texts=%v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "secret") {
			t.Fatalf("侧栏绝不得出现敏感凭据文本: %q", txt)
		}
	}
	assertSidebarCleanSignals(t, tt)
}

func TestSidebarPaginatesAllHostsWithoutTruncatingOver200(t *testing.T) {
	winID := "win-sidebar-paginate-all"
	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})

	const total = pluginapi.MaxViewListLimit + 5
	allHosts := make([]pluginapi.SSHHostView, total)
	for i := range total {
		id := "h-" + strings.Repeat("0", 3-len(itoaSmall(i))) + itoaSmall(i)
		allHosts[i] = pluginapi.SSHHostView{
			ID: id, Name: "node-" + id, Address: "10.9.0.1", Port: 22, User: "ops", HasPassword: true,
		}
	}
	var offsets []int
	sideH.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		if method != pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
		var req pluginapi.TerminalSessionStateRequest
		_ = json.Unmarshal(args, &req)
		offsets = append(offsets, req.Offset)
		limit := req.Limit
		if limit <= 0 {
			limit = pluginapi.MaxViewListLimit
		}
		start := min(req.Offset, len(allHosts))
		end := min(start+limit, len(allHosts))
		return marshalJSON(pluginapi.TerminalSessionStateResponse{
			Hosts:      allHosts[start:end],
			TotalHosts: len(allHosts),
		}), nil
	}

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(320, 760, func() {
		bindSidebarTestTheme(darkSig, true)
		BuildSidebar(sideH.view())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	ws := sshWorkspaces["win:"+winID]
	if ws == nil || len(ws.hosts) != total {
		t.Fatalf("侧栏翻页加载应汇聚全部 %d 台主机且不得被单页 200 条截断，got=%d offsets=%v", total, len(ws.hosts), offsets)
	}
	if len(offsets) < 2 || offsets[0] != 0 || offsets[1] != pluginapi.MaxViewListLimit {
		t.Fatalf("应发起两页分页请求 offset=[0,%d]，实际=%v", pluginapi.MaxViewListLimit, offsets)
	}
	assertSidebarCleanSignals(t, tt)
}

func TestSidebarUIPrefsAsyncOrderingAndCollapseRollback(t *testing.T) {
	winID := "win-sidebar-uiprefs-guard"
	sideH := newFakeSidebarHarness(winID)
	sideH.initCtx = marshalJSON(sidebarInitContext{ReducedMotion: true})
	hosts := []pluginapi.SSHHostView{
		{ID: "h-1", Name: "prod-1", Group: "prod", Address: "10.0.0.1", Port: 22, User: "ops", HasPassword: true},
		{ID: "h-2", Name: "ops-1", Group: "ops", Address: "10.0.0.2", Port: 22, User: "ops", HasPassword: true},
	}

	var deferredGet func()
	var failCollapse bool
	v := sideH.view()
	baseCall := v.Call
	sideH.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{Hosts: hosts, TotalHosts: len(hosts)}), nil
		case rpcMethodSSHUIPrefs:
			var req sshUIPrefsRequest
			_ = json.Unmarshal(args, &req)
			if req.Op == "set_group_collapsed" && failCollapse {
				return nil, errors.New("kv write failed")
			}
			return marshalJSON(sshUIPrefsResponse{Version: 1}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}
	v.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcMethodSSHUIPrefs {
			var req sshUIPrefsRequest
			if json.Unmarshal(args, &req) == nil && req.Op == "get" && deferredGet == nil {
				deferredGet = func() {
					done(marshalJSON(sshUIPrefsResponse{Version: 1}), nil)
				}
				return
			}
		}
		baseCall(method, args, done)
	}

	darkSig := ui.NewSignal(false)
	tt, unmount := mountSidebarTestView(320, 760, func() {
		bindSidebarTestTheme(darkSig, true)
		BuildSidebar(v)
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	if deferredGet == nil {
		t.Fatal("挂载侧栏应发出初始 ssh.ui_prefs get 请求")
	}

	ws := sshWorkspaces["win:"+winID]
	if ws == nil {
		t.Fatal("共享工作区未创建")
	}

	// 1. 高版本偏好事件先到达，随后过期 get 与低版本事件均不得回写覆盖置顶态。
	sideH.emit(topicUIPrefsUpdated, marshalJSON(sshUIPrefsResponse{
		Version:       2,
		PinnedHostIDs: []string{"h-1"},
	}))
	tt.Frame()
	deferredGet()
	tt.Frame()
	sideH.emit(topicUIPrefsUpdated, marshalJSON(sshUIPrefsResponse{
		Version:       1,
		PinnedHostIDs: []string{},
	}))
	tt.Frame()
	if !ws.pinnedHosts["h-1"] {
		t.Fatalf("过期 get 或低版本事件不应覆盖已同步的置顶主机，pinned=%v", ws.pinnedHosts)
	}

	// 2. 分组折叠写 RPC 失败时必须回滚本地乐观折叠态并上报错误。
	failCollapse = true
	if err := tt.Click("ops"); err != nil {
		t.Fatalf("点击 ops 分组标题失败: %v", err)
	}
	tt.Frame()
	if ws.collapsedGroups["grp-ops"] {
		t.Fatalf("set_group_collapsed 失败后必须回滚乐观折叠态，collapsed=%v", ws.collapsedGroups)
	}
	if !strings.Contains(ws.errorSig.Peek(), "kv write failed") {
		t.Fatalf("set_group_collapsed 失败应通过 errorSig 提示错误，got=%q", ws.errorSig.Peek())
	}
	assertSidebarCleanSignals(t, tt)
}

func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// host_test.go 脱离完整 *shell.app 独立验证 ssh.Host 的服务单例与 Close 幂等拒新任务、
// AuthorizeLocalDir/RevokePluginBefore、PendingApprovals 摘要、BuildTerminalTheme/TerminalFont
// 以及按租约与实例代际定向投递宿主实时事件。
package ssh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	"plume/internal/infra/locales"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func newStandaloneAppAndRT(t *testing.T, dispatch func(func())) (*state.App, *state.Runtime, string) {
	t.Helper()
	dataDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Dispatch: dispatch,
	})
	a := &state.App{
		DataDir: dataDir,
		RT:      rt,
		Prefs:   state.DefaultPreferences(),
	}
	t.Cleanup(func() {
		rt.Close(time.Second, nil, nil)
	})
	return a, rt, dataDir
}

func TestHostEnsureServiceIdempotentAndCloseRejectsNewWork(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	if h.Service() != nil {
		t.Fatal("新构造的 Host 在未调用 EnsureService 前 Service 应为 nil")
	}

	const workers = 8
	results := make([]*sshhost.Service, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx] = h.EnsureService(dataDir)
		}(i)
	}
	wg.Wait()

	svc := results[0]
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil 特权 SSH 宿主服务")
	}
	for i, got := range results {
		if got != svc {
			t.Fatalf("并发 EnsureService[%d] 返回了不同实例: got=%p want=%p", i, got, svc)
		}
	}
	if h.Service() != svc {
		t.Fatal("Service() 应返回已发布的单例")
	}

	// Close 必须幂等，且关闭后所有新建/授权/批处理/选择任务均被明确拒绝。
	h.Close()
	h.Close()

	if h.Service() != nil {
		t.Fatal("Close 后 Service() 必须为 nil")
	}
	if got := h.EnsureService(dataDir); got != nil {
		t.Fatalf("Close 后 EnsureService 严禁重建服务，got=%p", got)
	}
	if err := h.AuthorizeLocalDir(opsssh.PluginID, dataDir); !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 AuthorizeLocalDir 应返回 ErrServiceClosed，got=%v", err)
	}
	if items := h.PendingApprovals(); len(items) != 0 {
		t.Fatalf("Close 后 PendingApprovals 应为空，got=%+v", items)
	}

	pickErrCh := make(chan error, 1)
	h.PickLocalPathAsync(opsssh.PluginID, false, func(_ string, err error) {
		pickErrCh <- err
	})
	if err := <-pickErrCh; !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 PickLocalPathAsync 应返回 ErrServiceClosed，got=%v", err)
	}

	var deps viewsssh.Deps
	tt := ui.NewTester(func() {
		deps = h.NativeDeps(pluginsurface.View{PluginID: opsssh.PluginID})
	}, 640, 480)
	t.Cleanup(tt.Close)
	tt.Frame()
	if _, err := deps.AuthorizeDroppedFiles([]string{dataDir}); !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 AuthorizeDroppedFiles 应返回 ErrServiceClosed，got=%v", err)
	}
	if _, err := deps.PrepareBatch([]string{"h1"}, "uptime"); !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 PrepareBatch 应返回 ErrServiceClosed，got=%v", err)
	}
	exportErrCh := make(chan error, 1)
	deps.ExportTemplate(dataDir, func(_ string, err error) { exportErrCh <- err })
	if err := <-exportErrCh; !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 ExportTemplate 应返回 ErrServiceClosed，got=%v", err)
	}
	batchErrCh := make(chan error, 1)
	deps.ExecuteBatch(viewsssh.BatchSnapshot{ID: "b1"}, func(_ []viewsssh.BatchResult, err error) { batchErrCh <- err })
	if err := <-batchErrCh; !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("Close 后 ExecuteBatch 应返回 ErrServiceClosed，got=%v", err)
	}
	assertNoReactiveIssues(t, tt)
}

func TestHostAuthorizeLocalDirAndRevokePluginBefore(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)

	authDir := t.TempDir()
	// 服务尚未初始化时应明确返回 ErrServiceUnavailable，不惰性创建。
	if err := h.AuthorizeLocalDir(opsssh.PluginID, authDir); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("未初始化时 AuthorizeLocalDir 应返回 ErrServiceUnavailable，got=%v", err)
	}
	if h.Service() != nil {
		t.Fatal("AuthorizeLocalDir 失败时不得惰性初始化 sshhost.Service")
	}

	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	regularFile := filepath.Join(authDir, "note.txt")
	if err := os.WriteFile(regularFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(t.TempDir(), "dir-link")
	if err := os.Symlink(authDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	if err := h.AuthorizeLocalDir(opsssh.PluginID, regularFile); err == nil {
		t.Fatal("AuthorizeLocalDir 应拒绝常规文件")
	}
	if err := h.AuthorizeLocalDir(opsssh.PluginID, symlinkDir); err == nil {
		t.Fatal("AuthorizeLocalDir 应拒绝符号链接目录")
	}
	if err := h.AuthorizeLocalDir(opsssh.PluginID, authDir); err != nil {
		t.Fatalf("AuthorizeLocalDir 合法目录失败: %v", err)
	}
	if _, err := svc.ValidateAuthorizedDir(opsssh.PluginID, authDir); err != nil {
		t.Fatalf("已授权目录应通过 ValidateAuthorizedDir: %v", err)
	}

	// 借用一个终端中继以验证 RevokePluginBefore(disabled=true) 同步停泵回收。
	pty := newFakeTerminalPTY()
	t.Cleanup(func() { _ = pty.Close() })
	relayed := mgr.BorrowTerminalRelay(opsssh.PluginID, "conn-revoke-1", pty)
	t.Cleanup(func() { _ = relayed.Close() })

	// 仅撤销旧代际（disabled=false）保留授权目录。
	h.RevokePluginBefore(opsssh.PluginID, 1, false)
	if _, err := svc.ValidateAuthorizedDir(opsssh.PluginID, authDir); err != nil {
		t.Fatalf("disabled=false 不应清空目录授权: %v", err)
	}

	// 停用插件（disabled=true）须清空目录授权并停止该插件名下全部终端读泵。
	h.RevokePluginBefore(opsssh.PluginID, 2, true)
	if _, err := svc.ValidateAuthorizedDir(opsssh.PluginID, authDir); err == nil {
		t.Fatal("disabled=true 后授权目录必须被撤销")
	}
	eofCh := make(chan error, 1)
	go func() {
		_, err := relayed.Read(make([]byte, 8))
		eofCh <- err
	}()
	select {
	case err := <-eofCh:
		if err == nil {
			t.Fatal("停用撤销读泵后旧中继读端应返回 EOF/错误")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待停用撤销读泵唤醒超时")
	}
}

func TestHostPendingApprovalsFormattingAndTruncation(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	h := New(Deps{App: a, RT: rt, DataDir: dataDir})
	t.Cleanup(h.Close)

	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}
	if got := h.PendingApprovals(); len(got) != 0 {
		t.Fatalf("无审批单时 PendingApprovals 应为空，got=%+v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd47 := strings.Repeat("甲", maxApprovalCommandPreviewRunes-1)
	cmd48 := strings.Repeat("乙", maxApprovalCommandPreviewRunes)
	cmd49 := strings.Repeat("重", maxApprovalCommandPreviewRunes+1)
	reqs := []sshhost.ApprovalRequest{
		{
			ApprovalID:      "a47",
			SessionID:       "sess-47",
			Lease:           sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 1},
			ConnectionID:    "conn-47",
			HostID:          "host-47",
			HostName:        "  Prod-47  ",
			ProposedCommand: "  " + cmd47 + "  ",
		},
		{
			ApprovalID:      "a48",
			SessionID:       "sess-48",
			Lease:           sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 1},
			ConnectionID:    "conn-48",
			HostID:          "host-48",
			HostName:        "Prod-48",
			ProposedCommand: "  " + cmd48 + "  ",
		},
		{
			ApprovalID:      "a49",
			SessionID:       "sess-49",
			Lease:           sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 1},
			ConnectionID:    "conn-49",
			HostID:          "host-49",
			HostName:        "Prod-49",
			ProposedCommand: "  " + cmd49 + "  ",
		},
		{
			ApprovalID:      "a-fallback",
			SessionID:       "sess-fb",
			Lease:           sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 1},
			ConnectionID:    "conn-fb",
			HostID:          "  host-fallback  ",
			HostName:        "   ",
			ProposedCommand: "  systemctl status nginx  ",
		},
	}
	doneChs := make([]chan struct{}, len(reqs))
	for i, req := range reqs {
		ch := make(chan struct{})
		doneChs[i] = ch
		r := req
		go func() {
			defer close(ch)
			_, _, _ = svc.Gate().Request(ctx, r)
		}()
	}

	deadline := time.Now().Add(2 * time.Second)
	for svc.Gate().PendingCount() < len(reqs) {
		if time.Now().After(deadline) {
			t.Fatalf("等待 %d 条待审批单入队超时，当前 count=%d", len(reqs), svc.Gate().PendingCount())
		}
		time.Sleep(5 * time.Millisecond)
	}

	items := h.PendingApprovals()
	if len(items) != len(reqs) {
		t.Fatalf("PendingApprovals 应返回 %d 条摘要，got=%d", len(reqs), len(items))
	}
	byID := map[string]PendingApprovalItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if it47 := byID["ssh-apr-a47"]; it47.ID != "ssh-apr-a47" || it47.SessionID != "sess-47" || it47.Title != "Prod-47: "+cmd47 {
		t.Fatalf("47 码点命令不应截断且应裁剪空白: got=%+v", it47)
	}
	if it48 := byID["ssh-apr-a48"]; it48.ID != "ssh-apr-a48" || it48.SessionID != "sess-48" || it48.Title != "Prod-48: "+cmd48 {
		t.Fatalf("48 码点临界命令不应截断: got=%+v", it48)
	}
	want49 := "Prod-49: " + strings.Repeat("重", maxApprovalCommandPreviewRunes-1) + "…"
	if it49 := byID["ssh-apr-a49"]; it49.ID != "ssh-apr-a49" || it49.SessionID != "sess-49" || it49.Title != want49 {
		t.Fatalf("49 码点命令应截断为前 47 码点加省略号: got=%+v wantTitle=%q", it49, want49)
	}
	if itFB := byID["ssh-apr-a-fallback"]; itFB.ID != "ssh-apr-a-fallback" || itFB.SessionID != "sess-fb" || itFB.Title != "host-fallback: systemctl status nginx" {
		t.Fatalf("缺失或空白 HostName 应回退去空白 HostID: got=%+v", itFB)
	}

	cancel()
	for _, ch := range doneChs {
		<-ch
	}
	if got := h.PendingApprovals(); len(got) != 0 {
		t.Fatalf("取消后 PendingApprovals 应清空，got=%+v", got)
	}
}

func TestHostBuildTerminalThemeAndTerminalFont(t *testing.T) {
	lightPal := theme.Compute(false, s.Color{}, 0)
	darkPal := theme.Compute(true, s.Color{}, 1)
	lightSig := ui.NewSignal(lightPal)
	darkSig := ui.NewSignal(darkPal)

	lightTh := BuildTerminalTheme(lightSig)
	darkTh := BuildTerminalTheme(darkSig)
	if lightTh == nil || darkTh == nil {
		t.Fatal("BuildTerminalTheme 不应返回 nil")
	}
	if lightTh.Background == darkTh.Background || lightTh.Foreground == darkTh.Foreground {
		t.Fatalf("明暗主题终端背景/前景色应随色板区分: light=%+v dark=%+v", lightTh, darkTh)
	}

	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	a.Prefs.CodeFontSize = 15

	pluginRT := pluginruntime.New(dataDir, nil)
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	h := New(Deps{
		App:           a,
		RT:            rt,
		DataDir:       dataDir,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
	})
	t.Cleanup(h.Close)

	spec := h.TerminalFont(opsssh.PluginID)
	if spec.Family == "" || spec.Size != 15 {
		t.Fatalf("未设置插件 KV 时应采用全局代码字号 15，got=%+v", spec)
	}
	tf := spec.TerminalFont()
	if tf.Family != spec.Family || tf.Size != 15 || tf.LineHeight != 1.2 {
		t.Fatalf("TerminalFont 转换不符合预期: %+v", tf)
	}

	// 插件 KV 字号覆写优先于全局代码字号。
	if err := pluginRT.WritePluginStoreKey(opsssh.PluginID, opsssh.SettingsKVKey, json.RawMessage(`{"terminalFontSize":18}`)); err != nil {
		t.Fatalf("写入插件 KV 字号失败: %v", err)
	}
	if got := h.TerminalFont(opsssh.PluginID); got.Size != 18 {
		t.Fatalf("插件 KV 字号 18 应覆盖全局字号，got=%+v", got)
	}

	// 越界非法 KV 字号应被忽略并回退。
	if err := pluginRT.WritePluginStoreKey(opsssh.PluginID, opsssh.SettingsKVKey, json.RawMessage(`{"terminalFontSize":999}`)); err != nil {
		t.Fatalf("写入非法插件 KV 字号失败: %v", err)
	}
	if got := h.TerminalFont(opsssh.PluginID); got.Size != 15 {
		t.Fatalf("非法插件 KV 字号应回退至全局字号 15，got=%+v", got)
	}

	// 零值宿主（无 App）回退至默认字体族 monospace 与 DefaultTerminalFontSize。
	bare := New(Deps{DataDir: dataDir})
	t.Cleanup(bare.Close)
	if got := bare.TerminalFont(opsssh.PluginID); got.Family != "monospace" || got.Size != float32(opsssh.DefaultTerminalFontSize) {
		t.Fatalf("无 App 回退字体规格不符合预期: got=%+v", got)
	}
}

func TestDispatchHostEventTargetsMatchingGenerationOnly(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	pluginRT := pluginruntime.New(dataDir, nil)
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)

	h := New(Deps{
		App:           a,
		RT:            rt,
		DataDir:       dataDir,
		Manager:       mgr,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
	})
	t.Cleanup(h.Close)
	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}
	pluginRT.BindExtendedCapabilities(capext.Deps{DataDir: dataDir, SSHHost: svc})

	manifest, run := opsssh.ContractSpec(pluginapi.Identity{ID: opsssh.PluginID, Version: "1.0.0"})
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: run,
	}); err != nil {
		t.Fatalf("注册内置 ssh 插件失败: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(context.Background(), opsssh.PluginID, true); err != nil {
		t.Fatalf("启用 ssh 插件失败: %v", err)
	}

	evCh := make(chan string, 8)
	if err := mgr.RegisterNativeView(
		pluginui.NativeViewKey{PluginID: opsssh.PluginID, Slot: pluginapi.UISlotPage, SlotID: opsssh.RailPageID},
		func(v pluginsurface.View) {
			if v.Subscribe != nil {
				unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
					evCh <- topic + ":" + string(payload)
				})
				ui.OnCleanup(unsub)
			}
		},
	); err != nil {
		t.Fatalf("注册测试原生页视图失败: %v", err)
	}

	// 未挂载前与空参数必须安全丢弃，不缓存。
	dispatchHostEvent(nil, nil, sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 1}, "metrics", map[string]any{"cpu": 1})
	dispatchHostEvent(mgr, func() *pluginruntime.Runtime { return pluginRT }, sshhost.Lease{}, "metrics", map[string]any{"cpu": 2})

	adapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{{
				PluginID: opsssh.PluginID,
				Origin:   "builtin",
				Slot: pluginapi.UISlotDecl{
					Kind: pluginapi.UISlotPage,
					ID:   opsssh.RailPageID,
				},
			}}
		},
	})
	pal := theme.Compute(false, s.Color{}, 0)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildRailPage(locales.Messages{}, RailBadgeTarget, 800, 500)
	}, 800, 500)
	t.Cleanup(tt.Close)

	waitUntil(t, tt, "SSH 原生页进入活跃挂载快照", func() bool {
		snaps := mgr.ActiveNativeSurfaces(opsssh.PluginID)
		return len(snaps) == 1 && snaps[0].MountCommitted && pluginRT.InstanceGen(opsssh.PluginID) > 0
	})
	liveGen := pluginRT.InstanceGen(opsssh.PluginID)

	// 不匹配的旧实例代际事件必须被拦截丢弃。
	dispatchHostEvent(mgr, func() *pluginruntime.Runtime { return pluginRT }, sshhost.Lease{
		PluginID:    opsssh.PluginID,
		InstanceGen: liveGen + 99,
	}, "metrics", map[string]any{"stale": true})

	// 匹配当前租约与实例代际的事件必须准确送达页面订阅者。
	dispatchHostEvent(mgr, func() *pluginruntime.Runtime { return pluginRT }, sshhost.Lease{
		PluginID:    opsssh.PluginID,
		InstanceGen: liveGen,
	}, "metrics", map[string]any{"cpu": 42})

	waitUntil(t, tt, "匹配代际的宿主事件送达页面", func() bool { return len(evCh) > 0 })
	got := <-evCh
	if got != `metrics:{"cpu":42}` {
		t.Fatalf("收到的宿主事件不符合预期: got=%q", got)
	}
	select {
	case extra := <-evCh:
		t.Fatalf("跨代事件不应被投递，意外收到: %q", extra)
	default:
	}
	assertNoReactiveIssues(t, tt)
}

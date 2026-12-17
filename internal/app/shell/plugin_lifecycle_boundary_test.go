// plugin_lifecycle_boundary_test.go 验证关闭单页、旧实例迟到停止、停用整插件/快速重启用及应用退出四条职责边界，
// 核对浏览器标签页、SSH 远端连接租约、页面挂载与目录/设置页/对话可用工具的一致性。
package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"golang.org/x/crypto/ssh"

	deskweb "plume/internal/app/desktop/bridge/web"
	webops "plume/internal/app/shell/pluginops/web"
	"plume/internal/app/state"
	"plume/internal/core/session"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
)

func startBoundaryTestSSHServer(t *testing.T) (host string, port int, fp, keyType string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ssh key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new ssh signer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh: %v", err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	})
	go func() {
		for {
			raw, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			mu.Lock()
			conns = append(conns, raw)
			mu.Unlock()
			go func(c net.Conn) {
				cfg := &ssh.ServerConfig{
					PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
						if string(pass) == "secret" {
							return &ssh.Permissions{}, nil
						}
						return nil, fmt.Errorf("bad password")
					},
				}
				cfg.AddHostKey(signer)
				sc, chans, reqs, sErr := ssh.NewServerConn(c, cfg)
				if sErr != nil {
					_ = c.Close()
					return
				}
				defer func() { _ = sc.Close() }()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					ch, chReqs, cErr := newChan.Accept()
					if cErr != nil {
						continue
					}
					go func(channel ssh.Channel, in <-chan *ssh.Request) {
						defer func() { _ = channel.Close() }()
						for req := range in {
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
						}
					}(ch, chReqs)
				}
			}(raw)
		}
	}()
	h, pStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split ssh addr: %v", err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("parse ssh port: %v", err)
	}
	return h, p, ssh.FingerprintSHA256(signer.PublicKey()), signer.PublicKey().Type()
}

func TestPluginLifecycleBoundaryReloadDisableReEnableAndExit(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://boundary.test/p1", "Boundary P1", "BODY_P1")
	drv.setPage("https://boundary.test/p2", "Boundary P2", "BODY_P2")
	pluginRT, webSvc := attachWebSurfacesRuntime(t, h, drv)
	sshSvc := h.app.ssh.Service()
	if sshSvc == nil {
		t.Fatal("expected initialized ssh service")
	}

	sess := seedTestSession(t, h, "插件职责边界联动验证", nil)
	h.app.sessions.OpenSession(sess.ID)
	waitSessionLoaded(t, h, sess.ID)
	sid := sess.ID

	sshSession, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{ParentID: sid, Owner: opsssh.PluginID})
	if err != nil {
		t.Fatal(err)
	}
	hasDialogToolPrefix := func(pluginID string) bool {
		reg := h.app.RT.Agent.Registry()
		filter := h.app.RT.Agent.SessionToolFilter()
		target := sid
		if pluginID == opsssh.PluginID {
			target = sshSession.ID
		}
		prefix := pluginID + "/"
		for _, def := range reg.DefinitionsForSession(target, target == sid, filter) {
			if strings.HasPrefix(def.Name, prefix) {
				return true
			}
		}
		return false
	}
	catalogStatus := func(pluginID string) string {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == pluginID {
				return e.Status
			}
		}
		return ""
	}

	// 1. 浏览器与 SSH 初始均启用，且目录快照、IsPluginEnabled 与对话可用工具三者一致。
	if catalogStatus(webbrowser.PluginID) != "enabled" || !h.app.actions.IsPluginEnabled(webbrowser.PluginID) || !hasDialogToolPrefix(webbrowser.PluginID) {
		t.Fatalf("browser initial state mismatch: catalog=%q enabled=%v tool=%v",
			catalogStatus(webbrowser.PluginID), h.app.actions.IsPluginEnabled(webbrowser.PluginID), hasDialogToolPrefix(webbrowser.PluginID))
	}
	if catalogStatus(opsssh.PluginID) != "enabled" || !h.app.actions.IsPluginEnabled(opsssh.PluginID) || !hasDialogToolPrefix(opsssh.PluginID) {
		t.Fatalf("ssh initial state mismatch: catalog=%q enabled=%v tool=%v",
			catalogStatus(opsssh.PluginID), h.app.actions.IsPluginEnabled(opsssh.PluginID), hasDialogToolPrefix(opsssh.PluginID))
	}

	// 2. 关闭单页仅清理单页挂载与该页检视，不影响插件启用态、对话工具与已有连接。
	browserPanelSurfID := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	if err := h.app.actions.OpenURL("https://boundary.test/p1", sid, false); err != nil {
		t.Fatalf("routeOpenURL p1: %v", err)
	}
	var seq1 uint64
	h.applyUntil("等待浏览器面板提交挂载", func() bool {
		_, _, seq, _, ok := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		if ok && seq > 0 && len(webSvc.BrowserManager().ListTabs(sid)) > 0 {
			seq1 = seq
			return true
		}
		return false
	})
	tabs := webSvc.BrowserManager().ListTabs(sid)
	toggleArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: tabs[0].ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, toggleArgs); err != nil {
		t.Fatalf("toggle_inspect(p1): %v", err)
	}
	var inspectDone <-chan struct{}
	h.applyUntil("等待检视轮询就绪", func() bool {
		_, done, ok := h.app.web.InspectPollerSnapshot(sid)
		if !ok || done == nil {
			return false
		}
		inspectDone = done
		return true
	})

	// 关闭单页（经 panelCtrl.Close 触发真实 cleanupPanelTab -> 取消单页检视 + UnmountNativeView）：不关闭插件、不移除对话工具。
	panelTabIDs := h.app.panelCtrl.MainTabIDsByKind(state.PanelTabKind(browserPanelSurfID))
	if len(panelTabIDs) == 0 {
		t.Fatal("expected mounted browser panel tab in panelCtrl")
	}
	for _, tid := range panelTabIDs {
		h.app.panelCtrl.Close(tid, true)
	}
	h.applyUntil("等待单页关闭完成原生视图卸载", func() bool {
		h.tester.Frame()
		return h.app.pluginUIMgr.NativeViewMountSeq(browserPanelSurfID) != seq1
	})
	select {
	case <-inspectDone:
	case <-time.After(2 * time.Second):
		t.Fatal("关闭单页后归属该页的检视轮询必须退出")
	}
	if !h.app.actions.IsPluginEnabled(webbrowser.PluginID) || !hasDialogToolPrefix(webbrowser.PluginID) {
		t.Fatal("关闭单页不得停用插件或移除对话工具")
	}

	// 2b. 真实活跃 SSH 连接跨代重载隔离：gen1 建连 → 重载换代 gen2 建新连 → gen1 迟到停止不得断掉 gen2 连接。
	ctx := context.Background()
	sshHostAddr, sshPort, sshFP, sshKeyType := startBoundaryTestSSHServer(t)
	pubHost, err := sshSvc.Store().Upsert(sshhost.HostInput{
		Name: "BoundaryBox", Address: sshHostAddr, Port: sshPort, User: "ops", AuthType: "password", Password: "secret",
	})
	if err != nil {
		t.Fatalf("ssh Store.Upsert: %v", err)
	}
	if err := sshSvc.Store().TrustHostKey(pubHost.Endpoint(), sshKeyType, sshFP); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	_, sshGen1Tag, err := pluginRT.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
		SurfaceID: "ext:" + opsssh.PluginID + ":" + opsssh.RailPageID, SlotID: opsssh.RailPageID, Kind: pluginapi.UISlotPage, MountSeq: 1,
	})
	if err != nil {
		t.Fatalf("MountUI ssh gen1: %v", err)
	}
	sshGen1 := pluginRT.InstanceGen(opsssh.PluginID)
	if sshGen1 == 0 {
		t.Fatal("expected ssh gen1 > 0")
	}
	// 通过真实 ops.ssh UI RPC -> capext CapSSH 能力链建连，验证生产 PluginLease 自动登记与热换代自动撤销。
	connectSSH := func(instGenTag string, mountSeq uint64) string {
		args, mErr := json.Marshal(pluginapi.SSHConnectRequest{HostID: pubHost.ID, Cols: 80, Rows: 24})
		if mErr != nil {
			t.Fatalf("marshal SSHConnectRequest: %v", mErr)
		}
		resp, rpcErr := pluginRT.Host().InvokeUIRPC(ctx, opsssh.PluginID, instGenTag, mountSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:" + opsssh.PluginID + ":" + opsssh.RailPageID,
			Method:    pluginapi.TerminalSessionRPCConnect,
			Args:      args,
		})
		if rpcErr != nil {
			t.Fatalf("ops.ssh RPC connect failed: %v", rpcErr)
		}
		var out pluginapi.SSHConnectResponse
		if uErr := json.Unmarshal(resp.Result, &out); uErr != nil || out.Session.ConnectionID == "" {
			t.Fatalf("unexpected SSHConnectResponse: raw=%s err=%v", string(resp.Result), uErr)
		}
		return out.Session.ConnectionID
	}
	conn1ID := connectSSH(sshGen1Tag, 1)
	ls1, ok := sshSvc.Pool().Get(conn1ID)
	if !ok || !ls1.Snapshot().Connected {
		t.Fatalf("expected gen1 live SSH session %q connected", conn1ID)
	}
	if err := pluginRT.Host().RestartPlugin(ctx, opsssh.PluginID); err != nil {
		t.Fatalf("RestartPlugin ssh: %v", err)
	}
	_, sshGen2Tag, err := pluginRT.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
		SurfaceID: "ext:" + opsssh.PluginID + ":" + opsssh.RailPageID, SlotID: opsssh.RailPageID, Kind: pluginapi.UISlotPage, MountSeq: 2,
	})
	if err != nil {
		t.Fatalf("MountUI ssh gen2: %v", err)
	}
	sshGen2 := pluginRT.InstanceGen(opsssh.PluginID)
	if sshGen2 <= sshGen1 {
		t.Fatalf("expected sshGen2 > sshGen1(%d), got %d", sshGen1, sshGen2)
	}
	conn2ID := connectSSH(sshGen2Tag, 2)
	ls2, ok := sshSvc.Pool().Get(conn2ID)
	if !ok || !ls2.Snapshot().Connected {
		t.Fatalf("expected gen2 live SSH session %q connected", conn2ID)
	}
	sshLease2 := sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: sshGen2}
	// RestartPlugin 停 gen1 已自动撤销 gen1 PluginLease；再补发迟到 ClearNativeMounts(gen1, gen2) 绝不误伤 gen2。
	h.app.pluginUIMgr.ClearNativeMounts(opsssh.PluginID, sshGen1, sshGen2)
	if ls1.Snapshot().Connected {
		t.Fatal("gen1 SSH connection must be automatically disconnected on RestartPlugin via PluginLease")
	}
	if !ls2.Snapshot().Connected {
		t.Fatal("gen2 SSH connection must stay connected after stale gen1 stop")
	}
	if liveSessions, sErr := sshSvc.ListSessions(sshLease2); sErr != nil || len(liveSessions) != 1 || liveSessions[0].ConnectionID != ls2.ID {
		t.Fatalf("gen2 live SSH session should remain usable, got sessions=%+v err=%v", liveSessions, sErr)
	}

	// 3. 重新打开浏览器面板后停用整插件（含重复停用幂等）：目录、设置页偏好、对话工具、页面与设备资源全部清空，
	// 且停用窗口内 ClearNativeMounts -> watchUI 必须命中实时 CatalogVersion 绝不误重挂（MountSeq 不得前进）。
	if err := h.app.actions.OpenURL("https://boundary.test/p1", sid, false); err != nil {
		t.Fatalf("re-open browser panel before disable: %v", err)
	}
	h.applyUntil("等待停用前浏览器原生面板提交挂载", func() bool {
		h.tester.Frame()
		_, genTag, _, isNative, mounted := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		return mounted && isNative && genTag != ""
	})
	seqBeforeDisable := h.app.pluginUIMgr.CurrentMountSeq()
	authDir := t.TempDir()
	if err := sshSvc.AuthorizeLocalDir(opsssh.PluginID, authDir); err != nil {
		t.Fatalf("AuthorizeLocalDir: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(ctx, webbrowser.PluginID, false); err != nil {
		t.Fatalf("disable browser: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(ctx, webbrowser.PluginID, false); err != nil {
		t.Fatalf("duplicate disable browser: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(ctx, opsssh.PluginID, false); err != nil {
		t.Fatalf("disable ssh: %v", err)
	}
	h.applyUntil("整插件停用后状态与偏好同步收敛", func() bool {
		h.tester.Frame()
		_, _, _, _, browserMounted := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		return catalogStatus(webbrowser.PluginID) == "disabled" &&
			!h.app.actions.IsPluginEnabled(webbrowser.PluginID) &&
			!hasDialogToolPrefix(webbrowser.PluginID) &&
			!h.app.Prefs.PluginEnabled(webbrowser.PluginID, true) &&
			!browserMounted &&
			catalogStatus(opsssh.PluginID) == "disabled" &&
			!h.app.actions.IsPluginEnabled(opsssh.PluginID) &&
			!hasDialogToolPrefix(opsssh.PluginID) &&
			!ls2.Snapshot().Connected &&
			len(webSvc.BrowserManager().ListTabs(sid)) == 0
	})
	if afterDisableSeq := h.app.pluginUIMgr.CurrentMountSeq(); afterDisableSeq != seqBeforeDisable {
		t.Fatalf("停用插件期间 ClearNativeMounts -> watchUI 不得误重挂已停用面板: before=%d after=%d", seqBeforeDisable, afterDisableSeq)
	}
	if _, err := sshSvc.ValidateAuthorizedDir(opsssh.PluginID, authDir); err == nil {
		t.Fatal("整插件停用后 SSH 授权目录必须被清空")
	}

	// 4. 重新启用（含不毒化冷态同步与恢复工具、页面与 SSH 授权）。
	if err := pluginRT.SetPluginEnabled(ctx, webbrowser.PluginID, true); err != nil {
		t.Fatalf("re-enable browser: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(ctx, opsssh.PluginID, true); err != nil {
		t.Fatalf("re-enable ssh: %v", err)
	}
	h.applyUntil("重新启用后目录、偏好与对话工具恢复一致", func() bool {
		return catalogStatus(webbrowser.PluginID) == "enabled" &&
			h.app.actions.IsPluginEnabled(webbrowser.PluginID) &&
			hasDialogToolPrefix(webbrowser.PluginID) &&
			h.app.Prefs.PluginEnabled(webbrowser.PluginID, false) &&
			catalogStatus(opsssh.PluginID) == "enabled" &&
			h.app.actions.IsPluginEnabled(opsssh.PluginID) &&
			hasDialogToolPrefix(opsssh.PluginID)
	})
	if err := h.app.actions.OpenURL("https://boundary.test/p2", sid, false); err != nil {
		t.Fatalf("重新启用后打开浏览器页失败: %v", err)
	}
	var liveGen uint64
	h.applyUntil("重新启用后新页面与新标签可用", func() bool {
		liveGen = pluginRT.InstanceGen(webbrowser.PluginID)
		_, _, _, _, mounted := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		return liveGen > 0 && mounted && len(webSvc.BrowserManager().ListTabs(sid)) > 0
	})
	if sshSvc.IsLeaseRevoked(sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: 0}) {
		t.Fatal("重新启用后 SSH 冷态 InstanceGen == 0 不得被毒化")
	}
	if !webSvc.IsLeaseActive(deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: liveGen}) {
		t.Fatal("重新启用后的浏览器活跃租约应为有效态")
	}

	// 4b. 只读 capext.IsLeaseRevoked 不得向 deskweb.activeLeases 泄露无 PluginLease 兜底的新租约；
	// 且插件处于启用但无活跃实例（InstanceGen == 0）间隙时，旧代际控制事件与零代际检视轮询必须被拦截。
	readOnlyProbe := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: liveGen + 99}
	if h.app.web.IsLeaseRevoked(readOnlyProbe) {
		t.Fatal("fresh read-only probe lease should not be revoked")
	}
	if webSvc.IsLeaseActive(deskweb.Lease{PluginID: readOnlyProbe.PluginID, InstanceGen: readOnlyProbe.InstanceGen}) {
		t.Fatal("read-only IsLeaseRevoked must not mutate deskweb activeLeases")
	}
	if err := pluginRT.Host().RestartPlugin(ctx, webbrowser.PluginID); err != nil {
		t.Fatalf("RestartPlugin browser for stale control test: %v", err)
	}
	h.applyUntil("等待重载后浏览器切换至新代际", func() bool {
		h.tester.Frame()
		cur := pluginRT.InstanceGen(webbrowser.PluginID)
		return cur > liveGen
	})
	h.app.Settings.SettingsOpen = false
	h.app.actions.Publish(webbrowser.PluginID, fmt.Sprintf("inst:%s:%d", webbrowser.PluginID, liveGen), pluginapi.UIPublishBody{
		SurfaceID: browserPanelSurfID, Event: "web_surface.open_settings",
	})
	h.tester.Frame()
	if h.app.Settings.SettingsOpen && h.app.Settings.SettingsSection == state.SecBrowser {
		t.Fatal("stopped gen unmounted control event must be rejected after instance rotation")
	}
	if gotZeroGen := pluginRT.InstanceGen(scheduledplugin.PluginID); gotZeroGen != 0 {
		t.Fatalf("expected cold enabled plugin %s instanceGen == 0, got %d", scheduledplugin.PluginID, gotZeroGen)
	}
	h.app.web.StartInspectPoller(scheduledplugin.PluginID, 0, "ext:"+scheduledplugin.PluginID+":"+scheduledplugin.RailPageID, 0, "sess-zero-gen", "tab-zero")
	if _, _, leaked := h.app.web.InspectPollerSnapshot("sess-zero-gen"); leaked {
		t.Fatal("rejected zero-gen inspect poller must not remain in web inspectCancels")
	}
	liveGen = pluginRT.InstanceGen(webbrowser.PluginID)

	// 4c. Codex #10: CompareAndInstallWebInspectPoller 单调 CAS 必须拒绝旧代际/旧序号覆写高代际活跃检视轮询。
	var casMap sync.Map
	metaFn := func(raw any) (webops.WebInspectPollerMeta, bool) {
		m, ok := raw.(*webops.WebInspectPollerMeta)
		if !ok || m == nil {
			return webops.WebInspectPollerMeta{}, false
		}
		return *m, true
	}
	freshCtx, freshCancel := context.WithCancel(context.Background())
	defer freshCancel()
	freshMeta := &webops.WebInspectPollerMeta{
		PluginID: webbrowser.PluginID, InstanceGen: liveGen, SurfaceID: browserPanelSurfID, MountSeq: 10, Cancel: freshCancel,
	}
	if !webops.CompareAndInstallWebInspectPoller(&casMap, "sess-cas-gen", freshMeta, metaFn) {
		t.Fatal("CompareAndInstallWebInspectPoller must accept liveGen poller")
	}
	staleCtx, staleCancel := context.WithCancel(context.Background())
	staleMeta := &webops.WebInspectPollerMeta{
		PluginID: webbrowser.PluginID, InstanceGen: liveGen, SurfaceID: browserPanelSurfID, MountSeq: 9, Cancel: staleCancel,
	}
	if webops.CompareAndInstallWebInspectPoller(&casMap, "sess-cas-gen", staleMeta, metaFn) {
		t.Fatal("CompareAndInstallWebInspectPoller must reject lower mountSeq overwriting newer active poller")
	}
	staleCancel()
	if staleCtx.Err() == nil || freshCtx.Err() != nil {
		t.Fatalf("rejected stale poller must not cancel live poller: staleErr=%v freshErr=%v", staleCtx.Err(), freshCtx.Err())
	}
	webops.CancelWebInspectPollerIfMatching(&casMap, "sess-cas-gen", webbrowser.PluginID, liveGen, 9, metaFn)
	if freshCtx.Err() != nil {
		t.Fatal("lower mountSeq cancel must not kill higher mountSeq poller")
	}
	webops.CancelWebInspectPollerIfMatching(&casMap, "sess-cas-gen", webbrowser.PluginID, liveGen, 10, metaFn)
	if freshCtx.Err() == nil {
		t.Fatal("matching mountSeq cancel must cancel active poller")
	}

	// 5. 生产真实退出入口 h.app.close() 必须先撤销 PluginLease 再关闭设备宿主，且关闭后 web 宿主绝不重建 Service。
	var webAliveDuringLeaseRevoke atomic.Bool
	var sshAliveDuringLeaseRevoke atomic.Bool
	if !pluginRT.RegisterInstanceCleanup(webbrowser.PluginID, liveGen, "exit.order.probe", func() {
		webAliveDuringLeaseRevoke.Store(h.app.web.Service() != nil)
		sshAliveDuringLeaseRevoke.Store(h.app.ssh.Service() != nil)
	}) {
		t.Fatal("expected exit order probe lease registration")
	}
	h.app.close()
	h.app.close()
	if !webAliveDuringLeaseRevoke.Load() || !sshAliveDuringLeaseRevoke.Load() {
		t.Fatalf("真实 app.close() 退出时必须先撤销 PluginLease 再关闭设备宿主: webAlive=%v sshAlive=%v",
			webAliveDuringLeaseRevoke.Load(), sshAliveDuringLeaseRevoke.Load())
	}
	if h.app.web.Service() != nil || h.app.ssh.Service() != nil {
		t.Fatal("退出完成后 web 与 ssh 服务句柄必须已回收置空")
	}
	// 关闭后调用 RevokeLease / IsLeaseRevoked 严禁重建新的 deskweb.Service。
	wh := h.app.web
	wh.RevokeLease(capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: liveGen})
	if !wh.IsLeaseRevoked(capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: liveGen + 1}) {
		t.Fatal("closing app must report IsLeaseRevoked=true without recreating web service")
	}
	if h.app.web.Service() != nil {
		t.Fatal("web host calls after close must never recreate deskweb.Service")
	}
}

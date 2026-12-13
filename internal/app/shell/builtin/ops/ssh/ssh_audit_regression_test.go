// ssh_audit_regression_test.go 覆盖 L2-14/L4-10/L2-16/L2-23/L4-09/L2-15/L2-17 的 L3 插件并发、清态、监控与弹窗回归测试。
package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/tokens/theme"
)

func TestAllowToolForSessionNoRaceWithAppSessionsMutation(t *testing.T) {
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	assistSum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Owner: domain.AssistantOwnerID,
		Title: "SSH Ops Assistant",
	})
	if err != nil {
		t.Fatal(err)
	}
	normalSum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	app := &state.App{DataDir: t.TempDir(), RT: state.NewRuntime(state.RuntimeOptions{Store: st})}
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plug.Deactivate(ctx) }()

	// 模拟后台 Agent 并发调 AllowToolForSession，同时主线程频繁修改 app.Sessions 切片；-race 下不得有任何竞争。
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if !plug.AllowToolForSession(assistSum.ID, domain.ToolNameRun) {
					t.Errorf("助手会话应放行 ssh_run")
					return
				}
				if plug.AllowToolForSession(normalSum.ID, domain.ToolNameRun) {
					t.Errorf("普通会话不得放行 ssh_run")
					return
				}
			}
		}
	}()

	for i := 0; i < 80; i++ {
		app.Sessions = append(app.Sessions, session.Summary{ID: "other"})
		if len(app.Sessions) > 10 {
			app.Sessions = app.Sessions[:1]
		}
	}
	close(stop)
	wg.Wait()
}

func TestDeactivateCleanupOverlayContributorImportGenAndMetricsFocus(t *testing.T) {
	var focused atomic.Bool
	focused.Store(true)
	dialogStarted := make(chan struct{})
	releaseDialog := make(chan struct{})
	uiDone := make(chan struct{}, 4)
	var dispatchMu sync.Mutex
	tmpDir := t.TempDir()
	tplPath := filepath.Join(tmpDir, "tpl.xlsx")
	if err := domain.ExportTemplate(tplPath); err != nil {
		t.Fatal(err)
	}

	app := &state.App{
		DataDir: tmpDir,
		RT: state.NewRuntime(state.RuntimeOptions{
			DataDir: tmpDir,
			Dispatch: func(fn func()) {
				dispatchMu.Lock()
				fn()
				dispatchMu.Unlock()
				select {
				case uiDone <- struct{}{}:
				default:
				}
			},
		}),
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	app.Host.OpenFileDialog = func(_ mygo.OpenDialogOptions) ([]string, error) {
		close(dialogStarted)
		<-releaseDialog
		return []string{tplPath}, nil
	}
	plug := New(app, &Host{
		HasAnyWindowFocused: func() bool { return focused.Load() },
	})
	if err := plug.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	// 1. RailPageOverlayContributor 契约：任意模态弹窗打开时 HasRailPageOverlay 为真。
	var _ stateplugins.RailPageOverlayContributor = plug
	if plug.HasRailPageOverlay() {
		t.Fatal("无弹窗时 HasRailPageOverlay 应为 false")
	}
	plug.hostModal = &hostFormModal{Port: "22"}
	if !plug.HasRailPageOverlay() {
		t.Fatal("打开 hostModal 时 HasRailPageOverlay 应为 true")
	}
	plug.hostModal = nil

	// 2. openImportDialog 世代防复活：打开后用户立刻关闭弹窗，迟到的文件解析回调绝不可复活弹窗。
	plug.openImportDialog(locales.In("zh-Hans"))
	<-dialogStarted
	dispatchMu.Lock()
	plug.importGen++
	plug.importModal = nil
	dispatchMu.Unlock()
	close(releaseDialog)
	select {
	case <-uiDone:
	case <-time.After(2 * time.Second):
		t.Fatal("等待导入解析回调派发超时")
	}
	dispatchMu.Lock()
	resurrected := plug.importModal != nil
	dispatchMu.Unlock()
	if resurrected {
		t.Fatal("关闭导入弹窗后后台回调复活了 importModal")
	}

	// 3. 监控探针仅读原子焦点快照，UI 焦点事件与切离 SSH 页同步暂停监控；closeTab 拒绝审批并清理草稿。
	plug.syncMetricsActive()
	if !plug.metricsPoller().IsActive() || !plug.windowFocused.Load() {
		t.Fatal("聚焦且在 SSH 页时监控应活跃")
	}
	focused.Store(false)
	plug.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventPaneFocusChanged})
	if plug.metricsPoller().IsActive() || plug.windowFocused.Load() {
		t.Fatal("窗口失焦并经 UI 事件同步后监控必须立即暂停且 windowFocused=false")
	}
	focused.Store(true)
	plug.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventPaneFocusChanged})
	if !plug.metricsPoller().IsActive() || !plug.windowFocused.Load() {
		t.Fatal("窗口恢复聚焦后监控应恢复活跃")
	}
	app.MainWindow().ActivePluginRailPage = ""
	_ = plug.RailPages(locales.In("zh-Hans"))
	if plug.metricsPoller().IsActive() || plug.windowFocused.Load() {
		t.Fatal("切离 SSH 页后 RailPages 同步必须立即暂停监控并置 windowFocused=false")
	}

	plug.tabs = append(plug.tabs, &sshTab{SessionID: "ssh-tab-x", HostID: "h1", Name: "n1"})
	plug.activeTabID = "ssh-tab-x"
	plug.approvalDrafts["apr-x"] = "rm -rf /"
	decCh := make(chan domain.ApprovalDecision, 1)
	go func() {
		d, _ := plug.Gate().Request(context.Background(), domain.ApprovalRequest{
			ID: "apr-x", TargetSessionID: "ssh-tab-x", Command: "ls",
		})
		decCh <- d
	}()
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for plug.Gate().PendingCount() == 0 {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("等待审批单入队超时")
		}
	}
	plug.closeTab("ssh-tab-x")
	select {
	case d := <-decCh:
		if d.Approved {
			t.Fatalf("closeTab 必须拒绝目标会话的挂起审批单，got=%+v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 closeTab 拒绝审批回执超时")
	}
	if _, ok := plug.approvalDrafts["apr-x"]; ok {
		t.Fatal("closeTab 应同步清理失效的 approvalDrafts")
	}

	// 4. Deactivate 完整清理 tabs / sftpState / 全部弹窗 / approvalDrafts / sftpOpen。
	var cancelCalled atomic.Bool
	plug.tabs = append(plug.tabs, &sshTab{SessionID: "ssh-leftover"})
	plug.sftpOpen = true
	plug.sftpState.opCancel = func() { cancelCalled.Store(true) }
	plug.sftpState.transferring = true
	plug.hostModal = &hostFormModal{}
	plug.tofuModal = &tofuConfirmModal{}
	plug.importModal = &importPreviewModal{}
	plug.batchModal = &batchExecModal{}
	plug.approvalDrafts["k"] = "v"

	if err := plug.Deactivate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !cancelCalled.Load() {
		t.Fatal("Deactivate 必须取消进行中的 SFTP 传输")
	}
	if len(plug.tabs) != 0 || plug.sftpOpen || plug.HasAnyModal() || len(plug.approvalDrafts) != 0 || plug.sftpState.transferring {
		t.Fatalf("Deactivate 清理不完整: tabs=%d sftpOpen=%v modal=%v drafts=%d transferring=%v",
			len(plug.tabs), plug.sftpOpen, plug.HasAnyModal(), len(plug.approvalDrafts), plug.sftpState.transferring)
	}
}

func TestSFTPRenameTraversalGuardCancelChainAndTofuNoOverwrite(t *testing.T) {
	var dispatchMu sync.Mutex
	dlDone := make(chan struct{}, 2)
	dir := t.TempDir()
	app := &state.App{
		DataDir: dir,
		RT: state.NewRuntime(state.RuntimeOptions{
			DataDir: dir,
			Dispatch: func(fn func()) {
				dispatchMu.Lock()
				fn()
				dispatchMu.Unlock()
				select {
				case dlDone <- struct{}{}:
				default:
				}
			},
		}),
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		dispatchMu.Lock()
		_ = plug.Deactivate(context.Background())
		dispatchMu.Unlock()
	}()

	// 1. TOFU 弹窗确认链路使用 TrustHostKeyIfAbsent：并发已存在不同指纹时绝不覆写。
	if err := plug.Store().TrustHostKeyIfAbsent("10.9.9.9:22", "ssh-ed25519", "SHA256:original"); err != nil {
		t.Fatal(err)
	}
	plug.tofuModal = &tofuConfirmModal{
		HostID:      "h-race",
		Addr:        "10.9.9.9:22",
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:rogue",
	}
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		plug.buildTofuModal(locales.In("zh-Hans"))
	}, 900, 600)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if err := tester.Click("信任并连接"); err != nil {
		t.Fatalf("点击 TOFU 信任按钮失败: %v", err)
	}
	tester.Frame()
	assertCleanSSHSignals(t, tester)
	if kh, _ := plug.Store().KnownHost("10.9.9.9:22"); kh.Fingerprint != "SHA256:original" {
		t.Fatalf("TOFU 确认不得覆写既有不同指纹，got=%+v", kh)
	}

	// 2. SFTP commitSFTPRename 严拒 .. / \ 及控制字符；传输支持 opCancel 立即取消。
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	go func() {
		defer s2cW.Close()
		defer c2sR.Close()
		// 仅回应 FXP_INIT 握手，后续请求故意阻塞以验证 opCancel 取消。
		var hdr [4]byte
		if _, err := io.ReadFull(c2sR, hdr[:]); err != nil {
			return
		}
		buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		_, _ = io.ReadFull(c2sR, buf)
		var ver [5]byte
		ver[0] = 2 // fxpVersion
		binary.BigEndian.PutUint32(ver[1:5], 3)
		binary.BigEndian.PutUint32(hdr[:], uint32(len(ver)))
		_, _ = s2cW.Write(hdr[:])
		_, _ = s2cW.Write(ver[:])
		// 阻塞等待管道关闭。
		_, _ = io.Copy(io.Discard, c2sR)
	}()

	cli, err := domain.NewSFTPFromPipes(context.Background(), s2cR, c2sW, func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	plug.sftpState.client = cli
	plug.sftpState.cwd = "/home/ops"

	for _, badName := range []string{"..", "../evil", `a\b`, "a/b", "bad\nname"} {
		plug.sftpState.errText = ""
		plug.sftpState.renameDraft = badName
		plug.commitSFTPRename(domain.SFTPEntry{Name: "a.txt", Path: "/home/ops/a.txt"})
		if plug.sftpState.errText == "" {
			t.Fatalf("commitSFTPRename(%q) 应被拒绝并记录错误", badName)
		}
	}

	// 触发下载 -> opCancel 必须非空且 transferring=true -> 取消后立刻结束且传输协程退出。
	dispatchMu.Lock()
	plug.downloadSFTPEntryAsync(domain.SFTPEntry{Name: "big.bin", Path: "/home/ops/big.bin"})
	isTrans := plug.sftpState.transferring
	hasCancel := plug.sftpState.opCancel != nil
	dispatchMu.Unlock()
	if !isTrans || !hasCancel {
		t.Fatal("downloadSFTPEntryAsync 必须将 cancel 写入 sftpState.opCancel 并置 transferring=true")
	}
	dispatchMu.Lock()
	plug.cancelSFTPOperation()
	afterTrans := plug.sftpState.transferring
	afterCancel := plug.sftpState.opCancel != nil
	dispatchMu.Unlock()
	if afterTrans || afterCancel {
		t.Fatal("cancelSFTPOperation 后应清空传输状态")
	}
	select {
	case <-dlDone:
	case <-time.After(2 * time.Second):
		t.Fatal("取消下载后后台传输协程应在限时内退出")
	}
}

func TestConnectHostAsyncClosesSessionWhenDeactivatedBeforeUIApply(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	fp := ssh.FingerprintSHA256(signer.PublicKey())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var connClosed atomic.Bool
	go func() {
		for {
			raw, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() {
					connClosed.Store(true)
					_ = c.Close()
				}()
				scfg := &ssh.ServerConfig{
					PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
						if string(pass) == "pw" {
							return &ssh.Permissions{}, nil
						}
						return nil, errors.New("bad")
					},
				}
				scfg.AddHostKey(signer)
				sc, chans, reqs, serr := ssh.NewServerConn(c, scfg)
				if serr != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, chReqs, cerr := nc.Accept()
					if cerr != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range chReqs {
							if req.WantReply {
								_ = req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
							}
						}
					}()
				}
			}(raw)
		}
	}()

	enteredUI := make(chan struct{})
	releaseUI := make(chan struct{})
	appliedUI := make(chan struct{})
	var uiOnce sync.Once
	dir := t.TempDir()
	app := &state.App{
		DataDir: dir,
		RT: state.NewRuntime(state.RuntimeOptions{
			DataDir: dir,
			Dispatch: func(fn func()) {
				uiOnce.Do(func() {
					close(enteredUI)
					<-releaseUI
					fn()
					close(appliedUI)
				})
			},
		}),
	}
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatal(err)
	}
	h, ps, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(ps)
	pub, err := plug.Store().Upsert(domain.HostInput{Name: "race-close", Address: h, Port: port, User: "ops", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plug.Store().TrustHostKeyIfAbsent(pub.Endpoint(), "ssh-ed25519", fp); err != nil {
		t.Fatal(err)
	}

	plug.connectHostAsync(pub.ID)
	<-enteredUI
	// 模拟连接刚刚建立准备上屏瞬间插件被停用。
	if err := plug.Deactivate(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(releaseUI)
	<-appliedUI

	if plug.ActiveTabCount() != 0 {
		t.Fatalf("停用后延迟到达的 connectHostAsync 不得创建孤儿标签页，got=%d", plug.ActiveTabCount())
	}
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !connClosed.Load() {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("停用后延迟到达的连接必须被立即关闭，不得泄漏")
		}
	}
}

func TestR2L204_MetricsProbeReadsAtomicFocusWithoutOffUIWindowMapRace(t *testing.T) {
	// 模拟宿主非线程安全窗口焦点 map（仅允许 UI 主线程读写）；若后台 activeProbe 直接调 HasAnyWindowFocused 将在 -race 下立即爆竞态或 panic。
	windows := map[string]bool{"main": true}
	var focusCalls atomic.Int32
	app := &state.App{
		DataDir: t.TempDir(),
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, &Host{
		HasAnyWindowFocused: func() bool {
			focusCalls.Add(1)
			for _, f := range windows {
				if f {
					return true
				}
			}
			return false
		},
	})
	if !plug.windowFocused.Load() {
		t.Fatal("New 初始化 windowFocused 初始值应为 true")
	}
	if err := plug.Activate(nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()
	if !plug.windowFocused.Load() || !plug.metricsPoller().IsActive() {
		t.Fatal("首次激活且位于聚焦 SSH 页时监控应活跃且 windowFocused=true")
	}

	callsBeforeBg := focusCalls.Load()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				poller := plug.metricsPoller()
				_ = poller.IsActive()
				_ = poller.PollOnce(context.Background())
			}
		}
	}()

	// 主线程并发高频修改非线程安全 windows map（模拟 popout 窗口增删与焦点变化），期间绝不能与后台探针竞态。
	for i := 0; i < 200; i++ {
		key := "popout-" + strconv.Itoa(i%16)
		windows[key] = i%2 == 0
		delete(windows, "popout-"+strconv.Itoa((i+8)%16))
	}
	close(stop)
	wg.Wait()

	if got := focusCalls.Load(); got != callsBeforeBg {
		t.Fatalf("后台监控探针严禁调用 Host.HasAnyWindowFocused：before=%d after=%d", callsBeforeBg, got)
	}

	// UI 主线程失焦同步必须将 windowFocused 置 false 并暂停监控。
	clear(windows)
	windows["main"] = false
	plug.syncMetricsActive()
	if plug.windowFocused.Load() || plug.metricsPoller().IsActive() {
		t.Fatal("UI 同步失焦后 windowFocused 与 poller.IsActive 必须为 false")
	}

	// UI 主线程恢复聚焦并经 BuildRailPage 同步后应恢复活跃；离页必须置 false。
	windows["main"] = true
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1280, 760)
	}, 1280, 760)
	tester.Frame()
	assertCleanSSHSignals(t, tester)
	if !plug.windowFocused.Load() || !plug.metricsPoller().IsActive() {
		t.Fatal("BuildRailPage 同步恢复聚焦后 windowFocused 与 poller.IsActive 应为 true")
	}

	app.MainWindow().ActivePluginRailPage = ""
	plug.syncMetricsActive()
	if plug.windowFocused.Load() || plug.metricsPoller().IsActive() {
		t.Fatal("离开 SSH 页后 windowFocused 与 poller.IsActive 必须为 false")
	}
}

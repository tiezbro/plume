// native_deps_test.go 验证 NativeDeps 运维助手会话/投递/卸载清理、模板导出，
// 以及 PickLocalPathAsync（J037）的 CallUI 主线程边界、后台弹窗并发安全与关闭取消拒授权。
package ssh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

func TestHostPickLocalPathAsyncCallUIAndRaceSafety(t *testing.T) {
	uiCh := make(chan func(), 128)
	uiDone := make(chan struct{})
	var dispatchCount atomic.Int64
	go func() {
		defer close(uiDone)
		for fn := range uiCh {
			fn()
		}
	}()

	a, rt, dataDir := newStandaloneAppAndRT(t, func(fn func()) {
		dispatchCount.Add(1)
		uiCh <- fn
	})
	h := New(Deps{App: a, RT: rt, DataDir: dataDir})
	t.Cleanup(func() {
		h.Close()
		rt.Close(time.Second, nil, nil)
		close(uiCh)
		<-uiDone
	})

	const pid = "com.test.ssh-picker"
	pickSync := func(directory bool) (string, error) {
		type pickRes struct {
			path string
			err  error
		}
		ch := make(chan pickRes, 1)
		h.PickLocalPathAsync(pid, directory, func(p string, err error) {
			ch <- pickRes{path: p, err: err}
		})
		r := <-ch
		return r.path, r.err
	}

	// 0. 服务未初始化时严禁惰性创建，直接返回错误。
	if p, err := pickSync(false); !errors.Is(err, ErrServiceUnavailable) || p != "" || h.Service() != nil {
		t.Fatalf("未初始化时 PickLocalPathAsync 不得惰性创建服务，got path=%q err=%v svc=%v", p, err, h.Service())
	}

	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	tmpDir := t.TempDir()
	regularFile := filepath.Join(tmpDir, "bundle.tar.gz")
	if err := os.WriteFile(regularFile, []byte("ssh-upload-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkFile := filepath.Join(tmpDir, "escape-link")
	if err := os.Symlink(regularFile, symlinkFile); err != nil {
		t.Fatal(err)
	}

	// 验证弹窗期间 UI 主线程派发循环保持完全畅通（未阻塞在 CallUI 内）。
	probeUIResponsive := func() error {
		done := make(chan struct{})
		uiCh <- func() { close(done) }
		select {
		case <-done:
			return nil
		case <-time.After(2 * time.Second):
			return errors.New("dialog blocked UI dispatcher goroutine")
		}
	}

	var fileDlgCalls atomic.Int32
	var dirDlgCalls atomic.Int32
	dialogEntered := make(chan struct{})
	dialogRelease := make(chan struct{})
	cancelFile := filepath.Join(tmpDir, "late-after-close.txt")
	if err := os.WriteFile(cancelFile, []byte("late"), 0o600); err != nil {
		t.Fatal(err)
	}

	a.Host.OpenFileDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if err := probeUIResponsive(); err != nil {
			return nil, err
		}
		if opts.Directory {
			return nil, errors.New("file dialog unexpectedly requested directory mode")
		}
		switch fileDlgCalls.Add(1) {
		case 1:
			return []string{regularFile}, nil
		case 2:
			return []string{symlinkFile}, nil
		case 3:
			return nil, nil
		case 4:
			return nil, errors.New("file dialog boom")
		default:
			close(dialogEntered)
			<-dialogRelease
			return []string{cancelFile}, nil
		}
	}
	a.Host.OpenDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if err := probeUIResponsive(); err != nil {
			return nil, err
		}
		if !opts.Directory {
			return nil, errors.New("dir dialog must request directory mode")
		}
		if dirDlgCalls.Add(1) == 1 {
			return []string{tmpDir}, nil
		}
		return nil, errors.New("dir dialog boom")
	}

	// 1. 并发文件选择、目录选择与无锁 Service() 读取，验证 -race 零竞态。
	var wg sync.WaitGroup
	var pickedFile, pickedDir string
	var pickFileErr, pickDirErr error
	wg.Add(3)
	go func() {
		defer wg.Done()
		pickedFile, pickFileErr = pickSync(false)
	}()
	go func() {
		defer wg.Done()
		for range 16 {
			if h.Service() != svc {
				t.Errorf("并发读取 Service() 应始终返回同一单例")
			}
		}
	}()
	go func() {
		defer wg.Done()
		pickedDir, pickDirErr = pickSync(true)
	}()
	wg.Wait()

	if pickFileErr != nil || pickedFile != regularFile {
		t.Fatalf("文件选择应授权并返回常规文件，got path=%q err=%v", pickedFile, pickFileErr)
	}
	if pickDirErr != nil || pickedDir != tmpDir {
		t.Fatalf("目录选择应授权并返回目录，got path=%q err=%v", pickedDir, pickDirErr)
	}
	if dispatchCount.Load() < 2 {
		t.Fatalf("异步派发模式下 PickLocalPathAsync 须经 RT.Dispatch 回主线程投递，dispatchCount=%d", dispatchCount.Load())
	}
	if _, err := svc.ValidateAuthorizedFile(pid, regularFile); err != nil {
		t.Fatalf("已拾取文件应通过 ValidateAuthorizedFile: %v", err)
	}
	if _, err := svc.ValidateAuthorizedDir(pid, tmpDir); err != nil {
		t.Fatalf("已拾取目录应通过 ValidateAuthorizedDir: %v", err)
	}

	// 2. 符号链接拒绝、用户取消（空结果 nil 错）以及弹窗错误原样上抛。
	if p, err := pickSync(false); err == nil || p != "" {
		t.Fatalf("符号链接必须被拒绝，got path=%q err=%v", p, err)
	}
	if p, err := pickSync(false); err != nil || p != "" {
		t.Fatalf("用户取消应返回空路径与 nil 错误，got path=%q err=%v", p, err)
	}
	if p, err := pickSync(false); err == nil || !strings.Contains(err.Error(), "file dialog boom") || p != "" {
		t.Fatalf("文件对话框错误须原样上抛，got path=%q err=%v", p, err)
	}
	if p, err := pickSync(true); err == nil || !strings.Contains(err.Error(), "dir dialog boom") || p != "" {
		t.Fatalf("目录对话框错误须原样上抛，got path=%q err=%v", p, err)
	}

	// 3. 对话框在途期间 Host.Close() 必须拒绝授权迟到路径并返回关闭错误。
	lateDone := make(chan error, 1)
	h.PickLocalPathAsync(pid, false, func(p string, err error) {
		if p != "" {
			t.Errorf("关闭后返回的迟到选择不得回传路径: %q", p)
		}
		lateDone <- err
	})
	<-dialogEntered
	h.Close()
	close(dialogRelease)
	if err := <-lateDone; !errors.Is(err, sshhost.ErrServiceClosed) {
		t.Fatalf("关闭期间完成的迟到选择应返回 ErrServiceClosed，got=%v", err)
	}
	if _, err := svc.ValidateAuthorizedFile(pid, cancelFile); err == nil {
		t.Fatal("关闭后迟到返回的路径绝不得写入授权表")
	}
}

func TestHostNativeDepsAssistantSessionPromptCleanupAndExport(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	var (
		copiedText    string
		builtOpts     AssistantPaneOptions
		buildCount    int
		focusCount    int
		releaseCount  int
		sentViewID    string
		sentText      string
		sentDeliver   commands.Delivery
		allowSendView = true
		unsubCalled   bool
	)
	a.Host.WriteClipboardText = func(text string) { copiedText = text }
	chatPane := pane.NewChatPane(AssistantPaneID, pane.ModeChild)

	h := New(Deps{
		App:     a,
		RT:      rt,
		DataDir: dataDir,
		Manager: mgr,
		NewAssistantPane: func() AssistantPane {
			return AssistantPane{
				Build: func(opts AssistantPaneOptions) {
					buildCount++
					builtOpts = opts
				},
				Pane:          func(string) *pane.ChatPane { return chatPane },
				FocusComposer: func(string) { focusCount++ },
				ReleaseAll:    func() { releaseCount++ },
			}
		},
		SendToAssistantView: func(view *state.SessionView, text string, deliver commands.Delivery) bool {
			if !allowSendView {
				return false
			}
			sentViewID = view.Id
			sentText = text
			sentDeliver = deliver
			return true
		},
	})
	t.Cleanup(h.Close)

	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	mounted := ui.NewSignal(true)
	var deps viewsssh.Deps
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, func() {
			deps = h.NativeDeps(pluginsurface.View{
				PluginID: opsssh.PluginID,
				Subscribe: func(_ func(topic string, payload json.RawMessage)) func() {
					return func() { unsubCalled = true }
				},
			})
		})
	}, 640, 480)
	t.Cleanup(tt.Close)
	tt.Frame()

	// 1. BuildAssistant 惰性创建并复用 Owner="plume.ssh" 隐藏会话。
	deps.BuildAssistant(nil, nil, nil)
	if buildCount != 1 || builtOpts.PaneID != AssistantPaneID || !builtOpts.ClaimApprovals || builtOpts.Placeholder == "" {
		t.Fatalf("BuildAssistant 参数不符合预期: count=%d opts=%+v", buildCount, builtOpts)
	}
	if len(a.Sessions) != 1 || a.Sessions[0].Owner != opsssh.AssistantOwnerID {
		t.Fatalf("应恰好创建一个归属 plume.ssh 的隐藏助手会话: %+v", a.Sessions)
	}
	firstSID := a.Sessions[0].ID

	// 2. SendAssistantPrompt 命中注入回调发送，且不重复创建会话。
	if !deps.SendAssistantPrompt("check nginx logs") {
		t.Fatal("SendAssistantPrompt 应返回 true")
	}
	if sentViewID != firstSID || sentText != "check nginx logs" || sentDeliver != commands.DeliveryDefault || focusCount != 1 {
		t.Fatalf("SendAssistantPrompt 投递结果不符合预期: sid=%q text=%q deliver=%v focus=%d", sentViewID, sentText, sentDeliver, focusCount)
	}
	if len(a.Sessions) != 1 {
		t.Fatalf("重复使用助手会话不应新建第二条记录，got=%d", len(a.Sessions))
	}

	// 3. 发送回调返回 false 时回落写入子窗格草稿并通知 DomainComposer。
	allowSendView = false
	composerVerBefore := a.Signals.Signal(kit.DomainComposer).Peek()
	if !deps.SendAssistantPrompt("fallback draft") {
		t.Fatal("回落写草稿路径应返回 true")
	}
	if chatPane.Composer.Input != "fallback draft" || !chatPane.Composer.PendingDraftSet || a.Signals.Signal(kit.DomainComposer).Peek() == composerVerBefore {
		t.Fatalf("回落草稿状态或信号未更新: input=%q set=%v", chatPane.Composer.Input, chatPane.Composer.PendingDraftSet)
	}

	// 4. CopyText、NotifyToast 与 ExportTemplate 真实写入已授权目录。
	if err := deps.CopyText("ssh root@example.com"); err != nil || copiedText != "ssh root@example.com" {
		t.Fatalf("CopyText 失败: err=%v copied=%q", err, copiedText)
	}
	deps.NotifyToast("template exported", false)
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Title != "template exported" {
		t.Fatalf("NotifyToast 未入队: %+v", a.PendingToasts)
	}

	exportDir := t.TempDir()
	if err := h.AuthorizeLocalDir(opsssh.PluginID, exportDir); err != nil {
		t.Fatalf("授权导出目录失败: %v", err)
	}
	exportDone := make(chan struct {
		path string
		err  error
	}, 1)
	deps.ExportTemplate(exportDir, func(path string, err error) {
		exportDone <- struct {
			path string
			err  error
		}{path: path, err: err}
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		tt.Frame()
		select {
		case res := <-exportDone:
			if res.err != nil || !strings.HasSuffix(res.path, "ssh-hosts-template.xlsx") {
				t.Fatalf("ExportTemplate 失败: path=%q err=%v", res.path, res.err)
			}
			if _, statErr := os.Stat(res.path); statErr != nil {
				t.Fatalf("导出的模板文件不存在: %v", statErr)
			}
			goto doneExport
		default:
			if time.Now().After(deadline) {
				t.Fatal("等待 ExportTemplate 完成超时")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

doneExport:
	// 5. 页面卸载触发 OnCleanup：取消订阅并释放助手窗格。
	mounted.Set(false)
	tt.Frame()
	if !unsubCalled || releaseCount != 1 {
		t.Fatalf("页面卸载必须取消订阅并调用 ReleaseAll: unsub=%v release=%d", unsubCalled, releaseCount)
	}
	assertNoReactiveIssues(t, tt)
}

func TestSSHAssistantStoreFailureDisposedReuseAndSendRejectU10(t *testing.T) {
	ctx := context.Background()

	t.Run("store_backed_appends_at_tail_skips_disposed_and_refuses_fake_on_db_failure", func(t *testing.T) {
		dataDir := t.TempDir()
		store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		normal, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Normal Chat"})
		if err != nil {
			t.Fatal(err)
		}

		rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: store})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
		a := &state.App{
			RT:       rt,
			DataDir:  dataDir,
			Sessions: []session.Summary{normal},
			Views:    map[string]*state.SessionView{normal.ID: {Id: normal.ID}},
		}
		h := New(Deps{App: a, RT: rt, DataDir: dataDir})
		t.Cleanup(h.Close)

		// 1. 有 Store 时创建真实持久化助手会话并追加到列表末尾，重复调用复用同一会话。
		sid1 := h.ensureAssistantSession()
		if sid1 == "" || len(a.Sessions) != 2 || a.Sessions[1].ID != sid1 || a.Sessions[1].Owner != opsssh.AssistantOwnerID {
			t.Fatalf("SSH 助手应追加到列表末尾并写入真实存储: sid=%q sessions=%+v", sid1, a.Sessions)
		}
		if _, err := store.Get(ctx, sid1); err != nil {
			t.Fatalf("新建 SSH 助手必须持久化在 SQLite 中: %v", err)
		}
		if sidAgain := h.ensureAssistantSession(); sidAgain != sid1 || len(a.Sessions) != 2 {
			t.Fatalf("存活助手会话应原地复用: again=%q want=%q len=%d", sidAgain, sid1, len(a.Sessions))
		}

		// 2. 原助手视图已释放时不得复用该失效会话，且若 Store 建库失败必须报错吐司且绝不伪造内存记录。
		a.Views[sid1].Disposed = true
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		toastsBefore := len(a.PendingToasts)
		sessionsBefore := len(a.Sessions)
		if sidFail := h.ensureAssistantSession(); sidFail != "" {
			t.Fatalf("有 Store 但 CreateWithOptions 失败时绝不可伪造内存会话，got=%q", sidFail)
		}
		if len(a.Sessions) != sessionsBefore || len(a.PendingToasts) <= toastsBefore {
			t.Fatalf("建库失败必须上报错误 Toast 且不得修改 Sessions: sessions=%d->%d toasts=%d->%d",
				sessionsBefore, len(a.Sessions), toastsBefore, len(a.PendingToasts))
		}
	})

	t.Run("send_assistant_prompt_distinguishes_draft_fallback_from_unhandled_rejection", func(t *testing.T) {
		a, rt, dataDir := newStandaloneAppAndRT(t, nil)
		a.InsertSessionSummary(session.Summary{ID: "regular-1", Title: "Regular"}, 0)

		var focusCount int
		h := New(Deps{
			App:     a,
			RT:      rt,
			DataDir: dataDir,
			SendToAssistantView: func(_ *state.SessionView, _ string, _ commands.Delivery) bool {
				return false
			},
		})
		t.Cleanup(h.Close)

		// 1. 拒收且无可用助手窗格草稿承载时：返回 false 且不误触发焦点。
		noPane := AssistantPane{FocusComposer: func(string) { focusCount++ }}
		if h.sendAssistantPrompt(noPane, "diagnose sshd") {
			t.Fatal("拒收且无法回落写草稿时必须返回 false")
		}
		if focusCount != 0 {
			t.Fatalf("未实际发送也未写入草稿时不得抢焦点: focus=%d", focusCount)
		}
		// 独立无库宿主仍应在末尾登记内存助手会话。
		if len(a.Sessions) != 2 || a.Sessions[1].Owner != opsssh.AssistantOwnerID {
			t.Fatalf("无库独立宿主应在列表末尾登记内存助手会话: %+v", a.Sessions)
		}

		// 2. 拒收且存在助手窗格草稿框时：写入草稿、聚焦并返回 true（已回落处理）。
		cp := pane.NewChatPane(AssistantPaneID, pane.ModeChild)
		withPane := AssistantPane{
			Pane:          func(string) *pane.ChatPane { return cp },
			FocusComposer: func(string) { focusCount++ },
		}
		if !h.sendAssistantPrompt(withPane, "journalctl -u sshd") {
			t.Fatal("拒收但已写入助手窗格草稿并聚焦时应返回 true")
		}
		if cp.Composer.Input != "journalctl -u sshd" || !cp.Composer.PendingDraftSet || focusCount != 1 {
			t.Fatalf("回落草稿与聚焦状态不符: input=%q set=%v focus=%d", cp.Composer.Input, cp.Composer.PendingDraftSet, focusCount)
		}
	})
}

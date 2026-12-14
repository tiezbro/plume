// panel_terminal_exec_test.go 回归测试托管终端执行器的环境变量注入、空闲标签复用、哨兵退出码解析、cmd.exe 拒接与按 tag 关闭。
package terminal

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/runtime/bgjobs"
)

type fakePTYTerm struct {
	mu       sync.Mutex
	dir      string
	env      map[string]string
	sent     []string
	history  string
	text     string
	title    string
	closed   bool
	doneCh   chan struct{}
	onSendCh chan string
}

func newFakePTYTerm(dir string, env map[string]string) *fakePTYTerm {
	cp := make(map[string]string, len(env))
	for k, v := range env {
		cp[k] = v
	}
	return &fakePTYTerm{
		dir:      dir,
		env:      cp,
		doneCh:   make(chan struct{}),
		onSendCh: make(chan string, 8),
	}
}

func (f *fakePTYTerm) Paste(text string) {
	f.Send([]byte(text))
}

func (f *fakePTYTerm) Send(data []byte) {
	s := string(data)
	f.mu.Lock()
	f.sent = append(f.sent, s)
	f.mu.Unlock()
	select {
	case f.onSendCh <- s:
	default:
	}
}

func (f *fakePTYTerm) History() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []byte(f.history)
}

func (f *fakePTYTerm) Text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

func (f *fakePTYTerm) Title() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.title
}

func (f *fakePTYTerm) SetTitle(title string) {
	f.mu.Lock()
	f.title = title
	f.mu.Unlock()
}

func (f *fakePTYTerm) AppendOutput(hist, screen string) {
	f.mu.Lock()
	f.history += hist
	f.text += screen
	f.mu.Unlock()
}

func (f *fakePTYTerm) SentAll() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sent, "")
}

func (f *fakePTYTerm) Close() error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.doneCh)
	}
	f.mu.Unlock()
	return nil
}

func (f *fakePTYTerm) IsClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fakePTYTerm) Done() <-chan struct{} {
	return f.doneCh
}

type fakeSessionFrame struct {
	open        bool
	activeTabID int
	tabIDs      []int
}

type fakePanelFrame struct {
	nextID   int
	current  func() string
	sessions map[string]*fakeSessionFrame
}

func newFakePanelFrame(current func() string) *fakePanelFrame {
	return &fakePanelFrame{
		current:  current,
		sessions: map[string]*fakeSessionFrame{},
	}
}

func (f *fakePanelFrame) session(sid string) *fakeSessionFrame {
	if sid == "" && f.current != nil {
		sid = f.current()
	}
	sf := f.sessions[sid]
	if sf == nil {
		sf = &fakeSessionFrame{}
		f.sessions[sid] = sf
	}
	return sf
}

func (f *fakePanelFrame) bindHost(h *Host) *Host {
	h.EnsureTerminalTab = func(sessionID, _ string, activate bool) (statewf.PanelTabRef, bool) {
		f.nextID++
		id := f.nextID
		sf := f.session(sessionID)
		sf.tabIDs = append(sf.tabIDs, id)
		if activate {
			sf.open = true
			sf.activeTabID = id
		}
		return statewf.PanelTabRef{
			ID:   id,
			Kind: "terminal",
			Owner: statewf.PanelOwnerKey{
				WindowID:  state.MainWindowID,
				SessionID: sessionID,
			},
		}, true
	}
	h.ActiveTerminalTabID = func() int {
		return f.session("").activeTabID
	}
	h.SessionTerminalTabIDs = func(sessionID string) []int {
		return slices.Clone(f.session(sessionID).tabIDs)
	}
	h.RevealTab = func(sessionID string, tabID int) {
		sf := f.session(sessionID)
		sf.open = true
		sf.activeTabID = tabID
	}
	h.CloseTab = func(sessionID string, tabID int) {
		sf := f.session(sessionID)
		kept := sf.tabIDs[:0]
		for _, id := range sf.tabIDs {
			if id != tabID {
				kept = append(kept, id)
			}
		}
		sf.tabIDs = kept
		if len(sf.tabIDs) == 0 {
			sf.open = false
			sf.activeTabID = 0
		} else if sf.activeTabID == tabID {
			sf.activeTabID = sf.tabIDs[0]
		}
	}
	return h
}

var sentinelTokenRe = regexp.MustCompile(`'([0-9a-f]{24})'`)

func TestExecutorEnvInjectionHistorySuppressionAndReuseIdle(t *testing.T) {
	app := &state.App{CurrentID: "s1"}
	frame := newFakePanelFrame(func() string { return app.CurrentID })
	host := frame.bindHost(&Host{})

	var created []*fakePTYTerm
	exec := NewExecutorWithOptions(app, ExecutorOptions{
		Host:          host,
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellPOSIX },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			ft := newFakePTYTerm(dir, extraEnv)
			created = append(created, ft)
			return ft, nil
		},
	})

	// 1. 首次后台打开（无 tag）：不抢焦点、不打开收起的面板，注入环境变量且命令带前导空格抑制历史。
	res1, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/repo/app",
		Command:   "npm run build",
		Env:       map[string]string{"PLUME_PROJECT_ROOT": "/repo"},
		Title:     "Build",
		ReuseIdle: true,
		Reveal:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	s1 := frame.session("s1")
	if s1.open {
		t.Fatal("Reveal=false 后台打开不应展开收起的面板")
	}
	if len(created) != 1 {
		t.Fatalf("应创建 1 个终端，实际 %d", len(created))
	}
	sent1 := created[0].SentAll()
	if !strings.HasPrefix(sent1, " ") {
		t.Fatalf("发送命令必须带前导空格抑制历史，实际 %q", sent1)
	}
	if !strings.Contains(sent1, "export PLUME_PROJECT_ROOT='/repo'") || !strings.Contains(sent1, "npm run build") {
		t.Fatalf("POSIX 方言环境变量注入异常：%q", sent1)
	}

	// 2. 终端空闲且 reuseIdle=true && tag=="" -> 复用同一标签，不新建第 2 个终端，并附带 cd 切目录。
	created[0].SetTitle("zsh")
	res2, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/repo/sub",
		Command:   "go test ./...",
		Env:       map[string]string{"PLUME_WORKTREE_PATH": "/repo/sub"},
		ReuseIdle: true,
		Reveal:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.TabID != res1.TabID || len(created) != 1 {
		t.Fatalf("空闲标签应被复用：tab1=%s tab2=%s created=%d", res1.TabID, res2.TabID, len(created))
	}
	if !s1.open || s1.activeTabID != s1.tabIDs[0] {
		t.Fatal("Reveal=true 应打开面板并激活目标标签")
	}
	if !strings.Contains(created[0].SentAll(), "cd -- '/repo/sub'") {
		t.Fatalf("复用空闲标签应切到新 CWD：%q", created[0].SentAll())
	}

	// 3. 当终端有前台进程（如 node）时，reuseIdle 绝不能复用，必须新开终端。
	created[0].SetTitle("node")
	res3, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/repo",
		Command:   "echo second",
		ReuseIdle: true,
		Reveal:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res3.TabID == res1.TabID || len(created) != 2 {
		t.Fatalf("忙碌终端不应被复用：tab1=%s tab3=%s created=%d", res1.TabID, res3.TabID, len(created))
	}
	// Reveal=false 打开新标签绝不能切走当前活跃标签。
	if s1.activeTabID != s1.tabIDs[0] {
		t.Fatalf("后台打开新标签不应抢夺当前活跃标签：active=%d want=%d", s1.activeTabID, s1.tabIDs[0])
	}
}

func TestExecutorWaitForExitSentinelAndCmdExeRejection(t *testing.T) {
	// 1. cmd.exe 下 waitForExit=true 必须明确返回 ErrCmdExeWaitUnsupported 且不创建孤儿标签。
	cmdApp := &state.App{CurrentID: "s-cmd"}
	cmdFrame := newFakePanelFrame(func() string { return cmdApp.CurrentID })
	cmdHost := cmdFrame.bindHost(&Host{})
	cmdCreated := 0
	cmdExec := NewExecutorWithOptions(cmdApp, ExecutorOptions{
		Host:          cmdHost,
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellCmd },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			cmdCreated++
			return newFakePTYTerm(dir, extraEnv), nil
		},
	})
	_, err := cmdExec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID:   "s-cmd",
		CWD:         `C:\repo`,
		Command:     "npm ci",
		WaitForExit: true,
	})
	if !errors.Is(err, bgjobs.ErrCmdExeWaitUnsupported) {
		t.Fatalf("cmd.exe waitForExit 应返回 ErrCmdExeWaitUnsupported，实际 %v", err)
	}
	if cmdCreated != 0 || len(cmdFrame.session("s-cmd").tabIDs) != 0 || len(cmdHost.tabs) != 0 {
		t.Fatalf("cmd.exe 拒接时不得残留孤儿终端：created=%d tabs=%d hostTabs=%d", cmdCreated, len(cmdFrame.session("s-cmd").tabIDs), len(cmdHost.tabs))
	}

	// 2. POSIX 下 waitForExit=true：12B hex 哨兵 + Ticker 轮询 History()+"\n"+Text() 解析带 ANSI 的退出码。
	var term *fakePTYTerm
	exec := NewExecutorWithOptions(nil, ExecutorOptions{
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellPOSIX },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			term = newFakePTYTerm(dir, extraEnv)
			return term, nil
		},
	})
	res, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID:   "s-wait",
		CWD:         "/repo",
		Command:     "make setup",
		WaitForExit: true,
	})
	if err != nil || res.Completion == nil {
		t.Fatalf("waitForExit 启动失败：res=%+v err=%v", res, err)
	}
	sent := <-term.onSendCh
	m := sentinelTokenRe.FindStringSubmatch(sent)
	if len(m) != 2 {
		t.Fatalf("未在发送语句中发现 12B hex（24 位十六进制）哨兵 token：%q", sent)
	}
	token := m[1]

	// 模拟命令输出滚动进 History() 且带 ANSI 颜色码，退出码 42。
	term.AppendOutput("\x1b[32mbuilding...\x1b[0m\n__PLUME_EXIT_"+token+"__:42\n", "$ ")
	select {
	case exitRes := <-res.Completion:
		if !exitRes.HasCode || exitRes.ExitCode != 42 || exitRes.Err != nil {
			t.Fatalf("退出码哨兵解析异常：%+v", exitRes)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待哨兵退出码超时")
	}

	// 3. ctx 取消时轮询协程立即停止，返回 HasCode=false + context.Canceled。
	ctx, cancel := context.WithCancel(context.Background())
	res2, err := exec.Run(ctx, bgjobs.TerminalRunOptions{
		SessionID:   "s-wait",
		Command:     "sleep 60",
		WaitForExit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case exitRes := <-res2.Completion:
		if exitRes.HasCode || !errors.Is(exitRes.Err, context.Canceled) {
			t.Fatalf("ctx 取消应返回 HasCode=false & Canceled：%+v", exitRes)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后哨兵协程未及时退出")
	}
}

func TestExecutorBackgroundTaggedOpenRevealAndCloseByTag(t *testing.T) {
	app := &state.App{CurrentID: "s1"}
	frame := newFakePanelFrame(func() string { return app.CurrentID })
	host := frame.bindHost(&Host{})

	terms := map[string]*fakePTYTerm{}
	exec := NewExecutorWithOptions(app, ExecutorOptions{
		Host:          host,
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellPOSIX },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			ft := newFakePTYTerm(dir, extraEnv)
			terms[dir] = ft
			return ft, nil
		},
	})

	// s1 普通无 tag 标签 + s1 带 stop-on-archive tag 的后台标签 + s2 后台带同名 tag 标签。
	plainRes, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/s1/plain",
		Command:   "echo plain",
		Reveal:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	taggedRes, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/s1/dev",
		Command:   "npm run dev",
		Title:     "Dev Server",
		Tag:       "script-stop-on-archive",
		ReuseIdle: true, // 带 tag 绝不可复用无 tag 空闲标签
		Reveal:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	s1 := frame.session("s1")
	if taggedRes.TabID == plainRes.TabID {
		t.Fatal("带 tag 打开的后台终端绝不可复用普通空闲标签")
	}
	if s1.activeTabID != s1.tabIDs[0] {
		t.Fatal("后台带 tag 打开不应切换当前活跃标签")
	}
	otherRes, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s2",
		CWD:       "/s2/dev",
		Command:   "npm run dev",
		Tag:       "script-stop-on-archive",
		Reveal:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if otherRes.TabID == "" || len(frame.session("s2").tabIDs) != 1 {
		t.Fatalf("非当前会话 s2 的后台标签应归属 s2：%+v", frame.session("s2"))
	}

	// Reveal 可将 s1 后台标签切至前台。
	exec.Reveal("s1", taggedRes.TabID)
	if s1.activeTabID != s1.tabIDs[1] {
		t.Fatal("Reveal 应激活目标托管标签")
	}

	// CloseByTag("s1", "script-stop-on-archive") 仅无确认关闭 s1 带该 tag 的标签，保留 s1 普通标签与 s2 同名 tag 标签。
	exec.CloseByTag("s1", "script-stop-on-archive")
	if !terms["/s1/dev"].IsClosed() {
		t.Fatal("CloseByTag 应立即关闭 s1 带标记的底层终端")
	}
	if terms["/s1/plain"].IsClosed() {
		t.Fatal("CloseByTag 不应关闭无标记的普通终端")
	}
	if terms["/s2/dev"].IsClosed() {
		t.Fatal("CloseByTag(s1, ...) 不应误关其他会话 s2 的终端")
	}
	if len(s1.tabIDs) != 1 || s1.activeTabID != s1.tabIDs[0] {
		t.Fatalf("CloseByTag 后 s1 应仅剩普通标签且 ActiveTabID 自动回退：tabs=%v active=%d", s1.tabIDs, s1.activeTabID)
	}
}

func TestDetectDialectForPlatforms(t *testing.T) {
	cases := []struct {
		goos, plume, env, comspec string
		want                      bgjobs.TerminalShellDialect
	}{
		{"darwin", "", "/bin/zsh", "", bgjobs.TerminalShellPOSIX},
		{"darwin", "", "/opt/homebrew/bin/fish", "", bgjobs.TerminalShellFish},
		{"windows", "", "", `C:\Windows\System32\cmd.exe`, bgjobs.TerminalShellCmd},
		{"windows", `C:\Program Files\PowerShell\7\pwsh.exe`, "", `C:\Windows\System32\cmd.exe`, bgjobs.TerminalShellPowerShell},
		{"windows", "", "", "", bgjobs.TerminalShellPowerShell},
	}
	for _, tc := range cases {
		if got := detectDialectFor(tc.goos, tc.plume, tc.env, tc.comspec); got != tc.want {
			t.Errorf("detectDialectFor(%q,%q,%q,%q)=%q want %q", tc.goos, tc.plume, tc.env, tc.comspec, got, tc.want)
		}
	}
}

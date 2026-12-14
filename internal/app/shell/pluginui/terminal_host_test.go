// terminal_host_test.go 验证宿主终端直连 PTY 读泵复用（BorrowTerminalRelay / ReleaseTerminalRelay / ReleasePluginTerminalRelays）：
// 覆盖视图卸载重附着零丢字节、关闭视图管道不误关底层 PTY、主动释放与 Manager.Close 零协程泄漏。
package pluginui

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePTYConn struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	mu      sync.Mutex
	written bytes.Buffer
	resizes [][2]int
	closed  atomic.Bool
}

func newFakePTYConn() *fakePTYConn {
	pr, pw := io.Pipe()
	return &fakePTYConn{pr: pr, pw: pw}
}

func (f *fakePTYConn) Read(p []byte) (int, error) { return f.pr.Read(p) }
func (f *fakePTYConn) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.Write(p)
}
func (f *fakePTYConn) Close() error {
	f.closed.Store(true)
	_ = f.pw.Close()
	return f.pr.Close()
}
func (f *fakePTYConn) Resize(cols, rows int) error {
	f.mu.Lock()
	f.resizes = append(f.resizes, [2]int{cols, rows})
	f.mu.Unlock()
	return nil
}

func readExactWithin(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	buf := make([]byte, n)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(r, buf)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ReadFull(%d) failed: %v", n, err)
		}
		return string(buf)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out reading %d bytes from terminal relay", n)
		return ""
	}
}

func TestTerminalRelayReattachZeroByteLossAndReleaseCleanup(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	pty := newFakePTYConn()
	defer func() { _ = pty.Close() }()

	// 1. 首次借用读泵：读写与 Resize 透传，首段输出原样到达。
	c1 := mgr.BorrowTerminalRelay("plume.ssh", "conn-1", pty)
	if _, err := c1.Write([]byte("ls\n")); err != nil {
		t.Fatalf("Write via relay failed: %v", err)
	}
	if err := c1.Resize(120, 40); err != nil {
		t.Fatalf("Resize via relay failed: %v", err)
	}
	go func() {
		_, _ = pty.pw.Write([]byte("part1-"))
	}()
	if got := readExactWithin(t, c1, 6); got != "part1-" {
		t.Fatalf("first attach read = %q, want part1-", got)
	}

	// 2. 卸载视图端（Close c1）绝不得关闭底层 PTY；期间新产出字节应保序等待重附着且零丢失。
	if err := c1.Close(); err != nil {
		t.Fatalf("close first relay consumer: %v", err)
	}
	if pty.closed.Load() {
		t.Fatal("closing relay consumer must not close underlying PTY")
	}

	writeDone := make(chan struct{})
	go func() {
		_, _ = pty.pw.Write([]byte("part2-seamless"))
		close(writeDone)
	}()

	c2 := mgr.BorrowTerminalRelay("plume.ssh", "conn-1", pty)
	if got := readExactWithin(t, c2, len("part2-seamless")); got != "part2-seamless" {
		t.Fatalf("reattached consumer read = %q, want part2-seamless", got)
	}
	<-writeDone

	// 3. 核验写入与尺寸同步已透传至底层 PTY。
	pty.mu.Lock()
	gotWritten := pty.written.String()
	gotResizes := append([][2]int(nil), pty.resizes...)
	pty.mu.Unlock()
	if gotWritten != "ls\n" || len(gotResizes) != 1 || gotResizes[0] != [2]int{120, 40} {
		t.Fatalf("unexpected PTY writes/resizes: written=%q resizes=%v", gotWritten, gotResizes)
	}

	// 4. ReleasePluginTerminalRelays 注销读泵表并触发停泵，关闭底层 PTY 后读泵干净退出且消费者收到 EOF。
	mgr.ReleasePluginTerminalRelays("plume.ssh")
	mgr.mu.RLock()
	remaining := len(mgr.st.termRelays)
	mgr.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("ReleasePluginTerminalRelays must empty relay table, got %d", remaining)
	}
	_ = pty.Close()
	eofDone := make(chan error, 1)
	go func() {
		_, err := c2.Read(make([]byte, 16))
		eofDone <- err
	}()
	select {
	case err := <-eofDone:
		if err != io.EOF {
			t.Fatalf("expected EOF after PTY close, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for relay EOF after release and PTY close")
	}
}

func waitRelayExited(t *testing.T, r *ptyRelay, desc string) {
	t.Helper()
	select {
	case <-r.exited:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for runPTYRelay to exit (%s)", desc)
	}
}

func TestTerminalRelayBlockedWriteInterruptedByStopCloseAndReborrow(t *testing.T) {
	t.Run("release_interrupts_blocked_pipe_write_without_consumer_read", func(t *testing.T) {
		mgr, _, _ := newTestHarness(t)
		pty := newFakePTYConn()
		defer func() { _ = pty.Close() }()

		// 借用中继后故意不消费读端，让 runPTYRelay 在 pw.Write 上阻塞。
		c := mgr.BorrowTerminalRelay("plume.ssh", "conn-hang-1", pty)
		defer func() { _ = c.Close() }()

		mgr.mu.RLock()
		relay := mgr.st.termRelays[termRelayKey{pluginID: "plume.ssh", connID: "conn-hang-1"}]
		mgr.mu.RUnlock()
		if relay == nil {
			t.Fatal("expected active ptyRelay")
		}

		// 写入底层 PTY 并等待 src.Read 消费完成（pty.pw.Write 返回即代表 runPTYRelay 已读出数据进入写管道路径）。
		wrote := make(chan struct{})
		go func() {
			_, _ = pty.pw.Write([]byte("blocked-output"))
			close(wrote)
		}()
		select {
		case <-wrote:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for runPTYRelay to read from PTY")
		}

		// 不关闭消费者也不关闭底层 PTY，仅调用 ReleaseTerminalRelay 必须立即打断阻塞写并退出读泵协程。
		mgr.ReleaseTerminalRelay("plume.ssh", "conn-hang-1")
		waitRelayExited(t, relay, "ReleaseTerminalRelay with unread consumer")

		// 未消费的旧读端此时读取应立即收到 EOF。
		if _, err := c.Read(make([]byte, 8)); err != io.EOF {
			t.Fatalf("expected EOF on abandoned consumer after ReleaseTerminalRelay, got %v", err)
		}
	})

	t.Run("manager_close_interrupts_blocked_pipe_write", func(t *testing.T) {
		mgr, _, _ := newTestHarness(t)
		pty := newFakePTYConn()
		defer func() { _ = pty.Close() }()

		c := mgr.BorrowTerminalRelay("plume.ssh", "conn-hang-2", pty)
		defer func() { _ = c.Close() }()

		mgr.mu.RLock()
		relay := mgr.st.termRelays[termRelayKey{pluginID: "plume.ssh", connID: "conn-hang-2"}]
		mgr.mu.RUnlock()

		wrote := make(chan struct{})
		go func() {
			_, _ = pty.pw.Write([]byte("blocked-before-close"))
			close(wrote)
		}()
		select {
		case <-wrote:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for PTY read")
		}

		mgr.Close()
		waitRelayExited(t, relay, "Manager.Close with unread consumer")
	})

	t.Run("reborrow_interrupts_abandoned_consumer_and_delivers_pending_bytes", func(t *testing.T) {
		mgr, _, _ := newTestHarness(t)
		pty := newFakePTYConn()
		defer func() { _ = pty.Close() }()

		// 消费者 1 从未调用 Read 也未 Close，模拟 terminal.New 失败或旧视图滞留。
		c1 := mgr.BorrowTerminalRelay("plume.ssh", "conn-takeover", pty)
		defer func() { _ = c1.Close() }()

		wrote := make(chan struct{})
		go func() {
			_, _ = pty.pw.Write([]byte("recovered-bytes"))
			close(wrote)
		}()
		select {
		case <-wrote:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for PTY read")
		}

		// 消费者 2 重新借用同一连接中继：必须打断阻塞在 c1 的写操作并将待交付字节完整交给 c2。
		c2 := mgr.BorrowTerminalRelay("plume.ssh", "conn-takeover", pty)
		defer func() { _ = c2.Close() }()
		if got := readExactWithin(t, c2, len("recovered-bytes")); got != "recovered-bytes" {
			t.Fatalf("takeover consumer read = %q, want recovered-bytes", got)
		}
		if _, err := c1.Read(make([]byte, 8)); err != io.EOF {
			t.Fatalf("superseded consumer c1 must receive EOF, got %v", err)
		}
	})
}

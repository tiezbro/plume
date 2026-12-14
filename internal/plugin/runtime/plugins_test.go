package pluginruntime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/plugin/host"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type desktopFakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*desktopFakeTimer
}

type desktopFakeTimer struct {
	clk     *desktopFakeClock
	fireAt  time.Time
	fn      func()
	stopped bool
	fired   bool
}

func newDesktopFakeClock(t0 time.Time) *desktopFakeClock {
	return &desktopFakeClock{now: t0}
}

func (c *desktopFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *desktopFakeClock) AfterFunc(d time.Duration, fn func()) pluginhost.Stoppable {
	c.mu.Lock()
	tm := &desktopFakeTimer{clk: c, fireAt: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, tm)
	c.mu.Unlock()
	return tm
}

func (t *desktopFakeTimer) Stop() bool {
	t.clk.mu.Lock()
	defer t.clk.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}

func (c *desktopFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	var keep []*desktopFakeTimer
	for _, tm := range c.timers {
		if tm.stopped {
			continue
		}
		if !tm.fireAt.After(c.now) {
			tm.fired = true
			due = append(due, tm.fn)
		} else {
			keep = append(keep, tm)
		}
	}
	c.timers = keep
	c.mu.Unlock()
	for _, fn := range due {
		fn()
	}
}

type desktopTestChild struct {
	cmd    *exec.Cmd
	pid    int
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	exited atomic.Bool
}

func (c *desktopTestChild) PID() int              { return c.pid }
func (c *desktopTestChild) Stdin() io.WriteCloser { return c.stdin }
func (c *desktopTestChild) Stdout() io.ReadCloser { return c.stdout }
func (c *desktopTestChild) Stderr() io.ReadCloser { return c.stderr }
func (c *desktopTestChild) Wait() error {
	err := c.cmd.Wait()
	c.exited.Store(true)
	return err
}
func (c *desktopTestChild) Kill() error {
	return killDesktopTestChild(c.cmd, c.pid)
}

type desktopTestLauncher struct {
	stagingRoot string
	wantHash    string
	mu          sync.Mutex
	children    []*desktopTestChild
}

func (l *desktopTestLauncher) Available() bool { return true }

func (l *desktopTestLauncher) Launch(_ context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	rel, err := filepath.Rel(l.stagingRoot, filepath.Clean(img.StagedPath))
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || img.BinarySHA256 != l.wantHash {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "desktop test launcher rejected binary")
	}
	cmd := exec.Command(img.StagedPath)
	cmd.Dir = policy.TempDir
	cmd.Env = []string{
		"TMPDIR=" + policy.TempDir,
		"FIXTURE_ID=" + img.PluginID,
		"FIXTURE_VERSION=" + img.Version,
	}
	configureDesktopTestCmd(cmd)
	// 使用独立 os.Pipe 避免 cmd.Wait() 提前关闭父端 stdout/stderr 读管道。
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return nil, err
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()
	ch := &desktopTestChild{cmd: cmd, pid: cmd.Process.Pid, stdin: stdinW, stdout: stdoutR, stderr: stderrR}
	l.mu.Lock()
	l.children = append(l.children, ch)
	l.mu.Unlock()
	return ch, nil
}

func (l *desktopTestLauncher) assertZeroResidual(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	children := append([]*desktopTestChild(nil), l.children...)
	l.mu.Unlock()
	for _, ch := range children {
		deadline := time.After(2 * time.Second)
		tick := time.NewTicker(10 * time.Millisecond)
	waitDesktopChild:
		for {
			if ch.exited.Load() && !isDesktopTestPIDAlive(ch.pid) {
				break
			}
			select {
			case <-tick.C:
			case <-deadline:
				t.Errorf("desktop test left residual process pid=%d waited=%v", ch.pid, ch.exited.Load())
				break waitDesktopChild
			}
		}
		tick.Stop()
	}
}

func compileDesktopFixture(t *testing.T) ([]byte, string, string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	pkgDir := filepath.Join(repoRoot, "pkg")
	srcDir := filepath.Join(repoRoot, "internal", "plugin", "host", "testdata", "external")

	tpl, err := os.ReadFile(filepath.Join(srcDir, "manifest.template.json"))
	if err != nil {
		t.Fatal(err)
	}
	mainSrc, err := os.ReadFile(filepath.Join(srcDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	buildDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(buildDir, "main.go"), mainSrc, 0o600); err != nil {
		t.Fatal(err)
	}
	goMod := fmt.Sprintf("module example.invalid/plume-fixture\n\ngo 1.22.0\n\nrequire github.com/wJiaaa/plume/pkg v1.0.0\n\nreplace github.com/wJiaaa/plume/pkg => %s\n", filepath.ToSlash(pkgDir))
	if err := os.WriteFile(filepath.Join(buildDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	outBin := filepath.Join(buildDir, "fixture")
	if runtime.GOOS == "windows" {
		outBin += ".exe"
	}
	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", outBin, ".")
	cmd.Dir = buildDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOMAXPROCS=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build desktop fixture failed: %v\n%s", err, out)
	}
	warm := exec.Command(outBin)
	warm.Env = []string{"FIXTURE_MODE=bad_frame"}
	_ = warm.Run()

	binBytes, err := os.ReadFile(outBin)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	return binBytes, hex.EncodeToString(sum[:]), string(tpl)
}

func desktopTestPalette() pluginsurface.Palette {
	return theme.Compute(false, s.Hex("#339cff"), 0.6)
}

func TestDesktopPluginProductionDenyAndEndToEndCoalescingNonBlockingUI(t *testing.T) {
	binBytes, binSHA, tpl := compileDesktopFixture(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}

	pluginDir := filepath.Join(pluginsDir, "fixture.example")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(pluginDir, filepath.FromSlash(artPath))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, filepath.FromSlash(artPath)), binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	manifestStr := strings.NewReplacer(
		"{{ID}}", "fixture.example",
		"{{VERSION}}", "1.0.0",
		"{{DISPLAY_NAME}}", "桌面夹具插件",
		"{{TARGET}}", target,
		"{{ARTIFACT_PATH}}", artPath,
		"{{ARTIFACT_SHA256}}", binSHA,
	).Replace(tpl)
	rawManifest := []byte(manifestStr)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	sigRaw, err := pluginhost.SignManifest(rawManifest, "desk-k1", priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sigRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 核对生产装配默认拒绝启动任何外部二进制（即便空 keyring / 真实签名）。
	prodRT := New(dataDir, func(fn func()) { fn() })
	defer prodRT.Close(context.Background())
	if _, err := prodRT.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("prod refresh failed: %v", err)
	}
	if prodRT.Host().Stats().LaunchAttempts != 0 || prodRT.Host().Stats().RunningProcs != 0 {
		t.Fatalf("prod runtime must never launch subprocesses: %+v", prodRT.Host().Stats())
	}

	// 2. 端到端接线：真实外部独立二进制 + 手动帧时钟 + pluginsurface.State + ui.Tester。
	clk := newDesktopFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	var (
		updateMu    sync.Mutex
		updateQueue []func()
		windowCalls atomic.Int64
	)
	enqueueWindowUpdate := func(fn func()) {
		windowCalls.Add(1)
		updateMu.Lock()
		updateQueue = append(updateQueue, fn)
		updateMu.Unlock()
	}
	drainWindowUpdates := func() int {
		updateMu.Lock()
		fns := updateQueue
		updateQueue = nil
		updateMu.Unlock()
		for _, fn := range fns {
			fn()
		}
		return len(fns)
	}

	launcher := &desktopTestLauncher{stagingRoot: filepath.Clean(stagingDir), wantHash: binSHA}
	rt := NewWithConfig(pluginhost.Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   launcher,
		Clock:      clk,
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{
				KeyID:           "desk-k1",
				PublicKey:       pub,
				AllowedPrefixes: []string{"fixture."},
			}},
		},
	}, enqueueWindowUpdate)
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		launcher.assertZeroResidual(t)
	})

	var (
		actionRPCs  atomic.Int64
		streamText  = ui.NewSignal("")
		chatScroll  = ui.NewScrollState()
		surfaceStat = pluginsurface.NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
			actionRPCs.Add(1)
			return rt.OnAction(owner, generation, surfaceID, sessionID, ev)
		})
	)
	rt.Attach(surfaceStat.SetSurfaces)

	pal := desktopTestPalette()
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(pal.Shell))
		ui.Column().Key("desktop-plugin-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.ScrollView().Key("desktop-chat-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).TrackScroll(chatScroll).Children(func() {
				ui.Column().Style(s.Padding(16)).Children(func() {
					ui.Text(streamText).Style(s.FontSize(14), s.TextColor(pal.Ink))
				})
			})
			surfaceStat.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 1240, 760)
	tester.Frame()

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}

	// 3. 同一键一拍连续推送 1000 个合法新 revision：断言只向 Window.Update 投递 1 次并呈现 revision 1000。
	if _, err := rt.Host().Call(context.Background(), "fixture.example/publish_ui", json.RawMessage(`{"slot":"composer_above","doc_id":"live","count":1000,"start_rev":1}`)); err != nil {
		t.Fatalf("publish_ui 1000 failed: %v", err)
	}
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		cur, ok := findUIBatchDoc(rt.Host().UIBatch(), "fixture.example", "live")
		if ok && cur.Revision == 1000 {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("timed out waiting for revision 1000 in UIBatch")
		}
	}

	if gotUpdates := windowCalls.Load(); gotUpdates != 1 {
		t.Fatalf("1000 pushes within one frame tick must trigger exactly 1 Window.Update, got %d", gotUpdates)
	}
	if drained := drainWindowUpdates(); drained != 1 {
		t.Fatalf("expected 1 queued Window.Update callback, got %d", drained)
	}
	tester.Frame()

	batchDoc, batchOK := findUIBatchDoc(rt.Host().UIBatch(), "fixture.example", "live")
	if !batchOK || batchDoc.DisplayName != "桌面夹具插件" || batchDoc.Revision != 1000 {
		t.Fatalf("expected UIBatch doc for fixture.example/live with DisplayName=桌面夹具插件 rev=1000, got ok=%v doc=%+v", batchOK, batchDoc)
	}
	if !tester.HasText("状态 rev 1000") || !tester.HasText("修订 1000") {
		t.Fatalf("expected compact composer_above banner to render rev 1000 title and body, texts=%q", tester.Texts())
	}

	// 4. 挂起真实外部 fixture 的 slow_echo RPC（经确定性 tool.progress 通知确认已进入子进程挂起）时，
	//    持续推进多帧、滚轮、hover 和模拟流式文本：断言全过程零阻塞且新增 RPC 数为 0。
	rpcCtx, cancelRPC := context.WithCancel(context.Background())
	rpcStarted := make(chan struct{})
	var startedOnce sync.Once
	rpcDone := make(chan error, 1)
	go func() {
		_, err := rt.Host().CallToolWithContext(
			rpcCtx,
			"fixture.example/slow_echo",
			pluginapi.ToolCall{Input: json.RawMessage(`{"text":"hang","delay_ms":10000,"steps":2}`)},
			func(_ pluginapi.ToolProgress) {
				startedOnce.Do(func() { close(rpcStarted) })
			},
		)
		rpcDone <- err
	}()
	select {
	case <-rpcStarted:
	case err := <-rpcDone:
		t.Fatalf("hanging slow_echo RPC exited prematurely: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow_echo RPC to enter subprocess")
	}

	launchesBefore := rt.Host().Stats().LaunchAttempts
	actionsBefore := actionRPCs.Load()

	streamStep := make(chan struct{})
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		for i := 1; i <= 5; i++ {
			part := fmt.Sprintf("流式片段%d ", i)
			enqueueWindowUpdate(func() {
				streamText.Set(streamText.Peek() + part)
			})
			<-streamStep
		}
	}()

	for i := 0; i < 8; i++ {
		drainWindowUpdates()
		tester.MoveTo(ui.Point{X: float32(500 + i*15), Y: float32(300 + i*10)})
		tester.Scroll(ui.Point{X: 600, Y: 320}, 0, -40)
		tester.Advance(16 * time.Millisecond)
		if i < 5 {
			streamStep <- struct{}{}
		}
	}
	<-streamDone
	drainWindowUpdates()
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("流式片段5") {
		t.Fatalf("expected streamed reply text while plugin RPC is hanging, texts=%q", tester.Texts())
	}
	if rt.Host().Stats().LaunchAttempts != launchesBefore || actionRPCs.Load() != actionsBefore {
		t.Fatalf("UI frames/scroll/hover/streaming must trigger 0 new RPCs: launches %d->%d actions %d->%d",
			launchesBefore, rt.Host().Stats().LaunchAttempts, actionsBefore, actionRPCs.Load())
	}

	cancelRPC()
	err = <-rpcDone
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCancelled {
		t.Fatalf("expected cancelled for hanging wait_cancel RPC, got %v", err)
	}

	// 5. 关闭宿主/窗口后迟到推送不再改变可见快照。
	if err := rt.Close(context.Background()); err != nil {
		t.Fatalf("runtime close failed: %v", err)
	}
	if rt.Host().UIBatch().Publish("fixture.example", "桌面夹具插件", "gen-late", 9999, uischema.Document{
		SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerAbove, ID: "live", Title: "僵尸文档",
		Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: "不应出现"}},
	}, 128) {
		t.Fatal("late publish after close must be rejected")
	}
	drainWindowUpdates()
	tester.Frame()
	if tester.HasText("僵尸文档") {
		t.Fatal("closed UI batch must not update surface snapshot")
	}
}

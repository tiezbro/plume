// pluginhost_faults_ui_test.go 覆盖调用取消、崩溃恢复、熔断半开、协议故障负例与 UIBatch 合批/动作校验测试。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestCancelCircuitBreakerAndRealCrashRecovery(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.alpha", KeyID: "k1", PrivateKey: priv,
	})
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.beta", KeyID: "k1", PrivateKey: priv,
	})

	clk := newFakeClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:             dataDir,
		StagingDir:          stagingDir,
		Launcher:            launcher,
		Clock:               clk,
		CancelGrace:         60 * time.Millisecond,
		CircuitWindow:       30 * time.Second,
		CircuitOpenDuration: 30 * time.Second,
		CircuitThreshold:    3,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 1. 收到首帧 tool.progress 后显式取消在途调用：返回 cancelled、不计熔断、不杀进程，后续 echo 复用同 PID。
	res0, err := host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"boot"}`))
	if err != nil {
		t.Fatal(err)
	}
	var bootOut struct{ PID int }
	_ = json.Unmarshal(res0.Output, &bootOut)

	cctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var (
		cancelOnce   sync.Once
		progressSeen atomic.Bool
	)
	_, err = host.CallToolWithContext(cctx, "fixture.alpha/slow_echo", pluginapi.ToolCall{
		Input: json.RawMessage(`{"text":"cancel_me","delay_ms":5000,"steps":2}`),
	}, func(pluginapi.ToolProgress) {
		progressSeen.Store(true)
		cancelOnce.Do(cancel)
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCancelled {
		t.Fatalf("expected cancelled, got %v", err)
	}
	if !progressSeen.Load() {
		t.Fatal("expected tool.progress first frame before user cancel")
	}
	// 等待极短时间让插件回执取消释放槽位，然后调用 echo 应成功并复用原 PID。
	waitUntil(t, 2*time.Second, func() bool {
		r, err := host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"after_cancel"}`))
		if err != nil {
			return false
		}
		var out struct {
			Text string `json:"text"`
			PID  int    `json:"pid"`
		}
		_ = json.Unmarshal(r.Output, &out)
		return out.Text == "after_cancel" && out.PID == bootOut.PID
	}, "echo reuse after user cancel")

	// 2. 单独真实异常退出（os.Exit(42)）：原调用恰返 process_exited，另一插件 beta 不受影响，下一次新调用起新 PID 且不重放失败调用。
	_, err = host.Call(context.Background(), "fixture.alpha/crash", json.RawMessage(`{}`))
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("expected process_exited on real crash, got %v", err)
	}
	// 另一独立插件 fixture.beta 正常工作。
	if _, err := host.Call(context.Background(), "fixture.beta/echo", json.RawMessage(`{"text":"alive"}`)); err != nil {
		t.Fatalf("independent plugin beta must keep working: %v", err)
	}
	// 推进时钟清空这次崩溃以便专门测 3 次超时熔断，同时验证下一次新调用起新 PID。
	clk.Advance(31 * time.Second)
	resAfterCrash, err := host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"reborn"}`))
	if err != nil {
		t.Fatalf("new call after single crash should restart plugin: %v", err)
	}
	var rebornOut struct {
		Text string `json:"text"`
		PID  int    `json:"pid"`
	}
	_ = json.Unmarshal(resAfterCrash.Output, &rebornOut)
	if rebornOut.PID == bootOut.PID || rebornOut.Text != "reborn" {
		t.Fatalf("expected new PID != %d after crash, got %+v", bootOut.PID, rebornOut)
	}

	// 3. 连续 3 次超时（真实子进程先就绪，再对 hang 制造 80ms deadline_exceeded + 60ms 强杀，且同一次超时+kill 仅计 1 次）：
	for i := 1; i <= 3; i++ {
		if _, err := host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"ready"}`)); err != nil {
			t.Fatalf("warmup before timeout #%d failed: %v", i, err)
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		_, err := host.Call(dctx, "fixture.alpha/hang", json.RawMessage(`{}`))
		dcancel()
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeDeadlineExceeded {
			t.Fatalf("timeout #%d expected deadline_exceeded, got %v", i, err)
		}
		// 等 60ms cancelGrace 强杀摘除旧实例完成。
		waitUntil(t, 2*time.Second, func() bool {
			_, alive := host.RunningPID("fixture.alpha")
			return !alive
		}, fmt.Sprintf("alpha terminated after timeout #%d", i))
	}

	// 4. 假时钟未满 30s：立即返 circuit_open 且零 spawn。
	launchesBefore := host.Stats().LaunchAttempts
	clk.Advance(29 * time.Second)
	_, err = host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"blocked"}`))
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCircuitOpen || !perr.Retryable || perr.RetryAfterMs <= 0 {
		t.Fatalf("expected circuit_open before 30s, got %v", err)
	}
	if host.Stats().LaunchAttempts != launchesBefore {
		t.Fatalf("circuit_open must not spawn: before=%d after=%d", launchesBefore, host.Stats().LaunchAttempts)
	}

	// 5. 推进时钟过 30s：下一次显式调用作为半开探针成功恢复。
	clk.Advance(2 * time.Second)
	probeRes, err := host.Call(context.Background(), "fixture.alpha/echo", json.RawMessage(`{"text":"recovered"}`))
	if err != nil {
		t.Fatalf("half-open probe should succeed and recover: %v", err)
	}
	if !strings.Contains(string(probeRes.Output), `"recovered"`) {
		t.Fatalf("unexpected probe output: %s", probeRes.Output)
	}
	if st, _ := host.State("fixture.alpha"); st != StateReady {
		t.Fatalf("expected StateReady after probe recovery, got %s", st)
	}
}

func TestProtocolFaultsStderrUIBatchCoalescingAndActions(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.ui", KeyID: "k1", PrivateKey: priv,
	})
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.fault", KeyID: "k1", PrivateKey: priv,
	})

	clk := newFakeClock(time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC))
	var (
		deliverMu    sync.Mutex
		deliverQueue []func()
		latestDocs   []PublishedDocument
	)
	batch := NewUIBatch(UIBatchConfig{
		Clock: clk,
		Deliver: func(fn func()) {
			deliverMu.Lock()
			deliverQueue = append(deliverQueue, fn)
			deliverMu.Unlock()
		},
		OnSnapshot: func(docs []PublishedDocument) {
			deliverMu.Lock()
			latestDocs = docs
			deliverMu.Unlock()
		},
	})
	drainDeliveries := func() int {
		deliverMu.Lock()
		fns := deliverQueue
		deliverQueue = nil
		deliverMu.Unlock()
		for _, fn := range fns {
			fn()
		}
		return len(fns)
	}

	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   launcher,
		Clock:      clk,
		UIBatch:    batch,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 1. 同一键一拍连续推送 1000 次合法新 revision：断言仅排入 1 次 Deliver（Window.Update）且最终呈现 revision 1000。
	res, err := host.Call(context.Background(), "fixture.ui/publish_ui", json.RawMessage(`{"slot":"native_settings","doc_id":"live","count":1000,"start_rev":1}`))
	if err != nil {
		t.Fatalf("publish_ui 1000 failed: %v", err)
	}
	if !strings.Contains(string(res.Output), `"published":1000`) {
		t.Fatalf("unexpected publish_ui output: %s", res.Output)
	}
	// 等待第 1000 个通知到达宿主的读循环并入批。
	findDoc := func(owner, docID string) (PublishedDocument, bool) {
		for _, d := range batch.Snapshot() {
			if d.PluginID == owner && d.Document.ID == docID {
				return d, true
			}
		}
		return PublishedDocument{}, false
	}
	var doc1000 PublishedDocument
	waitUntil(t, 3*time.Second, func() bool {
		cur, ok := findDoc("fixture.ui", "live")
		if ok && cur.Revision == 1000 {
			doc1000 = cur
			return true
		}
		return false
	}, "revision 1000 absorbed into batch")

	// 在一拍尚未消费前，只应有 1 个 pending ticket！
	count := drainDeliveries()
	if count != 1 {
		t.Fatalf("expected exactly 1 coalesced Window.Update delivery for 1000 pushes, got %d", count)
	}
	deliverMu.Lock()
	snap := latestDocs
	deliverMu.Unlock()
	if len(snap) != 1 || snap[0].Revision != 1000 || snap[0].Document.ID != "live" {
		t.Fatalf("expected final snapshot revision 1000, got %+v", snap)
	}

	// 2. DispatchActionForGeneration：过期 revision、跨插件 owner、错 surfaceID、非法选项全部拒绝；合法提交闭环更新为 rev 1001。
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.ui", doc1000.Generation, doc1000.SurfaceID, doc1000.SessionID, uischema.ActionEvent{
		DocumentID: "live", Slot: uischema.SlotNativeSettings, Revision: 999, ActionID: "save",
		Values: map[string]json.RawMessage{"compact": json.RawMessage(`true`), "level": json.RawMessage(`"high"`)},
	}); err == nil {
		t.Fatal("stale revision action must be rejected")
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.fault", doc1000.Generation, doc1000.SurfaceID, doc1000.SessionID, uischema.ActionEvent{
		DocumentID: "live", Slot: uischema.SlotNativeSettings, Revision: 1000, ActionID: "save",
		Values: map[string]json.RawMessage{"compact": json.RawMessage(`true`), "level": json.RawMessage(`"high"`)},
	}); err == nil {
		t.Fatal("cross-plugin action must be rejected")
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.ui", doc1000.Generation, "wrong-surface", doc1000.SessionID, uischema.ActionEvent{
		DocumentID: "live", Slot: uischema.SlotNativeSettings, Revision: 1000, ActionID: "save",
		Values: map[string]json.RawMessage{"compact": json.RawMessage(`true`), "level": json.RawMessage(`"high"`)},
	}); err == nil {
		t.Fatal("wrong surfaceID action must be rejected")
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.ui", doc1000.Generation, doc1000.SurfaceID, doc1000.SessionID, uischema.ActionEvent{
		DocumentID: "live", Slot: uischema.SlotNativeSettings, Revision: 1000, ActionID: "save",
		Values: map[string]json.RawMessage{"compact": json.RawMessage(`true`), "level": json.RawMessage(`"invalid_option"`)},
	}); err == nil {
		t.Fatal("invalid select option action must be rejected")
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.ui", doc1000.Generation, doc1000.SurfaceID, doc1000.SessionID, uischema.ActionEvent{
		DocumentID: "live", Slot: uischema.SlotNativeSettings, Revision: 1000, ActionID: "save",
		Values: map[string]json.RawMessage{"compact": json.RawMessage(`true`), "level": json.RawMessage(`"high"`)},
	}); err != nil {
		t.Fatalf("valid DispatchActionForGeneration failed: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		cur, ok := batch.Lookup("fixture.ui", doc1000.Generation, doc1000.SurfaceID, doc1000.SessionID, "live")
		return ok && cur.Revision == 1001
	}, "plugin ui.action response published rev 1001")

	// 3. stderr 持续输出 512 KiB 不阻塞主协议，且 stderr 内容不泄漏。
	stderrRes, err := host.Call(context.Background(), "fixture.ui/spam_stderr", json.RawMessage(`{"bytes":524288}`))
	if err != nil {
		t.Fatalf("spam_stderr failed: %v", err)
	}
	if strings.Contains(string(stderrRes.Output), "DIAGNOSTIC_SECRET") {
		t.Fatal("stderr leaked into tool result")
	}

	// 4. 协议负例：握手超时、坏帧、半帧 EOF、超大帧，严格断言各自精确错误码。
	faultCases := []struct {
		mode     string
		timeout  time.Duration
		wantCode pluginapi.Code
	}{
		{"hang_hello", 400 * time.Millisecond, pluginapi.CodeDeadlineExceeded},
		{"bad_frame", 5 * time.Second, pluginapi.CodeProtocolError},
		{"half_eof", 5 * time.Second, pluginapi.CodeProtocolError},
		{"oversized_frame", 5 * time.Second, pluginapi.CodeProtocolError},
	}
	for _, fc := range faultCases {
		t.Run("fault_"+fc.mode, func(t *testing.T) {
			clk.Advance(35 * time.Second) // 确保前一次负例不因熔断跳过启动
			launcher.setPluginEnv("fixture.fault", "FIXTURE_MODE="+fc.mode)
			fctx, fcancel := context.WithTimeout(context.Background(), fc.timeout)
			_, err := host.Call(fctx, "fixture.fault/echo", json.RawMessage(`{"text":"x"}`))
			fcancel()
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || perr.Code != fc.wantCode {
				t.Fatalf("mode %s expected %s, got %v", fc.mode, fc.wantCode, err)
			}
			if strings.Contains(perr.Message, "DIAGNOSTIC_SECRET") {
				t.Fatalf("error message leaked stderr: %s", perr.Message)
			}
			waitUntil(t, 2*time.Second, func() bool {
				_, alive := host.RunningPID("fixture.fault")
				return !alive
			}, "fault instance cleaned up for "+fc.mode)
		})
	}
}

func TestUIBatchBoundsStaleGenerationCloseAndDevBadSigRule(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC))
	var (
		mu       sync.Mutex
		pending  []func()
		received [][]PublishedDocument
	)
	batch := NewUIBatch(UIBatchConfig{
		Clock: clk,
		Deliver: func(fn func()) {
			mu.Lock()
			pending = append(pending, fn)
			mu.Unlock()
		},
		OnSnapshot: func(docs []PublishedDocument) {
			mu.Lock()
			received = append(received, docs)
			mu.Unlock()
		},
	})

	makeCard := func(id, text string) uischema.Document {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotComposerChip, ID: id, Title: "T",
			Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: text}},
		}
	}

	// 1. 每插件最多 8 文档：第 9 个新键必须被丢弃计数，但更新已有键仍成功。
	for i := 1; i <= 8; i++ {
		if !batch.Publish("p.one", "P1", "gen1", 1, makeCard(fmt.Sprintf("doc_%d", i), "hi"), 1024) {
			t.Fatalf("doc_%d should succeed", i)
		}
	}
	if batch.Publish("p.one", "P1", "gen1", 1, makeCard("doc_9", "overflow"), 1024) {
		t.Fatal("9th document for same plugin must be dropped")
	}
	if !batch.Publish("p.one", "P1", "gen1", 2, makeCard("doc_1", "updated"), 1024) {
		t.Fatal("updating existing doc key while at 8 docs must succeed")
	}
	// 老/同 revision 丢弃。
	if batch.Publish("p.one", "P1", "gen1", 2, makeCard("doc_1", "dup"), 1024) {
		t.Fatal("non-increasing revision must be dropped")
	}
	// 超过总字节上限 1 MiB 丢弃。
	if batch.Publish("p.two", "P2", "gen1", 1, makeCard("big", "x"), MaxTotalPendingUIBytes) {
		t.Fatal("exceeding 1 MiB total pending bytes must be dropped")
	}

	// 2. 未消费前单 pending ticket，消费后按 60Hz 节拍控制下一批。
	mu.Lock()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending ticket before consumption, got %d", len(pending))
	}
	fn := pending[0]
	pending = nil
	mu.Unlock()
	fn()

	// 立刻在同一时刻再推：因为刚投递完，需等待 16.666ms 节拍才能触发下一次 Deliver。
	if !batch.Publish("p.one", "P1", "gen1", 3, makeCard("doc_1", "v3"), 1024) {
		t.Fatal("v3 publish should succeed")
	}
	mu.Lock()
	earlyCount := len(pending)
	mu.Unlock()
	if earlyCount != 0 {
		t.Fatalf("expected throttled delivery before 16.66ms, got %d", earlyCount)
	}
	clk.Advance(17 * time.Millisecond)
	mu.Lock()
	if len(pending) != 1 {
		t.Fatalf("expected 1 delivery after 17ms frame tick, got %d", len(pending))
	}
	fn2 := pending[0]
	pending = nil
	mu.Unlock()
	fn2()

	// 3. 作废旧代际 gen1 后，gen1 迟到包绝不复活界面。
	batch.InvalidatePlugin("p.one", "gen1")
	if batch.Publish("p.one", "P1", "gen1", 99, makeCard("doc_1", "zombie"), 1024) {
		t.Fatal("revoked generation must reject late publish")
	}

	// 4. Close 后所有推送与残留回调均废弃。
	batch.Close()
	if batch.Publish("p.one", "P1", "gen2", 1, makeCard("doc_1", "after_close"), 1024) {
		t.Fatal("closed batch must drop pushes")
	}

	// 5. Verifier 铁律：即便 AllowUnsignedDev=true，坏签也绝不当未签放行。
	raw := []byte(`{"manifestVersion":2,"id":"fixture.dev","version":"1.0.0","displayName":"Dev","api":{"major":2,"minMinor":0,"maxMinor":0},"runtime":"native-bin","artifacts":{"darwin-arm64":{"path":"bin/darwin-arm64/plugin","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},"tools":[],"events":[],"capabilities":[]}`)
	t.Setenv(DevAllowUnsignedEnv, "1")
	if _, err := NewVerifier().Verify(raw, []byte(`{"alg":"Ed25519","keyId":"k","sig":"not-valid-b64"}`), TrustPolicy{AllowUnsignedDev: true}); err == nil {
		t.Fatal("bad signature must NEVER be treated as unsigned even when AllowUnsignedDev=true")
	}
}

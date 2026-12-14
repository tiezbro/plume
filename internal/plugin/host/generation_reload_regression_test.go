// generation_reload_regression_test.go 覆盖空闲回收换代 UI 动作代际隔离与残缺更新保留已验旧映像回归测试。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// P0-4：正常空闲回收后新 PID 再发 revision 1 成功展示且 drops==0；旧代点击滞留到新版发同 ID/revision 时被拒、零串投。
func TestP0_4_PublishAfterNormalIdleAndQueuedActionGenerationIsolation(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.gen", Version: "1.0.0", KeyID: "k1", PrivateKey: priv,
	})

	batch := NewUIBatch(UIBatchConfig{})
	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:           dataDir,
		StagingDir:        stagingDir,
		Launcher:          launcher,
		UIBatch:           batch,
		HeartbeatInterval: 40 * time.Millisecond,
		HeartbeatTimeout:  200 * time.Millisecond,
		IdleTimeout:       160 * time.Millisecond,
		ShutdownGrace:     300 * time.Millisecond,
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

	// 1. 首次启动发布 revision 1，等待空闲回收，再次拉起新 PID 发 revision 1：必须成功呈现且 drops == 0。
	if _, err := host.Call(context.Background(), "fixture.gen/publish_ui", json.RawMessage(`{"slot":"composer_chip","doc_id":"shared","count":1,"start_rev":1}`)); err != nil {
		t.Fatal(err)
	}
	pid1, ok := host.RunningPID("fixture.gen")
	if !ok {
		t.Fatal("expected running PID #1")
	}
	findDoc := func(owner, docID string) (PublishedDocument, bool) {
		for _, d := range batch.Snapshot() {
			if d.PluginID == owner && d.Document.ID == docID {
				return d, true
			}
		}
		return PublishedDocument{}, false
	}

	waitUntil(t, 2*time.Second, func() bool {
		cur, exists := findDoc("fixture.gen", "shared")
		return exists && cur.Revision == 1
	}, "first run doc rev 1")

	waitUntil(t, 2*time.Second, func() bool {
		_, alive := host.RunningPID("fixture.gen")
		return !alive
	}, "idle recycle of PID #1")

	if _, err := host.Call(context.Background(), "fixture.gen/publish_ui", json.RawMessage(`{"slot":"composer_chip","doc_id":"shared","count":1,"start_rev":1}`)); err != nil {
		t.Fatal(err)
	}
	pid2, ok := host.RunningPID("fixture.gen")
	if !ok || pid2 == pid1 {
		t.Fatalf("expected new PID != %d after idle recycle, got %d", pid1, pid2)
	}
	waitUntil(t, 2*time.Second, func() bool {
		cur, exists := findDoc("fixture.gen", "shared")
		return exists && cur.Revision == 1
	}, "second run doc rev 1 after normal idle")
	if drops := batch.Stats().Dropped; drops != 0 {
		t.Fatalf("new PID publishing rev 1 after normal idle must have drops=0, got %d", drops)
	}

	// 2. 捕获 v1.0.0 当前在屏幕上的实例代际 genV1（模拟用户点击排队中），升级至 v1.0.1 发布相同 doc_id/revision。
	docV1, ok := findDoc("fixture.gen", "shared")
	if !ok {
		t.Fatal("expected v1.0.0 published doc")
	}
	genV1 := docV1.Generation

	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.gen", Version: "1.0.1", KeyID: "k1", PrivateKey: priv,
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Call(context.Background(), "fixture.gen/publish_ui", json.RawMessage(`{"slot":"composer_chip","doc_id":"shared","count":1,"start_rev":1}`)); err != nil {
		t.Fatalf("v1.0.1 publish_ui failed: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		cur, exists := findDoc("fixture.gen", "shared")
		return exists && cur.Generation != genV1 && cur.Revision == 1
	}, "v1.0.1 published same doc_id/rev with new generation")

	// 旧点击携带 v1.0.0 的 genV1：必须被拒绝，绝不能串投给 v1.0.1！
	queuedEv := uischema.ActionEvent{
		DocumentID: "shared",
		Slot:       uischema.SlotComposerChip,
		Revision:   1,
		ActionID:   "ack",
		Values:     map[string]json.RawMessage{},
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.gen", genV1, docV1.SurfaceID, docV1.SessionID, queuedEv); err == nil {
		t.Fatal("queued action from v1.0.0 generation must be rejected after upgrade to v1.0.1")
	}
	resV2, err := host.Call(context.Background(), "fixture.gen/echo", json.RawMessage(`{"text":"check_actions"}`))
	if err != nil {
		t.Fatal(err)
	}
	var outV2 struct {
		Actions int `json:"actions"`
	}
	_ = json.Unmarshal(resV2.Output, &outV2)
	if outV2.Actions != 0 {
		t.Fatalf("v1.0.1 must have received 0 actions from stale v1.0.0 click, got %d", outV2.Actions)
	}

	// 新点击携带 v1.0.1 的新实例代际：必须正常投递成功。
	docV2, ok := findDoc("fixture.gen", "shared")
	if !ok {
		t.Fatal("expected v1.0.1 doc")
	}
	if _, ok := batch.Lookup("fixture.gen", docV2.Generation, docV2.SurfaceID, docV2.SessionID, "shared"); !ok {
		t.Fatal("expected 5-arg Lookup to find v1.0.1 doc")
	}
	if err := host.DispatchActionForGeneration(context.Background(), "fixture.gen", docV2.Generation, docV2.SurfaceID, docV2.SessionID, queuedEv); err != nil {
		t.Fatalf("valid action for v1.0.1 generation failed: %v", err)
	}
}

// P0-5：v1.0.0 服务中遇到签名正确但二进制截断/损坏的 v1.0.1 复扫，必须保留旧 PID 与已验证旧映像；删除与撤销仍立即撤旧。
func TestP0_5_IncompleteUpdateRetainsGoodImageAndRevokeDeleteTakeEffect(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.upg", Version: "1.0.0", KeyID: "k1", PrivateKey: priv,
	})

	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   launcher,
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

	// 1. 启动 v1.0.0 并确认正常服务。
	if _, err := host.Call(context.Background(), "fixture.upg/echo", json.RawMessage(`{"text":"v1_ok"}`)); err != nil {
		t.Fatalf("v1.0.0 echo failed: %v", err)
	}
	oldPID, ok := host.RunningPID("fixture.upg")
	if !ok || oldPID <= 0 {
		t.Fatal("expected v1.0.0 running PID")
	}

	// 2. 写入签名合法的 v1.0.1 清单，但二进制只写了一半（截断导致 sha256 不匹配）。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID:         "fixture.upg",
		Version:    "1.0.1",
		KeyID:      "k1",
		PrivateKey: priv,
		MutateBin: func(b []byte) []byte {
			return b[:len(b)/2]
		},
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh with incomplete candidate returned unexpected fatal error: %v", err)
	}

	// 断言 v1.0.0 旧 PID 保持存活且后续调用继续由 v1.0.0 正常响应！
	nowPID, alive := host.RunningPID("fixture.upg")
	if !alive || nowPID != oldPID {
		t.Fatalf("known-good v1.0.0 PID must remain alive after incomplete update: oldPID=%d nowPID=%d alive=%v", oldPID, nowPID, alive)
	}
	res, err := host.Call(context.Background(), "fixture.upg/echo", json.RawMessage(`{"text":"still_v1"}`))
	if err != nil {
		t.Fatalf("known-good v1.0.0 must keep serving after incomplete update: %v", err)
	}
	var out struct {
		Text string `json:"text"`
		PID  int    `json:"pid"`
	}
	_ = json.Unmarshal(res.Output, &out)
	if out.PID != oldPID || out.Text != "still_v1" {
		t.Fatalf("expected response from retained oldPID=%d, got %+v", oldPID, out)
	}

	// 3. 补全合法的 v1.0.1 完整二进制后再次 Refresh：旧 PID 退休，下一次调用切到新 PID。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.upg", Version: "1.0.1", KeyID: "k1", PrivateKey: priv,
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		_, stillAlive := host.RunningPID("fixture.upg")
		return !stillAlive
	}, "v1.0.0 retired after valid v1.0.1 staged")
	if _, err := host.Call(context.Background(), "fixture.upg/echo", json.RawMessage(`{"text":"v1_0_1"}`)); err != nil {
		t.Fatalf("valid v1.0.1 call failed: %v", err)
	}
	pidV2, ok := host.RunningPID("fixture.upg")
	if !ok || pidV2 == oldPID {
		t.Fatalf("expected new PID for v1.0.1, old=%d new=%d", oldPID, pidV2)
	}

	// 4. 显式删除插件目录后 Refresh：立即停止接单并回收进程。
	if err := os.RemoveAll(filepath.Join(pluginsDir, "fixture.upg")); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, stillAlive := host.RunningPID("fixture.upg"); stillAlive {
		t.Fatal("deleted plugin must be terminated immediately on Refresh")
	}
	if _, err := host.Call(context.Background(), "fixture.upg/echo", json.RawMessage(`{"text":"gone"}`)); err == nil {
		t.Fatal("deleted plugin must reject calls")
	}

	// 5. 撤销签名密钥后 Refresh：立即撤旧禁用。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.rev", Version: "1.0.0", KeyID: "k1", PrivateKey: priv,
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Call(context.Background(), "fixture.rev/echo", json.RawMessage(`{"text":"before_revoke"}`)); err != nil {
		t.Fatal(err)
	}
	host.cfg.TrustPolicy.Keys[0].Revoked = true
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, stillAlive := host.RunningPID("fixture.rev"); stillAlive {
		t.Fatal("revoked key plugin must be terminated immediately on Refresh")
	}
	_, err = host.Call(context.Background(), "fixture.rev/echo", json.RawMessage(`{"text":"after_revoke"}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("revoked key plugin expected untrusted, got %v", err)
	}
}

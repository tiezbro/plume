// files_status_startup_test.go 脱离完整 *shell.app 验证 ResolveFilePreviewPath 安全路径与软链逃逸防护、
// StartSessionStatusObserver 状态观察以及旧偏好原子导入、部分失败重试与源文件保护（K012-K017）。
package capabilities

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	pluginruntime "plume/internal/plugin/runtime"
)

func TestResolveFilePreviewPathGuardsAndExtraDirs(t *testing.T) {
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	extraDir := t.TempDir()
	outsideDir := t.TempDir()

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	app := &state.App{
		RT:        rt,
		DataDir:   dataDir,
		CurrentID: "s1",
		Projects: []project.Project{{
			ID:      "proj-1",
			Name:    "Main",
			Path:    wsDir,
			Folders: []string{extraDir},
		}},
		Sessions: []session.Summary{
			{ID: "s1", ProjectID: "proj-1", CWD: wsDir},
			{ID: "s2", CWD: t.TempDir()},
		},
	}

	scratch1, err := rt.Data.ScratchMgr.EnsureSessionDir("s1")
	if err != nil {
		t.Fatalf("ensure scratch1: %v", err)
	}
	scratch2, err := rt.Data.ScratchMgr.EnsureSessionDir("s2")
	if err != nil {
		t.Fatalf("ensure scratch2: %v", err)
	}
	intentFile := filepath.Join(scratch1, "review", "intent.md")
	if err := os.MkdirAll(filepath.Dir(intentFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(intentFile, []byte("intent"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherIntent := filepath.Join(scratch2, "review", "intent.md")
	if err := os.MkdirAll(filepath.Dir(otherIntent), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherIntent, []byte("secret-other"), 0o600); err != nil {
		t.Fatal(err)
	}
	extraFile := filepath.Join(extraDir, "docs", "guide.md")
	if err := os.MkdirAll(filepath.Dir(extraFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extraFile, []byte("extra-doc"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	mustSymlink := func(oldname, newname string) {
		t.Helper()
		if err := os.Symlink(oldname, newname); err != nil {
			t.Fatalf("symlink %s -> %s: %v", newname, oldname, err)
		}
	}
	mustSymlink(outsideFile, filepath.Join(scratch1, "escape.md"))
	mustSymlink(filepath.Join(outsideDir, "missing.md"), filepath.Join(scratch1, "dangling.md"))
	mustSymlink(filepath.Join(outsideDir, "missing_ws.md"), filepath.Join(wsDir, "dangling_ws.md"))
	mustSymlink(outsideDir, filepath.Join(scratch1, "review", "escape_dir"))
	mustSymlink(outsideDir, filepath.Join(wsDir, "escape_ws_dir"))
	mustSymlink(outsideDir, filepath.Join(extraDir, "escape_extra_dir"))
	mustSymlink("loop_b", filepath.Join(scratch1, "loop_a"))
	mustSymlink("loop_a", filepath.Join(scratch1, "loop_b"))

	// 正例 1: 相对路径解析到 scratch 与授权附加目录，以及显式绝对路径。
	gotIntent, err := ResolveFilePreviewPath(app, "", "review/intent.md")
	if err != nil || filepath.Clean(gotIntent) != filepath.Clean(intentFile) {
		t.Fatalf("relative scratch preview mismatch: got=%q want=%q err=%v", gotIntent, intentFile, err)
	}
	gotExtraRel, err := ResolveFilePreviewPath(app, "s1", "docs/guide.md")
	if err != nil || filepath.Clean(gotExtraRel) != filepath.Clean(extraFile) {
		t.Fatalf("relative extra dir preview mismatch: got=%q want=%q err=%v", gotExtraRel, extraFile, err)
	}
	gotExtraAbs, err := ResolveFilePreviewPath(app, "s1", extraFile)
	if err != nil || filepath.Clean(gotExtraAbs) != filepath.Clean(extraFile) {
		t.Fatalf("absolute extra dir preview mismatch: got=%q want=%q err=%v", gotExtraAbs, extraFile, err)
	}

	// 正例 2: media:// 同会话授权放行，跨会话拒绝。
	mediaStore := sessionops.PluginMediaStore{DataDir: dataDir}
	ref1, err := mediaStore.Save(context.Background(), "s1", "image/png", []byte("png"))
	if err != nil {
		t.Fatalf("save media s1: %v", err)
	}
	ref2, err := mediaStore.Save(context.Background(), "s2", "image/png", []byte("png2"))
	if err != nil {
		t.Fatalf("save media s2: %v", err)
	}
	if resolved, err := ResolveFilePreviewPath(app, "s1", ref1); err != nil || resolved == "" {
		t.Fatalf("authorized media:// preview failed: resolved=%q err=%v", resolved, err)
	}
	if _, err := ResolveFilePreviewPath(app, "s1", ref2); err == nil {
		t.Fatal("cross-session media:// preview must be rejected")
	}

	// 反例：控制字符、父目录穿越、外部路径、跨会话 scratch、各类软链/悬空软链/软链环均拒绝。
	badPaths := []string{
		"",
		"   ",
		"bad\x00file.md",
		"../secret.txt",
		"a/../../secret.txt",
		outsideFile,
		otherIntent,
		filepath.Join(scratch1, "escape.md"),
		"escape.md",
		filepath.Join(scratch1, "dangling.md"),
		"dangling.md",
		"dangling_ws.md",
		"review/escape_dir/future.md",
		"escape_ws_dir/missing.md",
		"escape_extra_dir/missing.md",
		"loop_a",
	}
	for _, bad := range badPaths {
		if got, err := ResolveFilePreviewPath(app, "s1", bad); err == nil {
			t.Fatalf("unsafe path %q must be rejected, got=%q", bad, got)
		}
	}

	// 空会话时不回退放行 scratchBase。
	app.CurrentID = ""
	if got, err := ResolveFilePreviewPath(app, "", otherIntent); err == nil {
		t.Fatalf("cross-session scratch path must fail when sessionId is empty, got=%q", got)
	}

	if got := ResolveExistingSymlinkPath(intentFile); got == "" {
		t.Fatal("ResolveExistingSymlinkPath returned empty path")
	}
}

func makeObserverTestStream(events chan<- pluginapi.SessionEventBody) func(context.Context, io.Reader, io.Writer) error {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		okTrue := true
		br := bufio.NewReader(in)
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return err
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return derr
				}
				resp, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID: req.PluginID, PluginVersion: req.PluginVersion, ManifestSHA256: req.ManifestSHA256,
					Selected: pluginapi.Version{Major: 2, Minor: 0}, Nonce: req.Nonce, Concurrency: req.Concurrency,
				})
				if werr := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: resp,
				}); werr != nil {
					return werr
				}
			case pluginapi.OpPing:
				_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				})
			case pluginapi.OpShutdown:
				_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				})
				return nil
			case pluginapi.OpSessionEvent:
				var body pluginapi.SessionEventBody
				if json.Unmarshal(env.Body, &body) == nil && events != nil {
					events <- body
				}
			}
		}
	}
}

func TestStartSessionStatusObserverAndNormalizeHookOutcome(t *testing.T) {
	if NormalizeHookOutcome("canceled") != pluginapi.OutcomeCancelled ||
		NormalizeHookOutcome("max_turns") != pluginapi.OutcomeFailed ||
		NormalizeHookOutcome("ok") != pluginapi.OutcomeCompleted {
		t.Fatal("NormalizeHookOutcome mapping mismatch")
	}

	ctx := context.Background()
	dataDir := t.TempDir()
	app := &state.App{
		DataDir:     dataDir,
		Views:       map[string]*state.SessionView{},
		SessionList: state.SessionListState{Activity: map[string]state.SessionActivity{}},
	}
	pluginRT := pluginruntime.New(dataDir, func(fn func()) { fn() })
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })

	evCh := make(chan pluginapi.SessionEventBody, 32)
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.cap-obs-probe",
			Version:         "1.0.0",
			DisplayName:     "Cap Obs Probe",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Observe:         pluginapi.StewardObserveAll,
			Capabilities:    []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionObserveAll}},
		},
		RunStream: makeObserverTestStream(evCh),
	}); err != nil {
		t.Fatalf("register observer plugin: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ready, _ := pluginRT.DiffReadyObservers(nil)
		if ready["plume.cap-obs-probe"] > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var (
		syncReady func()
		stopObs   func()
		mounted   atomic.Bool
	)
	tt := ui.NewTester(func() {
		if mounted.CompareAndSwap(false, true) {
			syncReady, stopObs = StartSessionStatusObserver(app, pluginRT)
		}
	}, 400, 300)
	defer tt.Close()
	tt.Frame()
	if stopObs == nil || syncReady == nil {
		t.Fatal("StartSessionStatusObserver did not initialize")
	}
	t.Cleanup(stopObs)

	startAt := time.UnixMilli(1700005000000)
	app.Views["s-obs"] = &state.SessionView{
		Id:      "s-obs",
		Cancel:  func() {},
		TurnRun: state.TurnRunMetrics{StartedAt: startAt},
	}
	app.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "a1", SessionID: "s-obs"}},
	}
	app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	tt.Frame()

	select {
	case ev := <-evCh:
		var snap pluginruntime.SessionStatusSnapshot
		if ev.Event != "session.status" || ev.SessionID != "s-obs" || json.Unmarshal(ev.Payload, &snap) != nil ||
			!snap.Running || snap.WaitingCount != 1 || snap.StartedAtMs != startAt.UnixMilli() {
			t.Fatalf("unexpected session.status event: ev=%+v snap=%+v", ev, snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session.status diff event")
	}

	stopObs()
	app.AgentRuntime.Approvals = nil
	app.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	select {
	case extra := <-evCh:
		t.Fatalf("stopped observer must not emit events, got %+v", extra)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestImportStartupPluginSettingsAtomicAndPartialRetry(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	prefsPath := filepath.Join(dataDir, "preferences.json")

	seedRT := pluginruntime.New(dataDir, nil)
	if err := seedRT.WritePluginStoreKey("vendor.existing", "settings", json.RawMessage(`{"mode":"newer"}`)); err != nil {
		t.Fatalf("seed existing KV: %v", err)
	}
	_ = seedRT.Close(ctx)

	legacyJSON := `{
  "theme": "light",
  "plugins": {
    "vendor.existing": { "enabled": true, "settings": { "mode": "old" } },
    "vendor.ok":       { "enabled": true, "settings": { "limit": 7 } },
    "vendor.fail":     { "enabled": true, "settings": { "flag": "retry-me" } }
  }
}`
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write preferences.json: %v", err)
	}
	failStorePath := filepath.Join(dataDir, "plugin-data", "vendor.fail", "store.json")
	if err := os.MkdirAll(failStorePath, 0o700); err != nil {
		t.Fatalf("mkdir fault store.json: %v", err)
	}

	// 1. 首次启动：LegacyPluginSettings 只读提取，ImportStartupPluginSettings 部分失败时绝不消费源缓存（K012/K013）。
	loaded1, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("load prefs1: %v", err)
	}
	rt1 := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	app1 := &state.App{RT: rt1, DataDir: dataDir, Prefs: loaded1}
	var decodedOK struct {
		Limit int `json:"limit"`
	}
	if decErr := json.Unmarshal(app1.Prefs.LegacyPluginSettings()["vendor.ok"], &decodedOK); decErr != nil || decodedOK.Limit != 7 {
		t.Fatalf("LegacyPluginSettings mismatch: limit=%d err=%v", decodedOK.Limit, decErr)
	}
	pluginRT1 := pluginruntime.New(dataDir, nil)
	imported1, impErr := ImportStartupPluginSettings(app1, pluginRT1)
	if impErr == nil || imported1 != 1 {
		t.Fatalf("partial failure expected imported=1 err!=nil, got imported=%d err=%v", imported1, impErr)
	}
	if rem := app1.Prefs.LegacyPluginSettings(); len(rem) != 3 {
		t.Fatalf("K012/K013: 部分失败时源缓存必须完整保留以供重试，got=%+v", rem)
	}
	if err := pluginRT1.WritePluginStoreKey("vendor.ok", "settings", json.RawMessage(`{"limit":99}`)); err != nil {
		t.Fatalf("user edit vendor.ok KV: %v", err)
	}
	app1.SavePreferences()
	_ = pluginRT1.Close(ctx)
	rt1.Close(time.Second, nil, nil)

	// 2. 清除故障并重启重试：vendor.fail 补导成功，existing 与用户修改的 ok 均保持优先，且源缓存彻底消费剥离。
	if err := os.RemoveAll(failStorePath); err != nil {
		t.Fatalf("remove fault dir: %v", err)
	}
	loaded2, err := prefs.LoadPreferences(dataDir)
	if err != nil {
		t.Fatalf("load prefs2: %v", err)
	}
	if rem := loaded2.LegacyPluginSettings(); len(rem) != 3 {
		t.Fatalf("K013: 重启后应仍能读出全部待重试偏好，got=%+v", rem)
	}
	rt2 := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	app2 := &state.App{RT: rt2, DataDir: dataDir, Prefs: loaded2}
	pluginRT2 := pluginruntime.New(dataDir, nil)
	imported2, impErr2 := ImportStartupPluginSettings(app2, pluginRT2)
	if impErr2 != nil || imported2 != 1 {
		t.Fatalf("retry expected imported=1 err=nil, got imported=%d err=%v", imported2, impErr2)
	}
	if rem := app2.Prefs.LegacyPluginSettings(); len(rem) != 0 {
		t.Fatalf("K012: 全部确认落库后源缓存必须已消费清空，got=%+v", rem)
	}
	assertKV := func(pid, want string) {
		t.Helper()
		raw, found, rerr := pluginRT2.ReadPluginStoreKey(pid, "settings")
		var buf bytes.Buffer
		_ = json.Compact(&buf, raw)
		if rerr != nil || !found || buf.String() != want {
			t.Fatalf("KV %s mismatch: found=%v got=%s want=%s err=%v", pid, found, buf.String(), want, rerr)
		}
	}
	assertKV("vendor.existing", `{"mode":"newer"}`)
	assertKV("vendor.ok", `{"limit":99}`)
	assertKV("vendor.fail", `{"flag":"retry-me"}`)
	_ = pluginRT2.Close(ctx)
	rt2.Close(time.Second, nil, nil)

	// 3. 验证 K014/K015/K017 只读种子文件读取且不删除用户源文件，以及 ResolveAppDataDir。
	bindFile := filepath.Join(dataDir, "plugins", "plume.side-chat", "bindings.json")
	if err := os.MkdirAll(filepath.Dir(bindFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bindFile, []byte(`{"b":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	galleryFile := filepath.Join(dataDir, "image-gallery", "index.json")
	if err := os.MkdirAll(filepath.Dir(galleryFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(galleryFile, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	seeds, err := LoadStartupSeeds(dataDir, "plume.side-chat")
	if err != nil || string(seeds.Bindings) != `{"b":1}` || len(seeds.Marks) != 0 || string(seeds.Gallery) != "[]" {
		t.Fatalf("启动种子不完整：%+v err=%v", seeds, err)
	}
	if _, err := LoadStartupSeeds(dataDir, "../escape"); err == nil {
		t.Fatal("必须拒绝越界的种子路径")
	}
	if _, err := os.Stat(bindFile); err != nil {
		t.Fatalf("K017: bindings.json must not be deleted: %v", err)
	}
	if _, err := os.Stat(galleryFile); err != nil {
		t.Fatalf("K017: image-gallery/index.json must not be deleted: %v", err)
	}
	if got := ResolveAppDataDir(&state.App{RT: &state.Runtime{Data: &state.DataHub{DataDir: "/data/rt"}}}); got != "/data/rt" {
		t.Fatalf("ResolveAppDataDir fallback mismatch: %q", got)
	}
	if got := ResolveAppDataDir(nil); got != "" {
		t.Fatalf("ResolveAppDataDir(nil) got %q", got)
	}
}

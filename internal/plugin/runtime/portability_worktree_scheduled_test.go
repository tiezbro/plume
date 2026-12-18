// portability_worktree_scheduled_test.go 验证 vcs/worktree 与 scheduled 两大纯契约插件在仓库外独立 Go 1.22 模块
// 零源码改写构建后，经 InMemoryTransport 内置 v1.0.0、官方 Ed25519 签名 v2.0.0 真实 OS SandboxLauncher 沙箱接替、
// 第三方未授权密钥冒充拒载，以及卸载市场包无损回落内置 v1.0.0 的完整双路径闭环。
package pluginruntime

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/plugin/builtin/scheduled"
	"plume/internal/plugin/builtin/vcs/worktree"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/capext"
	capsched "plume/internal/plugin/runtime/capext/scheduled"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	portableWorktreeOfficialKeyID   = "plume-official-worktree-k1"
	portableWorktreeThirdPartyKeyID = "third-party-worktree-k1"
	portableSpoofWorktreeID         = "plume.spoof-worktree"

	portableScheduledOfficialKeyID   = "plume-official-scheduled-k1"
	portableScheduledThirdPartyKeyID = "third-party-scheduled-k1"
	portableSpoofScheduledID         = "plume.spoof-scheduled"
	portableNoEntryScheduledID       = "plume.scheduled-noentry"
	portableHostNativeScheduledID    = "plume.scheduled-hostnative"
	portableNativeViewScheduledID    = "plume.scheduled-nativeview"
)

type portabilityDeleteNoteResult struct {
	Show        bool     `json:"show"`
	Title       string   `json:"title,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	Uncommitted []string `json:"uncommitted,omitempty"`
	Unmerged    int      `json:"unmerged,omitempty"`
}

type portabilityScheduledListResult struct {
	Locale             string                    `json:"locale"`
	Tasks              []pluginapi.ScheduledTask `json:"tasks"`
	UnseenFailureCount int                       `json:"unseenFailureCount"`
	ServerNowUnixMs    int64                     `json:"serverNowUnixMs"`
	SessionStatus      map[string]struct {
		Exists bool   `json:"exists"`
		Status string `json:"status,omitempty"`
	} `json:"sessionStatus,omitempty"`
}

type portabilityScheduledSaveResult struct {
	Task               pluginapi.ScheduledTask   `json:"task"`
	MarkedCount        int                       `json:"markedCount"`
	Tasks              []pluginapi.ScheduledTask `json:"tasks"`
	UnseenFailureCount int                       `json:"unseenFailureCount"`
}

type portabilityScheduledRunNowResult struct {
	Task      pluginapi.ScheduledTask   `json:"task"`
	SessionID string                    `json:"sessionId"`
	Tasks     []pluginapi.ScheduledTask `json:"tasks"`
}

type portabilityScheduledCheckDueResult struct {
	Triggered          int                       `json:"triggered"`
	Tasks              []pluginapi.ScheduledTask `json:"tasks"`
	UnseenFailureCount int                       `json:"unseenFailureCount"`
}

type portabilityVirtualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newPortabilityVirtualClock(initial time.Time) *portabilityVirtualClock {
	return &portabilityVirtualClock{now: initial}
}

func (c *portabilityVirtualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *portabilityVirtualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	next := c.now
	c.mu.Unlock()
	return next
}

type portabilityScheduledLaunch struct {
	TaskID    string
	SessionID string
}

type portabilityScheduledHost struct {
	store     *session.Store
	workDir   string
	mu        sync.Mutex
	busy      map[string]bool
	launchFn  func(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error)
	launches  []portabilityScheduledLaunch
	seq       int
	changeCnt atomic.Int32
}

func newPortabilityScheduledHost(store *session.Store, workDir string) *portabilityScheduledHost {
	return &portabilityScheduledHost{
		store:   store,
		workDir: workDir,
		busy:    make(map[string]bool),
	}
}

func (h *portabilityScheduledHost) setBusy(sessionID string, busy bool) {
	h.mu.Lock()
	h.busy[sessionID] = busy
	h.mu.Unlock()
}

func (h *portabilityScheduledHost) setLaunchFn(fn func(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error)) {
	h.mu.Lock()
	h.launchFn = fn
	h.mu.Unlock()
}

func (h *portabilityScheduledHost) launchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.launches)
}

func (h *portabilityScheduledHost) IsSessionBusy(_ context.Context, sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy[sessionID]
}

func (h *portabilityScheduledHost) LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
	h.mu.Lock()
	customFn := h.launchFn
	h.mu.Unlock()

	if customFn != nil {
		sid, aid, err := customFn(ctx, task)
		if err == nil && sid != "" {
			h.mu.Lock()
			h.launches = append(h.launches, portabilityScheduledLaunch{TaskID: task.ID, SessionID: sid})
			h.mu.Unlock()
		}
		return sid, aid, err
	}

	h.mu.Lock()
	h.seq++
	seq := h.seq
	h.mu.Unlock()

	cwd := strings.TrimSpace(task.CWD)
	if cwd == "" {
		cwd = h.workDir
	}
	sess, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-sched",
		CWD:       cwd,
		Title:     fmt.Sprintf("Scheduled Run %d: %s", seq, task.Name),
	})
	if err != nil {
		return "", "", err
	}
	h.mu.Lock()
	h.launches = append(h.launches, portabilityScheduledLaunch{TaskID: task.ID, SessionID: sess.ID})
	h.mu.Unlock()
	return sess.ID, "plume-builtin", nil
}

func (h *portabilityScheduledHost) OnTasksChanged() {
	h.changeCnt.Add(1)
}

func portabilityRunGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Plume Portability Test",
		"GIT_AUTHOR_EMAIL=portability@plume.local",
		"GIT_COMMITTER_NAME=Plume Portability Test",
		"GIT_COMMITTER_EMAIL=portability@plume.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initPortabilityGitRepo(t *testing.T) string {
	t.Helper()
	dir := e2eEvalDir(t.TempDir())
	portabilityRunGit(t, dir, "init", "-b", "main")
	// 禁用宿主机可能开启的全局 GPG 签名，确保临时仓库内 commit 与 merge 稳定可复现。
	portabilityRunGit(t, dir, "config", "commit.gpgsign", "false")
	portabilityRunGit(t, dir, "config", "user.name", "Plume Portability Test")
	portabilityRunGit(t, dir, "config", "user.email", "portability@plume.local")
	e2eWriteFile(t, filepath.Join(dir, "README.md"), []byte("plume portability base\n"), 0o600)
	portabilityRunGit(t, dir, "add", "README.md")
	portabilityRunGit(t, dir, "commit", "-m", "initial base commit")
	return dir
}

func invokeUIRPCResult[T any](t *testing.T, ctx context.Context, rt *Runtime, pluginID string, req pluginapi.UIRPCRequest) T {
	t.Helper()
	gen, seq := ensureTestSurfaceMounted(t, ctx, rt, pluginID, req.SurfaceID, req.SessionID, req.Method)
	resp, err := rt.InvokeUIRPC(ctx, pluginID, gen, seq, req)
	e2eMust(t, err, fmt.Sprintf("%s InvokeUIRPC(%s)", pluginID, req.Method))
	var out T
	e2eMust(t, json.Unmarshal(resp.Result, &out), fmt.Sprintf("%s decode %s result (%s)", pluginID, req.Method, string(resp.Result)))
	return out
}

func surfaceDocumentContainsText(doc uischema.Document, needle string) bool {
	if strings.Contains(doc.Title, needle) || strings.Contains(doc.Subtitle, needle) || strings.Contains(doc.Badge, needle) {
		return true
	}
	var walk func(nodes []uischema.Node) bool
	walk = func(nodes []uischema.Node) bool {
		for _, n := range nodes {
			if strings.Contains(n.Text, needle) || strings.Contains(n.Label, needle) || strings.Contains(n.Title, needle) {
				return true
			}
			if walk(n.Children) {
				return true
			}
		}
		return false
	}
	return walk(doc.Nodes)
}

func assertScheduledNoUIAssets(t *testing.T, rt *Runtime, pluginID string, manifest pluginapi.Manifest) {
	t.Helper()
	if len(manifest.UIAssets) != 0 {
		t.Fatalf("%q manifest must not declare embedded HTML UIAssets, got %+v", pluginID, manifest.UIAssets)
	}
	if _, _, _, staged := rt.StagedUIAssets(pluginID); staged {
		t.Fatalf("%q must not stage HTML UIAssets on disk", pluginID)
	}
}

func stripScheduledPageSlot(m pluginapi.Manifest) pluginapi.Manifest {
	out := m
	slots := make([]pluginapi.UISlotDecl, 0, len(m.UISlots))
	for _, sl := range m.UISlots {
		if sl.Kind == pluginapi.UISlotPage && strings.TrimSpace(sl.Entry) == "" {
			continue
		}
		slots = append(slots, sl)
	}
	out.UISlots = slots
	return out
}

func installSignedRawManifestPlugin(
	t *testing.T,
	pluginsDir, pluginID string,
	rawManifest, binBytes []byte,
	keyID string,
	priv ed25519.PrivateKey,
) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin" + e2eExeExt()
	pluginDir := filepath.Join(pluginsDir, pluginID)
	e2eMust(t, os.RemoveAll(pluginDir), "clean raw plugin dir "+pluginID)
	e2eWriteFile(t, filepath.Join(pluginDir, filepath.FromSlash(artPath)), binBytes, 0o700)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600)
	sigRaw, err := pluginhost.SignManifest(rawManifest, keyID, priv)
	e2eMust(t, err, "sign raw manifest "+pluginID)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.sig"), sigRaw, 0o600)
}

func assertExternalManifestRejected(t *testing.T, rt *Runtime, pluginID, wantReasonSubstr string) {
	t.Helper()
	entry, ok := e2eFindEntry(rt, pluginID)
	if !ok {
		t.Fatalf("expected invalid external %q to appear as rejected catalog entry", pluginID)
	}
	if entry.Status != pluginhost.StatusDisabled || entry.DisabledCode != pluginapi.CodeInvalidManifest {
		t.Fatalf("invalid external %q must be rejected with CodeInvalidManifest, got %+v", pluginID, entry)
	}
	if wantReasonSubstr != "" && !strings.Contains(entry.DisabledReason, wantReasonSubstr) {
		t.Fatalf("invalid external %q reason %q missing %q", pluginID, entry.DisabledReason, wantReasonSubstr)
	}
	if pid, running := rt.Host().RunningPID(pluginID); running || pid != 0 {
		t.Fatalf("invalid external %q must never start a process, running=%v pid=%d", pluginID, running, pid)
	}
}

func assertDiskScheduledTasksContain(t *testing.T, tasksPath string, wantIDs ...string) {
	t.Helper()
	raw, err := os.ReadFile(tasksPath)
	e2eMust(t, err, "read persisted tasks.json at "+tasksPath)
	var payload struct {
		Version int                       `json:"version"`
		Tasks   []pluginapi.ScheduledTask `json:"tasks"`
	}
	e2eMust(t, json.Unmarshal(raw, &payload), "decode persisted tasks.json")
	if payload.Version != 1 {
		t.Fatalf("expected tasks.json version=1, got %d", payload.Version)
	}
	found := make(map[string]bool, len(payload.Tasks))
	for _, item := range payload.Tasks {
		found[item.ID] = true
	}
	for _, id := range wantIDs {
		if !found[id] {
			t.Fatalf("persisted %s missing task %q (present=%+v)", tasksPath, id, payload.Tasks)
		}
	}
}

func TestPortabilityWorktreeScheduled(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	repoRoot := portabilityRepoRoot(t)

	t.Run("Worktree", func(t *testing.T) {
		runPortabilityWorktreeSubtest(t, repoRoot)
	})

	t.Run("Scheduled", func(t *testing.T) {
		runPortabilityScheduledSubtest(t, repoRoot)
	})
}

func runPortabilityWorktreeSubtest(t *testing.T, repoRoot string) {
	ctx := context.Background()

	// 1. 仓库外独立 Go 1.22 模块零源码改动构建 vcs/worktree（仅依赖 github.com/wJiaaa/plume/pkg）。
	worktreeMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-worktree/worktree"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := worktree.NewServer(pluginapi.Identity{
		ID:      "plume.worktree",
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	wtBin, wtSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-worktree",
		"worktree",
		"internal/plugin/builtin/vcs/worktree",
		worktreeMainSrc,
	)

	// 2. 初始化临时真实 Git 仓库、*wt.Coordinator、capext.NewCoordinatorWorktreeOps 与真实 SandboxLauncher。
	repo := initPortabilityGitRepo(t)
	dataDir := e2eEvalDir(t.TempDir())
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	coord := wt.NewCoordinator(dataDir)
	var activeMu sync.Mutex
	activeSessions := map[string]bool{}
	setSessionActive := func(sid string, active bool) {
		activeMu.Lock()
		activeSessions[sid] = active
		activeMu.Unlock()
	}
	worktreeOps := capext.NewCoordinatorWorktreeOps(coord, capext.CoordinatorWorktreeHooks{
		ActiveSessionIDs: func(context.Context) map[string]bool {
			activeMu.Lock()
			defer activeMu.Unlock()
			cp := make(map[string]bool, len(activeSessions))
			for k, v := range activeSessions {
				cp[k] = v
			}
			return cp
		},
	})

	policy, officialPriv := newOfficialPlumeTrustPolicy(t, portableWorktreeOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, portableWorktreeThirdPartyKeyID, []string{"plume.", "thirdparty."})

	// 安装第三方非官方密钥签发的伪造 plume.spoof-worktree，验证独立冒充 plume.* 被严格拒载。
	_, spoofManifest := worktree.NewServer(pluginapi.Identity{
		ID:      portableSpoofWorktreeID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	installOfficialSignedPlumePlugin(t, pluginsDir, spoofManifest, wtBin, wtSHA, nil, portableWorktreeThirdPartyKeyID, thirdPartyPriv)

	sandboxLauncher := newRealSandboxLauncher(t)
	var surfMu sync.Mutex
	surfState := pluginsurface.NewState(nil)
	var actionMu sync.Mutex
	var hostActions []uischema.HostAction

	rt := NewWithConfig(pluginhost.Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: pluginsDir},
		},
		Launcher:    sandboxLauncher,
		TrustPolicy: policy,
	}, func(fn func()) {
		surfMu.Lock()
		defer surfMu.Unlock()
		fn()
	})
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		sandboxLauncher.assertZeroResidual(t)
	})
	rt.Attach(surfState.SetSurfaces)
	rt.BindExtendedCapabilities(capext.Deps{
		WorktreeOps: worktreeOps,
		DataDir:     dataDir,
	})
	rt.SetHostActionBridge(func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
		actionMu.Lock()
		hostActions = append(hostActions, act)
		actionMu.Unlock()
		return json.RawMessage(`{"ok":true}`), nil
	})

	builtinManifest, builtinRun := worktree.ContractSpec(pluginapi.Identity{
		ID:      worktree.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinManifest,
		RunStream: builtinRun,
	}), "register builtin plume.worktree@1.0.0")

	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync for plume.worktree")
	assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofWorktreeID)

	// 路径 A：进程内 InMemoryTransport OriginBuiltin v1.0.0 完整工作树闭环。
	const sidBuiltin = "sess-wt-builtin"
	sel := true
	wsA, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID:        sidBuiltin,
		ProjectID:        "proj-wt",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: &sel,
	})
	e2eMust(t, err, "PrepareTurnWorkspace for "+sidBuiltin)
	if !wsA.Created || wsA.CWD == "" || wsA.Record.Branch == "" {
		t.Fatalf("expected created worktree for %s, got %+v", sidBuiltin, wsA)
	}
	setSessionActive(sidBuiltin, true)

	// 提交 1 个新文件并制造 1 个未提交脏文件，随后逐项验证全部 UI RPC。
	e2eWriteFile(t, filepath.Join(wsA.CWD, "builtin_feature.txt"), []byte("builtin worktree commit\n"), 0o600)
	portabilityRunGit(t, wsA.CWD, "add", "builtin_feature.txt")
	portabilityRunGit(t, wsA.CWD, "commit", "-m", "builtin worktree change")
	e2eWriteFile(t, filepath.Join(wsA.CWD, "dirty_builtin.txt"), []byte("uncommitted builtin change\n"), 0o600)

	cfgBefore := invokeUIRPCResult[pluginapi.WorktreeConfigResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.SettingsSlotID,
		Method:    "worktree.get_config",
	})
	if cfgBefore.ResolvedRootDir == "" || cfgBefore.Config.KeepLimit <= 0 {
		t.Fatalf("builtin worktree.get_config unexpected: %+v", cfgBefore)
	}
	assertCatalogPhaseReady(t, rt, worktree.PluginID, pluginhost.OriginBuiltin)
	if pid, running := rt.Host().RunningPID(worktree.PluginID); !running || pid != 0 {
		t.Fatalf("builtin plume.worktree must run in-process with pid=0, got running=%v pid=%d", running, pid)
	}
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("builtin plume.worktree must spawn 0 external procs, got %+v", stats)
	}

	cfgSaved := invokeUIRPCResult[pluginapi.WorktreeConfigResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.SettingsSlotID,
		Method:    "worktree.save_config",
		Args:      json.RawMessage(`{"autoClean":true,"keepLimit":7,"fetchFirst":false}`),
	})
	if !cfgSaved.Config.AutoClean || cfgSaved.Config.KeepLimit != 7 || cfgSaved.Config.FetchFirst {
		t.Fatalf("builtin worktree.save_config unexpected: %+v", cfgSaved)
	}
	cfgReload := invokeUIRPCResult[pluginapi.WorktreeConfigResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.SettingsSlotID,
		Method:    "worktree.get_config",
	})
	if !cfgReload.Config.AutoClean || cfgReload.Config.KeepLimit != 7 {
		t.Fatalf("builtin worktree.get_config after save unexpected: %+v", cfgReload)
	}

	statusA := invokeUIRPCResult[pluginapi.WorktreeStatusResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidBuiltin,
		Method:    "worktree.status",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-builtin","refresh":true}`),
	})
	if !statusA.HasActiveWorktree || statusA.Branch != wsA.Record.Branch || statusA.Base != "main" ||
		!statusA.Exists || !statusA.Dirty || statusA.UnmergedCount != 1 || !slices.Contains(statusA.Uncommitted, "dirty_builtin.txt") {
		t.Fatalf("builtin worktree.status unexpected: %+v", statusA)
	}

	listA := invokeUIRPCResult[pluginapi.WorktreeListResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.SettingsSlotID,
		Method:    "worktree.list",
		Args:      json.RawMessage(`{"refresh":true}`),
	})
	if len(listA.Items) != 1 || listA.Items[0].SessionID != sidBuiltin || !listA.Items[0].Dirty || !listA.Items[0].Active || listA.Config.KeepLimit != 7 {
		t.Fatalf("builtin worktree.list unexpected: %+v", listA)
	}

	noteDirtyA := invokeUIRPCResult[portabilityDeleteNoteResult](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.DeleteNoteSlotID,
		SessionID: sidBuiltin,
		Method:    "session.deleteNote",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-builtin"}`),
	})
	if !noteDirtyA.Show || noteDirtyA.Branch != wsA.Record.Branch || noteDirtyA.Unmerged != 1 ||
		!slices.Contains(noteDirtyA.Uncommitted, "dirty_builtin.txt") || !strings.Contains(noteDirtyA.Title, wsA.Record.Branch) {
		t.Fatalf("builtin dirty session.deleteNote unexpected: %+v", noteDirtyA)
	}

	// 提交脏文件后经 worktree.merge 合并回基分支 main，验证主仓真实落盘与 deleteNote 风险清零。
	portabilityRunGit(t, wsA.CWD, "add", "dirty_builtin.txt")
	portabilityRunGit(t, wsA.CWD, "commit", "-m", "commit builtin dirty file")
	mergeA := invokeUIRPCResult[pluginapi.WorktreeMergeResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidBuiltin,
		Method:    "worktree.merge",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-builtin"}`),
	})
	if mergeA.AlreadyUpToDate || mergeA.Commits != 2 || mergeA.BaseBranch != "main" || mergeA.SourceBranch != wsA.Record.Branch || mergeA.MergedCommit == "" {
		t.Fatalf("builtin worktree.merge unexpected: %+v", mergeA)
	}
	for _, f := range []string{"builtin_feature.txt", "dirty_builtin.txt"} {
		if _, statErr := os.Stat(filepath.Join(repo, f)); statErr != nil {
			t.Fatalf("expected merged file %q in main repo after builtin merge: %v", f, statErr)
		}
	}
	noteCleanA := invokeUIRPCResult[portabilityDeleteNoteResult](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.DeleteNoteSlotID,
		SessionID: sidBuiltin,
		Method:    "session.deleteNote",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-builtin"}`),
	})
	if noteCleanA.Show || len(noteCleanA.Uncommitted) != 0 || noteCleanA.Unmerged != 0 {
		t.Fatalf("expected clean builtin session.deleteNote after merge, got %+v", noteCleanA)
	}

	// 对抗检查：无 AllowReservedPlume 的第三方密钥冒充更高版本 plume.worktree@3.0.0 绝不接替内置 1.0.0。
	_, thirdPartyV3 := worktree.NewServer(pluginapi.Identity{
		ID:      worktree.PluginID,
		Version: "3.0.0",
		API:     pluginapi.V2_2Range,
	})
	installOfficialSignedPlumePlugin(t, pluginsDir, thirdPartyV3, wtBin, wtSHA, nil, portableWorktreeThirdPartyKeyID, thirdPartyPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after third-party plume.worktree@3.0.0")
	assertFallbackToBuiltinInProcess(t, rt, worktree.PluginID, "1.0.0")
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("third-party plume.worktree@3.0.0 must never launch external process, got %+v", stats)
	}

	// 路径 B：官方 Ed25519 签名 v2.0.0 独立二进制经真实 SandboxLauncher 接替运行（外部 PID > 0）。
	_, officialV2 := worktree.NewServer(pluginapi.Identity{
		ID:      worktree.PluginID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	installOfficialSignedPlumePlugin(t, pluginsDir, officialV2, wtBin, wtSHA, nil, portableWorktreeOfficialKeyID, officialPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync for official plume.worktree@2.0.0")

	const sidMarket = "sess-wt-market"
	wsB, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID:        sidMarket,
		ProjectID:        "proj-wt",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: &sel,
	})
	e2eMust(t, err, "PrepareTurnWorkspace for "+sidMarket)
	if !wsB.Created || wsB.CWD == "" || wsB.Record.Branch == "" {
		t.Fatalf("expected created worktree for %s, got %+v", sidMarket, wsB)
	}
	setSessionActive(sidMarket, true)

	e2eWriteFile(t, filepath.Join(wsB.CWD, "market_feature.txt"), []byte("sandbox market commit\n"), 0o600)
	portabilityRunGit(t, wsB.CWD, "add", "market_feature.txt")
	portabilityRunGit(t, wsB.CWD, "commit", "-m", "sandbox market change")
	e2eWriteFile(t, filepath.Join(wsB.CWD, "dirty_market.txt"), []byte("sandbox dirty file\n"), 0o600)

	// plume.worktree 声明 ActivationOnDemand，首次 UI RPC 触发 SandboxLauncher 按需拉起外部 v2.0.0 进程。
	statusB := invokeUIRPCResult[pluginapi.WorktreeStatusResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidMarket,
		Method:    "worktree.status",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market","refresh":true}`),
	})
	extPID := assertOfficialMarketSupersedesBuiltin(t, rt, worktree.PluginID, "2.0.0")
	if extPID <= 0 {
		t.Fatalf("expected external SandboxLauncher PID > 0 for plume.worktree@2.0.0, got %d", extPID)
	}
	if !statusB.HasActiveWorktree || statusB.Branch != wsB.Record.Branch || statusB.Base != "main" ||
		!statusB.Exists || !statusB.Dirty || statusB.UnmergedCount != 1 || !slices.Contains(statusB.Uncommitted, "dirty_market.txt") {
		t.Fatalf("market v2.0.0 worktree.status unexpected: %+v", statusB)
	}

	listB := invokeUIRPCResult[pluginapi.WorktreeListResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.SettingsSlotID,
		Method:    "worktree.list",
		Args:      json.RawMessage(`{"refresh":true}`),
	})
	if len(listB.Items) != 2 || listB.Config.KeepLimit != 7 || !listB.Config.AutoClean {
		t.Fatalf("market v2.0.0 worktree.list unexpected (expected 2 items & preserved config): %+v", listB)
	}

	noteDirtyB := invokeUIRPCResult[portabilityDeleteNoteResult](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.DeleteNoteSlotID,
		SessionID: sidMarket,
		Method:    "session.deleteNote",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market"}`),
	})
	if !noteDirtyB.Show || noteDirtyB.Branch != wsB.Record.Branch || noteDirtyB.Unmerged != 1 ||
		!slices.Contains(noteDirtyB.Uncommitted, "dirty_market.txt") {
		t.Fatalf("market v2.0.0 dirty session.deleteNote unexpected: %+v", noteDirtyB)
	}

	// 脏树直接 merge 必须报错且不破坏未提交文件；提交后执行 merge 合并至 main 并验证幂等查询。
	wtGen, wtSeq := ensureTestSurfaceMounted(t, ctx, rt, worktree.PluginID, worktree.ComposerChipSlotID, sidMarket, "worktree.merge")
	if _, dirtyMergeErr := rt.InvokeUIRPC(ctx, worktree.PluginID, wtGen, wtSeq, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidMarket,
		Method:    "worktree.merge",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market"}`),
	}); dirtyMergeErr == nil {
		t.Fatal("market v2.0.0 worktree.merge on dirty worktree must fail")
	}

	portabilityRunGit(t, wsB.CWD, "add", "dirty_market.txt")
	portabilityRunGit(t, wsB.CWD, "commit", "-m", "commit market dirty file")
	mergeB := invokeUIRPCResult[pluginapi.WorktreeMergeResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidMarket,
		Method:    "worktree.merge",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market"}`),
	})
	if mergeB.AlreadyUpToDate || mergeB.Commits != 2 || mergeB.BaseBranch != "main" || mergeB.SourceBranch != wsB.Record.Branch || mergeB.MergedCommit == "" {
		t.Fatalf("market v2.0.0 worktree.merge unexpected: %+v", mergeB)
	}
	for _, f := range []string{"market_feature.txt", "dirty_market.txt"} {
		if _, statErr := os.Stat(filepath.Join(repo, f)); statErr != nil {
			t.Fatalf("expected merged file %q in main repo after market merge: %v", f, statErr)
		}
	}
	mergeIdempotent := invokeUIRPCResult[pluginapi.WorktreeMergeResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidMarket,
		Method:    "worktree.merge",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market"}`),
	})
	if !mergeIdempotent.AlreadyUpToDate {
		t.Fatalf("expected AlreadyUpToDate on second market worktree.merge, got %+v", mergeIdempotent)
	}
	noteCleanB := invokeUIRPCResult[portabilityDeleteNoteResult](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.DeleteNoteSlotID,
		SessionID: sidMarket,
		Method:    "session.deleteNote",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market"}`),
	})
	if noteCleanB.Show {
		t.Fatalf("expected clean market session.deleteNote after merge, got %+v", noteCleanB)
	}

	// 路径 C：卸载市场包后外部 PID 归 0 并无损回落内置 v1.0.0，继续正常响应 worktree.status。
	e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, worktree.PluginID)), "uninstall market plume.worktree")
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market plume.worktree")
	assertFallbackToBuiltinInProcess(t, rt, worktree.PluginID, "1.0.0")
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("expected 0 external RunningProcs after plume.worktree fallback, got %+v", stats)
	}
	if entry, found := e2eFindEntry(rt, worktree.PluginID); !found || len(entry.Shadows) != 0 {
		t.Fatalf("expected plume.worktree Shadows cleared after uninstall, found=%v shadows=%v", found, entry.Shadows)
	}

	statusFallback := invokeUIRPCResult[pluginapi.WorktreeStatusResponse](t, ctx, rt, worktree.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: worktree.ComposerChipSlotID,
		SessionID: sidMarket,
		Method:    "worktree.status",
		Args:      json.RawMessage(`{"sessionId":"sess-wt-market","refresh":true}`),
	})
	if !statusFallback.HasActiveWorktree || statusFallback.Branch != wsB.Record.Branch || statusFallback.Dirty || statusFallback.UnmergedCount != 0 {
		t.Fatalf("fallback builtin worktree.status unexpected: %+v", statusFallback)
	}
	assertCatalogPhaseReady(t, rt, worktree.PluginID, pluginhost.OriginBuiltin)
	if pid, running := rt.Host().RunningPID(worktree.PluginID); !running || pid != 0 {
		t.Fatalf("fallback builtin plume.worktree must run in-process with pid=0, got running=%v pid=%d", running, pid)
	}
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("fallback builtin plume.worktree must have 0 external RunningProcs, got %+v", stats)
	}
	actionMu.Lock()
	notifyCount := len(hostActions)
	actionMu.Unlock()
	if notifyCount == 0 {
		t.Fatal("expected worktree save_config/merge to emit HostActionNotify feedback")
	}
}

func runPortabilityScheduledSubtest(t *testing.T, repoRoot string) {
	ctx := context.Background()

	// 1. 仓库外独立 Go 1.22 模块零源码改动构建 scheduled（零 HTML 静态资产，仅依赖 github.com/wJiaaa/plume/pkg）。
	scheduledMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-scheduled/scheduled"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := scheduled.NewServer(pluginapi.Identity{
		ID:      "plume.scheduled",
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	schedBin, schedSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-scheduled",
		"scheduled",
		"internal/plugin/builtin/scheduled",
		scheduledMainSrc,
	)

	// 2. 初始化真实 session.Store、真实 scheduled.Scheduler（虚拟时钟 + <DataDir>/plugins/plume.scheduled/tasks.json）
	//    与真实 SandboxLauncher；将市场包安装根目录与持久化数据目录分离，同时把 <DataDir>/plugins 加入扫描根以覆盖数据目录跳过守卫。
	dataDir := e2eEvalDir(t.TempDir())
	marketPluginsDir := filepath.Join(dataDir, "market-plugins")
	dataPluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	workDir := e2eEvalDir(t.TempDir())

	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	e2eMust(t, err, "open session store for scheduled")
	t.Cleanup(func() { _ = store.Close() })

	clock := newPortabilityVirtualClock(time.Date(2026, 6, 15, 9, 0, 0, 0, time.UTC))
	schedHost := newPortabilityScheduledHost(store, workDir)
	sched, err := capsched.NewScheduler(dataDir, schedHost, capsched.SchedulerOptions{
		Clock: clock.Now,
	})
	e2eMust(t, err, "NewScheduledTaskScheduler")
	tasksPath := capsched.StorePath(dataDir)
	wantTasksPath := filepath.Join(dataDir, "plugins", scheduled.PluginID, "tasks.json")
	if tasksPath != wantTasksPath {
		t.Fatalf("unexpected tasks store path: got=%q want=%q", tasksPath, wantTasksPath)
	}

	policy, officialPriv := newOfficialPlumeTrustPolicy(t, portableScheduledOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, portableScheduledThirdPartyKeyID, []string{"plume.", "thirdparty."})

	// 安装第三方未授权密钥签发的伪造 plume.spoof-scheduled，验证严格拒载与零进程。
	spoofManifest, err := scheduled.BuildManifest(pluginapi.Identity{
		ID:      portableSpoofScheduledID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "BuildManifest spoof scheduled")
	installOfficialSignedPlumePlugin(t, marketPluginsDir, stripScheduledPageSlot(spoofManifest), schedBin, schedSHA, nil, portableScheduledThirdPartyKeyID, thirdPartyPriv)

	// 对抗反例（D35/I21）：官方密钥签发的外置空入口大页、废弃 host_native 与 nativeView 清单均须返 CodeInvalidManifest 且零进程。
	noEntryManifest, err := scheduled.BuildManifest(pluginapi.Identity{
		ID:      portableNoEntryScheduledID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "BuildManifest no-entry scheduled")
	installOfficialSignedPlumePlugin(t, marketPluginsDir, noEntryManifest, schedBin, schedSHA, nil, portableScheduledOfficialKeyID, officialPriv)

	targetPlat := pluginhost.CurrentPlatform()
	artRelPath := "bin/" + targetPlat + "/plugin" + e2eExeExt()
	rawHostNative := fmt.Sprintf(
		`{"manifestVersion":2,"id":%q,"version":"2.0.0","displayName":"Legacy HostNative","api":{"major":2,"minMinor":2,"maxMinor":2},"runtime":"native","artifacts":{%q:{"path":%q,"sha256":%q,"size":%d}},"uiSlots":[{"kind":"page","id":"scheduled","title":"Scheduled","entry":"ui/index.html","presentation":"host_native"}]}`,
		portableHostNativeScheduledID, targetPlat, artRelPath, schedSHA, len(schedBin),
	)
	installSignedRawManifestPlugin(t, marketPluginsDir, portableHostNativeScheduledID, []byte(rawHostNative), schedBin, portableScheduledOfficialKeyID, officialPriv)

	rawNativeView := fmt.Sprintf(
		`{"manifestVersion":2,"id":%q,"version":"2.0.0","displayName":"Legacy NativeView","api":{"major":2,"minMinor":2,"maxMinor":2},"runtime":"native","artifacts":{%q:{"path":%q,"sha256":%q,"size":%d}},"uiSlots":[{"kind":"page","id":"scheduled","title":"Scheduled","entry":"ui/index.html","nativeView":"scheduled"}]}`,
		portableNativeViewScheduledID, targetPlat, artRelPath, schedSHA, len(schedBin),
	)
	installSignedRawManifestPlugin(t, marketPluginsDir, portableNativeViewScheduledID, []byte(rawNativeView), schedBin, portableScheduledOfficialKeyID, officialPriv)

	sandboxLauncher := newRealSandboxLauncher(t)
	var surfMu sync.Mutex
	surfState := pluginsurface.NewState(nil)
	var actionMu sync.Mutex
	var hostActions []uischema.HostAction

	rt := NewWithConfig(pluginhost.Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: marketPluginsDir},
			{Origin: pluginhost.OriginMarket, Dir: dataPluginsDir},
		},
		Launcher:    sandboxLauncher,
		TrustPolicy: policy,
	}, func(fn func()) {
		surfMu.Lock()
		defer surfMu.Unlock()
		fn()
	})
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		sandboxLauncher.assertZeroResidual(t)
	})
	rt.Attach(surfState.SetSurfaces)
	rt.BindExtendedCapabilities(capext.Deps{
		Store:        store,
		ScheduledOps: sched,
		DataDir:      dataDir,
	})
	rt.SetHostActionBridge(func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
		actionMu.Lock()
		hostActions = append(hostActions, act)
		actionMu.Unlock()
		return json.RawMessage(`{"ok":true}`), nil
	})

	builtinManifest, builtinRun := scheduled.ContractSpec(pluginapi.Identity{
		ID:      scheduled.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinManifest,
		RunStream: builtinRun,
	}), "register builtin plume.scheduled@1.0.0")

	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync for plume.scheduled")
	assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofScheduledID)
	assertExternalManifestRejected(t, rt, portableNoEntryScheduledID, "entry")
	assertExternalManifestRejected(t, rt, portableHostNativeScheduledID, "")
	assertExternalManifestRejected(t, rt, portableNativeViewScheduledID, "")
	assertScheduledNoUIAssets(t, rt, scheduled.PluginID, builtinManifest)

	// 路径 A：进程内 InMemoryTransport OriginBuiltin v1.0.0（save / tasks.json / list / run_now 单飞去重 / check_due / SlotComposerAbove 失败提示）。
	saveArgsA, err := json.Marshal(map[string]any{
		"task": map[string]any{
			"name":            "内置定时巡检",
			"prompt":          "检查工作区状态并汇报",
			"cwd":             workDir,
			"enabled":         true,
			"kind":            pluginapi.ScheduledTaskKindInterval,
			"intervalMinutes": 15,
		},
	})
	e2eMust(t, err, "marshal builtin scheduled.save args")
	saveA := invokeUIRPCResult[portabilityScheduledSaveResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.save",
		Args:      saveArgsA,
	})
	if saveA.Task.ID == "" || saveA.Task.Name != "内置定时巡检" || len(saveA.Tasks) != 1 || saveA.Task.NextRunAt <= clock.Now().UnixMilli() {
		t.Fatalf("builtin scheduled.save unexpected: %+v", saveA)
	}
	taskAID := saveA.Task.ID
	assertDiskScheduledTasksContain(t, tasksPath, taskAID)

	assertCatalogPhaseReady(t, rt, scheduled.PluginID, pluginhost.OriginBuiltin)
	if pid, running := rt.Host().RunningPID(scheduled.PluginID); !running || pid != 0 {
		t.Fatalf("builtin plume.scheduled must run in-process with pid=0, got running=%v pid=%d", running, pid)
	}
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("builtin plume.scheduled must spawn 0 external procs, got %+v", stats)
	}

	listA := invokeUIRPCResult[portabilityScheduledListResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.list",
	})
	if len(listA.Tasks) != 1 || listA.Tasks[0].ID != taskAID || listA.ServerNowUnixMs != clock.Now().UnixMilli() {
		t.Fatalf("builtin scheduled.list unexpected: %+v", listA)
	}

	// 验证同任务 scheduled.run_now 严格单飞互斥（用通道精确对齐在途启动，零 sleep）。
	runSingleFlight := func(label, surfaceID, taskID string) string {
		t.Helper()
		entered := make(chan struct{})
		release := make(chan struct{})
		var gateCalls atomic.Int32
		beforeLaunches := schedHost.launchCount()
		schedHost.setLaunchFn(func(lctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
			if gateCalls.Add(1) == 1 {
				close(entered)
				<-release
			}
			sess, serr := store.CreateWithOptions(lctx, session.CreateOptions{
				ProjectID: "proj-sched",
				CWD:       workDir,
				Title:     label + " run " + task.ID,
			})
			if serr != nil {
				return "", "", serr
			}
			return sess.ID, "plume-builtin", nil
		})
		defer schedHost.setLaunchFn(nil)

		runArgs, merr := json.Marshal(map[string]any{"taskId": taskID})
		e2eMust(t, merr, label+" marshal run_now args")

		schedGen, schedSeq := ensureTestSurfaceMounted(t, ctx, rt, scheduled.PluginID, surfaceID, "", "scheduled.run_now")
		var (
			wg      sync.WaitGroup
			first   portabilityScheduledRunNowResult
			firstEr error
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, rerr := rt.InvokeUIRPC(ctx, scheduled.PluginID, schedGen, schedSeq, pluginapi.UIRPCRequest{
				SurfaceID: surfaceID,
				Method:    "scheduled.run_now",
				Args:      runArgs,
			})
			if rerr != nil {
				firstEr = rerr
				return
			}
			firstEr = json.Unmarshal(resp.Result, &first)
		}()

		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s timed out waiting for first scheduled.run_now to enter LaunchScheduledTask", label)
		}

		// 首个调用仍在执行中时，同任务二次 run_now 必须以 CodeBusy 拒绝。
		_, dupErr := rt.InvokeUIRPC(ctx, scheduled.PluginID, schedGen, schedSeq, pluginapi.UIRPCRequest{
			SurfaceID: surfaceID,
			Method:    "scheduled.run_now",
			Args:      runArgs,
		})
		var perr *pluginapi.Error
		if !errors.As(dupErr, &perr) || perr.Code != pluginapi.CodeBusy {
			close(release)
			wg.Wait()
			t.Fatalf("%s concurrent scheduled.run_now must fail with CodeBusy, got %v", label, dupErr)
		}

		close(release)
		wg.Wait()
		e2eMust(t, firstEr, label+" first scheduled.run_now")
		if first.SessionID == "" || first.Task.LastSessionID != first.SessionID || first.Task.LastStatus != pluginapi.ScheduledTaskStatusRunning {
			t.Fatalf("%s unexpected first scheduled.run_now response: %+v", label, first)
		}
		if gateCalls.Load() != 1 || schedHost.launchCount() != beforeLaunches+1 {
			t.Fatalf("%s expected single-flight launch count=1, gateCalls=%d totalLaunches=%d (before=%d)",
				label, gateCalls.Load(), schedHost.launchCount(), beforeLaunches)
		}
		return first.SessionID
	}

	sessRunA := runSingleFlight("builtin", scheduled.RailPageID, taskAID)
	// 验证目标会话处于忙碌态时，run_now 与到期 check_due 均严格跳过不叠跑。
	schedHost.setBusy(sessRunA, true)
	schedGen, schedSeq := ensureTestSurfaceMounted(t, ctx, rt, scheduled.PluginID, scheduled.RailPageID, "", "scheduled.run_now")
	busyArgs, _ := json.Marshal(map[string]any{"taskId": taskAID})
	if _, busyErr := rt.InvokeUIRPC(ctx, scheduled.PluginID, schedGen, schedSeq, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.run_now",
		Args:      busyArgs,
	}); busyErr == nil {
		t.Fatal("builtin scheduled.run_now must fail while target session is busy")
	} else {
		var perr *pluginapi.Error
		if !errors.As(busyErr, &perr) || perr.Code != pluginapi.CodeBusy {
			t.Fatalf("busy session run_now expected CodeBusy, got %v", busyErr)
		}
	}
	schedHost.setBusy(sessRunA, false)

	// 推进虚拟时钟超过 15 分钟周期，模拟一次到期触发失败，验证 SlotComposerAbove 失败提示横幅与未读角标发布。
	const simulatedFailReason = "provider quota exhausted"
	clock.Advance(20 * time.Minute)
	schedHost.setLaunchFn(func(context.Context, pluginapi.ScheduledTask) (string, string, error) {
		return "", "", errors.New(simulatedFailReason)
	})
	checkFailA := invokeUIRPCResult[portabilityScheduledCheckDueResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.check_due",
		Args:      json.RawMessage(`{"notify":true}`),
	})
	schedHost.setLaunchFn(nil)
	if checkFailA.Triggered != 0 || checkFailA.UnseenFailureCount != 1 {
		t.Fatalf("expected failed check_due triggered=0 unseenFailureCount=1, got %+v", checkFailA)
	}

	e2eWaitUntil(t, 5*time.Second, "plume.scheduled SlotComposerAbove failure alert published", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, surf := range surfState.SurfacesForSlot(uischema.SlotComposerAbove) {
			if surf.Owner == scheduled.PluginID &&
				surf.Document.ID == scheduled.AlertSlotID &&
				!surf.Document.Disabled &&
				surf.Document.Badge == "1" &&
				surfaceDocumentContainsText(surf.Document, "内置定时巡检") &&
				surfaceDocumentContainsText(surf.Document, simulatedFailReason) {
				return true
			}
		}
		return false
	})

	actionMu.Lock()
	hasFailureBadge := false
	for _, act := range hostActions {
		if act.Kind == uischema.HostActionSetBadge && act.Target == scheduled.RailPageID {
			if cnt, ok := act.Payload["count"].(float64); ok && int(cnt) == 1 {
				hasFailureBadge = true
			}
		}
	}
	actionMu.Unlock()
	if !hasFailureBadge {
		t.Fatal("expected HostActionSetBadge count=1 on unseen scheduled task failure")
	}

	// 再推进 20 分钟后恢复正常调度，验证 builtin scheduled.check_due 成功拉起目标会话回合。
	clock.Advance(20 * time.Minute)
	checkOK := invokeUIRPCResult[portabilityScheduledCheckDueResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.check_due",
		Args:      json.RawMessage(`{"notify":false}`),
	})
	if checkOK.Triggered != 1 {
		t.Fatalf("expected builtin scheduled.check_due triggered=1 after recovery, got %+v", checkOK)
	}
	if snap, ok := sched.Get(taskAID); !ok || snap.LastSessionID == "" {
		t.Fatalf("expected taskA LastSessionID populated after check_due, got ok=%v snap=%+v", ok, snap)
	} else {
		_, _, err = sched.OnTurnFinished(snap.LastSessionID, false, "")
		e2eMust(t, err, "mark taskA recovery turn finished")
	}

	// 对抗检查：无 AllowReservedPlume 的第三方密钥冒充更高版本 plume.scheduled@3.0.0 绝不接替内置 1.0.0。
	thirdPartyV3, err := scheduled.BuildManifest(pluginapi.Identity{
		ID:      scheduled.PluginID,
		Version: "3.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "BuildManifest third-party scheduled@3.0.0")
	installOfficialSignedPlumePlugin(t, marketPluginsDir, stripScheduledPageSlot(thirdPartyV3), schedBin, schedSHA, nil, portableScheduledThirdPartyKeyID, thirdPartyPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after third-party plume.scheduled@3.0.0")
	assertFallbackToBuiltinInProcess(t, rt, scheduled.PluginID, "1.0.0")
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("third-party plume.scheduled@3.0.0 must never launch external process, got %+v", stats)
	}

	// 路径 B：官方 Ed25519 签名 v2.0.0 独立二进制（外置仅声明声明式槽位，零 HTML 资产）经真实 SandboxLauncher 运行（外部 PID > 0）。
	officialV2, err := scheduled.BuildManifest(pluginapi.Identity{
		ID:      scheduled.PluginID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, err, "BuildManifest official scheduled@2.0.0")
	officialV2 = stripScheduledPageSlot(officialV2)
	installOfficialSignedPlumePlugin(t, marketPluginsDir, officialV2, schedBin, schedSHA, nil, portableScheduledOfficialKeyID, officialPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync for official plume.scheduled@2.0.0")
	assertScheduledNoUIAssets(t, rt, scheduled.PluginID, officialV2)

	// 首次 UI RPC 触发 ActivationOnDemand 官方 v2.0.0 二进制在真实 OS 沙箱子进程启动。
	listBeforeSaveB := invokeUIRPCResult[portabilityScheduledListResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.SettingsSlotID,
		Method:    "scheduled.list",
	})
	extPID := assertOfficialMarketSupersedesBuiltin(t, rt, scheduled.PluginID, "2.0.0")
	if extPID <= 0 {
		t.Fatalf("expected external SandboxLauncher PID > 0 for plume.scheduled@2.0.0, got %d", extPID)
	}
	if len(listBeforeSaveB.Tasks) != 1 || listBeforeSaveB.Tasks[0].ID != taskAID {
		t.Fatalf("market v2.0.0 scheduled.list must preserve taskA from tasks.json, got %+v", listBeforeSaveB)
	}
	if st, exists := listBeforeSaveB.SessionStatus[listBeforeSaveB.Tasks[0].LastSessionID]; !exists || !st.Exists {
		t.Fatalf("market v2.0.0 scheduled.list expected real SessionStatus for %q, got %+v",
			listBeforeSaveB.Tasks[0].LastSessionID, listBeforeSaveB.SessionStatus)
	}

	saveArgsB, err := json.Marshal(map[string]any{
		"task": map[string]any{
			"name":            "沙箱定时复核",
			"prompt":          "在隔离沙箱路径复核变更",
			"cwd":             workDir,
			"enabled":         true,
			"kind":            pluginapi.ScheduledTaskKindInterval,
			"intervalMinutes": 10,
		},
	})
	e2eMust(t, err, "marshal market scheduled.save args")
	saveB := invokeUIRPCResult[portabilityScheduledSaveResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.SettingsSlotID,
		Method:    "scheduled.save",
		Args:      saveArgsB,
	})
	if saveB.Task.ID == "" || saveB.Task.Name != "沙箱定时复核" || len(saveB.Tasks) != 2 {
		t.Fatalf("market v2.0.0 scheduled.save unexpected: %+v", saveB)
	}
	taskBID := saveB.Task.ID
	assertDiskScheduledTasksContain(t, tasksPath, taskAID, taskBID)

	listB := invokeUIRPCResult[portabilityScheduledListResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.SettingsSlotID,
		Method:    "scheduled.list",
	})
	if len(listB.Tasks) != 2 {
		t.Fatalf("market v2.0.0 scheduled.list expected 2 tasks, got %+v", listB.Tasks)
	}

	// 在真实沙箱外部进程下同样验证 scheduled.run_now（含并发单飞去重）与 scheduled.check_due。
	sessRunB := runSingleFlight("market-sandbox", scheduled.SettingsSlotID, taskBID)
	if _, _, finErr := sched.OnTurnFinished(sessRunB, false, ""); finErr != nil {
		t.Fatalf("OnTurnFinished(sessRunB): %v", finErr)
	}

	clock.Advance(20 * time.Minute)
	checkDueB := invokeUIRPCResult[portabilityScheduledCheckDueResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.SettingsSlotID,
		Method:    "scheduled.check_due",
		Args:      json.RawMessage(`{"notify":false}`),
	})
	if checkDueB.Triggered != 2 || len(checkDueB.Tasks) != 2 {
		t.Fatalf("market v2.0.0 scheduled.check_due expected triggered=2 tasks=2, got %+v", checkDueB)
	}

	// 路径 C：卸载市场包后外部 PID 归 0 并无损回落内置 v1.0.0，既有 tasks.json 任务零丢失。
	e2eMust(t, os.RemoveAll(filepath.Join(marketPluginsDir, scheduled.PluginID)), "uninstall market plume.scheduled")
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market plume.scheduled")
	assertFallbackToBuiltinInProcess(t, rt, scheduled.PluginID, "1.0.0")
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("expected 0 external RunningProcs after plume.scheduled fallback, got %+v", stats)
	}
	if entry, found := e2eFindEntry(rt, scheduled.PluginID); !found || len(entry.Shadows) != 0 {
		t.Fatalf("expected plume.scheduled Shadows cleared after uninstall, found=%v shadows=%v", found, entry.Shadows)
	}
	assertScheduledNoUIAssets(t, rt, scheduled.PluginID, builtinManifest)

	listFallback := invokeUIRPCResult[portabilityScheduledListResult](t, ctx, rt, scheduled.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: scheduled.RailPageID,
		Method:    "scheduled.list",
	})
	if len(listFallback.Tasks) != 2 {
		t.Fatalf("fallback builtin scheduled.list lost tasks: %+v", listFallback.Tasks)
	}
	fallbackIDs := []string{listFallback.Tasks[0].ID, listFallback.Tasks[1].ID}
	if !slices.Contains(fallbackIDs, taskAID) || !slices.Contains(fallbackIDs, taskBID) {
		t.Fatalf("fallback builtin scheduled.list missing persisted task IDs (%s, %s), got %v", taskAID, taskBID, fallbackIDs)
	}
	assertCatalogPhaseReady(t, rt, scheduled.PluginID, pluginhost.OriginBuiltin)
	if pid, running := rt.Host().RunningPID(scheduled.PluginID); !running || pid != 0 {
		t.Fatalf("fallback builtin plume.scheduled must run in-process with pid=0, got running=%v pid=%d", running, pid)
	}
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("fallback builtin plume.scheduled must have 0 external RunningProcs, got %+v", stats)
	}

	// 从磁盘重载全新 ScheduledTaskStore，证明 <DataDir>/plugins/plume.scheduled/tasks.json 零丢失持久化。
	reloadedStore, err := capsched.NewStore(dataDir, clock.Now)
	e2eMust(t, err, "reload ScheduledTaskStore from tasks.json")
	if gotA, okA := reloadedStore.Get(taskAID); !okA || gotA.Name != "内置定时巡检" {
		t.Fatalf("reloaded tasks.json missing taskA %q: ok=%v got=%+v", taskAID, okA, gotA)
	}
	if gotB, okB := reloadedStore.Get(taskBID); !okB || gotB.Name != "沙箱定时复核" {
		t.Fatalf("reloaded tasks.json missing taskB %q: ok=%v got=%+v", taskBID, okB, gotB)
	}
}

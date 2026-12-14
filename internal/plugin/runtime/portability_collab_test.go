// portability_collab_test.go 验证 spawnsession / sidechat / subagents 三大协作纯契约插件在仓库外独立 Go 1.22.0 模块
// 零源码改写编译后，经进程内 OriginBuiltin v1.0.0、官方 Ed25519 签名 v2.0.0 真实 OS SandboxLauncher 三独立子进程接替、
// 第三方未授权密钥 v3.0.0 冒充拒载，以及卸载市场包后无损回落内置 v1.0.0 的完整端到端闭环。
package pluginruntime

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/plugin/builtin/collab/sidechat"
	"plume/internal/plugin/builtin/collab/spawnsession"
	"plume/internal/plugin/builtin/collab/subagents"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	collabTriadOfficialKeyID   = "plume-official-collab-triad-k1"
	collabTriadThirdPartyKeyID = "third-party-collab-triad-k1"
	collabTriadSpoofID         = "plume.spoof-collab-triad"
)

type spawnApproveRPCResp struct {
	OK             bool   `json:"ok"`
	SessionID      string `json:"sessionId"`
	WorktreePath   string `json:"worktreePath"`
	WorktreeBranch string `json:"worktreeBranch"`
}

type collabTriadBinary struct {
	bytes []byte
	sha   string
}

type collabTriadBins struct {
	spawn collabTriadBinary
	side  collabTriadBinary
	sub   collabTriadBinary
}

type collabTriadHarness struct {
	repoDir        string
	dataDir        string
	pluginsDir     string
	stagingDir     string
	store          *session.Store
	deliveryCoord  *delivery.Coordinator
	wtCoord        *wt.Coordinator
	subCoord       *capext.DefaultCollabSubsessionCoordinator
	parentQueueOps *capext.DefaultParentQueueOps
	rt             *Runtime
	agentReg       *agent.Registry
	wokeCh         chan string
	failNextWTInit atomic.Bool

	mu               sync.Mutex
	rolledBackSID    string
	rolledBackWTPath string
	startedTurns     []capext.SubsessionTurnRequest
	rolePolicies     map[string]capext.RoleToolPolicy
	syncedQueueIDs   []string
	childViews       map[string]pluginapi.ChildSessionViewState
	composerViews    map[string]json.RawMessage
	cardViews        map[string]json.RawMessage
}

func collabTriadMainSrc(modPath, subPkg, pluginID string) string {
	return fmt.Sprintf(`package main

import (
	"context"
	"os"

	"%s/%s"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := %s.NewServer(pluginapi.Identity{
		ID:      "%s",
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`, modPath, subPkg, subPkg, pluginID)
}

func buildCollabTriadBinaries(t *testing.T, repoRoot string) collabTriadBins {
	t.Helper()
	spawnB, spawnSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-spawnsession",
		"spawnsession",
		"internal/plugin/builtin/collab/spawnsession",
		collabTriadMainSrc("example.com/portable-spawnsession", "spawnsession", spawnsession.PluginID),
	)
	sideB, sideSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-sidechat",
		"sidechat",
		"internal/plugin/builtin/collab/sidechat",
		collabTriadMainSrc("example.com/portable-sidechat", "sidechat", sidechat.PluginID),
	)
	subB, subSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-subagents",
		"subagents",
		"internal/plugin/builtin/collab/subagents",
		collabTriadMainSrc("example.com/portable-subagents", "subagents", subagents.PluginID),
	)
	return collabTriadBins{
		spawn: collabTriadBinary{bytes: spawnB, sha: spawnSHA},
		side:  collabTriadBinary{bytes: sideB, sha: sideSHA},
		sub:   collabTriadBinary{bytes: subB, sha: subSHA},
	}
}

func collabTriadHostTools() []pluginapi.SubsessionToolInfo {
	return []pluginapi.SubsessionToolInfo{
		{Name: "read", ReadOnly: true},
		{Name: "glob", ReadOnly: true},
		{Name: "grep", ReadOnly: true},
		{Name: "ls", ReadOnly: true},
		{Name: "yield", ReadOnly: true},
		{Name: "write", Mutating: true, Category: "write"},
		{Name: "edit", Mutating: true, Category: "write"},
		{Name: "bash", Mutating: true, Category: "shell"},
		{Name: "run_command", Mutating: true, Category: "exec"},
		{Name: "task", Mutating: true, Category: "delegate"},
	}
}

func newCollabTriadHarness(
	t *testing.T,
	ctx context.Context,
	policy pluginhost.TrustPolicy,
) *collabTriadHarness {
	t.Helper()
	repoDir := initPortabilityGitRepo(t)
	dataDir := e2eEvalDir(t.TempDir())
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	e2eMust(t, err, "open collab triad session store")
	t.Cleanup(func() { _ = store.Close() })

	wokeCh := make(chan string, 16)
	deliveryCoord := delivery.NewCoordinator(delivery.CoordinatorOptions{
		Hub: delivery.CollabHubOptions{
			Window: 5 * time.Millisecond,
			OnWake: func(sessionID string, _ delivery.ReadyKind) {
				select {
				case wokeCh <- sessionID:
				default:
				}
			},
		},
	})
	t.Cleanup(deliveryCoord.Close)

	wtCoord := wt.NewCoordinator(dataDir)
	h := &collabTriadHarness{
		repoDir:       repoDir,
		dataDir:       dataDir,
		pluginsDir:    pluginsDir,
		stagingDir:    stagingDir,
		store:         store,
		deliveryCoord: deliveryCoord,
		wtCoord:       wtCoord,
		wokeCh:        wokeCh,
		rolePolicies:  make(map[string]capext.RoleToolPolicy),
		childViews:    make(map[string]pluginapi.ChildSessionViewState),
		composerViews: make(map[string]json.RawMessage),
		cardViews:     make(map[string]json.RawMessage),
	}

	h.subCoord = capext.NewDefaultCollabSubsessionCoordinator(capext.CollabSubsessionConfig{
		Store:          store,
		TaskLedger:     deliveryCoord.Tasks(),
		SpawnedReports: deliveryCoord.SpawnedReports(),
		WorktreeCoord:  wtCoord,
		ListTools: func(context.Context, string) ([]pluginapi.SubsessionToolInfo, error) {
			return collabTriadHostTools(), nil
		},
		RunWorktreeInit: func(_ context.Context, sessionID, _, _, worktreePath string) error {
			if !h.failNextWTInit.Load() {
				return nil
			}
			// 失败注入点位于真实建树之后，确保回滚断言验证真实磁盘工作树与 SQLite 会话一并清理。
			if _, statErr := os.Stat(worktreePath); statErr != nil {
				return fmt.Errorf("expected worktree %q to exist before rollback: %w", worktreePath, statErr)
			}
			h.mu.Lock()
			h.rolledBackSID = sessionID
			h.rolledBackWTPath = worktreePath
			h.mu.Unlock()
			return errors.New("simulated worktree init failure")
		},
		ApplyRolePolicy: func(_ context.Context, p capext.RoleToolPolicy) error {
			h.mu.Lock()
			h.rolePolicies[p.SessionID] = p
			h.mu.Unlock()
			return nil
		},
		ClearRolePolicy: func(_ context.Context, sessionID string) error {
			h.mu.Lock()
			delete(h.rolePolicies, sessionID)
			h.mu.Unlock()
			return nil
		},
		StartTurn: func(_ context.Context, req capext.SubsessionTurnRequest) (string, error) {
			h.mu.Lock()
			h.startedTurns = append(h.startedTurns, req)
			h.mu.Unlock()
			return "turn-sub-" + req.SessionID, nil
		},
	})

	h.parentQueueOps = capext.NewDefaultParentQueueOps(capext.ParentQueueConfig{
		Store:      store,
		TaskLedger: deliveryCoord.Tasks(),
		SyncQueueAppend: func(_ context.Context, _ string, item session.QueueItem) error {
			h.mu.Lock()
			h.syncedQueueIDs = append(h.syncedQueueIDs, item.ID)
			h.mu.Unlock()
			return nil
		},
	})

	sandboxLauncher := newRealSandboxLauncher(t)
	var surfMu sync.Mutex
	surfState := pluginsurface.NewState(nil)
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
	rt.SetUIHTMLPublishCallback(func(pluginID, _ string, body pluginapi.UIPublishBody) {
		if len(body.Payload) == 0 {
			return
		}
		switch body.Event {
		case "child_session.state", "child_session.updated":
			var view pluginapi.ChildSessionViewState
			if json.Unmarshal(body.Payload, &view) != nil {
				return
			}
			h.mu.Lock()
			h.childViews[pluginID+"|"+body.SurfaceID] = view
			h.mu.Unlock()
		case "composer.updated":
			h.mu.Lock()
			h.composerViews[pluginID+"|"+body.SurfaceID] = append(json.RawMessage(nil), body.Payload...)
			h.mu.Unlock()
		case "card.updated":
			h.mu.Lock()
			h.cardViews[pluginID+"|"+body.SurfaceID] = append(json.RawMessage(nil), body.Payload...)
			h.mu.Unlock()
		}
	})

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	rt.BindExtendedCapabilities(capext.Deps{
		Store:               store,
		PeerOps:             &portabilityPeerOps{live: map[string]capext.PeerLiveInfo{}},
		CollabHub:           deliveryCoord.Hub(),
		LetterLedger:        deliveryCoord.Ledger(),
		CauseTracker:        deliveryCoord.Causes(),
		PeerPacer:           guard.NewPeerPacer(),
		TaskLedger:          deliveryCoord.Tasks(),
		SpawnedReports:      deliveryCoord.SpawnedReports(),
		WorktreeOps:         capext.NewCoordinatorWorktreeOps(wtCoord, capext.CoordinatorWorktreeHooks{Store: store}),
		CollabSubsessionOps: h.subCoord,
		ParentQueueOps:      h.parentQueueOps,
		DataDir:             dataDir,
	})

	h.rt = rt
	h.agentReg = agentReg
	return h
}

func (h *collabTriadHarness) getChildView(pluginID, surfaceID string) (pluginapi.ChildSessionViewState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.childViews[pluginID+"|"+surfaceID]
	return v, ok
}

func (h *collabTriadHarness) getComposerView(pluginID, surfaceID string) (json.RawMessage, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.composerViews[pluginID+"|"+surfaceID]
	return v, ok
}

func (h *collabTriadHarness) hasStartedTurn(sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, req := range h.startedTurns {
		if req.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (h *collabTriadHarness) hasSyncedQueueID(queueItemID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.syncedQueueIDs, queueItemID)
}

func (h *collabTriadHarness) registerBuiltinCollabTriad(t *testing.T) {
	t.Helper()
	spawnM, spawnRun := spawnsession.ContractSpec(pluginapi.Identity{
		ID: spawnsession.PluginID, Version: "1.0.0", API: pluginapi.V2_2Range,
	})
	e2eMust(t, h.rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: spawnM, RunStream: spawnRun,
	}), "register builtin plume.spawn-session@1.0.0")

	sideM, sideRun := sidechat.ContractSpec(pluginapi.Identity{
		ID: sidechat.PluginID, Version: "1.0.0", API: pluginapi.V2_2Range,
	})
	e2eMust(t, h.rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: sideM, RunStream: sideRun,
	}), "register builtin plume.side-chat@1.0.0")

	subM, subRun := subagents.ContractSpec(pluginapi.Identity{
		ID: subagents.PluginID, Version: "1.0.0", API: pluginapi.V2_2Range,
	})
	e2eMust(t, h.rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: subM, RunStream: subRun,
	}), "register builtin plume.subagents@1.0.0")
}

func installCollabTriadMarketPackages(
	t *testing.T,
	pluginsDir string,
	bins collabTriadBins,
	version, keyID string,
	priv ed25519.PrivateKey,
) {
	t.Helper()
	_, rawSpawnM := spawnsession.NewServer(pluginapi.Identity{
		ID: spawnsession.PluginID, Version: version, API: pluginapi.V2_2Range,
	})
	assertExternalEmptyMountableRejected(t, rawSpawnM)
	spawnM, spawnUI := attachPortableStubHTMLSlots(rawSpawnM)
	installOfficialSignedPlumePlugin(t, pluginsDir, spawnM, bins.spawn.bytes, bins.spawn.sha, spawnUI, keyID, priv)

	_, rawSideM := sidechat.NewServer(pluginapi.Identity{
		ID: sidechat.PluginID, Version: version, API: pluginapi.V2_2Range,
	})
	var sideMulti bool
	for _, sl := range rawSideM.UISlots {
		if sl.ID == sidechat.PanelSlotID {
			sideMulti = sl.MultiInstance
		}
	}
	if !sideMulti {
		t.Fatalf("sidechat %q slot must declare MultiInstance=true", sidechat.PanelSlotID)
	}
	assertExternalEmptyMountableRejected(t, rawSideM)
	sideM, sideUI := attachPortableStubHTMLSlots(rawSideM)
	installOfficialSignedPlumePlugin(t, pluginsDir, sideM, bins.side.bytes, bins.side.sha, sideUI, keyID, priv)

	_, rawSubM := subagents.NewServer(pluginapi.Identity{
		ID: subagents.PluginID, Version: version, API: pluginapi.V2_2Range,
	})
	assertExternalEmptyMountableRejected(t, rawSubM)
	subM, subUI := attachPortableStubHTMLSlots(rawSubM)
	installOfficialSignedPlumePlugin(t, pluginsDir, subM, bins.sub.bytes, bins.sub.sha, subUI, keyID, priv)
}

func verifySpawnSessionFlow(
	t *testing.T,
	ctx context.Context,
	h *collabTriadHarness,
	parentSID, phaseTag string,
) {
	t.Helper()
	toolName := spawnsession.PluginID + "/" + spawnsession.ToolSpawnSession
	tool, ok := h.agentReg.LookupFor(parentSID, toolName, h.rt.ToolFilter())
	if !ok {
		t.Fatalf("[%s] expected %s registered in agent.Registry", phaseTag, toolName)
	}

	spawnIn, err := json.Marshal(map[string]any{
		"initiation":   "own_initiative",
		"title":        "Isolate collab worktree " + phaseTag,
		"name":         "wt-" + phaseTag,
		"summary":      "Run isolated git worktree work for " + phaseTag + " without blocking the origin chat.",
		"prompt":       "Apply isolated worktree verification for " + phaseTag + " and report back.",
		"context":      "fresh",
		"background":   "This session verifies end-to-end atomic subsession launch, isolated Git worktree creation, LIFO rollback on init failure, and automatic turn-finished report back.",
		"use_worktree": true,
	})
	e2eMust(t, err, "marshal spawn_session input")

	spawnCallID := "call-spawn-" + phaseTag
	e2eMust(t, h.store.Append(ctx, parentSID, llm.Message{
		Role: llm.RoleAssistant,
		Content: []llm.Content{{
			Type:  "tool_use",
			ID:    spawnCallID,
			Name:  toolName,
			Input: spawnIn,
		}},
	}), "append parent spawn_session tool_use")

	out := tool.Execute(ctx, &agent.ToolContext{
		CallID:     spawnCallID,
		SessionID:  parentSID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: h.repoDir},
	}, spawnIn)
	if out.IsError {
		t.Fatalf("[%s] spawn_session proposal failed: %+v", phaseTag, out)
	}

	var propDet spawnsession.SpawnToolDetails
	e2eMust(t, json.Unmarshal(out.Details, &propDet), "decode SpawnToolDetails")
	if strings.Contains(string(out.Details), `"summaryCard"`) {
		t.Fatalf("[%s] spawn_session details must not contain legacy summaryCard: %s", phaseTag, string(out.Details))
	}
	if propDet.ProposalID == "" || propDet.Status != string(spawnsession.ProposalPending) || !propDet.UseWorktree {
		t.Fatalf("[%s] unexpected pending proposal details: %+v", phaseTag, propDet)
	}

	// 挂载主输入区上方联动条（composer_above），验证收到 composer.updated 事件（零声明式文档回流）。
	composerSurf := "composer-spawn-" + phaseTag
	_, compGen, err := h.rt.MountUI(ctx, spawnsession.PluginID, pluginapi.UIMountRequest{
		SurfaceID: composerSurf,
		SlotID:    spawnsession.ComposerAboveSlotID,
		Kind:      pluginapi.UISlotComposerAbove,
		SessionID: parentSID,
		MountSeq:  1,
	})
	e2eMust(t, err, "mount spawnsession composer_above")
	recordTestSurfaceMount(h.rt, spawnsession.PluginID, composerSurf, compGen, 1)
	e2eWaitUntil(t, 5*time.Second, phaseTag+" spawnsession composer.updated published", func() bool {
		_, ok := h.getComposerView(spawnsession.PluginID, composerSurf)
		return ok
	})

	approveArgs, err := json.Marshal(map[string]any{
		"proposalId": propDet.ProposalID,
		"sessionId":  parentSID,
	})
	e2eMust(t, err, "marshal proposal.approve args")

	// 先注入一次初始化脚本失败，验证原子 Launch 按 LIFO 彻底回滚新建 SQLite 会话与磁盘 Git 工作树。
	h.mu.Lock()
	h.rolledBackSID = ""
	h.rolledBackWTPath = ""
	h.mu.Unlock()
	h.failNextWTInit.Store(true)
	spawnGen, spawnSeq := ensureTestSurfaceMounted(t, ctx, h.rt, spawnsession.PluginID, spawnsession.OfferRequestSlotID, parentSID, "proposal.approve")
	_, failErr := h.rt.InvokeUIRPC(ctx, spawnsession.PluginID, spawnGen, spawnSeq, pluginapi.UIRPCRequest{
		SurfaceID: spawnsession.OfferRequestSlotID,
		SessionID: parentSID,
		Method:    "proposal.approve",
		Args:      approveArgs,
	})
	h.failNextWTInit.Store(false)
	if failErr == nil {
		t.Fatalf("[%s] expected proposal.approve to fail when worktree init errors", phaseTag)
	}

	h.mu.Lock()
	rbSID := h.rolledBackSID
	rbPath := h.rolledBackWTPath
	h.mu.Unlock()
	if rbSID == "" || rbPath == "" {
		t.Fatalf("[%s] expected RunWorktreeInit failure hook to capture rolled-back session & worktree", phaseTag)
	}
	if _, getErr := h.store.Get(ctx, rbSID); getErr == nil {
		t.Fatalf("[%s] rollback leaked orphan session %s in SQLite", phaseTag, rbSID)
	}
	if _, statErr := os.Stat(rbPath); !os.IsNotExist(statErr) {
		t.Fatalf("[%s] rollback leaked orphan worktree directory %s (err=%v)", phaseTag, rbPath, statErr)
	}
	if _, hasWT, wtErr := h.wtCoord.Engine().Store().GetSession(rbSID); wtErr == nil && hasWT {
		t.Fatalf("[%s] rollback leaked worktree store record for %s", phaseTag, rbSID)
	}

	// 清除故障后再次审批同一提案，验证原子创建新顶层派生会话与真实隔离 Git 工作树。
	approveResp := invokeUIRPCResult[spawnApproveRPCResp](t, ctx, h.rt, spawnsession.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: spawnsession.OfferRequestSlotID,
		SessionID: parentSID,
		Method:    "proposal.approve",
		Args:      approveArgs,
	})
	childSID := approveResp.SessionID
	if !approveResp.OK || childSID == "" || approveResp.WorktreePath == "" || approveResp.WorktreeBranch == "" {
		t.Fatalf("[%s] proposal.approve response incomplete: %+v", phaseTag, approveResp)
	}
	if !h.hasStartedTurn(childSID) {
		t.Fatalf("[%s] expected StartTurn invoked for spawned session %s", phaseTag, childSID)
	}

	childSum, err := h.store.Get(ctx, childSID)
	e2eMust(t, err, "load spawned child session")
	if childSum.SpawnedFromMeta == nil ||
		childSum.SpawnedFromMeta.SessionID != parentSID ||
		!childSum.SpawnedFromMeta.ReportBack ||
		childSum.CWD == h.repoDir {
		t.Fatalf("[%s] unexpected spawned session metadata: %+v", phaseTag, childSum)
	}
	if _, statErr := os.Stat(approveResp.WorktreePath); statErr != nil {
		t.Fatalf("[%s] spawned worktree directory missing on disk: %v", phaseTag, statErr)
	}
	wtRec, hasWT, err := h.wtCoord.Engine().Store().GetSession(childSID)
	e2eMust(t, err, "query worktree record")
	if !hasWT || wtRec.Branch != approveResp.WorktreeBranch {
		t.Fatalf("[%s] worktree store mismatch: hasWT=%v rec=%+v wantBranch=%s", phaseTag, hasWT, wtRec, approveResp.WorktreeBranch)
	}

	// 写入派生会话最终回复并触发 turn.finished，验证自动回传经 report_back 直达源会话 CollabHub SpawnedReportItem。
	marker := "spawn-report-marker-" + phaseTag
	e2eMust(t, h.store.Append(ctx, childSID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "Isolated worktree finished cleanly: " + marker}},
	}), "append spawned assistant message")

	h.rt.PublishLifecycle(ctx, pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: childSID,
		TurnID:    "turn-spawn-" + phaseTag,
		Outcome:   pluginapi.OutcomeCompleted,
	})

	wakeTimer := time.NewTimer(8 * time.Second)
	defer wakeTimer.Stop()
	for woke := false; !woke; {
		select {
		case wokeSID := <-h.wokeCh:
			if wokeSID == parentSID {
				woke = true
			}
		case <-wakeTimer.C:
			t.Fatalf("[%s] timed out waiting for CollabHub OnWake for %s", phaseTag, parentSID)
		}
	}
	batch, hasBatch := h.deliveryCoord.Hub().ConsumeBoundary(parentSID, true, nil, false)
	if !hasBatch || len(batch.Items) == 0 || batch.Items[0].Spawned == nil {
		t.Fatalf("[%s] expected spawned report item in CollabHub, got ok=%v batch=%+v", phaseTag, hasBatch, batch)
	}
	rep := batch.Items[0].Spawned
	if rep.SpawnedID != childSID ||
		rep.OriginID != parentSID ||
		rep.Status != "done" ||
		rep.Incomplete ||
		!rep.Wake ||
		!strings.Contains(rep.Body, marker) {
		t.Fatalf("[%s] unexpected spawned report item: %+v", phaseTag, rep)
	}
}

func verifySideChatFlow(
	t *testing.T,
	ctx context.Context,
	h *collabTriadHarness,
	parentSID, phaseTag string,
) {
	t.Helper()
	surfaceID := "panel-sidechat-" + phaseTag
	_, sideGen, err := h.rt.MountUI(ctx, sidechat.PluginID, pluginapi.UIMountRequest{
		SurfaceID: surfaceID,
		SlotID:    sidechat.PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: parentSID,
		MountSeq:  1,
	})
	e2eMust(t, err, "mount sidechat panel")
	recordTestSurfaceMount(h.rt, sidechat.PluginID, surfaceID, sideGen, 1)

	cmdResp, found, err := h.rt.CommandHub().Execute(ctx, "/side", "Inspect parent queue flow for "+phaseTag, parentSID, h.repoDir)
	e2eMust(t, err, "execute /side command")
	if !found || !cmdResp.Handled {
		t.Fatalf("[%s] /side command not handled: found=%v resp=%+v", phaseTag, found, cmdResp)
	}
	var cmdData struct {
		ParentSessionID string `json:"parentSessionId"`
		TabID           string `json:"tabId"`
		SessionID       string `json:"sessionId"`
	}
	e2eMust(t, json.Unmarshal(cmdResp.Data, &cmdData), "decode /side command response data")
	sideSID := cmdData.SessionID
	if sideSID == "" || cmdData.ParentSessionID != parentSID {
		t.Fatalf("[%s] unexpected /side child session payload: %+v", phaseTag, cmdData)
	}

	sideSum, err := h.store.Get(ctx, sideSID)
	e2eMust(t, err, "load sidechat child session")
	if sideSum.ParentSessionID != parentSID || sideSum.Owner != sidechat.PluginID {
		t.Fatalf("[%s] sidechat session linkage mismatch: %+v", phaseTag, sideSum)
	}

	dispatchToolName := sidechat.PluginID + "/" + sidechat.ToolDispatchTask
	dispatchTool, ok := h.agentReg.LookupFor(sideSID, dispatchToolName, h.rt.ToolFilter())
	if !ok {
		t.Fatalf("[%s] expected %s registered in agent.Registry", phaseTag, dispatchToolName)
	}
	taskTitle := "Sidechat queued task " + phaseTag
	taskInstruction := "Run parent SQLite queue check for " + phaseTag
	dispatchIn, err := json.Marshal(map[string]any{
		"title":       taskTitle,
		"instruction": taskInstruction,
		"direct":      true,
	})
	e2eMust(t, err, "marshal dispatch_task input")

	out := dispatchTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-sidechat-dispatch-" + phaseTag,
		SessionID:  sideSID,
		IsTopLevel: false,
		Scope:      workspace.Scope{CWD: h.repoDir},
	}, dispatchIn)
	if out.IsError {
		t.Fatalf("[%s] dispatch_task returned error: %+v", phaseTag, out)
	}

	var det sidechat.DispatchCardDetails
	e2eMust(t, json.Unmarshal(out.Details, &det), "decode DispatchCardDetails")
	if strings.Contains(string(out.Details), `"summaryCard"`) {
		t.Fatalf("[%s] dispatch_task details must not contain legacy summaryCard: %s", phaseTag, string(out.Details))
	}
	if det.QueueItemID == "" || det.ParentID != parentSID || det.ChildID != sideSID || det.Status != "queued" {
		t.Fatalf("[%s] unexpected dispatch_task details: %+v", phaseTag, det)
	}

	// 核验经 parent.enqueue/enqueue 原子写入 SQLite 父队列并同步到 ParentQueueOps.List。
	listResp, err := h.parentQueueOps.List(ctx, pluginapi.ParentEnqueueListRequest{
		ParentSessionID: parentSID,
		ChildID:         sideSID,
	})
	e2eMust(t, err, "ParentQueueOps.List")
	foundQueued := false
	for _, it := range listResp.Items {
		if it.QueueItemID == det.QueueItemID && it.ChildID == sideSID && it.Origin == "child" && it.Text == taskInstruction {
			foundQueued = true
			break
		}
	}
	if !foundQueued {
		t.Fatalf("[%s] ParentQueueOps.List missing dispatched queue item %s: %+v", phaseTag, det.QueueItemID, listResp.Items)
	}
	sqliteItems, err := h.store.ListQueue(ctx, parentSID)
	e2eMust(t, err, "store.ListQueue")
	if !slices.ContainsFunc(sqliteItems, func(it session.QueueItem) bool { return it.ID == det.QueueItemID }) {
		t.Fatalf("[%s] SQLite parent queue missing item %s: %+v", phaseTag, det.QueueItemID, sqliteItems)
	}
	if !h.hasSyncedQueueID(det.QueueItemID) {
		t.Fatalf("[%s] expected SyncQueueAppend callback fired for queue item %s", phaseTag, det.QueueItemID)
	}

	// 核验 MultiInstance 单行顶层多标签模式下，侧聊面板输出单子会话快照（去 Tabs/AllowAddTab/HeaderActions）与派单横幅。
	wantBannerID := "dispatch-" + det.TaskID
	e2eWaitUntil(t, 6*time.Second, phaseTag+" sidechat single-session ChildSessionViewState published with dispatch banner", func() bool {
		view, exists := h.getChildView(sidechat.PluginID, surfaceID)
		if !exists ||
			view.ParentSessionID != parentSID ||
			view.SessionID != sideSID ||
			view.Mode != pluginapi.ChildSessionModeSingle ||
			view.Origin != pluginapi.CollabTaskOriginSideChat ||
			len(view.Tabs) != 0 ||
			view.AllowAddTab ||
			len(view.HeaderActions) != 0 {
			return false
		}
		return slices.ContainsFunc(view.AboveComposerBanners, func(b pluginapi.ChildSessionBanner) bool {
			return b.ID == wantBannerID && b.Title == taskTitle
		})
	})

	// 核验 child_session.state RPC 返回该顶层标签 1:1 绑定的单个侧聊子会话快照。
	stateResp := invokeUIRPCResult[pluginapi.ChildSessionViewState](t, ctx, h.rt, sidechat.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		SessionID: parentSID,
		Method:    "child_session.state",
		Args:      json.RawMessage(`{"surfaceId":"` + surfaceID + `","sessionId":"` + parentSID + `"}`),
	})
	if stateResp.SessionID != sideSID || stateResp.Mode != pluginapi.ChildSessionModeSingle || len(stateResp.Tabs) != 0 {
		t.Fatalf("[%s] unexpected sidechat child_session.state response: %+v", phaseTag, stateResp)
	}
}

func assertSubagentReadOnlyToolInterception(
	t *testing.T,
	ctx context.Context,
	agentReg *agent.Registry,
	childSID, repoDir, phaseTag string,
) {
	t.Helper()
	runBeforeHooks := func(toolName string) (*agent.ToolOutput, *agent.ToolContext) {
		tc := &agent.ToolContext{
			CallID:     "intercept-" + toolName + "-" + phaseTag,
			SessionID:  childSID,
			IsTopLevel: false,
			Scope:      workspace.Scope{CWD: repoDir},
		}
		call := llm.Content{ID: tc.CallID, Name: toolName, Input: json.RawMessage(`{}`)}
		for _, hook := range agentReg.Hooks() {
			if hook.BeforeTool == nil {
				continue
			}
			if denied := hook.BeforeTool(ctx, tc, call); denied != nil {
				return denied, tc
			}
		}
		return nil, tc
	}

	for _, forbidden := range []string{"write", "bash", "task"} {
		out, _ := runBeforeHooks(forbidden)
		if out == nil || !out.IsError || out.Status != "denied" {
			t.Fatalf("[%s] read-only subagent must deny tool %q via BeforeTool interceptor, got %+v", phaseTag, forbidden, out)
		}
	}
	readOut, readTC := runBeforeHooks("read")
	if readOut != nil || !readTC.EffectiveReadOnly {
		t.Fatalf("[%s] read-only subagent must allow read and enforce EffectiveReadOnly=true, got out=%+v ro=%v",
			phaseTag, readOut, readTC.EffectiveReadOnly)
	}
}

func verifySubagentsFlow(
	t *testing.T,
	ctx context.Context,
	h *collabTriadHarness,
	parentSID, phaseTag string,
) {
	t.Helper()
	// 注入一条无本地子会话（ChildSessionID == ""）的 provider_native 外部引擎任务，验证面板统一可见。
	nativeInput, err := json.Marshal(map[string]any{
		"agent":       "codex-auditor",
		"description": "Provider native audit " + phaseTag,
		"prompt":      "Inspect provider native task visibility",
	})
	e2eMust(t, err, "marshal provider_native input")
	nativeRec, nativeOK := h.deliveryCoord.Tasks().ApplyEngineEvent(delivery.EngineTaskEvent{
		ParentSessionID: parentSID,
		TurnID:          "turn-native-" + phaseTag,
		Kind:            "tool_use_start",
		ToolCallID:      "native-call-" + phaseTag,
		Provider:        "codex",
		ToolInput:       nativeInput,
	})
	if !nativeOK || nativeRec.ChildSessionID != "" || nativeRec.Origin != delivery.TaskOriginProviderNative {
		t.Fatalf("[%s] failed to inject provider_native task: ok=%v rec=%+v", phaseTag, nativeOK, nativeRec)
	}

	surfaceID := "panel-subagents-" + phaseTag
	_, subGen, err := h.rt.MountUI(ctx, subagents.PluginID, pluginapi.UIMountRequest{
		SurfaceID: surfaceID,
		SlotID:    subagents.PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		SessionID: parentSID,
		MountSeq:  1,
	})
	e2eMust(t, err, "mount subagents panel")
	recordTestSurfaceMount(h.rt, subagents.PluginID, surfaceID, subGen, 1)

	// 1. 主会话调用 task 委派内置只读角色 review，验证只读工具过滤拒绝写工具。
	taskToolName := subagents.PluginID + "/" + subagents.ToolTask
	taskTool, ok := h.agentReg.LookupFor(parentSID, taskToolName, h.rt.ToolFilter())
	if !ok {
		t.Fatalf("[%s] expected %s registered in agent.Registry", phaseTag, taskToolName)
	}
	taskIn, err := json.Marshal(map[string]any{
		"agent":       "review",
		"description": "Read-only audit " + phaseTag,
		"prompt":      "Review portability flow for " + phaseTag + " and yield structured findings.",
	})
	e2eMust(t, err, "marshal task input")

	taskOut := taskTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-subagent-task-" + phaseTag,
		SessionID:  parentSID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: h.repoDir},
	}, taskIn)
	if taskOut.IsError {
		t.Fatalf("[%s] subagents task dispatch failed: %+v", phaseTag, taskOut)
	}

	var taskDet subagents.TaskToolDetails
	e2eMust(t, json.Unmarshal(taskOut.Details, &taskDet), "decode TaskToolDetails")
	if strings.Contains(string(taskOut.Details), `"summaryCard"`) {
		t.Fatalf("[%s] subagents task details must not contain legacy summaryCard: %s", phaseTag, string(taskOut.Details))
	}
	taskID := taskDet.TaskID
	childSID := taskDet.SessionID
	if taskID == "" || childSID == "" || taskDet.ChildSessionID != childSID || taskDet.Agent != "review" {
		t.Fatalf("[%s] unexpected task details: %+v", phaseTag, taskDet)
	}

	// 验证 Launch 阶段下发到宿主的 RoleToolPolicy 强制只读且不含任何写/执行工具。
	h.mu.Lock()
	pol, hasPol := h.rolePolicies[childSID]
	h.mu.Unlock()
	if !hasPol || !pol.ReadOnly {
		t.Fatalf("[%s] expected strict ReadOnly RoleToolPolicy applied for %s, got ok=%v pol=%+v", phaseTag, childSID, hasPol, pol)
	}
	for _, banned := range []string{"write", "edit", "bash", "run_command", "task"} {
		if slices.Contains(pol.ToolAllowlist, banned) {
			t.Fatalf("[%s] read-only allowlist leaked mutating/nested tool %q: %v", phaseTag, banned, pol.ToolAllowlist)
		}
		if !slices.Contains(pol.ToolDenylist, banned) {
			t.Fatalf("[%s] read-only denylist missing %q: %v", phaseTag, banned, pol.ToolDenylist)
		}
	}
	if !slices.Contains(pol.ToolAllowlist, "read") || !slices.Contains(pol.ToolAllowlist, subagents.ToolYield) {
		t.Fatalf("[%s] read-only allowlist missing read/yield: %v", phaseTag, pol.ToolAllowlist)
	}
	assertSubagentReadOnlyToolInterception(t, ctx, h.agentReg, childSID, h.repoDir, phaseTag)

	// 2. 子会话调用 yield 结构化回报，更新宿主 TaskLedger 并经 turn.finished 收敛为 done。
	yieldToolName := subagents.PluginID + "/" + subagents.ToolYield
	yieldTool, ok := h.agentReg.LookupFor(childSID, yieldToolName, h.rt.ToolFilter())
	if !ok {
		t.Fatalf("[%s] expected %s registered in agent.Registry", phaseTag, yieldToolName)
	}
	yieldSummary := "Structured review complete for " + phaseTag
	yieldIn, err := json.Marshal(map[string]any{
		"summary": yieldSummary,
		"findings": []map[string]any{{
			"file":     "internal/plugin/runtime/portability_collab_test.go:1",
			"severity": "low",
			"problem":  "Synthetic portability finding for " + phaseTag,
			"failure":  "Used to assert structured yield propagation into TaskLedger and panel snapshot.",
		}},
	})
	e2eMust(t, err, "marshal yield input")

	yieldOut := yieldTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-subagent-yield-" + phaseTag,
		SessionID:  childSID,
		IsTopLevel: false,
		Scope:      workspace.Scope{CWD: h.repoDir},
	}, yieldIn)
	if yieldOut.IsError || !strings.Contains(yieldOut.Content, "Structured yield accepted") {
		t.Fatalf("[%s] subagent yield failed: %+v", phaseTag, yieldOut)
	}

	h.rt.PublishLifecycle(ctx, pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: childSID,
		TurnID:    "turn-subagent-" + phaseTag,
		Outcome:   pluginapi.OutcomeCompleted,
	})

	e2eWaitUntil(t, 8*time.Second, phaseTag+" TaskLedger updated with yielded payload and done state", func() bool {
		rec, exists := h.deliveryCoord.Tasks().Get(taskID)
		return exists &&
			rec.State == delivery.TaskDone &&
			rec.ChildSessionID == childSID &&
			strings.Contains(string(rec.Yielded), yieldSummary) &&
			strings.Contains(rec.ResultText, yieldSummary)
	})

	// 3. 验证 subagents 面板快照同时展示本地 yield 任务与 ChildSessionID=="" 的 provider_native 任务。
	e2eWaitUntil(t, 6*time.Second, phaseTag+" subagents panel snapshot shows both local yielded task and provider_native task", func() bool {
		view, exists := h.getChildView(subagents.PluginID, surfaceID)
		if !exists || view.ParentSessionID != parentSID {
			return false
		}
		hasLocal := slices.ContainsFunc(view.Tabs, func(tab pluginapi.ChildSessionTabItem) bool {
			return tab.TaskID == taskID && tab.SessionID == childSID && tab.State == pluginapi.CollabTaskStateDone
		})
		hasNative := slices.ContainsFunc(view.Tabs, func(tab pluginapi.ChildSessionTabItem) bool {
			return tab.TaskID == nativeRec.ID && tab.SessionID == ""
		})
		return hasLocal && hasNative &&
			view.TaskID == taskID &&
			strings.Contains(string(view.Yielded), yieldSummary)
	})

	// 切换选中 provider_native 任务，验证面板以无子会话只读详情模式渲染且 SessionID 保持为空。
	selectArgs, err := json.Marshal(map[string]any{
		"parentSessionId": parentSID,
		"taskId":          nativeRec.ID,
	})
	e2eMust(t, err, "marshal subagents.select_task args")
	selectResp := invokeUIRPCResult[struct {
		OK        bool   `json:"ok"`
		TaskID    string `json:"taskId"`
		SessionID string `json:"sessionId"`
		Mode      string `json:"mode"`
	}](t, ctx, h.rt, subagents.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		SessionID: parentSID,
		Method:    subagents.RPCSelectTask,
		Args:      selectArgs,
	})
	if !selectResp.OK || selectResp.TaskID != nativeRec.ID || selectResp.SessionID != "" ||
		selectResp.Mode != pluginapi.ChildSessionModeReadOnlyDetail {
		t.Fatalf("[%s] unexpected select_task response for provider_native: %+v", phaseTag, selectResp)
	}

	e2eWaitUntil(t, 6*time.Second, phaseTag+" subagents panel renders provider_native task in read_only_detail mode", func() bool {
		view, exists := h.getChildView(subagents.PluginID, surfaceID)
		return exists &&
			view.TaskID == nativeRec.ID &&
			view.SessionID == "" &&
			view.Origin == pluginapi.CollabTaskOriginProviderNative &&
			view.Mode == pluginapi.ChildSessionModeReadOnlyDetail &&
			view.ReadOnly &&
			view.ComposerDisabled
	})
}

func runCollabTriadFlows(t *testing.T, ctx context.Context, h *collabTriadHarness, phaseTag string) {
	t.Helper()
	parentSess, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-collab-" + phaseTag,
		CWD:       h.repoDir,
		Title:     "Collab Parent " + phaseTag,
	})
	e2eMust(t, err, "create parent session "+phaseTag)

	verifySpawnSessionFlow(t, ctx, h, parentSess.ID, phaseTag)
	verifySideChatFlow(t, ctx, h, parentSess.ID, phaseTag)
	verifySubagentsFlow(t, ctx, h, parentSess.ID, phaseTag)
}

func TestPortabilityCollab(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 1. 零源码改写仓库外独立 Go 1.22.0 模块编译三大协作插件 v2.0.0 独立原生二进制。
	bins := buildCollabTriadBinaries(t, repoRoot)

	// 2. 构造官方 Ed25519（AllowReservedPlume=true）与未授权第三方（AllowReservedPlume=false）验签策略及真实宿主夹具。
	policy, officialPriv := newOfficialPlumeTrustPolicy(t, collabTriadOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, collabTriadThirdPartyKeyID, []string{"plume.", "thirdparty."})

	h := newCollabTriadHarness(t, ctx, policy)
	h.registerBuiltinCollabTriad(t)
	e2eMust(t, h.rt.RefreshAndSync(ctx), "initial RefreshAndSync for builtin collab triad")

	triadIDs := []string{spawnsession.PluginID, sidechat.PluginID, subagents.PluginID}
	for _, pid := range triadIDs {
		assertCatalogPhaseReady(t, h.rt, pid, pluginhost.OriginBuiltin)
		if runningPID, running := h.rt.Host().RunningPID(pid); !running || runningPID != 0 {
			t.Fatalf("builtin %q must run in-process with pid=0, got running=%v pid=%d", pid, running, runningPID)
		}
	}
	if stats := h.rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("builtin v1.0.0 collab triad must spawn 0 external procs, got %+v", stats)
	}

	// 3. Path A：进程内 OriginBuiltin v1.0.0 跑通全部三大协作业务闭环（含真实 Git 工作树建树与失败回滚）。
	runCollabTriadFlows(t, ctx, h, "builtin-v1")

	// 4. 安全对抗：第三方未授权密钥（AllowReservedPlume=false）签名 v3.0.0 冒充三大保留插件及伪造保留命名空间均严格拒载、零进程启动。
	installCollabTriadMarketPackages(t, h.pluginsDir, bins, "3.0.0", collabTriadThirdPartyKeyID, thirdPartyPriv)
	_, spoofManifest := spawnsession.NewServer(pluginapi.Identity{
		ID: collabTriadSpoofID, Version: "3.0.0", API: pluginapi.V2_2Range,
	})
	spoofManifest, spoofUI := attachPortableStubHTMLSlots(spoofManifest)
	installOfficialSignedPlumePlugin(t, h.pluginsDir, spoofManifest, bins.spawn.bytes, bins.spawn.sha, spoofUI, collabTriadThirdPartyKeyID, thirdPartyPriv)
	e2eMust(t, h.rt.RefreshAndSync(ctx), "RefreshAndSync after third-party v3.0.0 spoof")
	assertForgedBuiltinNamespaceRejected(t, h.rt, collabTriadSpoofID)
	for _, pid := range triadIDs {
		assertFallbackToBuiltinInProcess(t, h.rt, pid, "1.0.0")
		assertCatalogPhaseReady(t, h.rt, pid, pluginhost.OriginBuiltin)
	}
	if stats := h.rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("third-party v3.0.0 spoof must launch 0 external processes, got %+v", stats)
	}

	// 5. Path B：官方 Ed25519 签名 v2.0.0 在真实 OS SandboxLauncher 三独立子进程运行并跑通三大协作业务。
	installCollabTriadMarketPackages(t, h.pluginsDir, bins, "2.0.0", collabTriadOfficialKeyID, officialPriv)
	e2eMust(t, h.rt.RefreshAndSync(ctx), "RefreshAndSync for official v2.0.0 supersede")

	pids := make(map[int]string, len(triadIDs))
	for _, pid := range triadIDs {
		extPID := assertOfficialMarketSupersedesBuiltin(t, h.rt, pid, "2.0.0")
		if extPID <= 0 || extPID == os.Getpid() {
			t.Fatalf("expected isolated external SandboxLauncher PID for %s, got %d (host=%d)", pid, extPID, os.Getpid())
		}
		if other, dup := pids[extPID]; dup {
			t.Fatalf("expected distinct sandbox subprocess PIDs for %s and %s, both=%d", pid, other, extPID)
		}
		pids[extPID] = pid
	}
	if stats := h.rt.Host().Stats(); stats.RunningProcs != 3 {
		t.Fatalf("expected 3 isolated sandbox RunningProcs for collab triad v2.0.0, got %+v", stats)
	}
	runCollabTriadFlows(t, ctx, h, "market-v2")

	// 6. 无损回落：卸载官方 v2.0.0 市场包并刷新后，三外部进程 PID 全部归零，无损恢复内置 v1.0.0 并再次全通。
	for _, pid := range append(slices.Clone(triadIDs), collabTriadSpoofID) {
		e2eMust(t, os.RemoveAll(filepath.Join(h.pluginsDir, pid)), "uninstall market "+pid)
	}
	e2eMust(t, h.rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market collab triad")

	for _, pid := range triadIDs {
		assertFallbackToBuiltinInProcess(t, h.rt, pid, "1.0.0")
		assertCatalogPhaseReady(t, h.rt, pid, pluginhost.OriginBuiltin)
		if entry, found := e2eFindEntry(h.rt, pid); !found || len(entry.Shadows) != 0 {
			t.Fatalf("expected %s Shadows cleared after uninstall, found=%v shadows=%v", pid, found, entry.Shadows)
		}
	}
	if stats := h.rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("expected 0 external RunningProcs after builtin fallback, got %+v", stats)
	}
	runCollabTriadFlows(t, ctx, h, "fallback-v1")
}

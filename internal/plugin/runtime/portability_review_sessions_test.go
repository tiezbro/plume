// portability_review_sessions_test.go 验证 collab/review 与 collab/sessions 在仓库外零改写编译后，
// 经官方 Ed25519 签名高版本市场包自动接替内置契约插件并在真实 OS SandboxLauncher 沙箱中跑通端到端业务、
// 对抗第三方未授权密钥伪造高版本拒载，以及卸载后无损回落进程内内置版本的完整闭环。
package pluginruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/scratch"
	"plume/internal/plugin/builtin/collab/review"
	"plume/internal/plugin/builtin/collab/sessions"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	portableCollabOfficialKeyID   = "plume-official-collab-k1"
	portableCollabThirdPartyKeyID = "third-party-collab-k1"
	portableSpoofCollabID         = "plume.spoof-collab"
)

// attachPortableStubHTMLSlots 为外置市场包中尚未声明 HTML Entry 的第一层可挂载槽位补齐最小隔离 HTML 入口与 SHA-256 资产清单，
// 同时验证未补齐空入口的外置清单会被 ParseManifest 严格拒载。
func attachPortableStubHTMLSlots(m pluginapi.Manifest) (pluginapi.Manifest, fs.FS) {
	uiMap := fstest.MapFS{}
	slots := slices.Clone(m.UISlots)
	assets := slices.Clone(m.UIAssets)
	for i := range slots {
		if !pluginapi.IsMountableViewSlot(slots[i].Kind) || strings.TrimSpace(slots[i].Entry) != "" {
			continue
		}
		entry := "ui/" + slots[i].ID + ".html"
		body := []byte("<!doctype html><html><body>" + slots[i].ID + "</body></html>")
		sum := sha256.Sum256(body)
		slots[i].Entry = entry
		uiMap[entry] = &fstest.MapFile{Data: body}
		assets = append(assets, pluginapi.AssetDigest{
			Path:   entry,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(body)),
		})
	}
	m.UISlots = slots
	m.UIAssets = assets
	if len(uiMap) == 0 {
		return m, nil
	}
	return m, uiMap
}

func assertExternalEmptyMountableRejected(t *testing.T, rawManifest pluginapi.Manifest) {
	t.Helper()
	ext := rawManifest
	ext.ID = "com.plumeai.reject-" + strings.TrimPrefix(rawManifest.ID, "plume.")
	ext.Artifacts = map[string]pluginapi.Artifact{
		pluginhost.CurrentPlatform(): {
			Path:   "bin/" + pluginhost.CurrentPlatform() + "/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	raw, err := json.Marshal(ext)
	e2eMust(t, err, "marshal empty-entry external manifest "+ext.ID)
	if _, err := pluginapi.ParseManifest(raw); err == nil {
		t.Fatalf("external manifest %q with empty-entry mountable slot must be rejected by ParseManifest", ext.ID)
	}
}

type portabilityReviewSessionOps struct {
	scratchMgr *scratch.Manager
}

func (o *portabilityReviewSessionOps) ScratchDir(_ context.Context, sessionID string) (string, error) {
	return o.scratchMgr.EnsureSessionDir(sessionID)
}

func (o *portabilityReviewSessionOps) ListJobs(context.Context, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) StopJob(context.Context, string, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) JobOutput(context.Context, string, string) (string, error) {
	return "", pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) ListWakeups(context.Context, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) ScheduleWakeup(context.Context, capext.WakeupScheduleRequest) (capext.WakeupInfo, error) {
	return capext.WakeupInfo{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) CancelWakeup(context.Context, string, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) CompactSession(context.Context, string, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) LaunchSession(context.Context, json.RawMessage) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) StartSession(context.Context, string, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) WaitSession(context.Context, string, time.Duration) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) ReportSession(context.Context, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) SteerSession(context.Context, string, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) SendSession(context.Context, string, string) (string, error) {
	return "", pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) DraftSession(context.Context, string, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) StopSession(context.Context, string) error {
	return pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) ListModels(context.Context) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) ListProjects(context.Context) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}
func (o *portabilityReviewSessionOps) PendingApproval(context.Context, string) (any, error) {
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unused")
}

type portabilityPeerOps struct {
	mu       sync.Mutex
	live     map[string]capext.PeerLiveInfo
	sent     []delivery.PeerLetter
	receipts []delivery.LetterReceipt
}

func (p *portabilityPeerOps) LiveStatuses(_ context.Context, sessionIDs []string) map[string]capext.PeerLiveInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]capext.PeerLiveInfo, len(sessionIDs))
	for _, id := range sessionIDs {
		if info, ok := p.live[id]; ok {
			out[id] = info
		}
	}
	return out
}

func (p *portabilityPeerOps) DeliverLetter(context.Context, delivery.PeerLetter) (bool, error) {
	// 返回 handled=false 让 capext.peerSend 直接落入真实的 CollabHub 与 LetterLedger 投递链路。
	return false, nil
}

func (p *portabilityPeerOps) OnLetterSent(letter delivery.PeerLetter, receipt delivery.LetterReceipt) {
	p.mu.Lock()
	p.sent = append(p.sent, letter)
	p.receipts = append(p.receipts, receipt)
	p.mu.Unlock()
}

type collabPortabilityFixture struct {
	originSess   session.Summary
	workerSess   session.Summary
	reviewerSess session.Summary
	otherSess    session.Summary
	workDir      string
}

func seedCollabPortabilitySessions(t *testing.T, ctx context.Context, store *session.Store, workDir string) collabPortabilityFixture {
	t.Helper()
	originSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-alpha",
		CWD:       workDir,
		Title:     "Origin Coordinator",
	})
	e2eMust(t, err, "create origin session")

	e2eMust(t, store.Append(ctx, originSess.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "请重点核查官方签名接替后的并发安全与状态持久化"}},
	}), "append first utterance")
	e2eMust(t, store.Append(ctx, originSess.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "确认审阅简报 intent.md 写入真实会话临时区"}},
	}), "append second utterance")

	planDetailsJSON, err := json.Marshal(workflow.PlanDetails{
		PlanID: "plan-07",
		Title:  "Official Supersede Plan",
		Plan:   "1. Allow official market plume.* in reconcile\n2. Verify review & sessions in sandbox",
		File:   "plans/plan-07.md",
		Status: "approved",
	})
	e2eMust(t, err, "marshal approved plan details")
	e2eMust(t, store.Append(ctx, originSess.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:      "tool_result",
			ToolUseID: "plan-call-07",
			Name:      "submit_plan",
			Result:    "approved",
			Details:   planDetailsJSON,
		}},
	}), "append approved plan tool result")

	workerSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-alpha",
		CWD:       workDir,
		Title:     "Backend Worker",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  originSess.ID,
			ToolCallID: "spawn-worker-1",
			Name:       "worker-b",
			ReportBack: true,
		},
	})
	e2eMust(t, err, "create worker peer session")
	e2eMust(t, store.Append(ctx, workerSess.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "检查 services_reconcile.go 的保留命名空间放行条件"}},
	}), "append worker user message")
	e2eMust(t, store.Append(ctx, workerSess.ID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "已完成 ReservedPlumeAuthorized 放行分支与沙箱验证"}},
	}), "append worker assistant message")

	reviewerSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-alpha",
		CWD:       workDir,
		Title:     "Security Reviewer",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  originSess.ID,
			ToolCallID: "spawn-reviewer-1",
			Name:       "reviewer-c",
		},
	})
	e2eMust(t, err, "create reviewer peer session")

	otherWorkDir := e2eEvalDir(t.TempDir())
	otherSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-beta",
		CWD:       otherWorkDir,
		Title:     "Isolated Other Project",
	})
	e2eMust(t, err, "create cross-project session")
	e2eMust(t, store.Append(ctx, otherSess.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "beta-project-secret-message"}},
	}), "append cross-project secret message")

	return collabPortabilityFixture{
		originSess:   originSess,
		workerSess:   workerSess,
		reviewerSess: reviewerSess,
		otherSess:    otherSess,
		workDir:      workDir,
	}
}

func assertReviewBriefEndToEnd(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	scratchMgr *scratch.Manager,
	surfMu *sync.Mutex,
	surfState *pluginsurface.State,
	fix collabPortabilityFixture,
	callID string,
	focusMarker string,
) {
	t.Helper()
	toolName := review.PluginID + "/" + review.BriefToolName
	tool, ok := agentReg.LookupFor(fix.originSess.ID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("expected %s to be registered and active in agent.Registry", toolName)
	}

	input, err := json.Marshal(map[string]any{
		"background":     "Verify official Ed25519 market supersede for review & sessions",
		"decisions":      []string{"Reuse existing out-of-repo builder", "Enforce event-driven waits"},
		"implementation": "Updated isUntrustedBuiltinNamespaceSpoof to allow authorized official market plume.*",
		"files":          []string{"internal/plugin/runtime/services_reconcile.go", "internal/plugin/runtime/portability_helper_test.go"},
		"out_of_scope":   "App shell wiring",
		"unverified":     "Windows AppContainer execution on macOS host",
		"focus":          focusMarker,
	})
	e2eMust(t, err, "marshal review_brief input")

	tc := &agent.ToolContext{
		CallID:     callID,
		SessionID:  fix.originSess.ID,
		IsTopLevel: true,
		Scratch:    scratchMgr,
		Scope:      workspace.Scope{CWD: fix.workDir},
	}
	out := tool.Execute(ctx, tc, input)
	if out.IsError {
		t.Fatalf("review_brief returned error: %+v", out)
	}

	var det review.BriefDetails
	e2eMust(t, json.Unmarshal(out.Details, &det), "unmarshal review.BriefDetails")
	if det.RelPath != review.IntentRelPath ||
		det.SessionID != fix.originSess.ID ||
		det.FileCount != 2 ||
		det.UserUtterances != 2 ||
		!det.HasApprovedPlan ||
		det.ApprovedPlanTitle != "Official Supersede Plan" ||
		det.ApprovedPlanFile != "plans/plan-07.md" ||
		det.BytesWritten <= 0 {
		t.Fatalf("unexpected review.BriefDetails: %+v", det)
	}
	if strings.Contains(string(out.Details), `"summaryCard"`) {
		t.Fatalf("review_brief details must not contain legacy summaryCard: %s", string(out.Details))
	}
	if det.Path == "" || det.Background == "" || det.Focus != focusMarker || len(det.Files) != 2 {
		t.Fatalf("unexpected review.BriefDetails business fields: %+v", det)
	}

	sessionScratchDir, err := scratchMgr.EnsureSessionDir(fix.originSess.ID)
	e2eMust(t, err, "ensure origin scratch dir")
	intentDiskPath := filepath.Join(sessionScratchDir, filepath.FromSlash(review.IntentRelPath))
	rawMD, err := os.ReadFile(intentDiskPath)
	e2eMust(t, err, "read real review/intent.md from disk")
	mdText := string(rawMD)
	for _, needle := range []string{
		"# Review Brief",
		focusMarker,
		"请重点核查官方签名接替后的并发安全与状态持久化",
		"确认审阅简报 intent.md 写入真实会话临时区",
		"## Approved Plan Summary",
		"Official Supersede Plan",
		"plans/plan-07.md",
	} {
		if !strings.Contains(mdText, needle) {
			t.Fatalf("review/intent.md missing %q:\n%s", needle, mdText)
		}
	}

	e2eWaitUntil(t, 5*time.Second, "plume.review StartPaneItem published", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, item := range surfState.StartPaneItems(fix.originSess.ID) {
			if item.Owner == review.PluginID &&
				item.Kind == "review" &&
				item.SessionID == fix.originSess.ID &&
				item.TargetPath == review.IntentRelPath {
				return true
			}
		}
		return false
	})
}

func assertReviewSettingsKVHigh(t *testing.T, ctx context.Context, rt *Runtime) {
	t.Helper()
	raw, err := rt.InvokeCapability(ctx, review.PluginID, pluginapi.CapStoreRead, "get", "", json.RawMessage(`{"key":"settings"}`))
	e2eMust(t, err, "CapStoreRead plume.review settings")
	var resp struct {
		Found bool            `json:"found"`
		Value review.Settings `json:"value"`
	}
	e2eMust(t, json.Unmarshal(raw, &resp), "decode plume.review settings KV")
	if !resp.Found || resp.Value.DefaultEffort != review.EffortHigh {
		t.Fatalf("expected persisted KV defaultEffort=high, got found=%v val=%+v", resp.Found, resp.Value)
	}
}

func assertReviewSlashCommandHighDelegate(t *testing.T, ctx context.Context, rt *Runtime, fix collabPortabilityFixture) {
	t.Helper()
	resp, found, err := rt.CommandHub().Execute(ctx, "/review", "", fix.originSess.ID, fix.workDir)
	e2eMust(t, err, "execute /review command")
	if !found || !resp.Handled {
		t.Fatalf("expected /review command handled by %s, got found=%v resp=%+v", review.PluginID, found, resp)
	}
	for _, needle := range []string{
		"- Effort: `high`",
		"Delegated via `task`",
		"4 parallel specialized",
		review.BriefToolName,
		review.IntentRelPath,
	} {
		if !strings.Contains(resp.Prompt, needle) {
			t.Fatalf("/review prompt missing %q:\n%s", needle, resp.Prompt)
		}
	}
}

func assertSessionsListTool(t *testing.T, ctx context.Context, rt *Runtime, agentReg *agent.Registry, fix collabPortabilityFixture, callID string) {
	t.Helper()
	toolName := sessions.PluginID + "/" + sessions.ToolListSessions
	tool, ok := agentReg.LookupFor(fix.originSess.ID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("expected %s active in agent.Registry", toolName)
	}
	out := tool.Execute(ctx, &agent.ToolContext{
		CallID:     callID,
		SessionID:  fix.originSess.ID,
		IsTopLevel: true,
	}, json.RawMessage(`{}`))
	if out.IsError {
		t.Fatalf("list_sessions returned error: %+v", out)
	}

	var det struct {
		Total int                      `json:"total"`
		Items []sessions.ListedSession `json:"items"`
	}
	e2eMust(t, json.Unmarshal(out.Details, &det), "unmarshal list_sessions details")

	ids := make([]string, 0, len(det.Items))
	for _, item := range det.Items {
		ids = append(ids, item.ID)
	}
	if !slices.Contains(ids, fix.workerSess.ID) || !slices.Contains(ids, fix.reviewerSess.ID) {
		t.Fatalf("list_sessions must include same-project/origin peers (%s, %s), got %+v", fix.workerSess.ID, fix.reviewerSess.ID, det.Items)
	}
	if slices.Contains(ids, fix.otherSess.ID) {
		t.Fatalf("list_sessions leaked cross-project session %s: %+v", fix.otherSess.ID, det.Items)
	}
}

func assertSessionsReadSendAndIntercept(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	hub *delivery.CollabHub,
	ledger *delivery.LetterLedger,
	wokeCh <-chan string,
	fix collabPortabilityFixture,
) {
	t.Helper()

	// 1. read_session：同项目同伴合法可读，跨项目会话越权必拒且不泄露任何内容。
	readTool, ok := agentReg.LookupFor(fix.originSess.ID, sessions.PluginID+"/"+sessions.ToolReadSession, rt.ToolFilter())
	if !ok {
		t.Fatal("expected plume.sessions/read_session active in agent.Registry")
	}
	okReadIn, err := json.Marshal(map[string]any{"to": "worker-b"})
	e2eMust(t, err, "marshal valid read_session input")
	readOut := readTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-sessions-read-ok",
		SessionID:  fix.originSess.ID,
		IsTopLevel: true,
	}, okReadIn)
	if readOut.IsError {
		t.Fatalf("valid read_session failed: %+v", readOut)
	}
	if !strings.Contains(readOut.Content, "ReservedPlumeAuthorized") {
		t.Fatalf("valid read_session missing peer transcript content:\n%s", readOut.Content)
	}

	denyReadIn, err := json.Marshal(map[string]any{"to": fix.otherSess.ID})
	e2eMust(t, err, "marshal cross-project read_session input")
	denyOut := readTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-sessions-read-deny",
		SessionID:  fix.originSess.ID,
		IsTopLevel: true,
	}, denyReadIn)
	if !denyOut.IsError {
		t.Fatalf("cross-project read_session must fail, got %+v", denyOut)
	}
	if strings.Contains(denyOut.Content, "beta-project-secret-message") {
		t.Fatalf("cross-project read_session leaked secret content: %s", denyOut.Content)
	}

	// 2. send_message：写入 CollabHub + LetterLedger，返回 SendMessageDetails + summaryCard 与跳转目标 ToSession。
	sendTool, ok := agentReg.LookupFor(fix.originSess.ID, sessions.PluginID+"/"+sessions.ToolSendMessage, rt.ToolFilter())
	if !ok {
		t.Fatal("expected plume.sessions/send_message active in agent.Registry")
	}
	const letterBody = "请复核官方签名沙箱下 send_message 回执与跳转契约"
	sendIn, err := json.Marshal(map[string]any{
		"to":      "worker-b",
		"message": letterBody,
	})
	e2eMust(t, err, "marshal send_message input")
	sendOut := sendTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-sessions-send-1",
		SessionID:  fix.originSess.ID,
		IsTopLevel: true,
	}, sendIn)
	if sendOut.IsError {
		t.Fatalf("send_message failed: %+v", sendOut)
	}

	var sendDet sessions.SendMessageDetails
	e2eMust(t, json.Unmarshal(sendOut.Details, &sendDet), "unmarshal SendMessageDetails")
	if sendDet.LetterID == "" ||
		sendDet.FromSession != fix.originSess.ID ||
		sendDet.ToSession != fix.workerSess.ID ||
		sendDet.Fate != string(delivery.LetterQueued) {
		t.Fatalf("unexpected SendMessageDetails: %+v", sendDet)
	}
	if strings.Contains(string(sendOut.Details), `"summaryCard"`) {
		t.Fatalf("send_message details must not contain legacy summaryCard: %s", string(sendOut.Details))
	}
	if sendDet.Body != letterBody || sendDet.IsError {
		t.Fatalf("unexpected send_message business details: %+v", sendDet)
	}

	rec, foundRec := ledger.Get(sendDet.LetterID)
	if !foundRec ||
		rec.Fate != delivery.LetterQueued ||
		rec.Letter.FromSessionID != fix.originSess.ID ||
		rec.Letter.ToSessionID != fix.workerSess.ID ||
		rec.Letter.Text != letterBody {
		t.Fatalf("LetterLedger missing or mismatched receipt for %s: found=%v rec=%+v", sendDet.LetterID, foundRec, rec)
	}

	wakeTimer := time.NewTimer(5 * time.Second)
	defer wakeTimer.Stop()
	select {
	case wokeSID := <-wokeCh:
		if wokeSID != fix.workerSess.ID {
			t.Fatalf("CollabHub woke unexpected session %q, want %q", wokeSID, fix.workerSess.ID)
		}
	case <-wakeTimer.C:
		t.Fatalf("timed out waiting for CollabHub OnWake for %s", fix.workerSess.ID)
	}
	if hub.ReadyCount(fix.workerSess.ID) != 1 {
		t.Fatalf("expected 1 ready letter in CollabHub for %s, got %d", fix.workerSess.ID, hub.ReadyCount(fix.workerSess.ID))
	}
	batch, hasBatch := hub.ConsumeBoundary(fix.workerSess.ID, true, nil, false)
	if !hasBatch || len(batch.Items) != 1 || batch.Items[0].Letter == nil || batch.Items[0].Letter.ID != sendDet.LetterID {
		t.Fatalf("unexpected CollabHub consumed batch: ok=%v batch=%+v", hasBatch, batch)
	}

	// 3. InterceptModelContext：为派生会话注入静态 ORIGIN_SECTION 与零动态运行态 ROSTER_SECTION。
	var mergedSections []prompt.Section
	replaced := false
	for _, h := range agentReg.Hooks() {
		if h.TransformModelContext == nil {
			continue
		}
		res, hErr := h.TransformModelContext(ctx, agent.ModelContextInput{
			SessionID: fix.workerSess.ID,
			CWD:       fix.workDir,
		})
		e2eMust(t, hErr, "TransformModelContext hook")
		if res.ReplacedSections {
			mergedSections = res.Sections
			replaced = true
		}
	}
	if !replaced {
		t.Fatal("expected plume.sessions InterceptModelContext hook to inject sections")
	}

	var originText, rosterText string
	for _, sec := range mergedSections {
		switch sec.ID {
		case sessions.OriginSectionID:
			originText = sec.Text
		case sessions.RosterSectionID:
			rosterText = sec.Text
		}
	}
	if !strings.Contains(originText, fix.originSess.ID) || !strings.Contains(originText, "Automatic report-back is enabled") {
		t.Fatalf("unexpected ORIGIN_SECTION: %q", originText)
	}
	if !strings.Contains(rosterText, fix.originSess.ID) || !strings.Contains(rosterText, fix.reviewerSess.ID) {
		t.Fatalf("unexpected ROSTER_SECTION missing linked peers: %q", rosterText)
	}
	// ROSTER_SECTION 必须零动态运行态以保住大模型 KV Prompt Cache 前缀稳定。
	for _, dynamicLeak := range []string{"working", "干活", "等人", "approval:bash", "secret-dynamic-todo-step-99"} {
		if strings.Contains(rosterText, dynamicLeak) {
			t.Fatalf("ROSTER_SECTION leaked dynamic runtime token %q:\n%s", dynamicLeak, rosterText)
		}
	}
}

func TestPortabilityReviewSessions(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 1. 仓库外独立 Go 1.22.0 模块零源码改写编译 review@1.1.0 与 sessions@1.1.0。
	reviewMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-review/review"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := review.NewServer(pluginapi.Identity{
		ID:      "plume.review",
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	sessionsMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-sessions/sessions"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := sessions.NewServer(pluginapi.Identity{
		ID:      "plume.sessions",
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	reviewBin, reviewSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-review",
		"review",
		"internal/plugin/builtin/collab/review",
		reviewMainSrc,
	)
	sessionsBin, sessionsSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-sessions",
		"sessions",
		"internal/plugin/builtin/collab/sessions",
		sessionsMainSrc,
	)

	// 2. 装配真实 session.Store、scratch.Manager、CollabHub/LetterLedger/CauseTracker/PeerPacer 与真实 SandboxLauncher。
	dataDir := e2eEvalDir(t.TempDir())
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	workDir := e2eEvalDir(t.TempDir())

	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	e2eMust(t, err, "open session store")
	t.Cleanup(func() { _ = store.Close() })

	fix := seedCollabPortabilitySessions(t, ctx, store, workDir)
	scratchMgr := scratch.NewManager(dataDir)
	ledger := delivery.NewLetterLedger()
	causeTracker := delivery.NewCauseTracker()
	peerPacer := guard.NewPeerPacer()
	wokeCh := make(chan string, 4)
	hub := delivery.NewCollabHub(delivery.CollabHubOptions{
		Window: 5 * time.Millisecond,
		Ledger: ledger,
		OnWake: func(sessionID string, _ delivery.ReadyKind) {
			select {
			case wokeCh <- sessionID:
			default:
			}
		},
	})
	t.Cleanup(hub.Close)

	peerOps := &portabilityPeerOps{
		live: map[string]capext.PeerLiveInfo{
			fix.workerSess.ID: {
				Running:     true,
				CurrentTodo: "verify-sandbox-portability",
			},
			fix.reviewerSess.ID: {
				Running:         true,
				WaitingApproval: true,
				WaitingReason:   "approval:bash",
				CurrentTodo:     "secret-dynamic-todo-step-99",
			},
		},
	}

	policy, officialPriv := newOfficialPlumeTrustPolicy(t, portableCollabOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, portableCollabThirdPartyKeyID, []string{"plume.", "thirdparty."})

	// 安装未授权第三方密钥签名的伪造 plume.spoof-collab，验证独立伪造 plume.* 100% 被拒且零进程。
	_, spoofManifest := review.NewServer(pluginapi.Identity{
		ID:      portableSpoofCollabID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	spoofManifest, spoofUI := attachPortableStubHTMLSlots(spoofManifest)
	installOfficialSignedPlumePlugin(t, pluginsDir, spoofManifest, reviewBin, reviewSHA, spoofUI, portableCollabThirdPartyKeyID, thirdPartyPriv)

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

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	rt.BindExtendedCapabilities(capext.Deps{
		Store:        store,
		SessionOps:   &portabilityReviewSessionOps{scratchMgr: scratchMgr},
		PeerOps:      peerOps,
		CollabHub:    hub,
		LetterLedger: ledger,
		CauseTracker: causeTracker,
		PeerPacer:    peerPacer,
		ListTools: func(context.Context, string) ([]capext.ToolMetaSummary, error) {
			return []capext.ToolMetaSummary{
				{Name: "read", Kind: "view", Builtin: true},
				{Name: "task", Kind: review.DelegateToolKind, Plugin: "plume.subagents", Builtin: true},
			}, nil
		},
	})

	// 注册内置 1.0.0（InMemoryTransport）。
	builtinReviewManifest, builtinReviewRun := review.ContractSpec(pluginapi.Identity{
		ID:      review.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinReviewManifest,
		RunStream: builtinReviewRun,
	}), "register builtin plume.review@1.0.0")

	builtinSessionsManifest, builtinSessionsRun := sessions.ContractSpec(pluginapi.Identity{
		ID:      sessions.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinSessionsManifest,
		RunStream: builtinSessionsRun,
	}), "register builtin plume.sessions@1.0.0")

	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync")
	assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofCollabID)
	if _, leaked := agentReg.LookupFor(fix.originSess.ID, portableSpoofCollabID+"/"+review.BriefToolName, rt.ToolFilter()); leaked {
		t.Fatalf("forged %s must never register tools into agent.Registry", portableSpoofCollabID)
	}

	assertCatalogPhaseReady(t, rt, review.PluginID, pluginhost.OriginBuiltin)
	assertCatalogPhaseReady(t, rt, sessions.PluginID, pluginhost.OriginBuiltin)
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("builtin 1.0.0 plugins must run in-process with 0 external procs, got %+v", stats)
	}

	// 通过内置 1.0.0 的真实设置交互动作将 defaultEffort="high" 写入持久化 KV。
	var reviewSettingsSurf pluginsurface.Surface
	e2eWaitUntil(t, 5*time.Second, "builtin plume.review native_settings published", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		docs := surfState.NativeSettingsFor(review.PluginID)
		if len(docs) == 0 {
			return false
		}
		reviewSettingsSurf = docs[0]
		return true
	})
	e2eMust(t, rt.Host().DispatchActionForGeneration(ctx, review.PluginID, reviewSettingsSurf.Generation, reviewSettingsSurf.SurfaceID, reviewSettingsSurf.SessionID, uischema.ActionEvent{
		DocumentID: reviewSettingsSurf.Document.ID,
		Slot:       uischema.SlotNativeSettings,
		Revision:   reviewSettingsSurf.Revision,
		ActionID:   "default_effort",
		Values: map[string]json.RawMessage{
			"default_effort": json.RawMessage(`"high"`),
		},
	}), "set plume.review defaultEffort=high on builtin 1.0.0")
	assertReviewSettingsKVHigh(t, ctx, rt)

	// 对抗检查 1：无 AllowReservedPlume 的第三方密钥签发更高版本 plume.review@2.0.0 绝不接替内置 1.0.0。
	_, thirdPartyReviewV2 := review.NewServer(pluginapi.Identity{
		ID:      review.PluginID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	thirdPartyReviewV2, thirdPartyReviewUI := attachPortableStubHTMLSlots(thirdPartyReviewV2)
	installOfficialSignedPlumePlugin(t, pluginsDir, thirdPartyReviewV2, reviewBin, reviewSHA, thirdPartyReviewUI, portableCollabThirdPartyKeyID, thirdPartyPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after third-party plume.review@2.0.0")
	assertFallbackToBuiltinInProcess(t, rt, review.PluginID, "1.0.0")
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("third-party plume.review@2.0.0 must never launch external process, stats=%+v", stats)
	}

	// 3. 官方 Ed25519 签名 1.1.0 自动接替内置，并在真实 SandboxLauncher 下跑通全套端到端业务。
	_, rawOfficialReviewV11 := review.NewServer(pluginapi.Identity{
		ID:      review.PluginID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	}, nil)
	assertExternalEmptyMountableRejected(t, rawOfficialReviewV11)
	officialReviewV11, officialReviewUI := attachPortableStubHTMLSlots(rawOfficialReviewV11)
	installOfficialSignedPlumePlugin(t, pluginsDir, officialReviewV11, reviewBin, reviewSHA, officialReviewUI, portableCollabOfficialKeyID, officialPriv)

	_, rawOfficialSessionsV11 := sessions.NewServer(pluginapi.Identity{
		ID:      sessions.PluginID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	assertExternalEmptyMountableRejected(t, rawOfficialSessionsV11)
	officialSessionsV11, officialSessionsUI := attachPortableStubHTMLSlots(rawOfficialSessionsV11)
	installOfficialSignedPlumePlugin(t, pluginsDir, officialSessionsV11, sessionsBin, sessionsSHA, officialSessionsUI, portableCollabOfficialKeyID, officialPriv)

	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync for official 1.1.0 supersede")
	reviewPID := assertOfficialMarketSupersedesBuiltin(t, rt, review.PluginID, "1.1.0")
	sessionsPID := assertOfficialMarketSupersedesBuiltin(t, rt, sessions.PluginID, "1.1.0")
	if reviewPID == sessionsPID {
		t.Fatalf("expected distinct OS sandbox subprocess PIDs for review and sessions, both=%d", reviewPID)
	}

	// 核验 KV 偏好零断代保留，且沙箱 1.1.0 新实例发布的 native_settings 与 /review 命令均读到 high 力度。
	e2eWaitUntil(t, 5*time.Second, "market plume.review@1.1.0 native_settings reflects defaultEffort=high", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, doc := range surfState.NativeSettingsFor(review.PluginID) {
			if doc.Generation == reviewSettingsSurf.Generation {
				continue
			}
			for _, node := range doc.Document.Nodes {
				if node.ID == "default_effort" && node.Value == string(review.EffortHigh) {
					return true
				}
			}
		}
		return false
	})
	assertReviewSettingsKVHigh(t, ctx, rt)
	assertReviewSlashCommandHighDelegate(t, ctx, rt, fix)
	assertReviewBriefEndToEnd(t, ctx, rt, agentReg, scratchMgr, &surfMu, surfState, fix, "call-review-brief-market", "sandbox-market-1.1.0-focus")

	// 核验 plume.sessions 1.1.0 在沙箱下完整跑通 list_sessions / read_session / send_message / InterceptModelContext。
	assertSessionsListTool(t, ctx, rt, agentReg, fix, "call-sessions-list-market")
	assertSessionsReadSendAndIntercept(t, ctx, rt, agentReg, hub, ledger, wokeCh, fix)

	// 4. 对抗检查 2：用第三方密钥签发的更高版本 plume.review@2.0.0 覆写磁盘后绝不接替（无损回落内置 1.0.0）。
	installOfficialSignedPlumePlugin(t, pluginsDir, thirdPartyReviewV2, reviewBin, reviewSHA, thirdPartyReviewUI, portableCollabThirdPartyKeyID, thirdPartyPriv)
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after overwriting with third-party 2.0.0")
	assertFallbackToBuiltinInProcess(t, rt, review.PluginID, "1.0.0")
	assertCatalogPhaseReady(t, rt, review.PluginID, pluginhost.OriginBuiltin)

	// 卸载磁盘上的市场包目录并刷新，断言两者均停止外部沙箱进程（PID 回收为 0）并无损回落至内置 1.0.0。
	e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, review.PluginID)), "uninstall market plume.review")
	e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, sessions.PluginID)), "uninstall market plume.sessions")
	e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market packages")

	assertFallbackToBuiltinInProcess(t, rt, review.PluginID, "1.0.0")
	assertFallbackToBuiltinInProcess(t, rt, sessions.PluginID, "1.0.0")
	assertCatalogPhaseReady(t, rt, review.PluginID, pluginhost.OriginBuiltin)
	assertCatalogPhaseReady(t, rt, sessions.PluginID, pluginhost.OriginBuiltin)
	if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
		t.Fatalf("expected 0 external RunningProcs after market uninstall fallback, got %+v", stats)
	}
	for _, pid := range []string{review.PluginID, sessions.PluginID} {
		entry, found := e2eFindEntry(rt, pid)
		if !found || len(entry.Shadows) != 0 {
			t.Fatalf("expected %s Shadows cleared after uninstall, found=%v shadows=%v", pid, found, entry.Shadows)
		}
	}

	// 验证无损回落内置 1.0.0（InMemoryTransport）后核心工具、命令与旧 KV 偏好继续全通。
	assertReviewSettingsKVHigh(t, ctx, rt)
	assertReviewSlashCommandHighDelegate(t, ctx, rt, fix)
	assertReviewBriefEndToEnd(t, ctx, rt, agentReg, scratchMgr, &surfMu, surfState, fix, "call-review-brief-fallback", "builtin-fallback-1.0.0-focus")
	assertSessionsListTool(t, ctx, rt, agentReg, fix, "call-sessions-list-fallback")
}

func TestIsUntrustedBuiltinNamespaceSpoof(t *testing.T) {
	cases := []struct {
		name  string
		entry pluginhost.PluginEntry
		want  bool
	}{
		{
			name:  "builtin plume plugin allowed",
			entry: pluginhost.PluginEntry{ID: review.PluginID, Origin: pluginhost.OriginBuiltin},
			want:  false,
		},
		{
			name:  "official authorized market plume plugin allowed",
			entry: pluginhost.PluginEntry{ID: review.PluginID, Origin: pluginhost.OriginMarket, ReservedPlumeAuthorized: true},
			want:  false,
		},
		{
			name:  "unauthorized market plume plugin blocked",
			entry: pluginhost.PluginEntry{ID: review.PluginID, Origin: pluginhost.OriginMarket, ReservedPlumeAuthorized: false},
			want:  true,
		},
		{
			name:  "local plume plugin blocked even if flag set",
			entry: pluginhost.PluginEntry{ID: review.PluginID, Origin: pluginhost.OriginLocal, ReservedPlumeAuthorized: true},
			want:  true,
		},
		{
			name:  "env plume plugin blocked even if flag set",
			entry: pluginhost.PluginEntry{ID: sessions.PluginID, Origin: pluginhost.OriginEnvPath, ReservedPlumeAuthorized: true},
			want:  true,
		},
		{
			name:  "third-party non-plume plugin allowed",
			entry: pluginhost.PluginEntry{ID: "com.acme.helper", Origin: pluginhost.OriginMarket},
			want:  false,
		},
	}
	for _, tc := range cases {
		if got := isUntrustedBuiltinNamespaceSpoof(tc.entry); got != tc.want {
			t.Errorf("%s: isUntrustedBuiltinNamespaceSpoof(%+v) = %v, want %v", tc.name, tc.entry, got, tc.want)
		}
	}
}

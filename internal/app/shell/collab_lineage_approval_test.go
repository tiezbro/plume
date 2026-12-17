package shell

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/ui/tokens/theme"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"

	chatcomposer "plume/internal/app/chat/composer"
	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
)

type m2ScopeProbeTool struct {
	mu          sync.Mutex
	scratchDirs []string
	onExec      func(tc *agent.ToolContext)
}

func (p *m2ScopeProbeTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "m2_scope_probe",
		Description: "capture workspace scope scratch dirs for M2 integration test",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}
}
func (p *m2ScopeProbeTool) ReadOnly() bool { return true }
func (p *m2ScopeProbeTool) Execute(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	p.mu.Lock()
	if tc != nil {
		p.scratchDirs = append([]string(nil), tc.Scope.ScratchDirs...)
	}
	cb := p.onExec
	p.mu.Unlock()
	if cb != nil {
		cb(tc)
	}
	return agent.ToolOutput{Summary: "probe ok", Content: "probe ok"}
}

type m2ToolOnceModel struct {
	toolName    string
	calls       atomic.Int32
	onStepStart func(step int32)
}

func (m *m2ToolOnceModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *m2ToolOnceModel) StreamWithOptions(_ context.Context, _ []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	n := m.calls.Add(1)
	if m.onStepStart != nil {
		m.onStepStart(n)
	}
	if n == 1 {
		return llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type:  "tool_use",
				ID:    "call-m2-probe-1",
				Name:  m.toolName,
				Input: json.RawMessage(`{}`),
			}},
			StopReason: llm.StopToolUse,
		}, nil
	}
	if cb.OnText != nil {
		cb.OnText("探测完成")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "探测完成"}},
		StopReason: llm.StopDone,
	}, nil
}

type m2CollabCardProbe struct {
	mu         sync.Mutex
	enabled    bool
	toolHits   int
	delivHits  int
	lastTool   stateplugins.ToolCardReq
	lastDeliv  stateplugins.DeliveryRowReq
	matchTool  string
	matchDeliv string
}

func (p *m2CollabCardProbe) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled && p.matchTool != "" && req.ToolName == p.matchTool
}
func (p *m2CollabCardProbe) BuildToolCard(_ locales.Messages, req stateplugins.ToolCardReq) {
	p.mu.Lock()
	p.toolHits++
	p.lastTool = req
	p.mu.Unlock()
	ui.Row().Key("m2-plugin-tool-"+req.CallID).Style(
		s.Width(s.Fill), s.Padding(6, 10), s.Radius(theme.Peek().RCard), s.Background(theme.Peek().Card), s.BorderWidth(1), s.BorderColor(theme.Peek().LineSoft),
	).Children(func() {
		ui.Text("插件自绘工具卡:"+req.ToolName).Style(s.FontSize(12.5), s.TextColor(theme.Peek().Ink))
	})
}
func (p *m2CollabCardProbe) MatchDeliveryRow(req stateplugins.DeliveryRowReq) bool {
	return p.enabled && p.matchDeliv != "" && req.DeliveryKind == p.matchDeliv
}
func (p *m2CollabCardProbe) BuildDeliveryRow(_ locales.Messages, req stateplugins.DeliveryRowReq) {
	p.mu.Lock()
	p.delivHits++
	p.lastDeliv = req
	p.mu.Unlock()
	ui.Row().Key("m2-plugin-deliv-"+req.SourceSession).Style(
		s.Width(s.Fill), s.Padding(6, 10), s.Radius(theme.Peek().RCard), s.Background(theme.Peek().Card), s.BorderWidth(1), s.BorderColor(theme.Peek().LineSoft),
	).Children(func() {
		ui.Text("插件自绘投递行:"+req.Summary).Style(s.FontSize(12.5), s.TextColor(theme.Peek().Ink))
	})
}

func TestCollabM2LineageScratchDirsTurnCauseWaitersAndStop(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()

	parent, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	child, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    "subagents",
		Title:    "子代理",
	})
	if err != nil {
		t.Fatal(err)
	}
	spawned, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		SpawnedFrom: &session.SpawnedFromInfo{SessionID: parent.ID, Name: "research-1"},
		Title:       "派生会话",
	})
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{parent, child, spawned, unrelated}

	probe := &m2ScopeProbeTool{}
	var seenCause delivery.TurnCause
	var seenCauseOK bool
	probe.onExec = func(_ *agent.ToolContext) {
		seenCause, seenCauseOK = h.app.RT.Collab.Causes().Current(parent.ID)
	}
	h.app.RT.Agent.Registry().RegisterTool(probe)

	toolModel := &m2ToolOnceModel{toolName: "m2_scope_probe"}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return toolModel }

	// 预先登记子任务，验证 Waiters 已接线到 ChildTasks 并可被 PendingSummary 查询。
	h.app.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID:       "ct-1",
		ParentID: parent.ID,
		ChildID:  child.ID,
		Title:    "后台构建",
		Status:   delivery.ChildTaskRunning,
	})
	if h.app.RT.Collab.Waiters == nil {
		t.Fatal("newApp 必须初始化 AgentRuntime.Waiters")
	}
	if n, summary := h.app.RT.Collab.Waiters.PendingSummary(parent.ID); n != 1 || !strings.Contains(summary, "后台构建") {
		t.Fatalf("Waiters.PendingSummary 异常：n=%d summary=%q", n, summary)
	}

	h.app.sessions.OpenSession(parent.ID)
	h.applyUntil("加载父会话", func() bool {
		v := h.app.Views[parent.ID]
		return v != nil && !v.Loading
	})
	h.sendByEnter("检查同脉临时区")
	h.applyUntil("首轮工具探测收尾", func() bool {
		v := h.app.Views[parent.ID]
		return v != nil && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[len(v.Messages)-1].Done
	})

	parentDir, _ := h.app.RT.Data.ScratchMgr.SessionDir(parent.ID)
	childDir, _ := h.app.RT.Data.ScratchMgr.SessionDir(child.ID)
	spawnedDir, _ := h.app.RT.Data.ScratchMgr.SessionDir(spawned.ID)
	unrelatedDir, _ := h.app.RT.Data.ScratchMgr.SessionDir(unrelated.ID)

	probe.mu.Lock()
	gotDirs := append([]string(nil), probe.scratchDirs...)
	probe.mu.Unlock()
	if len(gotDirs) < 3 || gotDirs[0] != parentDir {
		t.Fatalf("ScratchDirs[0] 必须为本会话目录且包含同脉目录，got=%v wantFirst=%s", gotDirs, parentDir)
	}
	if !slices.Contains(gotDirs, childDir) || !slices.Contains(gotDirs, spawnedDir) {
		t.Fatalf("ScratchDirs 应包含子会话与派生会话目录，got=%v", gotDirs)
	}
	if slices.Contains(gotDirs, unrelatedDir) {
		t.Fatalf("ScratchDirs 不得包含无关会话目录，got=%v", gotDirs)
	}
	if !seenCauseOK || seenCause.By != delivery.CauseHuman {
		t.Fatalf("人类触发轮次内 TurnCause 应为 CauseHuman，got=%+v ok=%v", seenCause, seenCauseOK)
	}

	// 验证断链后不再继承已删会话的临时目录。
	if err := h.store.Delete(ctx, spawned.ID); err != nil {
		t.Fatal(err)
	}
	afterCut := sessionops.ResolveLineageScratchDirs(h.app.RT.Data.ScratchMgr, h.store, h.app.Sessions, parent.ID)
	if slices.Contains(afterCut, spawnedDir) {
		t.Fatalf("派生会话删除后同脉临时区必须自动断链，got=%v", afterCut)
	}

	// 验证 stopSession 切换 CollabHub 停止态（保信至 held 不丢信）并取消父会话下活跃子任务。
	letter := delivery.PeerLetter{
		ID:            "let-stop-hold",
		FromSessionID: unrelated.ID,
		FromLabel:     "同级会话",
		ToSessionID:   parent.ID,
		Text:          "请稍后查收接口改动",
	}
	h.app.RT.Collab.Ledger().Record(letter, delivery.LetterQueued)
	h.app.RT.Collab.Hub().EnqueueLetter(letter)

	view := h.app.Views[parent.ID]
	canceled := false
	view.Cancel = func() { canceled = true }
	h.app.turns.StopSession(parent.ID)
	if !canceled {
		t.Fatal("stopSession 应取消在途轮次")
	}
	rec, ok := h.app.RT.Collab.Ledger().Get(letter.ID)
	if !ok || rec.Fate != delivery.LetterHeld {
		t.Fatalf("stopSession 必须保信至 held 而不丢信，got=%+v ok=%v", rec, ok)
	}
	task, ok := h.app.RT.Collab.ChildTasks().Get("ct-1")
	if !ok || task.Status != delivery.ChildTaskCancelled || task.CancelledBy != "parent_stop" {
		t.Fatalf("stopSession 必须调用 ChildTasks.CancelByParentStop，got=%+v ok=%v", task, ok)
	}

	// 验证运行中插话升格 TurnCause 为 CauseHuman（防提权但允许人类纠偏升格）。
	h.app.RT.Collab.Causes().SetCause(parent.ID, delivery.TurnCause{By: delivery.CausePeer, SourceID: unrelated.ID})
	view.Cancel = func() {}
	view.Queue = []session.QueueItem{{ID: "q-steer-1", Text: "请按人类新指令改用方案 B"}}
	h.app.turns.PromoteQueueItemToSteer(view, "q-steer-1")
	if !h.app.RT.Collab.Causes().CanAutoSpawn(parent.ID) {
		t.Fatal("人类 promoteQueueItemToSteer 必须将轮次来源升格为 CauseHuman")
	}
	view.Cancel = nil
}

func TestCollabM2DeleteTreeAndArchiveCascade(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(string) bool { return true })
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(shutCtx)
	})
	h.app.pluginRT.Store(pluginRT)

	var evMu sync.Mutex
	var hookEvents []pluginapi.HookEvent
	recordHook := func(_ context.Context, ev pluginapi.HookEvent) error {
		evMu.Lock()
		hookEvents = append(hookEvents, ev)
		evMu.Unlock()
		return nil
	}
	snapshotEvents := func() []pluginapi.HookEvent {
		evMu.Lock()
		defer evMu.Unlock()
		return append([]pluginapi.HookEvent(nil), hookEvents...)
	}
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.m2-lifecycle-probe",
			Version:         "1.0.0",
			DisplayName:     "M2 Probe",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Events:          []pluginapi.EventHook{pluginapi.EventSessionArchived, pluginapi.EventSessionDeleted},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: "plume.m2-lifecycle-probe", Version: "1.0.0"})
			_ = srv.OnHook(string(pluginapi.EventSessionArchived), recordHook)
			_ = srv.OnHook(string(pluginapi.EventSessionDeleted), recordHook)
			return srv.RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("初始化生命周期探针插件失败: %v", err)
	}
	h.applyUntil("生命周期探针插件就绪", func() bool {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == "plume.m2-lifecycle-probe" && e.Phase == "ready" {
				return true
			}
		}
		return false
	})

	// 1. 归档级联：不杀活跃轮次，结清父+子未读来信并广播 EventSessionArchived。
	archParent, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	archChild, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: archParent.ID,
		Owner:    "subagents",
		Title:    "归档子会话",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = append(h.app.Sessions, archParent, archChild)

	archTurnKilled := false
	h.app.Views[archParent.ID] = &state.SessionView{
		Id:     archParent.ID,
		Cancel: func() { archTurnKilled = true },
	}
	lArchP := delivery.PeerLetter{ID: "let-arch-p", FromSessionID: "peer-x", ToSessionID: archParent.ID, Text: "归档前来信 P"}
	lArchC := delivery.PeerLetter{ID: "let-arch-c", FromSessionID: "peer-x", ToSessionID: archChild.ID, Text: "归档前来信 C"}
	h.app.RT.Collab.Ledger().Record(lArchP, delivery.LetterQueued)
	h.app.RT.Collab.Ledger().Record(lArchC, delivery.LetterQueued)
	h.app.RT.Collab.Hub().EnqueueLetter(lArchP)
	h.app.RT.Collab.Hub().EnqueueLetter(lArchC)

	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, archParent.ID, true)
	h.applyUntil("等待归档落盘及子会话来信结清", func() bool {
		s, gErr := h.store.Get(ctx, archParent.ID)
		rec, ok := h.app.RT.Collab.Ledger().Get(lArchC.ID)
		return gErr == nil && s.Archived && ok && rec.Fate == delivery.LetterClosed
	})
	if archTurnKilled {
		t.Fatal("归档会话绝不能杀死正在运行的活跃轮次")
	}
	for _, lid := range []string{lArchP.ID, lArchC.ID} {
		rec, ok := h.app.RT.Collab.Ledger().Get(lid)
		if !ok || rec.Fate != delivery.LetterClosed {
			t.Fatalf("归档必须结清父子未读来信 %s 为 LetterClosed，got=%+v", lid, rec)
		}
	}
	h.applyUntil("归档应向父与子各广播一次 session.archived", func() bool {
		archEvents := map[string]int{}
		for _, ev := range snapshotEvents() {
			if ev.Name == pluginapi.EventSessionArchived {
				archEvents[ev.SessionID]++
			}
		}
		return archEvents[archParent.ID] == 1 && archEvents[archChild.ID] == 1
	})
	h.app.Views[archParent.ID].Cancel = nil

	// 2. 删除级联 DeleteTree：停子视图、结清来信、清 ApprovalClaims/ChildTasks/PeerPacer、删 scratch、保留 spend、全量广播 EventSessionDeleted。
	parent, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	childA, err := h.store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: "subagents", Title: "子会话 A"})
	if err != nil {
		t.Fatal(err)
	}
	childB, err := h.store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: "side-chat", Title: "子会话 B"})
	if err != nil {
		t.Fatal(err)
	}
	// 仅把 parent 与 childA 放入内存 a.Sessions，刻意让 childB 仅存在于 SQLite，验证 Store.ListWithChildren 补齐清理！
	h.app.Sessions = append(h.app.Sessions, parent, childA)

	childACanceled := false
	h.app.Views[childA.ID] = &state.SessionView{
		Id:     childA.ID,
		Cancel: func() { childACanceled = true },
	}
	if _, err := h.store.RecordSpend(ctx, session.SpendRecord{SessionID: parent.ID, Provider: "magpie", Model: "m", Input: 100, Output: 50, Cost: 0.12, Priced: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.RecordSpend(ctx, session.SpendRecord{SessionID: childA.ID, Provider: "magpie", Model: "m", Input: 40, Output: 20, Cost: 0.05, Priced: true}); err != nil {
		t.Fatal(err)
	}

	scratchDirs := make([]string, 0, 3)
	for _, sid := range []string{parent.ID, childA.ID, childB.ID} {
		dir, dErr := h.app.RT.Data.ScratchMgr.EnsureSessionDir(sid)
		if dErr != nil {
			t.Fatal(dErr)
		}
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("temp"), 0o600); err != nil {
			t.Fatal(err)
		}
		scratchDirs = append(scratchDirs, dir)
	}

	h.app.RT.Collab.ApprovalClaims.Claim(childA.ID, "subagents-pane")
	h.app.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{ID: "ct-del", ParentID: parent.ID, ChildID: childA.ID, Title: "待删子任务"})
	h.app.RT.Collab.PeerPacer.Commit(parent.ID, childA.ID, "hello peer")
	for _, item := range []struct {
		id, to string
	}{{"let-del-p", parent.ID}, {"let-del-a", childA.ID}, {"let-del-b", childB.ID}} {
		l := delivery.PeerLetter{ID: item.id, FromSessionID: "other", ToSessionID: item.to, Text: "删除前未读信"}
		h.app.RT.Collab.Ledger().Record(l, delivery.LetterQueued)
		h.app.RT.Collab.Hub().EnqueueLetter(l)
	}

	sidebarsess.DeleteSession(&h.app.App, &h.app.sidebar.sessions, parent.ID)
	h.applyUntil("等待 DeleteTree 与 scratch 清理完成", func() bool {
		live, lErr := h.store.ListLiveIDs(ctx)
		if lErr != nil {
			return false
		}
		if slices.Contains(live, parent.ID) || slices.Contains(live, childA.ID) || slices.Contains(live, childB.ID) {
			return false
		}
		delEvs := map[string]int{}
		for _, ev := range snapshotEvents() {
			if ev.Name == pluginapi.EventSessionDeleted {
				delEvs[ev.SessionID]++
			}
		}
		return delEvs[parent.ID] == 1 && delEvs[childA.ID] == 1 && delEvs[childB.ID] == 1
	})

	if !childACanceled {
		t.Fatal("DeleteTree 必须先停止并释放子会话活跃视图")
	}
	if h.app.Views[childA.ID] != nil {
		t.Fatal("已删子会话视图必须从 a.Views 移除")
	}
	if h.app.RT.Collab.ApprovalClaims.IsClaimed(childA.ID) {
		t.Fatal("删除后必须清理子会话 ApprovalClaims")
	}
	if got := h.app.RT.Collab.ChildTasks().ListForParent(parent.ID); len(got) != 0 {
		t.Fatalf("删除后必须清理 ChildTasks，got=%+v", got)
	}
	if h.app.RT.Collab.PeerPacer.PairCount() != 0 {
		t.Fatalf("删除后必须清理 PeerPacer 配对记录，got=%d", h.app.RT.Collab.PeerPacer.PairCount())
	}
	for _, lid := range []string{"let-del-p", "let-del-a", "let-del-b"} {
		rec, ok := h.app.RT.Collab.Ledger().Get(lid)
		if !ok || rec.Fate != delivery.LetterClosed {
			t.Fatalf("删除后未读来信 %s 必须结清为 LetterClosed，got=%+v", lid, rec)
		}
	}

	// 验证所有被删会话的 scratchDir 均已异步清除（有界条件轮询，零裸 time.Sleep）。
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		allGone := true
		for _, dir := range scratchDirs {
			if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
				allGone = false
				break
			}
		}
		if allGone {
			break
		}
		select {
		case <-timer.C:
			t.Fatalf("删除后仍有残留 scratch 目录：%v", scratchDirs)
		case <-ticker.C:
		}
	}

	// 验证 spend 账本完整保留。
	pSpend, err := h.store.ListSpend(ctx, parent.ID)
	if err != nil || len(pSpend) != 1 {
		t.Fatalf("DeleteTree 必须保留父会话 spend 账本，got=%d err=%v", len(pSpend), err)
	}
	cSpend, err := h.store.ListSpend(ctx, childA.ID)
	if err != nil || len(cSpend) != 1 {
		t.Fatalf("DeleteTree 必须保留子会话 spend 账本，got=%d err=%v", len(cSpend), err)
	}
}

func TestCollabM2ApprovalBubblingClaimAndReleaseHeadless(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: "sess-parent",
		Sessions: []session.Summary{
			{ID: "sess-parent", Title: "主开发会话", MessageCount: 1},
			{ID: "sess-child", ParentSessionID: "sess-parent", Owner: "subagents", Title: "代码审计子代理", MessageCount: 1},
		},
		Views: map[string]*state.SessionView{
			"sess-parent": {Id: "sess-parent", GroupExpanded: map[string]bool{}},
			"sess-child":  {Id: "sess-child", GroupExpanded: map[string]bool{}},
		},
	}
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "sess-parent"
	toolsHost := &chattools.Host{
		SessionTitleByID: func(id string) string {
			if s, ok := a.FindSession(id); ok {
				return s.Title
			}
			return id
		},
	}

	respCh := make(chan agent.ApprovalDecision, 1)
	chattools.EnqueueApproval(a, agent.ApprovalRequest{
		ID:        "apr-child-1",
		SessionID: "sess-child",
		ToolName:  "bash",
		Title:     "执行诊断脚本",
		Detail:    "go test ./...",
	}, respCh, time.Now().Add(5*time.Minute))

	cpChild := chattranscript.NewChildPane(&chattranscript.Host{
		Tools:    toolsHost,
		Composer: &chatcomposer.Host{Tools: toolsHost},
	})
	t.Cleanup(cpChild.ReleaseAll)

	showChildSig := ui.NewSignal(false)
	revSig := ui.NewSignal(0)
	var parentAreaText, childAreaText bool
	pLight := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pDark := kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5)
	darkSig := ui.NewSignal(false)

	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			_ = revSig.Get()
			pal := pLight
			if darkSig.Get() {
				pal = pDark
			}
			theme.With(pal, func() {
				showChild := showChildSig.Get()
				ui.Row().Key("m2-approval-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8)).Children(func() {
					ui.Column().Key("m2-parent-col").Style(s.Width(480), s.Height(s.Fill)).Children(func() {
						chattools.BuildApprovalBannerFor(a, toolsHost, a.Composer.Panes.Primary)
					})
					if showChild {
						cpChild.Build(a, chattranscript.ChildPaneOptions{
							PaneID:         "subagents-panel",
							SessionID:      "sess-child",
							Width:          360,
							Height:         600,
							ClaimApprovals: true,
						})
					}
				})
			})
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")

	// 1. 未认领态：直接子会话审批自动冒泡至父会话并显示来源标注。
	tester.Frame()
	if !tester.HasText("执行诊断脚本") || !tester.HasText("来自 代码审计子代理") {
		t.Fatalf("未认领直接子会话审批应冒泡至父会话并标注来源，实际=%q", tester.Texts())
	}
	if a.RT.Collab.ApprovalClaims.IsClaimed("sess-child") {
		t.Fatal("未挂载 ChildPane 前不应处于认领态")
	}

	// 2. 认领态：ChildPane 认领后审批从父会话撤离至子面板，且父会话不误报「其他会话等待批准」。
	showChildSig.Set(true)
	tester.Frame()
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if !a.RT.Collab.ApprovalClaims.IsClaimed("sess-child") {
		t.Fatal("ChildPane 开启 ClaimApprovals 后必须登记 ApprovalClaims")
	}
	if tester.HasText("来自 代码审计子代理") {
		t.Fatalf("被 ChildPane 认领后父会话不得再显示冒泡来源卡片，实际=%q", tester.Texts())
	}
	if !tester.HasText("执行诊断脚本") {
		t.Fatalf("认领后子面板内必须显示该审批请求，实际=%q", tester.Texts())
	}
	parentAreaText = tester.HasText("等待批准")
	childAreaText = tester.HasText("执行诊断脚本")
	if parentAreaText || !childAreaText {
		t.Fatalf("认领后父会话不得误报其他会话待审批横幅，actual=%q", tester.Texts())
	}

	// 3. 深色主题下释放认领：审批即时回退至父会话并恢复来源标注。
	showChildSig.Set(false)
	darkSig.Set(true)
	cpChild.Release("subagents-panel")
	revSig.Set(revSig.Peek() + 1)
	a.Signals.Notify(kit.DomainOverlays)
	tester.SetDark(true)
	tester.Frame()
	if a.RT.Collab.ApprovalClaims.IsClaimed("sess-child") {
		t.Fatal("Release 后必须解除审批认领")
	}
	if !tester.HasText("执行诊断脚本") || !tester.HasText("来自 代码审计子代理") {
		t.Fatalf("释放认领后审批必须即时回退至父会话，实际=%q", tester.Texts())
	}
}

func TestCollabM2ChatCardSlotsAndCollabRowsHeadless(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: "sess-main",
		Sessions: []session.Summary{
			{ID: "sess-main", Title: "主会话", MessageCount: 4},
			{ID: "sess-peer", Title: "架构会话", MessageCount: 2},
			{ID: "sess-worker", Title: "后台调研", MessageCount: 1},
		},
		Views: map[string]*state.SessionView{},
	}
	probe := &m2CollabCardProbe{
		enabled:    true,
		matchTool:  "subagent_spawn",
		matchDeliv: "subagent_report",
	}
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "sess-main"
	a.Composer.Panes.Primary.StageW = 760

	var opened []string
	openSess := func(id string) { opened = append(opened, id) }
	trHost := &chattranscript.Host{
		OpenSession: openSess,
		Cards:       &chattranscript.CardsHost{OpenSession: openSess},
		PluginSlotsHost: chattranscript.PluginSlotsHost{
			MatchToolCard:    probe.MatchToolCard,
			BuildToolCard:    probe.BuildToolCard,
			MatchDeliveryRow: probe.MatchDeliveryRow,
			BuildDeliveryRow: probe.BuildDeliveryRow,
		},
	}

	now := time.Now()
	sv := &state.SessionView{
		Id:            "sess-main",
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{
				Id:        1,
				Seq:       0,
				Mine:      true,
				Text:      "普通人类消息回归检查",
				Done:      true,
				CreatedAt: now,
			},
			{
				Id:        2,
				Seq:       1,
				Mine:      true,
				Text:      "请复核接口变更与鉴权边界",
				Done:      true,
				CreatedAt: now,
				Peer: &session.RecordPeerMeta{
					LetterID:      "let-ui-1",
					FromSessionID: "sess-peer",
					FromLabel:     "架构会话",
				},
			},
			{
				Id:        3,
				Seq:       2,
				Mine:      true,
				Text:      "子代理已跑通全部回归",
				Done:      true,
				CreatedAt: now,
				Delivery: &session.RecordDeliveryMeta{
					Kind:          "subagent_report",
					SourceSession: "sess-worker",
					Summary:       "子代理汇报",
					Status:        "done",
				},
			},
			{
				Id:        4,
				Seq:       3,
				Mine:      true,
				Text:      "无插件接管的通用关联汇报正文",
				Done:      true,
				CreatedAt: now,
				Delivery: &session.RecordDeliveryMeta{
					Kind:          "generic_report",
					SourceSession: "sess-worker",
					Summary:       "后台调研完成",
					Status:        "done",
				},
			},
			{
				Id:        5,
				Seq:       4,
				Mine:      false,
				Done:      true,
				CreatedAt: now,
				ToolCalls: []*state.ToolCallEntry{{
					Id:         "tc-sub-1",
					Name:       "subagent_spawn",
					Input:      json.RawMessage(`{"role":"reviewer"}`),
					Summary:    "已派发评审",
					Result:     "ok",
					Done:       true,
					AnsweredBy: "主会话管家",
				}},
			},
		},
	}
	a.Views["sess-main"] = sv

	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			a.Signals.Watch(kit.DomainChat)
			ui.Column().Key("m2-transcript-host").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				chattranscript.BuildTranscriptFor(a, trHost, sv, a.Composer.Panes.Primary)
			})
		})
	}, 820, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, want := range []string{
		"普通人类消息回归检查",
		"来自 架构会话",
		"插件自绘投递行:子代理汇报",
		"来自关联会话 后台调研完成",
		"插件自绘工具卡:subagent_spawn",
		"由 主会话管家 代答",
	} {
		if !tester.HasText(want) {
			t.Fatalf("对话流缺少预期协作渲染文案 %q，实际=%q", want, tester.Texts())
		}
	}

	// 点击来信跳转按钮，验证导航至来源会话。
	if err := tester.Click("前往来源会话"); err != nil {
		t.Fatalf("点击 PeerLetterRow 跳转按钮失败: %v", err)
	}
	tester.Frame()
	if !slices.Contains(opened, "sess-peer") {
		t.Fatalf("点击来信跳转按钮应打开 sess-peer，实际=%v", opened)
	}

	// 热停用插件后，工具卡片与投递行均优雅回落宿主默认样式，且仍保留 AnsweredBy 注脚。
	probe.enabled = false
	a.Signals.Notify()
	tester.Frame()
	if tester.HasText("插件自绘工具卡:subagent_spawn") || tester.HasText("插件自绘投递行:子代理汇报") {
		t.Fatalf("插件停用后应退回宿主默认卡片渲染，实际=%q", tester.Texts())
	}
	if !tester.HasText("来自关联会话 子代理汇报") || !tester.HasText("由 主会话管家 代答") {
		t.Fatalf("插件停用后应保留通用投递行与 AnsweredBy 注脚，实际=%q", tester.Texts())
	}
}

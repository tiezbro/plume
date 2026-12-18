// turnhost_races_test.go 回归验证多会话并发与分屏下的选择卡隔离、Plan 自动开板可见性、磁盘缓存防震荡、按会话键控锁与非激活会话撤回/压缩隔离。
package turnhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	chatfilelink "plume/internal/app/chat/filelink"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
)

func TestSendChoiceCardMessageForTargetsExplicitSession(t *testing.T) {
	a := &state.App{
		RT:        &state.Runtime{Agent: &agent.Kernel{}},
		CurrentID: "sess-a",
		Models: []state.ComposerModel{
			{Id: "p/model-a", ProviderID: "p", ModelID: "model-a", Name: "Model A"},
			{Id: "p/model-b", ProviderID: "p", ModelID: "model-b", Name: "Model B"},
		},
		ModelIdx: 0,
		Sessions: []session.Summary{
			{ID: "sess-a", Model: "p/model-a"},
			{ID: "sess-b", Model: "p/model-b"},
		},
		Views: map[string]*state.SessionView{
			"sess-a": {Id: "sess-a"},
			"sess-b": {Id: "sess-b"},
		},
	}

	var sentViewID, sentText string
	th := &Host{
		TurnOps: TurnOps{
			SendMessageToViewWithDelivery: func(view *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				if view != nil {
					sentViewID = view.Id
				}
				sentText = rawText
				return true
			},
		},
	}

	// 1. 激活会话为 sess-a，显式点击非激活分屏 sess-b 的选择卡必须精确投递到 sess-b。
	SendChoiceCardMessageFor(a, th, "sess-b", "sess-b:seq:1:idx:0", "在副屏执行方案 B")
	if sentViewID != "sess-b" || sentText != "在副屏执行方案 B" {
		t.Fatalf("SendChoiceCardMessageFor 应精确投递到 sess-b，got view=%q text=%q", sentViewID, sentText)
	}

	// 2. 显式传入不存在的会话 ID 时应记错并拒绝发送，绝不得静默回落到当前激活会话 sess-a。
	sentViewID, sentText = "", ""
	SendChoiceCardMessageFor(a, th, "sess-missing", "sess-missing:seq:1:idx:0", "不应误发")
	if sentViewID != "" {
		t.Fatalf("不存在的显式 sessionID 绝不得误发到激活会话，got view=%q", sentViewID)
	}
	if a.AgentRuntime.Workflow.ChoiceError["sess-missing:seq:1:idx:0"] == "" {
		t.Fatal("显式目标会话缺失时应写入 ChoiceError")
	}

	// 3. 兼容旧签名 SendChoiceCardMessage 默认投递至 a.CurrentID（sess-a）。
	SendChoiceCardMessage(a, th, "sess-a:seq:1:idx:0", "主屏选项")
	if sentViewID != "sess-a" || sentText != "主屏选项" {
		t.Fatalf("旧签名 SendChoiceCardMessage 应回落到 CurrentID=sess-a，got view=%q text=%q", sentViewID, sentText)
	}
}

func TestBuildHumanRequesterNeverAutoOpensPlanPanel(t *testing.T) {
	var updateMu sync.Mutex
	var queued chan struct{}
	a := &state.App{
		RT:        &state.Runtime{},
		CurrentID: "sess-a",
	}
	a.RT.BindDispatch(func(fn func()) {
		updateMu.Lock()
		fn()
		ch := queued
		queued = nil
		updateMu.Unlock()
		if ch != nil {
			close(ch)
		}
	})
	var openedSessions []string
	planHost := &Host{
		SessionOps: SessionOps{
			OpenPlanPanel: func(sid, _, _, _, _ string) {
				openedSessions = append(openedSessions, sid)
			},
		},
	}

	// 模拟主屏、副屏可见与后台会话：无论可见与否，提交计划草案均加载至 UnifiedPlanManager，绝不自动弹出右侧计划侧边栏（#010-D）。
	deskwin.SetExtraSessionVisibilityCheck(a, func(sid string) bool { return sid == "sess-b" })
	t.Cleanup(func() { deskwin.SetExtraSessionVisibilityCheck(a, nil) })

	payload, _ := json.Marshal(statewf.PlanPayload{Title: "分屏计划", Plan: "## Goal\n测试\n\n1. 步骤一"})
	for _, tc := range []struct {
		id  string
		sid string
	}{
		{id: "req-a", sid: "sess-a"},
		{id: "req-b", sid: "sess-b"},
		{id: "req-c", sid: "sess-c"},
	} {
		ready := make(chan struct{})
		updateMu.Lock()
		queued = ready
		updateMu.Unlock()
		reqCtx, cancel := context.WithCancel(context.Background())
		req := BuildHumanRequester(a, planHost, tc.sid)
		done := make(chan struct{})
		go func(id, sid string) {
			defer close(done)
			_, _ = req(reqCtx, workflow.HumanRequest{
				ID: id, SessionID: sid, Kind: workflow.HumanKindPlan, Title: "分屏计划", Payload: payload,
			})
		}(tc.id, tc.sid)
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			cancel()
			<-done
			t.Fatalf("等待计划请求 %s 入队超时", tc.id)
		}
		if st := a.AgentRuntime.Workflow.Plans.Get(tc.sid); st == nil || st.Plan == nil || st.Plan.Phase != workflow.PhaseDraft {
			cancel()
			<-done
			t.Fatalf("计划草案请求 %s 应正确载入 UnifiedPlanManager Draft，got=%+v", tc.id, st)
		}
		cancel()
		<-done
	}

	if len(openedSessions) != 0 {
		t.Fatalf("#010-D 计划草案发起时绝不应自动打开右侧计划侧边栏：got=%v", openedSessions)
	}
}

func TestApplyToolDonePreservesUnrelatedWorkspaceCachesAndPanels(t *testing.T) {
	projA := t.TempDir()
	projB := t.TempDir()
	canonA := canonicalWorkspaceDir(projA)
	canonB := canonicalWorkspaceDir(projB)

	a := &state.App{
		CurrentID: "sess-a",
		Sessions: []session.Summary{
			{ID: "sess-a", CWD: projA},
			{ID: "sess-b", CWD: projB},
		},
		Views: map[string]*state.SessionView{
			"sess-a": {Id: "sess-a"},
			"sess-b": {Id: "sess-b"},
		},
	}
	a.Composer.FileExistCWD = projA
	a.Composer.FileExistCache = map[string]state.WorkspacePathKind{"a.go": state.WorkspacePathFile}
	a.Composer.ExtFileExistCache = map[string]state.WorkspacePathKind{
		filepath.Join(canonA, "keep.go"):   state.WorkspacePathFile,
		filepath.Join(canonB, "change.go"): state.WorkspacePathFile,
	}
	a.WorkspaceCacheEntryFor(projA).GitStatusGen = 7

	// 预置两个目录的工作区索引时间戳。
	idx := &chatfilelink.MarkdownWorkspaceIndexes
	freshAt := time.Now()
	idx.Mu.Lock()
	if idx.Roots == nil {
		idx.Roots = map[string]*chatfilelink.WorkspaceIndexEntry{}
	}
	idx.Roots[canonA] = &chatfilelink.WorkspaceIndexEntry{At: freshAt}
	idx.Roots[canonB] = &chatfilelink.WorkspaceIndexEntry{At: freshAt}
	idx.Mu.Unlock()
	t.Cleanup(func() {
		idx.Mu.Lock()
		delete(idx.Roots, canonA)
		delete(idx.Roots, canonB)
		idx.Mu.Unlock()
	})

	// 1. 后台会话 B 修改 projB 文件：绝不得清空 projA 的 FileExistCache 或扰动 projA 的 WorkspaceCache。
	curReplyB := &state.ChatMessage{Id: 1}
	depsB := CallbackDeps{
		App:               a,
		View:              a.Views["sess-b"],
		CurReply:          &curReplyB,
		ScopeCWD:          projB,
		SessionID:         "sess-b",
		RecordTouchedFile: sessionops.RecordTouchedFile,
	}
	applyToolDone(depsB,
		llm.Content{ID: "call-b", Name: "write", Input: []byte(`{"path":"change.go"}`)},
		llm.Content{DiffPath: "change.go"},
	)

	if len(a.Composer.FileExistCache) != 1 || a.Composer.FileExistCache["a.go"] != state.WorkspacePathFile || a.Composer.FileExistCWD != projA {
		t.Fatalf("后台修改 projB 不得清空激活会话 projA 的 FileExistCache：cache=%v cwd=%q", a.Composer.FileExistCache, a.Composer.FileExistCWD)
	}
	if a.WorkspaceCacheEntryFor(projA).GitStatusGen != 7 {
		t.Fatalf("后台修改 projB 不得扰动激活会话 projA 的 WorkspaceCache：gen=%d want=7", a.WorkspaceCacheEntryFor(projA).GitStatusGen)
	}
	if _, still := a.Composer.ExtFileExistCache[filepath.Join(canonB, "change.go")]; still {
		t.Fatal("ExtFileExistCache 中属于 projB 的被改文件条目应精准清除")
	}
	if _, kept := a.Composer.ExtFileExistCache[filepath.Join(canonA, "keep.go")]; !kept {
		t.Fatal("ExtFileExistCache 中属于 projA 的条目不应被误删")
	}
	idx.Mu.Lock()
	atA := idx.Roots[canonA].At
	atB := idx.Roots[canonB].At
	idx.Mu.Unlock()
	if atA.IsZero() {
		t.Fatal("projA 的工作区索引不应因 projB 工具写入被标过期")
	}
	if !atB.IsZero() {
		t.Fatal("projB 的工作区索引应被精准标过期以便按需刷新")
	}

	// 2. 激活会话 A 修改 projA 文件：应正常清空 projA 的 FileExistCache。
	curReplyA := &state.ChatMessage{Id: 2}
	depsA := CallbackDeps{
		App:               a,
		View:              a.Views["sess-a"],
		CurReply:          &curReplyA,
		ScopeCWD:          projA,
		SessionID:         "sess-a",
		RecordTouchedFile: sessionops.RecordTouchedFile,
	}
	applyToolDone(depsA,
		llm.Content{ID: "call-a", Name: "write", Input: []byte(`{"path":"a.go"}`)},
		llm.Content{DiffPath: "a.go"},
	)
	if a.Composer.FileExistCache != nil || a.Composer.FileExistCWD != "" {
		t.Fatalf("修改激活工作区 projA 应清空 FileExistCache：cache=%v cwd=%q", a.Composer.FileExistCache, a.Composer.FileExistCWD)
	}
}

func TestPlanModeSerialDBWriterAndConcurrentSessionsRaceFree(t *testing.T) {
	// 真实 SQLite Store 上经 Runtime.DBWriter 对两会话并发持久化 context，验证 -race 下零竞态、严格串行互不串改。
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sA, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: sA.ID,
		Sessions:  []session.Summary{sA, sB},
	}

	// 在主线程按目标 sessionID 切换 sB 为开、sA 为关，再并发触发多轮异步 context 写盘。
	TogglePlanModeFor(a, sB.ID) // sB: true
	if IsSessionPlanMode(a, sA.ID) {
		t.Fatal("切换 sB 计划模式不得串改当前激活会话 sA")
	}
	if !IsSessionPlanMode(a, sB.ID) {
		t.Fatal("TogglePlanModeFor 应开启 sB 计划模式")
	}

	var sentTask string
	ExecuteSlashPlanFor(a, sA.ID, "重构模块 A", nil, func(text string) { sentTask = text })
	if sentTask != "重构模块 A" || !IsSessionPlanMode(a, sA.ID) {
		t.Fatalf("ExecuteSlashPlanFor 应强开 sA 计划模式并发送任务，got task=%q planA=%v", sentTask, IsSessionPlanMode(a, sA.ID))
	}
	TogglePlanModeFor(a, sA.ID) // sA: false

	// 并发对 sA 与 sB 连续异步写入不同字段，验证经 Runtime.DBWriter 串行化在 -race 下零竞争且数据互不串改。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			PersistSessionContextAsync(a.RT, sA.ID, func(cur *session.ContextRecord) {
				cur.PlanMode = false
				cur.DismissedChoiceCard = "card-a"
			})
		}()
		go func() {
			defer wg.Done()
			PersistSessionContextAsync(a.RT, sB.ID, func(cur *session.ContextRecord) {
				cur.PlanMode = true
				cur.DismissedChoiceCard = "card-b"
			})
		}()
	}
	wg.Wait()
	a.RT.FlushDB()

	recA, err := store.Context(ctx, sA.ID)
	if err != nil {
		t.Fatal(err)
	}
	recB, err := store.Context(ctx, sB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recA.PlanMode || recA.DismissedChoiceCard != "card-a" {
		t.Fatalf("sA 持久化上下文被串改：%+v", recA)
	}
	if !recB.PlanMode || recB.DismissedChoiceCard != "card-b" {
		t.Fatalf("sB 持久化上下文被串改：%+v", recB)
	}
}

func TestRevertAndEditResendForNonActiveSessionIsolation(t *testing.T) {
	dataDir := t.TempDir()
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cwdA := t.TempDir()
	cwdB := t.TempDir()
	fileB := filepath.Join(cwdB, "target.go")
	if err := os.WriteFile(fileB, []byte("package b\n// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sA, err := store.CreateInProject(ctx, "proj-a", cwdA)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := store.CreateInProject(ctx, "proj-b", cwdB)
	if err != nil {
		t.Fatal(err)
	}

	fcMgr := filechanges.NewManager(dataDir)
	rel, beforePtr, beforeStat, warn, err := fcMgr.CaptureBeforeToolWrite(fileB, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package b\n// v2\n"), 0o644); err != nil {
		rel()
		t.Fatal(err)
	}
	ref := fcMgr.RecordAfterToolWrite(sB.ID, cwdB, fileB, beforePtr, beforeStat, "package b\n// v2\n", warn)
	rel()

	_ = store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "修改 B 的代码"}}})
	_ = store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已修改"}}})

	msgA := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Text: "会话 A 的问题", Done: true}
	msgB := &state.ChatMessage{Id: 10, Seq: 0, Mine: true, Text: "修改 B 的代码", Done: true}
	replyB := &state.ChatMessage{
		Id: 11, Seq: 1, Mine: false, Text: "已修改", Done: true,
		ToolCalls: []*state.ToolCallEntry{{Id: "call-1", Name: "write", Done: true, Changes: ref}},
	}

	sB.Model = "p/model-b"
	sA.Model = "p/model-a"
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: store})
	rt.Agent = &agent.Kernel{}
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		DataDir:   dataDir,
		CurrentID: sA.ID,
		Models: []state.ComposerModel{
			{Id: "p/model-a", ProviderID: "p", ModelID: "model-a"},
			{Id: "p/model-b", ProviderID: "p", ModelID: "model-b"},
		},
		ModelIdx: 0,
		Sessions: []session.Summary{sA, sB},
		Views: map[string]*state.SessionView{
			sA.ID: {Id: sA.ID, Messages: []*state.ChatMessage{msgA}},
			sB.ID: {Id: sB.ID, Messages: []*state.ChatMessage{msgB, replyB}},
		},
	}
	a.AgentRuntime.Workflow.FileChanges = fcMgr
	a.Composer.Input = "正在输入的 A 草稿"
	a.Composer.Attachments = []state.PendingAttachment{{Id: "att-a", Name: "a.png"}}

	// 1. 对非激活会话 sB 调用 RequestEditResendWithFilesFor（无文件变更的另一条消息）验证严格命中 sB 模型而非 sA 模型。
	msgBNoChange := &state.ChatMessage{Id: 12, Seq: 2, Mine: true, Text: "无文件变更消息", Done: true}
	a.Views[sB.ID].Messages = append(a.Views[sB.ID].Messages, msgBNoChange)
	var resendViewID, resendModelID string
	RequestEditResendWithFilesFor(a, nil, sB.ID, msgBNoChange, "编辑后的 B", func(v *state.SessionView, _ int, _ string, _ []llm.Content, m state.ComposerModel, _ ...llm.FileAttachment) {
		resendViewID = v.Id
		resendModelID = m.Id
	})
	if resendViewID != sB.ID || resendModelID != "p/model-b" {
		t.Fatalf("RequestEditResendWithFilesFor 应命中 sB 及其模型 p/model-b，got view=%q model=%q", resendViewID, resendModelID)
	}
	a.Views[sB.ID].Messages = a.Views[sB.ID].Messages[:2]

	// 2. 对非激活会话 sB 发起连文件撤回并执行（Update==nil 同步路径）：
	//    磁盘回滚 v1，sB 消息清空，草稿恢复到 sB 的 草稿存储，激活会话 sA 丝毫不受污染。
	RequestRevertWithFilesFor(a, sB.ID, msgB, true, nil)
	if a.AgentRuntime.Workflow.RevertModal == nil || a.AgentRuntime.Workflow.RevertModal.SessionID != sB.ID {
		t.Fatalf("RevertModal 应绑定到非激活会话 sB，actual=%+v", a.AgentRuntime.Workflow.RevertModal)
	}
	ExecuteRevertWithFiles(a, nil, true, nil)

	gotBytes, err := os.ReadFile(fileB)
	if err != nil || string(gotBytes) != "package b\n// v1\n" {
		t.Fatalf("非激活会话连文件撤回后磁盘应回到 v1，err=%v content=%q", err, string(gotBytes))
	}
	if len(a.Views[sB.ID].Messages) != 0 {
		t.Fatalf("sB 消息应已截断清空，剩余=%d", len(a.Views[sB.ID].Messages))
	}
	restored := &state.SessionPopoutWindow{SessionID: sB.ID}
	a.RestorePaneDraft(restored.EnsurePane())
	if a.SavedSessionDraft(sB.ID).Text != "修改 B 的代码" || restored.Pane.Composer.Input != "修改 B 的代码" {
		t.Fatalf("撤回后未恢复目标会话草稿 %+v", a.SavedSessionDraft(sB.ID))
	}
	if a.Composer.Input != "正在输入的 A 草稿" || a.Composer.PendingDraftSet || len(a.Composer.Attachments) != 1 || a.Composer.Attachments[0].Id != "att-a" {
		t.Fatalf("撤回非激活会话 sB 不得污染激活会话 sA 的输入框与附件：input=%q pendingSet=%v atts=%+v", a.Composer.Input, a.Composer.PendingDraftSet, a.Composer.Attachments)
	}
	if len(a.Views[sA.ID].Messages) != 1 {
		t.Fatalf("撤回 sB 不得影响 sA 消息列表，len=%d", len(a.Views[sA.ID].Messages))
	}
}

func TestSessionHasDraftAttachmentsIsolation(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-a",
	}
	a.SaveSessionDraft("sess-c", state.SessionDraft{Attachments: []state.PendingAttachment{{Id: "att-c", Name: "c.txt"}}})
	a.Composer.Attachments = []state.PendingAttachment{{Id: "att-a", Name: "a.txt"}}

	if !sessionops.SessionHasDraftAttachments(a, "sess-a") {
		t.Fatal("当前激活会话 sess-a 带有附件时应返回 true")
	}
	if sessionops.SessionHasDraftAttachments(a, "sess-b") {
		t.Fatal("非激活且无草稿附件的 sess-b 不应误计入激活会话 sess-a 的附件")
	}
	if !sessionops.SessionHasDraftAttachments(a, "sess-c") {
		t.Fatal("非激活会话 sess-c 自身草稿带有附件时应返回 true")
	}
	secondary, ok := a.EnsurePanes().OpenSecondary("sess-b")
	if !ok {
		t.Fatal("打开副分屏失败")
	}
	secondary.EnsureComposer().Quotes = []state.DraftQuote{{}}
	if !sessionops.SessionHasDraftAttachments(a, "sess-b") {
		t.Fatal("副分屏正在编辑的引文应阻止手动压缩")
	}
	secondary.Composer.Quotes = nil
	a.SaveSessionDraft("sess-b", state.SessionDraft{Attachments: []state.PendingAttachment{{Id: "old"}}})
	a.CurrentID = "sess-b"
	if sessionops.SessionHasDraftAttachments(a, "sess-b") || !sessionops.SessionHasDraftAttachments(a, "sess-a") {
		t.Fatal("聚焦副分屏后应读取各自的活输入，已移除的附件不能从旧快照复活")
	}
}

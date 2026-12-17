// diff_comments_test.go 回归验证 SendDiffCommentsToSession 与 SubmitComposer 的统一投递、
// 已有/切会话恢复草稿只追加一次（A002）、拒绝提交无虚假受理且保留原草稿（A001）、
// 禁止绕回 ChatComposer.SubmitComposer（G022）以及空目标、加载中附件、会话切换与关闭窗口场景。
package turnctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func hasToastWithTitle(a *state.App, wantTitle, wantType string) int {
	n := 0
	for _, toast := range a.PendingToasts {
		if toast.Title == wantTitle && (wantType == "" || toast.Type == wantType) {
			n++
		}
	}
	return n
}

func TestSendDiffCommentsValidationBlankPageAndDirectSubmitWithoutHostBounce(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	// G022 守卫：若 SendDiffCommentsToSession 绕回 ChatComposer.SubmitComposer，测试立即失败。
	tc.ChatComposer = &chatcomposer.Host{
		TurnQueueHost: chatcomposer.TurnQueueHost{
			SubmitComposer: func(string, bool, func(string)) {
				t.Fatal("G022 违例：SendDiffCommentsToSession 禁止经 ChatComposer.SubmitComposer 绕回自身")
			},
		},
	}

	// 1. 空白提示词与未知目标会话均返回明确错误。
	if err := tc.SendDiffCommentsToSession("", "   \n\t "); err == nil {
		t.Fatal("空白提示词应返回明确错误")
	}
	if err := tc.SendDiffCommentsToSession("sess-missing", "(1) `a.go:1`\n检查"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("未知目标会话应返回 target session not found，实际=%v", err)
	}

	// 2. 欢迎页空白草稿（sessionID == ""）按当前项目草稿身份定位：已有草稿时只追加一次并保留原附件/引用。
	a.Projects = []project.Project{{ID: "proj-a", Name: "A", Path: t.TempDir()}}
	a.Prefs.SelectedProjectID = "proj-a"
	a.CurrentID = ""
	a.ActivePane().SessionID = ""
	att := state.PendingAttachment{Id: "att-w1", Name: "spec.md", SourcePath: "/tmp/spec.md"}
	qt := state.DraftQuote{Id: "q-w1", Text: "欢迎页引用", From: "assistant"}
	a.Composer.Input = "欢迎页已有草稿"
	a.Composer.Attachments = []state.PendingAttachment{att}
	a.Composer.Quotes = []state.DraftQuote{qt}

	prompt1 := "(1) `a.go:10`\n检查边界\n(2) `b.go:20`\n补齐错误"
	if err := tc.SendDiffCommentsToSession("", prompt1); err != nil {
		t.Fatalf("欢迎页已有草稿追加失败：%v", err)
	}
	if !strings.Contains(a.Composer.Input, "欢迎页已有草稿") || !strings.Contains(a.Composer.Input, "检查边界") ||
		len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("追加后应保留原文本、附件与引用：input=%q atts=%d quotes=%d", a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	if got := hasToastWithTitle(a, locales.GitP8CommentsAppendedToast(2), "info"); got != 1 {
		t.Fatalf("应推送 1 次追加提示，got=%d toasts=%+v", got, a.PendingToasts)
	}

	// 3. 目标会话空框直投：直接经本控制器 SubmitComposer 链路受理、清稿并只弹 1 次成功提示。
	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	a.CurrentID = sum.ID
	a.ActivePane().SessionID = sum.ID
	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.PendingToasts = nil

	if err := tc.SendDiffCommentsToSession(sum.ID, prompt1); err != nil {
		t.Fatalf("空框直投失败：%v", err)
	}
	waitCond(t, updates, "等待 Diff 评论直投轮次完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 1 && view.Cancel == nil
	})
	if a.Composer.Input != "" {
		t.Fatalf("直投受理后输入框应保持清空，got=%q", a.Composer.Input)
	}
	if got := hasToastWithTitle(a, locales.GitP8CommentsSentToast(2), "success"); got != 1 {
		t.Fatalf("应精确推送 1 次成功发送提示，got=%d toasts=%+v", got, a.PendingToasts)
	}
	mu.Lock()
	if len(executed) != 1 || !strings.Contains(executed[0], "检查边界") {
		t.Fatalf("空框直投应仅执行 1 次并包含评论正文：executed=%v", executed)
	}
	mu.Unlock()

	// 4. 欢迎页空框直投（sessionID == "" && CurrentID == ""）：直接创建草稿发轮并只弹 1 次成功提示。
	a.CurrentID = ""
	a.ActivePane().SessionID = ""
	a.Draft = nil
	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.SaveSessionDraft("", state.SessionDraft{})
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession("", "(1) `welcome.go:1`\n欢迎页空框直发"); err != nil {
		t.Fatalf("欢迎页空框直投失败：%v", err)
	}
	waitCond(t, updates, "等待欢迎页空框直投完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 2 && a.Draft == nil
	})
	if got := hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success"); got != 1 {
		t.Fatalf("欢迎页空框直投应精确推送 1 次成功提示，got=%d toasts=%+v", got, a.PendingToasts)
	}
}

func TestA001RejectedSubmitNeverFalselyAcceptsAndPreservesDraft(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	ws := t.TempDir()
	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		CWD:       ws,
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	a.CurrentID = sum.ID
	a.ActivePane().SessionID = sum.ID

	attReady := state.PendingAttachment{Id: "att-1", Name: "doc.txt", SourcePath: filepath.Join(ws, "doc.txt")}
	attLoading := state.PendingAttachment{Id: "att-load", Name: "img.png", IsImage: true, Loading: true}
	qt := state.DraftQuote{Id: "q-1", Text: "保留引文", From: "assistant"}

	// 1. 附件仍在加载中：SubmitComposer 拒绝且保留原输入/附件/引用。
	a.Composer.Input = "附件未就绪正文"
	a.Composer.Attachments = []state.PendingAttachment{attLoading}
	a.Composer.Quotes = []state.DraftQuote{qt}
	setTextCalled := false
	tc.SubmitComposer(a.Composer.Input, false, func(string) { setTextCalled = true })
	if setTextCalled || a.Composer.Input != "附件未就绪正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("加载中附件被拒时严禁清稿：setText=%v input=%q atts=%d quotes=%d", setTextCalled, a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}

	// 2. 压缩中（Compacting=true）：SubmitComposer 拒绝并保留原输入/附件/引用；Diff 评论直投返回错误且无成功 Toast。
	view.Compacting = true
	a.Composer.Input = "压缩期正文"
	a.Composer.Attachments = []state.PendingAttachment{attReady}
	a.Composer.Quotes = []state.DraftQuote{qt}
	a.PendingToasts = nil
	tc.SubmitComposer(a.Composer.Input, false, func(string) { setTextCalled = true })
	if setTextCalled || a.Composer.Input != "压缩期正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("压缩期被拒必须保留原草稿：setText=%v input=%q atts=%d quotes=%d", setTextCalled, a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sum.ID, "(1) `x.go:3`\n压缩期评论"); err == nil {
		t.Fatal("压缩期 Diff 评论直投被拒应返回错误")
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("被拒时严禁弹出虚假成功提示：toasts=%+v", a.PendingToasts)
	}
	view.Compacting = false

	// 3. 文件撤销锁定：SubmitComposer 与 SendDiffCommentsToSession 均无虚假受理与虚假成功提示。
	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if releaseUndo != nil {
			releaseUndo()
		}
	}()
	a.Composer.Input = "撤销锁正文"
	a.Composer.Attachments = []state.PendingAttachment{attReady}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SubmitComposer(a.Composer.Input, false, func(string) { setTextCalled = true })
	if setTextCalled || a.Composer.Input != "撤销锁正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("撤销锁拒启必须保留原草稿：setText=%v input=%q atts=%d quotes=%d", setTextCalled, a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}

	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sum.ID, "(1) `x.go:5`\n撤销期评论"); err == nil {
		t.Fatal("撤销锁期间 Diff 评论空框直投被拒应返回错误")
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("撤销锁拒启严禁弹出虚假成功提示：toasts=%+v", a.PendingToasts)
	}
	releaseUndo()
	releaseUndo = nil

	// 4. 无可用模型：拒绝提交且无虚假成功提示，原有草稿完整。
	savedModels := a.Models
	a.Models = nil
	a.Composer.Input = "无模型正文"
	a.Composer.Attachments = []state.PendingAttachment{attReady}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SubmitComposer(a.Composer.Input, false, func(string) { setTextCalled = true })
	if setTextCalled || a.Composer.Input != "无模型正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("无模型拒启必须保留原草稿：setText=%v input=%q atts=%d quotes=%d", setTextCalled, a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sum.ID, "(1) `x.go:7`\n无模型评论"); err == nil {
		t.Fatal("无模型时 Diff 评论空框直投应返回错误")
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("无模型拒启严禁弹出虚假成功提示：toasts=%+v", a.PendingToasts)
	}
	a.Models = savedModels

	// 5. 关闭窗口/运行时已关闭：SubmitComposer 与 SendDiffCommentsToSession 均拒绝且保留草稿。
	a.RT.Close(time.Second, nil, nil)
	a.Composer.Input = "关闭后正文"
	a.Composer.Attachments = []state.PendingAttachment{attReady}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SubmitComposer(a.Composer.Input, false, func(string) { setTextCalled = true })
	if setTextCalled || a.Composer.Input != "关闭后正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("关闭窗口后必须拒绝提交并保留草稿：setText=%v input=%q", setTextCalled, a.Composer.Input)
	}
	a.Composer.Input = ""
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sum.ID, "(1) `x.go:9`\n关闭后评论"); err == nil {
		t.Fatal("运行时关闭后 Diff 评论直投应返回错误")
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("运行时关闭后严禁弹出虚假成功提示：toasts=%+v", a.PendingToasts)
	}

	drainUpdates(updates)
	mu.Lock()
	if len(executed) != 0 {
		t.Fatalf("全部拒绝场景不得产生任何执行：executed=%v", executed)
	}
	mu.Unlock()
}

func TestA002TargetSwitchRestoredDraftAppendsOnceAndLoadingNeverCrossDelivers(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.SessionID+":"+req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sOther, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	sTarget, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	sLoading, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	sHiddenChild := session.Summary{
		ID:              "sess-hidden-child",
		ParentSessionID: sOther.ID,
		Owner:           "plume.side-chat",
		Model:           engModel.Id,
		HarnessID:       engModel.EngineMeta().HarnessID(),
	}

	a.Sessions = []session.Summary{sOther, sTarget, sLoading, sHiddenChild}
	a.Views[sOther.ID] = &state.SessionView{Id: sOther.ID}
	a.Views[sTarget.ID] = &state.SessionView{Id: sTarget.ID}
	a.Views[sLoading.ID] = &state.SessionView{Id: sLoading.ID, Loading: true}
	a.Views[sHiddenChild.ID] = &state.SessionView{Id: sHiddenChild.ID}
	a.CurrentID = sOther.ID
	a.ActivePane().SessionID = sOther.ID

	// 1. A002：切换目标前快照为空，OpenSession 切到目标后外部/恢复回调为目标恢复出草稿 -> 仅追加一次，不直投。
	sc.OnSplitSessionOpened = func(sid string) {
		if sid == sTarget.ID {
			a.ActivePane().EnsureComposer().Input = "切换后恢复出的旧草稿"
		}
	}
	comment := "(1) `handler.go:42`\n补齐错误判断"
	if err := tc.SendDiffCommentsToSession(sTarget.ID, comment); err != nil {
		t.Fatalf("A002 切换恢复草稿场景失败：%v", err)
	}
	if a.CurrentID != sTarget.ID {
		t.Fatalf("应切换到目标会话 %q，实际=%q", sTarget.ID, a.CurrentID)
	}
	if got := a.ActivePane().EnsureComposer().Input; !strings.Contains(got, "切换后恢复出的旧草稿") || strings.Count(got, "补齐错误判断") != 1 {
		t.Fatalf("A002 恢复出草稿后评论应精确追加一次：got=%q", got)
	}
	if hasToastWithTitle(a, locales.GitP8CommentsAppendedToast(1), "info") != 1 ||
		hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("A002 应仅推送 1 次追加提示且无直发提示：toasts=%+v", a.PendingToasts)
	}

	// 2. 目标会话仍在加载中（Loading=true）：写入原目标草稿，不直接投递也不跨会话污染。
	sc.OnSplitSessionOpened = nil
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sLoading.ID, "(1) `load.go:8`\n加载中评论"); err != nil {
		t.Fatalf("加载中会话应回落写草稿：%v", err)
	}
	if got := a.SnapshotSessionDraft(sLoading.ID).Text; !strings.Contains(got, "加载中评论") {
		t.Fatalf("加载中会话应写入原目标草稿：got=%q", got)
	}

	// 3. 隐藏子会话经 OpenSession 会折回父会话 sOther：严禁跨会话投递给父会话，须写入原隐藏子会话草稿。
	a.CurrentID = sTarget.ID
	a.ActivePane().SessionID = sTarget.ID
	a.ActivePane().EnsureComposer().Input = ""
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(sHiddenChild.ID, "(1) `child.go:12`\n子会话评论"); err != nil {
		t.Fatalf("隐藏子会话应回写自身草稿：%v", err)
	}
	if got := a.SnapshotSessionDraft(sHiddenChild.ID).Text; !strings.Contains(got, "子会话评论") {
		t.Fatalf("隐藏子会话评论应写入原目标草稿：got=%q", got)
	}
	if strings.Contains(a.SnapshotSessionDraft(sOther.ID).Text, "子会话评论") {
		t.Fatalf("严禁把隐藏子会话评论写入或投递给父会话：parentDraft=%q", a.SnapshotSessionDraft(sOther.ID).Text)
	}

	drainUpdates(updates)
	mu.Lock()
	if len(executed) != 0 {
		t.Fatalf("恢复草稿/加载中/折回场景均不得直接发轮：executed=%v", executed)
	}
	mu.Unlock()
}

func TestAsyncComposerExpandChecksOriginPaneSessionDraftAndEmitsToastOnce(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.SessionID+":"+req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	ws := t.TempDir()
	cmdDir := filepath.Join(ws, ".plume", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "diffcheck.md"), []byte("展开后的 Diff 审查指令"), 0o644); err != nil {
		t.Fatal(err)
	}

	s1, err := st.CreateWithOptions(ctx, session.CreateOptions{CWD: ws, Title: "会话一", Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := st.CreateWithOptions(ctx, session.CreateOptions{CWD: ws, Title: "会话二", Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	v1 := &state.SessionView{Id: s1.ID}
	v2 := &state.SessionView{Id: s2.ID}
	a.Sessions = []session.Summary{s1, s2}
	a.Views[s1.ID] = v1
	a.Views[s2.ID] = v2
	a.CurrentID = s1.ID
	a.ActivePane().SessionID = s1.ID

	// 1. 异步展开期间切换会话：展开完成后放弃投递，不弹成功提示、不向新会话跨发。
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(s1.ID, "/diffcheck"); err != nil {
		t.Fatalf("异步 Diff 评论投递启动失败：%v", err)
	}
	if !a.ActivePane().EnsureComposer().Ac.Expanding {
		t.Fatal("斜杠命令应走异步展开路径并置 Expanding=true")
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatal("异步展开尚未确认受理前严禁提前弹成功提示")
	}
	a.CurrentID = s2.ID
	a.ActivePane().SessionID = s2.ID
	a.ActivePane().EnsureComposer().Input = "会话二新草稿"
	waitCond(t, updates, "等待切换会话后的异步展开回调收敛", func() bool {
		return !a.ActivePane().EnsureComposer().Ac.Expanding
	})
	if a.ActivePane().EnsureComposer().Input != "会话二新草稿" {
		t.Fatalf("切会话后不得误清会话二新草稿：got=%q", a.ActivePane().EnsureComposer().Input)
	}
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("切会话放弃后不得弹成功提示：toasts=%+v", a.PendingToasts)
	}

	// 2. 回到 s1 正常完成异步展开：确认受理后清稿并精确弹 1 次成功提示。
	a.CurrentID = s1.ID
	a.ActivePane().SessionID = s1.ID
	a.ActivePane().EnsureComposer().Input = ""
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(s1.ID, "/diffcheck"); err != nil {
		t.Fatalf("正常异步 Diff 评论投递失败：%v", err)
	}
	waitCond(t, updates, "等待异步展开并完成 s1 轮次", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 1 && v1.Cancel == nil && !a.ActivePane().EnsureComposer().Ac.Expanding
	})
	if got := hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success"); got != 1 {
		t.Fatalf("异步展开受理后应精确弹 1 次成功提示，got=%d toasts=%+v", got, a.PendingToasts)
	}
	mu.Lock()
	if len(executed) != 1 || !strings.Contains(executed[0], "展开后的 Diff 审查指令") {
		t.Fatalf("异步展开应仅在 s1 执行 1 次：executed=%v", executed)
	}
	mu.Unlock()

	// 3. 异步展开期间切换分屏来源窗格：释放原窗格 Expanding，绝不向副屏发送或弹虚假成功提示。
	a.EnsurePanes()
	originAc := &a.ActivePane().EnsureComposer().Ac
	sec, ok := a.Composer.Panes.OpenSecondary(s2.ID)
	if !ok || sec == nil {
		t.Fatal("应成功开启副分屏")
	}
	a.Composer.Panes.SetActive(a.PrimaryPane().ID)
	a.CurrentID = s1.ID
	a.PendingToasts = nil
	if err := tc.SendDiffCommentsToSession(s1.ID, "/diffcheck"); err != nil {
		t.Fatalf("分屏主窗发起异步展开失败：%v", err)
	}
	// 切焦至副分屏并把副分屏会话设为同 ID，专门验证来源窗格指针校验。
	sec.SessionID = s1.ID
	a.Composer.Panes.SetActive(sec.ID)
	waitCond(t, updates, "等待分屏切焦后的异步展开回调收敛", func() bool {
		return !originAc.Expanding
	})
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("来源窗格已切换，不得弹出虚假成功提示：toasts=%+v", a.PendingToasts)
	}

	// 4. 异步展开期间进入文件撤销锁：释放 Expanding，无虚假受理且无虚假成功提示。
	a.Composer.Panes.ClosePane(sec.ID)
	a.CurrentID = s1.ID
	a.ActivePane().SessionID = s1.ID
	a.ActivePane().EnsureComposer().Input = ""
	a.PendingToasts = nil
	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.SendDiffCommentsToSession(s1.ID, "/diffcheck"); err != nil {
		t.Fatalf("撤销锁期间异步展开启动异常：%v", err)
	}
	waitCond(t, updates, "等待撤销锁期异步展开收敛", func() bool {
		return !a.ActivePane().EnsureComposer().Ac.Expanding
	})
	releaseUndo()
	if hasToastWithTitle(a, locales.GitP8CommentsSentToast(1), "success") != 0 {
		t.Fatalf("异步展开遇撤销锁拒启不得弹成功提示：toasts=%+v", a.PendingToasts)
	}

	mu.Lock()
	if len(executed) != 1 {
		t.Fatalf("来源窗格切换与撤销锁拒启均不得新增执行次数：executed=%v", executed)
	}
	mu.Unlock()
}

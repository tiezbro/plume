package sessionctl

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/desktop/media"
	"plume/internal/app/state"
	"plume/internal/core/session"
)

func TestAsyncImageUpdatesSavedDraftAndLiveWindow(t *testing.T) {
	a := &state.App{CurrentID: "s1"}
	ctrl := New(a)
	popout := &state.SessionPopoutWindow{SessionID: "s1"}
	a.SessionWindows = map[string]*state.SessionPopoutWindow{"s1": popout}
	image := media.PreparePendingImagePlaceholder(a, "one.png", "one.png")
	a.Composer.Attachments = []state.PendingAttachment{image}
	popout.EnsurePane().Composer.Attachments = []state.PendingAttachment{image}
	ctrl.SaveCurrentDraft()
	ctrl.finishAsyncImageAttachment(a.PrimaryPane(), a.DraftTarget("s1"), media.AsyncImageResult{AttachmentID: image.Id, MediaPath: "ready.png"})
	if got := popout.Pane.Composer.Attachments[0]; got.Loading || got.MediaPath != "ready.png" {
		t.Errorf("独立窗仍持有占位符 %+v", got)
	}
	ctrl.RestoreDraft()
	if got := a.Composer.Attachments[0]; got.Loading || got.MediaPath != "ready.png" {
		t.Errorf("恢复后仍持有占位符 %+v", got)
	}
	late := media.PreparePendingImagePlaceholder(a, "late.png", "late.png")
	a.Composer.Attachments = []state.PendingAttachment{late}
	ctrl.SaveCurrentDraft()
	a.CurrentID = "s2"
	ctrl.RestoreDraft()
	a.Composer.Input = "新会话"
	ctrl.finishAsyncImageAttachment(a.PrimaryPane(), a.DraftTarget("s1"), media.AsyncImageResult{AttachmentID: late.Id, MediaPath: "late.png"})
	if len(a.Composer.Attachments) != 0 || a.Composer.Input != "新会话" {
		t.Fatal("晚到的图片覆盖了新会话输入")
	}
	a.CurrentID = "s1"
	ctrl.RestoreDraft()
	if got := a.Composer.Attachments[0]; got.Loading || got.MediaPath != "late.png" {
		t.Errorf("切回后未恢复晚到的图片 %+v", got)
	}
}

func TestDraftIsolationBySessionAndProject(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT: rt,
	}
	a.Composer.InitDefaults()
	ctrl := New(a)

	a.Prefs.SelectedProjectID = "proj-a"
	a.Composer.Input = "项目 A 草稿"
	ctrl.SaveCurrentDraft()

	a.Prefs.SelectedProjectID = "proj-b"
	ctrl.RestoreDraft()
	if a.Composer.Input != "" {
		t.Fatalf("切到项目 B 空白页不应串读项目 A 草稿，got=%q", a.Composer.Input)
	}
	a.Composer.Input = "项目 B 草稿"
	ctrl.SaveCurrentDraft()

	a.Prefs.SelectedProjectID = "proj-a"
	ctrl.RestoreDraft()
	if a.Composer.Input != "项目 A 草稿" {
		t.Fatalf("切回项目 A 应恢复原草稿，got=%q", a.Composer.Input)
	}
}

func TestApplyComposerDraftAppendsToSameSourceAsSnapshot(t *testing.T) {
	app := &state.App{CurrentID: "shared"}
	app.Composer.Input = "正在编辑"
	app.Composer.Quotes = []state.DraftQuote{{Id: "quote"}}
	window := &state.SessionPopoutWindow{SessionID: "shared"}
	app.SessionWindows = map[string]*state.SessionPopoutWindow{"shared": window}
	popout := window.EnsurePane().EnsureComposer()
	popout.Input = "旧副本"
	before := app.SnapshotSessionDraft("shared")
	New(app).ApplyComposerDraft("", "追加", true, nil)
	want := before.Text + "\n追加"
	if app.Composer.Input != want || popout.Input != want || app.SavedSessionDraft("shared").Text != want {
		t.Fatal("追加必须基于读取草稿的同一来源，且同步到两个窗口和快照")
	}
	if !state.DraftQuotesEqual(popout.Quotes, before.Quotes) || popout.PendingFocus || app.Composer.PendingFocus {
		t.Fatal("追加不得丢失引用或抢焦点")
	}
}

func TestFileDialogStaysWithOriginalProject(t *testing.T) {
	callbacks := make(chan func(), 1)
	runtime := state.NewRuntime(state.RuntimeOptions{Dispatch: func(callback func()) { callbacks <- callback }})
	t.Cleanup(func() { runtime.Close(time.Second, nil, nil) })
	app := &state.App{RT: runtime}
	folder := t.TempDir()
	app.Host.OpenFileDialog = func(mygo.OpenDialogOptions) ([]string, error) { return []string{folder}, nil }
	app.SelectDraftProject("source")
	target := app.DraftTarget("")
	New(app).AddAttachmentsFromDialog()
	app.SelectDraftProject("other")
	select {
	case apply := <-callbacks:
		apply()
	case <-time.After(3 * time.Second):
		t.Fatal("未收到选择附件的回调")
	}
	draft := app.SavedDraft(target)
	if len(draft.Attachments) != 1 || draft.Attachments[0].SourcePath != folder || len(app.Composer.Attachments) != 0 || app.Composer.PendingFocus {
		t.Fatal("文件选择回调不得把附件或焦点交给后来打开的项目")
	}
}

func TestAsyncImageFollowsProjectDraft(t *testing.T) {
	app := &state.App{}
	controller := New(app)
	app.SelectDraftProject("source")
	source := app.ActivePane()
	target := app.DraftTarget("")
	source.Composer.Attachments = []state.PendingAttachment{{Id: "first", Loading: true}, {Id: "second", Loading: true}}
	app.SelectDraftProject("other")
	app.Composer.Input = "另一个项目"
	controller.finishAsyncImageAttachment(source, target, media.AsyncImageResult{AttachmentID: "first", MediaPath: "image.png"})
	if app.Composer.Input != "另一个项目" || len(app.Composer.Attachments) != 0 {
		t.Fatal("后台完成的附件不得改写当前项目")
	}
	app.SelectDraftProject("source")
	if len(app.Composer.Attachments) != 2 || app.Composer.Attachments[0].Loading || app.Composer.Attachments[0].MediaPath != "image.png" {
		t.Fatal("切回原项目应恢复加载成功的附件")
	}
	controller.finishAsyncImageAttachment(source, target, media.AsyncImageResult{AttachmentID: "second", Err: errors.New("decode failed")})
	if len(app.Composer.Attachments) != 1 || len(app.SavedSessionDraft("").Attachments) != 1 {
		t.Fatal("加载失败只应移除对应占位，并同步快照")
	}
	app.Composer.Attachments = nil
	controller.SaveCurrentDraft()
	controller.finishAsyncImageAttachment(source, target, media.AsyncImageResult{AttachmentID: "second", MediaPath: "late.png"})
	if app.SavedSessionDraft("").HasContent() || len(app.Composer.Attachments) != 0 {
		t.Fatal("迟到回调不得重新创建已清空的草稿")
	}
}

func TestQuotesAddRemoveAndTruncate(t *testing.T) {
	a := &state.App{}
	ctrl := New(a)

	ctrl.AddQuote("   ", "user")
	if len(a.Composer.Quotes) != 0 {
		t.Fatalf("空白引用不应入列，got=%d", len(a.Composer.Quotes))
	}
	ctrl.AddQuote("hello world", "user")
	if len(a.Composer.Quotes) != 1 || a.Composer.Quotes[0].From != "user" || a.Composer.Quotes[0].Text != "hello world" {
		t.Fatalf("引用内容异常: %+v", a.Composer.Quotes)
	}
	id := a.Composer.Quotes[0].Id
	a.Composer.QuotePreviewID = id
	ctrl.RemoveQuote(id)
	if len(a.Composer.Quotes) != 0 || a.Composer.QuotePreviewID != "" {
		t.Fatalf("移除引用应清零列表与预览态，quotes=%d preview=%q", len(a.Composer.Quotes), a.Composer.QuotePreviewID)
	}
}

func TestDisposeSessionViewCancelsAndClearsQueue(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt}
	ctrl := New(a)

	canceled := false
	titleCanceled := false
	view := &state.SessionView{
		Id:             "s-1",
		Queue:          []session.QueueItem{{ID: "q-1", Text: "pending"}},
		PendingSendNow: &session.QueueItem{ID: "q-now"},
		Cancel:         func() { canceled = true },
		TitleCancel:    func() { titleCanceled = true },
	}
	ctrl.DisposeSessionView(view)
	if !view.Disposed || !canceled || !titleCanceled || len(view.Queue) != 0 || view.PendingSendNow != nil || view.Cancel != nil {
		t.Fatalf("DisposeSessionView 清理不完整: disposed=%v canceled=%v titleCanceled=%v queue=%d", view.Disposed, canceled, titleCanceled, len(view.Queue))
	}
}

func TestSanitizeFilename(t *testing.T) {
	if got := sanitizeFilename("a/b:c*d?e"); got != "a-b-c-de" {
		t.Fatalf("文件名清理不符预期: %q", got)
	}
	if got := sanitizeFilename("   "); got != "session" {
		t.Fatalf("空白文件名应回落 session，got=%q", got)
	}
}

func TestApplyLoadedSessionIgnoresDisposedView(t *testing.T) {
	a := &state.App{
		Views: map[string]*state.SessionView{},
	}
	a.AgentRuntime.Workflow.EnsureInit()
	ctrl := New(a)

	view := &state.SessionView{Id: "s-del", Loading: true, Disposed: true}
	a.Views["s-del"] = view
	ctrl.applyLoadedSession("s-del", view, 0, nil, nil, session.ContextRecord{
		PlanMode:            true,
		DismissedChoiceCard: "card-1",
	}, nil)

	if view.Loading {
		t.Fatal("applyLoadedSession 应清零 Loading")
	}
	if a.AgentRuntime.Workflow.PlanModeBySess["s-del"] {
		t.Fatal("已弃置视图迟到的异步加载结果不应复活 PlanModeBySess")
	}
	if a.AgentRuntime.Workflow.ChoiceDismissed["s-del"] != "" {
		t.Fatal("已弃置视图迟到的异步加载结果不应复活 ChoiceDismissed")
	}
}

func TestApplyLoadedSessionMergesConcurrentQueueAndRespectsPlanModeRev(t *testing.T) {
	a := &state.App{
		Views: map[string]*state.SessionView{},
	}
	a.AgentRuntime.Workflow.EnsureInit()
	ctrl := New(a)

	// 场景 1：加载期间侧聊向 Loading 视图追加了 q-live-2，且磁盘快照仅含 q-disk-1，加载完成后两项均保留。
	v1 := &state.SessionView{
		Id:      "s-merge-1",
		Loading: true,
		Queue: []session.QueueItem{
			{ID: "q-live-2", Origin: "child", Text: "加载期间新追加"},
		},
	}
	a.Views["s-merge-1"] = v1
	startRev := a.AgentRuntime.Workflow.PlanModeRev["s-merge-1"]
	// 模拟用户在加载完成前显式切换了 PlanMode（代数递增）。
	a.AgentRuntime.Workflow.PlanModeBySess["s-merge-1"] = true
	a.AgentRuntime.Workflow.PlanModeRev["s-merge-1"] = startRev + 1

	ctrl.applyLoadedSession("s-merge-1", v1, startRev, nil, []session.QueueItem{
		{ID: "q-disk-1", Origin: "user", Text: "磁盘已有"},
	}, session.ContextRecord{PlanMode: false}, nil)

	if len(v1.Queue) != 2 || v1.Queue[0].ID != "q-disk-1" || v1.Queue[1].ID != "q-live-2" {
		t.Fatalf("加载完成后应合并磁盘与并发追加队列项，got=%+v", v1.Queue)
	}
	if !a.AgentRuntime.Workflow.PlanModeBySess["s-merge-1"] {
		t.Fatal("加载期间用户新切换的 PlanMode 不应被旧磁盘快照覆盖")
	}

	// 场景 2：磁盘快照已包含 q-live-2 时不重复追加。
	v2 := &state.SessionView{
		Id:      "s-merge-2",
		Loading: true,
		Queue: []session.QueueItem{
			{ID: "q-live-2", Origin: "child", Text: "加载期间新追加"},
		},
	}
	a.Views["s-merge-2"] = v2
	ctrl.applyLoadedSession("s-merge-2", v2, 0, nil, []session.QueueItem{
		{ID: "q-disk-1", Origin: "user", Text: "磁盘已有"},
		{ID: "q-live-2", Origin: "child", Text: "加载期间新追加"},
	}, session.ContextRecord{PlanMode: true}, nil)

	if len(v2.Queue) != 2 || v2.Queue[0].ID != "q-disk-1" || v2.Queue[1].ID != "q-live-2" {
		t.Fatalf("磁盘已含同一 ID 队列项时不应产生重复项，got=%+v", v2.Queue)
	}
	if !a.AgentRuntime.Workflow.PlanModeBySess["s-merge-2"] {
		t.Fatal("未发生并发修改时应正常应用磁盘 PlanMode=true")
	}
}

func TestOpenSessionDraftIndicatorLifecycle(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: "s-1",
		Sessions: []session.Summary{
			{ID: "s-1", Title: "会话一", MessageCount: 1},
			{ID: "s-2", Title: "会话二", MessageCount: 1},
		},
		Views: map[string]*state.SessionView{
			"s-1": {Id: "s-1"},
			"s-2": {Id: "s-2"},
		},
	}
	a.Composer.InitDefaults()
	ctrl := New(a)

	// 在 s-1 输入未发送草稿并切走，应记录 s-1 有草稿且清空当前输入框。
	a.Composer.Input = "还没发出去的消息"
	ctrl.OpenSession("s-2")
	if a.CurrentID != "s-2" {
		t.Fatalf("OpenSession 应切换到 s-2，got=%q", a.CurrentID)
	}
	if !a.HasSessionDraft("s-1") {
		t.Fatal("输入草稿并切离 s-1 后，HasSessionDraft(s-1) 应为 true")
	}
	if a.HasSessionDraft("s-2") {
		t.Fatal("未输入内容的 s-2 不应报告存在草稿")
	}
	if a.Composer.Input != "" {
		t.Fatalf("切到无草稿的 s-2 后输入框应为空，got=%q", a.Composer.Input)
	}

	// 切回 s-1 恢复草稿，清空后再次切离 s-2，应清除 s-1 的草稿标记。
	ctrl.OpenSession("s-1")
	if a.Composer.Input != "还没发出去的消息" {
		t.Fatalf("切回 s-1 应恢复原草稿，got=%q", a.Composer.Input)
	}
	a.Composer.Input = ""
	ctrl.OpenSession("s-2")
	if a.HasSessionDraft("s-1") {
		t.Fatal("清空草稿并切离 s-1 后，HasSessionDraft(s-1) 应变为 false")
	}
}

// session_collections_test.go 覆盖 U01（会话摘要集合操作、嵌套指针隔离与修订号）及 U02（视图登记、冲突拦截、按指针摘除与草稿空 ID 隔离）。
package state

import (
	"slices"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/session"
)

func TestSessionSummaryCollectionsAndRevision(t *testing.T) {
	// 1. nil App 零恐慌安全。
	var nilApp *App
	nilApp.ReplaceSessionList([]session.Summary{{ID: "s1"}})
	if nilApp.InsertSessionSummary(session.Summary{ID: "s1"}, 0) {
		t.Fatal("nil App InsertSessionSummary 应返回 false")
	}
	if nilApp.PatchSessionSummary("s1", func(s *session.Summary) { s.Title = "x" }) {
		t.Fatal("nil App PatchSessionSummary 应返回 false")
	}
	nilApp.RemoveSessionSummaries(map[string]bool{"s1": true})
	if nilApp.SessionListRevision() != 0 {
		t.Fatalf("nil App 修订号应为 0，got=%d", nilApp.SessionListRevision())
	}
	if _, ok := nilApp.FindSession("s1"); ok {
		t.Fatal("nil App FindSession 应返回 false")
	}

	a := &App{}
	if a.SessionListRevision() != 0 {
		t.Fatalf("初始修订号应为 0，got=%d", a.SessionListRevision())
	}

	// 2. ReplaceSessionList：接管独占切片、保留顺序、推进修订号；空结果清空列表并推进修订号。
	initial := []session.Summary{
		{ID: "s2", Title: "第二", UpdatedAt: 200},
		{ID: "s1", Title: "第一", UpdatedAt: 100},
	}
	a.ReplaceSessionList(initial)
	if a.SessionListRevision() != 1 || len(a.Sessions) != 2 || a.Sessions[0].ID != "s2" || a.Sessions[1].ID != "s1" {
		t.Fatalf("ReplaceSessionList 接管结果异常：rev=%d sessions=%+v", a.SessionListRevision(), a.Sessions)
	}
	a.ReplaceSessionList([]session.Summary{})
	if a.SessionListRevision() != 2 || len(a.Sessions) != 0 {
		t.Fatalf("空切片 ReplaceSessionList 应清空列表并递增修订号：rev=%d len=%d", a.SessionListRevision(), len(a.Sessions))
	}
	a.ReplaceSessionList(nil)
	if a.SessionListRevision() != 3 || len(a.Sessions) != 0 {
		t.Fatalf("nil ReplaceSessionList 应保持清空并递增修订号：rev=%d len=%d", a.SessionListRevision(), len(a.Sessions))
	}

	// 3. InsertSessionSummary：首/中/尾插入、重复 ID、空/空白 ID、越界下标与输入指针隔离。
	inStop := &session.TurnStop{Reason: session.StopReasonError, Error: "initial-err"}
	inSpawn := &session.SpawnedFromInfo{SessionID: "parent-0", Name: "worker-1", ReportBack: true}
	if !a.InsertSessionSummary(session.Summary{
		ID:              "s-mid",
		Title:           "中位",
		Stop:            inStop,
		SpawnedFromMeta: inSpawn,
	}, 0) {
		t.Fatal("空列表 index=0 插入应成功")
	}
	inStop.Error = "mutated-outside"
	inSpawn.Name = "mutated-name"
	if got, ok := a.FindSession("s-mid"); !ok || got.Stop == nil || got.Stop.Error != "initial-err" || got.SpawnedFromMeta == nil || got.SpawnedFromMeta.Name != "worker-1" {
		t.Fatalf("InsertSessionSummary 必须隔离外部嵌套指针：got=%+v ok=%v", got, ok)
	}
	if !a.InsertSessionSummary(session.Summary{ID: "s-head", Title: "首位"}, 0) {
		t.Fatal("首位插入应成功")
	}
	if !a.InsertSessionSummary(session.Summary{ID: "s-tail", Title: "末尾"}, len(a.Sessions)) {
		t.Fatal("末尾插入应成功")
	}
	if !a.InsertSessionSummary(session.Summary{ID: "s-between", Title: "插中"}, 1) {
		t.Fatal("中间位置插入应成功")
	}
	wantOrder := []string{"s-head", "s-between", "s-mid", "s-tail"}
	gotOrder := make([]string, len(a.Sessions))
	for i, s := range a.Sessions {
		gotOrder[i] = s.ID
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("插入顺序异常：got=%v want=%v", gotOrder, wantOrder)
	}
	revAfterInsert := a.SessionListRevision()
	if revAfterInsert != 7 {
		t.Fatalf("4 次有效插入后修订号应为 7，got=%d", revAfterInsert)
	}

	// 拒绝空白 ID、越界下标、重复 ID，且不改动列表与修订号。
	for _, bad := range []struct {
		sum session.Summary
		idx int
	}{
		{sum: session.Summary{ID: ""}, idx: 0},
		{sum: session.Summary{ID: "   \t"}, idx: 0},
		{sum: session.Summary{ID: "s-neg"}, idx: -1},
		{sum: session.Summary{ID: "s-oob"}, idx: len(a.Sessions) + 1},
		{sum: session.Summary{ID: "s-mid", Title: "企图覆盖旧行"}, idx: 0},
	} {
		if a.InsertSessionSummary(bad.sum, bad.idx) {
			t.Fatalf("非法或重复插入应返回 false：sum=%+v idx=%d", bad.sum, bad.idx)
		}
	}
	if a.SessionListRevision() != revAfterInsert {
		t.Fatalf("被拒插入不得推进修订号：got=%d want=%d", a.SessionListRevision(), revAfterInsert)
	}
	if got, ok := a.FindSession("s-mid"); !ok || got.Title != "中位" || a.Sessions[2].ID != "s-mid" {
		t.Fatalf("重复 ID 必须保留原有行内容与顺序：got=%+v sessions=%+v", got, a.Sessions)
	}

	// 4. PatchSessionSummary：缺行/空 ID/nil 回调/改 ID 均拒且不推进修订号，嵌套指针双向完全隔离。
	if a.PatchSessionSummary("", func(s *session.Summary) { s.Pinned = true }) {
		t.Fatal("空 ID 补丁应返回 false")
	}
	if a.PatchSessionSummary("   ", func(s *session.Summary) { s.Pinned = true }) {
		t.Fatal("空白 ID 补丁应返回 false")
	}
	if a.PatchSessionSummary("s-missing", func(s *session.Summary) { s.Pinned = true }) {
		t.Fatal("缺失目标补丁应返回 false")
	}
	if a.PatchSessionSummary("s-mid", nil) {
		t.Fatal("nil 回调补丁应返回 false")
	}
	// 回调篡改 ID 时，即使同时改动了副本及嵌套指针字段，也必须整笔拒绝且不污染原行。
	if a.PatchSessionSummary("s-mid", func(s *session.Summary) {
		s.ID = "hijacked"
		s.Title = "污染标题"
		s.Stop.Error = "mutated-on-reject"
		s.SpawnedFromMeta.Name = "mutated-on-reject"
	}) {
		t.Fatal("篡改 ID 的补丁必须被拒绝")
	}
	if a.SessionListRevision() != revAfterInsert {
		t.Fatalf("被拒补丁不得推进修订号：got=%d want=%d", a.SessionListRevision(), revAfterInsert)
	}
	if got, ok := a.FindSession("s-mid"); !ok || got.Title != "中位" || got.Stop.Error != "initial-err" || got.SpawnedFromMeta.Name != "worker-1" {
		t.Fatalf("被拒补丁不得污染原行或嵌套指针：got=%+v", got)
	}

	// 合法补丁：保留内部传入指针并在返回后继续改写、以及写入外部指针后继续改写，均不得穿透到 App.Sessions。
	var leakedStop *session.TurnStop
	var leakedSpawn *session.SpawnedFromInfo
	extStop := &session.TurnStop{Reason: session.StopReasonAborted, Error: "clean-stop"}
	if !a.PatchSessionSummary("s-mid", func(s *session.Summary) {
		leakedStop = s.Stop
		leakedSpawn = s.SpawnedFromMeta
		s.Title = "已补丁标题"
		s.Pinned = true
		s.Stop = extStop
		s.SpawnedFromMeta.CallIn = "call-in-1"
	}) {
		t.Fatal("合法补丁应返回 true")
	}
	if a.SessionListRevision() != revAfterInsert+1 {
		t.Fatalf("有效补丁应递增修订号：got=%d want=%d", a.SessionListRevision(), revAfterInsert+1)
	}
	leakedStop.Error = "post-return-leak"
	leakedSpawn.CallIn = "post-return-leak"
	extStop.Error = "ext-post-return-leak"
	gotPatched, ok := a.FindSession("s-mid")
	if !ok || gotPatched.Title != "已补丁标题" || !gotPatched.Pinned ||
		gotPatched.Stop == nil || gotPatched.Stop.Error != "clean-stop" ||
		gotPatched.SpawnedFromMeta == nil || gotPatched.SpawnedFromMeta.CallIn != "call-in-1" {
		t.Fatalf("PatchSessionSummary 嵌套指针隔离失效：got=%+v", gotPatched)
	}
	// FindSession 返回值拷贝，不泄露切片元素地址。
	gotPatched.Title = "caller-local-edit"
	if check, ok := a.FindSession("s-mid"); !ok || check.Title != "已补丁标题" {
		t.Fatalf("修改 FindSession 返回副本不得影响内部列表：got=%+v", check)
	}
	if _, ok := a.FindSession(""); ok {
		t.Fatal("FindSession 空 ID 不得命中")
	}

	// 5. RemoveSessionSummaries：空/nil/无命中/false 键均不推进修订号；稳定过滤、清零尾部引用并推进一次修订号。
	revBeforeRemove := a.SessionListRevision()
	a.RemoveSessionSummaries(nil)
	a.RemoveSessionSummaries(map[string]bool{})
	a.RemoveSessionSummaries(map[string]bool{"not-exist": true, "s-head": false})
	if a.SessionListRevision() != revBeforeRemove || len(a.Sessions) != 4 {
		t.Fatalf("无效删除不得改动列表或修订号：rev=%d len=%d", a.SessionListRevision(), len(a.Sessions))
	}

	backing := a.Sessions[:cap(a.Sessions)]
	a.RemoveSessionSummaries(map[string]bool{"s-between": true, "s-mid": true, "s-tail": false, "ghost": true})
	if a.SessionListRevision() != revBeforeRemove+1 {
		t.Fatalf("实际删除应推进一次修订号：got=%d want=%d", a.SessionListRevision(), revBeforeRemove+1)
	}
	if len(a.Sessions) != 2 || a.Sessions[0].ID != "s-head" || a.Sessions[1].ID != "s-tail" {
		t.Fatalf("稳定过滤后剩余行与顺序异常：%+v", a.Sessions)
	}
	// 验证被缩容尾部元素已清零，无残余字符串或嵌套指针引用。
	for i := 2; i < 4; i++ {
		if backing[i].ID != "" || backing[i].Stop != nil || backing[i].SpawnedFromMeta != nil {
			t.Fatalf("尾部槽位 [%d] 未清零导致引用泄漏：%+v", i, backing[i])
		}
	}
	// 重复删除同一集合必须安全且不再推进修订号。
	revAfterRemove := a.SessionListRevision()
	a.RemoveSessionSummaries(map[string]bool{"s-between": true, "s-mid": true})
	if a.SessionListRevision() != revAfterRemove {
		t.Fatalf("重复删除不得再次推进修订号：got=%d want=%d", a.SessionListRevision(), revAfterRemove)
	}
}

func TestSessionViewOwnershipAndDraftIsolation(t *testing.T) {
	// 1. nil App 与无头 nil map 场景。
	var nilApp *App
	if v, created := nilApp.EnsureSessionView("s1"); v != nil || created {
		t.Fatalf("nil App EnsureSessionView 应返回 (nil, false)，got=(%v, %v)", v, created)
	}
	if nilApp.AttachSessionView("s1", &SessionView{}) {
		t.Fatal("nil App AttachSessionView 应返回 false")
	}
	if nilApp.DetachSessionView("s1", &SessionView{}) {
		t.Fatal("nil App DetachSessionView 应返回 false")
	}

	a := &App{Draft: &SessionView{}} // 刻意保持 a.Views == nil 验证无头按需建 map
	if a.DetachSessionView("s1", &SessionView{Id: "s1"}) {
		t.Fatal("nil Views map 上 DetachSessionView 应返回 false")
	}

	// 2. 草稿空 ID 与空白 ID 隔离：绝不登记进 Views、不分配 Views map、不污染 Draft 与项目草稿槽。
	a.SelectDraftProject("proj-a")
	a.SaveSessionDraft("", SessionDraft{Text: "项目 A 空白草稿"})
	for _, blank := range []string{"", "   ", "\t\n"} {
		if v, created := a.EnsureSessionView(blank); v != nil || created {
			t.Fatalf("EnsureSessionView(%q) 必须返回 (nil, false)，got=(%v, %v)", blank, v, created)
		}
		if a.AttachSessionView(blank, a.Draft) {
			t.Fatalf("AttachSessionView(%q, a.Draft) 必须拒绝", blank)
		}
		if a.DetachSessionView(blank, a.Draft) {
			t.Fatalf("DetachSessionView(%q, a.Draft) 必须拒绝", blank)
		}
	}
	if a.Views != nil {
		t.Fatalf("空白 ID 拒绝路径不应提前分配 Views map：got=%v", a.Views)
	}
	if a.CurrentView() != a.Draft || a.Draft.Id != "" || a.SavedSessionDraft("").Text != "项目 A 空白草稿" {
		t.Fatalf("空白 ID 操作不得污染 Draft 或项目草稿：cur=%v draftId=%q saved=%+v", a.CurrentView(), a.Draft.Id, a.SavedSessionDraft(""))
	}

	// 3. EnsureSessionView 新建默认值与存活复用（保留运行态与局部字段）。
	v1, created := a.EnsureSessionView("s1")
	if !created || v1 == nil {
		t.Fatalf("首次 EnsureSessionView 应新建并返回 true：v=%v created=%v", v1, created)
	}
	if v1.Id != "s1" || v1.GroupExpanded == nil || v1.QnavHovered != -1 || a.Views["s1"] != v1 {
		t.Fatalf("新建 SessionView 默认字段不符：%+v", v1)
	}
	v1.Loading = true
	v1.PermOverride = agent.PermissionFull
	v1.Queue = []session.QueueItem{{ID: "q1", Text: "queued"}}
	reused, created2 := a.EnsureSessionView("s1")
	if created2 || reused != v1 || !reused.Loading || reused.PermOverride != agent.PermissionFull || len(reused.Queue) != 1 {
		t.Fatalf("EnsureSessionView 命中活实例必须原样复用：reused=%v created=%v", reused, created2)
	}

	// 4. AttachSessionView 契约：同指针幂等、异指针冲突零改动、ID 不匹配/nil/已释放拒绝、草稿转正绑定 Id。
	if !a.AttachSessionView("s1", v1) {
		t.Fatal("同 ID 同指针 AttachSessionView 应幂等返回 true")
	}
	conflictView := &SessionView{}
	if a.AttachSessionView("s1", conflictView) {
		t.Fatal("同 ID 异指针 AttachSessionView 必须拒绝替换")
	}
	if a.Views["s1"] != v1 || conflictView.Id != "" {
		t.Fatalf("冲突拒绝时原视图与传入视图均不得改动：stored=%v incomingId=%q", a.Views["s1"], conflictView.Id)
	}
	if a.AttachSessionView("s2", nil) {
		t.Fatal("nil 视图必须拒绝")
	}
	if a.AttachSessionView("s2", &SessionView{Id: "s-other"}) {
		t.Fatal("非空 view.Id 与目标 ID 不一致必须拒绝")
	}
	if a.AttachSessionView("s2", &SessionView{Disposed: true}) {
		t.Fatal("已释放视图必须拒绝登记")
	}
	draftPromote := &SessionView{GroupExpanded: map[string]bool{"g1": true}}
	if !a.AttachSessionView("s2", draftPromote) || draftPromote.Id != "s2" || a.Views["s2"] != draftPromote {
		t.Fatalf("草稿转正 AttachSessionView 应绑定 Id 并登记：view=%+v stored=%v", draftPromote, a.Views["s2"])
	}

	// 5. 已释放实例拒绝复用：EnsureSessionView 返回 (nil, false) 且不替换现有槽位。
	v1.Disposed = true
	if got, created := a.EnsureSessionView("s1"); got != nil || created {
		t.Fatalf("命中已释放实例必须拒绝复用：got=%v created=%v", got, created)
	}
	if a.Views["s1"] != v1 {
		t.Fatal("EnsureSessionView 拒绝已释放实例时不得擅自覆盖映射项")
	}
	if a.AttachSessionView("s1", v1) {
		t.Fatal("已释放视图即使同指针也不得重新 Attach")
	}

	// 6. DetachSessionView：按 ID 与指针双重核对；过期/错指针/nil/重复摘除返回 false。
	if a.DetachSessionView("s1", nil) {
		t.Fatal("nil expected 必须返回 false")
	}
	if a.DetachSessionView("s1", &SessionView{Id: "s1"}) {
		t.Fatal("不同指针 DetachSessionView 不得摘除当前实例")
	}
	if a.Views["s1"] != v1 {
		t.Fatal("错指针摘除失败后原映射必须保持不变")
	}
	if !a.DetachSessionView("s1", v1) {
		t.Fatal("匹配指针 DetachSessionView 应返回 true")
	}
	if _, exists := a.Views["s1"]; exists {
		t.Fatal("摘除后 s1 应从 Views 移除")
	}
	if a.DetachSessionView("s1", v1) {
		t.Fatal("重复摘除同一指针应返回 false")
	}

	// 摘除后可重新创建新实例，且旧指针不能误删新实例。
	v1Next, createdNext := a.EnsureSessionView("s1")
	if !createdNext || v1Next == nil || v1Next == v1 {
		t.Fatalf("摘除旧实例后应可新建独立实例：v=%v created=%v", v1Next, createdNext)
	}
	if a.DetachSessionView("s1", v1) {
		t.Fatal("过期旧指针不得误摘新登记实例")
	}
	if a.Views["s1"] != v1Next {
		t.Fatal("过期摘除失败后新实例应保持完整")
	}

	// 7. DiscardNewSessionView：空指针安全、nil App 仍置 Disposed、同 ID 替换保护与重复处置幂等。
	a.DiscardNewSessionView("s1", nil)
	nilApp.DiscardNewSessionView("s1", nil)
	if a.Views["s1"] != v1Next || v1Next.Disposed {
		t.Fatal("nil view 的 DiscardNewSessionView 不得影响现有活视图")
	}
	nilAppOrphan := &SessionView{Id: "s-nil-app"}
	nilApp.DiscardNewSessionView("s-nil-app", nilAppOrphan)
	if !nilAppOrphan.Disposed {
		t.Fatal("nil App 的 DiscardNewSessionView 仍须先置位 view.Disposed")
	}

	vDiscard, createdDiscard := a.EnsureSessionView("s-discard")
	if !createdDiscard || vDiscard == nil {
		t.Fatalf("EnsureSessionView(s-discard) 应新建视图：v=%v created=%v", vDiscard, createdDiscard)
	}
	a.DiscardNewSessionView("s-discard", vDiscard)
	if !vDiscard.Disposed || a.Views["s-discard"] != nil {
		t.Fatalf("DiscardNewSessionView 应置位 Disposed 并摘除登记项：disposed=%v stored=%v", vDiscard.Disposed, a.Views["s-discard"])
	}
	// 重复处置幂等，且同 ID 被新实例替换后旧指针处置仅置位旧实例、绝不误摘新实例。
	a.DiscardNewSessionView("s-discard", vDiscard)
	vSwapOld, _ := a.EnsureSessionView("s-swap")
	if !a.DetachSessionView("s-swap", vSwapOld) {
		t.Fatal("DetachSessionView(s-swap, vSwapOld) 应成功")
	}
	vSwapNew, createdSwapNew := a.EnsureSessionView("s-swap")
	if !createdSwapNew || vSwapNew == nil || vSwapNew == vSwapOld {
		t.Fatalf("应建立独立的新替换视图：v=%v created=%v", vSwapNew, createdSwapNew)
	}
	a.DiscardNewSessionView("s-swap", vSwapOld)
	if !vSwapOld.Disposed {
		t.Fatal("已被替换的旧实例经 DiscardNewSessionView 后仍应标记为 Disposed")
	}
	if a.Views["s-swap"] != vSwapNew || vSwapNew.Disposed {
		t.Fatalf("旧指针 DiscardNewSessionView 不得误摘或处置新替换实例：stored=%v newDisposed=%v", a.Views["s-swap"], vSwapNew.Disposed)
	}
}

func TestDraftViewOwnership(t *testing.T) {
	a := &App{}
	first := a.CreateDraftView()
	if first == nil || first.GroupExpanded == nil || first.QnavHovered != -1 || a.CreateDraftView() != nil || a.Draft != first {
		t.Fatal("新草稿覆盖了已有视图或缺失默认状态")
	}
	var replacement *SessionView
	if !a.DiscardDraftView(func(old *SessionView) {
		if old != first || a.Draft != nil {
			t.Fatal("必须先摘除再执行释放回调")
		}
		replacement = a.CreateDraftView()
	}) {
		t.Fatal("草稿未释放")
	}
	if replacement == nil || a.DetachDraftView(first) || a.Draft != replacement {
		t.Fatal("过期回调清掉了新草稿")
	}
	if !a.DetachDraftView(replacement) || a.Draft != nil || a.DetachDraftView(replacement) {
		t.Fatal("同一草稿只能摘除一次")
	}
}

func TestSessionHistoryTransitions(t *testing.T) {
	a := &App{Sessions: []session.Summary{{ID: "first"}, {ID: "closing"}, {ID: "last"}}}
	a.PushHistory("")
	a.PushHistory("first")
	a.PushHistory("gone")
	a.PushHistory("closing")
	a.PushHistory("last")
	a.SessionList.PendingDeletes = map[string]bool{"closing": true}
	if a.CanStepHistory(0) || a.CanStepHistory(1) || !a.CanStepHistory(-1) || a.HistoryIdx != 4 {
		t.Fatal("导航可用性检查移动了游标或边界错误")
	}
	if target, ok := a.StepHistory(-1); !ok || target != "first" || a.HistoryIdx != 1 {
		t.Fatal("后退应跳过缺失及正在删除的会话")
	}
	if target, ok := a.StepHistory(1); !ok || target != "last" {
		t.Fatal("前进应跳过相同的不可达会话")
	}
	a.StepHistory(-1)
	a.PushHistory("")
	a.ReplaceCurrentHistory("first", "wrong")
	if !slices.Equal(a.History, []string{"", "first", ""}) || a.HistoryIdx != 2 {
		t.Fatalf("另开分支或过期替换结果错误：%v", a.History)
	}
	a.ReplaceCurrentHistory("", "last")
	a.PushHistory("first")
	a.RemoveHistorySessions(map[string]bool{"last": true})
	if !slices.Equal(a.History, []string{"", "first"}) || a.HistoryIdx != 1 {
		t.Fatalf("删除后未合并相邻项：%v", a.History)
	}
	if id, ok := a.StepHistory(-1); !ok || id != "" {
		t.Fatal("空白页应可导航")
	}
	a.RemoveHistorySessions(map[string]bool{"first": true})
	if len(a.History) != 1 || a.HistoryIdx != 0 || a.CanStepHistory(-1) {
		t.Fatal("空白页游标异常")
	}
}

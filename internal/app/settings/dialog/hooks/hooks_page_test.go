// hooks_page_test.go 无头测试「设置 › 钩子」页面：仅渲染已配置事件分组、作用域切换与待审核指纹提示、
// 信任/拒绝审核、新建项目钩子自动调用 SaveProjectHooks(..., true) 自动信任、FocusBind Esc 真失焦与删除二次确认。
package hooks

import (
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
	"plume/internal/ui/tokens/theme"
)

func TestHooksPageProjectPendingTrustApproveReject(t *testing.T) {
	dataDir := t.TempDir()
	projRoot := t.TempDir()
	store := corehooks.NewStore(dataDir)

	// 在项目 .plume/config.json 写入 1 条未审核项目钩子（autoApprove=false）。
	seed := corehooks.HookSet{
		Events: map[corehooks.Event][]corehooks.MatcherGroup{
			corehooks.EventPreToolUse: {
				{
					Matcher: "bash",
					Hooks: []corehooks.HookDefinition{
						{
							Name:           "Audit Bash",
							Mode:           corehooks.ModeProcess,
							Command:        "/usr/bin/env",
							Args:           []string{"echo", "audit"},
							TimeoutSeconds: 30,
							Async:          true,
						},
					},
				},
			},
		},
	}
	if err := store.SaveProjectHooks(projRoot, seed, false); err != nil {
		t.Fatalf("写入种子项目钩子失败：%v", err)
	}
	fp := corehooks.Fingerprint(corehooks.EventPreToolUse, "bash", seed.Events[corehooks.EventPreToolUse][0].Hooks[0])

	st := NewState()
	st.SelectProject("p1")
	host := Host{
		Store:   store,
		Reduced: true,
		Projects: []ProjectChoice{
			{ID: "p1", Name: "Demo Repo", RootPath: projRoot},
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildPage(st, host)
		BuildOverlays(st, host)
	}, 900, 960)

	tester.Frame()

	// 1. 验证仅渲染已配置的事件分组，不展示未配置事件、引擎边界横幅、运行记录按钮或筛选切换按钮。
	if _, ok := tester.Find(string(corehooks.EventPreToolUse)); !ok {
		t.Fatalf("缺少已配置的事件分组 %q，texts=%v", corehooks.EventPreToolUse, tester.Texts())
	}
	for _, ev := range corehooks.AllEvents {
		if ev == corehooks.EventPreToolUse {
			continue
		}
		if _, ok := tester.Find(string(ev)); ok {
			t.Fatalf("未配置的事件分组 %q 不应渲染，texts=%v", ev, tester.Texts())
		}
	}
	for _, removed := range []string{"内置引擎与外部引擎的钩子物理边界", "查看运行记录", "仅看已配置", "显示全部 9 个事件", "暂未配置钩子"} {
		if tester.HasText(removed) {
			t.Fatalf("已删除元素 %q 不应继续渲染，texts=%v", removed, tester.Texts())
		}
	}
	if _, ok := tester.Find("当前项目有 1 条待审核钩子指纹"); !ok {
		t.Fatalf("应展示待审核指纹计数提示条，texts=%v", tester.Texts())
	}
	for _, expected := range []string{"Audit Bash", "bash", "进程", "30s", "后台异步", "待审核"} {
		if _, ok := tester.Find(expected); !ok {
			t.Fatalf("钩子行缺少预期徽标/文本 %q，texts=%v", expected, tester.Texts())
		}
	}

	// 2. 点击「信任」按钮 -> 校验 TrustApproved 与提示条消失。
	if err := tester.Click("信任"); err != nil {
		t.Fatalf("点击信任按钮失败：%v", err)
	}
	tester.Frame()
	if got, err := store.TrustStatusOf(projRoot, fp); err != nil || got != corehooks.TrustApproved {
		t.Fatalf("点击信任后指纹应为 TrustApproved：got=%q err=%v", got, err)
	}
	if _, ok := tester.Find("已信任"); !ok {
		t.Fatalf("信任后应显示「已信任」徽标，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("当前项目有 1 条待审核钩子指纹"); ok {
		t.Fatal("全部审核后待审核指纹提示条应消失")
	}

	// 3. 点击「拒绝」按钮 -> 校验 TrustRejected。
	if err := tester.Click("拒绝"); err != nil {
		t.Fatalf("点击拒绝按钮失败：%v", err)
	}
	tester.Frame()
	if got, err := store.TrustStatusOf(projRoot, fp); err != nil || got != corehooks.TrustRejected {
		t.Fatalf("点击拒绝后指纹应为 TrustRejected：got=%q err=%v", got, err)
	}
	if _, ok := tester.Find("已拒绝"); !ok {
		t.Fatalf("拒绝后应显示「已拒绝」徽标，texts=%v", tester.Texts())
	}
	assertNoReactiveIssues(t, tester)
}

func TestHooksEditorProjectAutoTrustFocusBindAndDeleteConfirm(t *testing.T) {
	dataDir := t.TempDir()
	projRoot := t.TempDir()
	store := corehooks.NewStore(dataDir)

	changedCalls := 0
	st := NewState()
	st.SelectProject("p1")
	host := Host{
		Store:   store,
		Reduced: true,
		Projects: []ProjectChoice{
			{ID: "p1", Name: "Plume Repo", RootPath: projRoot},
		},
		OnChanged: func() {
			changedCalls++
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	cmdFocused := func() bool {
		return st.Editor.CommandHandle.Valid() && ui.Untrack(st.Editor.CommandHandle.Focused)
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildPage(st, host)
		BuildOverlays(st, host)
	}, 900, 960)

	tester.Frame()

	// 空态下仅展示空态卡片，不渲染任何未配置事件分组。
	if !tester.HasText("该项目还没有配置钩子") {
		t.Fatalf("空态应展示项目空态卡片，texts=%v", tester.Texts())
	}
	for _, ev := range corehooks.AllEvents {
		if _, ok := tester.Find(string(ev)); ok {
			t.Fatalf("空态下不应渲染未配置事件分组 %q，texts=%v", ev, tester.Texts())
		}
	}

	// 1. 打开新建钩子弹窗 -> 命令输入框经 FocusBind 自动获焦 -> 按 Esc 先退出输入框焦点而不关窗。
	st.Editor.OpenCreate(corehooks.EventPostToolUse)
	st.Notify()
	tester.Frame()
	if !cmdFocused() {
		t.Fatal("打开新建钩子弹窗后命令输入框应经 FocusBind 自动聚焦")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !st.Editor.Open || st.Editor.FocusField != "dialog" || cmdFocused() {
		t.Fatalf("输入框聚焦时按 Esc 应真失焦且保留弹窗：open=%v focus=%q cmdFocused=%v",
			st.Editor.Open, st.Editor.FocusField, cmdFocused())
	}

	// 2. 填写进程模式钩子并点击保存 -> 断言落盘 .plume/config.json 且自动信任！
	st.Editor.Name = "Format Go"
	st.Editor.Matcher = "write_file"
	st.Editor.Mode = corehooks.ModeProcess
	st.Editor.Command = "gofmt"
	st.Editor.ArgsText = `-s -w "internal/app"`
	st.Editor.TimeoutText = "45"
	st.Editor.Async = false
	st.Notify()
	tester.Frame()

	if err := tester.Click("保存"); err != nil {
		t.Fatalf("点击保存钩子失败：%v", err)
	}
	tester.Frame()
	if st.Editor.Open {
		t.Fatalf("保存成功后应关闭弹窗，err=%q", st.Editor.Error)
	}
	if changedCalls == 0 {
		t.Fatal("保存成功后应触发 OnChanged 回调")
	}

	// 核对磁盘 .plume/config.json 与自动信任状态。
	if _, err := os.Stat(filepath.Join(projRoot, ".plume", "config.json")); err != nil {
		t.Fatalf("项目钩子应落盘 .plume/config.json：%v", err)
	}
	insp := store.InspectWorkspace(projRoot)
	if len(insp.Pending) != 0 || len(insp.Trusted) != 1 {
		t.Fatalf("项目作用域通过设置页保存必须自动信任：trusted=%d pending=%d rejected=%d",
			len(insp.Trusted), len(insp.Pending), len(insp.Rejected))
	}
	gotDef := insp.Trusted[0].Definition
	if gotDef.Name != "Format Go" || gotDef.EffectiveMode() != corehooks.ModeProcess ||
		len(gotDef.Args) != 3 || gotDef.Args[2] != "internal/app" || gotDef.TimeoutSeconds != 45 {
		t.Fatalf("保存后的钩子定义不符合预期：%+v", gotDef)
	}

	// 3. 删除钩子二次确认：取消不删，确认后真正删除。
	if err := tester.Click("删除 Format Go"); err != nil {
		t.Fatalf("点击删除钩子图标按钮失败：%v", err)
	}
	tester.Frame()
	if st.DeleteTarget == nil {
		t.Fatal("点击删除图标应打开二次确认弹窗")
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("点击取消删除失败：%v", err)
	}
	tester.Frame()
	if st.DeleteTarget != nil {
		t.Fatal("点击取消应关闭确认弹窗")
	}
	if inspAfterCancel := store.InspectWorkspace(projRoot); len(inspAfterCancel.Trusted) != 1 {
		t.Fatalf("取消删除不应移除钩子，got=%d", len(inspAfterCancel.Trusted))
	}

	if err := tester.Click("删除 Format Go"); err != nil {
		t.Fatalf("再次点击删除图标失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("点击确认删除按钮失败：%v", err)
	}
	tester.Frame()
	if inspAfterDel := store.InspectWorkspace(projRoot); len(inspAfterDel.Trusted) != 0 || len(inspAfterDel.Pending) != 0 {
		t.Fatalf("确认删除后项目钩子应为空：trusted=%d pending=%d", len(inspAfterDel.Trusted), len(inspAfterDel.Pending))
	}
	if _, ok := tester.Find(string(corehooks.EventPostToolUse)); ok {
		t.Fatalf("删除全部钩子后不应残留空的 %q 分组，texts=%v", corehooks.EventPostToolUse, tester.Texts())
	}
	if !tester.HasText("该项目还没有配置钩子") {
		t.Fatalf("删除全部钩子后应恢复项目空态卡片，texts=%v", tester.Texts())
	}

	// 4. 验证 BlockEscape 拆分：输入框聚焦时点击暗幕可直接关闭，Saving=true 时仍阻止。
	st.Editor.OpenCreate(corehooks.EventPreToolUse)
	st.Notify()
	tester.Frame()
	if !st.Editor.Open || !cmdFocused() {
		t.Fatal("打开钩子编辑弹窗后命令输入框应获焦")
	}
	st.Editor.Saving = true
	st.Notify()
	tester.Frame()
	tester.Press(ui.Point{X: 8, Y: 8}, 0)
	tester.Frame()
	tester.Release(ui.Point{X: 8, Y: 8})
	tester.Frame()
	if !st.Editor.Open {
		t.Fatal("Saving=true 时点击暗幕不应关闭钩子编辑弹窗")
	}
	st.Editor.Saving = false
	st.Notify()
	tester.Frame()
	tester.Press(ui.Point{X: 8, Y: 8}, 0)
	tester.Frame()
	tester.Release(ui.Point{X: 8, Y: 8})
	tester.Frame()
	if st.Editor.Open {
		t.Fatal("输入框聚焦但非保存中时，点击暗幕应立即关闭钩子编辑弹窗")
	}
	assertNoReactiveIssues(t, tester)
}

func TestHooksGlobalScopeCreateEditAndProjectDropdownSwitch(t *testing.T) {
	dataDir := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()
	store := corehooks.NewStore(dataDir)

	st := NewState()
	host := Host{
		Store:   store,
		Reduced: true,
		Projects: []ProjectChoice{
			{ID: "pa", Name: "Alpha", RootPath: projA},
			{ID: "pb", Name: "Beta", RootPath: projB},
		},
	}

	p := theme.Compute(true, theme.AccentViolet, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPage(st, host)
			BuildOverlays(st, host)
		})
	}, 900, 960)

	tester.Frame()

	// 1. 全局作用域新建 Shell 钩子并编辑修改事件为 SessionStart。
	st.Editor.OpenCreate(corehooks.EventUserPromptSubmit)
	st.Editor.Name = "Prompt Guard"
	st.Editor.Command = "echo ok"
	st.Editor.TimeoutText = "60"
	st.Notify()
	tester.Frame()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("全局作用域保存钩子失败：%v", err)
	}
	tester.Frame()

	userSet, err := store.LoadUserHooks()
	if err != nil || len(userSet.Events[corehooks.EventUserPromptSubmit]) != 1 {
		t.Fatalf("全局钩子保存异常：err=%v set=%+v", err, userSet)
	}

	if err := tester.Click("编辑 Prompt Guard"); err != nil {
		t.Fatalf("点击编辑按钮失败：%v", err)
	}
	tester.Frame()
	st.Editor.Event = corehooks.EventSessionStart
	st.Editor.Matcher = "startup"
	st.Notify()
	tester.Frame()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("保存编辑后的钩子失败：%v", err)
	}
	tester.Frame()

	userSet, err = store.LoadUserHooks()
	if err != nil || len(userSet.Events[corehooks.EventUserPromptSubmit]) != 0 || len(userSet.Events[corehooks.EventSessionStart]) != 1 {
		t.Fatalf("编辑切换事件未正确迁移：err=%v set=%+v", err, userSet)
	}
	if _, ok := tester.Find(string(corehooks.EventSessionStart)); !ok {
		t.Fatalf("迁移后应渲染已配置的 %q 分组，texts=%v", corehooks.EventSessionStart, tester.Texts())
	}
	if _, ok := tester.Find(string(corehooks.EventUserPromptSubmit)); ok {
		t.Fatalf("迁移后已清空的 %q 分组不应残留，texts=%v", corehooks.EventUserPromptSubmit, tester.Texts())
	}

	// 2. 切换到项目作用域并通过项目下拉选择 Beta。
	if err := tester.Click("项目"); err != nil {
		t.Fatalf("切换到项目作用域失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("项目工作区"); err != nil {
		t.Fatalf("打开项目下拉失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click("项目工作区 · Beta"); err != nil {
		t.Fatalf("点击下拉中的 Beta 失败：%v", err)
	}
	tester.Frame()
	if st.SelectedProjectID != "pb" {
		t.Fatalf("项目下拉切换失败：got=%q want=pb", st.SelectedProjectID)
	}
	assertNoReactiveIssues(t, tester)
}

func assertNoReactiveIssues(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("期望 Untracked() 为空，实际=%v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("期望 OwnedWrites() 为空，实际=%v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("期望 StaticEffects() 为空，实际=%v", got)
	}
}

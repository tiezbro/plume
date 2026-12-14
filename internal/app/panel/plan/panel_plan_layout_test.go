package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestPlanPanelExternalAppDropdownAndCentered896Layout(t *testing.T) {
	tmp := t.TempDir()
	planPath := filepath.Join(tmp, "plan.md")
	if err := os.WriteFile(planPath, []byte("# 实施计划\n\n第一段说明正文。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &state.App{}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.PlanReviews["req-1"] = &statewf.PlanReviewState{
		SessionID: "s1",
		RequestID: "req-1",
	}
	host := &Host{}
	leaf := NewLeaf(a, host)
	ref := statewf.PanelTabRef{
		ID:    1,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{SessionID: "s1"},
	}
	blob, err := json.Marshal(planRestoreBlobV1{
		Title:     "实施计划",
		FilePath:  planPath,
		RequestID: "req-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("恢复计划标签失败: %v", err)
	}
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildPlanPane(a, host, ref)
	}, 1400, 720)
	tt.Frame()
	tt.Frame()

	// 验证文档正文在宽屏（1400px）下受 896px 上限限制并水平居中。
	rect, ok := tt.Find("第一段说明正文。")
	if !ok {
		t.Fatalf("未找到计划文档正文，画面=%q", tt.Texts())
	}
	if rect.W > 896.5 {
		t.Fatalf("计划面板文档正文宽度应 ≤ 896px，got=%.1f", rect.W)
	}
	if rect.X < 200 {
		t.Fatalf("1400px 宽屏下 896px 居中正文左偏移应明显居中（≥200），got X=%.1f W=%.1f", rect.X, rect.W)
	}

	// 验证顶栏外部应用切换下拉箭头及弹层菜单。
	if !tt.HasText("切换外部应用") {
		t.Fatalf("计划面板顶栏应包含「切换外部应用」下拉按钮，画面=%q", tt.Texts())
	}
	if err := tt.Click("切换外部应用"); err != nil {
		t.Fatalf("点击「切换外部应用」下拉按钮失败: %v", err)
	}
	tt.Frame()
	m := locales.In("")
	if !tt.HasText(m.PreviewOpenDefault()) {
		t.Fatalf("展开外部应用菜单后应展示系统默认打开项，画面=%q", tt.Texts())
	}
	t.Cleanup(kit.SetEditorsCacheForTest([]kit.DetectedEditor{{ID: "test", Name: "Test Editor"}}))
	a.Signals.Notify(kit.DomainEditors)
	tt.Frame()
	if !tt.HasExactText("Test Editor") || !tt.HasText(m.MdContextOpenInEditor("Test Editor")) {
		t.Fatalf("预热完成后已打开的菜单和按钮提示未同步：%q", tt.Texts())
	}

	// 关闭外部应用菜单后再切换文档/源码视图。
	if err := tt.Click("切换外部应用"); err != nil {
		t.Fatalf("点击外部区域收起外部应用菜单失败: %v", err)
	}
	tt.Frame()

	// 验证等批态添加与删除评论。
	if err := tt.Focus(m.PlanAddCommentPlaceholder()); err != nil {
		t.Fatalf("聚焦评论输入框失败: %v", err)
	}
	tt.Type("补充回滚方案")
	tt.Frame()
	if err := tt.Click(m.PlanAddCommentButton()); err != nil {
		t.Fatalf("点击添加评论按钮失败: %v", err)
	}
	tt.Frame()
	rev := a.AgentRuntime.Workflow.PlanReviews["req-1"]
	if len(rev.Comments) != 1 || rev.Comments[0].Note != "补充回滚方案" {
		t.Fatalf("应新增 1 条评论，got=%+v", rev.Comments)
	}
	if !tt.HasText("补充回滚方案") {
		t.Fatalf("界面应展示新增评论，画面=%q", tt.Texts())
	}

	// 验证文档/源码模式切换。
	if err := tt.Click(m.PlanViewSourceTip()); err != nil {
		t.Fatalf("切换源码视图失败: %v", err)
	}
	tt.Frame()
	if st := host.tabState(ref.ID); st == nil || !st.ShowSource {
		t.Fatalf("点击源码切换按钮后 ShowSource 应为 true")
	}
	if err := tt.Click(m.PlanViewDocumentTip()); err != nil {
		t.Fatalf("切回文档视图失败: %v", err)
	}
	tt.Frame()
	if st := host.tabState(ref.ID); st == nil || st.ShowSource {
		t.Fatalf("再次点击后 ShowSource 应恢复 false")
	}

	assertNoReactiveIssues(t, tt)
}

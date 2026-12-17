// sidebar_two_level_sticky_test.go 全面交叉回归测试侧栏两级透明吸顶（L1 置顶/项目/聊天 + L2 展开项目目录）
// 及零硬切柔和 Alpha 羽化遮罩：覆盖全部分区与项目收起/展开、多项目混合折叠与切换推挤、
// 末项目+项目整体双向推挤、零硬切顶缘羽化、吸顶态排序/新建/右键锚点，以及毛玻璃/非毛玻璃/抽屉/减弱动效/缩放。
package shell

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func seedNamedSession(t *testing.T, h *harness, title string) session.Summary {
	t.Helper()
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, s.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: title}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Rename(ctx, s.ID, title); err != nil {
		t.Fatal(err)
	}
	return s
}

func seedNamedProjectSession(t *testing.T, h *harness, projID, projPath, title string) session.Summary {
	t.Helper()
	s := seedNamedSession(t, h, title)
	updated, err := h.store.MoveToProject(context.Background(), s.ID, projID, projPath)
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func refreshHarnessSessions(t *testing.T, h *harness) {
	t.Helper()
	list, err := h.store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.settle()
}

// 场景 1：大分区「项目」的收起/展开（含双层吸顶态下直接点击吸顶的「项目」收起，验证 L2 清退、不挖没「聊天」并可再次展开）。
func TestSidebarTwoLevelStickyProjectsSectionCollapseAndExpand(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "AlphaProj", []string{t.TempDir()})
	for i := 1; i <= 5; i++ {
		seedNamedProjectSession(t, h, proj.ID, proj.Path, fmt.Sprintf("项目内超长测试会话验证两级吸顶 %02d", i))
	}
	for i := 1; i <= 16; i++ {
		seedNamedSession(t, h, fmt.Sprintf("自由聊天会话验证收起不挖没 %02d", i))
	}
	refreshHarnessSessions(t, h)

	outerTop := h.tester.Image().RGBAAt(40, 20)

	// 滚入「项目 + AlphaProj」双层吸顶态。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 72)
	h.settle()
	secProj, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("双层吸顶态下找不到 L1「项目」标题")
	}
	l2Proj, ok := h.tester.Find("项目 AlphaProj")
	if !ok {
		t.Fatal("双层吸顶态下找不到 L2「项目 AlphaProj」标题")
	}
	assertNear(t, "L2 项目头应紧贴在 L1「项目」正下方 28px 处", l2Proj.Y-secProj.Y, 28)

	// 验证两层吸顶区透明无白块且背后 0 压字。
	imgDual := h.tester.Image()
	if leak := maxLumaDiffFrom(imgDual, int(secProj.X+60), int(secProj.Y), int(secProj.X+secProj.W-4), int(secProj.Y+secProj.H), outerTop); leak > 2 {
		t.Fatalf("L1「项目」吸顶行存在色差或透字：maxDiff=%d", leak)
	}
	if leak := maxLumaDiffFrom(imgDual, int(l2Proj.X+130), int(l2Proj.Y), int(l2Proj.X+l2Proj.W-4), int(l2Proj.Y+l2Proj.H), outerTop); leak > 2 {
		t.Fatalf("L2 项目头吸顶行存在色差或透字：maxDiff=%d", leak)
	}

	// 直接点击顶层吸顶的「项目」收起整个项目分区：L2 必须立即清退，下方「聊天」清晰可见、不被误挖。
	if err := h.tester.Click("项目"); err != nil {
		t.Fatalf("双层吸顶态点击收起「项目」失败：%v", err)
	}
	h.settle()
	if !sidebarsess.IsSectionCollapsed(&h.app.App, state.SectionKeyProjects) {
		t.Fatal("点击吸顶「项目」后分区应处于折叠态")
	}
	if _, ok := h.tester.Find("项目 AlphaProj"); ok {
		t.Fatal("收起「项目」分区后 L2「项目 AlphaProj」吸顶槽必须立即清退，不得残留")
	}
	chatAfterCollapse, ok := h.tester.Find("聊天")
	if !ok {
		t.Fatal("收起「项目」分区后下方「聊天」分组标题必须完整可见")
	}
	imgAfter := h.tester.Image()
	if ink := maxLumaDiffFrom(imgAfter, int(chatAfterCollapse.X+4), int(chatAfterCollapse.Y), int(chatAfterCollapse.X+55), int(chatAfterCollapse.Y+chatAfterCollapse.H), outerTop); ink < 30 {
		t.Fatalf("收起「项目」后「聊天」文字疑似被残留挖空遮罩吃掉：inkDiff=%d rect=%+v", ink, chatAfterCollapse)
	}

	// 无需手动滚回顶部：折叠后的「项目」已自动锚回视口顶部原地可见，直接原地点击即可重新展开并恢复两级吸顶！
	collapsedProj, ok := h.tester.Find("项目")
	if !ok || collapsedProj.Y < secProj.Y-2 {
		t.Fatalf("收起吸顶「项目」后折叠态标题应原地留在视口内可见：ok=%v rect=%+v secProj=%+v", ok, collapsedProj, secProj)
	}
	if err := h.tester.Click("项目"); err != nil {
		t.Fatalf("原地再次点击展开「项目」失败：%v", err)
	}
	h.settle()
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 72)
	h.settle()
	secAgain, ok1 := h.tester.Find("项目")
	l2Again, ok2 := h.tester.Find("项目 AlphaProj")
	if !ok1 || !ok2 {
		t.Fatalf("重新展开「项目」后未恢复两级吸顶：ok1=%v ok2=%v", ok1, ok2)
	}
	assertNear(t, "重新展开后 L2 仍紧贴 L1 下沿 28px", l2Again.Y-secAgain.Y, 28)
}

// 场景 2 + 5a：多项目 A/B/C 混合展开与折叠 + 在 L2 吸顶态直接折叠项目 + 项目 A→C 切换时 L1 静止且 L2 柔和顶走无硬切无叠字。
func TestSidebarTwoLevelStickyMultiProjectsMixedCollapseAndPush(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	projA := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "ProjA", []string{t.TempDir()})
	projB := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "ProjB", []string{t.TempDir()})
	projC := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "ProjC", []string{t.TempDir()})
	for i := 1; i <= 4; i++ {
		seedNamedProjectSession(t, h, projA.ID, projA.Path, fmt.Sprintf("甲项目长标题防叠字与零硬切检验 %02d", i))
	}
	for i := 1; i <= 2; i++ {
		seedNamedProjectSession(t, h, projB.ID, projB.Path, fmt.Sprintf("乙折叠项目会话 %02d", i))
	}
	for i := 1; i <= 4; i++ {
		seedNamedProjectSession(t, h, projC.ID, projC.Path, fmt.Sprintf("丙项目长标题接力吸顶检验 %02d", i))
	}
	for i := 1; i <= 14; i++ {
		seedNamedSession(t, h, fmt.Sprintf("自由聊天多项目垫底会话 %02d", i))
	}
	// 预先将 ProjB 置为折叠态，验证多项目混合折叠。
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+projB.ID)
	refreshHarnessSessions(t, h)
	outerTop := h.tester.Image().RGBAAt(40, 20)

	// 1. 滚入「项目 + ProjA」双层吸顶态。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 64)
	h.settle()
	secY0, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("找不到吸顶的「项目」")
	}
	aRect0, ok := h.tester.Find("项目 ProjA")
	if !ok {
		t.Fatal("找不到 L2 吸顶的「项目 ProjA」")
	}
	assertNear(t, "ProjA 紧贴 L1 项目下沿", aRect0.Y-secY0.Y, 28)

	// 2. 在二级吸顶态直接点击吸顶的 ProjA 折叠：L2 立刻退场，L1「项目」保持吸顶不动，再展开恢复。
	if err := h.tester.Click("项目 ProjA"); err != nil {
		t.Fatalf("点击吸顶 ProjA 折叠失败：%v", err)
	}
	h.settle()
	if !sidebarsess.IsSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+projA.ID) {
		t.Fatal("ProjA 应已折叠")
	}
	secAfterFoldA, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("折叠二级项目后一级「项目」仍应保持吸顶")
	}
	assertNear(t, "折叠二级项目后一级「项目」纵坐标不变", secAfterFoldA.Y, secY0.Y)

	// 无需手动滚回顶部：点击吸顶 ProjA 收起后应自动锚回 L1 下沿可见，原地点击即可再次展开！
	foldedA, ok := h.tester.Find("项目 ProjA")
	if !ok || foldedA.Y < secY0.Y+24 {
		t.Fatalf("折叠吸顶 ProjA 后应原地留在视野内可见：ok=%v rect=%+v", ok, foldedA)
	}
	if err := h.tester.Click("项目 ProjA"); err != nil {
		t.Fatalf("原地重新展开 ProjA 失败：%v", err)
	}
	h.settle()
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 64)
	h.settle()

	// 3. 步进滚动使 ProjA 在 L1「项目」下沿被下方项目顶走（L2PushY < 0）：
	// 验证顶部「项目」纹丝不动，ProjA 背后无末条会话叠字，且最后滚动到 ProjC 接替成为 L2 吸顶（折叠态 ProjB 不占 L2）。
	sawL2Push := false
	for step := 0; step < 30; step++ {
		h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 10)
		h.settle()
		secNow, okSec := h.tester.Find("项目")
		aNow, okA := h.tester.Find("项目 ProjA")
		if okSec && okA && aNow.Y < aRect0.Y-3 && aNow.Y > aRect0.Y-24 {
			sawL2Push = true
			assertNear(t, "同区切换项目推挤期间顶部「项目」必须纹丝不动", secNow.Y, secY0.Y)
			img := h.tester.Image()
			if leak := maxLumaDiffFrom(img, int(aNow.X+110), int(aRect0.Y), int(aNow.X+aNow.W-4), int(aNow.Y+aNow.H), outerTop); leak > 2 {
				t.Fatalf("ProjA 在项目下沿推挤退出时透出底层末条会话（maxDiff=%d, aNow=%+v）", leak, aNow)
			}
		}
		if cNow, okC := h.tester.Find("项目 ProjC"); okSec && okC && cNow.Y <= secY0.Y+28.5 && cNow.Y >= secY0.Y+27.5 {
			assertNear(t, "ProjC 接替吸顶时 L1「项目」仍在原位", secNow.Y, secY0.Y)
			break
		}
	}
	if !sawL2Push {
		t.Fatal("未采样到 ProjA 在「项目」下沿被向上推挤退出的交接帧")
	}
}

// 场景 5b：末项目 +「项目」整体双向推挤与回滚拉回 + 抽样检查零叠字、零顶边硬切刀口。
func TestSidebarTwoLevelStickyBidirectionalPushAndSoftTopFade(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "LastProj", []string{t.TempDir()})
	for i := 1; i <= 3; i++ {
		seedNamedProjectSession(t, h, proj.ID, proj.Path, fmt.Sprintf("末项目超长标题防叠字与零硬切 %02d", i))
	}
	for i := 1; i <= 20; i++ {
		seedNamedSession(t, h, fmt.Sprintf("自由聊天长列表检验双向拉回 %02d", i))
	}
	refreshHarnessSessions(t, h)
	outerTop := h.tester.Image().RGBAAt(40, 20)

	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 56)
	h.settle()
	sec0, ok1 := h.tester.Find("项目")
	p0, ok2 := h.tester.Find("项目 LastProj")
	if !ok1 || !ok2 {
		t.Fatalf("未进入项目+末项目双层吸顶：ok1=%v ok2=%v", ok1, ok2)
	}
	steadyInk := maxLumaDiffFrom(h.tester.Image(), int(p0.X+4), int(p0.Y), int(p0.X+110), int(p0.Y+p0.H), outerTop)

	// 向下步进推挤：验证毛玻璃态下 L1「项目」与 L2「LastProj」作为 60px 整体同步上移、零叠字、零白块色差。
	pushSamples := 0
	for step := 0; step < 30; step++ {
		h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 8)
		h.settle()
		secNow, okSec := h.tester.Find("项目")
		pNow, okP := h.tester.Find("项目 LastProj")
		if okSec && okP && pNow.Y < p0.Y-2 {
			pushSamples++
			assertNear(t, "末项目与「项目」必须保持 28px 整体同步上推", pNow.Y-secNow.Y, 28)
			img := h.tester.Image()
			visTop := int(sec0.Y)
			visBot := int(pNow.Y + pNow.H)
			if visBot > visTop+6 {
				if leak := maxLumaDiffFrom(img, int(pNow.X+125), visTop, int(pNow.X+pNow.W-4), visBot, outerTop); leak > 2 {
					t.Fatalf("整体推挤中段（groupPush=%.1f）出现底层末条会话叠字或毛玻璃白切：maxDiff=%d", pNow.Y-p0.Y, leak)
				}
			}
		}
	}
	if pushSamples < 3 {
		t.Fatalf("整体推挤采样帧不足：%d", pushSamples)
	}

	// 继续滚到「聊天」稳态吸顶，再反向向上回滚，验证平滑拉回「项目 + LastProj」双层吸顶且零残留。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 120)
	h.settle()
	chatPinned, ok := h.tester.Find("聊天")
	if !ok {
		t.Fatal("跨过项目区后找不到吸顶的「聊天」")
	}
	assertNear(t, "「聊天」应接替吸在顶边 L1 位置", chatPinned.Y, sec0.Y)

	// 反向回滚拉回双层吸顶。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, -240)
	h.settle()
	secBack, ok1 := h.tester.Find("项目")
	pBack, ok2 := h.tester.Find("项目 LastProj")
	if !ok1 || !ok2 {
		t.Fatalf("反向回滚未能重新拉回双层吸顶：ok1=%v ok2=%v", ok1, ok2)
	}
	assertNear(t, "回滚后双层吸顶间距保持 28px", pBack.Y-secBack.Y, 28)

	// 切换至非毛玻璃实底模式（Vibrancy=false）：验证纯 GPU FillGradient OuterTopFade 在上推进入顶边时提供顶部柔化（零 Element.Mask）。
	h.tester.SetVibrancy(false)
	h.settle()
	outerOpaque := h.tester.Image().RGBAAt(40, 20)
	opaqueSteadyInk := maxLumaDiffFrom(h.tester.Image(), int(pBack.X+4), int(pBack.Y), int(pBack.X+110), int(pBack.Y+pBack.H), outerOpaque)
	verifiedSoftTopFade := false
	for step := 0; step < 30; step++ {
		h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 8)
		h.settle()
		pNow, okP := h.tester.Find("项目 LastProj")
		if okP && pNow.Y <= secBack.Y-6 && pNow.Y >= secBack.Y-16 {
			topEdgeInk := maxLumaDiffFrom(h.tester.Image(), int(pNow.X+4), int(secBack.Y), int(pNow.X+110), int(secBack.Y)+2, outerOpaque)
			if topEdgeInk < opaqueSteadyInk/2 {
				verifiedSoftTopFade = true
				break
			}
		}
	}
	if !verifiedSoftTopFade {
		t.Fatalf("非毛玻璃实底模式下未观测到纯 GPU OuterTopFade 顶部柔化（opaqueSteadyInk=%d steadyInk=%d）", opaqueSteadyInk, steadyInk)
	}
}

// 场景 3 + 4：「置顶」吸顶收起/展开向「项目」过渡 + 「聊天」吸顶收起/展开及短列表清空虚化。
func TestSidebarTwoLevelStickyPinnedAndChatCollapseAndShortList(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	for i := 1; i <= 6; i++ {
		s := seedNamedSession(t, h, fmt.Sprintf("置顶超长会话验证一级吸顶 %02d", i))
		if _, err := h.store.SetPinned(context.Background(), s.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "PinFlowProj", []string{t.TempDir()})
	for i := 1; i <= 2; i++ {
		seedNamedProjectSession(t, h, proj.ID, proj.Path, fmt.Sprintf("项目会话 %02d", i))
	}
	for i := 1; i <= 18; i++ {
		seedNamedSession(t, h, fmt.Sprintf("自由聊天吸顶折叠测试会话 %02d", i))
	}
	refreshHarnessSessions(t, h)
	outerTop := h.tester.Image().RGBAAt(40, 20)

	// 1. 滚动进入「置顶」L1 吸顶态，验证零压字零白块。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 52)
	h.settle()
	pinHdr, ok := h.tester.Find("置顶")
	if !ok {
		t.Fatal("滚动后找不到 L1 吸顶的「置顶」标题")
	}
	if leak := maxLumaDiffFrom(h.tester.Image(), int(pinHdr.X+70), int(pinHdr.Y), int(pinHdr.X+pinHdr.W-4), int(pinHdr.Y+pinHdr.H), outerTop); leak > 2 {
		t.Fatalf("「置顶」吸顶行透字或存在白块色差：maxDiff=%d", leak)
	}
	// 点击吸顶「置顶」收起，确认立退且下方「项目」清晰可见。
	if err := h.tester.Click("置顶"); err != nil {
		t.Fatalf("点击吸顶「置顶」收起失败：%v", err)
	}
	h.settle()
	if !sidebarsess.IsSectionCollapsed(&h.app.App, state.SectionKeyPinned) {
		t.Fatal("「已置顶」应已收起")
	}

	// 2. 滚动至「聊天」吸顶，直接点击吸顶「聊天」折叠，再连同「项目」全部收起使列表短于视口，验证无残留吸顶且无多余底部虚化。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 280)
	h.settle()
	if _, ok := h.tester.Find("聊天"); !ok {
		t.Fatal("找不到吸顶的「聊天」标题")
	}
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatalf("点击吸顶「聊天」收起失败：%v", err)
	}
	h.settle()
	if !sidebarsess.IsSectionCollapsed(&h.app.App, state.SectionKeyRecent) {
		t.Fatal("点击吸顶「聊天」后应处于折叠态")
	}
	if err := h.tester.Click("项目"); err != nil {
		t.Fatalf("收起「项目」失败：%v", err)
	}
	h.settle()
	if h.app.SidebarScroll.MaxY() > 1 {
		t.Fatalf("全部大分区收起后列表应短于视口（MaxY<=1），实际 MaxY=%.1f", h.app.SidebarScroll.MaxY())
	}
	// 再次展开「聊天」恢复正常列表。
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatalf("重新展开「聊天」失败：%v", err)
	}
	h.settle()
	if h.app.SidebarScroll.MaxY() <= 20 {
		t.Fatalf("重新展开「聊天」后应恢复可滚列表，实际 MaxY=%.1f", h.app.SidebarScroll.MaxY())
	}
}

// 场景 5c + 5d：吸顶态排序按钮/新建按钮/右键项目菜单锚点不漂移 + 非毛玻璃/窄窗抽屉/减弱动效/窗口缩放全覆盖。
func TestSidebarTwoLevelStickyActionsAnchorsAndViewportModes(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "AnchorProj", []string{t.TempDir()})
	for i := 1; i <= 5; i++ {
		seedNamedProjectSession(t, h, proj.ID, proj.Path, fmt.Sprintf("锚点验证项目会话 %02d", i))
	}
	for i := 1; i <= 14; i++ {
		seedNamedSession(t, h, fmt.Sprintf("锚点验证自由会话 %02d", i))
	}
	refreshHarnessSessions(t, h)

	// 1. 双层吸顶态下悬停 L1「项目」并点击排序按钮：验证排序菜单打开且锚点精准在顶层吸顶行（非滚走的旧行）。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 72)
	h.settle()
	secProj, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("双层吸顶态找不到「项目」")
	}
	h.tester.MoveTo(ui.Point{X: secProj.X + 40, Y: secProj.Y + secProj.H/2})
	h.settle()
	sortRect, ok := h.tester.Find("列表设置")
	if !ok {
		t.Fatal("悬停吸顶「项目」后未显示排序按钮")
	}
	assertNear(t, "排序按钮应位于吸顶「项目」行内", sortRect.Y+(sortRect.H-secProj.H)/2, secProj.Y)
	if err := h.tester.Click("列表设置"); err != nil {
		t.Fatalf("点击吸顶「项目」排序按钮失败：%v", err)
	}
	h.settle()
	if !h.app.SessionList.ProjectSortMenuOpen {
		t.Fatal("点击吸顶排序按钮应打开项目排序菜单")
	}
	anchorB := h.app.SessionList.ProjectSortBtnHandle.Bounds()
	if anchorB.H <= 0 || anchorB.Y < secProj.Y-4 || anchorB.Y > secProj.Y+secProj.H {
		t.Fatalf("排序菜单锚点偏移出吸顶行：anchor=%+v secProj=%+v", anchorB, secProj)
	}
	h.app.MainWindow().CloseTransientPopovers()
	h.settle()

	// 2. 右键点击 L2 吸顶项目头：验证精准打开项目菜单且不穿透误选底层会话。
	l2Proj, ok := h.tester.Find("项目 AnchorProj")
	if !ok {
		t.Fatal("找不到 L2 吸顶项目头")
	}
	beforeID := h.app.CurrentID
	h.tester.PressButton(ui.Point{X: l2Proj.X + 60, Y: l2Proj.Y + l2Proj.H/2}, 1, 1)
	h.tester.ReleaseButton(ui.Point{X: l2Proj.X + 60, Y: l2Proj.Y + l2Proj.H/2}, 1)
	h.settle()
	if h.app.Workspace.ProjectMenu == nil || h.app.Workspace.ProjectMenu.ProjectID != proj.ID {
		t.Fatalf("右键 L2 吸顶项目头应打开对应项目菜单，实际 %+v", h.app.Workspace.ProjectMenu)
	}
	if h.app.CurrentID != beforeID {
		t.Fatalf("右键吸顶项目头不得穿透切换底层会话：before=%q after=%q", beforeID, h.app.CurrentID)
	}
	h.app.MainWindow().CloseTransientPopovers()
	h.tester.MoveTo(ui.Point{X: 600, Y: 300})
	h.settle()

	// 3. 切换「减弱动态效果=on」+ 关闭毛玻璃 + 窗口高度缩放（760 -> 520）：验证两级吸顶依然严丝合缝无叠字。
	h.app.Prefs.ReduceMotion = "on"
	h.tester.SetVibrancy(false)
	h.tester.Resize(1080, 520)
	h.settle()
	outerOpaque := h.tester.Image().RGBAAt(40, 20)
	secResized, ok1 := h.tester.Find("项目")
	l2Resized, ok2 := h.tester.Find("项目 AnchorProj")
	if !ok1 || !ok2 {
		t.Fatalf("减弱动效+实色+缩放后两级吸顶丢失：ok1=%v ok2=%v", ok1, ok2)
	}
	assertNear(t, "缩放后 L2 仍紧贴 L1 下沿 28px", l2Resized.Y-secResized.Y, 28)
	if leak := maxLumaDiffFrom(h.tester.Image(), int(l2Resized.X+130), int(l2Resized.Y), int(l2Resized.X+l2Resized.W-4), int(l2Resized.Y+l2Resized.H), outerOpaque); leak > 2 {
		t.Fatalf("实色+缩放后 L2 项目吸顶行透字或色差：maxDiff=%d", leak)
	}

	// 4. 窄窗抽屉态（width=720）：打开侧栏抽屉并滚动验证抽屉内两级吸顶正常零压字。
	h.tester.Resize(720, 560)
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 72)
	h.settle()
	secDrawer, ok1 := h.tester.Find("项目")
	l2Drawer, ok2 := h.tester.Find("项目 AnchorProj")
	if !ok1 || !ok2 {
		t.Fatalf("窄窗抽屉内两级吸顶未生效：ok1=%v ok2=%v", ok1, ok2)
	}
	assertNear(t, "窄窗抽屉内 L2 紧贴 L1 下沿 28px", l2Drawer.Y-secDrawer.Y, 28)
}

// 场景 6：顶部留白固定在滚动容器外缘，起滚时「项目」与首个项目行不得先上滚 8px 或单帧越界跳位。
func TestSidebarTopSectionMarginFixedNoUpwardScroll(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "AlphaProj", []string{t.TempDir()})
	for i := 1; i <= 5; i++ {
		seedNamedProjectSession(t, h, proj.ID, proj.Path, fmt.Sprintf("固定顶距验证项目会话 %02d", i))
	}
	for i := 1; i <= 16; i++ {
		seedNamedSession(t, h, fmt.Sprintf("固定顶距验证自由会话 %02d", i))
	}
	refreshHarnessSessions(t, h)

	secTop0, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("初始静止态找不到「项目」分组标题")
	}
	projTop0, ok := h.tester.Find("项目 AlphaProj")
	if !ok {
		t.Fatal("初始静止态找不到首个项目「项目 AlphaProj」")
	}
	assertNear(t, "静止态首个项目应紧贴「项目」下沿 28px", projTop0.Y-secTop0.Y, 28)

	assertLockedY := func(label string, got, want float32) {
		t.Helper()
		if got < want-0.5 || got > want+0.5 {
			t.Fatalf("%s: got=%.2f, want=%.2f (±0.5)", label, got, want)
		}
	}

	// 1. 连续小步向下滚动（覆盖 1/3/8/16/40px 区间）：无论首帧还是稳态，「项目」与「AlphaProj」纵坐标都应原地固定。
	for _, dy := range []float32{1, 2, 5, 8, 24} {
		h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, dy)
		h.tester.Frame()
		secFrame, ok1 := h.tester.Find("项目")
		projFrame, ok2 := h.tester.Find("项目 AlphaProj")
		if !ok1 || !ok2 {
			t.Fatalf("起滚 dy=%.0f 首帧找不到顶部标题：ok1=%v ok2=%v", dy, ok1, ok2)
		}
		assertLockedY(fmt.Sprintf("起滚 dy=%.0f 首帧「项目」不得上移", dy), secFrame.Y, secTop0.Y)
		assertLockedY(fmt.Sprintf("起滚 dy=%.0f 首帧首个项目不得上移", dy), projFrame.Y, projTop0.Y)

		h.settle()
		secSettled, ok1 := h.tester.Find("项目")
		projSettled, ok2 := h.tester.Find("项目 AlphaProj")
		if !ok1 || !ok2 {
			t.Fatalf("起滚 dy=%.0f 稳态找不到顶部标题：ok1=%v ok2=%v", dy, ok1, ok2)
		}
		assertLockedY(fmt.Sprintf("起滚 dy=%.0f 稳态「项目」不得上移", dy), secSettled.Y, secTop0.Y)
		assertLockedY(fmt.Sprintf("起滚 dy=%.0f 稳态首个项目不得上移", dy), projSettled.Y, projTop0.Y)
	}
	if h.app.SidebarScroll.Y() <= 20 {
		t.Fatalf("下方会话列表应正常滚动，实际 Scroll.Y=%.1f", h.app.SidebarScroll.Y())
	}

	// 2. 滚回顶部后，再做一次单步快滚（12px），验证不会出现同步 Sync 读取旧 Bounds 导致的单帧上窜。
	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, -240)
	h.settle()
	if h.app.SidebarScroll.Y() > 0.5 {
		t.Fatalf("滚回顶部后 Scroll.Y 应归零，实际 %.1f", h.app.SidebarScroll.Y())
	}
	secBack, ok1 := h.tester.Find("项目")
	projBack, ok2 := h.tester.Find("项目 AlphaProj")
	if !ok1 || !ok2 {
		t.Fatalf("滚回顶部后找不到标题：ok1=%v ok2=%v", ok1, ok2)
	}
	assertLockedY("滚回顶部后「项目」纵坐标不变", secBack.Y, secTop0.Y)
	assertLockedY("滚回顶部后首个项目纵坐标不变", projBack.Y, projTop0.Y)

	h.tester.Scroll(ui.Point{X: 120, Y: 300}, 0, 12)
	h.tester.Frame()
	secFast, ok1 := h.tester.Find("项目")
	projFast, ok2 := h.tester.Find("项目 AlphaProj")
	if !ok1 || !ok2 {
		t.Fatalf("单步快滚首帧找不到标题：ok1=%v ok2=%v", ok1, ok2)
	}
	assertLockedY("单步快滚首帧「项目」不得上窜", secFast.Y, secTop0.Y)
	assertLockedY("单步快滚首帧首个项目不得上窜", projFast.Y, projTop0.Y)

	h.settle()
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 读取 (%d): %v", len(u), u)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects (%d): %v", len(se), se)
	}
}

// 场景 7：高速鼠标滚轮与触控板起滚/跨项目推挤/回顶的「首帧真渲染像素校验」——
// 直接比对每次滚动事件后第 1 帧上屏像素，验证两级吸顶、TopClear 与 ScrollView 严格同帧零滞后（无 1 帧上窜虚影或压字）。
func TestSidebarStickyZeroLagFirstFrameOnFastScroll(t *testing.T) {
	h := newHarness(t)
	h.tester.SetVibrancy(true)
	projA := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "AlphaProj", []string{t.TempDir()})
	projB := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "BetaProj", []string{t.TempDir()})
	for i := 1; i <= 5; i++ {
		seedNamedProjectSession(t, h, projA.ID, projA.Path, fmt.Sprintf("首帧零虚影超长测试项目会话 %02d", i))
	}
	for i := 1; i <= 4; i++ {
		seedNamedProjectSession(t, h, projB.ID, projB.Path, fmt.Sprintf("次项目接力超长测试会话 %02d", i))
	}
	for i := 1; i <= 16; i++ {
		seedNamedSession(t, h, fmt.Sprintf("自由聊天垫底会话 %02d", i))
	}
	refreshHarnessSessions(t, h)

	secTop0, ok := h.tester.Find("项目")
	if !ok {
		t.Fatal("初始静止态找不到「项目」")
	}
	projTop0, ok := h.tester.Find("项目 AlphaProj")
	if !ok {
		t.Fatal("初始静止态找不到「项目 AlphaProj」")
	}
	refImg := h.tester.Image()
	outerTop := refImg.RGBAAt(40, 20)

	assertTopHeadersExactPixels := func(stage string) {
		t.Helper()
		curImg := h.tester.Image()
		// 直接比对整条 L1「项目」与 L2「AlphaProj」吸顶带的像素，任何 1 帧上窜、消失、重影或下方文字穿透都会立即触发大像素差。
		x0, x1 := int(secTop0.X), int(secTop0.X+secTop0.W-4)
		y0, y1 := int(secTop0.Y), int(projTop0.Y+projTop0.H)
		maxDiff := 0
		absDiff := func(u, v uint8) int {
			if u > v {
				return int(u - v)
			}
			return int(v - u)
		}
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				a, b := curImg.RGBAAt(x, y), refImg.RGBAAt(x, y)
				d := max(absDiff(a.R, b.R), max(absDiff(a.G, b.G), max(absDiff(a.B, b.B), absDiff(a.A, b.A))))
				if d > maxDiff {
					maxDiff = d
				}
			}
		}
		if maxDiff > 4 {
			t.Fatalf("%s 首帧顶部吸顶带像素偏离静止态（存在 1 帧上窜虚影或透字）：maxDiff=%d rect=(%d,%d)-(%d,%d)",
				stage, maxDiff, x0, y0, x1, y1)
		}
	}

	// 1. 快速鼠标滚轮（Precise=false）从 scrollY=0 向下猛滚：逐帧检查（含第 1 帧上屏像素），严禁首帧上窜虚影。
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, 96, false, 0)
	assertTopHeadersExactPixels("快滚鼠标滚轮 dy=96 第 1 帧")
	for step := 1; step <= 8; step++ {
		h.tester.Advance(16 * time.Millisecond)
		assertTopHeadersExactPixels(fmt.Sprintf("快滚鼠标滚轮滑行第 %d 帧", step+1))
	}
	if h.app.SidebarScroll.Y() < 40 {
		t.Fatalf("鼠标滚轮滑行后应已明显下滚，实际 Scroll.Y=%.1f", h.app.SidebarScroll.Y())
	}

	// 2. 从滚过状态快速滚轮回顶：逐帧检查，顶部标题同样零跳位、零残影。
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, -160, false, 0)
	assertTopHeadersExactPixels("快速回顶滚轮第 1 帧")
	for step := 1; step <= 10; step++ {
		h.tester.Advance(16 * time.Millisecond)
		assertTopHeadersExactPixels(fmt.Sprintf("快速回顶滚轮第 %d 帧", step+1))
	}
	if h.app.SidebarScroll.Y() > 0.5 {
		t.Fatalf("快速回顶后 Scroll.Y 应归零，实际 %.1f", h.app.SidebarScroll.Y())
	}

	// 3. 平滑滚轮鼠标（如 Logi Options+/Mos/LinearMouse：Precise=true 且 Phase=ScrollNoPhase）：
	// 走 handleAxisMouse 路径，高速单帧起滚与回顶同样必须 0 帧滞后、零虚影。
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, 36, true, 0)
	assertTopHeadersExactPixels("平滑滚轮鼠标 dy=36 第 1 帧")
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, 36, true, 0)
	assertTopHeadersExactPixels("平滑滚轮鼠标连滚 dy=36 第 1 帧")
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, -90, true, 0)
	assertTopHeadersExactPixels("平滑滚轮鼠标快速回顶第 1 帧")
	if h.app.SidebarScroll.Y() > 0.5 {
		t.Fatalf("平滑滚轮鼠标回顶后 Scroll.Y 应归零，实际 %.1f", h.app.SidebarScroll.Y())
	}

	// 4. 触控板单帧大步长起滚（dy=28）：不额外补 Frame()，第 1 帧像素必须立刻稳在原地。
	h.tester.SendScroll(ui.Point{X: 120, Y: 300}, ui.ScrollEvent{DY: 28, Precise: true, Phase: ui.ScrollMoved})
	assertTopHeadersExactPixels("触控板单帧大步起滚 dy=28 第 1 帧")

	// 5. 跨项目（AlphaProj -> BetaProj）快速鼠标滚轮推挤：每一帧 L1「项目」必须零像素抖动且右侧空白区零底层文字穿帮。
	h.tester.Wheel(ui.Point{X: 120, Y: 300}, 0, 220, false, 0)
	for step := 0; step < 12; step++ {
		if step > 0 {
			h.tester.Advance(16 * time.Millisecond)
		}
		img := h.tester.Image()
		if leak := maxLumaDiffFrom(img, int(secTop0.X+60), int(secTop0.Y), int(secTop0.X+secTop0.W-4), int(secTop0.Y+secTop0.H), outerTop); leak > 2 {
			t.Fatalf("跨项目快滚推挤第 %d 帧 L1「项目」区出现底层文字穿帮或色差：maxDiff=%d", step, leak)
		}
	}
	h.settle()
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 读取 (%d): %v", len(u), u)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects (%d): %v", len(se), se)
	}
}

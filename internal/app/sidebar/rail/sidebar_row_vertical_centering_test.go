package rail

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type centeringStubPlugin struct{}

func (p *centeringStubPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-centering",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *centeringStubPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *centeringStubPlugin) Deactivate(context.Context) error        { return nil }

func (p *centeringStubPlugin) SessionBadges(req stateplugins.SidebarSessionReq, _ locales.Messages) []stateplugins.SidebarBadge {
	if req.SessionID != "s-plain" {
		return nil
	}
	return []stateplugins.SidebarBadge{
		{Key: "count", Label: "12", Icon: icons.GitFork, Tooltip: "工作树徽标"},
	}
}

func (p *centeringStubPlugin) SessionMenuItems(stateplugins.SidebarSessionReq, locales.Messages) []stateplugins.SidebarMenuItem {
	return nil
}

func (p *centeringStubPlugin) InterceptSessionClick(string, ui.Modifiers) bool {
	return false
}

func rectCenterY(r ui.Rect) float32 {
	return r.Y + r.H/2
}

func assertCenteredInRow(t *testing.T, rowName, partName string, shellRect, partRect ui.Rect, maxDelta float32) {
	t.Helper()
	if shellRect.H <= 0 || partRect.H <= 0 {
		t.Fatalf("%s/%s 包围盒无效: shell=%+v part=%+v", rowName, partName, shellRect, partRect)
	}
	delta := float32(math.Abs(float64(rectCenterY(partRect) - rectCenterY(shellRect))))
	t.Logf("%s/%s: shell=[Y=%.2f H=%.2f mid=%.2f] part=[Y=%.2f H=%.2f mid=%.2f] delta=%.2f",
		rowName, partName,
		shellRect.Y, shellRect.H, rectCenterY(shellRect),
		partRect.Y, partRect.H, rectCenterY(partRect),
		delta,
	)
	if delta > maxDelta {
		t.Errorf("%s/%s 垂直中心偏离过大: shell=[Y=%.2f H=%.2f mid=%.2f] part=[Y=%.2f H=%.2f mid=%.2f] delta=%.2f > %.2f",
			rowName, partName,
			shellRect.Y, shellRect.H, rectCenterY(shellRect),
			partRect.Y, partRect.H, rectCenterY(partRect),
			delta, maxDelta,
		)
	}
}

func findAccessByRoleAndName(t *testing.T, tester *ui.Tester, role ui.AccessRole, name string) ui.Rect {
	t.Helper()
	info, ok := tester.AccessByRole(role, name)
	if !ok {
		t.Fatalf("未找到 role=%v name=%q 的无障碍元素，全部元素=%+v", role, name, summarizeAccess(tester))
	}
	return info.Bounds
}

func summarizeAccess(tester *ui.Tester) []string {
	all := tester.AccessAll()
	out := make([]string, 0, len(all))
	for _, info := range all {
		out = append(out, fmt.Sprintf("%s@%v(Y=%.1f,H=%.1f)", info.Name, info.Role, info.Bounds.Y, info.Bounds.H))
	}
	return out
}

func TestSidebarRowVerticalCenteringGeometry(t *testing.T) {
	const tol float32 = 0.5

	reg := stateplugins.NewRegistry()
	if err := reg.Register(&centeringStubPlugin{}); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	zh := locales.In("zh-Hans")
	surfState := pluginsurface.NewState(nil)
	surfState.SetSurfaces([]pluginsurface.Surface{
		{
			Owner:      "plume.session-status-cards",
			Generation: "g1",
			SessionID:  "s-approval",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s-approval",
				Priority:      55,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneWarning,
					PillText:          "05:03",
					PillTooltip:       zh.SidebarStatusApproval(),
					PillMono:          true,
					TrailingIcon:      "circle-help",
					TrailingTooltip:   zh.SidebarStatusApproval(),
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
				},
			},
		},
		{
			Owner:      "plume.session-status-cards",
			Generation: "g1",
			SessionID:  "s-done",
			Revision:   1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotSessionMark,
				ID:            "row:s-done",
				Priority:      55,
				SessionMark: &uischema.SessionMarkSpec{
					Tone:              uischema.ToneSuccess,
					PillIcon:          "check",
					PillText:          "02:27",
					PillTooltip:       zh.SidebarStatusDoneUnread(),
					PillMono:          true,
					HideLeadingStatus: true,
					HideUpdatedAt:     true,
				},
			},
		},
	})
	a := &state.App{
		SidebarOpen: true,
		Projects: []project.Project{
			{ID: "p-1", Name: "Plume 核心工程", Path: "/tmp/plume"},
		},
		Sessions: []session.Summary{
			{ID: "s-plain", Title: "普通运行会话 English", MessageCount: 1, UpdatedAt: now.Add(-4 * time.Minute).UnixMilli()},
			{ID: "s-approval", Title: "待审批卡片任务 05:03", MessageCount: 1, UpdatedAt: now.Add(-6 * time.Minute).UnixMilli()},
			{ID: "s-done", Title: "已完成卡片任务", MessageCount: 1, UpdatedAt: now.Add(-8 * time.Minute).UnixMilli()},
		},
		Views: map[string]*state.SessionView{
			"s-plain": {Id: "s-plain", Cancel: func() {}},
		},
		SessionList:    sidebarsess.NewSessionListState(),
		PluginSurfaces: surfState,
		RT:             &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	a.SessionList.Activity["s-done"] = state.ActivityDone

	sessHost := &sidebarsess.Host{
		HasPendingApprovalForSession: func(sid string) bool { return sid == "s-approval" },
		HasAnyOverlayOpen:            func() bool { return false },
	}
	projHost := &projects.Host{
		Sessions: sessHost,
	}
	h := &Host{
		Projects:                      projHost,
		Sessions:                      sessHost,
		IsSessionHighlightedInSidebar: func(string) bool { return false },
	}

	var plainHost, approvalHost, doneHost, projRowHost ui.Element
	pal := kit.PlumePalette(true, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Column().Style(s.Width(260), s.Padding(8), s.Gap(6)).Children(func() {
				ui.Box().Key("wrap-plain").Style(s.Width(s.Fill)).Ref(&plainHost).Children(func() {
					BuildSessionTreeNodes(a, h, "t-", "", []state.SessionTreeNode{{Summary: a.Sessions[0]}}, []string{"s-plain"}, false, now)
				})
				ui.Box().Key("wrap-approval").Style(s.Width(s.Fill)).Ref(&approvalHost).Children(func() {
					BuildSessionTreeNodes(a, h, "t-", "", []state.SessionTreeNode{{Summary: a.Sessions[1]}}, []string{"s-approval"}, false, now)
				})
				ui.Box().Key("wrap-done").Style(s.Width(s.Fill)).Ref(&doneHost).Children(func() {
					BuildSessionTreeNodes(a, h, "t-", "", []state.SessionTreeNode{{Summary: a.Sessions[2]}}, []string{"s-done"}, false, now)
				})
				ui.Box().Key("wrap-proj").Style(s.Width(s.Fill)).Ref(&projRowHost).Children(func() {
					projects.BuildSidebarProjectStickyHeader(a, projHost, "tp-", a.Projects[0], a.Sessions[:1], nil)
				})
			})
		})
	}, 300, 320)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	plainShell := plainHost.Bounds()
	approvalShell := approvalHost.Bounds()
	doneShell := doneHost.Bounds()
	projShell := projRowHost.Bounds()

	// 1. 普通会话行：按钮、左侧运行状态槽、标题文字盒、插件徽标、右侧时间均垂直居中。
	assertCenteredInRow(t, "普通会话行", "mainBtn", plainShell, findAccessByRoleAndName(t, tester, ui.RoleButton, "普通运行会话 English"), tol)
	statusRect, ok := tester.Find("正在执行")
	if !ok {
		t.Fatalf("普通会话行未找到左侧状态槽「正在执行」，texts=%q", tester.Texts())
	}
	assertCenteredInRow(t, "普通会话行", "左侧状态槽", plainShell, statusRect, tol)
	badgeRect, ok := tester.Find("12")
	if !ok {
		t.Fatalf("普通会话行未找到插件徽标 12，texts=%q", tester.Texts())
	}
	assertCenteredInRow(t, "普通会话行", "插件徽标文字", plainShell, badgeRect, tol)
	if ageRect, ok := tester.Find("4 分钟"); ok {
		assertCenteredInRow(t, "普通会话行", "更新时间文字", plainShell, ageRect, tol)
	} else {
		t.Fatalf("普通会话行未找到更新时间，texts=%q", tester.Texts())
	}

	// 2. 待审批 BorderWidth(1) 装饰行：按钮、倒计时胶囊文字、尾部问号图标与外框中轴一致。
	assertCenteredInRow(t, "待审批装饰行", "mainBtn", approvalShell, findAccessByRoleAndName(t, tester, ui.RoleButton, "待审批卡片任务 05:03"), tol)
	pillApprovalRect, ok := tester.Find("05:03")
	if !ok {
		t.Fatalf("待审批装饰行未找到 05:03 胶囊，texts=%q", tester.Texts())
	}
	assertCenteredInRow(t, "待审批装饰行", "倒计时胶囊文字", approvalShell, pillApprovalRect, tol)
	approvalTip := locales.In("zh-Hans").SidebarStatusApproval()
	helpRect, ok := tester.Find(approvalTip)
	if !ok {
		t.Fatalf("待审批装饰行未找到尾部问号图标 %q，texts=%q", approvalTip, tester.Texts())
	}
	assertCenteredInRow(t, "待审批装饰行", "尾部问号图标", approvalShell, helpRect, tol)

	// 3. 完成态 BorderWidth(1) 装饰行：按钮、完成耗时胶囊均居中，且与普通行内部偏移一致。
	assertCenteredInRow(t, "完成态装饰行", "mainBtn", doneShell, findAccessByRoleAndName(t, tester, ui.RoleButton, "已完成卡片任务"), tol)
	pillDoneRect, ok := tester.Find("02:27")
	if !ok {
		t.Fatalf("完成态装饰行未找到 02:27 胶囊，texts=%q", tester.Texts())
	}
	assertCenteredInRow(t, "完成态装饰行", "完成耗时胶囊文字", doneShell, pillDoneRect, tol)

	// 4. 悬停在待审批 BorderWidth(1) 装饰行上：置顶/归档/更多操作按钮与 shell 垂直居中。
	tester.MoveTo(ui.Point{X: approvalShell.X + 40, Y: rectCenterY(approvalShell)})
	tester.Frame()
	for _, label := range []string{
		locales.SidebarPinSessionLabel("待审批卡片任务 05:03"),
		locales.SidebarArchiveSessionLabel("待审批卡片任务 05:03"),
		locales.SidebarSessionActionsLabel("待审批卡片任务 05:03"),
	} {
		assertCenteredInRow(t, "待审批悬停态", label, approvalShell, findAccessByRoleAndName(t, tester, ui.RoleButton, label), tol)
	}

	// 5. 悬停在普通无边框行上：置顶/归档/更多操作按钮与 shell 垂直居中。
	tester.MoveTo(ui.Point{X: plainShell.X + 40, Y: rectCenterY(plainShell)})
	tester.Frame()
	for _, label := range []string{
		locales.SidebarPinSessionLabel("普通运行会话 English"),
		locales.SidebarArchiveSessionLabel("普通运行会话 English"),
		locales.SidebarSessionActionsLabel("普通运行会话 English"),
	} {
		assertCenteredInRow(t, "普通行悬停态", label, plainShell, findAccessByRoleAndName(t, tester, ui.RoleButton, label), tol)
	}

	// 6. 项目头行（静态与悬停操作按钮）：按钮、标题文字盒、新建与更多操作按钮与外框垂直居中。
	assertCenteredInRow(t, "项目行", "mainBtn", projShell, findAccessByRoleAndName(t, tester, ui.RoleButton, locales.SidebarProjectLabel("Plume 核心工程")), tol)
	projTitleRect, ok := tester.Find("Plume 核心工程")
	if !ok {
		t.Fatalf("项目行未找到标题文字盒「Plume 核心工程」，texts=%q", tester.Texts())
	}
	if projTitleRect.H > 18.5 {
		t.Errorf("紧凑单行标题盒应收口为 ~1.2 行高而非 1.45(20.3px)，实测 H=%.2f", projTitleRect.H)
	}
	assertCenteredInRow(t, "项目行", "标题文字盒", projShell, projTitleRect, tol)
	tester.MoveTo(ui.Point{X: projShell.X + 40, Y: rectCenterY(projShell)})
	tester.Frame()
	for _, label := range []string{
		locales.SidebarProjectNewSessionLabel("Plume 核心工程"),
		locales.SidebarProjectActionsLabel("Plume 核心工程"),
	} {
		assertCenteredInRow(t, "项目行悬停态", label, projShell, findAccessByRoleAndName(t, tester, ui.RoleButton, label), tol)
	}

	assertCleanRailSignals(t, tester)
}

func TestSidebarFullChromeRowsVerticalCentering(t *testing.T) {
	const tol float32 = 0.5

	reg := newShortcutTestRegistry(t)
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	a := &state.App{
		SidebarOpen: true,
		Projects: []project.Project{
			{ID: "p-1", Name: "Plume 核心工程", Path: "/tmp/plume"},
		},
		Sessions: []session.Summary{
			{ID: "s-loose", Title: "常规聊天会话", MessageCount: 1, UpdatedAt: now.Add(-3 * time.Minute).UnixMilli()},
		},
		SessionList: sidebarsess.NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	topNav := []string{state.SidebarTopNavHome}
	shortcuts := []string{state.SidebarShortcutExtensions, "scheduled", "gallery"}
	a.Prefs.SidebarTopNav = &topNav
	a.Prefs.SidebarShortcuts = &shortcuts
	sessHost := &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }}
	h := &Host{
		Projects:                      &projects.Host{Sessions: sessHost},
		Sessions:                      sessHost,
		IsSessionHighlightedInSidebar: func(string) bool { return false },
	}
	pal := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = true

	var borderedShell, borderedTitle ui.Element
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				BuildSidebar(a, h, 260, 1, 0)
				// 同窗独立验证 BorderWidth(1) 壳内的紧凑 PlumeScrollTextWithClear 标题文字盒与无边框行中心严格一致。
				ui.Column().Style(s.Width(240), s.Padding(8)).Children(func() {
					ui.Box().Key("border-probe-shell").Style(
						s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center),
						s.BorderWidth(1), s.BorderColor(pal.Warning), s.Radius(pal.RBtn),
					).Ref(&borderedShell).Children(func() {
						ui.ButtonBase().Key("border-probe-btn").Style(
							s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Padding(0, 8, 0, 10),
						).Label("外框按钮").Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
								borderedTitle = anim.PlumeScrollTextWithClear(
									"border-probe-title", "中英文混排标题 Probe", 14, theme.WeightRegular,
									func() s.Color { return pal.Ink },
									func() bool { return false },
									func() bool { return false },
									0, true,
								)
							})
						})
					})
				})
			})
		})
	}, 540, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. BorderWidth(1) 装饰壳内的标题文字盒严格居中且行高收口。
	assertCenteredInRow(t, "BorderWidth(1)探针行", "标题文字盒", borderedShell.Bounds(), borderedTitle.Bounds(), tol)
	if borderedTitle.Bounds().H > 18.5 {
		t.Errorf("BorderWidth(1) 探针行标题文字盒应使用紧凑单行高，实测 H=%.2f", borderedTitle.Bounds().H)
	}

	// 2. 顶部「新对话」行、快捷入口行（「定时任务」+ 徽标 "2"）垂直居中。
	newChatBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, locales.MenuNewChat())
	if newChatBtn.H != 32 {
		t.Errorf("新对话行高度应为 32，实测 %.2f", newChatBtn.H)
	}
	schedBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, "定时任务")
	if schedBtn.H != 30 {
		t.Errorf("快捷入口行高度应为 30，实测 %.2f", schedBtn.H)
	}
	if badge2, ok := tester.Find("2"); ok {
		assertCenteredInRow(t, "快捷入口行(定时任务)", "徽标胶囊", schedBtn, badge2, tol)
	} else {
		t.Fatalf("未找到定时任务徽标 2，texts=%q", tester.Texts())
	}

	// 3. 分组折叠头（「项目」与悬停新建/排序按钮）垂直居中。
	projSecBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, locales.SidebarSectionProjects())
	tester.MoveTo(ui.Point{X: projSecBtn.X + 24, Y: rectCenterY(projSecBtn)})
	tester.Frame()
	for _, label := range []string{locales.SidebarProjectListSettings(), locales.SidebarNewProject()} {
		assertCenteredInRow(t, "项目分组头悬停态", label, projSecBtn, findAccessByRoleAndName(t, tester, ui.RoleButton, label), tol)
	}

	// 4. 底部设置行与通知/换肤按钮垂直居中对齐。
	settingsBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, locales.SettingsTitle())
	notifyBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, locales.RailNotifications())
	skinBtn := findAccessByRoleAndName(t, tester, ui.RoleButton, locales.SkinStudioTitle())
	assertCenteredInRow(t, "底部控制栏", "通知按钮", settingsBtn, notifyBtn, tol)
	assertCenteredInRow(t, "底部控制栏", "换肤按钮", settingsBtn, skinBtn, tol)

	assertCleanRailSignals(t, tester)
}

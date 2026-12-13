package overlays

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type stubCmdKRailPlugin struct{}

func (p *stubCmdKRailPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-cmdk-rail",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubCmdKRailPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubCmdKRailPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubCmdKRailPlugin) RailPages(locales.Messages) []stateplugins.RailPageSpec {
	return []stateplugins.RailPageSpec{
		{ID: "scheduled", Title: "定时任务", Tooltip: "自动周期任务", Icon: icons.Clock, Order: 10},
	}
}
func (p *stubCmdKRailPlugin) BuildRailPage(locales.Messages, string, float32, float32) {
}

func TestCmdKPlacesGroupAndStudioSkinHidesThemeEntries(t *testing.T) {
	reg := stateplugins.NewRegistry()
	if err := reg.Register(&stubCmdKRailPlugin{}); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	skinActive := false
	a := &state.App{
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		OverlayCoreHost: OverlayCoreHost{
			HasActiveStudioSkin: func() bool { return skinActive },
		},
		SessionActionsHost: SessionActionsHost{
			ProjectNameForSession: func(session.Summary) string { return "" },
		},
	}

	m := locales.In("zh-Hans")
	entries := CmdKEntries(a, h, m, "")

	var extEntry, railEntry, setEntry *CmdKEntry
	themeCount := 0
	for i := range entries {
		e := &entries[i]
		if e.Group == "去处" {
			switch e.ID {
			case "place-extensions":
				extEntry = e
			case "place-rail-scheduled":
				railEntry = e
			case "place-settings":
				setEntry = e
			}
		}
		if e.Group == m.CmdKGroupTheme() {
			themeCount++
		}
		if e.ID == "act-git-panel" && !strings.HasSuffix(e.Subtitle, "R") {
			t.Fatalf("Git 面板 Cmd+K 快捷键应更新为 R，实际=%q", e.Subtitle)
		}
	}
	if extEntry == nil || railEntry == nil || setEntry == nil {
		t.Fatalf("Cmd+K「去处」分组应收录扩展、插件活动栏页面与设置：ext=%v rail=%v set=%v", extEntry != nil, railEntry != nil, setEntry != nil)
	}
	if themeCount != 3 {
		t.Fatalf("未启用工坊皮肤时应显示 3 条主题切换项，实际=%d", themeCount)
	}

	// 执行「去处」入口动作。
	extEntry.Run()
	if !a.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatal("执行「扩展」入口应切换到扩展中心页")
	}
	railEntry.Run()
	if a.MainWindow().ActivePluginRailPage != "scheduled" || a.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatalf("执行插件页入口应打开 scheduled 并离开扩展页：page=%q ext=%v", a.MainWindow().ActivePluginRailPage, a.AgentRuntime.SidebarNav.IsExtensions())
	}
	setEntry.Run()
	if !a.Settings.SettingsOpen {
		t.Fatal("执行「设置」入口应打开设置页")
	}

	// 启用工坊皮肤后，隐藏浅色/深色/跟随系统 3 条主题切换项。
	skinActive = true
	entriesWithSkin := CmdKEntries(a, h, m, "")
	for _, e := range entriesWithSkin {
		if e.Group == m.CmdKGroupTheme() {
			t.Fatalf("工坊皮肤接管配色时应隐藏主题切换项，却发现 %+v", e)
		}
	}
}

func TestToastIconButtonsAndErrorTroubleshootDraft(t *testing.T) {
	var openedSID string
	a := &state.App{
		CurrentID: "s-cur",
		Prefs:     state.Preferences{ReduceMotion: "on"},
		Projects:  []project.Project{{ID: "proj-1", Name: "当前项目", Path: "/tmp/proj1"}},
		Sessions:  []session.Summary{{ID: "s-cur", Title: "会话", ProjectID: "proj-1", CWD: "/tmp/proj1"}},
	}
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			OpenSession: func(sid string) {
				openedSID = sid
				a.CurrentID = sid
			},
		},
	}

	var ctx *ui.Context
	tester := ui.NewTester(func() {
		ctx = ui.Current()
		BuildToastViewportAt(a, 20)
	}, 640, 320)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	PushTroubleshootErrorToast(a, h, "err-1", "上游鉴权失败", "Bearer secret_token_1234567890 sk-abcdefghijklmno https://alice:pass123@example.com/api")
	for _, pt := range a.PendingToasts {
		ctx.AddToast(pt)
	}
	a.PendingToasts = nil
	ctx.AddToast(ui.Toast{
		ID:     "ok-1",
		Title:  "已导出文件",
		Type:   "success",
		Action: "在文件夹中显示",
	})
	tester.Frame()
	tester.Frame()
	assertReactiveClean(t, tester)

	// 1. 动作区按钮均为 22×22 图标按钮且绝不挂 Tooltip。
	folderRect, ok := tester.Find("在文件夹中显示")
	if !ok {
		t.Fatalf("显式 Action Toast 应渲染纯图标按钮（Label=在文件夹中显示），all=%+v", tester.AccessAll())
	}
	if math.Abs(float64(folderRect.W-22)) > 0.5 || math.Abs(float64(folderRect.H-22)) > 0.5 {
		t.Fatalf("Toast 动作按钮应为 22×22 图标按钮，实际=%.2fx%.2f", folderRect.W, folderRect.H)
	}

	// 2. 无显式 Action 的错误 Toast 自动挂出 22×22「排查此错误」图标钮。
	troubleRect, ok := tester.Find("排查此错误")
	if !ok {
		t.Fatalf("错误型 Toast 应自动挂出「排查此错误」图标按钮，all=%+v", tester.AccessAll())
	}
	if math.Abs(float64(troubleRect.W-22)) > 0.5 || math.Abs(float64(troubleRect.H-22)) > 0.5 {
		t.Fatalf("错误排查按钮应为 22×22 图标按钮，实际=%.2fx%.2f", troubleRect.W, troubleRect.H)
	}

	// 3. 点击排查按钮：切到当前项目空白页并将脱敏错误摘要写入草稿。
	if err := tester.Click("排查此错误"); err != nil {
		t.Fatalf("点击「排查此错误」失败: %v", err)
	}
	tester.Frame()
	assertReactiveClean(t, tester)

	if openedSID != "" || a.CurrentID != "" {
		t.Fatalf("点击排查后应打开空白新对话页，actual opened=%q cur=%q", openedSID, a.CurrentID)
	}
	if a.Prefs.SelectedProjectID != "proj-1" {
		t.Fatalf("点击排查应保留当前项目 proj-1，actual=%q", a.Prefs.SelectedProjectID)
	}
	if !strings.Contains(a.Composer.Input, "上游鉴权失败") {
		t.Fatalf("排查草稿应包含错误摘要，got=%q", a.Composer.Input)
	}
	if strings.Contains(a.Composer.Input, "secret_token_1234567890") || strings.Contains(a.Composer.Input, "sk-abcdefghijklmno") || strings.Contains(a.Composer.Input, "alice:pass123") {
		t.Fatalf("排查草稿必须脱敏凭据信息，got=%q", a.Composer.Input)
	}
}

func TestCmdKPanelActionsLeaveStandalonePages(t *testing.T) {
	dir := t.TempDir()
	called := map[string]bool{}
	a := &state.App{
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", CWD: dir}},
	}
	h := &Host{
		OverlayCoreHost: OverlayCoreHost{
			OpenSkinStudio: func() { called["skin"] = true },
		},
		SessionActionsHost: SessionActionsHost{
			ProjectNameForSession: func(session.Summary) string { return "" },
		},
		PanelNavigationHost: PanelNavigationHost{
			TogglePanelKindShortcut: func(kind state.PanelTabKind) { called["term"] = kind == state.PanelTerminal },
			OpenFilesPanel:          func() { called["files"] = true },
			OpenGitPanel:            func() { called["git"] = true },
		},
	}
	v := newView(a, h)
	m := locales.In("zh-Hans")
	entries := v.cmdKEntries(m, "")
	byID := map[string]CmdKEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}

	for _, id := range []string{"act-panel", "act-files-panel", "act-git-panel"} {
		e, ok := byID[id]
		if !ok {
			t.Fatalf("Cmd+K 缺少预期动作 %q", id)
		}
		a.AgentRuntime.SidebarNav.SwitchTo("extensions")
		a.MainWindow().ActivePluginRailPage = "usage"
		e.Run()
		if a.AgentRuntime.SidebarNav.IsExtensions() || a.MainWindow().ActivePluginRailPage != "" {
			t.Fatalf("执行 Cmd+K 动作 %q 后必须离开扩展页与插件独立页：ext=%v rail=%q",
				id, a.AgentRuntime.SidebarNav.IsExtensions(), a.MainWindow().ActivePluginRailPage)
		}
	}
	skinEntry, ok := byID["act-skin-studio"]
	if !ok {
		t.Fatal("Cmd+K 缺少预期动作 act-skin-studio")
	}
	if skinEntry.Group != "去处" {
		t.Fatalf("换肤工坊改为弹窗后应归入去处分组，实际=%q", skinEntry.Group)
	}
	a.AgentRuntime.SidebarNav.SwitchTo("extensions")
	a.MainWindow().ActivePluginRailPage = "usage"
	skinEntry.Run()
	if !a.AgentRuntime.SidebarNav.IsExtensions() || a.MainWindow().ActivePluginRailPage != "usage" {
		t.Fatalf("打开换肤工坊弹窗不应强制离开当前独立页：ext=%v rail=%q",
			a.AgentRuntime.SidebarNav.IsExtensions(), a.MainWindow().ActivePluginRailPage)
	}
	for _, k := range []string{"term", "files", "git", "skin"} {
		if !called[k] {
			t.Fatalf("Cmd+K 动作 %q 未触发对应回调", k)
		}
	}
}

func TestLightboxAnnotateUsesExplicitFromBubbleAndValidatesRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideImg := filepath.Join(root, "inside.png")
	outsideImg := filepath.Join(outside, "escape.png")

	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.SetNRGBA(0, 0, color.NRGBA{R: 120, G: 180, B: 240, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(insideImg, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideImg, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotSrc string
	var gotFromBubble bool
	annotateCalls := 0
	a := &state.App{
		CurrentID: "s1",
	}
	h := &Host{
		OverlayCoreHost: OverlayCoreHost{
			OpenLightboxAnnotate: func(src string, fromBubble bool, _ string) {
				annotateCalls++
				gotSrc = src
				gotFromBubble = fromBubble
			},
		},
	}
	tester := ui.NewTester(func() {
		newView(a, h).buildImageLightbox()
	}, 900, 640)
	tester.SetLocale("zh-Hans")

	// 1. 生图画廊图片（Root == "" 且 FromBubble == false）：不得再因 Root == "" 误判为气泡图。
	a.OpenImageLightbox([]state.LightboxImage{{Title: "gallery.png", Path: insideImg, FromBubble: false}}, 0)
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if err := tester.Click("标注"); err != nil {
		t.Fatalf("点击标注按钮失败: %v", err)
	}
	tester.Frame()
	if annotateCalls != 1 || gotFromBubble {
		t.Fatalf("画廊图不应误判为气泡图：calls=%d fromBubble=%v", annotateCalls, gotFromBubble)
	}

	// 2. 气泡图片（FromBubble == true）：正确透传 fromBubble=true。
	a.OpenImageLightbox([]state.LightboxImage{{Title: "bubble.png", Path: insideImg, FromBubble: true}}, 0)
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if err := tester.Click("标注"); err != nil {
		t.Fatalf("点击气泡图标注失败: %v", err)
	}
	tester.Frame()
	if annotateCalls != 2 || !gotFromBubble {
		t.Fatalf("气泡图应透传 fromBubble=true：calls=%d fromBubble=%v", annotateCalls, gotFromBubble)
	}

	// 3. 携带 Root 的图片若 Path 越界出 Root：必须拦截并弹错，绝不调用 OpenLightboxAnnotate。
	a.PendingToasts = nil
	a.OpenImageLightbox([]state.LightboxImage{{Title: "escape.png", Path: outsideImg, Root: root, FromBubble: false}}, 0)
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if err := tester.Click("标注"); err != nil {
		t.Fatalf("点击越界图标注按钮失败: %v", err)
	}
	tester.Frame()
	if annotateCalls != 2 || len(a.PendingToasts) == 0 || a.PendingToasts[0].Type != "error" {
		t.Fatalf("越界 Root 路径必须被校验拦截并报错：calls=%d toasts=%+v gotSrc=%q", annotateCalls, a.PendingToasts, gotSrc)
	}
	assertReactiveClean(t, tester)
}

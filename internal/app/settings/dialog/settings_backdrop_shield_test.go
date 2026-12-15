// settings_backdrop_shield_test.go 回归验证真实设置主弹窗（含空闲 Prewarm、深浅主题切换、
// 左侧导航空白/右侧内容空白/标题区）与嵌套「添加模型供应商」二级弹窗的防点击穿透稳定性与无障碍动作洁净性。
package dialog_test

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

const settingsAccessActionPress uint8 = 1 << 0

func assertDialogRoleHasNoActionPress(t *testing.T, tt *ui.Tester, label string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleDialog, label)
	if !ok {
		t.Fatalf("未找到 RoleDialog(%q)，all=%+v", label, tt.AccessAll())
	}
	found := false
	for _, n := range tt.Access().Nodes {
		if n.Role == ui.RoleDialog && n.Label == label {
			found = true
			if uint8(n.Actions)&settingsAccessActionPress != 0 {
				t.Fatalf("RoleDialog(%q) 不应暴露 ActionPress，actions=%b", label, n.Actions)
			}
		}
	}
	if !found {
		t.Fatalf("Access 树中未找到 RoleDialog(%q)", label)
	}
	return info
}

func TestSettingsDialogAndNestedAddProviderBackdropShield(t *testing.T) {
	h := newSettingsHarness(t)
	defer h.tester.Close()
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.Theme = string(mygo.ThemeLight)

	// 1. 先推进超过空闲预热延迟（3s），触发真实的 Prewarm 预挂载并结束预热，
	//    验证经历 Prewarm 生命周期后再打开真实设置弹窗仍具备完整防穿透护盾。
	h.tester.Frame()
	h.tester.Advance(3200 * time.Millisecond)
	h.tester.Frame()
	h.tester.Frame()

	// 2. 打开设置主弹窗并切至「模型」分页。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecModels
	h.settle()

	m := locales.In("zh-Hans")
	settingsInfo := assertDialogRoleHasNoActionPress(t, h.tester, m.SettingsTitle())
	if settingsInfo.Bounds.W < 600 || settingsInfo.Bounds.H < 400 {
		t.Fatalf("设置主弹窗尺寸异常：%v", settingsInfo.Bounds)
	}

	// 3. 在设置主弹窗内点击左侧导航分组标题/留白、顶栏空白、右下角空白与边界内衬：均不得关闭设置弹窗。
	clickMainInside := func(stage string) {
		t.Helper()
		pts := []struct {
			name string
			pt   ui.Point
		}{
			{"标题栏右侧空白", ui.Point{X: settingsInfo.Bounds.X + settingsInfo.Bounds.W - 90, Y: settingsInfo.Bounds.Y + 22}},
			{"右侧内容底部留白", ui.Point{X: settingsInfo.Bounds.X + settingsInfo.Bounds.W - 32, Y: settingsInfo.Bounds.Y + settingsInfo.Bounds.H - 24}},
			{"左上角边框内衬", ui.Point{X: settingsInfo.Bounds.X + 6, Y: settingsInfo.Bounds.Y + 6}},
		}
		groupRect, okGroup := h.tester.Find("基础设置")
		if !okGroup {
			t.Fatalf("[%s] 找不到左侧导航分组静态标题「基础设置」", stage)
		}
		pts = append(pts, struct {
			name string
			pt   ui.Point
		}{"左侧导航分组静态标题区", ui.Point{X: groupRect.X + groupRect.W/2, Y: groupRect.Y + groupRect.H/2}})
		for _, tc := range pts {
			h.tester.ClickAt(tc.pt)
			h.tester.Frame()
			if !h.app.Settings.SettingsOpen {
				t.Fatalf("[%s] 点击设置主弹窗%s（%v）不应穿透关闭设置弹窗", stage, tc.name, tc.pt)
			}
		}
	}
	clickMainInside("浅色初始态")

	// 4. 动态切换深色/浅色主题触发 theme.StyleOf 重算后，再次点击主弹窗空白区仍不关闭。
	h.app.appearanceHost.SetThemeSource(mygo.ThemeDark)
	h.settle()
	clickMainInside("深色主题切换后")

	h.app.appearanceHost.SetThemeSource(mygo.ThemeLight)
	h.settle()
	clickMainInside("切回浅色主题后")

	// 5. 点击真实「添加供应商」按钮打开嵌套二级弹窗「添加模型供应商」。
	if err := h.tester.Click(m.ModelSettingsAddProvider()); err != nil {
		t.Fatalf("点击添加供应商按钮失败：%v，texts=%v", err, h.tester.Texts())
	}
	h.settle()
	if h.app.Settings.SettingsModels.AddModal == nil {
		t.Fatal("点击添加供应商后应打开 AddProvider 二级弹窗")
	}

	addInfo := assertDialogRoleHasNoActionPress(t, h.tester, m.ProviderAddTitle())

	// 校验对照按钮（取消）确实暴露 ActionPress，避免无障碍断言假阳性。
	cancelFound := false
	for _, n := range h.tester.Access().Nodes {
		if n.Role == ui.RoleButton && n.Label == m.CommonCancel() {
			cancelFound = true
			if uint8(n.Actions)&settingsAccessActionPress == 0 {
				t.Fatalf("二级弹窗取消按钮应暴露 ActionPress，actions=%b", n.Actions)
			}
		}
	}
	if !cancelFound {
		t.Fatalf("未找到二级弹窗取消按钮 %q", m.CommonCancel())
	}

	// 6. 点击二级弹窗标题、表单标签空白与底部按钮栏左侧空白（含深浅主题切换后）：均不关闭任一弹窗。
	clickChildInside := func(stage string) {
		t.Helper()
		pts := []struct {
			name string
			pt   ui.Point
		}{
			{"二级弹窗顶部内衬", ui.Point{X: addInfo.Bounds.X + 12, Y: addInfo.Bounds.Y + 12}},
			{"二级弹窗右侧边距空白", ui.Point{X: addInfo.Bounds.X + addInfo.Bounds.W - 10, Y: addInfo.Bounds.Y + addInfo.Bounds.H/2}},
			{"二级弹窗底部 Spacer 空白", ui.Point{X: addInfo.Bounds.X + 48, Y: addInfo.Bounds.Y + addInfo.Bounds.H - 32}},
		}
		if titleRect, ok := h.tester.Find(m.ProviderAddTitle()); ok {
			pts = append(pts, struct {
				name string
				pt   ui.Point
			}{"二级弹窗标题文本", ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2}})
		}
		for _, tc := range pts {
			h.tester.ClickAt(tc.pt)
			h.tester.Frame()
			if h.app.Settings.SettingsModels.AddModal == nil || !h.app.Settings.SettingsOpen {
				t.Fatalf("[%s] 点击%s（%v）不应关闭二级弹窗或设置主弹窗：childOpen=%v settingsOpen=%v",
					stage, tc.name, tc.pt, h.app.Settings.SettingsModels.AddModal != nil, h.app.Settings.SettingsOpen)
			}
		}
	}
	clickChildInside("二级弹窗浅色态")

	h.app.appearanceHost.SetThemeSource(mygo.ThemeDark)
	h.settle()
	clickChildInside("二级弹窗切换深色后")

	// 7. 点击二级弹窗外部暗幕：仅关闭「添加模型供应商」，底下的设置主弹窗必须保持打开！
	childBackdropPt := ui.Point{X: settingsInfo.Bounds.X + 24, Y: settingsInfo.Bounds.Y + 24}
	h.tester.Press(childBackdropPt, 0)
	h.tester.Release(childBackdropPt)
	h.settle()
	if h.app.Settings.SettingsModels.AddModal != nil {
		t.Fatal("点击二级弹窗外部暗幕应关闭添加模型供应商弹窗")
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("点击二级弹窗外部暗幕绝不应穿透关闭底层设置主弹窗")
	}

	// 8. 二级弹窗关闭后，再点设置主弹窗内部空白仍不关闭；点击最外层暗幕 (8, 8) 正常关闭设置。
	clickMainInside("二级弹窗关闭后")

	h.tester.Press(ui.Point{X: 8, Y: 8}, 0)
	h.tester.Release(ui.Point{X: 8, Y: 8})
	h.settle()
	if h.app.Settings.SettingsOpen {
		t.Fatal("点击设置主弹窗外部暗幕 (8, 8) 应关闭设置主弹窗")
	}
	_ = kit.DomainSettings
	assertCleanDialogTestSignals(t, h.tester)
}

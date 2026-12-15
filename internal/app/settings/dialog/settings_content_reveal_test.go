// settings_content_reveal_test.go 验证设置页切换方向推导与原生 WKWebView 页面识别守卫。
package dialog

import (
	"testing"

	"plume/internal/app/state"
)

func TestSettingsSectionSwitchDirAndWebViewGuard(t *testing.T) {
	if got := settingsSectionSwitchDir(state.SecGeneral, state.SecGeneral); got != 0 {
		t.Fatalf("同页切换方向应为 0，实际=%d", got)
	}
	if got := settingsSectionSwitchDir(state.SecGeneral, state.SecAppearance); got != 1 {
		t.Fatalf("向下切设置页应返回 +1，实际=%d", got)
	}
	if got := settingsSectionSwitchDir(state.SecStorage, state.SecGeneral); got != -1 {
		t.Fatalf("向上切设置页应返回 -1，实际=%d", got)
	}
	if got := settingsSectionSwitchDir(state.SecGeneral, state.SettingsSectionID("ext-settings:demo")); got != 1 {
		t.Fatalf("切入外部插件设置页应返回 +1，实际=%d", got)
	}
	if got := settingsSectionSwitchDir(state.SettingsSectionID("ext-settings:demo"), state.SecGeneral); got != -1 {
		t.Fatalf("从外部插件设置页切回顶部应返回 -1，实际=%d", got)
	}

	if !isHTMLWebViewSettingsSection(state.SecUsage) {
		t.Fatalf("SecUsage 应被识别为原生 WKWebView 设置页")
	}
	if !isHTMLWebViewSettingsSection(state.SettingsSectionID("ext-settings:demo")) {
		t.Fatalf("ext-settings: 前缀应被识别为原生 WKWebView 设置页")
	}
	for _, sec := range []state.SettingsSectionID{state.SecGeneral, state.SecAppearance, state.SecModels, state.SecPlugins, state.SecStorage} {
		if isHTMLWebViewSettingsSection(sec) {
			t.Fatalf("原生 MyGo 设置页 %q 不应被误判为 WKWebView 页", sec)
		}
	}
}

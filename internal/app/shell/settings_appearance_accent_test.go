package shell

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	chatmd "plume/internal/app/chat/markdown"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/appearance"
)

func TestBatch3AccentHexCompatPresetsAndFonts(t *testing.T) {
	// 老配置仅有 accent 下标时经加载边界无损升级至浅/深单轨强调色。
	pLegacy := state.DefaultPreferences()
	if upgraded, err := state.UpgradeRawPreferences([]byte(`{"accent":2}`), &pLegacy); err != nil || !upgraded {
		t.Fatalf("历史 accent 下标升级失败：upgraded=%v err=%v", upgraded, err)
	}
	if pLegacy.ResolvedAccentColorFor(false) != setdialog.AccentPresets[2].Color || pLegacy.ResolvedAccentColorFor(true) != setdialog.AccentPresets[2].Color {
		t.Fatalf("历史 Accent 下标 2 应映射到对应预设色：light=%+v dark=%+v", pLegacy.ResolvedAccentColorFor(false), pLegacy.ResolvedAccentColorFor(true))
	}
	// 旧字段 accentColor 优先于历史 accent 下标。
	pCustom := state.DefaultPreferences()
	if upgraded, err := state.UpgradeRawPreferences([]byte(`{"accent":2,"accentColor":"#FF5500"}`), &pCustom); err != nil || !upgraded {
		t.Fatalf("自定义 accentColor 升级失败：upgraded=%v err=%v", upgraded, err)
	}
	if pCustom.ResolvedAccentColorFor(false) != s.Hex("#FF5500") || pCustom.ResolvedAccentColorFor(true) != s.Hex("#FF5500") {
		t.Fatalf("自定义 AccentColor 应优先于下标：light=%+v dark=%+v", pCustom.ResolvedAccentColorFor(false), pCustom.ResolvedAccentColorFor(true))
	}

	// withHanFallback 应在 monospace 之前插入跨平台中文字体回退且不重复。
	stack := state.WithHanFallback(`"JetBrains Mono", ui-monospace, Menlo, monospace`)
	if !strings.Contains(stack, `"PingFang SC"`) || !strings.Contains(stack, `"Microsoft YaHei UI"`) {
		t.Fatalf("withHanFallback 应补入中文回退字体：%s", stack)
	}
	if strings.Index(stack, `"PingFang SC"`) > strings.LastIndex(stack, "monospace") {
		t.Fatalf("中文字体回退应排在 monospace 之前：%s", stack)
	}
	if again := state.WithHanFallback(stack); again != stack {
		t.Fatalf("withHanFallback 应幂等：%q vs %q", stack, again)
	}
}

func TestBatch3AppearanceThemeColorPopoverAndSkinReadOnly(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(true)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.settle()

	for _, want := range []string{"深色主题", "配色预设", "背景色", "前景色", "UI 字体", "代码字体"} {
		if !h.tester.HasText(want) {
			t.Fatalf("外观页第 3 批缺少预期文案 %q", want)
		}
	}

	// 点选深色 Moss 配色预设，应独立写入深色强调色与深色背景/前景色，不污染浅色配置。
	if err := h.tester.Click("Moss"); err != nil {
		t.Fatalf("点击 Moss 预设失败：%v", err)
	}
	h.settle()
	if h.app.Prefs.AccentHexFor(true) != "#3ECF8E" || h.app.Prefs.DarkBackground != "#121614" || h.app.Prefs.DarkForeground != "#E6F2EC" {
		t.Fatalf("Moss 预设写入不完整：darkAccent=%q bg=%q fg=%q", h.app.Prefs.AccentHexFor(true), h.app.Prefs.DarkBackground, h.app.Prefs.DarkForeground)
	}

	// 打开强调色 Popover 取色器后点击设置窗外侧暗幕，必须只关取色器、不能误关设置弹窗！
	if err := h.tester.Click("强调色 color"); err != nil {
		t.Fatalf("点击强调色色块打开取色器失败：%v", err)
	}
	h.settle()
	if h.app.Settings.ColorPickerKey != "set-color-accent" || !setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog) {
		t.Fatalf("打开取色器后应登记为子浮层：key=%q childOverlay=%v", h.app.Settings.ColorPickerKey, setdialog.HasSettingsChildOverlay(&h.app.App, &h.app.settings.dialog))
	}
	h.tester.ClickAt(ui.Point{X: 8, Y: 8})
	h.settle()
	if !h.app.Settings.SettingsOpen {
		t.Fatal("打开取色浮层时点击设置外侧暗幕误关了整个设置弹窗")
	}
	if h.app.Settings.ColorPickerKey != "" {
		t.Fatalf("点击外侧后应关闭取色浮层，实际 key=%q", h.app.Settings.ColorPickerKey)
	}

	// 激活插件外观覆写后，配色区应进入只读态并展示当前皮肤名，且保留用户原偏好。
	view, err := h.app.Appearance.Service.SetRuntimeOverride("com.plumeai.skin-studio", appearance.ResolvedSkin{
		ID:   "dark-clawd",
		Name: "Clawd 深色",
		Base: "dark",
		Colors: map[string]string{
			"root":       "#1E1E1C",
			"shell":      "#262624",
			"sidebar":    "#1F1F1D",
			"card":       "#2E2E2B",
			"ink":        "#EDEBE6",
			"ink-muted":  "#ABA9A2",
			"ink-faint":  "#7A7872",
			"accent":     "#DA7756",
			"accent-dim": "#472C22",
			"line":       "#3A3A36",
		},
	})
	if err != nil {
		t.Fatalf("激活运行期皮肤覆写失败：%v", err)
	}
	appearancehost.CommitView(&h.app.App, &h.app.appearanceHost, view, true)
	h.settle()
	if !h.tester.HasText("当前皮肤") {
		t.Fatal("皮肤激活时预设行应切换为「当前皮肤」只读展示")
	}
	if h.app.Prefs.AccentHexFor(true) != "#3ECF8E" {
		t.Fatalf("激活皮肤不应覆写用户原有自定义强调色，实际=%q", h.app.Prefs.AccentHexFor(true))
	}
	if err := appearancehost.ClearSkinOverride(&h.app.App, &h.app.appearanceHost); err != nil {
		t.Fatalf("清除皮肤覆写失败：%v", err)
	}
	h.settle()

	// 自定义代码字体应同步进入 Markdown 主题。
	h.app.Prefs.CodeFont = `"JetBrains Mono", ui-monospace, Menlo, monospace`
	th := chatmd.ReplyMarkdownTheme(&h.app.App, kit.PlumePalette(true, s.Hex("#3ECF8E"), 0.6))
	if !strings.Contains(th.CodeFont, `"JetBrains Mono"`) || !strings.Contains(th.CodeFont, `"PingFang SC"`) {
		t.Fatalf("Markdown 主题未同步自定义代码字体与中文回退：%q", th.CodeFont)
	}
}

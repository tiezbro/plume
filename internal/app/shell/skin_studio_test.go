package shell

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	chattools "plume/internal/app/chat/tools"
	deskbridge "plume/internal/app/desktop/bridge"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func TestSkinStudioModalGalleryApplySaveImportRemoveAndAI(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)

	var copiedText string
	h.app.Host.WriteClipboardText = func(s string) { copiedText = s }
	h.app.Signals.Notify()
	h.settle()

	// 1. 通过顶栏「搜索」打开 Cmd+K 命令面板并点击「换肤工坊」，以模态弹窗打开（不展开右侧边面板）。
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("click top search button failed: %v", err)
	}
	h.settle()
	if err := h.tester.Click("换肤工坊"); err != nil {
		t.Fatalf("click Cmd+K skin studio entry failed: %v", err)
	}
	h.settle()
	if !h.app.SkinStudio.DialogOpen {
		t.Fatal("expected skin studio modal dialog open")
	}
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("opening skin studio modal must not open side panel")
	}
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("skin studio modal open must report HasModalBackdropOpen=true")
	}
	for _, want := range []string{"换肤工坊", "配色皮肤", "系统外观", "Clawd 浅色", "晴空", "保存当前皮肤"} {
		if !h.tester.HasText(want) {
			t.Fatalf("expected skin studio modal text %q in %q", want, h.tester.Texts())
		}
	}

	// 2. 应用带 160° 外圈渐变的色调预设「晴空」：不改写用户主题偏好，且生成带 backdrop 的 SkinOverride。
	if err := h.tester.Click("应用「晴空」"); err != nil {
		t.Fatalf("click apply Clear Sky failed: %v", err)
	}
	h.settle()
	active, ok := panelskinstudio.ActiveStudioSkin(&h.app.App)
	if !ok || active.ID != "light-tone-sky" {
		t.Fatalf("want active skin light-tone-sky, got ok=%v id=%q", ok, active.ID)
	}
	if h.app.Prefs.Theme != string(mygo.ThemeLight) {
		t.Fatalf("applying studio skin must not overwrite user theme pref, got %q", h.app.Prefs.Theme)
	}
	ov := panelskinstudio.ActiveSkinOverride(&h.app.App)
	if ov == nil || !ov.HasBackdrop {
		t.Fatalf("expected backdrop gradient override for tone skin, got %+v", ov)
	}

	// 3. 复制「晴空」配色 JSON：必须是无 id/builtin 的合法纯皮肤数据。
	if err := h.tester.Click("复制「晴空」的配色 JSON"); err != nil {
		t.Fatalf("click copy skin json failed: %v", err)
	}
	h.settle()
	if strings.TrimSpace(copiedText) == "" {
		t.Fatal("expected copied skin json to be written to clipboard")
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(copiedText), &rawMap); err != nil {
		t.Fatalf("copied json invalid: %v", err)
	}
	if _, hasID := rawMap["id"]; hasID {
		t.Fatalf("exported skin json must not include internal id field: %s", copiedText)
	}
	if _, err := skinstudio.ParseSkinMap(rawMap); err != nil {
		t.Fatalf("exported skin json failed ParseSkinMap: %v", err)
	}

	// 4. 滚到底部并保存当前皮肤副本：数量增至 13，激活新副本。
	h.app.SkinStudio.Scroll.ScrollTo(0, 600)
	h.settle()
	if err := h.tester.Click("保存当前皮肤"); err != nil {
		t.Fatalf("click save current skin failed: %v", err)
	}
	h.settle()
	if !h.app.SkinStudio.SaveDialogOpen {
		t.Fatal("expected save dialog open")
	}
	h.app.SkinStudio.SaveName = "清晨晴空定制"
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("保存副本"); err != nil {
		t.Fatalf("click save copy submit failed: %v", err)
	}
	h.settle()
	if h.app.SkinStudio.SaveDialogOpen {
		t.Fatal("save dialog should close after saving")
	}
	savedSkin, ok := panelskinstudio.ActiveStudioSkin(&h.app.App)
	if !ok || savedSkin.Builtin || savedSkin.Name != "清晨晴空定制" {
		t.Fatalf("expected active custom copy 清晨晴空定制, got %+v (ok=%v)", savedSkin, ok)
	}
	if len(h.app.SkinStudio.View.Skins) != 13 {
		t.Fatalf("want 13 skins after saving copy, got %d", len(h.app.SkinStudio.View.Skins))
	}

	// 5. 删除当前自定义副本：弹出确认框，确认后恢复原外观。
	h.app.SkinStudio.Scroll.ScrollTo(0, 600)
	h.settle()
	if err := h.tester.Click("删除「清晨晴空定制」"); err != nil {
		t.Fatalf("click delete custom skin failed: %v", err)
	}
	h.settle()
	if h.app.SkinStudio.RemoveConfirm == nil {
		t.Fatal("expected remove confirmation dialog open")
	}
	if err := h.tester.Click("删除作品"); err != nil {
		t.Fatalf("click confirm remove failed: %v", err)
	}
	h.settle()
	if _, stillActive := panelskinstudio.ActiveStudioSkin(&h.app.App); stillActive {
		t.Fatal("deleting active custom skin should restore original appearance")
	}
	if len(h.app.SkinStudio.View.Skins) != 12 {
		t.Fatalf("want 12 skins after deleting custom copy, got %d", len(h.app.SkinStudio.View.Skins))
	}

	// 6. 滚回顶部，导入别人分享的皮肤（先测低对比度报错，再测合法 JSON 导入并应用）。
	h.app.SkinStudio.Scroll.ScrollTo(0, 0)
	h.settle()
	if err := h.tester.Click("导入别人分享的皮肤"); err != nil {
		t.Fatalf("click import button failed: %v", err)
	}
	h.settle()
	if !h.app.SkinStudio.ImportDialogOpen {
		t.Fatal("expected import dialog open")
	}
	h.app.SkinStudio.ImportSource = `{"name":"坏对比","base":"light","colors":{"bgRoot":"#FFFFFF","bgMain":"#FFFFFF","bgSidebar":"#FFFFFF","bgElevated":"#FFFFFF","bgHover":"#FFFFFF","bgActive":"#FFFFFF","textPrimary":"#F0F0F0","textSecondary":"#F0F0F0","textTertiary":"#F0F0F0","accent":"#0000FF","accentDim":"#EEEEEE","border":"#DDDDDD"}}`
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("文字与背景太接近") {
		t.Fatalf("expected low contrast error in import dialog: %q", h.tester.Texts())
	}

	rawMap["name"] = "分享的晴空"
	validJSON, _ := json.Marshal(rawMap)
	h.app.SkinStudio.ImportSource = string(validJSON)
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("导入并应用"); err != nil {
		t.Fatalf("click import and apply failed: %v", err)
	}
	h.settle()
	imp, ok := panelskinstudio.ActiveStudioSkin(&h.app.App)
	if !ok || imp.Name != "分享的晴空" {
		t.Fatalf("expected imported skin 分享的晴空 active, got %+v (ok=%v)", imp, ok)
	}

	// 7. 导入子弹窗打开时按 Escape 仅关闭子弹窗，不误关换肤工坊主弹窗。
	if err := h.tester.Click("导入别人分享的皮肤"); err != nil {
		t.Fatalf("re-open import dialog failed: %v", err)
	}
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SkinStudio.ImportDialogOpen || !h.app.SkinStudio.DialogOpen {
		t.Fatalf("Escape 应仅关闭导入子弹窗并保持换肤工坊主弹窗开启：import=%v dialog=%v", h.app.SkinStudio.ImportDialogOpen, h.app.SkinStudio.DialogOpen)
	}

	// 8. 一键「让 AI 设计皮肤」：写入提示词草稿到输入框并自动关闭换肤工坊弹窗，让用户立即看到输入框。
	if err := h.tester.Click("让 AI 设计皮肤"); err != nil {
		t.Fatalf("click ai design button failed: %v", err)
	}
	h.settle()
	if !strings.Contains(h.app.Composer.Input, "skin_studio_theme") {
		t.Fatalf("expected AI design prompt in composer input, got %q", h.app.Composer.Input)
	}
	if h.app.SkinStudio.DialogOpen {
		t.Fatal("点击「让 AI 设计皮肤」后应关闭换肤工坊弹窗以聚焦输入框")
	}

	// 9. 打开设置「外观」页，确认显示换肤工坊接管横幅，且点击「打开换肤工坊」能关闭设置并打开换肤工坊弹窗。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("分享的晴空") {
		t.Fatalf("expected appearance settings banner naming active skin: %q", h.tester.Texts())
	}
	if err := h.tester.Click("打开换肤工坊"); err != nil {
		t.Fatalf("click open skin studio from appearance settings failed: %v", err)
	}
	h.settle()
	if h.app.Settings.SettingsOpen || !h.app.SkinStudio.DialogOpen {
		t.Fatalf("从外观设置打开换肤工坊应关闭设置并开启弹窗：settings=%v dialog=%v", h.app.Settings.SettingsOpen, h.app.SkinStudio.DialogOpen)
	}

	// 10. 点击「系统外观：深色」：先撤下工坊皮肤，再改用户主题偏好为 dark。
	if err := h.tester.Click("深色"); err != nil {
		t.Fatalf("click system dark theme failed: %v", err)
	}
	h.settle()
	if _, stillActive := panelskinstudio.ActiveStudioSkin(&h.app.App); stillActive {
		t.Fatal("choosing system theme must release studio skin")
	}
	if h.app.Prefs.Theme != string(mygo.ThemeDark) {
		t.Fatalf("expected user theme pref switched to dark, got %q", h.app.Prefs.Theme)
	}

	// 11. 关闭按钮、Escape 与点击外侧暗幕均可正常关闭弹窗。
	if err := h.tester.Click(locales.In("zh-Hans").SettingsCloseTooltip()); err != nil {
		t.Fatalf("click skin studio close button failed: %v", err)
	}
	h.settle()
	if h.app.SkinStudio.DialogOpen {
		t.Fatal("点击关闭按钮后应关闭换肤工坊弹窗")
	}
	// 移开指针离开关闭按钮坐标，避免重开弹窗 3 秒 settle 后原生 Tooltip 弹出拦截首次 Escape。
	h.tester.MoveTo(ui.Point{X: 10, Y: 10})
	panelskinstudio.OpenSkinStudio(&h.app.App, &h.app.panels.skinstudio)
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SkinStudio.DialogOpen {
		t.Fatal("按 Escape 后应关闭换肤工坊弹窗")
	}
	panelskinstudio.OpenSkinStudio(&h.app.App, &h.app.panels.skinstudio)
	h.settle()
	h.tester.ClickAt(ui.Point{X: 8, Y: 8})
	h.settle()
	if h.app.SkinStudio.DialogOpen {
		t.Fatal("点击外侧暗幕后应关闭换肤工坊弹窗")
	}
}

func TestSkinStudioAgentToolLiveSyncAndFormatting(t *testing.T) {
	h := newHarness(t)
	h.settle()

	tool, ok := h.app.RT.Agent.Registry().Lookup(skinstudio.ToolName)
	if !ok || tool == nil {
		t.Fatalf("expected %q registered in agent registry", skinstudio.ToolName)
	}

	// 通过 Agent 工具新建并立即应用深色皮肤，验证主界面实时同步生效。
	args := `{"action":"apply","name":"AI 夜空","base":"dark","colors":{"bgRoot":"#0B1020","bgMain":"#0F1629","bgSidebar":"#131C33","bgElevated":"#18223C","bgHover":"#202C4C","bgActive":"#29375C","textPrimary":"#EEF3FF","textSecondary":"#B7C4E0","textTertiary":"#8E9EC2","accent":"#5B9BFF","accentDim":"#1B2F59","border":"#243154"}}`
	out := tool.Execute(context.Background(), nil, json.RawMessage(args))
	if out.IsError {
		t.Fatalf("skin_studio_theme apply failed: %s", out.Content)
	}
	h.applyUntil("AI 皮肤同步", func() bool {
		active, ok := panelskinstudio.ActiveStudioSkin(&h.app.App)
		return ok && active.Name == "AI 夜空" && active.Base == "dark"
	})
	h.settle()

	// 验证对话工具行标签与语义图标对齐旧版。
	if chattools.ToolSemanticIcon(skinstudio.ToolName) != icons.Palette {
		t.Fatal("expected skin_studio_theme semantic icon to be iconPalette")
	}
	m := locales.In("zh-Hans")
	tc := &state.ToolCallEntry{Name: skinstudio.ToolName, Input: json.RawMessage(args), Done: true}
	lbl := chattools.FormatToolCallLabelFor(m, tc, false, "")
	if lbl.Verb != m.SkinStudioToolVerb() || lbl.Subject != "AI 夜空" {
		t.Fatalf("unexpected tool label: %+v", lbl)
	}

	// 验证旧版持久化残留的 skin-studio 面板标签恢复时被安全忽略，不打开损坏的侧边面板。
	h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{
		"legacy-sess": {Open: true, Tabs: []state.SavedPanelTab{{Kind: "skin-studio"}}},
	}
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "legacy-sess"})
	snap := h.app.panelCtrl.LayoutSnapshot("legacy-sess")
	if h.app.panelCtrl.IsPanelOpen() || len(snap.Tabs) != 0 {
		t.Fatalf("legacy skin-studio panel tab should be skipped on restore, got open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(snap.Tabs))
	}
}

func TestSkinStudioElectronLayoutParity(t *testing.T) {
	// 1. 自适应多列网格列数（对齐 CSS repeat(auto-fill, minmax(120px, 1fr)), gap: 12px, padding: 16px）。
	for _, tc := range []struct {
		width float32
		want  int
	}{
		{240, 1},
		{300, 2},
		{420, 3},
		{600, 4},
	} {
		if got := panelskinstudio.SkinStudioGridCols(tc.width); got != tc.want {
			t.Fatalf("skinStudioGridCols(%.0f) = %d, want %d", tc.width, got, tc.want)
		}
	}

	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.app.Signals.Notify()
	h.tester.SetDark(true)
	h.tester.Resize(1280, 900)
	panelskinstudio.OpenSkinStudio(&h.app.App, &h.app.panels.skinstudio)
	h.settle()

	// 2. 面板主体不渲染副标题说明，只保留「换肤工坊」标题。
	if h.tester.HasText("挑选配色与细粒度 token 皮肤") {
		t.Fatalf("Electron 版换肤工坊面板内不应渲染副标题描述")
	}

	// 3. 系统外观三态为紧邻标签的连通分段器，按钮无缝相邻且紧跟在「系统外观」右侧。
	lblRect, okLbl := h.tester.Find("系统外观")
	sysRect, okSys := h.tester.Find("跟随系统")
	lightRect, okLight := h.tester.Find("浅色")
	darkRect, okDark := h.tester.Find("深色")
	if !okLbl || !okSys || !okLight || !okDark {
		t.Fatalf("未找到系统外观分段器元素：lbl=%v sys=%v light=%v dark=%v", okLbl, okSys, okLight, okDark)
	}
	if gap := sysRect.X - (lblRect.X + lblRect.W); gap < 6 || gap > 28 {
		t.Fatalf("系统外观分段器应紧邻标签右侧，而非右对齐推到边缘：gap=%.1f lbl=%+v sys=%+v", gap, lblRect, sysRect)
	}
	if math.Abs(float64(lightRect.X-(sysRect.X+sysRect.W))) > 2 || math.Abs(float64(darkRect.X-(lightRect.X+lightRect.W))) > 2 {
		t.Fatalf("系统外观三态应为无缝连通分段器：sys=%+v light=%+v dark=%+v", sysRect, lightRect, darkRect)
	}

	// 4. 宽面板（600px）下 4 套皮肤排在同一行，且卡片高度约 122px（84px 缩略图 + 36px 名称栏 + 2px 描边）。
	c1, ok1 := h.tester.Find("应用「T3 Code 浅色」")
	c4, ok4 := h.tester.Find("应用「Clawd 深色」")
	if !ok1 || !ok4 {
		t.Fatalf("未找到皮肤卡片：c1=%v c4=%v", ok1, ok4)
	}
	if math.Abs(float64(c1.Y-c4.Y)) > 2 {
		t.Fatalf("600px 宽面板应为 4 列同行排布：c1=%+v c4=%+v", c1, c4)
	}
	if c1.H < 116 || c1.H > 128 {
		t.Fatalf("卡片高度应对齐 Electron ~120-122px：got=%.1f", c1.H)
	}

	// 5. 卡片名称左对齐（起始 X 距卡片左缘约 10px，不应居中）。
	nameRect, okName := h.tester.Find("T3 Code 浅色")
	if !okName {
		t.Fatal("未找到 T3 Code 浅色名称文本")
	}
	if leftInset := nameRect.X - c1.X; leftInset < 6 || leftInset > 18 {
		t.Fatalf("卡片名称应左对齐贴近 10px 左内距，而非居中：leftInset=%.1f card=%+v name=%+v", leftInset, c1, nameRect)
	}

	if dir := os.Getenv("PLUME_DUMP_VISUAL_DIR"); dir != "" {
		dumpSkinStudioPNG(t, filepath.Join(dir, "skin_modal_dark_1280x900.png"), h.tester.Image())

		h.app.SkinStudio.DialogOpen = false
		h.app.Prefs.Theme = string(mygo.ThemeLight)
		h.app.Signals.Notify()
		h.tester.SetDark(false)
		h.settle()
		dumpSkinStudioPNG(t, filepath.Join(dir, "main_light_rail_composer_1280x900.png"), h.tester.Image())

		panelskinstudio.OpenSkinStudio(&h.app.App, &h.app.panels.skinstudio)
		h.settle()
		dumpSkinStudioPNG(t, filepath.Join(dir, "skin_modal_light_1280x900.png"), h.tester.Image())

		sky := "light-tone-sky"
		panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &sky)
		h.settle()
		dumpSkinStudioPNG(t, filepath.Join(dir, "skin_modal_sky_1280x900.png"), h.tester.Image())

		h.tester.Resize(760, 560)
		h.settle()
		dumpSkinStudioPNG(t, filepath.Join(dir, "skin_modal_narrow_760x560.png"), h.tester.Image())

		h.tester.Resize(460, 620)
		h.settle()
		dumpSkinStudioPNG(t, filepath.Join(dir, "skin_modal_compact_460x620.png"), h.tester.Image())
	}
}

func dumpSkinStudioPNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if img == nil {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}

func TestSkinStudioSyncsNativeAppearanceWithoutMutatingThemePref(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Signals.Notify()
	h.tester.SetDark(false)

	var applied []mygo.ThemeSource
	baseApply := h.app.Host.ApplyThemeSource
	h.app.Host.ApplyThemeSource = func(src mygo.ThemeSource) {
		applied = append(applied, src)
		baseApply(src)
	}
	h.settle()
	applied = nil

	// 1. 浅色偏好下应用「Clawd 深色」：原生外观必须同步切深，且不覆写用户 Prefs.Theme。
	darkClawd := "dark-clawd"
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &darkClawd) {
		t.Fatal("apply dark-clawd failed")
	}
	h.settle()
	if h.app.Prefs.Theme != string(mygo.ThemeLight) {
		t.Fatalf("应用深色皮肤不得改写 Prefs.Theme，got=%q", h.app.Prefs.Theme)
	}
	if len(applied) != 1 || applied[0] != mygo.ThemeDark {
		t.Fatalf("应用 dark-clawd 应同步原生外观为 dark（且仅一次），got=%v", applied)
	}

	// 2. 撤下皮肤恢复默认：原生外观应还原回用户保存的 light。
	applied = nil
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, nil) {
		t.Fatal("restore default appearance failed")
	}
	h.settle()
	if len(applied) != 1 || applied[0] != mygo.ThemeLight {
		t.Fatalf("撤下皮肤后应将原生外观还原为 light，got=%v", applied)
	}

	// 3. 偏好为 system 时，切换 dark-clawd -> light-clawd -> 恢复默认，应依次同步 dark -> light -> system。
	h.app.Prefs.Theme = string(mygo.ThemeSystem)
	applied = nil
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &darkClawd) {
		t.Fatal("apply dark-clawd under system pref failed")
	}
	h.settle()
	lightClawd := "light-clawd"
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &lightClawd) {
		t.Fatal("apply light-clawd under system pref failed")
	}
	h.settle()
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, nil) {
		t.Fatal("restore system pref failed")
	}
	h.settle()
	wantSeq := []mygo.ThemeSource{mygo.ThemeDark, mygo.ThemeLight, mygo.ThemeSystem}
	if len(applied) != len(wantSeq) || applied[0] != wantSeq[0] || applied[1] != wantSeq[1] || applied[2] != wantSeq[2] {
		t.Fatalf("system 偏好下切换序列异常：got=%v want=%v", applied, wantSeq)
	}
	if h.app.Prefs.Theme != string(mygo.ThemeSystem) {
		t.Fatalf("system 偏好应保持不变，got=%q", h.app.Prefs.Theme)
	}

	// 4. 在浅色皮肤激活且 Prefs.Theme==light 时点击「系统外观：深色」，不得先闪切回 light 再切 dark。
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	sky := "light-tone-sky"
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &sky) {
		t.Fatal("apply light-tone-sky failed")
	}
	h.settle()
	applied = nil
	panelskinstudio.ChooseSkinStudioSystemTheme(&h.app.App, &h.app.panels.skinstudio, mygo.ThemeDark)
	h.settle()
	if len(applied) != 1 || applied[0] != mygo.ThemeDark {
		t.Fatalf("从浅色皮肤直接切系统深色应只触发一次 dark 同步，got=%v", applied)
	}
	if h.app.Prefs.Theme != string(mygo.ThemeDark) {
		t.Fatalf("选择系统深色后 Prefs.Theme 应为 dark，got=%q", h.app.Prefs.Theme)
	}

	// 5. AI 工具后台应用浅色自定义皮肤，应经 SetOnChange 同步原生外观为 light；删除该皮肤后还原回 dark。
	tool, ok := h.app.RT.Agent.Registry().Lookup(skinstudio.ToolName)
	if !ok || tool == nil {
		t.Fatalf("missing tool %q", skinstudio.ToolName)
	}
	applied = nil
	args := `{"action":"apply","name":"AI 浅色","base":"light","colors":{"bgRoot":"#F5F7FA","bgMain":"#FFFFFF","bgSidebar":"#EDF1F7","bgElevated":"#F8FAFC","bgHover":"#E4EAF2","bgActive":"#D9E2EE","textPrimary":"#1A2230","textSecondary":"#4A566B","textTertiary":"#647288","accent":"#2563EB","accentDim":"#DBEAFE","border":"#D8E0EB"}}`
	if out := tool.Execute(context.Background(), nil, json.RawMessage(args)); out.IsError {
		t.Fatalf("skin_studio_theme apply failed: %s", out.Content)
	}
	h.applyUntil("AI 浅色皮肤生效", func() bool {
		sk, active := panelskinstudio.ActiveStudioSkin(&h.app.App)
		return active && sk.Name == "AI 浅色"
	})
	h.settle()
	if len(applied) != 1 || applied[0] != mygo.ThemeLight {
		t.Fatalf("AI 工具应用浅色皮肤应同步原生外观为 light，got=%v", applied)
	}
	customSkin, _ := panelskinstudio.ActiveStudioSkin(&h.app.App)
	applied = nil
	if _, err := h.app.SkinStudio.Store.Remove(customSkin.ID); err != nil {
		t.Fatalf("remove custom skin failed: %v", err)
	}
	h.applyUntil("删除自定义皮肤后恢复", func() bool {
		_, active := panelskinstudio.ActiveStudioSkin(&h.app.App)
		return !active
	})
	h.settle()
	if len(applied) != 1 || applied[0] != mygo.ThemeDark {
		t.Fatalf("删除当前激活浅色皮肤后应还原原生外观为 dark，got=%v", applied)
	}

	// 6. 模拟重启恢复：磁盘已持久化 activeId=dark-clawd，而偏好是 light，启动初始化后原生外观应同步为 dark。
	if !panelskinstudio.ApplySkinStudioID(&h.app.App, &h.app.panels.skinstudio, &darkClawd) {
		t.Fatal("persist dark-clawd failed")
	}
	h.settle()
	restarted := newApp(h.app.DataDir, nil, statePreferencesWithTheme(mygo.ThemeLight), nil)
	t.Cleanup(restarted.close)
	var restartApplied []mygo.ThemeSource
	restarted.Host.ApplyThemeSource = func(src mygo.ThemeSource) {
		restartApplied = append(restartApplied, src)
	}
	panelskinstudio.SyncNativeAppearance(&restarted.App)
	if len(restartApplied) != 1 || restartApplied[0] != mygo.ThemeDark {
		t.Fatalf("重启加载持久化深色皮肤时应同步原生外观为 dark，got=%v", restartApplied)
	}
}

func statePreferencesWithTheme(src mygo.ThemeSource) state.Preferences {
	p := state.DefaultPreferences()
	p.Theme = string(src)
	return p
}

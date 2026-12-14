// settings_overlays.go 实现 V24 浏览器设置页的全部锚点下拉浮层（搜索引擎、默认缩放、Chrome 配置目录）
// 与二次确认模态弹窗（Chrome 登录态同步确认、清除内置浏览器站点数据确认，全响应式双语零重建）。
package browser

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *browserSettingsState) buildOverlays(r ui.Reader[theme.Palette]) {
	st.buildEnginePopover()
	st.buildZoomPopover()
	st.buildProfilePopover()
	st.buildSyncConfirmDialog(r)
	st.buildClearConfirmDialog(r)
}

func (st *browserSettingsState) buildEnginePopover() {
	overlay.PopoverHost(st.engineMenuOpenSig.Get, overlay.PopoverHostOptions{}, func() {
		overlay.Popover(overlay.PopoverSpec{
			Key:          "browser-engine-popover",
			Anchor:       st.engineAnchor,
			Placement:    overlay.PlacementBottom,
			Align:        overlay.AlignEnd,
			Width:        180,
			HandleEscape: true,
			Label:        locales.BrowserSettingsSearchEngineTitle,
			OnClose:      func() { st.setEngineMenuOpen(false) },
			Body: func(_ ui.Element) {
				for _, eng := range browserSettingsEngines {
					id := eng.id
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:              "browser-eng-" + id,
						Title:            eng.name,
						Selected:         func() bool { return st.engineSig.Get() == id },
						ReserveCheckSlot: true,
						OnClick:          func() { st.setSearchEngine(id) },
					})
				}
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "browser-eng-custom",
					Title:            "Custom URL",
					Selected:         func() bool { return st.engineSig.Get() == browserSettingsCustomEngineID },
					ReserveCheckSlot: true,
					OnClick:          func() { st.setSearchEngine(browserSettingsCustomEngineID) },
				})
			},
		})
	})
}

func (st *browserSettingsState) buildZoomPopover() {
	overlay.PopoverHost(st.zoomMenuOpenSig.Get, overlay.PopoverHostOptions{}, func() {
		overlay.Popover(overlay.PopoverSpec{
			Key:          "browser-zoom-popover",
			Anchor:       st.zoomAnchor,
			Placement:    overlay.PlacementBottom,
			Align:        overlay.AlignEnd,
			Width:        136,
			HandleEscape: true,
			Label:        locales.BrowserSettingsDefaultZoom,
			OnClose:      func() { st.setZoomMenuOpen(false) },
			Body: func(_ ui.Element) {
				for _, z := range browserSettingsZoomPresets {
					zoom := z
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:              fmt.Sprintf("browser-zoom-opt-%d", int(math.Round(zoom*100))),
						Title:            settingsFormatZoomPercent(zoom),
						Selected:         func() bool { return math.Abs(st.defaultZoomSig.Get()-zoom) < 0.01 },
						ReserveCheckSlot: true,
						OnClick:          func() { st.setDefaultZoom(zoom) },
					})
				}
			},
		})
	})
}

func (st *browserSettingsState) buildProfilePopover() {
	overlay.PopoverHost(st.profileMenuOpenSig.Get, overlay.PopoverHostOptions{}, func() {
		overlay.Popover(overlay.PopoverSpec{
			Key:          "browser-profile-popover",
			Anchor:       st.profileAnchor,
			Placement:    overlay.PlacementBottom,
			Align:        overlay.AlignEnd,
			Width:        210,
			HandleEscape: true,
			Label:        locales.BrowserSettingsChromeProfileTitle,
			OnClose:      func() { st.setProfileMenuOpen(false) },
			Body: func(_ ui.Element) {
				ui.DynamicOn(st.revSig.Get, func(_ uint64) {
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:              "browser-prof-auto",
						Title:            locales.BrowserSettingsChromeProfileAuto(),
						Selected:         func() bool { return st.chromeProfileSig.Get() == "" },
						ReserveCheckSlot: true,
						OnClick:          func() { st.setChromeProfile("") },
					})
					for _, prof := range st.settings.ChromeProfiles {
						dir := prof.Dir
						name := strings.TrimSpace(prof.DisplayName)
						if name == "" {
							name = dir
						}
						subtitle := ""
						if name != dir {
							subtitle = dir
						}
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:              "browser-prof-" + dir,
							Title:            name,
							Subtitle:         subtitle,
							Selected:         func() bool { return st.chromeProfileSig.Get() == dir },
							ReserveCheckSlot: true,
							OnClick:          func() { st.setChromeProfile(dir) },
						})
					}
				})
			},
		})
	})
}

func (st *browserSettingsState) buildSyncConfirmDialog(r ui.Reader[theme.Palette]) {
	ui.Show(st.syncConfirmOpenSig.Get, func() {
		buildSettingsConfirmModal(r, settingsConfirmModalSpec{
			backdropKey:  "browser-sync-backdrop",
			dialogKey:    "browser-sync-dialog",
			icon:         icons.ShieldAlert,
			iconColor:    theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning }),
			title:        locales.BrowserSettingsChromeSyncTitle,
			detail:       locales.BrowserSettingsChromeConfirm,
			cancelKey:    "browser-sync-cancel",
			cancelLabel:  locales.CommonCancel,
			confirmKey:   "browser-sync-ok",
			confirmLabel: locales.BrowserSettingsChromeAllow,
			confirmTone:  overlay.DialogTonePrimary,
			onCancel:     func() { st.setSyncConfirmOpen(false) },
			onConfirm:    st.confirmEnableChromeSync,
		})
	})
}

func (st *browserSettingsState) buildClearConfirmDialog(r ui.Reader[theme.Palette]) {
	ui.Show(st.clearConfirmOpenSig.Get, func() {
		buildSettingsConfirmModal(r, settingsConfirmModalSpec{
			backdropKey:  "browser-clear-backdrop",
			dialogKey:    "browser-clear-dialog",
			icon:         icons.Trash2,
			iconColor:    theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger }),
			title:        locales.BrowserSettingsClearDataConfirmTitle,
			detail:       locales.BrowserSettingsClearDataConfirmBody,
			cancelKey:    "browser-clear-cancel",
			cancelLabel:  locales.CommonCancel,
			confirmKey:   "browser-clear-ok",
			confirmLabel: locales.BrowserSettingsClearDataConfirmOk,
			confirmTone:  overlay.DialogToneDanger,
			onCancel:     func() { st.setClearConfirmOpen(false) },
			onConfirm:    st.confirmClearSiteData,
		})
	})
}

type settingsConfirmModalSpec struct {
	backdropKey  string
	dialogKey    string
	icon         *ui.SVG
	iconColor    func() s.Color
	title        func() string
	detail       func() string
	cancelKey    string
	cancelLabel  func() string
	confirmKey   string
	confirmLabel func() string
	confirmTone  overlay.DialogActionTone
	onCancel     func()
	onConfirm    func()
}

// buildSettingsConfirmModal 与 overlay.ConfirmDialog 保持像素一致的排版与按钮布局，
// 但全部标题、说明与按钮文案均走响应式 func() string，确保打开弹窗期间切换语言零重建。
func buildSettingsConfirmModal(r ui.Reader[theme.Palette], spec settingsConfirmModalSpec) {
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: spec.backdropKey,
		DialogKey:   spec.dialogKey,
		Label:       spec.title,
		OnClose:     spec.onCancel,
		Body: func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(theme.Space20, theme.Space20, 0, theme.Space20),
				s.Gap(theme.Space12),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(spec.icon).Style(
						s.Width(18), s.Height(18), s.TextColor(spec.iconColor), s.NoShrink(true),
					)
					ui.Text(spec.title).Style(
						s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
					)
				})
				ui.Text(spec.detail).Style(
					s.FontSize(theme.FontControl), s.LineHeight(1.5), s.TextColor(mutedCol),
				)
			})
			ui.Row().Style(
				s.Width(s.Fill), s.Wrap(true), s.Justify(s.End),
				s.Padding(theme.Space20), s.Gap(theme.Space8), s.Align(s.Center),
			).Children(func() {
				action.Button(action.ButtonSpec{
					Key:     spec.cancelKey,
					Label:   spec.cancelLabel,
					Tone:    action.ToneSecondary,
					Size:    action.SizeXL,
					OnClick: spec.onCancel,
				})
				overlay.DialogActionButton(
					spec.confirmKey,
					spec.confirmLabel,
					spec.confirmTone,
					false,
					spec.onConfirm,
				)
			})
		},
	})
}

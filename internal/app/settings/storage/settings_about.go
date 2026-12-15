// settings_about.go 渲染设置页「关于 Plume」主页面壳层（品牌信息、更新渠道/频率偏好、版本发布与运行环境）。
package storage

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/assets"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	aboutBrandLogoOnce sync.Once
	aboutBrandLogo     *ui.Bitmap
	mygoVersionOnce    sync.Once
	mygoVersionLabel   string
)

// AboutBrandLogoBitmap 返回已解码缓存的 Plume 应用品牌 Logo 位图。
func AboutBrandLogoBitmap() *ui.Bitmap {
	aboutBrandLogoOnce.Do(func() {
		if bmp, err := ui.DecodeBitmap(assets.BrandLogoPNG()); err == nil {
			aboutBrandLogo = bmp
		}
	})
	return aboutBrandLogo
}

func resolvedMyGoVersion() string {
	mygoVersionOnce.Do(func() {
		mygoVersionLabel = "v1.0.0-beta.8"
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, dep := range info.Deps {
				if dep.Path == "github.com/egoist/mygo" && dep.Version != "" {
					mygoVersionLabel = dep.Version
					break
				}
			}
		}
	})
	return mygoVersionLabel
}

func (a *view) buildAboutPage(m locales.Messages, locale string) {
	curVersion := ""
	if a.host.AppVersionString != nil {
		curVersion = a.host.AppVersionString()
	}

	freqHours := []int{0, 1, 4, 6, 8, 12, 24}
	freqLabels := []string{
		m.SettingsAboutUpdateFreqManual(), m.SettingsAboutUpdateFreqHours(1),
		m.SettingsAboutUpdateFreqHours(4), m.SettingsAboutUpdateFreqHours(6),
		m.SettingsAboutUpdateFreqHours(8), m.SettingsAboutUpdateFreqHours(12),
		m.SettingsAboutUpdateFreqHours(24),
	}
	currentFreqIdx := func() int {
		curHours := a.prefs.ResolvedUpdateCheckHours()
		for i, h := range freqHours {
			if h == curHours {
				return i
			}
		}
		return 3
	}

	channelValues := []string{state.UpdateChannelStable, state.UpdateChannelBeta}
	channelLabels := []string{m.UpdaterChannelStable(), m.UpdaterChannelBeta()}
	currentChannelIdx := func() int {
		if a.prefs.ResolvedUpdateChannel() == state.UpdateChannelBeta {
			return 1
		}
		return 0
	}

	r := theme.Reader()
	kit.SettingsPageHeader(table.PageHeaderSpec{
		Key:      "about-header",
		Icon:     icons.Info,
		Title:    func() string { return m.SettingsNavAbout() },
		Subtitle: func() string { return m.SettingsAboutSubtitle() },
	})
	kit.SettingsSectionBlock("Plume", func() {
		ui.Row().Key("about-brand-row").Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.Align(s.Center)).Children(func() {
			if logo := AboutBrandLogoBitmap(); logo != nil {
				ui.Image(logo).Fit(ui.Contain).Key("about-brand-logo").Style(
					s.Width(36), s.Height(36), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }),
				)
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				primitive.Text(primitive.TextSpec{
					FontSize: 14.5,
					Weight:   theme.WeightSemibold,
					Tone:     primitive.TextInk,
					Value:    func() string { return "Plume" },
				})
				primitive.Text(primitive.TextSpec{
					Size:  primitive.SizeCaption,
					Tone:  primitive.TextFaint,
					Value: func() string { return m.SettingsAboutBrandTagline() },
				})
			})
		})

		a.buildAboutUpdateRows(m, curVersion, locale)

		kit.SettingsRowIcon(icons.GitBranch, m.UpdaterChannelTitle(), m.UpdaterChannelDetail(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-update-channel",
				Label: m.UpdaterChannelTitle(),
				Value: func() string {
					_ = a.signals.Watch(kit.DomainSettings)
					return channelLabels[currentChannelIdx()]
				},
				Width: 148,
			})
			sel.Menu(func(menu *ui.Menu) {
				idx := currentChannelIdx()
				for i, lbl := range channelLabels {
					ch := channelValues[i]
					menu.Item(lbl).Checked(i == idx).OnClick(func() {
						if a.host.SetUpdateChannel != nil {
							a.host.SetUpdateChannel(ch)
							return
						}
						a.prefs.UpdateChannel = ch
						a.appHost.Upd.Channel = ch
						a.savePreferences()
						a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
					})
				}
			})
		})

		kit.SettingsRowIcon(icons.Clock, m.SettingsAboutUpdateFreqTitle(), m.SettingsAboutUpdateFreqDetail(), func() {
			sel := form.Select(form.SelectSpec{
				Key:   "set-update-freq",
				Label: m.SettingsAboutUpdateFreqTitle(),
				Value: func() string {
					_ = a.signals.Watch(kit.DomainSettings)
					return freqLabels[currentFreqIdx()]
				},
				Width: 148,
			})
			sel.Menu(func(menu *ui.Menu) {
				idx := currentFreqIdx()
				for i, lbl := range freqLabels {
					hours := freqHours[i]
					menu.Item(lbl).Checked(i == idx).OnClick(func() {
						a.prefs.UpdateCheckHours = state.IntPtr(hours)
						a.savePreferences()
						a.signals.Notify(kit.DomainSettings)
					})
				}
			})
		})

		kit.SettingsRowIcon(icons.ExternalLink, m.SettingsAboutReleasesTitle(), m.SettingsAboutReleasesDetail(), func() {
			kit.SettingsButton("open-releases", m.SettingsAboutReleasesButton(), func() {
				if err := mygo.Shell.OpenExternal("https://github.com/wJiaaa/plume/releases"); err != nil {
					a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				}
			})
		})

		kit.SettingsRow(m.SettingsAboutRuntimeTitle(), fmt.Sprintf("%s · %s/%s · MyGo %s", runtime.Version(), runtime.GOOS, runtime.GOARCH, resolvedMyGoVersion()), nil)
		kit.SettingsRow(m.SettingsAboutDataDirTitle(), a.dataDir, func() {
			kit.SettingsButton("show-data-dir", m.SettingsRevealInFinder(), func() { mygo.Shell.ShowItemInFolder(a.dataDir) })
		})
	})

	a.buildCurrentVersionNotesSection(m, curVersion, locale)
}

// locale_roundtrip_test.go 验证插件市场子包（目录卡片、来源卡片、详情页、Steward 代管及本地插件审阅弹窗）
// 在中文→英文→中文热切换时零重建（rootBuilds == 1）且零未追踪信号读取地原位更新。
package market

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestMarketLocaleRoundTripZeroRebuild(t *testing.T) {
	pal := testMarketPalette()
	zh := locales.In("zh-Hans")
	en := locales.In("en")

	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)

	pluginEntry := coremarket.Entry{
		ID:              "acme.steward",
		Kind:            coremarket.KindPlugin,
		Name:            "Acme Steward",
		Description:     "",
		Version:         "2.0.0",
		Author:          "Acme",
		Homepage:        "https://example.invalid",
		Category:        coremarket.UnfiledCategory,
		Runtime:         coremarket.RuntimeNode,
		ProtocolVersion: coremarket.ProtocolVersionV2,
		Permissions:     []string{"network"},
		Prompts:         []string{"Check workspace status"},
	}
	skillEntry := coremarket.Entry{
		ID:          "acme.skills",
		Kind:        coremarket.KindSkill,
		Name:        "Acme Skills",
		Description: "Skill bundle",
		Version:     "1.2.0",
		SkillsCount: 3,
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Loaded:       true,
		CatalogError: "offline",
		Entries:      []coremarket.Entry{pluginEntry, skillEntry},
		Installed: map[string]coremarket.InstalledItem{
			"acme.steward": {ID: "acme.steward", Kind: coremarket.KindPlugin, Name: "Acme Steward", Version: "1.0.0"},
		},
	}
	hub.OpenLocalUploadReview(stateext.LocalPluginPreview{
		SrcDir:          "/tmp/acme-local",
		ID:              "acme.local",
		Version:         "1.0.0",
		DisplayName:     "Acme Local",
		Runtime:         coremarket.RuntimeNode,
		ProtocolVersion: coremarket.ProtocolVersionV2,
		NetworkDomains:  []string{"api.acme.dev"},
		ProcessBinaries: []string{"git"},
		Observe:         "all",
		Manage:          "sessions",
		ManifestSHA256:  "deadbeef",
	})
	hub.OpenStewardConfirm("acme.steward", "Acme Steward")

	srcLocal := coremarket.ResolvedPluginSource{
		ID:      "acme.override",
		Origin:  coremarket.OriginLocal,
		Dir:     "/tmp/acme-override",
		Shadows: []string{"market:/tmp/market/acme.override"},
	}

	rootBuilds := 0
	tt := ui.NewTester(func() {
		rootBuilds++
		theme.With(pal, func() {
			ui.Current().Root().Style(s.Background(pal.Shell))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				headerSpec := KindHeaderSpec{
					TabPluginsLabel:    locales.ExtTabPlugins,
					TabSkillsLabel:     locales.ExtTabSkills,
					TabConnectorsLabel: locales.ExtTabConnectors,
					SearchPlaceholder:  locales.ExtSearchPlugins,
					ClearSearchLabel:   locales.ExtClearSearch,
					ShowNewPlugin:      func() bool { return true },
					OnCreatePlugin:     func() {},
					OnPickLocalPlugin:  func() {},
					OutdatedCount:      func() int { return 1 },
					OnUpdateAll:        func() {},
				}
				BuildKindHeader(&hub, headerSpec)
				ui.Row().Style(s.Width(s.Fill)).Children(func() {
					BuildSecondaryFilterActions(&hub, stateext.TabPlugins, true, headerSpec)
				})
				BuildCatalogView(&hub, stateext.TabPlugins, 2, []coremarket.Entry{pluginEntry}, "", "", CatalogCallbacks{})
				BuildCatalogCard(skillEntry, hub.Market.Catalog, nil, "", "", CatalogCallbacks{})
				BuildPluginSourceCard(&hub, srcLocal, PluginSourceCardCallbacks{
					OnOpenDetail:     func(string) {},
					OnUninstallLocal: func(string) error { return nil },
				})
				BuildDetailView(&hub, pluginEntry, "", false, "timeout", "", DetailCallbacks{
					ObserveScope:          "all",
					ManageScope:           "sessions",
					StewardActivePluginID: func() string { return "other.steward" },
					StewardDisplayName:    func() string { return "Other" },
					HasSettings:           true,
					OnOpenURL:             func(string) {},
					OnGoToInstalled:       func(stateext.HubTab) {},
					OnTryPrompt:           func(string) {},
					OnClaimSteward:        func(string) error { return nil },
					OnOpenPluginSettings:  func(string) {},
					BuildInlineSettings:   func() bool { return true },
				})
			})
			BuildLocalUploadReviewDialog(&hub, nil)
			BuildStewardConfirmDialog(&hub, nil)
		})
	}, 1200, 1400)
	defer tt.Close()
	defer tt.SetLocale("")

	tt.SetLocale("zh-Hans")
	tt.Frame()

	zhChecks := []string{
		zh.ExtMarketUpdateAll(),
		zh.ExtMarketNewPlugin(),
		zh.ExtMarketOfflineCached("offline"),
		zh.ExtFilterOther(),
		zh.ExtMarketNoDescription(),
		zh.ExtMarketSkillsCount(3),
		zh.ExtMarketSourceLocal(),
		zh.ExtMarketOverridesMarket(),
		zh.ExtMarketUninstallLocalRestore(),
		zh.ExtMarketUpdateToVersion("2.0.0"),
		zh.ExtMarketObserveAllBadge(),
		zh.ExtStewardSectionTitle(),
		zh.ExtStewardStatusHeldBy("Other"),
		zh.ExtMarketReadmeError("timeout"),
		zh.ExtLocalUploadReviewTitle(),
		zh.ExtLocalUploadConfirmInstall(),
		zh.ExtStewardConfirmTitle("Acme Steward"),
	}
	for _, want := range zhChecks {
		if !tt.HasText(want) {
			t.Fatalf("初始中文页缺少词条 %q，texts=%v", want, tt.Texts())
		}
	}

	tt.SetLocale("en")
	tt.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切换英文触发根视图重建：rootBuilds=%d", rootBuilds)
	}
	enChecks := []string{
		en.ExtMarketUpdateAll(),
		en.ExtMarketNewPlugin(),
		en.ExtMarketOfflineCached("offline"),
		en.ExtFilterOther(),
		en.ExtMarketNoDescription(),
		en.ExtMarketSkillsCount(3),
		en.ExtMarketSourceLocal(),
		en.ExtMarketOverridesMarket(),
		en.ExtMarketUninstallLocalRestore(),
		en.ExtMarketUpdateToVersion("2.0.0"),
		en.ExtMarketObserveAllBadge(),
		en.ExtStewardSectionTitle(),
		en.ExtStewardStatusHeldBy("Other"),
		en.ExtMarketReadmeError("timeout"),
		en.ExtLocalUploadReviewTitle(),
		en.ExtLocalUploadConfirmInstall(),
		en.ExtStewardConfirmTitle("Acme Steward"),
	}
	for _, want := range enChecks {
		if !tt.HasText(want) {
			t.Fatalf("切换英文后未原位更新 %q，texts=%v", want, tt.Texts())
		}
	}
	for _, stale := range []string{zh.ExtMarketUpdateAll(), zh.ExtMarketNewPlugin(), zh.ExtStewardSectionTitle(), zh.ExtLocalUploadReviewTitle()} {
		if tt.HasText(stale) {
			t.Fatalf("切换英文后残留中文词条 %q，texts=%v", stale, tt.Texts())
		}
	}

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切回中文触发根视图重建：rootBuilds=%d", rootBuilds)
	}
	for _, want := range zhChecks {
		if !tt.HasText(want) {
			t.Fatalf("切回中文后未恢复 %q，texts=%v", want, tt.Texts())
		}
	}

	assertCleanMarketSignals(t, tt)
}

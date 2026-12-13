package extensions

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
)

func TestMarketCatalogShowsInstalledStateForLocalPluginsAndSuppressesShadowedUpdate(t *testing.T) {
	p := testPalette()
	hub := &stateext.HubState{ActiveTab: stateext.TabPlugins}
	hub.EnsureInit()
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Loaded: true,
		Entries: []coremarket.Entry{
			{
				ID: "com.plumeai.acp", Kind: coremarket.KindPlugin, Name: "Antigravity (ACP)",
				Description: "外部 ACP 执行引擎插件", Version: "0.1.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNativeBin, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
			{
				ID: "com.plumeai.codex", Kind: coremarket.KindPlugin, Name: "Codex CLI",
				Description: "Codex CLI 外部执行引擎插件", Version: "0.2.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNativeBin, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
			{
				ID: "vendor.devpath", Kind: coremarket.KindPlugin, Name: "Dev Env Plugin",
				Description: "通过 PLUME_PLUGIN_PATHS 加载的开发插件", Version: "1.0.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
			{
				ID: "vendor.marketok", Kind: coremarket.KindPlugin, Name: "Market Current",
				Description: "已从市场安装且为最新版的插件", Version: "1.0.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
			{
				ID: "vendor.marketonly", Kind: coremarket.KindPlugin, Name: "Market Outdated",
				Description: "仅从市场安装且有新版本的插件", Version: "2.0.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
			{
				ID: "vendor.uninstalled", Kind: coremarket.KindPlugin, Name: "Fresh Plugin",
				Description: "尚未安装的在线市场插件", Version: "1.0.0", Author: "Plume", Category: "引擎",
				Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
			},
		},
		Installed: map[string]coremarket.InstalledItem{
			// 刻意不包含 com.plumeai.acp，复现仅在 local-plugins 安装而无 market/installed.json 的场景。
			"com.plumeai.codex": {ID: "com.plumeai.codex", Kind: coremarket.KindPlugin, Name: "Codex CLI", Version: "0.1.0"},
			"vendor.marketok":   {ID: "vendor.marketok", Kind: coremarket.KindPlugin, Name: "Market Current", Version: "1.0.0"},
			"vendor.marketonly": {ID: "vendor.marketonly", Kind: coremarket.KindPlugin, Name: "Market Outdated", Version: "1.0.0"},
		},
	}

	host := HubHost{
		Reduced: true,
		PluginSources: func() []coremarket.ResolvedPluginSource {
			return []coremarket.ResolvedPluginSource{
				{ID: "com.plumeai.acp", Origin: coremarket.OriginLocal, Dir: "/tmp/local-plugins/com.plumeai.acp"},
				{ID: "com.plumeai.codex", Origin: coremarket.OriginLocal, Dir: "/tmp/local-plugins/com.plumeai.codex", Shadows: []string{"market:/tmp/plugins/com.plumeai.codex"}},
				{ID: "vendor.devpath", Origin: coremarket.OriginEnvPath, Dir: "/tmp/dev/vendor.devpath"},
				{ID: "vendor.marketok", Origin: coremarket.OriginMarket, Dir: "/tmp/plugins/vendor.marketok"},
				{ID: "vendor.marketonly", Origin: coremarket.OriginMarket, Dir: "/tmp/plugins/vendor.marketonly"},
			}
		},
		PluginMeta: func() map[string]stateext.InstalledPluginMeta {
			return map[string]stateext.InstalledPluginMeta{
				"com.plumeai.acp":   {ID: "com.plumeai.acp", Origin: "local", Dir: "/tmp/local-plugins/com.plumeai.acp", Status: "enabled"},
				"com.plumeai.codex": {ID: "com.plumeai.codex", Origin: "local", Dir: "/tmp/local-plugins/com.plumeai.codex", Status: "enabled"},
				"vendor.devpath":    {ID: "vendor.devpath", Origin: "env", Dir: "/tmp/dev/vendor.devpath", Status: "enabled"},
				"vendor.marketok":   {ID: "vendor.marketok", Origin: "market", Dir: "/tmp/plugins/vendor.marketok", Status: "enabled"},
				"vendor.marketonly": {ID: "vendor.marketonly", Origin: "market", Dir: "/tmp/plugins/vendor.marketonly", Status: "enabled"},
			}
		},
		OnInstallMarketEntry:   func(coremarket.Entry) {},
		OnUninstallMarketEntry: func(coremarket.Entry) {},
		OnUninstallLocalPlugin: func(string) error { return nil },
		OnUpdateAllMarket:      func() {},
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildHubPage(hub, host)
	}, 1160, 820)
	tester.Frame()
	tester.Frame()

	countExact := func(target string) int {
		n := 0
		for _, txt := range tester.Texts() {
			if strings.TrimSpace(txt) == target {
				n++
			}
		}
		return n
	}

	// 1. 仅 1 张未安装卡片（Fresh Plugin）展示「安装」按钮。
	if got := countExact("安装"); got != 1 {
		t.Fatalf("应仅有 1 张未安装卡片显示「安装」按钮，got=%d texts=%v", got, tester.Texts())
	}
	// 2. 2 张本地插件卡片应明确区分展示「本地版」，1 张开发路径卡片展示「开发版」。
	if got := countExact("本地版"); got != 2 {
		t.Fatalf("2 张本地插件卡片应各展示 1 处「本地版」，got=%d texts=%v", got, tester.Texts())
	}
	if got := countExact("开发版"); got != 1 {
		t.Fatalf("1 张 PLUME_PLUGIN_PATHS 卡片应展示「开发版」，got=%d texts=%v", got, tester.Texts())
	}
	// 3. 仅线上已安装且最新的 vendor.marketok 展示静态「已安装」（1 条）+ 筛选条「已安装」（1 条）= 2 条。
	if got := countExact("已安装"); got != 2 {
		t.Fatalf("筛选条 + 1 张线上已安装卡片应共出现 2 条「已安装」文本，got=%d texts=%v", got, tester.Texts())
	}
	// 4. 仅市场生效的 vendor.marketonly 显示「更新」（1 条），被本地覆盖的 com.plumeai.codex 不得显示「更新」。
	if got := countExact("更新"); got != 1 {
		t.Fatalf("应仅有 1 张市场生效的过期卡片显示「更新」，got=%d texts=%v", got, tester.Texts())
	}
	if _, ok := tester.Find("全部更新"); !ok {
		t.Fatalf("存在市场生效过期条目时顶栏应展示「全部更新」，texts=%v", tester.Texts())
	}

	// 5. 点进本地插件 Antigravity (ACP) 详情页：简洁展示「本地版本」与「卸载本地版」，不出现多余切换按钮。
	if err := tester.Click("Antigravity (ACP)"); err != nil {
		t.Fatalf("点击 Antigravity (ACP) 卡片进入详情失败：%v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("本地版本"); !ok {
		t.Fatalf("本地版详情页应展示「本地版本」，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("切换为线上版"); ok {
		t.Fatalf("精简后本地版详情页不应再渲染「切换为线上版」，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("卸载本地版"); !ok {
		t.Fatalf("本地版详情页应保留「卸载本地版」按钮，texts=%v", tester.Texts())
	}

	// 6. 点进本地优先于市场版的 com.plumeai.codex 详情页：抑制「更新到 v0.2.0」，仅提供「卸载本地版」。
	hub.Market.CloseDetail()
	SyncHubState(hub)
	tester.Frame()
	if err := tester.Click("Codex CLI"); err != nil {
		t.Fatalf("点击 Codex CLI 卡片进入详情失败：%v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("本地版本"); !ok {
		t.Fatalf("本地优先插件详情页应展示「本地版本」，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("更新到 v0.2.0"); ok {
		t.Fatalf("local-plugins 生效时详情页不应提示「更新到 v0.2.0」，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("卸载本地版"); !ok {
		t.Fatalf("local-plugins 生效时详情页应提供「卸载本地版」，texts=%v", tester.Texts())
	}

	// 7. 返回列表并删除未覆盖的市场过期条目，仅剩本地覆盖市场的 codex，顶栏「全部更新」必须隐藏。
	hub.Market.CloseDetail()
	delete(hub.Market.Catalog.Installed, "vendor.marketonly")
	SyncHubState(hub)
	tester.Frame()
	if _, ok := tester.Find("全部更新"); ok {
		t.Fatalf("唯一过期条目已被本地版覆盖时顶栏不应展示「全部更新」，texts=%v", tester.Texts())
	}
}

func TestMarketCatalogReflectsPluginRuntimeStatesDisabledPendingAndFailed(t *testing.T) {
	p := testPalette()
	hub := &stateext.HubState{ActiveTab: stateext.TabPlugins}
	hub.EnsureInit()
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Loaded: true,
		Entries: []coremarket.Entry{
			{ID: "vendor.disabled", Kind: coremarket.KindPlugin, Name: "Disabled Plugin", Description: "已停用插件", Version: "1.0.0", Category: "引擎"},
			{ID: "vendor.pending", Kind: coremarket.KindPlugin, Name: "Pending Plugin", Description: "待授权本地插件", Version: "1.0.0", Category: "引擎"},
			{ID: "vendor.failed", Kind: coremarket.KindPlugin, Name: "Broken Plugin", Description: "加载失败插件", Version: "1.0.0", Category: "引擎"},
		},
	}

	host := HubHost{
		Reduced: true,
		PluginSources: func() []coremarket.ResolvedPluginSource {
			return []coremarket.ResolvedPluginSource{
				{ID: "vendor.disabled", Origin: coremarket.OriginLocal, Dir: "/tmp/local-plugins/vendor.disabled"},
				{ID: "vendor.pending", Origin: coremarket.OriginLocal, Dir: "/tmp/local-plugins/vendor.pending"},
				{ID: "vendor.failed", Origin: coremarket.OriginLocal, Dir: "/tmp/local-plugins/vendor.failed"},
			}
		},
		PluginMeta: func() map[string]stateext.InstalledPluginMeta {
			return map[string]stateext.InstalledPluginMeta{
				"vendor.disabled": {ID: "vendor.disabled", Origin: "local", Dir: "/tmp/local-plugins/vendor.disabled", Status: "disabled"},
				"vendor.pending":  {ID: "vendor.pending", Origin: "local", Dir: "/tmp/local-plugins/vendor.pending", Status: "unavailable", LocalTrustPending: true},
				"vendor.failed":   {ID: "vendor.failed", Origin: "local", Dir: "/tmp/local-plugins/vendor.failed", Status: "unavailable", Reason: "manifest_invalid"},
			}
		},
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildHubPage(hub, host)
	}, 1160, 820)
	tester.Frame()
	tester.Frame()

	for _, want := range []string{"已停用", "待授权", "加载失败"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("目录卡片应反映运行态 %q，texts=%v", want, tester.Texts())
		}
	}
	if _, ok := tester.Find("安装"); ok {
		t.Fatalf("本机已存在的停用/待授权/失败插件不应再显示「安装」按钮，texts=%v", tester.Texts())
	}
}

func TestDetailCallbacksPluginEnabledUsesDesiredEnabledWhenFaulted(t *testing.T) {
	hub := &stateext.HubState{ActiveTab: stateext.TabPlugins}
	hub.EnsureInit()
	entry := coremarket.Entry{
		ID: "vendor.faulty", Kind: coremarket.KindPlugin, Name: "Faulty Plugin",
		Description: "故障但用户仍希望启用的插件", Version: "1.0.0", Category: "引擎",
		Runtime: coremarket.RuntimeNativeBin, ProtocolVersion: coremarket.ProtocolVersionV2,
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Loaded:  true,
		Entries: []coremarket.Entry{entry},
	}

	curMeta := stateext.InstalledPluginMeta{
		ID:             entry.ID,
		Origin:         "local",
		Dir:            "/tmp/local-plugins/vendor.faulty",
		Status:         "unavailable",
		DesiredEnabled: true,
		Phase:          "faulted",
		Reason:         "process_exited: boom",
	}
	var toggleCalls []bool
	host := HubHost{
		WorkspaceContextHost: WorkspaceContextHost{Reduced: true},
		MarketOpsHost: MarketOpsHost{
			PluginSources: func() []coremarket.ResolvedPluginSource {
				return []coremarket.ResolvedPluginSource{
					{ID: entry.ID, Origin: coremarket.OriginLocal, Dir: curMeta.Dir},
				}
			},
			PluginMeta: func() map[string]stateext.InstalledPluginMeta {
				return map[string]stateext.InstalledPluginMeta{entry.ID: curMeta}
			},
		},
		OnTogglePlugin: func(_ string, enabled bool) error {
			curMeta.DesiredEnabled = enabled
			toggleCalls = append(toggleCalls, enabled)
			return nil
		},
	}

	// 1. 直接验证 detailCallbacksFor.PluginEnabled 绑定 DesiredEnabled 而非 Status=="enabled"。
	cb := detailCallbacksFor(hub, nil, host, entry)
	if on, canToggle := cb.PluginEnabled(); !on || !canToggle {
		t.Fatalf("DesiredEnabled=true 且 Phase=faulted/Status=unavailable 时应返回 (true, true)，got=(%v, %v)", on, canToggle)
	}

	curMeta.Status = "disabled"
	curMeta.Phase = "stopped"
	curMeta.DesiredEnabled = false
	if on, canToggle := cb.PluginEnabled(); on || !canToggle {
		t.Fatalf("DesiredEnabled=false 且 Phase=stopped 时应返回 (false, true)，got=(%v, %v)", on, canToggle)
	}

	curMeta.Status = ""
	curMeta.Phase = "stopped"
	curMeta.DesiredEnabled = true
	if on, canToggle := cb.PluginEnabled(); !on || !canToggle {
		t.Fatalf("仅 Phase/DesiredEnabled 非空时仍应可切换且返回 (true, true)，got=(%v, %v)", on, canToggle)
	}

	curMeta.LocalTrustPending = true
	if on, canToggle := cb.PluginEnabled(); on || canToggle {
		t.Fatalf("LocalTrustPending=true 时必须禁止切换并返回 (false, false)，got=(%v, %v)", on, canToggle)
	}

	// 2. 渲染真实详情页并点击启停开关：DesiredEnabled=true 且 Phase=faulted 时开关默认开启，首次点击应触发 enabled=false。
	curMeta.LocalTrustPending = false
	curMeta.Status = "unavailable"
	curMeta.Phase = "faulted"
	curMeta.DesiredEnabled = true
	hub.Market.OpenDetail(entry.ID)

	p := testPalette()
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildHubPage(hub, host)
	}, 1160, 820)
	tester.SetLocale("zh-Hans")
	defer tester.SetLocale("")
	tester.Frame()
	tester.Frame()

	toggleLabel := locales.In("zh-Hans").ExtMarketDetailToggleLabel()
	if err := tester.Click(toggleLabel); err != nil {
		t.Fatalf("点击详情页插件启停开关 %q 失败：%v（texts=%v）", toggleLabel, err, tester.Texts())
	}
	tester.Frame()
	if len(toggleCalls) != 1 || toggleCalls[0] != false {
		t.Fatalf("DesiredEnabled=true 且 Phase=faulted 时详情页开关应处于开启态，首次点击应触发 false，got=%v", toggleCalls)
	}
}

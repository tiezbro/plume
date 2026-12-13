package market

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
)

func TestResolveCatalogItemStateAndOutdatedCount(t *testing.T) {
	snap := coremarket.CatalogSnapshot{
		Loaded: true,
		Entries: []coremarket.Entry{
			{ID: "com.plumeai.acp", Kind: coremarket.KindPlugin, Name: "ACP", Version: "0.2.0"},
			{ID: "com.plumeai.codex", Kind: coremarket.KindPlugin, Name: "Codex", Version: "0.2.0"},
			{ID: "vendor.market", Kind: coremarket.KindPlugin, Name: "Market", Version: "2.0.0"},
			{ID: "vendor.env", Kind: coremarket.KindPlugin, Name: "EnvDev", Version: "2.0.0"},
			{ID: "vendor.builtin", Kind: coremarket.KindPlugin, Name: "Builtin", Version: "2.0.0"},
			{ID: "skill.pack", Kind: coremarket.KindSkill, Name: "Skill Pack", Version: "1.2.0"},
		},
		Installed: map[string]coremarket.InstalledItem{
			"com.plumeai.codex": {ID: "com.plumeai.codex", Kind: coremarket.KindPlugin, Version: "0.1.0"},
			"vendor.market":     {ID: "vendor.market", Kind: coremarket.KindPlugin, Version: "1.0.0"},
			"vendor.env":        {ID: "vendor.env", Kind: coremarket.KindPlugin, Version: "1.0.0"},
			"skill.pack":        {ID: "skill.pack", Kind: coremarket.KindSkill, Version: "1.0.0"},
		},
	}
	sources := []coremarket.ResolvedPluginSource{
		{ID: "com.plumeai.acp", Origin: coremarket.OriginLocal, Dir: "/tmp/local/com.plumeai.acp"},
		{ID: "com.plumeai.codex", Origin: coremarket.OriginLocal, Dir: "/tmp/local/com.plumeai.codex", Shadows: []string{"market:/tmp/market/com.plumeai.codex"}},
		{ID: "vendor.market", Origin: coremarket.OriginMarket, Dir: "/tmp/market/vendor.market"},
		{ID: "vendor.env", Origin: coremarket.OriginEnvPath, Dir: "/tmp/dev/vendor.env"},
		{ID: "vendor.builtin", Origin: coremarket.OriginBuiltin},
	}
	meta := map[string]stateext.InstalledPluginMeta{
		"com.plumeai.acp":   {ID: "com.plumeai.acp", Origin: "local", Dir: "/tmp/local/com.plumeai.acp", Status: "enabled"},
		"com.plumeai.codex": {ID: "com.plumeai.codex", Origin: "local", Dir: "/tmp/local/com.plumeai.codex", Status: "disabled"},
		"vendor.env":        {ID: "vendor.env", Origin: "env", Dir: "/tmp/dev/vendor.env", Status: "unavailable", LocalTrustPending: true},
		"vendor.builtin":    {ID: "vendor.builtin", Origin: "builtin", Status: "unavailable", Reason: "crash"},
	}

	acp := ResolveCatalogItemState(snap, snap.Entries[0], sources, meta)
	if !acp.Installed || acp.Origin != coremarket.OriginLocal || acp.CanUpdate || acp.Disabled || acp.Failed || acp.PendingTrust {
		t.Fatalf("纯本地已启用插件状态异常：%+v", acp)
	}

	codex := ResolveCatalogItemState(snap, snap.Entries[1], sources, meta)
	if !codex.Installed || codex.Origin != coremarket.OriginLocal || codex.CanUpdate || !codex.Disabled {
		t.Fatalf("本地覆盖市场且停用时应禁止市场更新并标记已停用：%+v", codex)
	}

	mkt := ResolveCatalogItemState(snap, snap.Entries[2], sources, meta)
	if !mkt.Installed || mkt.Origin != coremarket.OriginMarket || !mkt.CanUpdate {
		t.Fatalf("市场生效且有新版时应允许更新：%+v", mkt)
	}

	envDev := ResolveCatalogItemState(snap, snap.Entries[3], sources, meta)
	if !envDev.Installed || envDev.Origin != coremarket.OriginEnvPath || envDev.CanUpdate || !envDev.PendingTrust || envDev.Failed {
		t.Fatalf("PLUME_PLUGIN_PATHS 待授权插件应抑制更新并标记待授权：%+v", envDev)
	}

	builtin := ResolveCatalogItemState(snap, snap.Entries[4], sources, meta)
	if !builtin.Installed || builtin.Origin != coremarket.OriginBuiltin || builtin.CanUpdate || !builtin.Failed {
		t.Fatalf("内置失败插件应抑制更新并标记加载失败：%+v", builtin)
	}

	skill := ResolveCatalogItemState(snap, snap.Entries[5], sources, meta)
	if !skill.Installed || !skill.CanUpdate {
		t.Fatalf("市场技能合集应保持基于 installed.json 的安装与过期判断：%+v", skill)
	}

	// CountOutdatedEntriesForSources 应仅计入 vendor.market 与 skill.pack（排除被 local/env 覆盖的 codex 与 env）。
	if got := CountOutdatedEntriesForSources(snap, sources); got != 2 {
		t.Fatalf("期望有效过期条目数为 2，got=%d", got)
	}
	// 无 sources 兼容调用保持原有统计行为（4 条）。
	if got := CountOutdatedEntries(snap); got != 4 {
		t.Fatalf("CountOutdatedEntries(snap) 兼容计数期望 4，got=%d", got)
	}

	if CatalogOriginLabel(coremarket.OriginLocal) != "本地版" ||
		CatalogOriginLabel(coremarket.OriginEnvPath) != "开发版" ||
		CatalogOriginLabel(coremarket.OriginBuiltin) != "内置" ||
		CatalogOriginLabel(coremarket.OriginMarket) != "" {
		t.Fatalf("CatalogOriginLabel 映射不符合预期")
	}
	if DetailInstalledBannerText(coremarket.OriginLocal) != "本地版本" ||
		DetailInstalledBannerText(coremarket.OriginEnvPath) != "开发路径版本" ||
		DetailInstalledBannerText(coremarket.OriginMarket) != "已安装到本地" {
		t.Fatalf("DetailInstalledBannerText 文案不符合预期")
	}
}

func TestResolveCatalogItemStateConsumesPhaseAndDesiredEnabled(t *testing.T) {
	entryFaulted := coremarket.Entry{ID: "vendor.faulted", Kind: coremarket.KindPlugin, Name: "Faulted Plugin", Version: "1.0.0"}
	entryStandby := coremarket.Entry{ID: "vendor.standby", Kind: coremarket.KindPlugin, Name: "Standby Plugin", Version: "1.0.0"}
	entryDisabled := coremarket.Entry{ID: "vendor.disabled", Kind: coremarket.KindPlugin, Name: "Disabled Plugin", Version: "1.0.0"}
	entryMetaOnly := coremarket.Entry{ID: "vendor.metaonly", Kind: coremarket.KindPlugin, Name: "MetaOnly Faulted", Version: "1.0.0"}
	entryDegraded := coremarket.Entry{ID: "vendor.degraded", Kind: coremarket.KindPlugin, Name: "Degraded Plugin", Version: "1.0.0"}
	entryTrustFault := coremarket.Entry{ID: "vendor.trustfault", Kind: coremarket.KindPlugin, Name: "Trust Faulted", Version: "1.0.0"}
	entryReady := coremarket.Entry{ID: "vendor.ready", Kind: coremarket.KindPlugin, Name: "Ready Plugin", Version: "1.0.0"}

	snap := coremarket.CatalogSnapshot{
		Loaded: true,
		Entries: []coremarket.Entry{
			entryFaulted, entryStandby, entryDisabled, entryMetaOnly, entryDegraded, entryTrustFault, entryReady,
		},
	}
	sources := []coremarket.ResolvedPluginSource{
		{ID: entryFaulted.ID, Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.faulted"},
		{ID: entryStandby.ID, Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.standby"},
		{ID: entryDisabled.ID, Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.disabled"},
		{ID: entryDegraded.ID, Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.degraded"},
		{ID: entryTrustFault.ID, Origin: coremarket.OriginEnvPath, Dir: "/tmp/dev/vendor.trustfault"},
		{ID: entryReady.ID, Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.ready"},
	}
	meta := map[string]stateext.InstalledPluginMeta{
		entryFaulted.ID:    {ID: entryFaulted.ID, Origin: "local", Dir: "/tmp/local/vendor.faulted", Status: "enabled", DesiredEnabled: true, Phase: "faulted", Reason: "process_exited: boom"},
		entryStandby.ID:    {ID: entryStandby.ID, Origin: "local", Dir: "/tmp/local/vendor.standby", Status: "enabled", DesiredEnabled: true, Phase: "stopped"},
		entryDisabled.ID:   {ID: entryDisabled.ID, Origin: "local", Dir: "/tmp/local/vendor.disabled", Status: "disabled", DesiredEnabled: false, Phase: "stopped"},
		entryMetaOnly.ID:   {DesiredEnabled: true, Phase: "faulted"},
		entryDegraded.ID:   {ID: entryDegraded.ID, Origin: "local", Status: "unavailable", DesiredEnabled: true, Phase: "degraded"},
		entryTrustFault.ID: {ID: entryTrustFault.ID, Origin: "env", Status: "unavailable", DesiredEnabled: true, Phase: "faulted", LocalTrustPending: true},
		entryReady.ID:      {ID: entryReady.ID, Origin: "local", Status: "enabled", DesiredEnabled: true, Phase: "ready"},
	}

	gotFaulted := ResolveCatalogItemState(snap, entryFaulted, sources, meta)
	if !gotFaulted.Installed || !gotFaulted.Failed || gotFaulted.Disabled || gotFaulted.PendingTrust {
		t.Fatalf("Status=enabled + DesiredEnabled=true + Phase=faulted 必须映射为已安装加载失败态，got=%+v", gotFaulted)
	}

	gotStandby := ResolveCatalogItemState(snap, entryStandby, sources, meta)
	if !gotStandby.Installed || gotStandby.Disabled || gotStandby.Failed || gotStandby.PendingTrust {
		t.Fatalf("Status=enabled + DesiredEnabled=true + Phase=stopped 按需待机态应保持健康已安装，got=%+v", gotStandby)
	}

	gotDisabled := ResolveCatalogItemState(snap, entryDisabled, sources, meta)
	if !gotDisabled.Installed || !gotDisabled.Disabled || gotDisabled.Failed || gotDisabled.PendingTrust {
		t.Fatalf("Status=disabled + DesiredEnabled=false + Phase=stopped 必须映射为已停用，got=%+v", gotDisabled)
	}

	gotMetaOnly := ResolveCatalogItemState(snap, entryMetaOnly, nil, meta)
	if !gotMetaOnly.Installed || !gotMetaOnly.Failed || gotMetaOnly.Disabled || gotMetaOnly.PendingTrust {
		t.Fatalf("仅填充 Phase=faulted 与 DesiredEnabled=true 时 metaPresent 必须识别为已安装故障态，got=%+v", gotMetaOnly)
	}

	gotDegraded := ResolveCatalogItemState(snap, entryDegraded, sources, meta)
	if !gotDegraded.Installed || !gotDegraded.Failed || gotDegraded.Disabled || gotDegraded.PendingTrust {
		t.Fatalf("Phase=degraded 应映射为加载失败提示态，got=%+v", gotDegraded)
	}

	gotTrustFault := ResolveCatalogItemState(snap, entryTrustFault, sources, meta)
	if !gotTrustFault.Installed || !gotTrustFault.PendingTrust || gotTrustFault.Failed || gotTrustFault.Disabled {
		t.Fatalf("Phase=faulted 且 LocalTrustPending=true 应优先映射为待授权态，got=%+v", gotTrustFault)
	}

	gotReady := ResolveCatalogItemState(snap, entryReady, sources, meta)
	if !gotReady.Installed || gotReady.Failed || gotReady.Disabled || gotReady.PendingTrust {
		t.Fatalf("Phase=ready 应保持健康已安装态，got=%+v", gotReady)
	}

	// 验证真实市场卡片在 Status=enabled + DesiredEnabled=true + Phase=faulted 下渲染「加载失败」而非误显「本地版」。
	p := testMarketPalette()
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildCatalogCard(entryFaulted, snap, nil, "", "", CatalogCallbacks{
			PluginSources: func() []coremarket.ResolvedPluginSource { return sources },
			PluginMeta:    func() map[string]stateext.InstalledPluginMeta { return meta },
		})
	}, 420, 180)
	tester.SetLocale("zh-Hans")
	defer tester.SetLocale("")
	tester.Frame()
	if _, ok := tester.Find("加载失败"); !ok {
		t.Fatalf("Phase=faulted 的已启用插件卡片必须渲染「加载失败」，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("本地版"); ok {
		t.Fatalf("Phase=faulted 的已启用插件卡片不应误显健康「本地版」徽标，texts=%v", tester.Texts())
	}
}

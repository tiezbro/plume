// marketops_test.go 验证 marketops 在 MyGo 1.0 信号总线下的状态同步、本地目录异步校验、图标解码提交与并发安全。
package marketops

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 51, G: 156, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMarketOpsNotifiesSignalsAndDecodesIcons(t *testing.T) {
	dir := t.TempDir()
	uiCh := make(chan func(), 64)
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for fn := range uiCh {
			fn()
		}
	}()

	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: dir,
		Dispatch: func(fn func()) {
			defer func() { _ = recover() }()
			uiCh <- fn
		},
	})
	t.Cleanup(func() {
		rt.Close(time.Second, nil, nil)
		close(uiCh)
		<-pumpDone
	})

	a := &state.App{RT: rt, DataDir: dir}
	sigAll := a.Signals.Signal(0)
	var syncHits int
	deps := Deps{
		SyncHubState: func() { syncHits++ },
	}

	// 1. StartPromptInNewChat 与 ClearIconNegativeCache 必须驱动 1.0 信号递增。
	before := sigAll.Peek()
	StartPromptInNewChat(a, deps, "hello market")
	if sigAll.Peek() <= before || syncHits != 1 || !a.Composer.PendingDraftSet || a.Composer.PendingDraft != "hello market" {
		t.Fatalf("StartPromptInNewChat 信号或草稿异常: rev=%d->%d sync=%d draft=%q", before, sigAll.Peek(), syncHits, a.Composer.PendingDraft)
	}

	before = sigAll.Peek()
	a.AgentRuntime.ExtensionsHub.Market.EnsureInit()
	a.AgentRuntime.ExtensionsHub.Market.IconsFailed["file:/tmp/x"] = true
	ClearIconNegativeCache(a, true)
	if sigAll.Peek() <= before || len(a.AgentRuntime.ExtensionsHub.Market.IconsFailed) != 0 {
		t.Fatalf("ClearIconNegativeCache 应清空负缓存并递增信号")
	}

	// 2. InspectLocalDirAsync 后台校验回主线程后应填充预览并触发信号同步。
	srcDir := filepath.Join(dir, "demo-plugin")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "icon.png"), makeTinyPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	before = sigAll.Peek()
	rt.CallUI(context.Background(), func() {
		a.AgentRuntime.ExtensionsHub.LocalUpload = stateext.LocalPluginUploadState{
			Open:    true,
			Preview: stateext.LocalPluginPreview{SrcDir: srcDir},
		}
		InspectLocalDirAsync(a, Deps{
			SyncHubState: deps.SyncHubState,
			InspectLocalDir: func(d string) (LocalInspectInfo, error) {
				return LocalInspectInfo{
					Dir:          d,
					ID:           "demo.plugin",
					DisplayName:  "Demo Plugin",
					Version:      "1.0.0",
					Capabilities: []string{"ui.panel"},
				}, nil
			},
		}, srcDir)
	})
	rt.WaitTurns()
	var gotID string
	var after uint64
	rt.CallUI(context.Background(), func() {
		gotID = a.AgentRuntime.ExtensionsHub.LocalUpload.Preview.ID
		after = sigAll.Peek()
	})
	if gotID != "demo.plugin" || after <= before {
		t.Fatalf("InspectLocalDirAsync 应填充预览并触发信号: id=%q rev=%d->%d", gotID, before, after)
	}

	// 3. LoadLocalBundleIconsAsync 解码 icon.png 后应写入位图缓存、触发 SyncHubState 并递增信号。
	before = after
	beforeSync := syncHits
	rt.CallUI(context.Background(), func() {
		LoadLocalBundleIconsAsync(a, skills.SkillLoadResult{}, []coremarket.ResolvedPluginSource{{ID: "demo.plugin", Dir: srcDir}}, deps.SyncHubState)
	})
	rt.WaitTurns()
	var hasBmp bool
	rt.CallUI(context.Background(), func() {
		hasBmp = a.AgentRuntime.ExtensionsHub.Market.Icons["file:"+filepath.Clean(srcDir)] != nil
		after = sigAll.Peek()
	})
	if !hasBmp || after <= before || syncHits <= beforeSync {
		t.Fatalf("LoadLocalBundleIconsAsync 应解码位图、触发 SyncHubState 并递增信号: hasBmp=%v rev=%d->%d sync=%d->%d", hasBmp, before, after, beforeSync, syncHits)
	}

	// 4. 仅存在 icon.svg 时应解析写入 IconSVGs 并触发 SyncHubState。
	svgDir := filepath.Join(dir, "svg-plugin")
	if err := os.MkdirAll(svgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svgDir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6" fill="#339cff"/></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeSync = syncHits
	rt.CallUI(context.Background(), func() {
		LoadLocalBundleIconsAsync(a, skills.SkillLoadResult{}, []coremarket.ResolvedPluginSource{{ID: "svg.plugin", Dir: svgDir}}, deps.SyncHubState)
	})
	rt.WaitTurns()
	var hasSVG bool
	rt.CallUI(context.Background(), func() {
		hasSVG = a.AgentRuntime.ExtensionsHub.Market.IconSVGs["file:"+filepath.Clean(svgDir)] != nil
	})
	if !hasSVG || syncHits <= beforeSync {
		t.Fatalf("LoadLocalBundleIconsAsync 应解析 icon.svg 并触发 SyncHubState: hasSVG=%v sync=%d->%d", hasSVG, beforeSync, syncHits)
	}
}

func TestSyncAutoUpdateResultLocaleToast(t *testing.T) {
	tt := ui.NewTester(func() {}, 10, 10)
	defer tt.Close()
	defer tt.SetLocale("")
	sum := coremarket.UpdateAllSummary{
		Updated: []coremarket.InstalledItem{{ID: "demo.ext", Name: "Demo"}},
	}

	tt.SetLocale("zh-Hans")
	appZh := &state.App{}
	SyncAutoUpdateResult(appZh, Deps{}, sum)
	if len(appZh.PendingToasts) == 0 || appZh.PendingToasts[0].Title != locales.In("zh-Hans").ExtMarketUpdatedToast(1) {
		t.Fatalf("中文态市场自动更新 Toast 不符：%+v", appZh.PendingToasts)
	}

	tt.SetLocale("en")
	appEn := &state.App{}
	SyncAutoUpdateResult(appEn, Deps{}, sum)
	if len(appEn.PendingToasts) == 0 || appEn.PendingToasts[0].Title != locales.In("en").ExtMarketUpdatedToast(1) {
		t.Fatalf("英文态市场自动更新 Toast 不符：%+v", appEn.PendingToasts)
	}
	for _, r := range appEn.PendingToasts[0].Title {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("英文态市场自动更新 Toast 残留中文字符: %q", appEn.PendingToasts[0].Title)
		}
	}

	tt.SetLocale("zh-Hans")
	appBack := &state.App{}
	SyncAutoUpdateResult(appBack, Deps{}, sum)
	if len(appBack.PendingToasts) == 0 || appBack.PendingToasts[0].Title != locales.In("zh-Hans").ExtMarketUpdatedToast(1) {
		t.Fatalf("切回中文后市场自动更新 Toast 未恢复：%+v", appBack.PendingToasts)
	}
}

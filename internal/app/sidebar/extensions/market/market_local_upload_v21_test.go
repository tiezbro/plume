// market_local_upload_v21_test.go 验证本地插件轻量预览解析与审阅弹窗对 v2.1 engines 与 process.stdio 高危权限的透出与渲染。
package market

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
)

func TestLocalUploadV21EnginesAndProcessStdioReview(t *testing.T) {
	dir := t.TempDir()
	manifestRaw := `{
		"manifestVersion": 2,
		"id": "vendor.v21engine",
		"version": "2.1.0",
		"displayName": "V21 Engine Runner",
		"api": {"major": 2, "minMinor": 0, "maxMinor": 3},
		"runtime": "node",
		"engines": [
			{"id": "alpha-eng", "displayName": "Alpha Engine"},
			{"id": "beta-eng", "displayName": "beta-eng"},
			{"id": "alpha-eng", "displayName": "Alpha Engine"}
		],
		"capabilities": [
			{"name": "process.stdio", "binaries": ["z-runner", "a-runner", "a-runner"]},
			{"name": "net.fetch", "domains": ["api.example.com"]}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifestRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	pv, err := readLightweightLocalPreview(dir)
	if err != nil {
		t.Fatalf("readLightweightLocalPreview failed: %v", err)
	}
	if !slices.Equal(pv.Engines, []string{"Alpha Engine (alpha-eng)", "beta-eng"}) {
		t.Fatalf("unexpected preview Engines: %v", pv.Engines)
	}
	if !slices.Equal(pv.ProcessBinaries, []string{"a-runner", "z-runner"}) {
		t.Fatalf("unexpected preview ProcessBinaries: %v", pv.ProcessBinaries)
	}
	if !slices.Equal(pv.NetworkDomains, []string{"api.example.com"}) {
		t.Fatalf("unexpected preview NetworkDomains: %v", pv.NetworkDomains)
	}

	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	StartLocalPluginReview(&hub, dir, nil)
	if !hub.LocalUpload.Open || hub.LocalUpload.Error != "" {
		t.Fatalf("expected review dialog open without error: %+v", hub.LocalUpload)
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildLocalUploadReviewDialog(&hub, nil)
	}, 960, 820)
	tester.Frame()

	for _, want := range []string{
		"V21 Engine Runner",
		"process.stdio",
		"外部执行引擎：",
		"Alpha Engine (alpha-eng)",
		"beta-eng",
		"宿主代管程序白名单：",
		"a-runner",
		"z-runner",
		"高危权限提示：该插件声明了 process.stdio 能力，信任后可请求宿主启动并与上述白名单内的本机程序通信，请仅信任来源可靠的插件。",
	} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("本地上传审阅弹窗缺少 v2.1 权限展示项 %q，texts=%v", want, tester.Texts())
		}
	}

	// 普通无 engines / process.stdio 的插件不应展示对应行与高危提示横幅。
	hub.OpenLocalUploadReview(stateext.LocalPluginPreview{
		SrcDir:          dir,
		ID:              "vendor.plain",
		DisplayName:     "Plain Plugin",
		Runtime:         "node",
		ProtocolVersion: 2,
	})
	SyncHubState(&hub)
	tester.Frame()
	for _, absent := range []string{"外部执行引擎：", "宿主代管程序白名单："} {
		if _, found := tester.Find(absent); found {
			t.Fatalf("未声明 v2.1 引擎或子进程能力的插件不应展示 %q", absent)
		}
	}
	assertCleanMarketSignals(t, tester)
}

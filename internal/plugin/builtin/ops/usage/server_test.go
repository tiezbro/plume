// server_test.go 通过 plugintest 验证 plume.usage 的清单资产 SHA-256 一致性、零 inline script 规范、
// CapUsageScan/CapSessionsRead 多页拼接查询以及带安全校验的 CapFilesExport CSV 导出与 HostActionNotify。
package usage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestNewServerManifestAndEmbeddedAssetsConsistency(t *testing.T) {
	srv, manifest, uiFS := NewServer(pluginapi.Identity{})
	if srv == nil || uiFS == nil {
		t.Fatal("NewServer 应返回非空 Server 与 fs.FS")
	}
	if manifest.ID != PluginID || manifest.Version != DefaultVersion || manifest.ManifestVersion != pluginapi.ManifestVersion {
		t.Fatalf("默认清单身份异常: %+v", manifest)
	}
	if manifest.Runtime != pluginapi.RuntimeNativeBin || manifest.Activation.EffectiveMode() != pluginapi.ActivationOnDemand {
		t.Fatalf("清单运行轨道或激活策略异常: runtime=%q mode=%q", manifest.Runtime, manifest.Activation.Mode)
	}
	if len(manifest.UISlots) != 1 {
		t.Fatalf("期望 1 个 UISlotSettings，got=%d", len(manifest.UISlots))
	}
	slot := manifest.UISlots[0]
	if slot.Kind != pluginapi.UISlotSettings || slot.ID != SettingsSlotID || slot.Entry != SettingsSlotEntry {
		t.Fatalf("UISlot 声明异常: %+v", slot)
	}
	if slot.SettingsNavGroup != "" {
		t.Fatalf("UISlotSettings 不得设置 SettingsNavGroup（避免与固定 SecUsage 重复），got=%q", slot.SettingsNavGroup)
	}

	wantCaps := map[pluginapi.Capability]bool{
		pluginapi.CapUsageScan:    false,
		pluginapi.CapSessionsRead: false,
		pluginapi.CapFilesExport:  false,
		pluginapi.CapUIHostAction: false,
	}
	for _, cg := range manifest.Capabilities {
		if _, ok := wantCaps[cg.Name]; ok {
			wantCaps[cg.Name] = true
		}
	}
	for capName, found := range wantCaps {
		if !found {
			t.Fatalf("清单缺少必备能力 %q", capName)
		}
	}

	// 注入合法外部非保留发行 ID 与占位二进制产物后，应通过完整 pluginapi.Manifest.Validate()。
	_, extManifest, _ := NewServer(pluginapi.Identity{
		ID:      "official.usage",
		Version: "2.1.0",
		API:     pluginapi.V2_2Range,
	})
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("外部发行身份清单应通过严格校验: %v", err)
	}

	// 逐文件核对 embed.FS 实际内容与 Manifest.UIAssets 的 SHA-256 和字节长度 100% 一致。
	if len(manifest.UIAssets) < 3 {
		t.Fatalf("期望至少包含 ui/index.html、ui/styles.css、ui/app.js，got=%v", manifest.UIAssets)
	}
	assetMap := make(map[string]pluginapi.AssetDigest, len(manifest.UIAssets))
	for _, a := range manifest.UIAssets {
		raw, err := fs.ReadFile(uiFS, a.Path)
		if err != nil {
			t.Fatalf("读取嵌入资产 %q 失败: %v", a.Path, err)
		}
		sum := sha256.Sum256(raw)
		wantHex := hex.EncodeToString(sum[:])
		if a.SHA256 != wantHex || a.Size != int64(len(raw)) {
			t.Fatalf("资产 %q 摘要或大小不一致: manifest=(%s,%d) actual=(%s,%d)", a.Path, a.SHA256, a.Size, wantHex, len(raw))
		}
		assetMap[a.Path] = a
	}
	for _, reqPath := range []string{"ui/index.html", "ui/styles.css", "ui/app.js"} {
		if _, ok := assetMap[reqPath]; !ok {
			t.Fatalf("Manifest.UIAssets 缺少 %q", reqPath)
		}
	}

	// 核查 ui/index.html 严格无 inline script/style、无内联事件处理器、无外部 CDN 引用。
	htmlRaw, err := fs.ReadFile(uiFS, "ui/index.html")
	if err != nil {
		t.Fatalf("读取 ui/index.html 失败: %v", err)
	}
	htmlStr := string(htmlRaw)
	if strings.Contains(strings.ToLower(htmlStr), "<style") {
		t.Fatal("ui/index.html 禁止包含内联 <style> 标签")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止包含内联 on* 事件属性")
	}
	if regexp.MustCompile(`(?is)<script\b[^>]*>[^<]+</script>`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止包含非空内联 <script> 代码块")
	}
	if regexp.MustCompile(`(?i)https?://`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止引用外部 HTTP/HTTPS 资源")
	}

	// 核查 ui/styles.css 消费宿主注入的主题 CSS 变量，ui/app.js 走真实 Bridge 契约。
	cssRaw, _ := fs.ReadFile(uiFS, "ui/styles.css")
	for _, token := range []string{"--plume-bg", "--plume-card", "--plume-ink", "--plume-accent", "--plume-line-soft"} {
		if !strings.Contains(string(cssRaw), token) {
			t.Fatalf("ui/styles.css 未消费宿主主题变量 %q", token)
		}
	}
	jsRaw, _ := fs.ReadFile(uiFS, "ui/app.js")
	jsStr := string(jsRaw)
	for _, needle := range []string{"window.plume.pickDirectory", "usage.query", "usage.exportCsv", "window.plume.resize"} {
		if !strings.Contains(jsStr, needle) {
			t.Fatalf("ui/app.js 缺少关键 Bridge 调用 %q", needle)
		}
	}
}

func TestContractSpecExportsRunStream(t *testing.T) {
	manifest, runStream, uiFS := ContractSpec(pluginapi.Identity{ID: PluginID, Version: "1.2.3"})
	if manifest.ID != PluginID || manifest.Version != "1.2.3" {
		t.Fatalf("ContractSpec 清单身份异常: %+v", manifest)
	}
	if runStream == nil || uiFS == nil {
		t.Fatal("ContractSpec 应返回非空 RunStream 与 fs.FS")
	}
}

func TestServerQueryPaginationAndFiltering(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 5, 15, 30, 0, 0, loc)
	todayTs := time.Date(2026, 12, 5, 10, 0, 0, 0, loc).UnixMilli()
	oldTs := time.Date(2026, 10, 1, 9, 0, 0, 0, loc).UnixMilli()

	page1 := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "s1", CreatedAtMS: todayTs, Provider: "anthropic", Model: "claude-4",
			InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 4000, CacheWriteTokens: 200,
			CostUSD: 0.12, Priced: true,
			DurationMS: i64Ptr(3000), FirstTokenMS: i64Ptr(400), StreamMS: i64Ptr(2000), ThinkingMS: i64Ptr(600),
			Turns: iPtr(2), Tools: iPtr(3), ToolErrors: iPtr(1), ToolMS: i64Ptr(800),
			Parts: &pluginsdk.UsageSpendParts{
				System: f64Ptr(500), Instructions: f64Ptr(300), Skills: f64Ptr(200), ToolDefs: f64Ptr(400),
				User: f64Ptr(1000), Injected: f64Ptr(200), Assistant: f64Ptr(1200), ToolResults: f64Ptr(1400),
				OutputThinking: f64Ptr(150), OutputReply: f64Ptr(350),
			},
			MissTokens: iPtr(2000), MissCost: f64Ptr(0.05), MissCause: sPtr(string(MissCauseTools)),
		},
	}
	page2 := []pluginsdk.UsageSpendRecord{
		{
			ID: 2, SessionID: "s2", CreatedAtMS: todayTs + 3600*1000, Provider: "openai", Model: "gpt-5",
			InputTokens: 300, OutputTokens: 100, CostUSD: 0, Priced: false,
			DurationMS: i64Ptr(500), FirstTokenMS: i64Ptr(200), StreamMS: i64Ptr(50),
			Turns: iPtr(1), MissTokens: iPtr(800), MissCost: f64Ptr(0.01), MissCause: sPtr(string(MissCausePrompt)),
		},
	}
	page3 := []pluginsdk.UsageSpendRecord{
		{
			ID: 3, SessionID: "s3", CreatedAtMS: oldTs, Provider: "anthropic", Model: "claude-4",
			InputTokens: 5000, OutputTokens: 1000, CostUSD: 0.5, Priced: true,
		},
	}

	var scanCalls atomic.Int32
	var sessionCalls atomic.Int32
	srv, _, _ := newServerWithClock(pluginapi.Identity{}, func() time.Time { return now }, loc)
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapUsageScan,
			pluginapi.CapSessionsRead,
			pluginapi.CapFilesExport,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithUsageScanHandler(func(_ context.Context, req pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			scanCalls.Add(1)
			switch req.Cursor {
			case "":
				return pluginsdk.UsageScanResult{Records: page1, NextCursor: "cursor-2", Entries: 3, Requests: 3}, nil
			case "cursor-2":
				return pluginsdk.UsageScanResult{Records: page2, NextCursor: "cursor-3", Entries: 3, Requests: 3}, nil
			case "cursor-3":
				return pluginsdk.UsageScanResult{Records: page3, NextCursor: "", Entries: 3, Requests: 3}, nil
			default:
				return pluginsdk.UsageScanResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected cursor")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			sessionCalls.Add(1)
			var in struct {
				Offset int `json:"offset"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			if in.Offset == 0 {
				raw, _ := json.Marshal(map[string]any{
					"sessions": []map[string]any{
						{"id": "s1", "archived": false, "updatedAt": todayTs},
						{"id": "s2", "archived": true, "updatedAt": todayTs},
					},
					"hasMore": true,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			raw, _ := json.Marshal(map[string]any{
				"sessions": []map[string]any{
					{"id": "s3", "archived": true, "updatedAt": oldTs},
				},
				"hasMore": false,
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	args, _ := json.Marshal(map[string]any{
		"filter": map[string]any{
			"range":   "today",
			"metric":  "tokens",
			"groupBy": "model",
		},
	})
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.query",
		Args:      args,
	})
	if err != nil {
		t.Fatalf("usage.query 失败: %v", err)
	}
	if scanCalls.Load() != 3 {
		t.Fatalf("期望 CapUsageScan 翻页调用 3 次，got=%d", scanCalls.Load())
	}
	if sessionCalls.Load() != 2 {
		t.Fatalf("期望 CapSessionsRead 翻页调用 2 次，got=%d", sessionCalls.Load())
	}

	var decoded queryRPCResponse
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		t.Fatalf("解码 usage.query 响应失败: %v", err)
	}
	if decoded.Locale != pluginapi.LocaleZhHans {
		t.Fatalf("默认 locale 期望 zh-Hans，got=%q", decoded.Locale)
	}
	if len(decoded.Providers) != 2 || decoded.Providers[0] != "anthropic" || decoded.Providers[1] != "openai" {
		t.Fatalf("providers 列表异常: %v", decoded.Providers)
	}
	rep := decoded.Report
	if rep.FilteredCount != 2 || rep.KPI.TotalTokens != 2100 || !rep.KPI.HasUnpriced {
		t.Fatalf("多页聚合 KPI 异常: count=%d kpi=%+v", rep.FilteredCount, rep.KPI)
	}
	if math.Abs(rep.KPI.OutputSpeedTPS-250.0) > 1e-6 || rep.Timing.SessionCount != 2 || rep.Timing.ArchivedSessions != 1 {
		t.Fatalf("速度或归档会话统计异常: kpi=%+v timing=%+v", rep.KPI, rep.Timing)
	}
	if rep.Heatmap.ActiveDays != 2 {
		t.Fatalf("跨页拼接后的热力图期望 2 活跃日，got=%d", rep.Heatmap.ActiveDays)
	}

	// 验证按供应商筛选生效（仅保留 openai）
	filterArgs, _ := json.Marshal(map[string]any{
		"filter": map[string]any{
			"range":    "today",
			"provider": "openai",
		},
	})
	respFiltered, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.query",
		Args:      filterArgs,
	})
	if err != nil {
		t.Fatalf("筛选 usage.query 失败: %v", err)
	}
	var filteredDecoded queryRPCResponse
	if err := json.Unmarshal(respFiltered.Result, &filteredDecoded); err != nil {
		t.Fatalf("解码筛选响应失败: %v", err)
	}
	if filteredDecoded.Report.FilteredCount != 1 || filteredDecoded.Report.KPI.TotalTokens != 400 || filteredDecoded.Report.Heatmap.ActiveDays != 1 {
		t.Fatalf("供应商筛选结果异常: count=%d kpi=%+v heat=%+v",
			filteredDecoded.Report.FilteredCount, filteredDecoded.Report.KPI, filteredDecoded.Report.Heatmap)
	}
}

func TestServerExportCSVGestureFlowAndSafety(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 5, 15, 30, 0, 0, loc)
	todayTs := time.Date(2026, 12, 5, 10, 0, 0, 0, loc).UnixMilli()

	sampleRows := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "=CMD|' /C calc'!A0", Provider: "anthropic", Model: "claude-4",
			InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100,
			CostUSD: 0.12, Priced: true, CreatedAtMS: todayTs,
		},
		{
			ID: 2, SessionID: "s2", Provider: "openai", Model: "gpt-5",
			InputTokens: 300, OutputTokens: 100, CostUSD: 0.02, Priced: true, CreatedAtMS: todayTs,
		},
	}

	var exportCalls atomic.Int32
	var capturedReq pluginsdk.FileExportRequest
	srv, _, _ := newServerWithClock(pluginapi.Identity{}, func() time.Time { return now }, loc)
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapUsageScan,
			pluginapi.CapSessionsRead,
			pluginapi.CapFilesExport,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithUsageScanHandler(func(_ context.Context, _ pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			return pluginsdk.UsageScanResult{Records: sampleRows, Entries: 2, Requests: 2}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapFilesExport, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			exportCalls.Add(1)
			if req.Action != "save" {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "expected save action")
			}
			if err := json.Unmarshal(req.Payload, &capturedReq); err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			decoded, err := base64.StdEncoding.DecodeString(capturedReq.ContentBase64)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			raw, _ := json.Marshal(pluginsdk.FileExportResult{
				Path: capturedReq.Dir + "/" + capturedReq.Filename,
				Size: int64(len(decoded)),
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 空目录必须直接拒绝，严禁调用 CapFilesExport。
	emptyArgs, _ := json.Marshal(map[string]any{"dir": "   "})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.exportCsv",
		Args:      emptyArgs,
	}); err == nil {
		t.Fatal("空目录调用 usage.exportCsv 必须返回错误")
	} else {
		var apiErr *pluginapi.Error
		if !errors.As(err, &apiErr) || apiErr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("空目录应返回 CodeInvalidArgument，got=%v", err)
		}
	}
	if exportCalls.Load() != 0 {
		t.Fatalf("空目录拒绝后不得调用 CapFilesExport，got=%d", exportCalls.Load())
	}

	// 2. 用户取消标记不得写盘。
	cancelArgs, _ := json.Marshal(map[string]any{"dir": "/authorized/dir", "cancelled": true})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.exportCsv",
		Args:      cancelArgs,
	}); err == nil {
		t.Fatal("cancelled=true 不应执行写盘")
	}
	if exportCalls.Load() != 0 {
		t.Fatalf("取消导出后不得调用 CapFilesExport，got=%d", exportCalls.Load())
	}

	// 3. 授权目录按筛选条件写盘精确 CSV 并触发 HostActionNotify(type="success")。
	okArgs, _ := json.Marshal(map[string]any{
		"dir": "/authorized/exports",
		"filter": map[string]any{
			"range":    "today",
			"provider": "anthropic",
		},
	})
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.exportCsv",
		Args:      okArgs,
	})
	if err != nil {
		t.Fatalf("授权目录 usage.exportCsv 失败: %v", err)
	}
	if exportCalls.Load() != 1 {
		t.Fatalf("期望 CapFilesExport 调用 1 次，got=%d", exportCalls.Load())
	}
	if capturedReq.Dir != "/authorized/exports" || capturedReq.Filename != "plume-usage-20261205-153000.csv" || capturedReq.MediaRef != "" {
		t.Fatalf("CapFilesExport 请求参数异常: dir=%q filename=%q mediaRef=%q", capturedReq.Dir, capturedReq.Filename, capturedReq.MediaRef)
	}

	gotCSV, err := base64.StdEncoding.DecodeString(capturedReq.ContentBase64)
	if err != nil {
		t.Fatalf("解码 ContentBase64 失败: %v", err)
	}
	wantCSV, err := ExportCSV(sampleRows[:1], loc)
	if err != nil {
		t.Fatalf("生成预期 CSV 失败: %v", err)
	}
	if !bytes.Equal(gotCSV, wantCSV) {
		t.Fatalf("导出的 CSV 字节与 ExportCSV 不一致:\ngot =%q\nwant=%q", string(gotCSV), string(wantCSV))
	}

	var exportResp exportCSVRPCResponse
	if err := json.Unmarshal(resp.Result, &exportResp); err != nil {
		t.Fatalf("解码 usage.exportCsv 响应失败: %v", err)
	}
	if exportResp.Rows != 1 || exportResp.Filename != "plume-usage-20261205-153000.csv" || exportResp.Path != "/authorized/exports/plume-usage-20261205-153000.csv" {
		t.Fatalf("usage.exportCsv 返回值异常: %+v", exportResp)
	}

	actions := h.HostActions()
	if len(actions) != 1 || actions[0].Kind != uischema.HostActionNotify {
		t.Fatalf("导出成功后应触发 1 次 HostActionNotify，got=%+v", actions)
	}
	if gotType, _ := actions[0].Payload["type"].(string); gotType != "success" {
		t.Fatalf("HostActionNotify 期望 type=success，got=%+v", actions[0].Payload)
	}
}

func TestServerQueryDuplicateCursorProtection(t *testing.T) {
	srv, _, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(pluginapi.CapUsageScan, pluginapi.CapSessionsRead),
		plugintest.WithUsageScanHandler(func(_ context.Context, _ pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			return pluginsdk.UsageScanResult{NextCursor: "stuck-cursor"}, nil
		}),
	)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.query",
		Args:      json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("重复游标应立即报错中止，防止死循环")
	}
}

func TestUsageUIPaletteAndChartInteractionsContract(t *testing.T) {
	_, _, uiFS := NewServer(pluginapi.Identity{})
	cssRaw, err := fs.ReadFile(uiFS, "ui/styles.css")
	if err != nil {
		t.Fatalf("读取 ui/styles.css 失败: %v", err)
	}
	css := string(cssRaw)
	for _, want := range []string{
		"--u-s0: #4F7CFF;",
		"--u-s1: #2BB69B;",
		"--u-s2: #8B7CF6;",
		"--u-s0: #6B93FF;",
		"--u-s1: #42CFAF;",
		"--u-s2: #A495FF;",
		"--plume-settings-bg",
		"--plume-surface-card",
		"--plume-surface-border",
		"--u-miss-bar:",
		"overflow: hidden;",
		"::-webkit-scrollbar",
		`:root[data-theme="dark"]`,
		"@media (prefers-reduced-motion: reduce)",
		"@keyframes barGrowY",
		"@keyframes missBarGrowX",
		"@keyframes hmCellFadeIn",
		".chart-popover",
		".donut-arc",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("ui/styles.css 缺少柔和配色或交互动画契约 %q", want)
		}
	}
	for _, forbidden := range []string{
		"--u-s2: var(--plume-warning",
		"--u-s5: color-mix(in srgb, var(--u-s0) 50%",
		"fill: var(--plume-warning",
		".refresh-indicator",
		"refreshSweep",
		".is-refreshing",
		"@keyframes kpiFadeIn",
	} {
		if strings.Contains(css, forbidden) {
			t.Fatalf("ui/styles.css 不应包含已废弃配色、进度条或延迟白洞动画: %q", forbidden)
		}
	}

	jsRaw, err := fs.ReadFile(uiFS, "ui/app.js")
	if err != nil {
		t.Fatalf("读取 ui/app.js 失败: %v", err)
	}
	js := string(jsRaw)
	for _, want := range []string{
		"function niceMax(",
		"function syncHostTheme(",
		"function prefersReducedMotion(",
		"function setHighlight(",
		"function updateStackedPopover(",
		"function showHeatPopover(",
		"function setSkeletonVisible(",
		"function signalSurfaceReady(",
		"window.plume.ready",
		"minLabelGap",
		"state.kpiNodes",
		"loadReport({ silent: true })",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("ui/app.js 缺少刻度规整/主题同步/交互动画/首帧就绪契约 %q", want)
		}
	}
	for _, forbidden := range []string{"setRefreshingVisual", "refreshIndicator", "stackedTip"} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("ui/app.js 不应保留已移除的进度条或重复提示节点 %q", forbidden)
		}
	}

	htmlRaw, err := fs.ReadFile(uiFS, "ui/index.html")
	if err != nil {
		t.Fatalf("读取 ui/index.html 失败: %v", err)
	}
	htmlStr := string(htmlRaw)
	for _, want := range []string{
		`data-plume-manual-ready="1"`,
		`id="loading-skeleton"`,
		`aria-busy="true"`,
		`plume-skeleton`,
		`plume-skeleton-ring`,
		`id="content-panels" class="panels is-hidden"`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("ui/index.html 缺少首屏统一骨架屏与手动就绪契约 %q", want)
		}
	}
	for _, forbidden := range []string{`id="refresh-indicator"`, `id="stacked-tip"`} {
		if strings.Contains(htmlStr, forbidden) {
			t.Fatalf("ui/index.html 不应保留已移除的进度条或重复提示节点 %q", forbidden)
		}
	}
}

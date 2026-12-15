// viewport_smart_test.go 验证 Agent 默认桌面视口（1280×800）、browser_open 视口参数透传、
// 快照视口尺寸回传（innerWidth×innerHeight / targetWidth×targetHeight / preset / zoom）以及技能文档指引。
package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/workspace"
)

func TestAgentDefaultDesktopViewportAndOpenParamsAndSnapshotInfo(t *testing.T) {
	drv := newFakeDriver()
	mgr := NewManager(drv, nil)

	// 1. 用户手动新开标签保持 responsive 自由适应；Agent 新开标签默认初始化为 desktop 1280×800。
	userPrep, err := mgr.PrepareOpenTab("s-vp", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://manual.example.com", DisplayLabel: "manual.example.com",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if userPrep.Info.Viewport.Preset != ViewportResponsive {
		t.Fatalf("用户手动开页应保持 responsive，实际 %+v", userPrep.Info.Viewport)
	}

	agentPrep, err := mgr.PrepareOpenTab("s-vp", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://admin.example.com/orders", DisplayLabel: "admin.example.com",
	}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if agentPrep.Info.Viewport.Preset != ViewportDesktop || agentPrep.Info.Viewport.Width != 1280 || agentPrep.Info.Viewport.Height != 800 {
		t.Fatalf("Agent 主动新开页默认应为 desktop 1280×800，实际 %+v", agentPrep.Info.Viewport)
	}

	// 2. browser_open 默认 desktop 并将 viewport（preset/target/innerWidth/innerHeight）输出到快照中。
	tools, _ := NewTools(mgr, ToolOptions{})
	var openT agent.Tool
	for _, tl := range tools {
		if tl.Definition().Name == ToolOpen {
			openT = tl
		}
	}
	if openT == nil {
		t.Fatal("missing browser_open tool")
	}
	tc := newAutomationToolContext("s-tool-vp")
	out := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://admin.example.com/orders"}`))
	if out.IsError {
		t.Fatalf("browser_open failed: %+v", out)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out.Content), &payload); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	vpMap, ok := payload["viewport"].(map[string]any)
	if !ok {
		t.Fatalf("快照输出缺少 viewport 字段：%s", out.Content)
	}
	if vpMap["preset"] != "desktop" || vpMap["targetWidth"] != float64(1280) || vpMap["targetHeight"] != float64(800) ||
		vpMap["innerWidth"] != float64(1280) || vpMap["innerHeight"] != float64(800) {
		t.Fatalf("默认桌面视口快照字段不符合预期：%+v", vpMap)
	}

	// 3. browser_open 显式传入 viewport=mobile 或自定义 width/height 时一步生效。
	outMob := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://m.example.com","newTab":true,"viewport":"mobile"}`))
	if outMob.IsError {
		t.Fatalf("browser_open mobile failed: %+v", outMob)
	}
	var mobPayload map[string]any
	if err := json.Unmarshal([]byte(outMob.Content), &mobPayload); err != nil {
		t.Fatal(err)
	}
	mobVP := mobPayload["viewport"].(map[string]any)
	if mobVP["preset"] != "mobile" || mobVP["targetWidth"] != float64(390) || mobVP["targetHeight"] != float64(844) {
		t.Fatalf("browser_open(viewport=mobile) 未生效：%+v", mobVP)
	}

	outCustom := openT.Execute(context.Background(), tc, json.RawMessage(`{"url":"https://wide.example.com","newTab":true,"width":1440,"height":900}`))
	if outCustom.IsError {
		t.Fatalf("browser_open custom failed: %+v", outCustom)
	}
	var custPayload map[string]any
	if err := json.Unmarshal([]byte(outCustom.Content), &custPayload); err != nil {
		t.Fatal(err)
	}
	custVP := custPayload["viewport"].(map[string]any)
	if custVP["preset"] != "custom" || custVP["targetWidth"] != float64(1440) || custVP["targetHeight"] != float64(900) {
		t.Fatalf("browser_open(width=1440,height=900) 未生效：%+v", custVP)
	}

	// 4. Agent 复用先前人工打开的 responsive 旧标签时，自动升级为 desktop 1280×800 防窄面板压碎布局。
	reused, err := mgr.PrepareOpenTab("s-vp", ResolvedTarget{
		Kind: TargetHTTP, URL: "https://manual.example.com", DisplayLabel: "manual.example.com",
	}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if reused.Info.Viewport.Preset != ViewportDesktop || reused.Info.Viewport.Width != 1280 {
		t.Fatalf("Agent 复用 responsive 旧标签应自动升级为 desktop 1280×800，实际 %+v", reused.Info.Viewport)
	}

	// 5. browser_screenshot 支持 savePath 直存工作区 PNG（避免子 Agent 翻 ~/.plume-mygo/session-media）。
	var shotT agent.Tool
	for _, tl := range tools {
		if tl.Definition().Name == ToolScreenshot {
			shotT = tl
		}
	}
	wsDir := t.TempDir()
	tcSave := newAutomationToolContext("s-tool-vp")
	tcSave.Scope = workspace.Scope{CWD: wsDir}
	shotOut := shotT.Execute(context.Background(), tcSave, json.RawMessage(`{"savePath":"output/agent-b-final.png"}`))
	if shotOut.IsError {
		t.Fatalf("browser_screenshot(savePath) failed: %+v", shotOut)
	}
	savedFile := filepath.Join(wsDir, "output", "agent-b-final.png")
	st, statErr := os.Stat(savedFile)
	if statErr != nil || st.Size() == 0 {
		t.Fatalf("savePath 目标截图应成功落盘且非空：err=%v stat=%v", statErr, st)
	}
	wantSaved := workspace.Canonical(savedFile)
	var shotPayload map[string]any
	if err := json.Unmarshal([]byte(shotOut.Content), &shotPayload); err != nil || shotPayload["savedPath"] != wantSaved {
		t.Fatalf("browser_screenshot 返回应包含 savedPath=%q，实际=%s", wantSaved, shotOut.Content)
	}

	// 6. 内置技能指引必须包含默认桌面视口、切移动端与 savePath 直存说明。
	skill := BuiltinSkillMarkdown()
	if !strings.Contains(skill, "1280×800") || !strings.Contains(skill, "innerWidth") || !strings.Contains(skill, "savePath") {
		t.Fatalf("skill_browser.md 缺少智能视口或 savePath 指引：%s", skill)
	}
}

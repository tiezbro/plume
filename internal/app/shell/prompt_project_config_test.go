// prompt_project_config_test.go 端到端验证 P3-01（个性化设置/预设继承/合成消息隐藏）与 P3-02（7 类项目配置覆写、告警去重与焦点刷新）。
package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"

	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

func TestPhase3AProjectConfigFullOverridesAndNoticeDedup(t *testing.T) {
	h := newHarness(t)
	projDir := t.TempDir()
	plumeDir := filepath.Join(projDir, ".plume")
	if err := os.MkdirAll(plumeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(plumeDir, "config.json")
	cfgJSON := `{
  "defaultModel": "p/proj-model",
  "favoriteModels": ["p/proj-model"],
  "imageModel": "p/img-proj",
  "thinking": "high",
  "permissionMode": "ask",
  "personalization": {
    "customInstructions": "Use strict Go style",
    "tone": "concise"
  },
  "retryPolicy": {
    "network": { "retries": 2, "intervalMs": 2000 }
  },
  "apiKey": "secret-should-be-refused",
  "alwaysAllow": ["bash"]
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	h.app.Models = []state.ComposerModel{
		{Id: "p/global-model", ProviderID: "p", ModelID: "global-model", Name: "Global"},
		{Id: "p/proj-model", ProviderID: "p", ModelID: "proj-model", Name: "Proj"},
	}
	h.app.Prefs.Model = "p/global-model"
	h.app.Prefs.ThinkingEffort = "low"
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)
	h.app.Prefs.Personalization = &state.PersonalizationPrefs{
		CustomInstructions: "Global rule",
		Tone:               "friendly",
	}

	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	if proj == nil {
		t.Fatal("添加项目目录失败")
	}
	h.app.Prefs.SelectedProjectID = proj.ID

	// 1. 首次刷新项目配置：应触发 refused + loosened 两条 warning Toast，且重复刷新同一配置不再重复弹 Toast。
	h.app.PendingToasts = nil
	h.app.AgentRuntime.ProjectNoticeSigs = nil
	var captured []string
	collectToasts := func() {
		for _, toast := range h.app.PendingToasts {
			if toast.Type == "warning" {
				captured = append(captured, toast.Title)
			}
		}
		h.app.PendingToasts = nil
	}
	sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, projDir)
	h.applyUntil("首次加载项目配置", func() bool {
		collectToasts()
		return h.app.Workspace.ProjectCfgLoaded && h.app.Workspace.ProjectCfgCWD == projDir
	})
	collectToasts()
	firstToastCount := len(captured)
	if firstToastCount < 2 {
		t.Fatalf("首进带 refused+loosened 的项目配置应弹出告警 Toast，got=%d (%+v)", firstToastCount, captured)
	}

	sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, projDir)
	h.applyUntil("重复刷新项目配置", func() bool {
		collectToasts()
		return h.app.Workspace.ProjectCfgLoaded
	})
	collectToasts()
	if len(captured) != firstToastCount {
		t.Fatalf("相同项目配置告警重复刷新不应刷屏：want=%d got=%d (%+v)", firstToastCount, len(captured), captured)
	}

	// 2. 验证 7 类覆写：模型、思考深度、权限收紧、个性化深合并、重试策略。
	if gotModel, ok := h.app.ModelForSession(""); !ok || gotModel.Id != "p/proj-model" {
		t.Fatalf("空白会话应采用项目 defaultModel=p/proj-model，got=%+v ok=%v", gotModel, ok)
	}
	if gotEffort := h.app.ThinkingEffortForSession(""); gotEffort != llm.ThinkingHigh {
		t.Fatalf("空白会话应采用项目 thinking=high，got=%q", gotEffort)
	}
	effPerm, promptCfg, retrySrc := h.app.turns.ResolveTurnProjectConfig(
		"sess-1", "", projDir, "Proj", h.app.GlobalProjectSnapshot(), agent.PermissionFull,
	)
	if effPerm != agent.PermissionAsk {
		t.Fatalf("项目配置 permissionMode=ask 应收紧全局 full 权限，got=%q", effPerm)
	}
	if promptCfg.Tone != prompt.ToneConcise || promptCfg.CustomInstructions != "Use strict Go style" {
		t.Fatalf("项目 personalization 覆写未生效：got=%+v", promptCfg)
	}
	rp := retrySrc()
	if rp.Network.Retries == nil || *rp.Network.Retries != 2 || rp.Network.IntervalMs != 2000 {
		t.Fatalf("项目 retryPolicy.network 覆写未生效：got=%+v", rp.Network)
	}

	// 3. 修复配置消除告警，再重新破坏配置：窗口重获焦点刷新后应再次提醒。
	if err := os.WriteFile(cfgPath, []byte(`{"thinking":"medium"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("修好配置后清除告警", func() bool {
		collectToasts()
		return h.app.Workspace.ProjectCfgLoaded && len(h.app.Workspace.ProjectCfg.Refused) == 0 && len(h.app.Workspace.ProjectCfg.Loosened) == 0
	})
	if err := os.WriteFile(cfgPath, []byte(`{"apiKey":"again"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("再次破坏配置后重新告警", func() bool {
		collectToasts()
		return h.app.Workspace.ProjectCfgLoaded && len(h.app.Workspace.ProjectCfg.Refused) == 1
	})
	collectToasts()
	if len(captured) <= firstToastCount {
		t.Fatalf("项目配置修好后再出现敏感键应重新弹出告警 Toast，got=%d (%+v)", len(captured), captured)
	}

	// 4. 确认 EffectiveProjectConfigFor 返回包含数组整体替换标识的结构。
	if err := os.WriteFile(cfgPath, []byte(`{"favoriteModels":["p/proj-model"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := project.LoadProjectConfigWithGlobal(projDir, h.app.GlobalProjectSnapshot())
	if !cfg.Effective.HasFavoriteModels || len(cfg.Overrides) == 0 || cfg.Overrides[0].Kind != "array" {
		t.Fatalf("favoriteModels 应标记为 array 整体替换：got=%+v", cfg)
	}
}

func TestPhase3AShowSessionSkipsSyntheticMessages(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, s.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "正常用户提问"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, s.ID, llm.Message{
		Role:      llm.RoleUser,
		Synthetic: true,
		MidTurn:   true,
		Content:   []llm.Content{{Type: "text", Text: "内部续写指令不应展示"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, s.ID, llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "模型正式回复"}},
	}); err != nil {
		t.Fatal(err)
	}

	h.app.sessions.ShowSession(s.ID)
	h.applyUntil("等待会话加载完成", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading
	})
	v := h.app.Views[s.ID]
	if len(v.Messages) != 2 {
		t.Fatalf("Synthetic 内部消息应被 showSession 隐藏，期望 2 条展示消息，got=%d", len(v.Messages))
	}
	for _, msg := range v.Messages {
		if strings.Contains(msg.Text, "内部续写指令") {
			t.Fatalf("Synthetic 消息意外泄漏到了会话视图：%q", msg.Text)
		}
	}
}

func TestPhase3ARevertToEmptyResetsPresetForkRetainsPersonaAndCacheSig(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()

	// 1. 准备两套不同身份预设，选中 "coding" 绑定到原会话 s1。
	if h.app.RT.Data.PromptPresets == nil {
		h.app.RT.Data.PromptPresets = prompt.NewPresetStore(h.app.DataDir, nil)
	}
	ps := h.app.RT.Data.PromptPresets
	if err := ps.Select("coding"); err != nil {
		t.Fatal(err)
	}
	s1, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p1 := ps.ForRequest(s1.ID, "", true)
	if !strings.Contains(p1.Identity, "software") && !strings.Contains(strings.ToLower(p1.Identity), "code") {
		t.Fatalf("s1 应锁定 coding 身份预设，got=%q", p1.Identity)
	}
	_ = h.store.Append(ctx, s1.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一条消息"}}})
	_ = h.store.Append(ctx, s1.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一条回复"}}})
	_ = h.store.UpdateContext(ctx, s1.ID, func(cur *session.ContextRecord) {
		cur.Runs = []session.CompactionRun{{ID: "r1", Status: "done", AfterSeq: 1}}
		cur.Estimate = &session.ContextEstimate{SystemPrompt: 300, Messages: 500}
		cur.Stop = &session.TurnStop{Reason: session.StopReasonAborted}
	})

	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	v1 := h.app.Views[s1.ID]
	if len(v1.CompactionRuns) != 1 || v1.ContextEstimate == nil || v1.LastStop == nil {
		t.Fatalf("加载后内存视图应带有历史压缩与停机状态，runs=%d est=%v stop=%v", len(v1.CompactionRuns), v1.ContextEstimate, v1.LastStop)
	}

	// 2. 分叉会话（全局随后切回 general 并立刻删除原会话 s1 身份）：子会话必须已独立持久化原父会话 coding 身份。
	if err := ps.Select("general"); err != nil {
		t.Fatal(err)
	}
	sessionops.ForkAtMessageFor(&h.app.App, "", v1.Messages[1], h.app.sessions.OpenSession)
	h.applyUntil("等待分叉完成", func() bool { return h.app.CurrentID != "" && h.app.CurrentID != s1.ID })
	forkedID := h.app.CurrentID
	// 立刻遗忘原父会话身份，模拟随后删除原会话。
	ps.Forget(s1.ID)
	gotForkPersona := ps.ForRequest(forkedID, "", false)
	if gotForkPersona.Identity != p1.Identity {
		t.Fatalf("分叉后即使父会话被删，子会话仍应保持原父身份：\nwant=%q\ngot =%q", p1.Identity, gotForkPersona.Identity)
	}

	// 3. 切回 s1 并撤回至第 0 条（清空会话）：应同步清理内存 CompactionRuns/ContextEstimate/LastStop，并 Forget(s1) 使下轮采用最新全局 general 身份。
	h.app.sessions.OpenSession(s1.ID)
	h.app.MainWindow().Confirms.Revert = &state.RevertConfirmState{SessionID: s1.ID, Seq: 0, Restore: "第一条消息"}
	sessionops.ConfirmRevertMessage(&h.app.App)
	h.applyUntil("等待撤回清空完成", func() bool { return !v1.Truncating && len(v1.Messages) == 0 })
	if len(v1.CompactionRuns) != 0 || v1.ContextEstimate != nil || v1.LastStop != nil {
		t.Fatalf("撤回至第 0 条后内存视图压缩/估算/停机残留必须同步清零：runs=%+v est=%+v stop=%+v", v1.CompactionRuns, v1.ContextEstimate, v1.LastStop)
	}
	afterResetPersona := ps.ForRequest(s1.ID, "", true)
	if afterResetPersona.Identity == p1.Identity {
		t.Fatalf("清空会话后应 Forget 旧 coding 身份并重新绑定最新 general 预设")
	}

	// 4. 修改全局默认偏好后，WorkspaceCache 必须因 CfgSnapSig 变化即时重算 Overrides（不再返回过期缓存）。
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".plume", "config.json"), []byte(`{"defaultModel":"p/m1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.Prefs.Model = "p/other"
	cfg1 := sidebarproj.EffectiveProjectConfigFor(&h.app.App, projDir)
	if len(cfg1.Overrides) != 1 || cfg1.Overrides[0].Key != "defaultModel" {
		t.Fatalf("全局与项目模型不同时应展示 defaultModel 覆写，got=%+v", cfg1.Overrides)
	}
	h.app.Prefs.Model = "p/m1"
	cfg2 := sidebarproj.EffectiveProjectConfigFor(&h.app.App, projDir)
	if len(cfg2.Overrides) != 0 {
		t.Fatalf("修改全局默认模型与项目一致后缓存应立即失效并清空 Overrides，got=%+v", cfg2.Overrides)
	}
}

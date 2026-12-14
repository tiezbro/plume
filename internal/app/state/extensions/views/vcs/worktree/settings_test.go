// settings_test.go 完整无头测试 V02 BuildSettings：1:1 对齐 c9e681b7 控件结构（选择目录、仅定位+删除双钮、
// 无多余页顶横幅/保存按钮）、配置读写与合批刷新保焦草稿、移除与清理二次确认（锁定目标与脏树保护）、
// 开关保存失败回滚、保留上限步进、主题/语言热切与卸载清理。
package worktree

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestBuildSettingsBatchedRefreshPreservesFocusedKeepDraft(t *testing.T) {
	cfg := pluginapi.WorktreeConfig{
		RootDir:    "/tmp/wt-initial",
		FetchFirst: false,
		AutoClean:  false,
		KeepLimit:  15,
	}
	resolved := "/resolved/wt-initial"

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeGetConfig:
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: resolved}), nil)
		case rpcWorktreeList:
			done(mustJSON(t, pluginapi.WorktreeListResponse{
				Items:           nil,
				Config:          cfg,
				ResolvedRootDir: resolved,
			}), nil)
		case rpcWorktreeSaveConfig:
			var req pluginapi.WorktreeSaveConfigRequest
			_ = json.Unmarshal(args, &req)
			cfg = req.Config
			resolved = "/resolved/" + strings.TrimLeft(cfg.RootDir, "/")
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: resolved}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "settings",
		SurfaceID: "plume.worktree:settings",
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			BuildSettings(view, Deps{})
		})
	}, 900, 720)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 聚焦「保留上限」输入框并编辑为 "42"（尚未提交）。
	m := locales.In("zh-Hans")
	clickTextInputByLabel(t, tester, m.WtSettingsKeepLimitLabel())
	tester.Frame()
	tester.Key(0, ui.KeyBackspace)
	tester.Key(0, ui.KeyBackspace)
	tester.Type("42")
	tester.Frame()

	// 模拟后台合批刷新更新 RootDir，验证聚焦中的 keep 输入草稿 "42" 完整保留而 RootDir 同步更新。
	cfg.RootDir = "/tmp/wt-batched-updated"
	resolved = "/resolved/wt-batched-updated"
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{})
		h.emit(eventWorktreeChanged, map[string]any{})
	})
	tester.Frame()
	tester.Frame()

	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "/resolved/wt-batched-updated") {
		t.Fatalf("合批刷新应同步更新根目录展示，texts=%v", tester.Texts())
	}
	var rootVal, keepVal string
	for _, node := range tester.AccessAll() {
		if node.Name == m.WtSettingsRootLabel() && node.Value != "" {
			rootVal = node.Value
		}
		if node.Name == m.WtSettingsKeepLimitLabel() && node.Value != "" {
			keepVal = node.Value
		}
	}
	if rootVal != "/tmp/wt-batched-updated" {
		t.Fatalf("合批刷新应更新未聚焦的根目录输入值，got=%q", rootVal)
	}
	if gotKeep := tester.TextInputState().Text; gotKeep != "42" && keepVal != "42" {
		t.Fatalf("合批刷新必须保留聚焦中保留数输入框草稿 42，inputState=%q accessVal=%q", gotKeep, keepVal)
	}

	// 按 Enter 提交草稿 42，验证走 worktree.save_config 持久化。
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if cfg.KeepLimit != 42 {
		t.Fatalf("按 Enter 后应保存 KeepLimit=42，实际=%d", cfg.KeepLimit)
	}
	assertCleanSignals(t, tester)
}

func TestBuildSettingsRemoveConfirmLocksTargetDirtyGuardCleanAndSwitchRollback(t *testing.T) {
	cfg := pluginapi.WorktreeConfig{RootDir: "~/.plume-mygo/worktrees", KeepLimit: 15}
	items := []pluginapi.WorktreeManagedItem{
		{
			SessionID:         "s-clean",
			ProjectID:         "p1",
			HasActiveWorktree: true,
			Branch:            "plume/clean-target",
			Base:              "main",
			Root:              "/tmp/wt/clean",
			RepoRoot:          "/tmp/repo-alpha",
			Exists:            true,
			UnmergedCount:     2,
		},
		{
			SessionID:         "s-dirty",
			ProjectID:         "p1",
			HasActiveWorktree: true,
			Branch:            "plume/dirty-guard",
			Base:              "main",
			Root:              "/tmp/wt/dirty",
			RepoRoot:          "/tmp/repo-alpha",
			Exists:            true,
			Dirty:             true,
			Uncommitted:       []string{"a.go"},
		},
		{
			SessionID:         "s-conf",
			ProjectID:         "p1",
			HasActiveWorktree: true,
			Branch:            "plume/conflicted",
			Base:              "main",
			Root:              "/tmp/wt/conf",
			RepoRoot:          "/tmp/repo-alpha",
			Exists:            true,
			Conflicted:        true,
			ConflictFiles:     []string{"c1.go", "c2.go"},
		},
	}

	var (
		removedReqs  []pluginapi.WorktreeRemoveRequest
		cleanCalls   int
		revealSID    string
		saveFailOnce bool
	)

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeGetConfig:
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
		case rpcWorktreeList:
			done(mustJSON(t, pluginapi.WorktreeListResponse{Items: items, Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
		case rpcWorktreeSaveConfig:
			if saveFailOnce {
				saveFailOnce = false
				done(nil, errors.New("disk full"))
				return
			}
			var req pluginapi.WorktreeSaveConfigRequest
			_ = json.Unmarshal(args, &req)
			cfg = req.Config
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
		case rpcWorktreeRemove:
			var req pluginapi.WorktreeRemoveRequest
			_ = json.Unmarshal(args, &req)
			removedReqs = append(removedReqs, req)
			var next []pluginapi.WorktreeManagedItem
			for _, it := range items {
				if it.SessionID != req.SessionID {
					next = append(next, it)
				}
			}
			items = next
			done(mustJSON(t, pluginapi.WorktreeRemoveResponse{OK: true, SessionID: req.SessionID, Branch: "plume/clean-target"}), nil)
		case rpcWorktreeClean:
			cleanCalls++
			done(mustJSON(t, pluginapi.WorktreeCleanResponse{CleanedSessionIDs: []string{"s-idle"}}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "settings",
		SurfaceID: "plume.worktree:settings",
		SessionID: "s-clean",
	})
	deps := Deps{
		Reveal: func(sessionID string) error {
			revealSID = sessionID
			return nil
		},
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			BuildSettings(view, deps)
		})
	}, 900, 760)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")

	// 0. 严格对齐 c9e681b7：无多余保存按钮，每行仅含定位+删除两个图标按钮（不含同步/合并/中止/解决/清错钮）。
	forbiddenLabels := []string{
		m.CommonSave(),
		m.WtMenuSyncFromBase("main"),
		m.WtMenuMergeToBase("main"),
		m.WtMenuAbortSync(),
		m.WtMenuResolveConflict(),
		m.WtCreateFailedDismiss(),
	}
	var revealCount, delCount int
	for _, node := range tester.AccessAll() {
		for _, bad := range forbiddenLabels {
			if node.Name == bad {
				t.Fatalf("V02 设置页不应渲染多余控件 %q", bad)
			}
		}
		if node.Name == revealMenuLabel(m) {
			revealCount++
		}
		if node.Name == m.WtSettingsDeleteConfirmTitle() {
			delCount++
		}
	}
	if revealCount != len(items) || delCount != len(items) {
		t.Fatalf("每行必须精确渲染定位+删除 2 个按钮：items=%d reveal=%d del=%d", len(items), revealCount, delCount)
	}

	// 1. 脏树保护：点击第 2 行（s-dirty）删除按钮，确认框显示脏树警告且禁用确认删除按钮。
	clickNthAccessByName(t, tester, m.WtSettingsDeleteConfirmTitle(), 1)
	tester.Frame()
	dirtyJoined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(dirtyJoined, "plume/dirty-guard") || !strings.Contains(dirtyJoined, m.WtWhyUncommitted(1)) {
		t.Fatalf("脏树删除确认框应显示脏树分支与保护警告，texts=%v", tester.Texts())
	}
	_ = tester.Click(m.CommonDelete())
	tester.Frame()
	if len(removedReqs) != 0 {
		t.Fatalf("脏树保护生效时禁止触发 worktree.remove，got=%+v", removedReqs)
	}
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("取消脏树确认框失败：%v", err)
	}
	tester.Frame()

	// 2. 移除确认锁定打开时的目标会话：打开第 1 行（s-clean）确认框后，后台改列表顺序再确认仍删除 s-clean。
	clickNthAccessByName(t, tester, m.WtSettingsDeleteConfirmTitle(), 0)
	tester.Frame()
	if !strings.Contains(strings.Join(tester.Texts(), "\n"), m.WtSettingsStatusUnmerged(2)) {
		t.Fatalf("未合并干净树确认框应提示分支保留，texts=%v", tester.Texts())
	}
	items[0], items[1] = items[1], items[0]
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"sessionId": "s-dirty"})
	})
	tester.Frame()
	if err := tester.Click(m.CommonDelete()); err != nil {
		t.Fatalf("确认移除干净树失败：%v", err)
	}
	tester.Frame()
	if len(removedReqs) != 1 || removedReqs[0].SessionID != "s-clean" || removedReqs[0].Force {
		t.Fatalf("移除确认框必须锁定打开时的 s-clean 且安全删除，got=%+v", removedReqs)
	}

	// 3. 清理二次确认：点「立即清理」先弹确认框不直接清理，点取消零调用，再确认后调用 worktree.clean。
	if err := tester.Click(m.WtSettingsCleanNow()); err != nil {
		t.Fatalf("点击立即清理按钮失败：%v", err)
	}
	tester.Frame()
	if cleanCalls != 0 {
		t.Fatalf("打开清理确认框阶段不得提前调用 worktree.clean，got=%d", cleanCalls)
	}
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("取消清理确认框失败：%v", err)
	}
	tester.Frame()
	if cleanCalls != 0 {
		t.Fatalf("取消清理确认框后调用次数应仍为 0，got=%d", cleanCalls)
	}
	if err := tester.Click(m.WtSettingsCleanNow()); err != nil {
		t.Fatalf("再次点击立即清理失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.WtSettingsCleanNow()); err != nil {
		t.Fatalf("确认清理失败：%v", err)
	}
	tester.Frame()
	if cleanCalls != 1 {
		t.Fatalf("确认清理后应调用 1 次 worktree.clean，calls=%d", cleanCalls)
	}
	if tester.HasText(m.WtSettingsCleanedToast(1)) {
		t.Fatal("设置页不应再渲染已移除的页顶内联结果横幅")
	}

	// 4. 定位按钮传入当前首行对应会话 s-dirty。
	clickNthAccessByName(t, tester, revealMenuLabel(m), 0)
	tester.Frame()
	if revealSID != "s-dirty" {
		t.Fatalf("定位按钮应传入对应行会话 s-dirty，实际=%q", revealSID)
	}

	// 5. 配置保存失败时回滚拨动开关状态，不静默滞留脏状态。
	saveFailOnce = true
	if err := tester.Click(m.WtSettingsFetchLabel()); err != nil {
		t.Fatalf("点击先拉取开关失败：%v", err)
	}
	tester.Frame()
	if cfg.FetchFirst {
		t.Fatalf("保存失败后配置不应更新，fetch=%v", cfg.FetchFirst)
	}
	for _, node := range tester.AccessAll() {
		if node.Role == ui.RoleSwitch && node.Name == m.WtSettingsFetchLabel() && node.Checked {
			t.Fatal("保存失败后先拉取开关 UI 必须回滚为未选中态")
		}
	}
	assertCleanSignals(t, tester)
}

func TestBuildSettingsPickRootDirAndKeepStepper(t *testing.T) {
	cfg := pluginapi.WorktreeConfig{RootDir: "/tmp/wt", KeepLimit: 15}
	resolved := "/resolved/tmp/wt"
	saveCalls := 0
	pickResults := []string{"", "/picked/wt-root"}
	pickIdx := 0

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeGetConfig:
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: resolved}), nil)
		case rpcWorktreeList:
			done(mustJSON(t, pluginapi.WorktreeListResponse{Config: cfg, ResolvedRootDir: resolved}), nil)
		case rpcWorktreeSaveConfig:
			saveCalls++
			var req pluginapi.WorktreeSaveConfigRequest
			_ = json.Unmarshal(args, &req)
			cfg = req.Config
			resolved = "/resolved/" + strings.TrimLeft(cfg.RootDir, "/")
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: resolved}), nil)
		}
	}

	deps := Deps{
		PickRootDir: func(done func(string, error)) {
			res := ""
			if pickIdx < len(pickResults) {
				res = pickResults[pickIdx]
				pickIdx++
			}
			done(res, nil)
		},
	}

	view := h.makeView(pluginsurface.View{
		PluginID: "plume.worktree", SlotID: "settings", SurfaceID: "plume.worktree:settings",
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildSettings(view, deps)
		})
	}, 900, 760)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")

	// 1. 「选择目录」取消选择时不触发 save_config；选中真实目录后立即保存并刷新展示。
	if err := tester.Click(m.WtSettingsRootChoose()); err != nil {
		t.Fatalf("点击选择目录按钮失败：%v", err)
	}
	tester.Frame()
	if saveCalls != 0 {
		t.Fatalf("取消目录选择不得调用 save_config，got=%d", saveCalls)
	}
	if err := tester.Click(m.WtSettingsRootChoose()); err != nil {
		t.Fatalf("再次点击选择目录按钮失败：%v", err)
	}
	tester.Frame()
	if saveCalls != 1 || cfg.RootDir != "/picked/wt-root" {
		t.Fatalf("选择目录后应持久化 /picked/wt-root，calls=%d cfg=%+v", saveCalls, cfg)
	}
	if !strings.Contains(strings.Join(tester.Texts(), "\n"), "/resolved/picked/wt-root") {
		t.Fatalf("选择目录后应同步刷新解析路径展示，texts=%v", tester.Texts())
	}

	// 2. 保留上限 +/- 步进按钮保存并生效。
	if err := tester.Click("+"); err != nil {
		t.Fatalf("点击保留上限 + 按钮失败：%v", err)
	}
	tester.Frame()
	if cfg.KeepLimit != 16 {
		t.Fatalf("点击 + 后 KeepLimit 应为 16，实际=%d", cfg.KeepLimit)
	}
	if err := tester.Click("-"); err != nil {
		t.Fatalf("点击保留上限 - 按钮失败：%v", err)
	}
	tester.Frame()
	if cfg.KeepLimit != 15 {
		t.Fatalf("点击 - 后 KeepLimit 应恢复为 15，实际=%d", cfg.KeepLimit)
	}
	assertCleanSignals(t, tester)
}

func TestBuildSettingsReactiveThemeLocaleAndCleanup(t *testing.T) {
	cfg := pluginapi.WorktreeConfig{RootDir: "/tmp/wt", KeepLimit: 15}
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeGetConfig:
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/tmp/wt"}), nil)
		case rpcWorktreeList:
			done(mustJSON(t, pluginapi.WorktreeListResponse{Config: cfg, ResolvedRootDir: "/tmp/wt"}), nil)
		}
	}

	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	mounted := ui.NewSignal(true)
	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "settings",
		SurfaceID: "plume.worktree:settings",
	})

	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.Bind(palSig)
		ui.Show(mounted.Get, func() {
			BuildSettings(view, Deps{})
		})
	}, 840, 640)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if !tester.HasText(locales.In("zh-Hans").WtSettingsListEmpty()) {
		t.Fatalf("中文空态文案缺失，texts=%v", tester.Texts())
	}

	// 热切深色主题与英文语言，校验文案原地切换且零信号违规。
	c.Post(func() {
		dark := theme.Compute(true, theme.AccentBlue, 0.5)
		dark.Reduced = true
		palSig.Set(dark)
	})
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(locales.In("en").WtSettingsListEmpty()) {
		t.Fatalf("切英文后应展示英文空态，texts=%v", tester.Texts())
	}
	assertCleanSignals(t, tester)

	// 卸载清理订阅。
	c.Post(func() { mounted.Set(false) })
	tester.Frame()
	if h.unsubscribed != 1 {
		t.Fatalf("设置页卸载应经 ui.OnCleanup 注销订阅，got=%d", h.unsubscribed)
	}
}

func TestBuildSettingsSerialConfigSavesProjectNameRevealRootAndConfirmCopy(t *testing.T) {
	cfg := pluginapi.WorktreeConfig{RootDir: "/tmp/wt", KeepLimit: 15}
	items := []pluginapi.WorktreeManagedItem{
		{
			SessionID:         "s-1",
			ProjectID:         "p-custom",
			ProjectName:       "自定义项目名",
			HasActiveWorktree: true,
			Branch:            "plume/unmerged-clean",
			Base:              "main",
			Root:              "/tmp/wt/s-1",
			RepoRoot:          "/tmp/fallback-repo-name",
			Exists:            true,
			UnmergedCount:     2,
		},
		{
			SessionID:         "s-2",
			ProjectID:         "p-custom",
			ProjectName:       "自定义项目名",
			HasActiveWorktree: true,
			Branch:            "plume/dirty-one",
			Base:              "main",
			Root:              "/tmp/wt/s-2",
			RepoRoot:          "/tmp/fallback-repo-name",
			Exists:            true,
			Dirty:             true,
			Uncommitted:       []string{"a.go", "b.go"},
		},
		{
			SessionID:         "s-3",
			ProjectID:         "p-custom",
			ProjectName:       "自定义项目名",
			HasActiveWorktree: true,
			Branch:            "plume/dirty-two",
			Base:              "main",
			Root:              "/tmp/wt/s-3",
			RepoRoot:          "/tmp/fallback-repo-name",
			Exists:            true,
			Dirty:             true,
			Uncommitted:       []string{"c.go"},
		},
	}

	var (
		savePending []func()
		savedReqs   []pluginapi.WorktreeConfig
		revealRoot  string
		revealCWD   string
		toastErr    string
	)
	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeGetConfig:
			done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
		case rpcWorktreeList:
			done(mustJSON(t, pluginapi.WorktreeListResponse{Items: items, Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
		case rpcWorktreeSaveConfig:
			var req pluginapi.WorktreeSaveConfigRequest
			_ = json.Unmarshal(args, &req)
			savedReqs = append(savedReqs, req.Config)
			savePending = append(savePending, func() {
				cfg = req.Config
				done(mustJSON(t, pluginapi.WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/resolved/wt"}), nil)
			})
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "settings",
		SurfaceID: "plume.worktree:settings",
	})
	deps := Deps{
		Reveal: func(sid string) error {
			revealCWD = sid
			return nil
		},
		RevealRoot: func(sid string) error {
			revealRoot = sid
			return errors.New("finder denied")
		},
		NotifyError: func(msg string) {
			toastErr = msg
		},
	}
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildSettings(view, deps)
		})
	}, 900, 760)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")

	// 1. 连续点击两个开关（首次保存在途时点第二个开关）：串行队列合并两项修改，不吞后一次切换。
	if err := tester.Click(m.WtSettingsFetchLabel()); err != nil {
		t.Fatalf("点击先拉取开关失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.WtSettingsAutoCleanLabel()); err != nil {
		t.Fatalf("点击自动清理开关失败：%v", err)
	}
	tester.Frame()
	if len(savedReqs) != 1 || !savedReqs[0].FetchFirst || savedReqs[0].AutoClean {
		t.Fatalf("首次在途保存应仅提交 FetchFirst=true，got=%+v", savedReqs)
	}
	first := savePending[0]
	savePending = savePending[1:]
	first()
	tester.Frame()
	if len(savedReqs) != 2 || !savedReqs[1].FetchFirst || !savedReqs[1].AutoClean {
		t.Fatalf("二次串行保存必须合并保留 FetchFirst=true 与 AutoClean=true，got=%+v", savedReqs)
	}
	savePending[0]()
	tester.Frame()
	if !cfg.FetchFirst || !cfg.AutoClean {
		t.Fatalf("最终配置必须同时包含两次开关改动，got=%+v", cfg)
	}

	// 2. 列表优先展示项目自定义名，打开目录优先 RevealRoot 并将错误透传给 NotifyError。
	if !tester.HasText("自定义项目名") {
		t.Fatalf("列表应优先展示项目自定义名，texts=%v", tester.Texts())
	}
	clickNthAccessByName(t, tester, revealMenuLabel(m), 0)
	tester.Frame()
	if revealRoot != "s-1" || revealCWD != "" || !strings.Contains(toastErr, "finder denied") {
		t.Fatalf("设置列表打开目录应优先走 RevealRoot 并弹错误 Toast: root=%q cwd=%q err=%q", revealRoot, revealCWD, toastErr)
	}

	// 3. 删除未合并干净树确认弹窗不得误显 WtStatusTakenBack。
	clickNthAccessByName(t, tester, m.WtSettingsDeleteConfirmTitle(), 0)
	tester.Frame()
	delJoined := strings.Join(tester.Texts(), "\n")
	if strings.Contains(delJoined, m.WtStatusTakenBack()) || !strings.Contains(delJoined, "分支将保留") {
		t.Fatalf("未合并干净树删除确认文案异常：%q", delJoined)
	}
	_ = tester.Click(m.CommonCancel())
	tester.Frame()

	// 4. 清理确认弹窗应提示跳过 2 个脏工作树，而不是误套文件改动数文案 WtWhyUncommitted。
	if err := tester.Click(m.WtSettingsCleanNow()); err != nil {
		t.Fatalf("打开清理确认框失败：%v", err)
	}
	tester.Frame()
	cleanJoined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(cleanJoined, "将跳过 2 个存在未提交改动的工作树") || strings.Contains(cleanJoined, m.WtWhyUncommitted(2)) {
		t.Fatalf("清理确认弹窗脏工作树文案异常：%q", cleanJoined)
	}
	assertCleanSignals(t, tester)
}

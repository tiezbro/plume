// media_pr_cards_test.go 验证可见卡片多窗格切换与回收（D007-D008）、受控媒体复制/另存为/揭示、
// PR 本地匹配/临时工作区/交接与取消，以及目录/通知/工作树告警聚合。
package actions

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 100, B: 50, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestVisibleCardsMultiPaneTrackingAndEviction_D007_D008(t *testing.T) {
	dataDir := t.TempDir()
	app, rt, _ := newTestAppWithSerialUI(t, dataDir)
	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "plume.card-probe",
		DisplayName:     "Card Probe",
		Version:         "1.0.0",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotToolCard, ID: "tool-card", Title: "Card"},
			{Kind: pluginapi.UISlotCodeBlock, ID: "code-card", Title: "Code"},
		},
	}
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: serveSimplePluginStream(manifest.ID, manifest.Version, nil, nil, nil),
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}
	if err := pluginRT.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync: %v", err)
	}

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)

	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
	})
	defer h.Close()

	// 1. 主副两窗同时可见 call-1，主窗另含代码块 blk-1。
	h.RecordVisiblePluginCodeBlock("primary", "blk-1")
	h.SyncVisiblePluginCards("primary", "sess-1", VisibleCards{
		CallIDs: map[string]struct{}{"call-1": {}},
	})
	h.SyncVisiblePluginCards("secondary", "sess-1", VisibleCards{
		CallIDs: map[string]struct{}{"call-1": {}},
	})

	callSurf := "ext:plume.card-probe:tool-card:call-1"
	codeSurf := "ext:plume.card-probe:code-card:blk-1"
	if _, ok := h.visibleCards["primary"][callSurf]; !ok {
		t.Fatalf("primary 应记录可见卡片 %q", callSurf)
	}
	if _, ok := h.visibleCards["primary"][codeSurf]; !ok {
		t.Fatalf("primary 应合并本帧代码块 %q", codeSurf)
	}
	if len(h.frameCodeBlocks["primary"]) != 0 {
		t.Fatal("SyncVisiblePluginCards 消费后必须清空 frameCodeBlocks")
	}

	// 2. 主窗滚走 call-1 与 blk-1，副窗仍保留 call-1。
	h.SyncVisiblePluginCards("primary", "sess-1", VisibleCards{})
	if _, exists := h.visibleCards["primary"]; exists {
		t.Fatal("primary 无可见卡片时应清理窗格键")
	}
	if !hasVisibleCardElsewhere(h.visibleCards, "primary", callSurf) {
		t.Fatal("副窗仍持有 call-1 时 hasVisibleCardElsewhere 必须为 true")
	}
	if hasVisibleCardElsewhere(h.visibleCards, "primary", codeSurf) {
		t.Fatal("无其他窗格持有 blk-1 时应判定可回收")
	}

	// 3. 副窗也滚走 call-1，表清空。
	h.SyncVisiblePluginCards("secondary", "sess-1", VisibleCards{})
	if len(h.visibleCards) != 0 {
		t.Fatalf("全部窗格滚走后 visibleCards 应清空，实际=%v", h.visibleCards)
	}
}

func TestMediaCopySaveRevealAndGalleryActions(t *testing.T) {
	dataDir := t.TempDir()
	app, rt, uiLoop := newTestAppWithSerialUI(t, dataDir)
	app.Sessions = []session.Summary{{ID: "sess-a"}, {ID: "sess-b"}}
	app.Views["sess-a"] = &state.SessionView{Id: "sess-a"}

	store := sessionops.PluginMediaStore{DataDir: dataDir}
	pngBytes := makeTinyPNG(t)
	refA, err := store.Save(context.Background(), "sess-a", "image/png", pngBytes)
	if err != nil {
		t.Fatalf("save sess-a png: %v", err)
	}
	refB, err := store.Save(context.Background(), "sess-b", "image/png", pngBytes)
	if err != nil {
		t.Fatalf("save sess-b png: %v", err)
	}
	refGen, err := store.Save(context.Background(), sessionops.ImageGenMediaSessionID, "image/png", pngBytes)
	if err != nil {
		t.Fatalf("save _imagegen png: %v", err)
	}
	refTxt, err := store.Save(context.Background(), "sess-a", "text/plain", []byte("not an image"))
	if err != nil {
		t.Fatalf("save txt: %v", err)
	}

	var clipboardBytes []byte
	app.Host.WriteClipboardImage = func(raw []byte) error {
		clipboardBytes = append([]byte(nil), raw...)
		return nil
	}

	// 1. 跨会话媒体与非图片扩展名必须拒绝复制。
	if err := CopyAuthorizedDeviceMediaImageWithWriter("sess-a", dataDir, refB, app.Host.WriteClipboardImage); err == nil {
		t.Fatal("跨会话 mediaRef 复制必须拒绝")
	}
	if err := CopyAuthorizedDeviceMediaImageWithWriter("sess-a", dataDir, refTxt, app.Host.WriteClipboardImage); err == nil {
		t.Fatal("非图片扩展名 mediaRef 复制必须拒绝")
	}
	if err := CopyAuthorizedDeviceMediaImageWithWriter("sess-a", dataDir, refA, app.Host.WriteClipboardImage); err != nil {
		t.Fatalf("同会话图片复制失败: %v", err)
	}
	if len(clipboardBytes) == 0 {
		t.Fatal("剪贴板应收到编码后的 PNG 字节")
	}

	// 2. 另存为与文件管理器定位跨会话拦截与正常写盘。
	savedTarget := filepath.Join(t.TempDir(), "exported.png")
	saveDone := make(chan struct{})
	app.Host.SaveFileDialog = func(mygo.SaveDialogOptions) (string, error) {
		return savedTarget, nil
	}
	var revealedPath string
	var sendViewAccepted atomic.Bool
	var draftApplied atomic.Int32
	var openedSID string

	h := New(Deps{
		App:     app,
		RT:      rt,
		DataDir: dataDir,
		OpenSession: func(sid string) {
			openedSID = sid
		},
		SendToView: func(_ *state.SessionView, _ bool, _ string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
			return sendViewAccepted.Load()
		},
		ApplyComposerDraft: func(_ state.DraftTarget, _ string, _ bool, _ []string) {
			draftApplied.Add(1)
		},
	})
	h.showItemInFolder = func(absPath string) {
		revealedPath = absPath
	}
	defer h.Close()

	viewA := pluginsurface.View{SessionID: "sess-a"}
	if err := h.SaveAuthorizedDeviceMediaImage(viewA, refB); err == nil {
		t.Fatal("跨会话另存为必须拒绝")
	}
	if err := h.RevealAuthorizedDeviceMediaImage(viewA, refB); err == nil {
		t.Fatal("跨会话定位显示必须拒绝")
	}
	if err := h.RevealAuthorizedDeviceMediaImage(viewA, refA); err != nil {
		t.Fatalf("合法图片定位显示失败: %v", err)
	}
	if revealedPath == "" || !strings.HasPrefix(revealedPath, dataDir) {
		t.Fatalf("期望定位受控目录内文件，实际=%q", revealedPath)
	}

	uiLoop.Run(func() {
		if err := h.SaveAuthorizedDeviceMediaImage(viewA, refGen); err != nil {
			t.Errorf("触发受控另存为失败: %v", err)
		}
	})
	go func() {
		waitUntil(t, "另存为落盘完成", func() bool {
			info, statErr := os.Stat(savedTarget)
			return statErr == nil && info.Size() > 0
		})
		close(saveDone)
	}()
	select {
	case <-saveDone:
	case <-time.After(3 * time.Second):
		t.Fatal("等待受控另存为落盘超时")
	}
	// 等待保存完成后的成功 Toast 在串行 UI 队列中落账。
	uiLoop.Run(func() {})

	// 3. ApplyImageNativeActionOutcome：画廊改图在 SendToView 受理时返回 DirectSent，拒绝时降级写草稿；未授权附件返回错。
	uiLoop.Run(func() {
		if _, err := h.ApplyImageNativeActionOutcome(viewA, true, pluginapi.MediaGalleryActionResponse{
			OpenSessionID:   "sess-a",
			DraftText:       "make brighter",
			AttachMediaRefs: []string{refB},
		}); err == nil {
			t.Errorf("未授权跨会话 AttachMediaRefs 必须拒绝")
		}

		sendViewAccepted.Store(true)
		outcome, err := h.ApplyImageNativeActionOutcome(viewA, true, pluginapi.MediaGalleryActionResponse{
			OK:              true,
			OpenSessionID:   "sess-a",
			DraftText:       "make brighter",
			AttachMediaRefs: []string{refGen},
		})
		if err != nil || outcome != viewsimage.ActionOutcomeDirectSent || openedSID != "sess-a" {
			t.Errorf("期望画廊改图直发成功: outcome=%v err=%v openSID=%q", outcome, err, openedSID)
		}

		sendViewAccepted.Store(false)
		outcome, err = h.ApplyImageNativeActionOutcome(viewA, true, pluginapi.MediaGalleryActionResponse{
			OK:              true,
			OpenSessionID:   "sess-a",
			DraftText:       "make darker",
			AttachMediaRefs: []string{refGen},
		})
		if err != nil || outcome != viewsimage.ActionOutcomeDrafted || draftApplied.Load() != 1 {
			t.Errorf("SendToView 拒绝时应降级写草稿: outcome=%v err=%v drafts=%d", outcome, err, draftApplied.Load())
		}

		if _, err := h.ApplyImageNativeActionOutcome(viewA, true, pluginapi.MediaGalleryActionResponse{
			OpenSessionID: "sess-deleted",
		}); err == nil {
			t.Errorf("已删除会话跳转必须报错")
		}
	})

	// 验证原生视图工厂均可非空构造。
	_ = h.ImageDeps(viewA, true)
	_ = h.UsageDeps()
	_ = h.PullRequestsDeps(viewA)
	_ = h.PullRequestsSidebarDeps()
	_ = h.PullRequestsAccountsDeps()
}

func TestPullRequestsMatchTempWorkspaceAndHandoff(t *testing.T) {
	dataDir := t.TempDir()
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init")
	runGit("remote", "add", "origin", "https://github.com/acme/demo-repo.git")

	projects := []project.Project{{ID: "proj-1", Name: "Demo", Path: repoDir}}
	matched := MatchLocalPRProjectID(context.Background(), projects, "https://github.com", "acme/demo-repo")
	if matched != "proj-1" {
		t.Fatalf("期望匹配到本地项目 proj-1，实际=%q", matched)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := MatchLocalPRProjectID(canceledCtx, projects, "https://github.com", "acme/demo-repo"); got != "" {
		t.Fatalf("取消上下文不应匹配项目，实际=%q", got)
	}

	// PreparePRTempWorkspace 过滤非法 slug 并生成只读 PR.md。
	wsDir, err := PreparePRTempWorkspace(dataDir, viewspr.HandoffRequest{
		Platform:      "github",
		BaseURL:       "https://github.com",
		RepoFullName:  "acme/demo-repo",
		Number:        42,
		Title:         "Fix race",
		WorkspaceSlug: "../escape",
		Markdown:      "# PR 42\n",
	})
	if err != nil {
		t.Fatalf("PreparePRTempWorkspace: %v", err)
	}
	if !strings.HasPrefix(wsDir, filepath.Join(dataDir, "pr-workspaces")) {
		t.Fatalf("临时工作区必须位于受控 pr-workspaces 目录内，实际=%q", wsDir)
	}
	if raw, readErr := os.ReadFile(filepath.Join(wsDir, "PR.md")); readErr != nil || string(raw) != "# PR 42" {
		t.Fatalf("PR.md 内容异常: raw=%q err=%v", string(raw), readErr)
	}

	// HandoffPRToAgent 命中本地项目并调用 NewChatInProject + ApplyComposerDraft。
	app, rt := newTestAppAndRuntime(t, dataDir, nil)
	app.Projects = projects
	var createdProjectID, draftedText string
	h := New(Deps{
		App:     app,
		RT:      rt,
		DataDir: dataDir,
		NewChatInProject: func(projectID string) {
			createdProjectID = projectID
		},
		ApplyComposerDraft: func(_ state.DraftTarget, text string, _ bool, _ []string) {
			draftedText = text
		},
	})
	defer h.Close()

	h.HandoffPRToAgent(viewspr.HandoffRequest{
		BaseURL:      "https://github.com",
		RepoFullName: "acme/demo-repo",
		Number:       42,
		DraftText:    "Review PR #42",
	})
	if createdProjectID != "proj-1" || draftedText != "Review PR #42" {
		t.Fatalf("PR 交接本地项目异常: proj=%q draft=%q", createdProjectID, draftedText)
	}

	// ApplyPullRequestsActionResult 拦截危险外链。
	if err := h.ApplyPullRequestsActionResult(pluginsurface.View{}, pluginapi.DiffWorkspaceActionResponse{
		OpenURL: "file:///etc/passwd",
	}); err == nil {
		t.Fatal("PR 动作返回 file:// 外链必须被拦截")
	}
}

func TestCatalogNotificationsWorktreeWarningAndStartPane(t *testing.T) {
	dataDir := t.TempDir()
	app, rt, _ := newTestAppWithSerialUI(t, dataDir)
	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	for _, id := range []string{"plume.ssh", "plume.subagents", vcsworktree.PluginID} {
		m := pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              id,
			DisplayName:     id,
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		}
		if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
			Manifest:  m,
			RunStream: serveSimplePluginStream(m.ID, m.Version, nil, nil, nil),
		}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}
	if err := pluginRT.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync: %v", err)
	}

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)
	extUI := newTestExtUI(t, mgr, []pluginui.ExternalSlotEntry{
		{
			PluginID: "plume.ssh", Origin: "builtin", DisplayName: "SSH", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "ssh", Title: "SSH"},
		},
	})

	rt.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID:              "task-1",
		ParentSessionID: "sess-parent",
		ChildSessionID:  "sess-child",
		Origin:          delivery.TaskOriginLocal,
		Agent:           "reviewer",
		Description:     "Review changes",
		State:           delivery.TaskRunning,
		StartedAt:       time.Now().Add(-3 * time.Second).UnixMilli(),
	})

	hasCoord := true
	railPages := extUI.RailPages(locales.Messages{})
	if len(railPages) != 1 || railPages[0].ID != "ext:plume.ssh:ssh" {
		t.Fatalf("期望 extUI 注册真实 SSH 独立页槽位，实际=%+v", railPages)
	}
	sshPageID := "  " + railPages[0].ID + "  "
	verbatimTitle := "prod-box: " + strings.Repeat("a", 60)
	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		ExtUI:       func() *pluginui.ExternalUIAdapter { return extUI },
		ScheduledNotifications: func(_ locales.Messages) []stateplugins.NotificationItem {
			return []stateplugins.NotificationItem{{ID: "sched-1", Title: "Nightly"}}
		},
		PendingSSHApprovals: func() (string, []stateplugins.NotificationItem) {
			return sshPageID, []stateplugins.NotificationItem{{
				ID:        "ssh-apr-apr-1",
				SessionID: "sess-1",
				Title:     verbatimTitle,
			}}
		},
		HasWorktreeCoordinator: func() bool { return hasCoord },
	})
	defer h.Close()

	// 1. Catalog / DetailMeta / InstalledPluginMetaMap。
	catalog := h.PluginCatalog(locales.Messages{})
	if len(catalog) < 3 {
		t.Fatalf("期望目录包含 3 个插件，实际=%d", len(catalog))
	}
	detail, ok := h.PluginDetailMeta("plume.ssh")
	if !ok || detail.ID != "plume.ssh" {
		t.Fatalf("PluginDetailMeta 结果异常: ok=%v detail=%+v", ok, detail)
	}
	metaMap := h.InstalledPluginMetaMap()
	if _, exists := metaMap["plume.ssh"]; !exists {
		t.Fatalf("InstalledPluginMetaMap 缺少 plume.ssh")
	}

	// 2. NotificationItems 聚合定时与 SSH 通知：原样保留标题、普通对话页 Unread==true、点击去空白后跳转 SSH 页，切到 SSH 页后 Unread==false。
	notifs := h.NotificationItems(locales.Messages{})
	if len(notifs) != 2 || notifs[0].ID != "sched-1" || notifs[1].ID != "ssh-apr-apr-1" {
		t.Fatalf("NotificationItems 结果异常: %+v", notifs)
	}
	if !notifs[1].Unread || notifs[1].Title != verbatimTitle || notifs[1].SessionID != "sess-1" || notifs[1].Priority != 1 {
		t.Fatalf("SSH 通知未读态或字段透传异常: %+v", notifs[1])
	}
	app.MainWindow().NotifyOpen = true
	notifs[1].OnClick()
	if app.MainWindow().NotifyOpen || app.MainWindow().ActivePluginRailPage != railPages[0].ID {
		t.Fatalf("点击 SSH 通知应关闭弹窗并打开 SSH 页: notify=%v page=%q", app.MainWindow().NotifyOpen, app.MainWindow().ActivePluginRailPage)
	}
	if onPageNotifs := h.NotificationItems(locales.Messages{}); len(onPageNotifs) != 2 || onPageNotifs[1].Unread {
		t.Fatalf("位于 SSH 独立页时通知应判为已读: %+v", onPageNotifs)
	}

	// 2b. 空/空白 pageID 保护：主窗位于普通对话视图（ActivePluginRailPage==""）不得误判为已读，且点击不得关浮层或导航。
	app.LeavePluginRailPage()
	for _, emptyPage := range []string{"", "   "} {
		sshPageID = emptyPage
		emptyNotifs := h.NotificationItems(locales.Messages{})
		if len(emptyNotifs) != 2 || !emptyNotifs[1].Unread {
			t.Fatalf("空 pageID(%q) 在普通对话页下必须保持 Unread==true: %+v", emptyPage, emptyNotifs)
		}
		app.MainWindow().NotifyOpen = true
		emptyNotifs[1].OnClick()
		if !app.MainWindow().NotifyOpen || app.MainWindow().ActivePluginRailPage != "" {
			t.Fatalf("空 pageID(%q) 点击不得关闭浮层或导航: notify=%v page=%q", emptyPage, app.MainWindow().NotifyOpen, app.MainWindow().ActivePluginRailPage)
		}
	}
	sshPageID = railPages[0].ID

	// 3. CollectStartPanePlugins 汇总子代理任务与去重活动栏页。
	startSnap := h.CollectStartPanePlugins("sess-parent", "", locales.Messages{})
	if len(startSnap.Subagents) != 1 || startSnap.Subagents[0].TaskID != "task-1" || !startSnap.Subagents[0].Running {
		t.Fatalf("CollectStartPanePlugins 子代理列表异常: %+v", startSnap.Subagents)
	}
	if len(startSnap.RailPages) != 1 || startSnap.RailPages[0].ID != "ext:plume.ssh:ssh" {
		t.Fatalf("CollectStartPanePlugins 独立页列表异常: %+v", startSnap.RailPages)
	}

	// 4. InspectLocalPluginDir 校验无效目录返回错误。
	if _, err := InspectLocalPluginDir(t.TempDir()); err == nil {
		t.Fatal("空目录 InspectLocalPluginDir 应返回错误")
	}
	// 5. OnPluginUninstalled 与 PrepareDeleteWarning 空态安全返回。
	h.OnPluginUninstalled("plume.ssh")
	if _, hasImm, probeRPC := h.PrepareDeleteWarning("sess-1"); hasImm || (probeRPC != nil && func() bool { _, ok := probeRPC(); return ok }()) {
		t.Fatal("无删除说明时 PrepareDeleteWarning 应返回 false")
	}
	if err := h.SetPluginEnabled("plume.ssh", false); err != nil {
		t.Fatalf("SetPluginEnabled(false) 失败: %v", err)
	}
	if h.IsPluginEnabled("plume.ssh") {
		t.Fatal("停用后 IsPluginEnabled 应返回 false")
	}
	if afterDisable := h.NotificationItems(locales.Messages{}); len(afterDisable) != 1 {
		t.Fatalf("plume.ssh 停用后应隐藏 SSH 审批通知，实际=%+v", afterDisable)
	}
	if err := h.RefreshPlugins(context.Background()); err != nil {
		t.Fatalf("RefreshPlugins 失败: %v", err)
	}
	// 确认无运行时时 SetPluginEnabled 返回错误。
	hNoRT := New(Deps{})
	if err := hNoRT.SetPluginEnabled("plume.ssh", true); err == nil {
		t.Fatal("无运行时时 SetPluginEnabled 必须返回错误")
	}
}

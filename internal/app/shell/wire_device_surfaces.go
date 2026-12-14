// wire_device_surfaces.go 装配轨道二纯契约内置插件（plume.pull-requests、plume.image、plume.ssh、plume.preview 与 plume.browser）、
// 主壳 7 个设备面原生视图静态注册入口（PR/Image/SSH）以及受控跨会话媒体解析、复制、另存为、PR 交接与定位回调。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatmd "plume/internal/app/chat/markdown"
	deskannotate "plume/internal/app/desktop/annotate"
	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	opsimage "plume/internal/plugin/builtin/ops/image"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

const (
	clipboardLookupTimeout = 3 * time.Second
	prSettingsSlotID       = "settings"
	imageGallerySlotID     = "gallery"
	imageCardSlotID        = "image-card"
)

// registerDeviceSurfaceContractPlugins 将 plume.pull-requests、plume.image、plume.ssh、plume.preview 与 plume.browser 纯契约内置插件注册进微内核。
func registerDeviceSurfaceContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	prManifest, prRun := vcspr.ContractSpec(pluginapi.Identity{ID: vcspr.PluginID, Version: "1.0.0"})
	var legacySeed []opsimage.Record
	if dir := resolveAppDataDir(a); dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "image-gallery", "index.json")); err == nil {
			legacySeed = opsimage.ParseLegacyGallerySeed(raw)
		}
	}
	imgManifest, imgRun := opsimage.ContractSpec(pluginapi.Identity{ID: opsimage.PluginID, Version: "1.0.0"}, legacySeed...)
	return errors.Join(
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: prManifest, RunStream: prRun}),
		rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: imgManifest, RunStream: imgRun}),
		registerSSHContractPlugin(rt),
		registerWebContractPlugins(rt),
	)
}

func resolveAppDataDir(a *state.App) string {
	if a == nil {
		return ""
	}
	if a.RT != nil && a.RT.Data != nil {
		return cmp.Or(strings.TrimSpace(a.DataDir), strings.TrimSpace(a.RT.Data.DataDir))
	}
	return strings.TrimSpace(a.DataDir)
}

// registerDeviceSurfacesAndSSHNativeViews 在 pluginui.Manager 上一次性注册 PR、Image 与 SSH 三组共 7 个静态原生视图入口（V15/V15b/V16–V20）。
func (a *app) registerDeviceSurfacesAndSSHNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	return errors.Join(
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: vcspr.PluginID, Slot: pluginapi.UISlotPage, SlotID: vcspr.RailPageID}, func(v pluginsurface.View) {
			viewspr.BuildPage(v, a.pullRequestsNativeDeps(v))
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: vcspr.PluginID, Slot: pluginapi.UISlotPageSidebar, SlotID: vcspr.PageSidebarSlotID}, func(v pluginsurface.View) {
			viewspr.BuildSidebarWithDeps(v, viewspr.SidebarDeps{CloseDrawer: func() {
				if a.SidebarOpen {
					a.SidebarOpen = false
					a.Signals.Notify(kit.DomainSidebar, kit.DomainLayout)
				}
			}})
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: vcspr.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: prSettingsSlotID}, func(v pluginsurface.View) {
			viewspr.BuildAccountsWithDeps(v, viewspr.AccountsDeps{AuthorizeVerifyHost: func(baseURL string) func() {
				if rt := a.pluginRT.Load(); rt != nil && rt.CapRouter() != nil {
					rel, _ := rt.CapRouter().AuthorizeNetFetchDomain(vcspr.PluginID, baseURL)
					return rel
				}
				return func() {}
			}})
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: opsimage.PluginID, Slot: pluginapi.UISlotPage, SlotID: imageGallerySlotID}, func(v pluginsurface.View) {
			viewsimage.BuildGallery(v, a.imageNativeDeps(v, true))
			a.watchImageGalleryRunningSessions(mgr, v)
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: opsimage.PluginID, Slot: pluginapi.UISlotToolCard, SlotID: imageCardSlotID}, func(v pluginsurface.View) {
			viewsimage.BuildCard(v, a.imageNativeDeps(v, false))
		}),
		a.registerSSHNativeViews(mgr),
	)
}

func (a *app) pullRequestsNativeDeps(v pluginsurface.View) viewspr.Deps {
	return viewspr.Deps{
		NewDiffCache: func() *diffstream.DiffStateCache {
			return diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
		},
		EditorTheme: func(p theme.Palette) *editor.Theme { return chatmd.PlumeEditorTheme(&a.App, p, p.CodeBg) },
		ApplyResult: func(resp pluginapi.DiffWorkspaceActionResponse) error {
			return a.applyPullRequestsActionResult(v, resp)
		},
		WindowFocused: func() bool {
			_ = a.Signals.Watch(kit.DomainPlugins)
			return a.Host.IsWindowFocused != nil && a.Host.IsWindowFocused()
		},
		HandoffToAgent: a.handoffPRToAgentOnHost,
	}
}

func (a *app) applyPullRequestsActionResult(v pluginsurface.View, resp pluginapi.DiffWorkspaceActionResponse) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	openSID := strings.TrimSpace(resp.OpenSessionID)
	targetSID := cmp.Or(openSID, strings.TrimSpace(v.SessionID), a.ActiveSessionID())
	if rawURL := strings.TrimSpace(resp.OpenURL); rawURL != "" {
		if err := a.openURL(rawURL, targetSID, true); err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return err
		}
	}
	if draft := strings.TrimSpace(resp.DraftText); a.sessions != nil && (draft != "" || openSID != "") {
		a.LeavePluginRailPage()
		if sid := cmp.Or(openSID, targetSID); sid != "" {
			a.sessions.OpenSession(sid)
		}
		if draft != "" {
			a.sessions.ApplyComposerDraft(targetSID, draft, true, nil)
		}
	}
	a.pushActionResultToast(resp.OK, resp.Message)
	return nil
}

// handoffPRToAgentOnHost 按 git origin 匹配本地已登记项目并新建对话；未命中时制备仅含 PR.md 的只读临时工作区并新建隔离会话。
func (a *app) handoffPRToAgentOnHost(req viewspr.HandoffRequest) {
	draft := cmp.Or(strings.TrimSpace(req.DraftText), strings.TrimSpace(req.PromptText))
	if a == nil || a.sessions == nil || draft == "" {
		return
	}
	projects, dataDir, rt := append([]project.Project(nil), a.Projects...), resolveAppDataDir(&a.App), a.RT
	toastMsg := cmp.Or(strings.TrimSpace(req.Message), locales.PrDraftFilledToast())
	resolve := func() (matchedID, createdID string, err error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if id := matchLocalPRProjectID(ctx, projects, req.BaseURL, req.RepoFullName); id != "" {
			return id, "", nil
		}
		dirPath, err := preparePRTempWorkspace(dataDir, req)
		if err == nil && (rt == nil || rt.Data == nil || rt.Data.Store == nil) {
			err = errors.New("PR temporary workspace unavailable")
		}
		if err != nil {
			return "", "", err
		}
		created, err := rt.Data.Store.CreateInProject(ctx, "", dirPath)
		return "", created.ID, err
	}
	apply := func(matchedID, createdID string, err error) {
		if matchedID != "" {
			a.LeavePluginRailPage()
			sidebarproj.NewChatInProject(&a.App, &a.sidebar.projects, matchedID)
			a.sessions.ApplyComposerDraft("", draft, true, nil)
			a.pushActionResultToast(true, toastMsg)
			return
		}
		if err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
		a.LeavePluginRailPage()
		a.sessions.ReloadSessions()
		a.sessions.OpenSession(createdID)
		a.sessions.ApplyComposerDraft(createdID, draft, true, nil)
		a.pushActionResultToast(true, toastMsg)
	}
	if rt != nil && rt.HasDispatch() {
		rt.Spawn(func() {
			matchedID, createdID, err := resolve()
			rt.Dispatch(func() { apply(matchedID, createdID, err) })
		})
		return
	}
	matchedID, createdID, err := resolve()
	apply(matchedID, createdID, err)
}

func matchLocalPRProjectID(ctx context.Context, projects []project.Project, baseURL, repoFullName string) string {
	if strings.TrimSpace(repoFullName) == "" {
		return ""
	}
	for _, p := range projects {
		for _, dir := range append([]string{p.Path}, p.Folders...) {
			if d := strings.TrimSpace(dir); d != "" {
				if origin, err := gitutil.RunSafeReadLimited(ctx, d, 4096, "remote", "get-url", "origin"); err == nil &&
					vcspr.MatchRemoteToPR(strings.TrimSpace(origin), baseURL, repoFullName) {
					return p.ID
				}
			}
		}
	}
	return ""
}

func preparePRTempWorkspace(dataDir string, req viewspr.HandoffRequest) (string, error) {
	sum := vcspr.PRSummary{
		AccountID: req.AccountID, Platform: vcspr.Platform(req.Platform),
		BaseURL: req.BaseURL, RepoFullName: req.RepoFullName, Number: req.Number, Title: req.Title,
	}
	slug := strings.TrimSpace(req.WorkspaceSlug)
	if slug == "" || strings.ContainsAny(slug, `/\`) || slug == "." || slug == ".." {
		slug = vcspr.BuildPRWorkspaceSlug(sum)
	}
	md := cmp.Or(strings.TrimSpace(req.Markdown), vcspr.RenderPRMarkdown(vcspr.PRDetail{Summary: sum}))
	return capext.PrepareReadOnlyWorkspaceFile(dataDir, "pr-workspaces", slug, "PR.md", []byte(md))
}

func (a *app) imageNativeDeps(v pluginsurface.View, isGallery bool) viewsimage.Deps {
	c := ui.Current()
	store := sessionops.PluginMediaStore{DataDir: a.DataDir}
	resolveMedia := func(ref string) string {
		if absPath, _, err := store.ResolveMediaFile(ref); err == nil {
			return absPath
		}
		return ""
	}
	return viewsimage.Deps{
		Bitmap: func(mediaRef string, maxSide int) (*ui.Bitmap, bool) {
			if absPath := resolveMedia(mediaRef); absPath == "" {
				return nil, false
			} else if maxSide > 0 {
				return deskmedia.MediaThumbBitmapState(&a.App, absPath, maxSide)
			} else {
				return deskmedia.MediaBitmapState(&a.App, absPath)
			}
		},
		Annotate: func(mediaRef string, saved func(string)) {
			if absPath := resolveMedia(mediaRef); absPath != "" {
				sid := cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID())
				saveSID := cmp.Or(sid, sessionops.ImageGenMediaSessionID)
				deskannotate.OpenWithCallback(&a.App, &a.desktop.annotate, absPath, sid, func(rawPNG []byte) {
					if len(rawPNG) > 0 && saved != nil {
						if derivedRef, err := store.Save(context.Background(), saveSID, "image/png", rawPNG); err == nil {
							saved(derivedRef)
						}
					}
				})
			}
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) (viewsimage.ActionOutcome, error) {
			return a.applyImageNativeActionOutcome(v, isGallery, resp)
		},
		SetLightboxOwned: a.newImageLightboxOwnerSync(c, resolveMedia),
		LocateInSession:  func(sessionID, callID, mediaRef string) { a.dispatchImageCardLocate(c, sessionID, callID, mediaRef) },
		SaveMedia:        func(mediaRef string) error { return a.saveAuthorizedDeviceMediaImage(v, mediaRef) },
		RevealMedia:      func(mediaRef string) error { return a.revealAuthorizedDeviceMediaImage(v, mediaRef) },
	}
}

// newImageLightboxOwnerSync 将全局灯箱源图归属严格绑定到 L2 lightbox.View 真实生命周期，
// 画廊详情层不占用全局灯箱归属，消除脱离真实动画的伪计时器重影与立即关闭泄漏。
func (a *app) newImageLightboxOwnerSync(c *ui.Context, resolveMedia func(string) string) func(string) {
	var ownedPath string
	clearOwned := func() {
		if ownedPath != "" && c != nil && ui.Untrack(func() bool { return anim.LightboxOwnsSource(c, ownedPath) }) {
			anim.SetLightboxOwnedSource(c, "")
		}
		ownedPath = ""
	}
	ui.OnCleanup(clearOwned)
	return func(mediaRef string) {
		if c == nil {
			return
		}
		if absPath := resolveMedia(strings.TrimSpace(mediaRef)); absPath != "" {
			ownedPath = absPath
			anim.SetLightboxOwnedSource(c, absPath)
			return
		}
		clearOwned()
	}
}

func (a *app) dispatchImageCardLocate(c *ui.Context, sessionID, callID, mediaRef string) {
	sid, cid, ref := strings.TrimSpace(sessionID), strings.TrimSpace(callID), strings.TrimSpace(mediaRef)
	if a == nil || sid == "" || (cid == "" && ref == "") {
		return
	}
	if a.pluginUIMgr != nil {
		if payload, err := json.Marshal(map[string]any{"locate": true, "flash": true, "sessionId": sid, "callId": cid, "flashCallId": cid, "flashMedia": ref}); err == nil {
			delivered := false
			for _, snap := range a.pluginUIMgr.ActiveNativeSurfaces(opsimage.PluginID) {
				if snap.Slot == pluginapi.UISlotToolCard && (snap.SessionID == sid || snap.OwnerSessionID == sid) &&
					a.pluginUIMgr.DispatchHostNativeViewEvent(snap.SurfaceID, snap.SlotID, "image.locate", payload) {
					delivered = true
				}
			}
			if delivered {
				return
			}
		}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	viewsimage.SetPendingCardLocate(sid, cid, ref, now)
}

// watchImageGalleryRunningSessions 在画廊页挂载期响应式同步宿主会话运行态（首帧补发 session.state，回合起止派发事件）。
func (a *app) watchImageGalleryRunningSessions(mgr *pluginui.Manager, v pluginsurface.View) {
	if a == nil || mgr == nil || strings.TrimSpace(v.SurfaceID) == "" {
		return
	}
	c, disposed, first := ui.Current(), false, true
	ui.OnCleanup(func() { disposed = true })
	emit := func(topic string, payload any) {
		if raw, err := json.Marshal(payload); !disposed && err == nil {
			mgr.DispatchHostNativeViewEvent(v.SurfaceID, v.SlotID, topic, raw)
		}
	}
	ui.Watch(func() string {
		_, _, _ = a.Signals.Watch(kit.DomainChat), a.Signals.Watch(kit.DomainSidebar), a.Signals.Watch(kit.DomainPlugins)
		var ids []string
		for sid, view := range a.Views {
			if sid != "" && view != nil && view.Cancel != nil {
				ids = append(ids, sid)
			}
		}
		slices.Sort(ids)
		return strings.Join(ids, "\x00")
	}, func(curKey, prevKey string) {
		split := func(k string) []string { return strings.FieldsFunc(k, func(r rune) bool { return r == 0 }) }
		cur := split(curKey)
		if first {
			first = false
			if c != nil {
				c.Post(func() { emit("session.state", map[string]any{"runningSessionIds": cur}) })
			}
			return
		}
		prev := split(prevKey)
		for _, sid := range cur {
			if !slices.Contains(prev, sid) {
				emit("turn.started", map[string]any{"sessionId": sid})
			}
		}
		for _, sid := range prev {
			if !slices.Contains(cur, sid) {
				emit("turn.finished", map[string]any{"sessionId": sid})
			}
		}
	})
}

func (a *app) pushActionResultToast(ok bool, msg string) {
	if trimmed := strings.TrimSpace(msg); trimmed != "" {
		a.PushToast(ui.Toast{Title: trimmed, Type: map[bool]string{true: "info", false: "error"}[ok]})
	}
}

func (a *app) applyImageNativeActionResult(v pluginsurface.View, isGallery bool, resp pluginapi.MediaGalleryActionResponse) error {
	_, err := a.applyImageNativeActionOutcome(v, isGallery, resp)
	return err
}

// applyImageNativeActionOutcome 在 UI 主线程执行画廊与生图卡片动作副作用并回报直发或写草稿结果。
func (a *app) applyImageNativeActionOutcome(v pluginsurface.View, isGallery bool, resp pluginapi.MediaGalleryActionResponse) (viewsimage.ActionOutcome, error) {
	if a == nil {
		return viewsimage.ActionOutcomeApplied, errors.New("host app unavailable")
	}
	callerSID := cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID())
	if copyRef := strings.TrimSpace(resp.CopyMediaRef); copyRef != "" {
		if err := copyAuthorizedDeviceMediaImageWithWriter(callerSID, a.DataDir, copyRef, a.Host.WriteClipboardImage); err != nil {
			a.PushToast(ui.Toast{Title: locales.LightboxCopyFailedToast(err.Error()), Type: "error"})
			return viewsimage.ActionOutcomeApplied, err
		}
	}
	outcome, draftText := viewsimage.ActionOutcomeApplied, strings.TrimSpace(resp.DraftText)
	openSID := strings.TrimSpace(resp.OpenSessionID)
	switch {
	case len(resp.AttachMediaRefs) > 0 || draftText != "":
		targetSID := cmp.Or(openSID, callerSID)
		attachPaths := capext.ResolveAuthorizedAttachMediaPaths(targetSID, resp.AttachMediaRefs, (sessionops.PluginMediaStore{DataDir: strings.TrimSpace(a.DataDir)}).ResolveMediaFile)
		if len(resp.AttachMediaRefs) > 0 && len(attachPaths) == 0 {
			return viewsimage.ActionOutcomeApplied, errors.New("media reference unauthorized or unavailable")
		}
		if isGallery && draftText != "" && len(attachPaths) > 0 {
			var err error
			if outcome, err = a.applyGalleryEditAction(targetSID, draftText, attachPaths); err != nil {
				return viewsimage.ActionOutcomeApplied, err
			}
		} else if a.sessions != nil {
			if isGallery && openSID != "" {
				if !a.hasKnownSession(targetSID) {
					return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
				}
				a.LeavePluginRailPage()
				a.sessions.OpenSession(targetSID)
			}
			a.sessions.ApplyComposerDraft(targetSID, draftText, true, attachPaths)
			outcome = viewsimage.ActionOutcomeDrafted
		}
	case openSID != "" && a.sessions != nil:
		if isGallery && !a.hasKnownSession(openSID) {
			return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
		}
		a.LeavePluginRailPage()
		a.sessions.OpenSession(openSID)
	}
	a.pushActionResultToast(resp.OK, resp.Message)
	return outcome, nil
}

func (a *app) applyGalleryEditAction(targetSID, draftText string, attachPaths []string) (viewsimage.ActionOutcome, error) {
	if a.sessions == nil || targetSID == "" || !a.hasKnownSession(targetSID) {
		return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
	}
	hasDraft := a.SnapshotSessionDraft(targetSID).HasContent() || a.HasSessionDraft(targetSID)
	a.LeavePluginRailPage()
	a.sessions.OpenSession(targetSID)
	if targetView := a.Views[targetSID]; !hasDraft && targetView != nil && !targetView.Loading && a.turns != nil {
		atts := make([]state.PendingAttachment, 0, len(attachPaths))
		for _, p := range attachPaths {
			att, err := deskmedia.LoadFileAttachment(&a.App, p)
			if err != nil {
				atts = nil
				break
			}
			atts = append(atts, att)
		}
		if len(atts) == len(attachPaths) && len(atts) > 0 {
			a.turns.SendMessageToViewWithDelivery(targetView, false, draftText, atts, nil, commands.DeliveryDefault, false)
			return viewsimage.ActionOutcomeDirectSent, nil
		}
	}
	a.sessions.ApplyComposerDraft(targetSID, draftText, true, attachPaths)
	return viewsimage.ActionOutcomeDrafted, nil
}

func (a *app) hasKnownSession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return false
	}
	if _, ok := a.FindSession(sid); ok || a.Views[sid] != nil {
		return true
	}
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		_, err := a.RT.Data.Store.Get(context.Background(), sid)
		return err == nil
	}
	return false
}

// saveAuthorizedDeviceMediaImage 在主线程校验跨会话媒体授权并捕获保存对话框句柄，再在后台协程弹出保存框并原子写盘。
func (a *app) saveAuthorizedDeviceMediaImage(v pluginsurface.View, mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	absPath, err := resolveAuthorizedDeviceMediaFile(cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID()), a.DataDir, mediaRef)
	if err != nil {
		return err
	}
	saveDlg := a.Host.SaveFileDialog
	if saveDlg == nil {
		return errors.New("save file dialog unavailable")
	}
	rt, title := a.RT, locales.LightboxSaveDialogTitle()
	postToast := func(msg, kind string) {
		if rt != nil && rt.HasDispatch() {
			rt.Dispatch(func() { a.PushToast(ui.Toast{Title: msg, Type: kind}) })
		}
	}
	runSave := func() {
		raw, err := readBoundedDeviceMediaBytes(absPath)
		if err != nil {
			postToast(locales.LightboxReadSourceFailedToast(err.Error()), "error")
			return
		}
		dst, err := saveDlg(mygo.SaveDialogOptions{Title: title, DefaultPath: filepath.Base(absPath)})
		if err == nil {
			if dst = strings.TrimSpace(dst); dst == "" {
				return
			}
			err = deskmedia.WriteFileAtomic(dst, raw, 0o644)
		}
		if err != nil {
			postToast(locales.LightboxSaveFailedToast(err.Error()), "error")
			return
		}
		postToast(locales.LightboxSavedToast(filepath.Base(dst)), "success")
	}
	if rt != nil {
		rt.Spawn(runSave)
	} else {
		go runSave()
	}
	return nil
}

// revealAuthorizedDeviceMediaImage 在前置跨会话媒体授权校验后，于系统文件管理器中定位显示该媒体文件。
func (a *app) revealAuthorizedDeviceMediaImage(v pluginsurface.View, mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	absPath, err := resolveAuthorizedDeviceMediaFile(cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID()), a.DataDir, mediaRef)
	if err == nil {
		_, err = os.Stat(absPath)
	}
	if err != nil {
		return err
	}
	mygo.Shell.ShowItemInFolder(absPath)
	return nil
}

// copyAuthorizedDeviceMediaImage 在前置跨会话授权与图片扩展名校验通过后，将目标媒体编码为 PNG 写入剪贴板。
func (a *app) copyAuthorizedDeviceMediaImage(mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	rt, callerSID, writeImg := a.RT, "", a.Host.WriteClipboardImage
	if rt != nil {
		callerSID = strings.TrimSpace(rt.CurrentSessionID())
		if rt.HasDispatch() {
			ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), clipboardLookupTimeout)
			defer cancel()
			if !rt.CallUI(ctx, func() { writeImg = a.Host.WriteClipboardImage }) {
				return uiDispatchErr(ctx)
			}
		}
	}
	return copyAuthorizedDeviceMediaImageWithWriter(callerSID, resolveAppDataDir(&a.App), mediaRef, writeImg)
}

func resolveAuthorizedDeviceMediaFile(callerSID, dataDir, mediaRef string) (string, error) {
	canonicalRef, err := capext.ValidateClipboardMediaRef(callerSID, mediaRef)
	if err != nil {
		return "", err
	}
	absPath, _, err := (sessionops.PluginMediaStore{DataDir: dataDir}).ResolveMediaFile(canonicalRef)
	return absPath, err
}

func readBoundedDeviceMediaBytes(absPath string) ([]byte, error) {
	if info, err := os.Stat(absPath); err != nil {
		return nil, err
	} else if info.Size() > sessionops.MaxPluginMediaBytes {
		return nil, errors.New("media object exceeds 16 MiB limit")
	}
	return os.ReadFile(absPath)
}

func copyAuthorizedDeviceMediaImageWithWriter(callerSID, dataDir, mediaRef string, writeImg func([]byte) error) error {
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	absPath, err := resolveAuthorizedDeviceMediaFile(callerSID, dataDir, mediaRef)
	if err != nil {
		return err
	}
	raw, err := readBoundedDeviceMediaBytes(absPath)
	if err == nil {
		raw, err = capext.EncodeImageToPNG(raw)
	}
	if err != nil {
		return err
	}
	return writeImg(raw)
}

func (a *app) openDevicePullRequestSlot(_ string) { a.openPluginSlot(vcspr.PluginID, vcspr.RailPageID) }

// openHostRailPageIfRegistered 仅在 HostActionOpenPanel 目标归属当前 pluginID 且命中已注册插件独立页（且非面板标签）时导航。
func (a *app) openHostRailPageIfRegistered(pluginID, target string) bool {
	pid, slot := strings.TrimSpace(pluginID), strings.TrimSpace(target)
	if pid == "" || slot == "" || a == nil || a.extUI == nil {
		return false
	}
	extKey := "ext:" + pid + ":" + slot
	if strings.HasPrefix(slot, "ext:") {
		if !strings.HasPrefix(slot, "ext:"+pid+":") {
			return false
		}
		extKey = slot
	}
	if a.extUI.HasPanelKind(extKey) || !a.extUI.HasRailPage(extKey) {
		return false
	}
	a.openRailPage(extKey)
	return true
}

// attachDeviceWebRuntime 挂载桌面 WebView 宿主的会话删除清理、回合结束通知与后台搜索渲染器同步，返回幂等反注册闭包。
func (a *app) attachDeviceWebRuntime(store *session.Store) func() {
	if a == nil {
		return func() {}
	}
	a.syncBrowserSearchRunner()
	if store == nil {
		return func() {}
	}
	unsub := store.OnDeleted(func(sessionID string) {
		a.cancelWebInspectPoller(sessionID)
		if svc := a.webHost.Load(); svc != nil {
			svc.OnSessionDeleted(sessionID)
		}
	})
	if a.RT != nil {
		unreg := a.RT.OnClose(unsub)
		return func() {
			unreg()
			unsub()
		}
	}
	return unsub
}

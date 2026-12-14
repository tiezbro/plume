// wire_device_surfaces.go 装配轨道二纯契约内置插件（plume.pull-requests、plume.image、plume.ssh、plume.preview 与 plume.browser）、
// 主壳 7 个设备面原生视图静态注册入口（PR/Image/SSH）以及受控跨会话媒体解析、复制、另存为与访达定位回调。
package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	_ "golang.org/x/image/webp"

	chatmd "plume/internal/app/chat/markdown"
	deskannotate "plume/internal/app/desktop/annotate"
	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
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
// 若 `<DataDir>/image-gallery/index.json` 存在旧索引数据，将其解析为纯 []opsimage.Record 一次性种子迁入插件 KV。
func registerDeviceSurfaceContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	prManifest, prRun := vcspr.ContractSpec(pluginapi.Identity{ID: vcspr.PluginID, Version: "1.0.0"})
	imgSeed := loadLegacyImageGallerySeed(resolveAppDataDir(a))
	imgManifest, imgRun := opsimage.ContractSpec(pluginapi.Identity{ID: opsimage.PluginID, Version: "1.0.0"}, imgSeed...)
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
	if dir := strings.TrimSpace(a.DataDir); dir != "" {
		return dir
	}
	if a.RT != nil && a.RT.Data != nil {
		return strings.TrimSpace(a.RT.Data.DataDir)
	}
	return ""
}

// loadLegacyImageGallerySeed 从旧磁盘索引 `<DataDir>/image-gallery/index.json` 只读提取画廊记录种子。
func loadLegacyImageGallerySeed(dataDir string) []opsimage.Record {
	raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(dataDir), "image-gallery", "index.json"))
	if strings.TrimSpace(dataDir) == "" || err != nil {
		return nil
	}
	var wrapped struct {
		Records []opsimage.Record `json:"records"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Records) > 0 {
		return wrapped.Records
	}
	var direct []opsimage.Record
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return direct
	}
	return nil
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
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: vcspr.PluginID, Slot: pluginapi.UISlotPageSidebar, SlotID: vcspr.PageSidebarSlotID}, viewspr.BuildSidebar),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: vcspr.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: prSettingsSlotID}, viewspr.BuildAccounts),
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
	}
}

func (a *app) applyPullRequestsActionResult(v pluginsurface.View, resp pluginapi.DiffWorkspaceActionResponse) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	targetSID := cmp.Or(strings.TrimSpace(resp.OpenSessionID), strings.TrimSpace(v.SessionID), a.ActiveSessionID())
	if rawURL := strings.TrimSpace(resp.OpenURL); rawURL != "" {
		if err := a.openURL(rawURL, targetSID, true); err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return err
		}
	}
	if draft := strings.TrimSpace(resp.DraftText); draft != "" && a.sessions != nil {
		a.LeavePluginRailPage()
		if targetSID != "" {
			a.sessions.OpenSession(targetSID)
		}
		a.sessions.ApplyComposerDraft(targetSID, draft, true, nil)
	} else if openSID := strings.TrimSpace(resp.OpenSessionID); openSID != "" && a.sessions != nil {
		a.LeavePluginRailPage()
		a.sessions.OpenSession(openSID)
	}
	a.pushActionResultToast(resp.OK, resp.Message)
	return nil
}

func (a *app) imageNativeDeps(v pluginsurface.View, isGallery bool) viewsimage.Deps {
	c := ui.Current()
	store := sessionops.PluginMediaStore{DataDir: a.DataDir}
	resolveMedia := func(ref string) string {
		absPath, _, err := store.ResolveMediaFile(ref)
		if err != nil {
			return ""
		}
		return absPath
	}
	return viewsimage.Deps{
		Bitmap: func(mediaRef string, maxSide int) *ui.Bitmap {
			absPath := resolveMedia(mediaRef)
			if absPath == "" {
				return nil
			}
			if maxSide > 0 {
				bmp, _ := deskmedia.MediaThumbBitmapState(&a.App, absPath, maxSide)
				return bmp
			}
			bmp, _ := deskmedia.MediaBitmapState(&a.App, absPath)
			return bmp
		},
		Annotate: func(mediaRef string, saved func(string)) {
			absPath := resolveMedia(mediaRef)
			if absPath == "" {
				return
			}
			sid := cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID())
			saveSID := cmp.Or(sid, sessionops.ImageGenMediaSessionID)
			deskannotate.OpenWithCallback(&a.App, &a.desktop.annotate, absPath, sid, func(rawPNG []byte) {
				if len(rawPNG) == 0 || saved == nil {
					return
				}
				if derivedRef, err := store.Save(context.Background(), saveSID, "image/png", rawPNG); err == nil {
					saved(derivedRef)
				}
			})
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) error {
			return a.applyImageNativeActionResult(v, isGallery, resp)
		},
		Flight:      a.newImageFlightHook(c, isGallery, resolveMedia),
		SaveMedia:   func(mediaRef string) error { return a.saveAuthorizedDeviceMediaImage(v, mediaRef) },
		RevealMedia: func(mediaRef string) error { return a.revealAuthorizedDeviceMediaImage(v, mediaRef) },
	}
}

// newImageFlightHook 对接 state/anim 图片飞行轨道与窗口灯箱归属信号，防止灯箱飞行期与对话流源图重影并在卸载时释放归属。
func (a *app) newImageFlightHook(c *ui.Context, isGallery bool, resolveMedia func(string) string) func(string, string, ui.Rect, ui.Rect, bool) {
	r := theme.Reader()
	var (
		track     anim.ImageFlightTrack
		ownedPath string
		closeGen  uint64
		unmounted bool
	)
	clearOwned := func() {
		if ownedPath != "" && c != nil && ui.Untrack(func() bool { return anim.LightboxOwnsSource(c, ownedPath) }) {
			anim.SetLightboxOwnedSource(c, "")
		}
		ownedPath = ""
	}
	ui.OnCleanup(func() {
		unmounted = true
		closeGen++
		track.Reset()
		clearOwned()
	})
	return func(key, mediaRef string, from, to ui.Rect, opening bool) {
		if unmounted || c == nil {
			return
		}
		reduced := ui.Untrack(theme.ReducedOf(r))
		radius := r.Peek().RCard
		dur := anim.LightboxFlightDuration
		if isGallery && strings.HasPrefix(key, "detail:") {
			dur = anim.GalleryFlightDuration
		}
		closeGen++
		if opening {
			track.StartOpen(c.Now(), anim.ImageFlightRect{Rect: from, Radius: radius}, dur, anim.ImageFlightFallbackEnterDuration, reduced)
			track.SetTarget(to, radius)
			track.SyncBuild(c)
			if absPath := resolveMedia(mediaRef); absPath != "" {
				ownedPath = absPath
				anim.SetLightboxOwnedSource(c, absPath)
			}
			return
		}
		gen := closeGen
		track.StartClose(c.Now(), anim.ImageFlightRect{Rect: from, Radius: radius}, anim.ImageFlightRect{Rect: to, Radius: radius}, dur, anim.ImageFlightFallbackExitDuration, reduced)
		if !track.SyncBuild(c, func() {
			if !unmounted && closeGen == gen {
				track.Reset()
				clearOwned()
			}
		}) {
			clearOwned()
		}
	}
}

// watchImageGalleryRunningSessions 在画廊页挂载期响应式同步宿主会话运行态，
// 首帧补发 session.state，并在回合起止时向画廊页定向派发 turn.started / turn.finished。
func (a *app) watchImageGalleryRunningSessions(mgr *pluginui.Manager, v pluginsurface.View) {
	if a == nil || mgr == nil || strings.TrimSpace(v.SurfaceID) == "" {
		return
	}
	c := ui.Current()
	disposed := false
	ui.OnCleanup(func() { disposed = true })

	emit := func(topic string, payload any) {
		if raw, err := json.Marshal(payload); !disposed && err == nil {
			mgr.DispatchHostNativeViewEvent(v.SurfaceID, v.SlotID, topic, raw)
		}
	}
	first := true
	ui.Watch(func() string {
		_ = a.Signals.Watch(kit.DomainChat)
		_ = a.Signals.Watch(kit.DomainSidebar)
		_ = a.Signals.Watch(kit.DomainPlugins)
		var ids []string
		for sid, view := range a.Views {
			if sid != "" && view != nil && view.Cancel != nil {
				ids = append(ids, sid)
			}
		}
		slices.Sort(ids)
		return strings.Join(ids, "\x00")
	}, func(curKey, prevKey string) {
		cur := strings.FieldsFunc(curKey, func(r rune) bool { return r == 0 })
		if first {
			first = false
			if c != nil {
				c.Post(func() { emit("session.state", map[string]any{"runningSessionIds": cur}) })
			}
			return
		}
		prev := strings.FieldsFunc(prevKey, func(r rune) bool { return r == 0 })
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
		toastType := "info"
		if !ok {
			toastType = "error"
		}
		a.PushToast(ui.Toast{Title: trimmed, Type: toastType})
	}
}

// applyImageNativeActionResult 在 UI 主线程执行画廊与生图卡片动作副作用。
// 画廊改图（isGallery && 非空草稿 && 已授权附件）在目标会话无未发送草稿且空闲时直接发送，否则以追加模式填回草稿避免覆盖用户输入；
// 普通附加与生图卡片始终走追加草稿。
func (a *app) applyImageNativeActionResult(v pluginsurface.View, isGallery bool, resp pluginapi.MediaGalleryActionResponse) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	callerSID := cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID())
	if copyRef := strings.TrimSpace(resp.CopyMediaRef); copyRef != "" {
		if err := copyAuthorizedDeviceMediaImageWithWriter(callerSID, a.DataDir, copyRef, a.Host.WriteClipboardImage); err != nil {
			a.PushToast(ui.Toast{Title: locales.LightboxCopyFailedToast(err.Error()), Type: "error"})
			return err
		}
	}

	draftText := strings.TrimSpace(resp.DraftText)
	if len(resp.AttachMediaRefs) > 0 || draftText != "" {
		targetSID := cmp.Or(strings.TrimSpace(resp.OpenSessionID), callerSID)
		attachPaths := resolveAuthorizedAttachMediaStrings(a.DataDir, targetSID, resp.AttachMediaRefs)
		if len(resp.AttachMediaRefs) > 0 && len(attachPaths) == 0 {
			return errors.New("media reference unauthorized or unavailable")
		}
		if isGallery && draftText != "" && len(attachPaths) > 0 {
			if err := a.applyGalleryEditAction(targetSID, draftText, attachPaths); err != nil {
				return err
			}
		} else if a.sessions != nil {
			if isGallery && strings.TrimSpace(resp.OpenSessionID) != "" {
				if !a.hasKnownSession(targetSID) {
					return errors.New(locales.GalleryConversationGone())
				}
				a.LeavePluginRailPage()
				a.sessions.OpenSession(targetSID)
			}
			a.sessions.ApplyComposerDraft(targetSID, draftText, true, attachPaths)
		}
	} else if openSID := strings.TrimSpace(resp.OpenSessionID); openSID != "" && a.sessions != nil {
		if isGallery && !a.hasKnownSession(openSID) {
			return errors.New(locales.GalleryConversationGone())
		}
		a.LeavePluginRailPage()
		a.sessions.OpenSession(openSID)
	}

	a.pushActionResultToast(resp.OK, resp.Message)
	return nil
}

func (a *app) applyGalleryEditAction(targetSID, draftText string, attachPaths []string) error {
	if a.sessions == nil || targetSID == "" || !a.hasKnownSession(targetSID) {
		return errors.New(locales.GalleryConversationGone())
	}
	hasDraft := a.SnapshotSessionDraft(targetSID).HasContent() || a.HasSessionDraft(targetSID)
	a.LeavePluginRailPage()
	a.sessions.OpenSession(targetSID)

	targetView := a.Views[targetSID]
	if !hasDraft && targetView != nil && !targetView.Loading && a.turns != nil {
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
			return nil
		}
	}
	a.sessions.ApplyComposerDraft(targetSID, draftText, true, attachPaths)
	return nil
}

func (a *app) hasKnownSession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if a == nil || sid == "" {
		return false
	}
	if _, ok := a.FindSession(sid); ok || a.Views[sid] != nil {
		return true
	}
	if a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return false
	}
	_, err := a.RT.Data.Store.Get(context.Background(), sid)
	return err == nil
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
	rt := a.RT
	title := locales.LightboxSaveDialogTitle()
	postToast := func(t ui.Toast) {
		if rt != nil && rt.HasDispatch() {
			rt.Dispatch(func() { a.PushToast(t) })
		}
	}
	runSave := func() {
		raw, err := readBoundedDeviceMediaBytes(absPath)
		if err != nil {
			postToast(ui.Toast{Title: locales.LightboxReadSourceFailedToast(err.Error()), Type: "error"})
			return
		}
		dst, err := saveDlg(mygo.SaveDialogOptions{Title: title, DefaultPath: filepath.Base(absPath)})
		if err != nil {
			postToast(ui.Toast{Title: locales.LightboxSaveFailedToast(err.Error()), Type: "error"})
			return
		}
		if dst = strings.TrimSpace(dst); dst == "" {
			return
		}
		if err := deskmedia.WriteFileAtomic(dst, raw, 0o644); err != nil {
			postToast(ui.Toast{Title: locales.LightboxSaveFailedToast(err.Error()), Type: "error"})
			return
		}
		postToast(ui.Toast{Title: locales.LightboxSavedToast(filepath.Base(dst)), Type: "success"})
	}
	if rt != nil {
		rt.Spawn(runSave)
		return nil
	}
	go runSave()
	return nil
}

// revealAuthorizedDeviceMediaImage 在前置跨会话媒体授权校验后，于系统文件管理器中定位显示该媒体文件。
func (a *app) revealAuthorizedDeviceMediaImage(v pluginsurface.View, mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	absPath, err := resolveAuthorizedDeviceMediaFile(cmp.Or(strings.TrimSpace(v.SessionID), a.ActiveSessionID()), a.DataDir, mediaRef)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absPath); err != nil {
		return err
	}
	mygo.Shell.ShowItemInFolder(absPath)
	return nil
}

// copyAuthorizedDeviceMediaImage 在前置跨会话授权与图片扩展名校验通过后，将目标媒体编码为 PNG 写入剪贴板。
// 因为可能由受控后台协程调用，所以通过线程安全的 Runtime.CurrentSessionID 取活跃会话，
// 并经 Runtime.CallUI 读取主线程剪贴板写入句柄，避免后台越界碰触 *state.App。
func (a *app) copyAuthorizedDeviceMediaImage(mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	rt := a.RT
	var callerSID string
	var writeImg func([]byte) error
	if rt != nil {
		callerSID = strings.TrimSpace(rt.CurrentSessionID())
	}
	if rt != nil && rt.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), clipboardLookupTimeout)
		defer cancel()
		if !rt.CallUI(ctx, func() { writeImg = a.Host.WriteClipboardImage }) {
			return uiDispatchErr(ctx)
		}
	} else {
		writeImg = a.Host.WriteClipboardImage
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
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if info.Size() > sessionops.MaxPluginMediaBytes {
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
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return errors.New("empty image payload")
	}
	if http.DetectContentType(raw) != "image/png" {
		img, _, decErr := image.Decode(bytes.NewReader(raw))
		if decErr != nil {
			return decErr
		}
		var buf bytes.Buffer
		if encErr := png.Encode(&buf, img); encErr != nil {
			return encErr
		}
		raw = buf.Bytes()
	}
	return writeImg(raw)
}

// openDevicePullRequestSlot 复用主壳插件槽位导航打开 plume.pull-requests 差异工作台独立页。
func (a *app) openDevicePullRequestSlot(_ string) {
	a.openPluginSlot(vcspr.PluginID, vcspr.RailPageID)
}

// openHostRailPageIfRegistered 仅在 HostActionOpenPanel 目标归属当前 pluginID 且命中已注册插件独立页（且非面板标签）时导航。
// 缺失 pluginID 或尝试打开其他插件的 ext:<other>:* 槽位时一律拒绝，防止跨插件页面劫持。
func (a *app) openHostRailPageIfRegistered(pluginID, target string) bool {
	pid := strings.TrimSpace(pluginID)
	slot := strings.TrimSpace(target)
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

// resolveAuthorizedAttachMediaPaths 对宿主草稿动作携带的 media:// 引用执行跨会话授权校验并解析本地绝对路径。
// 任一引用越权、非法或超限时整体拒绝并返回 nil，严禁未授权跨会话媒体附加到输入框。
func resolveAuthorizedAttachMediaPaths(dataDir, sessionID string, rawRefs []any) []string {
	refs := make([]string, 0, len(rawRefs))
	for _, item := range rawRefs {
		if ref, ok := item.(string); ok {
			refs = append(refs, ref)
		}
	}
	return resolveAuthorizedAttachMediaStrings(dataDir, sessionID, refs)
}

func resolveAuthorizedAttachMediaStrings(dataDir, sessionID string, rawRefs []string) []string {
	refs := make([]string, 0, len(rawRefs))
	for _, item := range rawRefs {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			refs = append(refs, trimmed)
		}
	}
	validated, err := capext.ValidateAttachMediaRefs(strings.TrimSpace(sessionID), refs, 0)
	if len(refs) == 0 || err != nil {
		return nil
	}
	store := sessionops.PluginMediaStore{DataDir: strings.TrimSpace(dataDir)}
	paths := make([]string, 0, len(validated))
	for _, ref := range validated {
		if absPath, _, resolveErr := store.ResolveMediaFile(ref); resolveErr == nil && absPath != "" {
			paths = append(paths, absPath)
		}
	}
	return paths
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
	unsubWebStore := store.OnDeleted(func(sessionID string) {
		a.cancelWebInspectPoller(sessionID)
		if svc := a.webHost.Load(); svc != nil {
			svc.OnSessionDeleted(sessionID)
		}
	})
	if a.RT != nil {
		unregWebClose := a.RT.OnClose(unsubWebStore)
		return func() {
			unregWebClose()
			unsubWebStore()
		}
	}
	return unsubWebStore
}

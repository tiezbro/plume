// image_actions.go 承载 plume.image 画廊与生图工具卡动作回写、定位投递、运行态订阅、灯箱源归属与受控媒体复制/另存为/揭示。
package actions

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
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	opsimage "plume/internal/plugin/builtin/ops/image"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

const clipboardLookupTimeout = 3 * time.Second

// newImageLightboxOwnerSync 将全局灯箱源图归属严格绑定到 L2 lightbox.View 真实生命周期，
// 画廊详情层不占用全局灯箱归属，消除脱离真实动画的伪计时器重影与立即关闭泄漏。
func newImageLightboxOwnerSync(c *ui.Context, resolveMedia func(string) string) func(string) {
	var ownedPath string
	clearOwned := func() {
		if ownedPath != "" && c != nil && ui.Untrack(func() bool { return anim.LightboxOwnsSource(c, ownedPath) }) {
			anim.SetLightboxOwnedSource(c, "")
		}
		ownedPath = ""
	}
	if c != nil {
		ui.OnCleanup(clearOwned)
	}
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

// DispatchImageCardLocate 向目标会话已挂载的生图工具卡定向投递 image.locate 滚动与闪烁事件；
// 卡片尚未挂载时登记待消费定位信息，待挂载后自动触发（须在 UI 主线程调用）。
func (h *Host) DispatchImageCardLocate(c *ui.Context, sessionID, callID, mediaRef string) {
	sid := strings.TrimSpace(sessionID)
	cid := strings.TrimSpace(callID)
	ref := strings.TrimSpace(mediaRef)
	if h == nil || sid == "" || (cid == "" && ref == "") {
		return
	}
	if mgr := h.pluginUIMgr(); mgr != nil {
		payload, err := json.Marshal(map[string]any{
			"locate":      true,
			"flash":       true,
			"sessionId":   sid,
			"callId":      cid,
			"flashCallId": cid,
			"flashMedia":  ref,
		})
		if err == nil {
			delivered := false
			for _, snap := range mgr.ActiveNativeSurfaces(opsimage.PluginID) {
				if snap.Slot == pluginapi.UISlotToolCard &&
					(snap.SessionID == sid || snap.OwnerSessionID == sid) &&
					mgr.DispatchHostNativeViewEvent(snap.SurfaceID, snap.SlotID, "image.locate", payload) {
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

// WatchImageGalleryRunningSessions 在画廊页挂载期响应式同步宿主会话运行态：
// 首帧经 c.Post 补发 session.state，随后在回合起止时增量派发 turn.started / turn.finished（须在 UI 渲染期调用）。
func (h *Host) WatchImageGalleryRunningSessions(mgr *pluginui.Manager, v pluginsurface.View) {
	if h == nil || h.deps.App == nil || mgr == nil || strings.TrimSpace(v.SurfaceID) == "" {
		return
	}
	app := h.deps.App
	c := currentUIContext()
	disposed := false
	first := true
	if c != nil {
		ui.OnCleanup(func() { disposed = true })
	}
	emit := func(topic string, payload any) {
		if disposed {
			return
		}
		if raw, err := json.Marshal(payload); err == nil {
			mgr.DispatchHostNativeViewEvent(v.SurfaceID, v.SlotID, topic, raw)
		}
	}
	ui.Watch(func() string {
		_ = app.Signals.Watch(kit.DomainChat)
		_ = app.Signals.Watch(kit.DomainSidebar)
		_ = app.Signals.Watch(kit.DomainPlugins)
		var ids []string
		for sid, view := range app.Views {
			if sid != "" && view != nil && view.Cancel != nil {
				ids = append(ids, sid)
			}
		}
		slices.Sort(ids)
		return strings.Join(ids, "\x00")
	}, func(curKey, prevKey string) {
		split := func(k string) []string {
			return strings.FieldsFunc(k, func(r rune) bool { return r == 0 })
		}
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

// PushActionResultToast 按动作执行结果在主线程推送信息或错误 Toast（须在 UI 主线程调用）。
func (h *Host) PushActionResultToast(ok bool, msg string) {
	if trimmed := strings.TrimSpace(msg); trimmed != "" {
		toastType := "error"
		if ok {
			toastType = "info"
		}
		h.pushToastOnUI(ui.Toast{Title: trimmed, Type: toastType})
	}
}

// ApplyImageNativeActionOutcome 在 UI 主线程执行画廊与生图工具卡动作副作用（复制、附件草稿、改图直发、跳转会话与提示），
// 并回报最终投递结果类别。
func (h *Host) ApplyImageNativeActionOutcome(
	v pluginsurface.View,
	isGallery bool,
	resp pluginapi.MediaGalleryActionResponse,
) (viewsimage.ActionOutcome, error) {
	if h == nil || h.deps.App == nil {
		return viewsimage.ActionOutcomeApplied, errors.New("host app unavailable")
	}
	callerSID := cmp.Or(strings.TrimSpace(v.SessionID), h.activeSessionIDOnUI())
	dataDir := h.resolveDataDirOnUI()
	if copyRef := strings.TrimSpace(resp.CopyMediaRef); copyRef != "" {
		if err := CopyAuthorizedDeviceMediaImageWithWriter(callerSID, dataDir, copyRef, h.deps.App.Host.WriteClipboardImage); err != nil {
			h.pushToastOnUI(ui.Toast{Title: locales.LightboxCopyFailedToast(err.Error()), Type: "error"})
			return viewsimage.ActionOutcomeApplied, err
		}
	}
	outcome := viewsimage.ActionOutcomeApplied
	draftText := strings.TrimSpace(resp.DraftText)
	openSID := strings.TrimSpace(resp.OpenSessionID)
	switch {
	case len(resp.AttachMediaRefs) > 0 || draftText != "":
		targetSID := cmp.Or(openSID, callerSID)
		store := sessionops.PluginMediaStore{DataDir: strings.TrimSpace(dataDir)}
		attachPaths := capext.ResolveAuthorizedAttachMediaPaths(targetSID, resp.AttachMediaRefs, store.ResolveMediaFile)
		if len(resp.AttachMediaRefs) > 0 && len(attachPaths) == 0 {
			return viewsimage.ActionOutcomeApplied, errors.New("media reference unauthorized or unavailable")
		}
		if isGallery && draftText != "" && len(attachPaths) > 0 {
			var err error
			outcome, err = h.applyGalleryEditAction(targetSID, draftText, attachPaths)
			if err != nil {
				return viewsimage.ActionOutcomeApplied, err
			}
		} else if h.deps.OpenSession != nil || h.deps.ApplyComposerDraft != nil {
			if isGallery && openSID != "" {
				if !h.HasKnownSession(targetSID) {
					return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
				}
				h.leavePluginRailPageOnUI()
				if h.deps.OpenSession != nil {
					h.deps.OpenSession(targetSID)
				}
			}
			if h.deps.ApplyComposerDraft != nil {
				h.deps.ApplyComposerDraft(h.deps.App.DraftTarget(targetSID), draftText, true, attachPaths)
			}
			outcome = viewsimage.ActionOutcomeDrafted
		}
	case openSID != "" && h.deps.OpenSession != nil:
		if isGallery && !h.HasKnownSession(openSID) {
			return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
		}
		h.leavePluginRailPageOnUI()
		h.deps.OpenSession(openSID)
	}
	h.PushActionResultToast(resp.OK, resp.Message)
	return outcome, nil
}

func (h *Host) applyGalleryEditAction(targetSID, draftText string, attachPaths []string) (viewsimage.ActionOutcome, error) {
	if h == nil || h.deps.App == nil || (h.deps.OpenSession == nil && h.deps.ApplyComposerDraft == nil) ||
		targetSID == "" || !h.HasKnownSession(targetSID) {
		return viewsimage.ActionOutcomeApplied, errors.New(locales.GalleryConversationGone())
	}
	app := h.deps.App
	hasDraft := app.SnapshotSessionDraft(targetSID).HasContent() || app.HasSessionDraft(targetSID)
	h.leavePluginRailPageOnUI()
	if h.deps.OpenSession != nil {
		h.deps.OpenSession(targetSID)
	}
	targetView := app.Views[targetSID]
	if !hasDraft && targetView != nil && !targetView.Loading && h.deps.SendToView != nil {
		atts := make([]state.PendingAttachment, 0, len(attachPaths))
		for _, p := range attachPaths {
			att, err := deskmedia.LoadFileAttachment(app, p)
			if err != nil {
				atts = nil
				break
			}
			atts = append(atts, att)
		}
		if len(atts) == len(attachPaths) && len(atts) > 0 {
			if h.deps.SendToView(targetView, false, draftText, atts, nil, commands.DeliveryDefault, false) {
				return viewsimage.ActionOutcomeDirectSent, nil
			}
		}
	}
	if h.deps.ApplyComposerDraft != nil {
		h.deps.ApplyComposerDraft(h.deps.App.DraftTarget(targetSID), draftText, true, attachPaths)
	}
	return viewsimage.ActionOutcomeDrafted, nil
}

// HasKnownSession 核查目标会话在内存列表、活跃视图或持久化会话库中是否仍然存在（须在 UI 主线程调用）。
func (h *Host) HasKnownSession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if h == nil || h.deps.App == nil || sid == "" {
		return false
	}
	app := h.deps.App
	if _, ok := app.FindSession(sid); ok || app.Views[sid] != nil {
		return true
	}
	if rt := h.rt; rt != nil && rt.Data != nil && rt.Data.Store != nil {
		_, err := rt.Data.Store.Get(context.Background(), sid)
		return err == nil
	}
	return false
}

// SaveAuthorizedDeviceMediaImage 在主线程校验跨会话媒体授权并捕获保存对话框句柄，
// 再在后台协程读取有界媒体字节、弹出保存框并原子写盘；宿主关闭时取消保存（须在 UI 主线程调用）。
func (h *Host) SaveAuthorizedDeviceMediaImage(v pluginsurface.View, mediaRef string) error {
	if h == nil || h.deps.App == nil {
		return errors.New("host app unavailable")
	}
	if h.closed.Load() {
		return context.Canceled
	}
	app := h.deps.App
	callerSID := cmp.Or(strings.TrimSpace(v.SessionID), h.activeSessionIDOnUI())
	store := sessionops.PluginMediaStore{DataDir: h.resolveDataDirOnUI()}
	absPath, err := store.ResolveAuthorizedDeviceMediaFile(callerSID, mediaRef)
	if err != nil {
		return err
	}
	saveDlg := app.Host.SaveFileDialog
	if saveDlg == nil {
		return errors.New("save file dialog unavailable")
	}
	rt := h.rt
	workCtx := h.workCtx()
	title := locales.LightboxSaveDialogTitle()
	postToast := func(msg, kind string) {
		if rt != nil && rt.HasDispatch() && !h.closed.Load() {
			rt.Dispatch(func() {
				if !h.closed.Load() {
					app.PushToast(ui.Toast{Title: msg, Type: kind})
				}
			})
		}
	}
	runSave := func() {
		if h.closed.Load() || workCtx.Err() != nil {
			return
		}
		raw, readErr := sessionops.ReadBoundedDeviceMediaBytes(absPath)
		if readErr != nil {
			postToast(locales.LightboxReadSourceFailedToast(readErr.Error()), "error")
			return
		}
		if h.closed.Load() || workCtx.Err() != nil {
			return
		}
		dst, saveErr := saveDlg(mygo.SaveDialogOptions{Title: title, DefaultPath: filepath.Base(absPath)})
		if h.closed.Load() || workCtx.Err() != nil {
			return
		}
		if saveErr == nil {
			dst = strings.TrimSpace(dst)
			if dst == "" {
				return
			}
			saveErr = deskmedia.WriteFileAtomic(dst, raw, 0o644)
		}
		if saveErr != nil {
			postToast(locales.LightboxSaveFailedToast(saveErr.Error()), "error")
			return
		}
		postToast(locales.LightboxSavedToast(filepath.Base(dst)), "success")
	}
	if rt != nil {
		rt.Spawn(runSave)
		return nil
	}
	go runSave()
	return nil
}

// RevealAuthorizedDeviceMediaImage 在前置跨会话媒体授权校验通过后，于系统文件管理器中定位显示该媒体文件（须在 UI 主线程调用）。
func (h *Host) RevealAuthorizedDeviceMediaImage(v pluginsurface.View, mediaRef string) error {
	if h == nil || h.deps.App == nil {
		return errors.New("host app unavailable")
	}
	callerSID := cmp.Or(strings.TrimSpace(v.SessionID), h.activeSessionIDOnUI())
	store := sessionops.PluginMediaStore{DataDir: h.resolveDataDirOnUI()}
	absPath, err := store.ResolveAuthorizedDeviceMediaFile(callerSID, mediaRef)
	if err == nil {
		_, err = os.Stat(absPath)
	}
	if err != nil {
		return err
	}
	if h.showItemInFolder != nil {
		h.showItemInFolder(absPath)
	}
	return nil
}

// CopyAuthorizedDeviceMediaImage 在前置跨会话授权与图片扩展名校验通过后，将目标媒体编码为 PNG 写入剪贴板。
// 可安全在后台能力回调中调用；存在受控 UI 调度器时经 CallUI 读取剪贴板写手。
func (h *Host) CopyAuthorizedDeviceMediaImage(mediaRef string) error {
	if h == nil || h.deps.App == nil {
		return errors.New("host app unavailable")
	}
	if h.closed.Load() {
		return context.Canceled
	}
	rt := h.rt
	callerSID := ""
	if rt != nil {
		callerSID = strings.TrimSpace(rt.CurrentSessionID())
	}
	var (
		writeImg func([]byte) error
		dataDir  string
	)
	if rt != nil && rt.HasDispatch() {
		ctx, cancel := context.WithTimeout(h.workCtx(), clipboardLookupTimeout)
		defer cancel()
		if !rt.CallUI(ctx, func() {
			writeImg = h.deps.App.Host.WriteClipboardImage
			dataDir = h.resolveDataDirOnUI()
		}) {
			return uiDispatchErr(ctx)
		}
	} else {
		writeImg = h.deps.App.Host.WriteClipboardImage
		dataDir = h.resolveDataDirSafe()
		if dataDir == "" {
			dataDir = h.resolveDataDirOnUI()
		}
		if callerSID == "" {
			callerSID = h.activeSessionIDOnUI()
		}
	}
	return CopyAuthorizedDeviceMediaImageWithWriter(callerSID, dataDir, mediaRef, writeImg)
}

// CopyAuthorizedDeviceMediaImageWithWriter 复用 sessionops 授权媒体解析与 16 MiB 有界读盘，
// 将受权媒体转码为 PNG 后通过 writeImg 写入系统剪贴板。
func CopyAuthorizedDeviceMediaImageWithWriter(
	callerSID, dataDir, mediaRef string,
	writeImg func([]byte) error,
) error {
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	store := sessionops.PluginMediaStore{DataDir: dataDir}
	absPath, err := store.ResolveAuthorizedDeviceMediaFile(callerSID, mediaRef)
	if err != nil {
		return err
	}
	raw, err := sessionops.ReadBoundedDeviceMediaBytes(absPath)
	if err == nil {
		raw, err = capext.EncodeImageToPNG(raw)
	}
	if err != nil {
		return err
	}
	return writeImg(raw)
}

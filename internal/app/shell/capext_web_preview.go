// capext_web_preview.go 实现 capext.WebHost 的租约准入/撤销、哨兵错误映射、PNG 媒体落盘、
// web.preview（CapWebPreview）全部 8 项受控能力操作以及预览/浏览器脱敏 DTO 转换。
package shell

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/png"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	"plume/internal/plugin/runtime/capext"
)

// capextWebHost 将桌面 WebView 宿主服务适配为 capext.WebHost 窄端口，仅依赖原子指针与纯数据存储，零锁无 UI 线程越界。
type capextWebHost struct {
	app     *app
	dataDir string
}

var _ capext.WebHost = (*capextWebHost)(nil)

func (a *app) capextWebHost(dataDir string) capext.WebHost {
	return &capextWebHost{app: a, dataDir: strings.TrimSpace(dataDir)}
}

func (h *capextWebHost) service() *deskweb.Service {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.ensureWebHost(h.dataDir)
}

func toDeskWebLease(l capext.WebLease) deskweb.Lease {
	norm := l.Normalized()
	return deskweb.Lease{PluginID: norm.PluginID, InstanceGen: norm.InstanceGen}
}

func (h *capextWebHost) panelSurfaceID(pluginID, defaultSlotID string) string {
	if h != nil && h.app != nil {
		return h.app.webPanelSurfaceID(pluginID, defaultSlotID)
	}
	pid := strings.TrimSpace(pluginID)
	slot := strings.TrimSpace(defaultSlotID)
	if pid == "" {
		return slot
	}
	return "ext:" + pid + ":" + slot
}

func (h *capextWebHost) activeSessionID(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if h != nil && h.app != nil && h.app.RT != nil {
		return strings.TrimSpace(h.app.RT.CurrentSessionID())
	}
	return ""
}

func (h *capextWebHost) savePNGMedia(ctx context.Context, sessionID string, raw []byte) (string, int, int, error) {
	if len(raw) == 0 {
		return "", 0, 0, nil
	}
	var w, ht int
	if cfg, err := png.DecodeConfig(bytes.NewReader(raw)); err == nil {
		w, ht = cfg.Width, cfg.Height
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), sessionops.ScreenCaptureMediaSessionID)
	ref, err := (sessionops.PluginMediaStore{DataDir: h.dataDir}).Save(ctx, sid, "image/png", raw)
	if err != nil {
		return "", w, ht, err
	}
	return ref, w, ht, nil
}

func mapWebHostErr(err error) error {
	if err == nil {
		return nil
	}
	var schemeErr *deskweb.SchemeBlockedError
	switch {
	case errors.Is(err, deskweb.ErrLeaseRevoked):
		return fmt.Errorf("%w: %v", capext.ErrLeaseRevoked, err)
	case errors.Is(err, deskweb.ErrSnapshotNotFound), errors.Is(err, deskweb.ErrTabNotFound):
		return fmt.Errorf("%w: %v", capext.ErrWebNotFound, err)
	case errors.Is(err, deskweb.ErrDriverUnavailable), errors.Is(err, deskweb.ErrChromeSyncUnsupported):
		return fmt.Errorf("%w: %v", capext.ErrWebUnsupported, err)
	case errors.Is(err, deskweb.ErrCaptureBusy):
		return fmt.Errorf("%w: %v", capext.ErrWebBusy, err)
	case errors.As(err, &schemeErr), errors.Is(err, deskweb.ErrSensitivePath), errors.Is(err, deskweb.ErrPathTraversal),
		errors.Is(err, deskweb.ErrSendUntrusted), errors.Is(err, deskweb.ErrSendReadOnly),
		errors.Is(err, deskweb.ErrFDARequired), errors.Is(err, deskweb.ErrKeychainUnavailable):
		return fmt.Errorf("%w: %v", capext.ErrWebPermissionDenied, err)
	case errors.Is(err, deskweb.ErrSnapshotTooTall):
		return fmt.Errorf("%w: %s", capext.ErrWebInvalidArgument, locales.In(locales.ActiveLocale()).PreviewWebCopyTooTall())
	case errors.Is(err, deskweb.ErrInvalidSnapshotID), errors.Is(err, deskweb.ErrInvalidSource),
		errors.Is(err, deskweb.ErrLocalHTMLRejected), errors.Is(err, deskweb.ErrStateTooLarge),
		errors.Is(err, deskweb.ErrInvalidStateJSON), errors.Is(err, deskweb.ErrTweakLimitExceeded),
		errors.Is(err, deskweb.ErrSendTooLong), errors.Is(err, deskweb.ErrPublishUnchecked),
		errors.Is(err, deskweb.ErrSnapshotTooLarge),
		errors.Is(err, deskweb.ErrEmptyTarget), errors.Is(err, deskweb.ErrInvalidLocalHTML),
		errors.Is(err, deskweb.ErrTabLimitReached):
		return fmt.Errorf("%w: %v", capext.ErrWebInvalidArgument, err)
	default:
		return err
	}
}

func (h *capextWebHost) RevokeLease(lease capext.WebLease) {
	if svc := h.service(); svc != nil {
		svc.RevokeLease(toDeskWebLease(lease))
	}
}

func (h *capextWebHost) IsLeaseRevoked(lease capext.WebLease) bool {
	svc := h.service()
	dl := toDeskWebLease(lease)
	if svc == nil || !dl.Valid() {
		return true
	}
	if svc.IsLeaseActive(dl) {
		return false
	}
	return !svc.RegisterLease(dl)
}

func (h *capextWebHost) PreviewCreate(ctx context.Context, lease capext.WebLease, req pluginapi.WebPreviewCreateRequest) (pluginapi.WebPreviewCreateResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebPreviewCreateResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	snap, checkRes, err := svc.PreviewHost().CreateOrUpdate(ctx, toDeskWebLease(lease), deskweb.PreviewCreateRequest{
		ID: req.SnapshotID, SessionID: sid, Title: req.Title, HTML: req.HTML, Files: req.Files, Path: req.Path,
		Height: req.Height, Check: req.Check, State: req.State, CWD: h.app.resolveWebSessionCWD(sid),
	})
	if err != nil {
		return pluginapi.WebPreviewCreateResponse{}, mapWebHostErr(err)
	}
	ro := h.app != nil && h.app.isWebSessionReadOnly(snap.SessionID)
	resp := pluginapi.WebPreviewCreateResponse{Artifact: toAPIPreviewArtifactWithHost(svc, snap, ro), OK: true}
	if checkRes != nil {
		resp.OK = checkRes.OK()
		resp.Exceptions = append([]string(nil), checkRes.Exceptions...)
		resp.ConsoleErrors = append([]string(nil), checkRes.ConsoleErrors...)
		resp.Width = checkRes.Width
		if len(checkRes.ScreenshotPNG) > 0 {
			svc.PreviewHost().StorePoster(snap.ID, checkRes.ScreenshotPNG)
			if ref, w, _, sErr := h.savePNGMedia(ctx, snap.SessionID, checkRes.ScreenshotPNG); sErr == nil && ref != "" {
				resp.ScreenshotRef = ref
				resp.Artifact.PosterMediaRef = ref
				if resp.Width == 0 {
					resp.Width = w
				}
			}
		}
	}
	return resp, nil
}

func (h *capextWebHost) PreviewGet(_ context.Context, _ capext.WebLease, req pluginapi.WebPreviewGetRequest) (pluginapi.PreviewArtifactView, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	ro := h.app != nil && h.app.isWebSessionReadOnly(snap.SessionID)
	return toAPIPreviewArtifactWithHost(svc, snap, ro), nil
}

func (h *capextWebHost) PreviewList(_ context.Context, _ capext.WebLease, req pluginapi.WebPreviewListRequest) (pluginapi.WebPreviewListResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebPreviewListResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	ro := h.app != nil && h.app.isWebSessionReadOnly(sid)
	all := svc.PreviewStore().ListForSession(sid)
	total := len(all)
	offset := min(max(0, req.Offset), total)
	limit := req.Limit
	if limit <= 0 || limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	end := min(offset+limit, total)
	items := make([]pluginapi.PreviewArtifactView, 0, end-offset)
	for _, snap := range all[offset:end] {
		items = append(items, toAPIPreviewArtifactWithHost(svc, snap, ro))
	}
	return pluginapi.WebPreviewListResponse{Items: items, Total: total, Offset: offset, Limit: limit, HasMore: end < total, ReadOnly: ro}, nil
}

func (h *capextWebHost) PreviewSetTweaks(ctx context.Context, _ capext.WebLease, req pluginapi.WebPreviewSetTweaksRequest) (pluginapi.PreviewArtifactView, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	if req.Schema != nil {
		updated, err := svc.PreviewStore().UpdateTweak(req.SnapshotID, fromAPITweakSchema(*req.Schema))
		if err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
		snap = updated
		svc.PreviewHost().MergeTweakDefaults(req.SnapshotID, snap)
	}
	if req.Reset && snap.Tweak != nil {
		defaults := map[string]any{}
		for _, g := range snap.Tweak.Groups {
			for _, ctrl := range g.Controls {
				defaults[ctrl.Key] = ctrl.Value
			}
		}
		svc.PreviewHost().ResetTweaks(req.SnapshotID, defaults)
	}
	if len(req.Values) > 0 {
		var merged map[string]any
		for k, v := range req.Values {
			merged = svc.PreviewHost().UpdateTweakValue(req.SnapshotID, k, v)
		}
		svc.PreviewHost().ApplyTweaksToLiveWebView(req.SnapshotID, merged)
	}
	if len(bytes.TrimSpace(req.State)) > 0 {
		updated, err := svc.PreviewStore().UpdateState(req.SnapshotID, req.State, req.MarkDirty)
		if err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
		snap = updated
	}
	if sendText := strings.TrimSpace(req.SendText); sendText != "" {
		if err := h.app.sendWebPreviewMessage(ctx, snap.SessionID, sendText); err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
		svc.PreviewHost().ClearTweakDirty(req.SnapshotID)
	}
	ro := h.app != nil && h.app.isWebSessionReadOnly(snap.SessionID)
	return toAPIPreviewArtifactWithHost(svc, snap, ro), nil
}

func (h *capextWebHost) PreviewCapture(ctx context.Context, lease capext.WebLease, req pluginapi.WebPreviewCaptureRequest) (pluginapi.WebPreviewCaptureResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebPreviewCaptureResponse{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.WebPreviewCaptureResponse{}, capext.ErrWebNotFound
	}
	var pngBytes []byte
	var err error
	if !req.FullPage {
		pngBytes = svc.PreviewHost().PosterPNG(req.SnapshotID)
	}
	if len(pngBytes) == 0 {
		pngBytes, err = svc.PreviewHost().CaptureFullPagePNG(ctx, toDeskWebLease(lease), req.SnapshotID)
		if err != nil {
			return pluginapi.WebPreviewCaptureResponse{}, mapWebHostErr(err)
		}
	}
	ref, w, ht, err := h.savePNGMedia(ctx, snap.SessionID, pngBytes)
	if err != nil {
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	if req.FullPage {
		if err := h.app.writeWebClipboardImage(pngBytes); err != nil {
			return pluginapi.WebPreviewCaptureResponse{}, err
		}
	}
	return pluginapi.WebPreviewCaptureResponse{
		SnapshotID: req.SnapshotID, MediaRef: ref, MIME: "image/png", Width: w, Height: ht, Bytes: int64(len(pngBytes)),
	}, nil
}

func (h *capextWebHost) PreviewDrainDirty(_ context.Context, _ capext.WebLease, req pluginapi.WebPreviewDrainDirtyRequest) (pluginapi.WebPreviewDrainDirtyResponse, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.WebPreviewDrainDirtyResponse{}, capext.ErrWebHostClosed
	}
	sid := h.activeSessionID(req.SessionID)
	raw := svc.PreviewStore().DrainDirtyStates(sid)
	out := make([]pluginapi.PreviewStateChangeView, 0, len(raw))
	for _, ch := range raw {
		out = append(out, pluginapi.PreviewStateChangeView{SnapshotID: ch.SnapshotID, Title: ch.Title, State: ch.State, Version: ch.Version})
	}
	return pluginapi.WebPreviewDrainDirtyResponse{SessionID: sid, Changes: out}, nil
}

func (h *capextWebHost) PreviewControl(ctx context.Context, lease capext.WebLease, req pluginapi.WebPreviewControlRequest) (pluginapi.PreviewArtifactView, error) {
	svc := h.service()
	if svc == nil {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebHostClosed
	}
	snap, ok := svc.PreviewStore().Get(req.SnapshotID)
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	dl := toDeskWebLease(lease)
	surfID := strings.TrimSpace(req.SurfaceID)
	if cur := svc.CurrentSurfaceMountSeq(dl, surfID); cur > 0 && req.MountSeq > 0 && req.MountSeq < cur {
		return pluginapi.PreviewArtifactView{}, fmt.Errorf("%w: stale mountSeq %d < %d", capext.ErrWebInvalidArgument, req.MountSeq, cur)
	}
	switch req.Op {
	case "activate":
		if _, err := svc.PreviewHost().ActivateInChat(ctx, dl, snap.SessionID, surfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
	case "deactivate":
		svc.PreviewHost().DeactivateChatToPoster(snap.ID, false)
	case "move_to_panel":
		panelSurfID := h.panelSurfaceID(dl.PluginID, webpreview.PanelSlotID)
		if _, err := svc.PreviewHost().MoveToPanel(ctx, dl, snap.SessionID, panelSurfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
	case "return_from_panel":
		svc.PreviewHost().ReturnFromPanel(snap.ID)
	case "reload":
		if live := svc.PreviewHost().LiveHandle(snap.ID); live != nil && !live.IsDestroyed() {
			if err := live.LoadURL(deskweb.SnapshotURL(snap.ID)); err != nil {
				return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
			}
		} else if _, err := svc.PreviewHost().ActivateInChat(ctx, dl, snap.SessionID, surfID, snap.ID); err != nil {
			return pluginapi.PreviewArtifactView{}, mapWebHostErr(err)
		}
	case "close":
		svc.PreviewHost().DisposeSnapshots(snap.ID)
	}
	ro := h.app != nil && h.app.isWebSessionReadOnly(snap.SessionID)
	return toAPIPreviewArtifactWithHost(svc, snap, ro), nil
}

func (h *capextWebHost) PreviewDeleteSession(_ context.Context, _ capext.WebLease, req pluginapi.WebPreviewDeleteSessionRequest) error {
	svc := h.service()
	if svc == nil {
		return capext.ErrWebHostClosed
	}
	snaps := svc.PreviewStore().ListForSession(req.SessionID)
	ids := make([]string, 0, len(snaps))
	for _, sn := range snaps {
		ids = append(ids, sn.ID)
	}
	svc.PreviewHost().DisposeSnapshots(ids...)
	return mapWebHostErr(svc.PreviewStore().DeleteSession(req.SessionID))
}

func toAPIPreviewArtifactWithHost(svc *deskweb.Service, snap deskweb.PreviewSnapshot, readOnly bool) pluginapi.PreviewArtifactView {
	art := toAPIPreviewArtifact(snap)
	art.ReadOnly = readOnly
	if svc != nil && svc.PreviewHost() != nil {
		art.InPanel = svc.PreviewHost().IsMovedToPanel(snap.ID)
		art.TweakDirty = svc.PreviewHost().TweakDirty(snap.ID)
	}
	return art
}

func toAPIPreviewArtifact(snap deskweb.PreviewSnapshot) pluginapi.PreviewArtifactView {
	var tw *pluginapi.PreviewTweakSchema
	if snap.Tweak != nil {
		groups := make([]pluginapi.PreviewTweakGroup, 0, len(snap.Tweak.Groups))
		for _, g := range snap.Tweak.Groups {
			ctrls := make([]pluginapi.PreviewTweakControl, 0, len(g.Controls))
			for _, c := range g.Controls {
				opts := make([]pluginapi.PreviewTweakOption, 0, len(c.Options))
				for _, o := range c.Options {
					opts = append(opts, pluginapi.PreviewTweakOption{Label: o.Label, Value: o.Value})
				}
				ctrls = append(ctrls, pluginapi.PreviewTweakControl{
					Key: c.Key, Label: c.Label, Type: string(c.Type), Value: c.Value, Min: c.Min, Max: c.Max, Step: c.Step, Options: opts,
				})
			}
			groups = append(groups, pluginapi.PreviewTweakGroup{ID: g.ID, Title: g.Title, Controls: ctrls})
		}
		tw = &pluginapi.PreviewTweakSchema{Groups: groups}
	}
	return pluginapi.PreviewArtifactView{
		SnapshotID: snap.ID, SessionID: snap.SessionID, Title: cmp.Or(strings.TrimSpace(snap.Title), snap.ID),
		SourceKind: string(snap.SourceKind), Height: snap.Height, Checked: snap.Checked, CheckedOK: snap.CheckedOK,
		Published: snap.Published, LastCheckErrors: slices.Clone(snap.LastCheckErrors), State: bytes.Clone(snap.State),
		Tweak: tw, StateVersion: snap.StateVersion, DirtyForModel: snap.DirtyForModel, UpdatedAtUnix: max(int64(0), snap.UpdatedAt.Unix()),
	}
}

func fromAPITweakSchema(s pluginapi.PreviewTweakSchema) deskweb.TweakSchema {
	groups := make([]deskweb.TweakGroup, 0, len(s.Groups))
	for _, g := range s.Groups {
		ctrls := make([]deskweb.TweakControl, 0, len(g.Controls))
		for _, c := range g.Controls {
			opts := make([]deskweb.TweakOption, 0, len(c.Options))
			for _, o := range c.Options {
				opts = append(opts, deskweb.TweakOption{Label: o.Label, Value: o.Value})
			}
			ctrls = append(ctrls, deskweb.TweakControl{
				Key: c.Key, Label: c.Label, Type: deskweb.TweakControlType(c.Type), Value: c.Value, Min: c.Min, Max: c.Max, Step: c.Step, Options: opts,
			})
		}
		groups = append(groups, deskweb.TweakGroup{ID: g.ID, Title: g.Title, Controls: ctrls})
	}
	return deskweb.TweakSchema{Groups: groups}
}

func toAPIBrowserTab(info deskweb.TabInfo, h deskweb.BrowserPageHandle) pluginapi.BrowserTabView {
	return turnhost.ToAPIBrowserTab(info, h)
}
func toAPIAgentLock(st deskweb.AgentLockState) *pluginapi.BrowserAgentLockView {
	return turnhost.ToAPIAgentLock(st)
}

func toAPIBrowserOpenResp(info deskweb.TabInfo, h deskweb.BrowserPageHandle, snap deskweb.PageSnapshot) pluginapi.WebBrowserOpenResponse {
	tv := turnhost.ToAPIBrowserTab(info, h)
	if u := strings.TrimSpace(snap.URL); u != "" {
		tv.URL = u
	}
	if t := strings.TrimSpace(snap.Title); t != "" {
		tv.Title = t
	}
	elems := make([]pluginapi.BrowserElementView, 0, len(snap.Elements))
	for _, e := range snap.Elements {
		elems = append(elems, pluginapi.BrowserElementView{
			Index: e.Index, Ref: e.Ref, Tag: e.Tag, Role: e.Role, Type: e.Type, Text: e.Text, Selector: e.Selector, Href: e.Href, Disabled: e.Disabled,
		})
	}
	var wall *pluginapi.BrowserWallInfo
	if w := deskweb.DetectWall(snap.WallSignals); w.Wall != deskweb.WallNone {
		wall = &pluginapi.BrowserWallInfo{Kind: string(w.Wall), Provider: w.Provider, Reason: w.Reason, Hint: w.Hint}
	}
	return pluginapi.WebBrowserOpenResponse{
		Tab: tv, Text: snap.Text, TotalChars: snap.TotalChars, Offset: snap.Offset, NextOffset: snap.NextOffset,
		FallbackFullPage: snap.FallbackFullPage, ViewportWidth: snap.ViewportWidth, ViewportHeight: snap.ViewportHeight,
		Elements: elems, Dialogs: toAPIDialogs(snap.Dialogs), Wall: wall,
	}
}

func toAPIDialogs(src []deskweb.DialogRecord) []pluginapi.BrowserDialogRecord {
	out := make([]pluginapi.BrowserDialogRecord, 0, len(src))
	for _, d := range src {
		out = append(out, pluginapi.BrowserDialogRecord{Type: d.Type, Message: d.Message})
	}
	return out
}

func toDeskActRequest(r pluginapi.WebBrowserActRequest) deskweb.ActRequest {
	return deskweb.ActRequest{
		Action: r.Action, Ref: r.Ref, Selector: r.Selector, Text: r.Text, X: r.X, Y: r.Y, ToX: r.ToX, ToY: r.ToY,
		ToRef: r.ToRef, ToSelector: r.ToSelector, DX: r.DX, DY: r.DY, Key: r.Key, Script: r.Script,
		WaitMs: r.WaitMs, TimeoutMs: r.TimeoutMs, State: r.State, Label: r.Label,
	}
}

func buildActFailResp(
	info deskweb.TabInfo, h deskweb.BrowserPageHandle, action string,
	out deskweb.ActOutcome, completed, total int, dialogs []deskweb.DialogRecord,
) pluginapi.WebBrowserActResponse {
	return pluginapi.WebBrowserActResponse{
		TabID: info.ID, URL: cmp.Or(h.URL(), info.URL), Title: cmp.Or(h.Title(), info.Title), Action: action, OK: false,
		Message: out.Message, TargetText: out.TargetText, Occluded: out.Occluded, OccludedBy: out.OccludedBy,
		OccludedSelector: out.OccludedSelector, CompletedSteps: completed, TotalSteps: total, Dialogs: toAPIDialogs(dialogs),
	}
}

func toAPIBrowserSettings(st deskweb.BrowserSettings, syncSt deskweb.ChromeSyncStatus, profiles []deskweb.ChromeProfileInfo) pluginapi.BrowserSettingsView {
	bms := make([]pluginapi.BrowserBookmarkView, 0, len(st.Bookmarks))
	for _, b := range st.Bookmarks {
		bms = append(bms, pluginapi.BrowserBookmarkView{ID: b.ID, Title: b.Title, URL: b.URL})
	}
	profs := make([]pluginapi.BrowserChromeProfileView, 0, len(profiles))
	for _, p := range profiles {
		profs = append(profs, pluginapi.BrowserChromeProfileView{Dir: p.Dir, DisplayName: p.DisplayName, Active: p.Active, HasCookies: p.CookiesPath != ""})
	}
	var lastAt int64
	if !syncSt.LastSyncAt.IsZero() {
		lastAt = max(int64(0), syncSt.LastSyncAt.Unix())
	}
	return pluginapi.BrowserSettingsView{
		DefaultOpenLinks: st.DefaultOpenLinks, DefaultZoom: st.DefaultZoom, SearchEngine: st.SearchEngine,
		CustomSearchURL: st.CustomSearchURL, Bookmarks: bms, ChromeCookieSync: st.ChromeCookieSync,
		ChromeSyncConfirmed: st.ChromeSyncConfirmed, ChromeProfile: st.ChromeProfile, ChromeProfiles: profs,
		ChromeSyncStatus: &pluginapi.BrowserChromeSyncStatusView{
			Supported: syncSt.Supported, Enabled: syncSt.Enabled, NeedsFDA: syncSt.NeedsFDA,
			SyncedCount: syncSt.SyncedCount, SkippedPart: syncSt.SkippedPart, LastSyncAtUnix: lastAt,
			LastErrMessage: syncSt.LastErrMessage, Paused: syncSt.Paused, ActiveProfile: syncSt.ActiveProfile,
		},
	}
}

// resolveWebSessionCWD 通过线程安全的 SQLite 会话存储解析会话工作目录，避免在同步 link.open 路径中重入 RT.CallUI 导致死锁。
func (a *app) resolveWebSessionCWD(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), webReadOnlyTimeout)
	defer cancel()
	sess, err := a.RT.Data.Store.Get(ctx, sid)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sess.CWD)
}

// isWebSessionReadOnly 遵循 fail-closed 原则判定目标会话是否只读：
// 优先通过线程安全的 SQLite 会话存储校验存在性、归档/子会话与 PlanMode，避免能力调用链路在 UI 线程同步等待 RPC 时重入 RT.CallUI 死锁；
// 无持久化存储时再回落 UI 线程检查，任意缺失、错误或调度失败均按只读拦截。
func (a *app) isWebSessionReadOnly(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), webReadOnlyTimeout)
	defer cancel()
	if a.RT.Data != nil && a.RT.Data.Store != nil {
		sess, err := a.RT.Data.Store.Get(ctx, sid)
		if err != nil || sess.Archived || sess.IsChild() || sess.IsSubsession() {
			return true
		}
		rec, cErr := a.RT.Data.Store.Context(ctx, sid)
		return cErr != nil || rec.PlanMode
	}
	readOnly := true
	ok := a.RT.CallUI(ctx, func() {
		if a.Views[sid] == nil || turnhost.IsSessionPlanMode(&a.App, sid) || a.isSessionReadOnlyOnUI(sid) {
			return
		}
		readOnly = false
	})
	if !ok {
		return true
	}
	return readOnly
}

func (a *app) isSessionReadOnlyOnUI(sessionID string) bool {
	return slices.ContainsFunc(a.Sessions, func(sum session.Summary) bool {
		return sum.ID == sessionID && (sum.Archived || sum.IsChild() || sum.IsSubsession())
	})
}

func (a *app) sendWebPreviewMessage(ctx context.Context, sessionID, text string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil || a.RT == nil || a.turns == nil {
		return deskweb.ErrSendReadOnly
	}
	if a.RT.Data != nil && a.RT.Data.Store != nil {
		if sess, err := a.RT.Data.Store.Get(ctx, sid); err == nil && (sess.Archived || sess.IsChild() || sess.IsSubsession()) {
			return deskweb.ErrSendReadOnly
		}
	}
	var sendErr error
	if !a.RT.CallUI(ctx, func() {
		v := a.Views[sid]
		if v == nil || turnhost.IsSessionPlanMode(&a.App, sid) || a.isSessionReadOnlyOnUI(sid) {
			sendErr = deskweb.ErrSendReadOnly
			return
		}
		a.turns.SendMessageToViewWithDelivery(v, false, text, nil, nil, commands.DeliveryDefault, false)
	}) {
		return uiDispatchErr(ctx)
	}
	return sendErr
}

func (a *app) writeWebClipboardImage(pngBytes []byte) error {
	if a == nil || len(pngBytes) == 0 {
		return nil
	}
	var writeImg func([]byte) error
	if a.RT != nil && a.RT.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), clipboardLookupTimeout)
		defer cancel()
		if !a.RT.CallUI(ctx, func() { writeImg = a.Host.WriteClipboardImage }) {
			return uiDispatchErr(ctx)
		}
	} else {
		writeImg = a.Host.WriteClipboardImage
	}
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	return writeImg(pngBytes)
}

func (a *app) callWebUISync(fn func()) {
	if fn == nil {
		return
	}
	if a != nil && a.RT != nil && a.RT.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(a.RT.LifeCtx, context.Background()), webReadOnlyTimeout)
		defer cancel()
		_ = a.RT.CallUI(ctx, fn)
		return
	}
	fn()
}

func (a *app) adoptDraftPanel(newSID string) {
	a.panelCtrl.AdoptDraft(newSID)
	turnhost.MigrateDraftBrowserSession(&a.App, a.panels.browserCtrl, a.webHost.Load(), "", newSID)
}

func (a *app) snapshotBrowserPanelContext(sessionID string) []turnctl.BrowserPanelTabSnapshot {
	if a == nil || !a.isPluginEnabled(webbrowser.PluginID) {
		return nil
	}
	src := turnhost.SnapshotBrowserTabsForContext(a.webHost.Load(), sessionID)
	out := make([]turnctl.BrowserPanelTabSnapshot, 0, len(src))
	for _, t := range src {
		out = append(out, turnctl.BrowserPanelTabSnapshot{
			TabID: t.TabID, Title: t.Title, URL: t.URL, LocalPath: t.LocalPath,
			Active: t.Active, Loading: t.Loading, ViewportLabel: t.ViewportLabel, AgentCount: t.AgentCount,
		})
	}
	return out
}

func (a *app) onBrowserTurnStarted(sid string) {
	if svc := a.webHost.Load(); svc != nil {
		poolSID, actor := svc.BrowserManager().ResolveActor(sid, "", "")
		svc.BrowserManager().ReleaseAgentLockForActor(sid, actor.ID, "turn_started")
		if a.RT != nil {
			a.RT.PostUI(func() { a.panels.browserCtrl.ClearUserDismissed(poolSID) })
		}
	}
}

func (a *app) onBrowserSessionDeleted(sid string) {
	if svc := a.webHost.Load(); svc != nil {
		svc.BrowserManager().OnSessionDeleted(sid)
		svc.RevokeLocalHTMLBySession(sid)
	}
	a.panels.browserCtrl.OnSessionDeleted(sid)
}

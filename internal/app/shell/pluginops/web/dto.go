// dto.go 负责桌面 WebView 领域模型与 pkg/pluginapi 脱敏契约之间的双向 DTO 转换，
// 以及 deskweb 哨兵错误到 capext 协议错误的统一映射。
package web

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime/capext"
)

// ToDeskWebLease 将能力层 WebLease 规范化转换为桌面桥接层租约值。
func ToDeskWebLease(l capext.WebLease) deskweb.Lease {
	norm := l.Normalized()
	return deskweb.Lease{PluginID: norm.PluginID, InstanceGen: norm.InstanceGen}
}

// MapWebHostErr 将 deskweb 哨兵错误映射为 capext 统一协议错误类型。
func MapWebHostErr(err error) error {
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

func toDeskViewport(vp pluginapi.BrowserViewportSpec) deskweb.ViewportSpec {
	return deskweb.ViewportSpec{
		Preset: deskweb.ViewportPreset(vp.Preset),
		Width:  vp.Width,
		Height: vp.Height,
		Zoom:   vp.Zoom,
	}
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
					Key:     c.Key,
					Label:   c.Label,
					Type:    string(c.Type),
					Value:   c.Value,
					Min:     c.Min,
					Max:     c.Max,
					Step:    c.Step,
					Options: opts,
				})
			}
			groups = append(groups, pluginapi.PreviewTweakGroup{ID: g.ID, Title: g.Title, Controls: ctrls})
		}
		tw = &pluginapi.PreviewTweakSchema{Groups: groups}
	}
	return pluginapi.PreviewArtifactView{
		SnapshotID:      snap.ID,
		SessionID:       snap.SessionID,
		Title:           cmp.Or(strings.TrimSpace(snap.Title), snap.ID),
		SourceKind:      string(snap.SourceKind),
		Height:          snap.Height,
		Checked:         snap.Checked,
		CheckedOK:       snap.CheckedOK,
		Published:       snap.Published,
		LastCheckErrors: slices.Clone(snap.LastCheckErrors),
		State:           bytes.Clone(snap.State),
		Tweak:           tw,
		StateVersion:    snap.StateVersion,
		DirtyForModel:   snap.DirtyForModel,
		UpdatedAtUnix:   max(int64(0), snap.UpdatedAt.Unix()),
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
				Key:     c.Key,
				Label:   c.Label,
				Type:    deskweb.TweakControlType(c.Type),
				Value:   c.Value,
				Min:     c.Min,
				Max:     c.Max,
				Step:    c.Step,
				Options: opts,
			})
		}
		groups = append(groups, deskweb.TweakGroup{ID: g.ID, Title: g.Title, Controls: ctrls})
	}
	return deskweb.TweakSchema{Groups: groups}
}

func toAPIPopupLoginView(src *deskweb.PopupLoginResult) *pluginapi.BrowserPopupLoginView {
	if src == nil {
		return nil
	}
	var completedAt int64
	if !src.CompletedAt.IsZero() {
		completedAt = max(int64(0), src.CompletedAt.Unix())
	}
	return &pluginapi.BrowserPopupLoginView{
		PopupURL:        src.PopupURL,
		OpenerURL:       src.OpenerURL,
		OpenerTitle:     src.OpenerTitle,
		Wall:            string(src.Wall),
		WallCleared:     src.WallCleared,
		CompletedAtUnix: completedAt,
	}
}

// ToAPIBrowserTab 将桌面引擎 TabInfo 与实时页面句柄转换为脱敏公共契约 BrowserTabView。
func ToAPIBrowserTab(info deskweb.TabInfo, h deskweb.BrowserPageHandle) pluginapi.BrowserTabView {
	tv := pluginapi.BrowserTabView{
		ID:             info.ID,
		SessionID:      info.SessionID,
		URL:            info.URL,
		Title:          info.Title,
		ActiveForUser:  info.ActiveForUser,
		ActiveForAgent: info.ActiveForBot,
		Loaded:         info.Loaded,
		Loading:        info.Loading,
		Creating:       info.Creating,
		Audible:        info.Audible,
		AudioMuted:     info.AudioMuted,
		Viewport: pluginapi.BrowserViewportSpec{
			Preset: string(info.Viewport.Preset),
			Width:  info.Viewport.Width,
			Height: info.Viewport.Height,
			Zoom:   info.Viewport.Zoom,
		},
		LastPopupLogin: toAPIPopupLoginView(info.LastPopupLogin),
	}
	if len(info.ActiveAgents) > 0 {
		tv.ActiveAgents = make([]pluginapi.BrowserAgentLeaseView, 0, len(info.ActiveAgents))
		for _, ag := range info.ActiveAgents {
			tv.ActiveAgents = append(tv.ActiveAgents, pluginapi.BrowserAgentLeaseView{
				AgentID:     ag.AgentID,
				AgentLabel:  ag.AgentLabel,
				ColorIndex:  ag.ColorIndex,
				Phase:       ag.Phase,
				ActionLabel: ag.ActionLabel,
				StepIndex:   ag.StepIndex,
				StepTotal:   ag.StepTotal,
			})
		}
	}
	if h != nil {
		tv.URL = cmp.Or(strings.TrimSpace(h.URL()), tv.URL)
		tv.Title = cmp.Or(strings.TrimSpace(h.Title()), tv.Title)
		tv.Loading = h.IsLoading()
		tv.CanGoBack = h.CanGoBack()
		tv.CanGoForward = h.CanGoForward()
		if cp, ok := h.(interface{ IsCrashed() bool }); ok && cp != nil {
			tv.IsCrashed = cp.IsCrashed()
		}
	}
	return tv
}

// ToAPIAgentLock 将桌面引擎 AgentLockState 转换为公共契约指针（未锁定时返回 nil）。
func ToAPIAgentLock(st deskweb.AgentLockState) *pluginapi.BrowserAgentLockView {
	if !st.Locked {
		return nil
	}
	return &pluginapi.BrowserAgentLockView{
		Locked:        true,
		Phase:         st.Phase,
		TabID:         st.TabID,
		AgentID:       st.AgentID,
		AgentLabel:    st.AgentLabel,
		ColorIndex:    st.ColorIndex,
		ActionLabel:   st.ActionLabel,
		StepIndex:     st.StepIndex,
		StepTotal:     st.StepTotal,
		ActiveCount:   st.ActiveCount,
		QueuedCount:   st.QueuedCount,
		Reason:        st.Reason,
		UpdatedAtUnix: max(int64(0), st.UpdatedAt.Unix()),
	}
}

func toAPIBrowserOpenResp(info deskweb.TabInfo, h deskweb.BrowserPageHandle, snap deskweb.PageSnapshot) pluginapi.WebBrowserOpenResponse {
	tv := ToAPIBrowserTab(info, h)
	if u := strings.TrimSpace(snap.URL); u != "" {
		tv.URL = u
	}
	if t := strings.TrimSpace(snap.Title); t != "" {
		tv.Title = t
	}
	elems := make([]pluginapi.BrowserElementView, 0, len(snap.Elements))
	for _, e := range snap.Elements {
		elems = append(elems, pluginapi.BrowserElementView{
			Index:    e.Index,
			Ref:      e.Ref,
			Tag:      e.Tag,
			Role:     e.Role,
			Type:     e.Type,
			Text:     e.Text,
			Selector: e.Selector,
			Href:     e.Href,
			Disabled: e.Disabled,
		})
	}
	var wall *pluginapi.BrowserWallInfo
	if w := deskweb.DetectWall(snap.WallSignals); w.Wall != deskweb.WallNone {
		wall = &pluginapi.BrowserWallInfo{
			Kind:     string(w.Wall),
			Provider: w.Provider,
			Reason:   w.Reason,
			Hint:     w.Hint,
		}
	}
	return pluginapi.WebBrowserOpenResponse{
		Tab:              tv,
		Text:             snap.Text,
		TotalChars:       snap.TotalChars,
		Offset:           snap.Offset,
		NextOffset:       snap.NextOffset,
		FallbackFullPage: snap.FallbackFullPage,
		ViewportWidth:    snap.ViewportWidth,
		ViewportHeight:   snap.ViewportHeight,
		Elements:         elems,
		Dialogs:          toAPIDialogs(snap.Dialogs),
		Wall:             wall,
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
		Action:     r.Action,
		Ref:        r.Ref,
		Selector:   r.Selector,
		Text:       r.Text,
		X:          r.X,
		Y:          r.Y,
		ToX:        r.ToX,
		ToY:        r.ToY,
		ToRef:      r.ToRef,
		ToSelector: r.ToSelector,
		DX:         r.DX,
		DY:         r.DY,
		Key:        r.Key,
		Script:     r.Script,
		WaitMs:     r.WaitMs,
		TimeoutMs:  r.TimeoutMs,
		State:      r.State,
		Label:      r.Label,
	}
}

func buildActFailResp(
	info deskweb.TabInfo,
	h deskweb.BrowserPageHandle,
	action string,
	out deskweb.ActOutcome,
	completed, total int,
	dialogs []deskweb.DialogRecord,
) pluginapi.WebBrowserActResponse {
	return pluginapi.WebBrowserActResponse{
		TabID:            info.ID,
		URL:              cmp.Or(h.URL(), info.URL),
		Title:            cmp.Or(h.Title(), info.Title),
		Action:           action,
		OK:               false,
		Message:          out.Message,
		TargetText:       out.TargetText,
		Occluded:         out.Occluded,
		OccludedBy:       out.OccludedBy,
		OccludedSelector: out.OccludedSelector,
		CompletedSteps:   completed,
		TotalSteps:       total,
		Dialogs:          toAPIDialogs(dialogs),
	}
}

func toAPIBrowserSettings(
	st deskweb.BrowserSettings,
	syncSt deskweb.ChromeSyncStatus,
	profiles []deskweb.ChromeProfileInfo,
) pluginapi.BrowserSettingsView {
	profs := make([]pluginapi.BrowserChromeProfileView, 0, len(profiles))
	for _, p := range profiles {
		profs = append(profs, pluginapi.BrowserChromeProfileView{
			Dir:         p.Dir,
			DisplayName: p.DisplayName,
			Active:      p.Active,
			HasCookies:  p.CookiesPath != "",
		})
	}
	var lastAt int64
	if !syncSt.LastSyncAt.IsZero() {
		lastAt = max(int64(0), syncSt.LastSyncAt.Unix())
	}
	return pluginapi.BrowserSettingsView{
		DefaultOpenLinks:    st.DefaultOpenLinks,
		DefaultZoom:         st.DefaultZoom,
		SearchEngine:        st.SearchEngine,
		CustomSearchURL:     st.CustomSearchURL,
		ChromeCookieSync:    st.ChromeCookieSync,
		ChromeSyncConfirmed: st.ChromeSyncConfirmed,
		ChromeProfile:       st.ChromeProfile,
		ChromeProfiles:      profs,
		ChromeSyncStatus: &pluginapi.BrowserChromeSyncStatusView{
			Supported:      syncSt.Supported,
			Enabled:        syncSt.Enabled,
			NeedsFDA:       syncSt.NeedsFDA,
			SyncedCount:    syncSt.SyncedCount,
			SkippedPart:    syncSt.SkippedPart,
			LastSyncAtUnix: lastAt,
			LastErrMessage: syncSt.LastErrMessage,
			Paused:         syncSt.Paused,
			ActiveProfile:  syncSt.ActiveProfile,
		},
	}
}

// gallery_actions.go 实现 media_gallery.action 动作处理逻辑：
// 支持 select（谱系跳转）、attach（附加输入框）、copy（复制图片）、annotate（标注与批注回调登记）、
// record_annotation（批注衍生节点与 FromMedia 边持久化）、open_session（跳转来源会话）、
// download（下载合法性校验）、stop_session（经 sessions.write/stop 停止会话生成）与 open_in_tab（新标签预览）。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (s *imageService) handleGalleryAction(
	ctx context.Context,
	req pluginapi.MediaGalleryActionRequest,
	host *pluginsdk.Host,
) (pluginapi.MediaGalleryActionResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.MediaGalleryActionResponse{}, err
	}

	locale := s.currentLocale(host)
	txt := textsForLocale(locale)
	targetHost := s.resolveHost(host)

	records := s.store.ListTopLevelRecords()
	idx := IndexRecords(records)

	switch strings.TrimSpace(req.ActionID) {
	case galleryActionSelect:
		targetQuery := firstNonEmpty(req.Params["targetItemId"], req.Params["selectItemId"], req.ItemID)
		mediaKey, entry, ok := findGalleryEntry(idx, targetQuery)
		if !ok {
			return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "target gallery item not found")
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:           true,
			SelectItemID: galleryItemID(entry.Record, mediaKey),
		}, nil

	case galleryActionAttach:
		_, mediaRef, err := requireGalleryMediaRef(idx, req.ItemID)
		if err != nil {
			return pluginapi.MediaGalleryActionResponse{}, err
		}
		attachRefs := []string{mediaRef}
		if extra := strings.TrimSpace(req.Params["extraMediaRef"]); extra != "" && extra != mediaRef {
			if !pluginapi.IsSafeMediaRef(extra) {
				return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid extraMediaRef")
			}
			if strings.EqualFold(strings.TrimSpace(req.Params["mode"]), "edit") {
				// 画廊改图携带涂鸦副本时以涂鸦图替换原图，避免双图叠加。
				attachRefs = []string{extra}
			} else {
				attachRefs = append(attachRefs, extra)
			}
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:              true,
			Message:         txt.msgAttached,
			AttachMediaRefs: attachRefs,
			DraftText:       buildAttachDraftText(req.Params),
		}, nil

	case galleryActionCopy:
		_, mediaRef, err := requireGalleryMediaRef(idx, req.ItemID)
		if err != nil {
			return pluginapi.MediaGalleryActionResponse{}, err
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:           true,
			Message:      txt.msgCopied,
			CopyMediaRef: mediaRef,
		}, nil

	case galleryActionAnnotate:
		// 宿主灯箱批注保存后可复用 annotate 动作并附带派生 mediaRef；此时直接登记衍生节点并写入谱系边。
		if firstNonEmpty(req.Params["mediaRef"], req.Params["annotatedMediaRef"], req.Params["uri"]) != "" {
			return s.handleRecordAnnotationAction(ctx, targetHost, idx, req, txt)
		}
		_, mediaRef, err := requireGalleryMediaRef(idx, req.ItemID)
		if err != nil {
			return pluginapi.MediaGalleryActionResponse{}, err
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:               true,
			Message:          txt.msgAnnotateReady,
			AnnotateMediaRef: mediaRef,
		}, nil

	case galleryActionRecordAnnotation:
		return s.handleRecordAnnotationAction(ctx, targetHost, idx, req, txt)

	case galleryActionOpenSession:
		_, entry, ok := findGalleryEntry(idx, req.ItemID)
		if !ok {
			return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "gallery item not found")
		}
		sid := resolveOpenSessionID(entry, idx)
		if sid == "" {
			return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "gallery item has no associated session")
		}
		target := entry
		if !target.IsDrawn() {
			if drawn, found := DrawingFor(target, idx); found {
				target = drawn
			} else if from := strings.TrimSpace(target.Record.FromMedia); from != "" {
				if _, parent, okParent := findGalleryEntry(idx, from); okParent && parent.IsDrawn() {
					target = parent
				}
			}
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:            true,
			OpenSessionID: sid,
			SelectItemID:  galleryItemID(target.Record, normalizeMediaName(target.Record.MediaPath)),
		}, nil

	case galleryActionDownload:
		entry, mediaRef, err := requireGalleryMediaRef(idx, req.ItemID)
		if err != nil {
			return pluginapi.MediaGalleryActionResponse{}, err
		}
		if !pluginapi.IsSafeMediaRef(mediaRef) {
			return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "gallery item has unsafe media reference")
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:           true,
			Message:      txt.msgDownloadReady,
			SelectItemID: galleryItemID(entry.Record, normalizeMediaName(entry.Record.MediaPath)),
		}, nil

	case galleryActionStopSession:
		return s.handleStopSessionAction(ctx, targetHost, idx, req, txt)

	case galleryActionOpenInTab:
		return s.handleOpenInTabAction(ctx, targetHost, idx, req)

	default:
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("unsupported media_gallery action %q", req.ActionID),
		)
	}
}

func (s *imageService) handleStopSessionAction(
	ctx context.Context,
	host *pluginsdk.Host,
	idx GalleryIndex,
	req pluginapi.MediaGalleryActionRequest,
	txt imageTexts,
) (pluginapi.MediaGalleryActionResponse, error) {
	sid := sanitizeOpaqueRef(req.Params["sessionId"])
	if sid == "" && strings.TrimSpace(req.ItemID) != "" {
		if _, entry, ok := findGalleryEntry(idx, req.ItemID); ok {
			sid = resolveOpenSessionID(entry, idx)
		}
	}
	if sid == "" {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "stop_session requires non-empty sessionId")
	}
	if host == nil {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	payload, err := json.Marshal(map[string]string{"sessionId": sid})
	if err != nil {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode stop_session payload failed")
	}
	if _, err := host.Capability(ctx, pluginapi.CapSessionsWrite, "stop", "", sid, payload); err != nil {
		return pluginapi.MediaGalleryActionResponse{}, err
	}
	return pluginapi.MediaGalleryActionResponse{
		OK:      true,
		Message: txt.msgSessionStopped,
	}, nil
}

func (s *imageService) handleOpenInTabAction(
	ctx context.Context,
	host *pluginsdk.Host,
	idx GalleryIndex,
	req pluginapi.MediaGalleryActionRequest,
) (pluginapi.MediaGalleryActionResponse, error) {
	entry, mediaRef, err := requireGalleryMediaRef(idx, req.ItemID)
	if err != nil {
		return pluginapi.MediaGalleryActionResponse{}, err
	}
	tok := strings.TrimSpace(req.Params["gestureToken"])
	// HostActionOpenPanel 属于敏感导航动作，缺失真实手势令牌时必须拒绝，绝不伪造令牌。
	if tok == "" {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "open_in_tab requires non-empty gestureToken")
	}
	if host == nil {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	payload := map[string]any{"path": mediaRef}
	if sid := firstNonEmpty(sanitizeOpaqueRef(req.Params["sessionId"]), resolveOpenSessionID(entry, idx)); sid != "" {
		payload["sessionId"] = sid
	}
	if err := host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      payload,
		GestureToken: tok,
	}); err != nil {
		return pluginapi.MediaGalleryActionResponse{}, err
	}
	return pluginapi.MediaGalleryActionResponse{
		OK:           true,
		SelectItemID: galleryItemID(entry.Record, normalizeMediaName(entry.Record.MediaPath)),
	}, nil
}

func (s *imageService) handleRecordAnnotationAction(
	ctx context.Context,
	host *pluginsdk.Host,
	idx GalleryIndex,
	req pluginapi.MediaGalleryActionRequest,
	txt imageTexts,
) (pluginapi.MediaGalleryActionResponse, error) {
	sourceKey, sourceEntry, ok := findGalleryEntry(idx, req.ItemID)
	if !ok {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "source gallery item not found")
	}

	annotatedRef := firstNonEmpty(req.Params["mediaRef"], req.Params["annotatedMediaRef"], req.Params["uri"])
	if !pluginapi.IsSafeMediaRef(annotatedRef) {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "record_annotation requires valid media:// mediaRef")
	}
	annotatedKey := normalizeMediaName(annotatedRef)
	if annotatedKey == "" || mediaKeysEquivalent(annotatedKey, sourceKey) {
		return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "annotated mediaRef must differ from source image")
	}

	w := parseNonNegInt(req.Params["width"])
	h := parseNonNegInt(req.Params["height"])
	mt := strings.TrimSpace(firstNonEmpty(req.Params["mime"], req.Params["mimeType"]))

	if (w <= 0 || h <= 0 || mt == "") && host != nil {
		if obj, readErr := host.Media().Read(ctx, annotatedRef); readErr == nil && strings.TrimSpace(obj.DataBase64) != "" {
			raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(obj.DataBase64))
			if decErr != nil {
				return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "annotated media has invalid base64 payload")
			}
			valMT, _, valW, valH, valErr := ValidateImageBytes(raw)
			if valErr != nil {
				return pluginapi.MediaGalleryActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "annotated media failed image validation: "+valErr.Error())
			}
			mt = valMT
			w = valW
			h = valH
		} else if readErr != nil {
			var perr *pluginapi.Error
			if !errors.As(readErr, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeUnsupported && perr.Code != pluginapi.CodePermissionDenied) {
				return pluginapi.MediaGalleryActionResponse{}, readErr
			}
		}
	}
	if mt == "" {
		mt = mimeFromMediaRef(annotatedRef)
	}
	if mt == "" {
		mt = "image/png"
	}

	sid := firstNonEmpty(req.Params["sessionId"], sourceEntry.Record.SessionID)
	askText := truncateRunes(strings.TrimSpace(req.Params["askText"]), maxAskRunes)

	givenRec := Record{
		Kind:         RecordKindGiven,
		SessionID:    sid,
		SessionTitle: sourceEntry.Record.SessionTitle,
		MediaPath:    annotatedRef,
		MediaType:    mt,
		Width:        w,
		Height:       h,
		FromMedia:    sourceKey,
		AskText:      askText,
		CreatedAt:    time.Now(),
	}
	saved, _, err := s.store.EnsureGivenAndSave(ctx, host, givenRec)
	if err != nil {
		return pluginapi.MediaGalleryActionResponse{}, err
	}
	selectID := galleryItemID(saved, normalizeMediaName(saved.MediaPath))
	s.publishSurfaceEvent(ctx, host, eventMediaGalleryUpdated, map[string]any{
		"sessionId": sid,
		"itemId":    selectID,
	}, pluginapi.UISlotPage)
	resp := pluginapi.MediaGalleryActionResponse{
		OK:           true,
		Message:      txt.msgAnnotationSaved,
		Refresh:      true,
		SelectItemID: selectID,
	}
	if strings.EqualFold(strings.TrimSpace(req.Params["attachToSession"]), "true") {
		resp.AttachMediaRefs = []string{annotatedRef}
		resp.OpenSessionID = sanitizeOpaqueRef(sid)
	}
	return resp, nil
}

func requireGalleryMediaRef(idx GalleryIndex, itemID string) (GalleryEntry, string, error) {
	_, entry, ok := findGalleryEntry(idx, itemID)
	if !ok {
		return GalleryEntry{}, "", pluginapi.NewError(pluginapi.CodeNotFound, "gallery item not found")
	}
	mediaRef := RecordMediaRef(entry.Record)
	if mediaRef == "" {
		return GalleryEntry{}, "", pluginapi.NewError(pluginapi.CodeNotFound, "gallery item has no valid media reference")
	}
	return entry, mediaRef, nil
}

func buildAttachDraftText(params map[string]string) string {
	// 严禁在用户未输入文字时伪造默认改图文案，防止普通附加或仅涂鸦被误判为直发指令。
	if custom := strings.TrimSpace(firstNonEmpty(params["draftText"], params["instruction"])); custom != "" {
		return sanitizeMultiLine(custom, pluginapi.MaxViewTextBytes)
	}
	return ""
}

func parseNonNegInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

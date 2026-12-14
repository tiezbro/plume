// card_model.go 实现 V18 生图工具卡的状态模型、InitialContext 与 Subscribe 事件严格解析、
// 安全 media:// 引用校验及实体身份隔离辅助。
package image

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

const (
	cardCanvasHeight      float32 = 240
	cardEstimateCeiling   float64 = 0.96
	cardFlashDelayMs      float64 = 180
	cardFlashDurMs        float64 = 1600
	cardRevealDurMs       float64 = 650
	cardFadeDurMs         float64 = 300
	cardBitmapLoadTimeout         = 8 * time.Second

	cardErrorHintBilling = "check-billing"
	cardErrorHintKey     = "check-key"
	cardErrorHintBlocked = "blocked"

	cardActionAttach           = "attach"
	cardActionCopy             = "copy"
	cardActionRecordAnnotation = "record_annotation"
	cardActionDownload         = "download"
	cardActionOpenInTab        = "open_in_tab"

	cardLBMinScale float32 = 0.25
	cardLBMaxScale float32 = 5.0
)

type cardPhase uint8

const (
	cardPhaseGenerating cardPhase = iota
	cardPhaseCompleted
	cardPhaseError
)

type cardRetryInfo struct {
	Attempt int    `json:"attempt"`
	DelayMs int64  `json:"delayMs"`
	Reason  string `json:"reason,omitempty"`
}

type cardErrorInfo struct {
	Hint         string `json:"hint,omitempty"`
	Summary      string `json:"summary"`
	Detail       string `json:"detail,omitempty"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
}

type cardProgressPayload struct {
	Stage       string         `json:"stage"`
	Model       string         `json:"model,omitempty"`
	ModelName   string         `json:"modelName,omitempty"`
	AspectRatio string         `json:"aspectRatio,omitempty"`
	Quality     string         `json:"quality,omitempty"`
	Count       int            `json:"count"`
	Edit        bool           `json:"edit,omitempty"`
	StartedAt   int64          `json:"startedAt,omitempty"`
	ShapeHint   float64        `json:"shapeHint,omitempty"`
	Retry       *cardRetryInfo `json:"retry,omitempty"`
	Prompt      string         `json:"prompt,omitempty"`
}

type cardRecordWire struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	SessionID   string `json:"sessionId"`
	ToolCallID  string `json:"toolCallId,omitempty"`
	Prompt      string `json:"prompt"`
	Model       string `json:"model"`
	ModelName   string `json:"modelName,omitempty"`
	AspectRatio string `json:"aspectRatio,omitempty"`
	MediaPath   string `json:"mediaPath"`
	MediaType   string `json:"mediaType"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
}

type cardDetailsWire struct {
	Title          string                       `json:"title,omitempty"`
	Prompt         string                       `json:"prompt,omitempty"`
	Model          string                       `json:"model,omitempty"`
	ModelName      string                       `json:"modelName,omitempty"`
	AspectRatio    string                       `json:"aspectRatio,omitempty"`
	Quality        string                       `json:"quality,omitempty"`
	Count          int                          `json:"count,omitempty"`
	RequestedCount int                          `json:"requestedCount,omitempty"`
	Edit           bool                         `json:"edit,omitempty"`
	ShapeHint      float64                      `json:"shapeHint,omitempty"`
	MediaRefs      []string                     `json:"mediaRefs,omitempty"`
	Paths          []string                     `json:"paths,omitempty"`
	Records        []cardRecordWire             `json:"records,omitempty"`
	Items          []pluginapi.MediaGalleryItem `json:"items,omitempty"`
	Status         string                       `json:"status,omitempty"`
	Error          string                       `json:"error,omitempty"`
	ErrorText      string                       `json:"errorText,omitempty"`
	ErrorInfo      *cardErrorInfo               `json:"errorInfo,omitempty"`
	MediaGallery   *cardDetailsWire             `json:"mediaGallery,omitempty"`
	Gallery        *cardDetailsWire             `json:"gallery,omitempty"`
}

type cardContextWire struct {
	SurfaceID  string          `json:"surfaceId,omitempty"`
	PaneID     string          `json:"paneId,omitempty"`
	SessionID  string          `json:"sessionId,omitempty"`
	CallID     string          `json:"callId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Status     string          `json:"status,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	Result     string          `json:"result,omitempty"`
	Partial    string          `json:"partial,omitempty"`
	LiveOutput string          `json:"liveOutput,omitempty"`
	Pending    *bool           `json:"pending,omitempty"`
	Done       *bool           `json:"done,omitempty"`
	IsError    *bool           `json:"isError,omitempty"`
	StartedAt  int64           `json:"startedAt,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
}

type cardSubscribeWire struct {
	cardContextWire
	Stage            string               `json:"stage,omitempty"`
	Retry            *cardRetryInfo       `json:"retry,omitempty"`
	Progress         *cardProgressPayload `json:"progress,omitempty"`
	Model            string               `json:"model,omitempty"`
	ModelName        string               `json:"modelName,omitempty"`
	AspectRatio      string               `json:"aspectRatio,omitempty"`
	Quality          string               `json:"quality,omitempty"`
	Count            int                  `json:"count,omitempty"`
	Edit             bool                 `json:"edit,omitempty"`
	ShapeHint        float64              `json:"shapeHint,omitempty"`
	Flash            bool                 `json:"flash,omitempty"`
	Locate           bool                 `json:"locate,omitempty"`
	FlashCallID      string               `json:"flashCallId,omitempty"`
	FlashMedia       string               `json:"flashMedia,omitempty"`
	SessionDeleted   bool                 `json:"sessionDeleted,omitempty"`
	DeletedSessionID string               `json:"deletedSessionId,omitempty"`
	Invalidated      bool                 `json:"invalidated,omitempty"`
}

type cardShot struct {
	ID          string
	SessionID   string
	ToolCallID  string
	Prompt      string
	Model       string
	AspectRatio string
	MediaRef    string
	MIME        string
	Width       int
	Height      int
	ValidMedia  bool
}

type cardRunningInfo struct {
	Ratio     float32
	Count     int
	Model     string
	Quality   string
	Edit      bool
	Retrying  bool
	StartedAt time.Time
}

type cardState struct {
	rev            uint64
	callID         string
	sessionID      string
	paneID         string
	status         string
	summary        string
	result         string
	partial        string
	liveOutput     string
	inputRaw       json.RawMessage
	done           bool
	isError        bool
	sessionDeleted bool
	mountedAt      time.Time
	startedAt      time.Time

	model          string
	modelName      string
	prompt         string
	aspectRatio    string
	quality        string
	requestedCount int
	errorText      string
	errorInfo      *cardErrorInfo
	liveOverride   *cardProgressPayload
	shots          []cardShot
}

func (st cardState) phase() cardPhase {
	if st.sessionDeleted {
		return cardPhaseError
	}
	if !st.done {
		return cardPhaseGenerating
	}
	if st.isError || len(st.shots) == 0 {
		return cardPhaseError
	}
	return cardPhaseCompleted
}

func (st cardState) displayModel() string {
	return cardFirstNonEmpty(st.modelName, st.model)
}

func (st cardState) matchesFlash(callID, mediaRef string) bool {
	if callID != "" && st.callID != "" && callID == st.callID {
		return true
	}
	if mediaRef != "" {
		for _, sh := range st.shots {
			if sh.MediaRef == mediaRef {
				return true
			}
		}
	}
	return false
}

func cardParseInitialState(raw json.RawMessage, fallbackSID, fallbackPane, fallbackCallID string, mountedAt time.Time) cardState {
	st := cardState{
		sessionID: strings.TrimSpace(fallbackSID),
		paneID:    strings.TrimSpace(fallbackPane),
		callID:    strings.TrimSpace(fallbackCallID),
		mountedAt: mountedAt,
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st
	}

	var env cardContextWire
	if json.Unmarshal(trimmed, &env) != nil {
		return st
	}
	st.callID = cardFirstNonEmpty(env.CallID, st.callID)
	st.sessionID = cardFirstNonEmpty(env.SessionID, st.sessionID)
	st.paneID = cardFirstNonEmpty(env.PaneID, st.paneID)
	st.status = strings.TrimSpace(env.Status)
	st.summary = strings.TrimSpace(env.Summary)
	st.result = strings.TrimSpace(env.Result)
	st.partial = env.Partial
	st.liveOutput = env.LiveOutput
	if len(bytes.TrimSpace(env.Input)) > 0 {
		st.inputRaw = bytes.Clone(bytes.TrimSpace(env.Input))
	}
	if env.StartedAt > 0 {
		st.startedAt = time.UnixMilli(env.StartedAt)
	}
	if env.Done != nil {
		st.done = *env.Done
	}
	if env.IsError != nil {
		st.isError = *env.IsError
	}
	if !st.done && strings.EqualFold(st.status, "completed") {
		st.done = true
	}
	if strings.EqualFold(st.status, "error") || strings.EqualFold(st.status, "denied") {
		st.isError = true
		st.done = true
	}

	if det, ok := cardDecodeDetails(env.Details); ok {
		cardApplyDetails(&st, det)
	} else if det, ok := cardDecodeDetails(trimmed); ok && cardDetailsHasContent(det) {
		cardApplyDetails(&st, det)
	}
	return st
}

// cardApplySubscribeEvent 按表面、调用与会话实体身份校验订阅事件，返回更新后的不可变快照与是否触发定位闪烁。
func cardApplySubscribeEvent(
	cur cardState,
	surfaceID, topic string,
	payload json.RawMessage,
	now time.Time,
) (next cardState, changed bool, flashTriggered bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return cur, false, false
	}

	var ev cardSubscribeWire
	if json.Unmarshal(trimmed, &ev) != nil {
		return cur, false, false
	}

	normTopic := strings.ToLower(strings.TrimSpace(topic))
	if normTopic == "session.deleted" || ev.SessionDeleted || ev.Invalidated {
		targetSID := cardFirstNonEmpty(ev.DeletedSessionID, ev.SessionID)
		if cardMatchesSession(cur, targetSID) {
			next = cur
			next.rev++
			next.sessionDeleted = true
			next.done = true
			next.isError = true
			next.shots = nil
			return next, true, false
		}
		return cur, false, false
	}

	if normTopic == "image.locate" || normTopic == "card.flash" || ev.Flash || ev.Locate {
		targetCall := cardFirstNonEmpty(ev.FlashCallID, ev.CallID)
		targetMedia := cardFirstNonEmpty(ev.FlashMedia)
		if (targetCall == "" && targetMedia == "") || cur.matchesFlash(targetCall, targetMedia) {
			return cur, false, true
		}
		return cur, false, false
	}

	switch normTopic {
	case "", "card.updated", "tool.progress", "tool_card.updated", "media_gallery.updated", "image.updated":
	default:
		return cur, false, false
	}

	if incSurf := strings.TrimSpace(ev.SurfaceID); incSurf != "" && surfaceID != "" && incSurf != strings.TrimSpace(surfaceID) {
		return cur, false, false
	}
	if incCall := strings.TrimSpace(ev.CallID); incCall != "" && cur.callID != "" && incCall != cur.callID {
		return cur, false, false
	}
	if incSID := strings.TrimSpace(ev.SessionID); incSID != "" && cur.sessionID != "" && incSID != cur.sessionID {
		return cur, false, false
	}

	next = cur
	next.rev++
	next.callID = cardFirstNonEmpty(ev.CallID, next.callID)
	next.sessionID = cardFirstNonEmpty(ev.SessionID, next.sessionID)
	next.paneID = cardFirstNonEmpty(ev.PaneID, next.paneID)
	if st := strings.TrimSpace(ev.Status); st != "" {
		next.status = st
	}
	if sum := strings.TrimSpace(ev.Summary); sum != "" {
		next.summary = sum
	}
	if res := strings.TrimSpace(ev.Result); res != "" {
		next.result = res
	}
	if ev.Partial != "" {
		next.partial = ev.Partial
	}
	if ev.LiveOutput != "" {
		next.liveOutput = ev.LiveOutput
	}
	if len(bytes.TrimSpace(ev.Input)) > 0 {
		next.inputRaw = bytes.Clone(bytes.TrimSpace(ev.Input))
	}
	if ev.StartedAt > 0 {
		next.startedAt = time.UnixMilli(ev.StartedAt)
	}
	if ev.Done != nil {
		next.done = *ev.Done
	}
	if ev.IsError != nil {
		next.isError = *ev.IsError
	}

	if ev.Progress != nil {
		cp := *ev.Progress
		next.liveOverride = &cp
	} else if ev.Stage != "" || ev.Retry != nil {
		next.liveOverride = &cardProgressPayload{
			Stage:       ev.Stage,
			Model:       ev.Model,
			ModelName:   ev.ModelName,
			AspectRatio: ev.AspectRatio,
			Quality:     ev.Quality,
			Count:       ev.Count,
			Edit:        ev.Edit,
			StartedAt:   ev.StartedAt,
			ShapeHint:   ev.ShapeHint,
			Retry:       ev.Retry,
		}
	}

	if det, ok := cardDecodeDetails(ev.Details); ok {
		cardApplyDetails(&next, det)
	} else if det, ok := cardDecodeDetails(trimmed); ok && cardDetailsHasContent(det) {
		cardApplyDetails(&next, det)
	}

	if strings.EqualFold(next.status, "completed") || len(next.shots) > 0 {
		if ev.Done == nil && (ev.Pending == nil || !*ev.Pending) {
			next.done = true
		}
	}
	if strings.EqualFold(next.status, "error") || strings.EqualFold(next.status, "denied") || next.errorInfo != nil {
		if ev.IsError == nil {
			next.isError = true
		}
		if ev.Done == nil {
			next.done = true
		}
	}
	if next.mountedAt.IsZero() {
		next.mountedAt = now
	}
	return next, true, false
}

func cardMatchesSession(st cardState, targetSID string) bool {
	if targetSID == "" {
		return true
	}
	if st.sessionID == targetSID {
		return true
	}
	for _, sh := range st.shots {
		if sh.SessionID == targetSID {
			return true
		}
	}
	return false
}

func cardDecodeDetails(raw json.RawMessage) (cardDetailsWire, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		return cardDetailsWire{}, false
	}
	var det cardDetailsWire
	if json.Unmarshal(trimmed, &det) != nil {
		return cardDetailsWire{}, false
	}
	if det.MediaGallery != nil {
		det = *det.MediaGallery
	} else if det.Gallery != nil {
		det = *det.Gallery
	}
	return det, true
}

func cardDetailsHasContent(det cardDetailsWire) bool {
	return len(det.Records) > 0 ||
		len(det.Items) > 0 ||
		len(det.MediaRefs) > 0 ||
		len(det.Paths) > 0 ||
		det.ErrorInfo != nil ||
		strings.TrimSpace(det.Error) != "" ||
		strings.TrimSpace(det.ErrorText) != "" ||
		strings.TrimSpace(det.Model) != "" ||
		strings.TrimSpace(det.ModelName) != ""
}

func cardApplyDetails(st *cardState, det cardDetailsWire) {
	st.model = cardFirstNonEmpty(det.Model, st.model)
	st.modelName = cardFirstNonEmpty(det.ModelName, st.modelName)
	st.prompt = cardFirstNonEmpty(det.Prompt, st.prompt)
	st.aspectRatio = cardFirstNonEmpty(det.AspectRatio, st.aspectRatio)
	st.quality = cardFirstNonEmpty(det.Quality, st.quality)
	if det.RequestedCount > 0 {
		st.requestedCount = det.RequestedCount
	}
	if errMsg := cardFirstNonEmpty(det.Error, det.ErrorText); errMsg != "" {
		st.errorText = errMsg
	}
	if det.ErrorInfo != nil {
		cp := *det.ErrorInfo
		st.errorInfo = &cp
	}
	if shots := cardExtractShots(st, det); len(shots) > 0 {
		st.shots = shots
	}
}

func cardExtractShots(st *cardState, det cardDetailsWire) []cardShot {
	if len(det.Records) > 0 {
		out := make([]cardShot, 0, len(det.Records))
		for i, rec := range det.Records {
			var item pluginapi.MediaGalleryItem
			if i < len(det.Items) {
				item = det.Items[i]
			}
			mediaRef := strings.TrimSpace(cardFirstNonEmpty(rec.MediaPath, item.MediaRef, item.ThumbRef))
			out = append(out, cardShot{
				ID:          cardFirstNonEmpty(rec.ID, item.ID, fmt.Sprintf("%s-%d", cardFirstNonEmpty(st.callID, "img"), i)),
				SessionID:   cardFirstNonEmpty(rec.SessionID, item.SessionID, st.sessionID),
				ToolCallID:  cardFirstNonEmpty(rec.ToolCallID, st.callID),
				Prompt:      cardFirstNonEmpty(rec.Prompt, item.Prompt, st.prompt),
				Model:       cardFirstNonEmpty(rec.ModelName, rec.Model, item.Model, st.displayModel()),
				AspectRatio: cardFirstNonEmpty(rec.AspectRatio, item.AspectRatio, st.aspectRatio),
				MediaRef:    mediaRef,
				MIME:        cardFirstNonEmpty(rec.MediaType, item.MIME),
				Width:       max(0, max(rec.Width, item.Width)),
				Height:      max(0, max(rec.Height, item.Height)),
				ValidMedia:  pluginapi.IsSafeMediaRef(mediaRef),
			})
		}
		return out
	}
	if len(det.Items) > 0 {
		out := make([]cardShot, 0, len(det.Items))
		for i, item := range det.Items {
			mediaRef := strings.TrimSpace(cardFirstNonEmpty(item.MediaRef, item.ThumbRef))
			out = append(out, cardShot{
				ID:          cardFirstNonEmpty(item.ID, fmt.Sprintf("%s-%d", cardFirstNonEmpty(st.callID, "img"), i)),
				SessionID:   cardFirstNonEmpty(item.SessionID, st.sessionID),
				ToolCallID:  st.callID,
				Prompt:      cardFirstNonEmpty(item.Prompt, item.Title, st.prompt),
				Model:       cardFirstNonEmpty(item.Model, st.displayModel()),
				AspectRatio: cardFirstNonEmpty(item.AspectRatio, st.aspectRatio),
				MediaRef:    mediaRef,
				MIME:        strings.TrimSpace(item.MIME),
				Width:       max(0, item.Width),
				Height:      max(0, item.Height),
				ValidMedia:  pluginapi.IsSafeMediaRef(mediaRef),
			})
		}
		return out
	}
	refs := det.MediaRefs
	if len(refs) == 0 {
		refs = det.Paths
	}
	if len(refs) == 0 {
		return nil
	}
	out := make([]cardShot, 0, len(refs))
	for i, rawRef := range refs {
		mediaRef := strings.TrimSpace(rawRef)
		out = append(out, cardShot{
			ID:          fmt.Sprintf("%s-%d", cardFirstNonEmpty(st.callID, "img"), i),
			SessionID:   st.sessionID,
			ToolCallID:  st.callID,
			Prompt:      st.prompt,
			Model:       st.displayModel(),
			AspectRatio: st.aspectRatio,
			MediaRef:    mediaRef,
			ValidMedia:  pluginapi.IsSafeMediaRef(mediaRef),
		})
	}
	return out
}

func cardLastProgressPayload(raw string) (cardProgressPayload, bool) {
	if strings.TrimSpace(raw) == "" {
		return cardProgressPayload{}, false
	}
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var p cardProgressPayload
		if json.Unmarshal([]byte(line), &p) == nil && (p.Stage != "" || p.Count > 0 || p.Model != "" || p.StartedAt > 0 || p.Retry != nil) {
			return p, true
		}
	}
	return cardProgressPayload{}, false
}

func cardShotTitle(sh cardShot) string {
	if t := strings.TrimSpace(sh.Prompt); t != "" {
		return t
	}
	ref := strings.TrimPrefix(strings.TrimSpace(sh.MediaRef), "media://")
	if base := path.Base(ref); base != "" && base != "." && base != "/" {
		return base
	}
	return sh.ID
}

func cardFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func cardLiveMessages(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return locales.In("")
}

func cardPeekMessages(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(ui.Untrack(c.Locale))
	}
	return locales.In("")
}

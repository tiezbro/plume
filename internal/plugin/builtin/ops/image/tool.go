// tool.go 实现 image_generate 纯契约工具处理器：
// 串联参考图解析、流式 ToolProgress、model.image 调用、按需 media.rw 宽高校验、
// KV 谱系落盘、结构化错误分类与开始页 StartPaneItem 同步发布。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type imageGenerateArgs struct {
	Prompt      string   `json:"prompt"`
	Images      []string `json:"images"`
	References  []string `json:"references"`
	Count       int      `json:"count"`
	AspectRatio string   `json:"aspect_ratio"`
	Quality     string   `json:"quality"`
	Background  string   `json:"background"`
	Model       string   `json:"model"`
}

func (s *imageService) handleGenerateTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}

	locale := s.currentLocale(run.Host)
	txt := textsForLocale(locale)

	var args imageGenerateArgs
	if err := json.Unmarshal(run.Call.Input, &args); err != nil {
		return pluginapi.ToolResult{
			Content:    "invalid image_generate arguments: " + err.Error(),
			IsError:    true,
			Summary:    txt.failedSummary,
			Uneventful: true,
		}, nil
	}

	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return pluginapi.ToolResult{
			Content:    "prompt is required for image_generate",
			IsError:    true,
			Summary:    txt.failedSummary,
			Uneventful: true,
		}, nil
	}

	count := NormalizeCount(args.Count)
	aspectRatio := strings.TrimSpace(args.AspectRatio)
	quality := NormalizeQuality(args.Quality)
	background := NormalizeBackground(args.Background)
	modelID := strings.TrimSpace(args.Model)

	refs := make([]string, 0, len(args.Images)+len(args.References))
	refs = append(refs, args.Images...)
	refs = append(refs, args.References...)

	resolvedRefs, denied, refErr := resolveInputImages(ctx, run, s.store, refs)
	if denied {
		return deniedToolResult(prompt, modelID, aspectRatio, count, txt), nil
	}
	if refErr != nil {
		return errorToolResult(prompt, modelID, aspectRatio, count, refErr, txt), nil
	}

	shapeHint := 0.0
	if aspectRatio == "" || strings.EqualFold(aspectRatio, "auto") {
		shapeHint = resolvedRefs.ShapeHint
	}

	startedAt := time.Now()
	isEdit := resolvedRefs.EditCount > 0
	baseProgress := ProgressPayload{
		Stage:       "generating",
		Model:       modelID,
		ModelName:   modelID,
		AspectRatio: aspectRatio,
		Quality:     quality,
		Count:       count,
		Edit:        isEdit,
		StartedAt:   startedAt.UnixMilli(),
		ShapeHint:   shapeHint,
		Prompt:      prompt,
	}
	stageMsg := txt.generatingStage
	if isEdit {
		stageMsg = txt.editingStage
	}
	emitToolProgress(ctx, run, baseProgress, stageMsg, 10)

	sid := strings.TrimSpace(run.Call.SessionID)
	genReq := pluginsdk.ImageGenRequest{
		Prompt:             prompt,
		ReferenceMediaRefs: append([]string(nil), resolvedRefs.SourceMedias...),
		Count:              count,
		Model:              modelID,
		AspectRatio:        aspectRatio,
		Size:               AspectRatioToSize(aspectRatio),
		Quality:            quality,
		Background:         background,
		SessionID:          sid,
	}
	genRes, genErr := run.Model().GenerateImage(ctx, genReq)
	if genErr != nil {
		return errorToolResult(prompt, modelID, aspectRatio, count, genErr, txt), nil
	}
	if len(genRes.Images) == 0 {
		return errorToolResult(prompt, modelID, aspectRatio, count, errors.New("image generation returned no images"), txt), nil
	}
	effectiveModel := firstNonEmpty(genRes.Model, modelID)
	protocol := strings.TrimSpace(genRes.Protocol)

	emitToolProgress(ctx, run, ProgressPayload{
		Stage:       "saving",
		Model:       effectiveModel,
		ModelName:   effectiveModel,
		AspectRatio: aspectRatio,
		Quality:     quality,
		Count:       len(genRes.Images),
		Edit:        isEdit,
		StartedAt:   startedAt.UnixMilli(),
		ShapeHint:   shapeHint,
		Prompt:      prompt,
	}, txt.savingStage, 85)

	sessTitle, parentSessionID, projectName, askText := fetchSessionContext(ctx, run, sid)
	durationMs := time.Since(startedAt).Milliseconds()
	if durationMs < 1 {
		durationMs = 1
	}

	// 将非生图产出的参考输入图登记为 given 谱系节点，确保画廊完整追溯来源图与批注图。
	for _, g := range resolvedRefs.GivenNodes {
		g.SessionID = sid
		g.ParentSessionID = parentSessionID
		g.SessionTitle = sessTitle
		g.ProjectName = projectName
		if g.CreatedAt.IsZero() {
			g.CreatedAt = startedAt
		}
		// 参考输入登记失败不阻断已生成图片的保存与返回。
		_, _, _ = s.store.EnsureGivenAndSave(ctx, run.Host, g)
	}

	now := time.Now()
	records := make([]Record, 0, len(genRes.Images))
	outMediaRefs := make([]pluginapi.MediaRef, 0, len(genRes.Images))
	refStrings := make([]string, 0, len(genRes.Images))
	revisedPrompt := ""

	for i, img := range genRes.Images {
		mediaRef, ok := NormalizeMediaRef(img.Ref, sid)
		if !ok {
			return errorToolResult(prompt, effectiveModel, aspectRatio, count, fmt.Errorf("unsafe generated media ref %q", img.Ref), txt), nil
		}
		w, h, mimeType, verifyErr := verifyGeneratedImage(ctx, run, mediaRef, img)
		if verifyErr != nil {
			return errorToolResult(prompt, effectiveModel, aspectRatio, count, verifyErr, txt), nil
		}
		rev := firstNonEmpty(img.RevisedPrompt, img.Caption)
		if revisedPrompt == "" && rev != "" {
			revisedPrompt = rev
		}
		rec := Record{
			ID:              newImageRecordID(),
			Kind:            RecordKindDrawn,
			SessionID:       sid,
			ParentSessionID: parentSessionID,
			SessionTitle:    sessTitle,
			ProjectName:     projectName,
			ToolCallID:      strings.TrimSpace(run.Call.CallID),
			AskText:         askText,
			Prompt:          prompt,
			RevisedPrompt:   rev,
			Model:           effectiveModel,
			ModelName:       effectiveModel,
			Protocol:        protocol,
			AspectRatio:     aspectRatio,
			Quality:         quality,
			Background:      background,
			DurationMs:      durationMs,
			BatchIndex:      i,
			BatchCount:      len(genRes.Images),
			MediaPath:       mediaRef,
			MediaType:       mimeType,
			Width:           w,
			Height:          h,
			ParentImageID:   resolvedRefs.ParentImageID,
			SourceMedia:     excludeSelfMedia(resolvedRefs.SourceMedias, mediaRef),
			SourceRefs:      append([]string(nil), refs...),
			CreatedAt:       now.Add(time.Duration(i) * time.Millisecond),
		}
		records = append(records, rec)
		refStrings = append(refStrings, mediaRef)
		outMediaRefs = append(outMediaRefs, pluginapi.MediaRef{
			URI:      mediaRef,
			MediaURI: mediaRef,
			MimeType: mimeType,
			Alt:      sanitizeSingleLine(prompt, 120),
		})
	}

	// 画廊谱系索引持久化至插件 KV；即使宿主张量偶发失败，也确保已生成的 media:// 引用返回给用户。
	savedRecords, _ := s.store.AddAndSave(ctx, run.Host, records...)
	if len(savedRecords) > 0 {
		records = savedRecords
	}

	if sid != "" && parentSessionID == "" {
		s.publishSessionStartPane(ctx, run.Host, sid)
	}
	s.publishSurfaceEvent(ctx, run.Host, eventMediaGalleryUpdated, map[string]any{
		"sessionId": sid,
		"count":     len(records),
	}, pluginapi.UISlotPage)

	emitToolProgress(ctx, run, ProgressPayload{
		Stage:       "completed",
		Model:       effectiveModel,
		ModelName:   effectiveModel,
		AspectRatio: aspectRatio,
		Quality:     quality,
		Count:       len(records),
		Edit:        isEdit,
		StartedAt:   startedAt.UnixMilli(),
		ShapeHint:   shapeHint,
		Prompt:      prompt,
	}, txt.completedStage, 100)

	cardItems := make([]pluginapi.MediaGalleryItem, 0, len(records))
	for _, rec := range records {
		ref := RecordMediaRef(rec)
		cardItems = append(cardItems, pluginapi.MediaGalleryItem{
			ID:            galleryItemID(rec, normalizeMediaName(rec.MediaPath)),
			MediaRef:      ref,
			ThumbRef:      ref,
			MIME:          rec.MediaType,
			Width:         max(0, rec.Width),
			Height:        max(0, rec.Height),
			Title:         sanitizeSingleLine(firstNonEmpty(rec.AskText, rec.Prompt, MediaFilename(ref)), pluginapi.MaxViewTitleRunes),
			Prompt:        sanitizeMultiLine(rec.Prompt, pluginapi.MaxViewTextBytes),
			Model:         sanitizeSingleLine(firstNonEmpty(rec.ModelName, rec.Model), pluginapi.MaxViewShortTextRunes),
			AspectRatio:   sanitizeSingleLine(rec.AspectRatio, pluginapi.MaxViewShortTextRunes),
			SessionID:     sanitizeOpaqueRef(rec.SessionID),
			SessionTitle:  sanitizeSingleLine(rec.SessionTitle, pluginapi.MaxViewShortTextRunes),
			CreatedAtUnix: max(int64(0), rec.CreatedAt.Unix()),
			BatchIndex:    max(0, rec.BatchIndex),
			Kind:          RecordKindDrawn,
		})
	}

	detailsBytes, err := json.Marshal(ToolOutputDetails{
		Title:          txt.startPaneTitle,
		Prompt:         prompt,
		Model:          effectiveModel,
		ModelName:      effectiveModel,
		Protocol:       protocol,
		AspectRatio:    aspectRatio,
		Quality:        quality,
		Background:     background,
		Count:          len(records),
		RequestedCount: count,
		Edit:           isEdit,
		DurationMs:     durationMs,
		ShapeHint:      shapeHint,
		SourceMedias:   resolvedRefs.SourceMedias,
		MediaRefs:      refStrings,
		Paths:          refStrings,
		RevisedPrompt:  revisedPrompt,
		Records:        records,
		Items:          cardItems,
		Status:         "completed",
		StatusTone:     "success",
	})
	if err != nil {
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode image_generate details")
	}

	summary := generatedSummaryText(txt, len(records), effectiveModel)
	content := summary + "\n" + strings.Join(refStrings, "\n")
	return pluginapi.ToolResult{
		Content:     content,
		Images:      outMediaRefs,
		ShownImages: outMediaRefs,
		Summary:     summary,
		Details:     detailsBytes,
	}, nil
}

func emitToolProgress(ctx context.Context, run pluginsdk.ToolRun, payload ProgressPayload, message string, percent float64) {
	if run.Host == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	// 进度通知为尽力推送，通道繁忙或测试提前结束时不阻断生图主链路。
	_ = run.Progress(ctx, pluginapi.ToolProgress{
		CallID:  run.Call.CallID,
		Stage:   payload.Stage,
		Message: message,
		Percent: percent,
		Chunk:   string(raw) + "\n",
	})
}

func verifyGeneratedImage(
	ctx context.Context,
	run pluginsdk.ToolRun,
	mediaRef string,
	img pluginsdk.GeneratedImage,
) (width, height int, mimeType string, err error) {
	width = img.Width
	height = img.Height
	mimeType = strings.TrimSpace(img.Mime)

	needProbe := width <= 0 || height <= 0 || mimeType == ""
	if needProbe && run.Host != nil {
		obj, readErr := run.Media().Read(ctx, mediaRef)
		if readErr == nil && strings.TrimSpace(obj.DataBase64) != "" {
			raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(obj.DataBase64))
			if decErr != nil {
				return 0, 0, "", fmt.Errorf("invalid base64 generated image: %w", decErr)
			}
			mt, _, w, h, valErr := ValidateImageBytes(raw)
			if valErr != nil {
				return 0, 0, "", fmt.Errorf("generated image failed validation: %w", valErr)
			}
			return w, h, mt, nil
		}
		if readErr != nil {
			var perr *pluginapi.Error
			// 若宿主未回存可读对象（如部分测试桩），仅在错误不是非法格式时平滑回退到元数据推断。
			if !errors.As(readErr, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeUnsupported && perr.Code != pluginapi.CodePermissionDenied) {
				return 0, 0, "", readErr
			}
		}
	}

	if mimeType == "" {
		mimeType = mimeFromMediaRef(mediaRef)
	}
	if mimeType == "" {
		mimeType = "image/png"
	}
	return width, height, mimeType, nil
}

func fetchSessionContext(ctx context.Context, run pluginsdk.ToolRun, sessionID string) (title, parentSessionID, projectName, askText string) {
	if run.Host == nil || sessionID == "" {
		return "", "", "", ""
	}
	sess, err := run.Sessions().Get(ctx, sessionID)
	if err != nil {
		return "", "", "", ""
	}
	title = strings.TrimSpace(sess.Title)
	projectName = strings.TrimSpace(sess.ProjectName)
	// 若宿主明确标注会话为非顶层子会话，写入标记以供画廊主页按既有规则过滤。
	if strings.TrimSpace(sess.ID) != "" && !sess.IsTopLevel {
		parentSessionID = "subsession"
	}
	for i := len(sess.UserUtterances) - 1; i >= 0; i-- {
		if u := CleanAskText(sess.UserUtterances[i], nil); u != "" {
			askText = truncateRunes(u, maxAskRunes)
			break
		}
	}
	return title, parentSessionID, projectName, askText
}

func deniedToolResult(prompt, model, ratio string, count int, txt imageTexts) pluginapi.ToolResult {
	const msg = "User denied access to image path outside the project workspace."
	detailsBytes, _ := json.Marshal(ToolOutputDetails{
		Title:          txt.startPaneTitle,
		Prompt:         prompt,
		Model:          model,
		ModelName:      model,
		AspectRatio:    ratio,
		Count:          count,
		RequestedCount: count,
		Status:         "denied",
		StatusTone:     "warning",
		Error:          msg,
		ErrorText:      msg,
	})
	return pluginapi.ToolResult{
		Content: msg,
		IsError: true,
		Summary: txt.deniedSummary,
		Details: detailsBytes,
	}
}

func errorToolResult(prompt, model, ratio string, count int, err error, txt imageTexts) pluginapi.ToolResult {
	detailsBytes, _ := json.Marshal(ToolOutputDetails{
		Title:          txt.startPaneTitle,
		Prompt:         prompt,
		Model:          model,
		ModelName:      model,
		AspectRatio:    ratio,
		Count:          count,
		RequestedCount: count,
		Status:         "error",
		StatusTone:     "danger",
		Error:          err.Error(),
		ErrorText:      err.Error(),
		ErrorInfo:      ClassifyToolError(err),
	})
	return pluginapi.ToolResult{
		Content: "image_generate failed: " + err.Error(),
		IsError: true,
		Summary: txt.failedSummary,
		Details: detailsBytes,
	}
}

func excludeSelfMedia(sources []string, self string) []string {
	if len(sources) == 0 {
		return nil
	}
	normSelf := normalizeMediaName(self)
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		if s == "" || mediaKeysEquivalent(normalizeMediaName(s), normSelf) {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

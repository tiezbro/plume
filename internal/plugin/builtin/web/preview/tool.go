// tool.go 实现 preview Agent 工具（离屏预检门禁、预检截图 MediaRef 附带、凭 ID 或新源发布、
// StartPaneItem 与活表面实时推送）以及 InterceptModelContext 脏状态变更摘要注入。
package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	promptSectionGuideID        = "preview:usage-guide"
	promptSectionStateChangesID = "preview:state-changes"
	previewGuideText            = "Interactive HTML previews via `preview` support `window.plume.state` (<=16KB JSON, persisted & auto-injected on the user's next message), `window.plume.tweak(schema, onChange)` (<=12 groups x <=12 controls x <=12 options), and `window.plume.send(text)` (<=2000 chars, real click/submit only). Always test complex widgets with `check: true` before publishing by `id`."
)

// CardDetails 描述写入 ToolResult.Details 的交互预览结构化元数据，供宿主原生卡片渲染消费。
type CardDetails struct {
	SnapshotID    string   `json:"snapshotId"`
	Title         string   `json:"title"`
	SourceKind    string   `json:"sourceKind,omitempty"`
	Height        int      `json:"height"`
	Check         bool     `json:"check,omitempty"`
	CheckedOK     bool     `json:"checkedOk"`
	Published     bool     `json:"published"`
	Exceptions    []string `json:"exceptions,omitempty"`
	ConsoleErrors []string `json:"consoleErrors,omitempty"`
	ScreenshotRef string   `json:"screenshotRef,omitempty"`
}

// PromptSection 是面向宿主 InterceptModelContext Patch 的系统提示段结构。
type PromptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

// ModelContextPatch 描述 model.context 同步拦截返回的提示词增量补丁载荷。
type ModelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []PromptSection `json:"addSections,omitempty"`
}

type previewToolInput struct {
	ID     string            `json:"id,omitempty"`
	Title  string            `json:"title,omitempty"`
	HTML   string            `json:"html,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
	Path   string            `json:"path,omitempty"`
	Height int               `json:"height,omitempty"`
	Check  bool              `json:"check,omitempty"`
	State  json.RawMessage   `json:"state,omitempty"`
}

func (p *previewPlugin) handlePreviewTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	targetHost := p.resolveHost(run.Host)
	txt := textsForLocale(p.currentLocale(targetHost))

	var in previewToolInput
	if len(bytes.TrimSpace(run.Call.Input)) > 0 {
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return invalidToolInput("invalid preview input: " + err.Error()), nil
		}
	}

	req, err := buildCreateRequest(run.Call.SessionID, in)
	if err != nil {
		return invalidToolInput(err.Error()), nil
	}

	resp, err := run.WebPreview().Create(ctx, req)
	if err != nil {
		return pluginapi.ToolResult{
			Content: err.Error(),
			IsError: true,
			Summary: toolErrorSummary(txt, in.Check, err),
		}, nil
	}

	sid := firstNonEmpty(resp.Artifact.SessionID, run.Call.SessionID)
	p.rememberArtifact(sid, resp.Artifact)

	if in.Check {
		return p.buildCheckToolResult(ctx, targetHost, txt, sid, resp), nil
	}
	return p.buildPublishToolResult(ctx, targetHost, txt, sid, resp), nil
}

func buildCreateRequest(sessionID string, in previewToolInput) (pluginapi.WebPreviewCreateRequest, error) {
	id := strings.TrimSpace(in.ID)
	if id != "" && !pluginapi.IsValidWebPreviewSnapshotID(id) {
		return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: snapshot id must match ^[a-z0-9-]+$ (max %d chars)", pluginapi.MaxWebPreviewSnapshotIDLen)
	}

	hasHTML := strings.TrimSpace(in.HTML) != ""
	hasFiles := len(in.Files) > 0
	hasPath := strings.TrimSpace(in.Path) != ""
	srcCount := 0
	if hasHTML {
		srcCount++
	}
	if hasFiles {
		srcCount++
	}
	if hasPath {
		srcCount++
	}
	if srcCount > 1 {
		return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: specify only one of html, files, or path")
	}
	if srcCount == 0 && id == "" {
		return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: specify html, files, path, or a checked id")
	}

	if hasHTML && len(in.HTML) > pluginapi.MaxWebPreviewHTMLBytes {
		return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: html exceeds %d byte limit", pluginapi.MaxWebPreviewHTMLBytes)
	}

	var cleanFiles map[string]string
	if hasFiles {
		var err error
		cleanFiles, err = sanitizeVirtualFiles(in.Files)
		if err != nil {
			return pluginapi.WebPreviewCreateRequest{}, err
		}
	}

	cleanPath := strings.TrimSpace(in.Path)
	if hasPath {
		low := strings.ToLower(cleanPath)
		if !strings.HasSuffix(low, ".html") && !strings.HasSuffix(low, ".htm") {
			return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: only single local .html/.htm files are allowed")
		}
	}

	if in.Height < 0 {
		return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: height must be non-negative")
	}
	height := 0
	if in.Height > 0 {
		height = clampPreviewHeight(in.Height)
	}

	var normState json.RawMessage
	if trimmed := bytes.TrimSpace(in.State); len(trimmed) > 0 {
		var compact bytes.Buffer
		if !json.Valid(trimmed) || json.Compact(&compact, trimmed) != nil {
			return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: plume.state must be valid JSON")
		}
		if compact.Len() > pluginapi.MaxWebPreviewStateBytes {
			return pluginapi.WebPreviewCreateRequest{}, fmt.Errorf("preview: plume.state exceeds %d byte limit", pluginapi.MaxWebPreviewStateBytes)
		}
		normState = json.RawMessage(compact.Bytes())
	}

	req := pluginapi.WebPreviewCreateRequest{
		SnapshotID: id,
		SessionID:  strings.TrimSpace(sessionID),
		Title:      strings.TrimSpace(in.Title),
		HTML:       in.HTML,
		Files:      cleanFiles,
		Path:       cleanPath,
		Height:     height,
		Check:      in.Check,
		State:      normState,
	}
	if err := req.Validate(); err != nil {
		return pluginapi.WebPreviewCreateRequest{}, err
	}
	return req, nil
}

func (p *previewPlugin) buildCheckToolResult(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid string,
	resp pluginapi.WebPreviewCreateResponse,
) pluginapi.ToolResult {
	art := resp.Artifact
	height := art.Height
	if height <= 0 {
		height = defaultPreviewHeight
	}
	allErrCount := len(resp.Exceptions) + len(resp.ConsoleErrors)
	passed := resp.OK && allErrCount == 0

	details := CardDetails{
		SnapshotID:    art.SnapshotID,
		Title:         firstNonEmpty(art.Title, txt.defaultTitle),
		SourceKind:    art.SourceKind,
		Height:        height,
		Check:         true,
		CheckedOK:     passed,
		Published:     false,
		Exceptions:    resp.Exceptions,
		ConsoleErrors: resp.ConsoleErrors,
		ScreenshotRef: resp.ScreenshotRef,
	}
	rawDetails, _ := json.Marshal(details)

	payload := map[string]any{
		"id":            art.SnapshotID,
		"check":         true,
		"ok":            passed,
		"height":        height,
		"exceptions":    resp.Exceptions,
		"consoleErrors": resp.ConsoleErrors,
	}
	if resp.Width > 0 {
		payload["width"] = resp.Width
	}
	if resp.ScreenshotRef != "" {
		payload["screenshotRef"] = resp.ScreenshotRef
	}
	if passed {
		payload["nextStep"] = "Check passed with zero errors. Call preview with only {\"id\": \"" + art.SnapshotID + "\"} to publish."
	} else {
		payload["nextStep"] = "Fix the reported exceptions/consoleErrors and call preview with check=true again before publishing."
	}
	body, _ := json.Marshal(payload)

	var images []pluginapi.MediaRef
	if ref := strings.TrimSpace(resp.ScreenshotRef); ref != "" && pluginapi.IsSafeMediaRef(ref) {
		images = []pluginapi.MediaRef{{
			URI:      ref,
			MediaURI: ref,
			MimeType: "image/png",
			Alt:      details.Title,
		}}
	}

	summary := txt.checkPassedSummary
	if !passed {
		if allErrCount == 0 {
			allErrCount = 1
		}
		summary = fmt.Sprintf(txt.checkFailedFmt, allErrCount)
	}

	// 尽力通知已挂载视图同步最新预检快照；仅发增量字段，严禁附带 mode 以免客户端误作整包状态覆盖。
	_ = p.broadcastSurfaceEvent(ctx, host, sid, eventSurfaceUpdated, map[string]any{
		"reason":     "checked",
		"sessionId":  sid,
		"snapshotId": art.SnapshotID,
		"artifact":   art,
		"ok":         passed,
		"refresh":    true,
	})

	return pluginapi.ToolResult{
		Content: string(body),
		Images:  images,
		IsError: !passed,
		Details: rawDetails,
		Summary: summary,
	}
}

func (p *previewPlugin) buildPublishToolResult(
	ctx context.Context,
	host *pluginsdk.Host,
	txt previewTexts,
	sid string,
	resp pluginapi.WebPreviewCreateResponse,
) pluginapi.ToolResult {
	art := resp.Artifact
	if !resp.OK || !art.Published {
		return pluginapi.ToolResult{
			Content: txt.publishBlocked,
			IsError: true,
			Summary: txt.publishBlocked,
		}
	}

	height := art.Height
	if height < defaultPreviewHeight {
		height = defaultPreviewHeight
	}
	title := firstNonEmpty(art.Title, txt.defaultTitle)
	screenshotRef := firstNonEmpty(resp.ScreenshotRef, art.PosterMediaRef)

	details := CardDetails{
		SnapshotID:    art.SnapshotID,
		Title:         title,
		SourceKind:    art.SourceKind,
		Height:        height,
		CheckedOK:     art.CheckedOK,
		Published:     true,
		ScreenshotRef: screenshotRef,
	}
	rawDetails, _ := json.Marshal(details)

	body, _ := json.Marshal(map[string]any{
		"id":         art.SnapshotID,
		"title":      title,
		"sourceKind": art.SourceKind,
		"published":  true,
		"checkedOk":  art.CheckedOK,
		"height":     height,
	})

	// 发布成功后同步刷新当前会话 StartPaneItem 与全部已挂载 web_surface 视图（仅发增量通知字段）。
	_ = p.publishStartPaneArtifact(ctx, host, sid, art)
	_ = p.broadcastSurfaceEvent(ctx, host, sid, eventSurfaceUpdated, map[string]any{
		"reason":     "published",
		"sessionId":  sid,
		"snapshotId": art.SnapshotID,
		"artifact":   art,
		"refresh":    true,
	})

	return pluginapi.ToolResult{
		Content: string(body),
		Details: rawDetails,
		Summary: txt.publishedPrefix + title,
	}
}

func (p *previewPlugin) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	targetHost := p.resolveHost(host)

	add := []PromptSection{{
		ID:       promptSectionGuideID,
		Category: "preview",
		Text:     previewGuideText,
	}}

	sid := strings.TrimSpace(req.SessionID)
	if sid != "" && targetHost != nil && shouldDrainDirtyForPayload(req.Payload) {
		if resp, err := targetHost.WebPreview().WithSession(sid).DrainDirty(ctx, pluginapi.WebPreviewDrainDirtyRequest{
			SessionID: sid,
		}); err == nil && len(resp.Changes) > 0 {
			add = append(add, PromptSection{
				ID:       promptSectionStateChangesID,
				Category: "preview",
				Text:     formatStateChangesBlock(resp.Changes),
			})
		}
	}

	patch := ModelContextPatch{
		RemoveSections: []string{promptSectionGuideID, promptSectionStateChangesID},
		AddSections:    add,
	}
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: rawPatch}, nil
}

// shouldDrainDirtyForPayload 判定当前 model.context 是否处于新一轮用户消息入口。
// 当历史末条消息是纯 tool_result（同轮多步工具续步）时返回 false，避免同轮重复注入破坏前缀缓存。
func shouldDrainDirtyForPayload(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return true
	}
	var env struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
			} `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(trimmed, &env) != nil || len(env.Messages) == 0 {
		return true
	}
	last := env.Messages[len(env.Messages)-1]
	if last.Role != "" && last.Role != "user" {
		return false
	}
	if len(last.Content) == 0 {
		return true
	}
	for _, c := range last.Content {
		if c.Type != "tool_result" {
			return true
		}
	}
	return false
}

func formatStateChangesBlock(changes []pluginapi.PreviewStateChangeView) string {
	var b strings.Builder
	b.WriteString("<preview-state-changes>\n")
	for _, ch := range changes {
		rawState := strings.TrimSpace(string(ch.State))
		if rawState == "" || !json.Valid([]byte(rawState)) {
			rawState = "{}"
		}
		title := firstNonEmpty(ch.Title, ch.SnapshotID)
		fmt.Fprintf(&b, "- preview %s (%s) v%d state: %s\n", ch.SnapshotID, title, ch.Version, rawState)
	}
	b.WriteString("</preview-state-changes>")
	return b.String()
}

func sanitizeVirtualFiles(files map[string]string) (map[string]string, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("preview: virtual files map must not be empty")
	}
	if len(files) > pluginapi.MaxWebPreviewVirtualFiles {
		return nil, fmt.Errorf("preview: virtual files exceed limit (%d)", pluginapi.MaxWebPreviewVirtualFiles)
	}
	out := make(map[string]string, len(files))
	totalBytes := 0
	hasEntry := false
	for rawName, body := range files {
		norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rawName), "\\", "/"), "./")
		if !pluginapi.IsSafeViewFilePath(norm) {
			return nil, fmt.Errorf("preview: invalid virtual file path %q", rawName)
		}
		totalBytes += len(body)
		if totalBytes > pluginapi.MaxWebPreviewHTMLBytes {
			return nil, fmt.Errorf("preview: virtual files exceed %d byte limit", pluginapi.MaxWebPreviewHTMLBytes)
		}
		out[norm] = body
		low := strings.ToLower(norm)
		if low == "index.html" || low == "index.htm" || strings.HasSuffix(low, ".html") || strings.HasSuffix(low, ".htm") {
			hasEntry = true
		}
	}
	if !hasEntry {
		return nil, fmt.Errorf("preview: virtual files must include index.html or an .html entry")
	}
	return out, nil
}

func clampPreviewHeight(h int) int {
	if h < minPreviewHeight {
		return minPreviewHeight
	}
	if h > maxPreviewHeight {
		return maxPreviewHeight
	}
	return h
}

func invalidToolInput(msg string) pluginapi.ToolResult {
	return pluginapi.ToolResult{
		Content:    msg,
		IsError:    true,
		Uneventful: true,
	}
}

func toolErrorSummary(txt previewTexts, isCheck bool, err error) string {
	if !isCheck && err != nil && strings.Contains(strings.ToLower(err.Error()), "check") {
		return txt.publishBlocked
	}
	return ""
}

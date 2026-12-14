// handlers.go 实现 read_pull_request 只读工具与 diff_workspace.{list,detail,patch,action} 四类标准 ui.rpc 处理器。
package pullrequests

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	dwActionReviewAgent = "review_with_agent"
	dwActionAskAgent    = "ask_agent"
	dwActionApprove     = "approve"
	dwActionReqChanges  = "request_changes"
	dwActionComment     = "comment"
	dwActionToggleRead  = "toggle_read"
	dwActionMarkRead    = "mark_read"
	dwActionMarkUnread  = "mark_unread"
	dwActionOpenBrowser = "open_external"
)

type readPRInput struct {
	AccountID       string `json:"account_id"`
	Repo            string `json:"repo"`
	Number          int    `json:"number"`
	IncludeDiff     *bool  `json:"include_diff"`
	IncludeComments *bool  `json:"include_comments"`
}

func (s *pluginServer) handleReadPRTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in readPRInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content:    "参数解析失败：" + err.Error(),
			IsError:    true,
			Uneventful: true,
		}, nil
	}
	repo := strings.TrimSpace(in.Repo)
	if repo == "" || in.Number <= 0 {
		return pluginapi.ToolResult{
			Content:    "参数错误：必须提供有效的 repo（如 owner/repo）与正整数 number。",
			IsError:    true,
			Uneventful: true,
		}, nil
	}
	incDiff := true
	if in.IncludeDiff != nil {
		incDiff = *in.IncludeDiff
	}
	incComments := true
	if in.IncludeComments != nil {
		incComments = *in.IncludeComments
	}

	accountID, err := s.service.ResolveAccountIDForTool(in.AccountID, repo, in.Number)
	if err != nil {
		return pluginapi.ToolResult{
			Content: "无法定位已启用的托管账号：" + RedactText(err.Error()),
			IsError: true,
		}, nil
	}

	host := s.effectiveHost(run.Host)
	det, _, err := s.service.LoadDetail(ctx, host, accountID, repo, in.Number, LoadDetailOptions{
		IncludeDiff:     incDiff,
		IncludeComments: incComments,
	})
	if err != nil {
		return pluginapi.ToolResult{
			Content: "读取拉取请求失败：" + RedactText(err.Error()),
			IsError: true,
		}, nil
	}

	text := formatReadPRToolOutput(det, PRDetailOptions{
		IncludeDiff:     incDiff,
		IncludeComments: incComments,
	})
	detailsBytes, _ := json.Marshal(map[string]any{
		"account_id":    accountID,
		"platform":      det.Summary.Platform,
		"repo":          det.Summary.RepoFullName,
		"number":        det.Summary.Number,
		"changed_files": det.Diff.TotalFiles,
		"untrusted":     true,
		"read_only":     true,
	})
	return pluginapi.ToolResult{
		Content: text,
		Summary: fmt.Sprintf("只读拉取 %s #%d（%d 个变更文件）", det.Summary.RepoFullName, det.Summary.Number, det.Diff.TotalFiles),
		Details: detailsBytes,
	}, nil
}

func (s *pluginServer) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	rpcCtx, stop := mergeCancelContext(ctx, s.mountedSurfaceCtx(req.SurfaceID))
	defer stop()

	targetHost := s.effectiveHost(host)
	if resp, handled, err := s.dispatchAccountsRPC(rpcCtx, req, targetHost); handled {
		return resp, err
	}
	if resp, handled, err := pluginsdk.DispatchDiffWorkspaceRPC(rpcCtx, req, targetHost, pluginsdk.DiffWorkspaceRPCHandlers{
		List:   s.handleDiffList,
		Detail: s.handleDiffDetail,
		Patch:  s.handleDiffPatch,
		Action: s.handleDiffAction,
	}); handled {
		return resp, err
	}
	return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown ui rpc method")
}

func (s *pluginServer) handleDiffList(
	ctx context.Context,
	req pluginapi.DiffWorkspaceListRequest,
	host *pluginsdk.Host,
) (pluginapi.DiffWorkspaceListResponse, error) {
	txt := textsForLocale(s.currentLocale(host))
	snap := s.service.Snapshot()
	accounts := s.service.Store().List()
	hasEnabled := false
	for _, a := range accounts {
		if a.Enabled {
			hasEnabled = true
			break
		}
	}
	offset := max(0, req.Offset)
	if offset == 0 && strings.TrimSpace(req.Cursor) != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(req.Cursor)); err == nil && parsed > 0 {
			offset = parsed
		}
	}
	refreshed := false
	if (req.Refresh && offset == 0) || (len(snap.Items) == 0 && hasEnabled && offset == 0) {
		snap = s.service.RefreshAll(ctx, host)
		refreshed = true
	}

	s.opMu.Lock()
	cwd := s.lastCWD
	s.opMu.Unlock()
	repoHead := s.service.LastRepoHead()
	if req.Refresh || repoHead.OriginURL == "" {
		if queried, ok := s.service.QueryRepoHead(ctx, host, cwd); ok {
			repoHead = queried
		}
	}

	filter := strings.ToLower(strings.TrimSpace(req.Filter))
	stateFilter := strings.ToLower(strings.TrimSpace(req.State))
	repoFilter := strings.ToLower(strings.TrimSpace(req.Repo))
	query := strings.ToLower(strings.TrimSpace(req.Query))
	queryNum := strings.TrimPrefix(query, "#")

	filtered := make([]PRSummary, 0, len(snap.Items))
	totalUnread := 0
	for _, pr := range snap.Items {
		unread := s.service.Store().IsUnread(pr)
		if unread {
			totalUnread++
		}
		if !matchesListFilter(pr, filter, unread) || !matchesStateFilter(pr, stateFilter) {
			continue
		}
		if repoFilter != "" && !strings.Contains(strings.ToLower(pr.RepoFullName), repoFilter) {
			continue
		}
		if query != "" && !matchesPRQuery(pr, query, queryNum) {
			continue
		}
		filtered = append(filtered, pr)
	}

	// 匹配当前工作区仓库的 PR 置顶；同优先级内按更新时间降序、Key 升序稳定排序。
	sort.SliceStable(filtered, func(i, j int) bool {
		mi := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, filtered[i].BaseURL, filtered[i].RepoFullName)
		mj := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, filtered[j].BaseURL, filtered[j].RepoFullName)
		if mi != mj {
			return mi
		}
		if !filtered[i].UpdatedAt.Equal(filtered[j].UpdatedAt) {
			return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt)
		}
		return filtered[i].Key() < filtered[j].Key()
	})

	limit := req.Limit
	if limit <= 0 {
		limit = pluginapi.DefaultViewListLimit
	}
	if limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	page := filtered[offset:end]

	items := make([]pluginapi.DiffWorkspaceItem, 0, len(page))
	for _, pr := range page {
		sameRepo := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, pr.BaseURL, pr.RepoFullName)
		items = append(items, s.toDiffWorkspaceItem(txt, pr, sameRepo))
	}

	hasMore := end < total
	nextCursor := ""
	if hasMore {
		nextCursor = strconv.Itoa(end)
	}
	emptyHint := ""
	if total == 0 {
		if !hasEnabled {
			emptyHint = txt.noAccountsHint
		} else {
			emptyHint = txt.noPRsHint
		}
	}

	s.opMu.Lock()
	if s.envMounted {
		_ = s.publishEnvSectionLocked(ctx, host)
	}
	_ = s.publishStartPaneLocked(ctx, host)
	s.opMu.Unlock()
	if refreshed || !hasEnabled {
		s.syncWaitingReviewBadge(ctx, host)
	}

	return pluginapi.DiffWorkspaceListResponse{
		Items:      items,
		Total:      total,
		Offset:     offset,
		Limit:      limit,
		HasMore:    hasMore,
		NextCursor: nextCursor,
		Unread:     totalUnread,
		Filters:    []string{"all", string(GroupWaitingReview), string(GroupAuthored), string(GroupReviewed), "unread"},
		EmptyHint:  emptyHint,
	}, nil
}

func (s *pluginServer) handleDiffDetail(
	ctx context.Context,
	req pluginapi.DiffWorkspaceDetailRequest,
	host *pluginsdk.Host,
) (pluginapi.DiffWorkspaceDetailResponse, error) {
	coord, ok := s.service.ResolveItemCoord(req.ItemID)
	if !ok {
		return pluginapi.DiffWorkspaceDetailResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "pull request not found")
	}
	det, ver, err := s.service.LoadDetail(ctx, host, coord.AccountID, coord.RepoFullName, coord.Number, LoadDetailOptions{
		IncludeDiff:     true,
		IncludeComments: true,
		ForceRefresh:    req.Refresh,
	})
	if err != nil {
		return pluginapi.DiffWorkspaceDetailResponse{}, mapDomainErrToPluginErr(err)
	}

	txt := textsForLocale(s.currentLocale(host))
	repoHead := s.service.LastRepoHead()
	sameRepo := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, det.Summary.BaseURL, det.Summary.RepoFullName)
	item := s.toDiffWorkspaceItem(txt, det.Summary, sameRepo)
	item.ID = req.ItemID

	files := buildDiffWorkspaceFiles(det.Diff.Files, ver)
	totalFiles := max(det.Diff.TotalFiles, len(files))

	return pluginapi.DiffWorkspaceDetailResponse{
		Item:           item,
		Body:           sanitizeViewMultiline(RedactText(det.Body), pluginapi.MaxViewTextBytes),
		Untrusted:      true,
		Files:          files,
		TotalFiles:     totalFiles,
		TruncatedFiles: det.Diff.TruncatedFiles || totalFiles > len(files),
		Comments:       buildDiffWorkspaceComments(det.Comments),
		Checks:         buildDiffWorkspaceChecks(det.Checks),
		Actions: buildDiffWorkspaceActions(txt, diffWorkspaceActionState{
			Unread: item.Unread,
			HasURL: item.URL != "",
		}),
	}, nil
}

func (s *pluginServer) handleDiffPatch(
	ctx context.Context,
	req pluginapi.DiffWorkspacePatchRequest,
	host *pluginsdk.Host,
) (pluginapi.DiffWorkspacePatchResponse, error) {
	file, ver, _, err := s.service.LoadFilePatch(ctx, host, req.ItemID, req.FilePath, req.PatchRef, req.Version)
	if err != nil {
		return pluginapi.DiffWorkspacePatchResponse{}, mapDomainErrToPluginErr(err)
	}

	patch := sanitizeViewMultiline(RedactText(file.Patch), pluginapi.MaxDiffWorkspacePatchBytes)
	oldText, newText := PatchToOldNewTexts(patch)
	truncated := file.TruncatedLines

	patch, oldText, newText, cut := enforcePatchPayloadBudget(patch, oldText, newText, pluginapi.MaxDiffWorkspacePatchBytes)
	if cut {
		truncated = true
	}

	return pluginapi.DiffWorkspacePatchResponse{
		ItemID:    req.ItemID,
		FilePath:  req.FilePath,
		PatchRef:  req.PatchRef,
		Version:   ver,
		Patch:     patch,
		OldText:   oldText,
		NewText:   newText,
		Binary:    file.Binary,
		Truncated: truncated,
		ByteSize:  len(patch),
	}, nil
}

func (s *pluginServer) handleDiffAction(
	ctx context.Context,
	req pluginapi.DiffWorkspaceActionRequest,
	host *pluginsdk.Host,
) (pluginapi.DiffWorkspaceActionResponse, error) {
	coord, ok := s.service.ResolveItemCoord(req.ItemID)
	if !ok {
		return pluginapi.DiffWorkspaceActionResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "pull request not found")
	}
	txt := textsForLocale(s.currentLocale(host))

	switch strings.TrimSpace(req.ActionID) {
	case dwActionToggleRead:
		nowUnread, err := s.service.Store().ToggleRead(ctx, host, coord.Summary)
		if err != nil {
			return pluginapi.DiffWorkspaceActionResponse{}, err
		}
		s.opMu.Lock()
		_ = s.publishStartPaneLocked(ctx, host)
		s.opMu.Unlock()
		return pluginapi.DiffWorkspaceActionResponse{
			OK:          true,
			RefreshList: true,
			Unread:      &nowUnread,
		}, nil

	case dwActionMarkRead:
		if err := s.service.Store().MarkRead(ctx, host, coord.Summary); err != nil {
			return pluginapi.DiffWorkspaceActionResponse{}, err
		}
		nowUnread := false
		s.opMu.Lock()
		_ = s.publishStartPaneLocked(ctx, host)
		s.opMu.Unlock()
		return pluginapi.DiffWorkspaceActionResponse{
			OK:          true,
			RefreshList: true,
			Unread:      &nowUnread,
		}, nil

	case dwActionMarkUnread:
		if err := s.service.Store().MarkUnread(ctx, host, coord.Summary); err != nil {
			return pluginapi.DiffWorkspaceActionResponse{}, err
		}
		nowUnread := true
		s.opMu.Lock()
		_ = s.publishStartPaneLocked(ctx, host)
		s.opMu.Unlock()
		return pluginapi.DiffWorkspaceActionResponse{
			OK:          true,
			RefreshList: true,
			Unread:      &nowUnread,
		}, nil

	case dwActionApprove, dwActionReqChanges, dwActionComment:
		action := ReviewAction(req.ActionID)
		if err := s.service.SubmitReview(ctx, host, ReviewSubmission{
			AccountID:    coord.AccountID,
			AccountLabel: coord.Summary.AccountLabel,
			RepoFullName: coord.RepoFullName,
			Number:       coord.Number,
			Action:       action,
			Body:         req.Body,
		}); err != nil {
			return pluginapi.DiffWorkspaceActionResponse{}, mapDomainErrToPluginErr(err)
		}
		return pluginapi.DiffWorkspaceActionResponse{
			OK:            true,
			RefreshDetail: true,
			RefreshList:   action != ActionComment,
		}, nil

	case dwActionReviewAgent, dwActionAskAgent:
		prompt := buildAgentHandoffPrompt(coord.Summary, req.ActionID == dwActionAskAgent, req.Body)
		return pluginapi.DiffWorkspaceActionResponse{
			OK:         true,
			PromptText: prompt,
			DraftText:  prompt,
		}, nil

	case dwActionOpenBrowser:
		webURL := strings.TrimSpace(coord.Summary.WebURL)
		if !pluginapi.IsSafeHTTPURL(webURL) {
			return pluginapi.DiffWorkspaceActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "pull request has no valid http(s) url")
		}
		return pluginapi.DiffWorkspaceActionResponse{
			OK:      true,
			OpenURL: webURL,
			Message: txt.actionOpenBrowser,
		}, nil

	default:
		return pluginapi.DiffWorkspaceActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported diff_workspace action")
	}
}

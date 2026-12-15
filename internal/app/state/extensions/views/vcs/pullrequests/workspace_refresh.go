// workspace_refresh.go 封装 PR 工作区 45 秒生命周期周期刷新/断网自动重试、超 200 条连续翻页、
// 侧栏与设置页窄依赖结构，以及「交给 Agent 审查 / 询问 Agent」上下文拉取与交接调度。
package pullrequests

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	prRPCHandoffContext = "pr.handoff_context"
	prMaxListPages      = 20
)

// SidebarDeps 封装宿主向 BuildSidebarWithDeps（V15b）注入的窄侧栏交互回调。
type SidebarDeps struct {
	// CloseDrawer 在窄屏抽屉态点选 PR 后收起宿主左侧抽屉。
	CloseDrawer func()
}

// AccountsDeps 封装宿主向 BuildAccountsWithDeps（V16）注入的受控企业实例验证域名放行回调。
type AccountsDeps struct {
	// AuthorizeVerifyHost 在用户提交「验证并保存」期间为自建企业实例域名临时放行 net.fetch，返回幂等释放函数。
	AuthorizeVerifyHost func(baseURL string) func()
}

// HandoffRequest 封装 PR 交接给 Agent 时宿主匹配本地项目或制备只读 PR.md 临时工作区所需的完整上下文。
type HandoffRequest struct {
	ItemID        string
	ActionID      string
	DraftText     string
	PromptText    string
	Message       string
	AccountID     string
	Platform      string
	BaseURL       string
	RepoFullName  string
	Number        int
	Title         string
	WorkspaceSlug string
	Markdown      string
}

type prWSHandoffContextResp struct {
	ItemID        string `json:"itemId"`
	AccountID     string `json:"accountId"`
	Platform      string `json:"platform"`
	BaseURL       string `json:"baseUrl"`
	RepoFullName  string `json:"repoFullName"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	WorkspaceSlug string `json:"workspaceSlug"`
	Markdown      string `json:"markdown"`
}

type prPeriodicSource struct {
	ctx      *ui.Context
	shown    func() bool
	callFn   func(string, json.RawMessage, func(json.RawMessage, error))
	disposed func() bool
}

func (ws *prWorkspaceState) registerPeriodicSource(
	c *ui.Context,
	shown ui.Reader[bool],
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) func() {
	if ws == nil || c == nil || callFn == nil {
		return func() {}
	}
	if ws.periodicSources == nil {
		ws.periodicSources = make(map[uint64]prPeriodicSource)
	}
	ws.periodicSeq++
	id := ws.periodicSeq
	shownFn := func() bool {
		if shown == nil {
			return true
		}
		return shown.Peek()
	}
	ws.periodicSources[id] = prPeriodicSource{
		ctx:      c,
		shown:    shownFn,
		callFn:   callFn,
		disposed: disposed,
	}
	ws.ensurePeriodicTimer(c)
	return func() {
		delete(ws.periodicSources, id)
		if len(ws.periodicSources) == 0 {
			ws.stopPeriodicTimer()
		}
	}
}

func (ws *prWorkspaceState) stopPeriodicTimer() {
	if ws == nil {
		return
	}
	if ws.periodicCancel != nil {
		ws.periodicCancel()
		ws.periodicCancel = nil
	}
}

func (ws *prWorkspaceState) ensurePeriodicTimer(c *ui.Context) {
	if ws == nil || c == nil || ws.periodicCancel != nil || len(ws.periodicSources) == 0 {
		return
	}
	ws.periodicCancel = c.After(prStaleRefreshWindow, func() {
		ws.periodicCancel = nil
		ws.runPeriodicTick()
	})
}

func (ws *prWorkspaceState) activePeriodicSource() (prPeriodicSource, bool) {
	var fallback prPeriodicSource
	var hasFallback bool
	for _, src := range ws.periodicSources {
		if src.callFn == nil || (src.disposed != nil && src.disposed()) {
			continue
		}
		if src.shown == nil || src.shown() {
			return src, true
		}
		if !hasFallback {
			fallback = src
			hasFallback = true
		}
	}
	return fallback, hasFallback
}

func (ws *prWorkspaceState) runPeriodicTick() {
	if ws == nil || ws.refs <= 0 {
		return
	}
	src, ok := ws.activePeriodicSource()
	if !ok {
		return
	}
	now := prWSWallNow(src.ctx)
	shown := src.shown == nil || src.shown()
	// 挂载且页面可见，或存在断网/单账号拉取错误待自动恢复时，触发周期静默刷新。
	if !ws.listLoading && ws.hasAccounts() && (shown || ws.lastNetworkErr) &&
		(ws.lastNetworkErr || ws.lastFetchedAt.IsZero() || now.Sub(ws.lastFetchedAt) >= prStaleRefreshWindow) {
		ws.loadList(true, now, src.callFn, src.disposed)
	}
	ws.ensurePeriodicTimer(src.ctx)
}

func (ws *prWorkspaceState) maybeStaleOrOfflineRefresh(
	c *ui.Context,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) bool {
	if ws == nil || callFn == nil || ws.listLoading {
		return false
	}
	now := prWSWallNow(c)
	if !ws.lastNetworkErr && !ws.lastFetchedAt.IsZero() && now.Sub(ws.lastFetchedAt) < prStaleRefreshWindow {
		return false
	}
	ws.loadList(true, now, callFn, disposed)
	return true
}

func (ws *prWorkspaceState) loadListPages(
	refresh bool,
	now time.Time,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	if callFn == nil {
		return
	}
	ws.listGen++
	gen := ws.listGen
	ws.listLoading = true
	ws.listErr = ""
	ws.bump()

	var (
		acc       []pluginapi.DiffWorkspaceItem
		emptyHint string
		fetchPage func(pageIdx, offset int, cursor string)
	)
	fetchPage = func(pageIdx, offset int, cursor string) {
		req := pluginapi.DiffWorkspaceListRequest{
			Repo:    strings.TrimSpace(ws.filterRepo),
			State:   strings.TrimSpace(ws.filterState),
			Limit:   pluginapi.MaxViewListLimit,
			Offset:  offset,
			Cursor:  cursor,
			Refresh: refresh && pageIdx == 0,
		}
		callFn(pluginapi.DiffWorkspaceRPCList, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
			if (disposed != nil && disposed()) || gen != ws.listGen {
				return
			}
			if err != nil {
				ws.listLoading = false
				ws.listErr = err.Error()
				ws.lastNetworkErr = true
				ws.bump()
				return
			}
			resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspaceListResponse](raw)
			if decErr != nil {
				ws.listLoading = false
				ws.listErr = decErr.Error()
				ws.lastNetworkErr = true
				ws.bump()
				return
			}
			if pageIdx == 0 {
				emptyHint = strings.TrimSpace(resp.EmptyHint)
				if resp.Total > len(resp.Items) && resp.Total <= prMaxListPages*pluginapi.MaxViewListLimit {
					acc = make([]pluginapi.DiffWorkspaceItem, 0, resp.Total)
				}
			}
			acc = append(acc, resp.Items...)

			// 若快照超过单页上限（200 条），仅首页带 Refresh=true，后续页按 NextCursor/Offset 连续拉齐同一快照。
			nextOffset := offset + len(resp.Items)
			nextCursor := strings.TrimSpace(resp.NextCursor)
			if resp.HasMore && pageIdx+1 < prMaxListPages && len(resp.Items) > 0 && (nextCursor != "" || nextOffset < resp.Total) {
				fetchPage(pageIdx+1, nextOffset, nextCursor)
				return
			}

			ws.commitLoadedList(acc, emptyHint, refresh, now, callFn, disposed)
		})
	}
	fetchPage(0, 0, "")
}

func (ws *prWorkspaceState) commitLoadedList(
	allItems []pluginapi.DiffWorkspaceItem,
	emptyHint string,
	refresh bool,
	now time.Time,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	ws.listLoading = false
	prevItems := ws.items
	ws.items = append([]pluginapi.DiffWorkspaceItem(nil), allItems...)
	ws.emptyHint = emptyHint
	ws.listLoaded = true
	ws.listErr = ""
	ws.settingsErr = ""
	ws.lastNetworkErr = len(ws.accountErrors) > 0
	if refresh || len(allItems) > 0 {
		ws.lastFetchedAt = now
	}

	// 记录刷新后新变更条目 3 秒短暂高亮，清理已过期高亮条目。
	if len(prevItems) > 0 && len(ws.items) > 0 {
		for _, id := range prWSDiffUpdatedIDs(prevItems, ws.items) {
			ws.highlightUntil[id] = now.Add(prRowHighlightDuration)
		}
	}
	for k, exp := range ws.highlightUntil {
		if !now.Before(exp) {
			delete(ws.highlightUntil, k)
		}
	}

	// 若尚未选中 PR 或原选中已不在列表中，自动选中首个可见 PR（markRead=false，绝不消耗未读）。
	if ws.selectedID != "" {
		if _, ok := ws.itemByID(ws.selectedID); !ok {
			ws.selectedID = ""
		}
	}
	if ws.selectedID == "" {
		if firstID := ws.firstVisibleID(ws.filterQuerySig.Peek()); firstID != "" {
			ws.selectPR(firstID, false, nil, disposed)
		}
	}
	if refresh && ws.selectedID != "" {
		delete(ws.details, ws.selectedID)
		ws.reloadDetailSig.Set(ws.reloadDetailSig.Peek() + 1)
	}
	ws.saveCacheSnapshot()
	ws.bump()
	// 列表拉取完毕后顺带刷新账号态与 AccountErrors / FetchedAtUnix，确保红点与单账号错误横幅同步生效。
	ws.loadAccounts(callFn, disposed)
}

func (ws *prWorkspaceState) dispatchAgentHandoff(
	itemID, actionID string,
	resp pluginapi.DiffWorkspaceActionResponse,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	if ws == nil {
		return
	}
	if ws.handoffToAgent == nil || !resp.OK {
		ws.applyActionResponse(resp)
		return
	}
	baseReq := HandoffRequest{
		ItemID:     itemID,
		ActionID:   actionID,
		DraftText:  strings.TrimSpace(resp.DraftText),
		PromptText: strings.TrimSpace(resp.PromptText),
		Message:    strings.TrimSpace(resp.Message),
	}
	if it, ok := ws.itemByID(itemID); ok {
		baseReq.AccountID = strings.TrimSpace(it.Meta["accountId"])
		baseReq.Platform = strings.TrimSpace(it.Meta["platform"])
		baseReq.RepoFullName = strings.TrimSpace(it.Repo)
		baseReq.Number = it.Number
		baseReq.Title = strings.TrimSpace(it.Title)
		if acct, found := ws.accountByID(baseReq.AccountID); found {
			baseReq.BaseURL = strings.TrimSpace(acct.BaseURL)
		}
	}
	if callFn == nil {
		ws.handoffToAgent(baseReq)
		return
	}
	ctxReq := struct {
		ItemID string `json:"itemId"`
	}{ItemID: itemID}
	callFn(prRPCHandoffContext, prWSMarshalArgs(ctxReq), func(raw json.RawMessage, err error) {
		if disposed != nil && disposed() {
			return
		}
		if err == nil {
			if ctxResp, decErr := prWSDecodeJSON[prWSHandoffContextResp](raw); decErr == nil {
				if ctxResp.AccountID != "" {
					baseReq.AccountID = ctxResp.AccountID
				}
				if ctxResp.Platform != "" {
					baseReq.Platform = ctxResp.Platform
				}
				if ctxResp.BaseURL != "" {
					baseReq.BaseURL = ctxResp.BaseURL
				}
				if ctxResp.RepoFullName != "" {
					baseReq.RepoFullName = ctxResp.RepoFullName
				}
				if ctxResp.Number > 0 {
					baseReq.Number = ctxResp.Number
				}
				if ctxResp.Title != "" {
					baseReq.Title = ctxResp.Title
				}
				baseReq.WorkspaceSlug = strings.TrimSpace(ctxResp.WorkspaceSlug)
				baseReq.Markdown = ctxResp.Markdown
			}
		}
		if ws.handoffToAgent != nil {
			ws.handoffToAgent(baseReq)
		} else {
			ws.applyActionResponse(resp)
		}
	})
}

func (ws *prWorkspaceState) accountByID(id string) (prWSAccountView, bool) {
	for _, a := range ws.accounts {
		if a.ID == id {
			return a, true
		}
	}
	return prWSAccountView{}, false
}

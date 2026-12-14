// deps.go 定义 plume.pull-requests 原生主舞台视图（V15）与宿主装配层的受控回调契约 Deps、
// 共享工作区内部 DTO/状态模型，以及纯筛选分组、JSON 编解码与 Diff 源解析函数。
package pullrequests

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

// Deps 封装宿主在装配期向 BuildPage（V15）注入的最小受控能力回调。
// 视图层仅通过这三个窄回调取得按需 DiffState 缓存、解析编辑器主题并回写动作结果，
// 不持有任何后端服务对象、全局状态或任意外链/剪贴板实现。
type Deps struct {
	// NewDiffCache 按挂载工作区创建独立的 DiffStateCache 实例；为空时视图回退使用默认 LRU 预算。
	NewDiffCache func() *diffstream.DiffStateCache
	// EditorTheme 根据当前响应式主题色板生成 editor.DiffView 使用的代码编辑器配色方案。
	EditorTheme func(theme.Palette) *editor.Theme
	// ApplyResult 将 diff_workspace.action 响应（打开外链、草稿回填、会话跳转、提示文案等）交由宿主执行。
	ApplyResult func(pluginapi.DiffWorkspaceActionResponse) error
	// WindowFocused 响应式报告主窗口是否聚焦，用于在窗口失焦回焦时触发陈旧/断网列表静默刷新。
	WindowFocused func() bool
	// HandoffToAgent 将 PR 仓库上下文与审查/提问草稿交由宿主匹配本地项目或制备只读 PR.md 临时工作区。
	HandoffToAgent func(HandoffRequest)
}

type prWSGroup string

const (
	prGroupWaitingReview prWSGroup = "waiting_review"
	prGroupAuthored      prWSGroup = "authored"
	prGroupReviewed      prWSGroup = "reviewed"
)

type prWSCheckState string

const (
	prCheckNone    prWSCheckState = "none"
	prCheckPending prWSCheckState = "pending"
	prCheckSuccess prWSCheckState = "success"
	prCheckFailure prWSCheckState = "failure"
)

type prWSReviewAction string

const (
	prReviewComment        prWSReviewAction = "comment"
	prReviewApprove        prWSReviewAction = "approve"
	prReviewRequestChanges prWSReviewAction = "request_changes"
)

const (
	prRPCAccountsList       = "pr.accounts.list"
	prRPCOpenSettings       = "pr.open_settings"
	prRPCDetailMeta         = "pr.detail_meta"
	prGestureOpenSettings   = "openSettings"
	prEventAccountsChanged  = "pr.accounts.changed"
	prActionReviewWithAgent = "review_with_agent"
	prActionAskAgent        = "ask_agent"
	prActionMarkRead        = "mark_read"
	prActionOpenExternal    = "open_external"

	prRowHighlightDuration = 3 * time.Second
	prStaleRefreshWindow   = 45 * time.Second
)

// prWSAccountView 解码 pr.accounts.list 返回的安全账号元数据（绝不含明文或密文凭据）。
type prWSAccountView struct {
	ID          string `json:"id"`
	Platform    string `json:"platform"`
	BaseURL     string `json:"baseUrl"`
	Label       string `json:"label,omitempty"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	Enabled     bool   `json:"enabled"`
	HasToken    bool   `json:"hasToken"`
}

func (a prWSAccountView) displayTitle() string {
	if lbl := strings.TrimSpace(a.Label); lbl != "" {
		return lbl
	}
	plat := prWSPlatformDisplayName(a.Platform)
	if u := strings.TrimSpace(a.Username); u != "" {
		return fmt.Sprintf("%s (@%s)", plat, u)
	}
	return plat
}

type prWSAccountsListResp struct {
	Accounts      []prWSAccountView `json:"accounts"`
	AccountErrors map[string]string `json:"accountErrors,omitempty"`
	FetchedAtUnix int64             `json:"fetchedAtUnix,omitempty"`
}

type prWSGroupedItems struct {
	waitingReview []pluginapi.DiffWorkspaceItem
	authored      []pluginapi.DiffWorkspaceItem
	reviewed      []pluginapi.DiffWorkspaceItem
}

func (g prWSGroupedItems) total() int {
	return len(g.waitingReview) + len(g.authored) + len(g.reviewed)
}

func (g prWSGroupedItems) itemsOf(group prWSGroup) []pluginapi.DiffWorkspaceItem {
	switch group {
	case prGroupWaitingReview:
		return g.waitingReview
	case prGroupAuthored:
		return g.authored
	default:
		return g.reviewed
	}
}

type prWSReviewerMeta struct {
	Login string `json:"login"`
	State string `json:"state"`
}

// UnmarshalJSON 同时兼容对象形式（{"login","state"}）与字符串形式（"alice" 或 "alice:APPROVED"）。
func (rv *prWSReviewerMeta) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var raw string
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return err
		}
		login, state, _ := strings.Cut(strings.TrimSpace(raw), ":")
		rv.Login = strings.TrimSpace(login)
		rv.State = strings.TrimSpace(state)
		return nil
	}
	var obj struct {
		Login string `json:"login"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	rv.Login = strings.TrimSpace(obj.Login)
	rv.State = strings.TrimSpace(obj.State)
	return nil
}

type prWSDetailMetaReq struct {
	AccountID string `json:"accountId"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
}

type prWSDetailMetaCommit struct {
	SHA           string `json:"sha"`
	Message       string `json:"message"`
	Author        string `json:"author"`
	CreatedAtUnix int64  `json:"createdAtUnix"`
}

type prWSDetailMetaResp struct {
	AccountLabel        string                 `json:"accountLabel,omitempty"`
	Labels              []string               `json:"labels,omitempty"`
	Reviewers           []prWSReviewerMeta     `json:"reviewers,omitempty"`
	Mergeable           string                 `json:"mergeable,omitempty"`
	CreatedAtUnix       int64                  `json:"createdAtUnix,omitempty"`
	HeadSHA             string                 `json:"headSha,omitempty"`
	CommentCount        int                    `json:"commentCount,omitempty"`
	Commits             []prWSDetailMetaCommit `json:"commits,omitempty"`
	CommentReviewStates map[string]string      `json:"commentReviewStates,omitempty"`
}

type prWSDetailEntry struct {
	loading bool
	errText string
	detail  *pluginapi.DiffWorkspaceDetailResponse
	meta    *prWSDetailMetaResp
	metaGen uint64
	gen     uint64
}

type prWSPatchEntry struct {
	open    bool
	loading bool
	loaded  bool
	gen     uint64
	resp    pluginapi.DiffWorkspacePatchResponse
	errText string
}

type prWSReviewDraft struct {
	body       string
	bodySig    *ui.Signal[string]
	editSeq    uint64
	errText    string
	submitting bool
}

func (d *prWSReviewDraft) ensureBodySig() *ui.Signal[string] {
	if d.bodySig == nil {
		d.bodySig = ui.NewSignal(d.body)
	}
	return d.bodySig
}

type prWSReviewSnapshot struct {
	itemID       string
	accountID    string
	accountLabel string
	repo         string
	number       int
	action       prWSReviewAction
	body         string
	editSeq      uint64
}

type prWSDiffCloneSlot struct {
	state *editor.DiffState
	token uint64
}

type prWSDiffMountGroup struct {
	owner  string
	token  uint64
	clones map[string]*prWSDiffCloneSlot
}

type prWSDiffLayoutSlot struct {
	layout editor.DiffLayout
	rev    *ui.Signal[uint64]
	token  uint64
}

type prWSInitContext struct {
	WorkspaceKey  string `json:"workspaceKey,omitempty"`
	ItemID        string `json:"itemId,omitempty"`
	SelectItemID  string `json:"selectItemId,omitempty"`
	Filter        string `json:"filter,omitempty"`
	AccountID     string `json:"accountId,omitempty"`
	Platform      string `json:"platform,omitempty"`
	Repo          string `json:"repo,omitempty"`
	State         string `json:"state,omitempty"`
	Query         string `json:"query,omitempty"`
	Tab           string `json:"tab,omitempty"`
	KeyPrefix     string `json:"keyPrefix,omitempty"`
	VibrantOuter  bool   `json:"vibrantOuter,omitempty"`
	Drawer        bool   `json:"drawer,omitempty"`
	ReducedMotion bool   `json:"reducedMotion,omitempty"`
}

type prWSFilterOpts struct {
	accountID string
	platform  string
	repo      string
	state     string
	query     string
}

func prWSFilterAndGroup(items []pluginapi.DiffWorkspaceItem, opts prWSFilterOpts) prWSGroupedItems {
	acctFilter := strings.TrimSpace(opts.accountID)
	platFilter := strings.ToLower(strings.TrimSpace(opts.platform))
	repoFilter := strings.ToLower(strings.TrimSpace(opts.repo))
	stateFilter := strings.ToLower(strings.TrimSpace(opts.state))
	query := strings.ToLower(strings.TrimSpace(opts.query))
	queryNum := strings.TrimPrefix(query, "#")

	filtered := make([]pluginapi.DiffWorkspaceItem, 0, len(items))
	for _, it := range items {
		if acctFilter != "" && strings.TrimSpace(it.Meta["accountId"]) != acctFilter {
			continue
		}
		if platFilter != "" && strings.ToLower(strings.TrimSpace(it.Meta["platform"])) != platFilter {
			continue
		}
		if repoFilter != "" && !strings.Contains(strings.ToLower(it.Repo), repoFilter) {
			continue
		}
		if !prWSMatchesState(it, stateFilter) {
			continue
		}
		if query != "" && !prWSMatchesQuery(it, query, queryNum) {
			continue
		}
		filtered = append(filtered, it)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].UpdatedAtUnix != filtered[j].UpdatedAtUnix {
			return filtered[i].UpdatedAtUnix > filtered[j].UpdatedAtUnix
		}
		return filtered[i].ID < filtered[j].ID
	})

	var res prWSGroupedItems
	for _, it := range filtered {
		groups := prWSItemGroups(it)
		for _, g := range groups {
			switch g {
			case prGroupWaitingReview:
				res.waitingReview = append(res.waitingReview, it)
			case prGroupAuthored:
				res.authored = append(res.authored, it)
			case prGroupReviewed:
				res.reviewed = append(res.reviewed, it)
			}
		}
	}
	return res
}

func prWSMatchesState(it pluginapi.DiffWorkspaceItem, stateFilter string) bool {
	switch stateFilter {
	case "", "all":
		return true
	case "draft":
		return it.Draft
	default:
		return strings.EqualFold(strings.TrimSpace(it.State), stateFilter)
	}
}

func prWSMatchesQuery(it pluginapi.DiffWorkspaceItem, query, queryNum string) bool {
	for _, field := range []string{
		it.Title,
		it.Repo,
		it.BranchHead,
		it.BranchBase,
		it.Author,
		it.State,
		it.Meta["platform"],
		it.Meta["accountLabel"],
		it.Meta["accountId"],
	} {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	if it.Draft && strings.Contains("draft", query) {
		return true
	}
	if it.Number > 0 && queryNum != "" {
		numStr := strconv.Itoa(it.Number)
		if numStr == queryNum || strings.Contains("#"+numStr, query) {
			return true
		}
	}
	return false
}

func prWSItemGroups(it pluginapi.DiffWorkspaceItem) []prWSGroup {
	raw := strings.TrimSpace(it.Meta["groups"])
	if raw == "" {
		// 若远端未附带分组元信息，默认归入「等你审查」避免列表项丢失。
		return []prWSGroup{prGroupWaitingReview}
	}
	var out []prWSGroup
	for _, seg := range strings.Split(raw, ",") {
		switch prWSGroup(strings.TrimSpace(seg)) {
		case prGroupWaitingReview:
			if !slices.Contains(out, prGroupWaitingReview) {
				out = append(out, prGroupWaitingReview)
			}
		case prGroupAuthored:
			if !slices.Contains(out, prGroupAuthored) {
				out = append(out, prGroupAuthored)
			}
		case prGroupReviewed:
			if !slices.Contains(out, prGroupReviewed) {
				out = append(out, prGroupReviewed)
			}
		}
	}
	if len(out) == 0 {
		return []prWSGroup{prGroupWaitingReview}
	}
	return out
}

func prWSFilterGroupedByTab(g prWSGroupedItems, tab string) prWSGroupedItems {
	switch tab {
	case "reviewing":
		return prWSGroupedItems{waitingReview: g.waitingReview}
	case "authored":
		return prWSGroupedItems{authored: g.authored}
	default:
		return g
	}
}

func prWSNormalizeListFilter(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "reviewing", string(prGroupWaitingReview):
		return "reviewing"
	case string(prGroupAuthored):
		return "authored"
	default:
		return "all"
	}
}

func prWSDiffUpdatedIDs(prev, next []pluginapi.DiffWorkspaceItem) []string {
	prevByID := make(map[string]pluginapi.DiffWorkspaceItem, len(prev))
	for _, p := range prev {
		prevByID[p.ID] = p
	}
	var changed []string
	for _, n := range next {
		old, ok := prevByID[n.ID]
		if !ok || old.UpdatedAtUnix != n.UpdatedAtUnix || old.Title != n.Title ||
			old.Meta["checks"] != n.Meta["checks"] || old.Meta["headSha"] != n.Meta["headSha"] {
			changed = append(changed, n.ID)
		}
	}
	return changed
}

func prWSIsNoAccountsHint(hint string) bool {
	low := strings.ToLower(strings.TrimSpace(hint))
	if low == "" {
		return false
	}
	return strings.Contains(low, "尚未连接") ||
		strings.Contains(low, "没有已启用") ||
		strings.Contains(low, "no connected") ||
		strings.Contains(low, "no enabled") ||
		strings.Contains(low, "connect a git")
}

func prWSPlatformDisplayName(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "gitee":
		return "Gitee"
	case "gitea":
		return "Gitea / Forgejo"
	default:
		if trimmed := strings.TrimSpace(platform); trimmed != "" {
			return trimmed
		}
		return "Git"
	}
}

func prWSMarshalArgs(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func prWSDecodeJSON[T any](raw json.RawMessage) (T, error) {
	var out T
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return out, err
	}
	return out, nil
}

func prWSFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func prWSSplitOwnerRepo(repoFull string) (string, string) {
	cleaned := strings.Trim(strings.TrimSpace(repoFull), "/")
	idx := strings.LastIndexByte(cleaned, '/')
	if idx <= 0 || idx >= len(cleaned)-1 {
		return "", cleaned
	}
	return strings.TrimSpace(cleaned[:idx]), strings.TrimSpace(cleaned[idx+1:])
}

func prWSBuildDetailMetaReq(itemID string, item pluginapi.DiffWorkspaceItem) (prWSDetailMetaReq, bool) {
	accountID := strings.TrimSpace(item.Meta["accountId"])
	repoFull := strings.TrimSpace(item.Repo)
	number := item.Number
	if accountID == "" || repoFull == "" || number <= 0 {
		if sep := strings.Index(itemID, "::"); sep > 0 {
			if hash := strings.LastIndexByte(itemID, '#'); hash > sep+2 && hash < len(itemID)-1 {
				if accountID == "" {
					accountID = strings.TrimSpace(itemID[:sep])
				}
				if repoFull == "" {
					repoFull = strings.TrimSpace(itemID[sep+2 : hash])
				}
				if number <= 0 {
					if n, err := strconv.Atoi(itemID[hash+1:]); err == nil && n > 0 {
						number = n
					}
				}
			}
		}
	}
	owner, repo := prWSSplitOwnerRepo(repoFull)
	if accountID == "" || owner == "" || repo == "" || number <= 0 {
		return prWSDetailMetaReq{}, false
	}
	return prWSDetailMetaReq{
		AccountID: accountID,
		Owner:     owner,
		Repo:      repo,
		Number:    number,
	}, true
}

func prWSFormatRPCErr(err error) string {
	if err == nil {
		return ""
	}
	var perr *pluginapi.Error
	if errors.As(err, &perr) && strings.TrimSpace(perr.Message) != "" {
		return strings.TrimSpace(perr.Message)
	}
	return strings.TrimSpace(err.Error())
}

func prWSShortSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func prWSCommitHeadline(msg string) string {
	for _, line := range strings.Split(msg, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return strings.TrimSpace(msg)
}

func prCloneDiffState(src *editor.DiffState) *editor.DiffState {
	dst := &editor.DiffState{
		Old:             src.Old,
		New:             src.New,
		Layout:          src.Layout,
		SplitPercent:    src.SplitPercent,
		Inline:          src.Inline,
		Indicators:      src.Indicators,
		ContextLines:    src.ContextLines,
		Wrap:            src.Wrap,
		FitContent:      src.FitContent,
		Font:            src.Font,
		LineHeight:      src.LineHeight,
		Theme:           src.Theme,
		RenderSeparator: src.RenderSeparator,
	}
	if sy := src.ScrollY(); sy > 0 {
		dst.SetScrollY(sy)
	}
	return dst
}

func prDiffFileVersion(f pluginapi.DiffWorkspaceFile, ent *prWSPatchEntry) string {
	if ent != nil {
		if v := prWSFirstNonEmpty(ent.resp.Version, ent.resp.PatchRef); v != "" {
			return v
		}
	}
	return prWSFirstNonEmpty(f.Version, f.PatchRef, "v1")
}

func prDiffSourceFor(f pluginapi.DiffWorkspaceFile, ent *prWSPatchEntry) (diffstream.DiffSource, bool) {
	if ent != nil && ent.loaded {
		if ent.resp.Binary {
			return diffstream.DiffSource{}, false
		}
		if ent.resp.Patch != "" || ent.resp.OldText != "" || ent.resp.NewText != "" {
			return diffstream.DiffSource{
				FilePath: f.Path,
				Patch:    ent.resp.Patch,
				OldText:  ent.resp.OldText,
				NewText:  ent.resp.NewText,
			}, true
		}
		return diffstream.DiffSource{}, false
	}
	if f.InlinePatch != "" {
		return diffstream.DiffSource{
			FilePath: f.Path,
			Patch:    f.InlinePatch,
		}, true
	}
	return diffstream.DiffSource{}, false
}

func prDiffStatusByte(status string) byte {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "a", "added", "add":
		return 'A'
	case "d", "deleted", "removed", "delete":
		return 'D'
	case "r", "renamed", "rename":
		return 'R'
	default:
		return 'M'
	}
}

func prDiffStatusLook(st byte, pal theme.Palette) (string, s.Color) {
	switch st {
	case 'A':
		return "A", pal.Ok
	case 'D':
		return "D", pal.Danger
	case 'R':
		return "R", pal.Violet
	default:
		return "M", pal.Accent
	}
}

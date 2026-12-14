// accounts_model.go 定义 V16 代码托管账户视图的四平台静态元数据、安全建令牌链接拼装、
// I25 安全只读账号模型与主线程独占状态及 pr.accounts.* RPC 读写方法。
package pullrequests

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	acctRPCList         = "pr.accounts.list"
	acctRPCSave         = "pr.accounts.save"
	acctRPCSetEnabled   = "pr.accounts.set_enabled"
	acctRPCDelete       = "pr.accounts.delete"
	acctRPCOpenPage     = "pr.accounts.open_page"
	acctRPCOpenTokenURL = "pr.accounts.open_token_url"

	acctRailPageID        = "pull-requests"
	acctGestureOpenPanel  = "openPanel"
	acctGestureOpenExt    = "openExternal"
	acctEventChanged      = "pr.accounts.changed"
	acctEventAccountsSync = "accounts.changed"

	acctPlatformGitHub = "github"
	acctPlatformGitLab = "gitlab"
	acctPlatformGitee  = "gitee"
	acctPlatformGitea  = "gitea"
)

type acctPlatformMeta struct {
	Platform        string
	DisplayName     string
	DefaultBaseURL  string
	ScopesZH        string
	ScopesEN        string
	TokenCreatePath string
}

var acctAllPlatforms = []string{
	acctPlatformGitHub,
	acctPlatformGitLab,
	acctPlatformGitee,
	acctPlatformGitea,
}

var acctPlatformMetas = map[string]acctPlatformMeta{
	acctPlatformGitHub: {
		Platform:        acctPlatformGitHub,
		DisplayName:     "GitHub",
		DefaultBaseURL:  "https://github.com",
		ScopesZH:        "Classic Token 需勾选 repo（私有仓）或 public_repo（公开仓）；Fine-grained Token 需 Pull requests（读/写）与 Commit statuses（只读）。",
		ScopesEN:        "Classic token: repo (private) or public_repo (public). Fine-grained: Pull requests (read/write) & Commit statuses (read).",
		TokenCreatePath: "/settings/tokens/new?description=Plume+Pull+Requests&scopes=repo",
	},
	acctPlatformGitLab: {
		Platform:        acctPlatformGitLab,
		DisplayName:     "GitLab",
		DefaultBaseURL:  "https://gitlab.com",
		ScopesZH:        "需要 api 权限（若仅只读查看可仅勾选 read_api，提交评论/批准需要 api）。",
		ScopesEN:        "Requires api scope (read_api for read-only browsing; api to post comments and approvals).",
		TokenCreatePath: "/-/user_settings/personal_access_tokens",
	},
	acctPlatformGitee: {
		Platform:        acctPlatformGitee,
		DisplayName:     "Gitee",
		DefaultBaseURL:  "https://gitee.com",
		ScopesZH:        "需要 projects、pull_requests 与 user_info 权限（仅扫描最近推送的 20 个仓库）。",
		ScopesEN:        "Requires projects, pull_requests, and user_info scopes (scans the 20 most recently pushed repos).",
		TokenCreatePath: "/profile/personal_access_tokens/new",
	},
	acctPlatformGitea: {
		Platform:        acctPlatformGitea,
		DisplayName:     "Gitea / Forgejo",
		DefaultBaseURL:  "https://gitea.com",
		ScopesZH:        "需要 read:user 与 write:repository（或 write:issue）权限以查看与审查 PR。",
		ScopesEN:        "Requires read:user and write:repository (or write:issue) scopes to browse and review PRs.",
		TokenCreatePath: "/user/settings/applications",
	},
}

func acctPlatformMetaFor(platform string) acctPlatformMeta {
	if m, ok := acctPlatformMetas[strings.TrimSpace(platform)]; ok {
		return m
	}
	return acctPlatformMetas[acctPlatformGitHub]
}

// acctTokenCreateURL 在视图叶子包内仅用标准字符串处理拼装建令牌链接（严禁引入 net 包），
// 与后端 TokenCreateURL 保持一致，最终跳转仍由后端校验安全 http(s) 并经宿主手势执行。
func acctTokenCreateURL(platform, rawBaseURL string) string {
	meta := acctPlatformMetaFor(platform)
	fallback := strings.TrimRight(meta.DefaultBaseURL, "/") + meta.TokenCreatePath
	base := strings.TrimSpace(rawBaseURL)
	if base == "" {
		base = meta.DefaultBaseURL
	}
	if !strings.Contains(base, "://") {
		// 拦截 javascript: / data: / file: 等无双斜杠伪协议，仅放行 host 或 host:port 形态。
		if acctHasNonHTTPColonScheme(base) {
			return fallback
		}
		base = "https://" + base
	}
	lower := strings.ToLower(base)
	var schemePrefix string
	switch {
	case strings.HasPrefix(lower, "https://"):
		schemePrefix = "https://"
		base = base[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		schemePrefix = "http://"
		base = base[len("http://"):]
	default:
		return fallback
	}
	if idx := strings.IndexAny(base, "?#"); idx >= 0 {
		base = base[:idx]
	}
	hostEnd := strings.IndexByte(base, '/')
	authority := base
	restPath := ""
	if hostEnd >= 0 {
		authority = base[:hostEnd]
		restPath = base[hostEnd:]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	authority = strings.TrimSpace(authority)
	if authority == "" || strings.ContainsAny(authority, " \t\r\n()<>\"'") {
		return fallback
	}
	normalized := strings.TrimRight(schemePrefix+authority+strings.TrimRight(restPath, "/"), "/")
	return normalized + meta.TokenCreatePath
}

func acctHasNonHTTPColonScheme(raw string) bool {
	head := raw
	if slash := strings.IndexByte(head, '/'); slash >= 0 {
		head = head[:slash]
	}
	if strings.HasPrefix(head, "[") {
		return false
	}
	colon := strings.IndexByte(head, ':')
	if colon < 0 {
		return false
	}
	port := head[colon+1:]
	if port == "" {
		return true
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return true
		}
	}
	return false
}

// acctAccountView 严格对应 I25 的 AccountView 安全 JSON 契约，绝不含任何明文或密文令牌字段。
type acctAccountView struct {
	ID          string    `json:"id"`
	Platform    string    `json:"platform"`
	BaseURL     string    `json:"baseUrl"`
	Label       string    `json:"label,omitempty"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName,omitempty"`
	AvatarURL   string    `json:"avatarUrl,omitempty"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	HasToken    bool      `json:"hasToken"`
}

func (a acctAccountView) displayTitle() string {
	if s := strings.TrimSpace(a.Label); s != "" {
		return s
	}
	if s := strings.TrimSpace(a.Username); s != "" {
		return fmt.Sprintf("%s (@%s)", acctPlatformMetaFor(a.Platform).DisplayName, s)
	}
	return acctPlatformMetaFor(a.Platform).DisplayName
}

func (a acctAccountView) subtitle() string {
	if u := strings.TrimSpace(a.Username); u != "" {
		return fmt.Sprintf("@%s · %s", u, a.BaseURL)
	}
	return a.BaseURL
}

type acctListResp struct {
	Accounts []acctAccountView `json:"accounts"`
}

type accountsViewState struct {
	view pluginsurface.View
	deps AccountsDeps

	// 以下均为 UI 主线程独占状态（严禁加锁）。
	disposed     bool
	listGen      uint64
	accounts     []acctAccountView
	editor       *accountsEditorState
	deleteTarget *acctAccountView
	toggleBusy   map[string]bool

	revSig     *ui.Signal[uint64]
	overlayRev *ui.Signal[uint64]
	errSig     *ui.Signal[string]
}

func newAccountsViewState(v pluginsurface.View) *accountsViewState {
	return &accountsViewState{
		view:       v,
		toggleBusy: make(map[string]bool),
		revSig:     ui.NewSignal[uint64](0),
		overlayRev: ui.NewSignal[uint64](0),
		errSig:     ui.NewSignal(""),
	}
}

func (st *accountsViewState) authorizeVerifyHost(baseURL string) func() {
	if st == nil || st.deps.AuthorizeVerifyHost == nil {
		return func() {}
	}
	if rel := st.deps.AuthorizeVerifyHost(baseURL); rel != nil {
		return rel
	}
	return func() {}
}

func (st *accountsViewState) dispose() {
	st.disposed = true
	st.wipeEditorSecret()
	st.editor = nil
	st.deleteTarget = nil
}

func (st *accountsViewState) bumpRev() {
	st.revSig.Set(st.revSig.Peek() + 1)
}

func (st *accountsViewState) bumpOverlay() {
	st.overlayRev.Set(st.overlayRev.Peek() + 1)
}

func (st *accountsViewState) applyAccountsList(list []acctAccountView) {
	st.accounts = append([]acctAccountView(nil), list...)
	st.bumpRev()
}

func (st *accountsViewState) findAccount(id string) (acctAccountView, bool) {
	for _, a := range st.accounts {
		if a.ID == id {
			return a, true
		}
	}
	return acctAccountView{}, false
}

func (st *accountsViewState) loadAccounts() {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.listGen++
	gen := st.listGen
	st.view.Call(acctRPCList, json.RawMessage(`{}`), func(raw json.RawMessage, err error) {
		if st.disposed || gen != st.listGen {
			return
		}
		if err != nil {
			st.errSig.Set(acctFormatRPCErr(err, ""))
			return
		}
		resp, decErr := acctDecodeJSON[acctListResp](raw)
		if decErr != nil {
			st.errSig.Set(decErr.Error())
			return
		}
		st.errSig.Set("")
		st.applyAccountsList(resp.Accounts)
	})
}

func (st *accountsViewState) setAccountEnabled(id string, next bool, swSig *ui.Signal[bool]) {
	if st.disposed || st.view.Call == nil || id == "" {
		return
	}
	if st.toggleBusy[id] {
		return
	}
	prev := !next
	if cur, ok := st.findAccount(id); ok {
		prev = cur.Enabled
	}
	st.toggleBusy[id] = true
	st.listGen++
	req := struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}{
		ID:      id,
		Enabled: next,
	}
	st.view.Call(acctRPCSetEnabled, acctMarshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		delete(st.toggleBusy, id)
		if err != nil {
			if swSig != nil && swSig.Peek() != prev {
				swSig.Set(prev)
			}
			st.errSig.Set(acctFormatRPCErr(err, ""))
			return
		}
		resp, decErr := acctDecodeJSON[acctListResp](raw)
		if decErr != nil {
			if swSig != nil && swSig.Peek() != prev {
				swSig.Set(prev)
			}
			st.errSig.Set(decErr.Error())
			return
		}
		st.errSig.Set("")
		st.applyAccountsList(resp.Accounts)
	})
}

func (st *accountsViewState) deleteAccount(id string) {
	if st.disposed || st.view.Call == nil || id == "" {
		return
	}
	st.listGen++
	req := struct {
		ID string `json:"id"`
	}{ID: id}
	st.view.Call(acctRPCDelete, acctMarshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		if err != nil {
			st.errSig.Set(acctFormatRPCErr(err, ""))
			return
		}
		resp, decErr := acctDecodeJSON[acctListResp](raw)
		if decErr != nil {
			st.errSig.Set(decErr.Error())
			return
		}
		st.errSig.Set("")
		st.applyAccountsList(resp.Accounts)
	})
}

func (st *accountsViewState) openPullRequestsPage() {
	if st.disposed || st.view.Call == nil || st.view.Gesture == nil {
		return
	}
	tok, err := st.view.Gesture(acctGestureOpenPanel, acctRailPageID)
	if err != nil {
		st.errSig.Set(acctFormatRPCErr(err, ""))
		return
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return
	}
	req := struct {
		GestureToken string `json:"gestureToken"`
	}{GestureToken: tok}
	st.view.Call(acctRPCOpenPage, acctMarshalArgs(req), func(_ json.RawMessage, callErr error) {
		if st.disposed || callErr == nil {
			return
		}
		st.errSig.Set(acctFormatRPCErr(callErr, ""))
	})
}

func acctLocFn(fn func(locales.Messages) string) func() string {
	return func() string {
		return fn(locales.In(locales.ActiveLocale()))
	}
}

func acctLocNow() locales.Messages {
	return locales.In(ui.Untrack(locales.ActiveLocale))
}

func acctMarshalArgs(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func acctDecodeJSON[T any](raw json.RawMessage) (T, error) {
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

func acctFormatRPCErr(err error, secretToken string) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	var perr *pluginapi.Error
	if errors.As(err, &perr) && strings.TrimSpace(perr.Message) != "" {
		msg = strings.TrimSpace(perr.Message)
	}
	if tok := strings.TrimSpace(secretToken); tok != "" {
		msg = strings.ReplaceAll(msg, tok, "[REDACTED]")
	}
	return msg
}

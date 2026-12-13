// client.go 实现后台自动 OAuth 鉴权 RoundTripper：
// 支持临近过期自动刷新、按 refresh_token 单飞去重防并发作废轮换令牌，以及 401/403 精准归类 NeedsLoginError。
package oauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type refreshCall struct {
	done   chan struct{}
	tokens *Tokens
	err    error
}

// Refresher 按 refresh_token 对并发刷新请求执行单飞去重，防止轮换式刷新令牌被二次使用而失效。
type Refresher struct {
	mu       sync.Mutex
	inflight map[string]*refreshCall
}

// NewRefresher 创建并发单飞令牌刷新器。
func NewRefresher() *Refresher {
	return &Refresher{inflight: make(map[string]*refreshCall)}
}

// Do 对同一 refreshToken 的并发刷新合并为单次上游请求，所有等待方共享同一份新令牌或错误。
func (r *Refresher) Do(ctx context.Context, refreshToken string, fn func(context.Context) (*Tokens, error)) (*Tokens, error) {
	r.mu.Lock()
	if existing, ok := r.inflight[refreshToken]; ok {
		r.mu.Unlock()
		select {
		case <-existing.done:
			return existing.tokens, existing.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	r.inflight[refreshToken] = call
	r.mu.Unlock()

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				call.tokens = nil
				call.err = fmt.Errorf("mcp oauth: refresh panic: %v", rec)
			}
			r.mu.Lock()
			delete(r.inflight, refreshToken)
			r.mu.Unlock()
			close(call.done)
		}()
		tok, err := fn(context.Background())
		call.tokens = tok
		call.err = err
	}()

	select {
	case <-call.done:
		return call.tokens, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Authorizer 为单台远程 MCP 服务提供后台只读鉴权与单飞自动刷新，永不主动拉起浏览器。
type Authorizer struct {
	store     *Store
	server    ServerTarget
	base      http.RoundTripper
	refresher *Refresher
	now       func() time.Time

	warnMu sync.RWMutex
	warn   func(string)
}

// NewAuthorizer 创建绑定到指定服务与凭据存储的后台鉴权器。
func NewAuthorizer(store *Store, server ServerTarget, base http.RoundTripper, refresher *Refresher, now func() time.Time) *Authorizer {
	if base == nil {
		base = http.DefaultTransport
	}
	if refresher == nil {
		refresher = NewRefresher()
	}
	if now == nil {
		now = time.Now
	}
	return &Authorizer{
		store:     store,
		server:    server,
		base:      base,
		refresher: refresher,
		now:       now,
	}
}

// SetWarn 注册后台存储/诊断告警回调，避免静默忽略非致命凭据更新错误。
func (a *Authorizer) SetWarn(fn func(string)) {
	a.warnMu.Lock()
	a.warn = fn
	a.warnMu.Unlock()
}

func (a *Authorizer) warnf(msg string) {
	a.warnMu.RLock()
	fn := a.warn
	a.warnMu.RUnlock()
	if fn != nil && msg != "" {
		fn(redactText(msg))
	}
}

// HTTPClient 返回挂载了当前 Authorizer 且禁止跨站重定向的标准 *http.Client。
func (a *Authorizer) HTTPClient() *http.Client {
	return &http.Client{
		Transport:     a,
		CheckRedirect: checkSameOriginRedirect,
	}
}

// HTTPClientWithTransport 为受限插件连接器保留 OAuth，同时让所有认证与刷新请求遵守指定网络护栏。
func (a *Authorizer) HTTPClientWithTransport(base http.RoundTripper) *http.Client {
	if a == nil {
		return &http.Client{Transport: base, CheckRedirect: checkSameOriginRedirect}
	}
	authorizer := NewAuthorizer(a.store, a.server, base, a.refresher, a.now)
	a.warnMu.RLock()
	authorizer.warn = a.warn
	a.warnMu.RUnlock()
	return authorizer.HTTPClient()
}

// RoundTrip 在发往 MCP 服务的同源 HTTP 请求中注入 Bearer 令牌，按需单飞刷新并处理 401/403 鉴权边界。
func (a *Authorizer) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	// 严格校验请求目标与配置服务同源，非同源请求绝不注入或透传 Authorization 令牌。
	if !sameOriginWithServer(req.URL, a.server.URL) {
		cloned := req.Clone(ctx)
		cloned.Header.Del("Authorization")
		return a.base.RoundTrip(cloned)
	}

	rec, err := a.store.Read(a.server)
	if err != nil {
		return nil, err
	}

	// 临近过期时在发请求前单飞刷新。
	if a.dueForRefresh(rec) {
		if updated, rerr := a.refreshTokens(ctx, rec); rerr == nil && updated != nil {
			rec = *updated
		}
	}

	var bodySnapshot []byte
	if req.Body != nil {
		bodySnapshot, err = io.ReadAll(req.Body)
		_ = req.Body.Close() // 请求体已完整读入快照，关闭原 Body 释放资源
		if err != nil {
			return nil, err
		}
	}

	send := func(token string) (*http.Response, error) {
		cloned := req.Clone(ctx)
		if bodySnapshot != nil {
			cloned.Body = io.NopCloser(bytes.NewReader(bodySnapshot))
			cloned.ContentLength = int64(len(bodySnapshot))
		}
		if token != "" && sameOriginWithServer(cloned.URL, a.server.URL) {
			cloned.Header.Set("Authorization", "Bearer "+token)
		} else {
			cloned.Header.Del("Authorization")
		}
		return a.base.RoundTrip(cloned)
	}

	accessToken := ""
	if rec.Tokens != nil {
		accessToken = rec.Tokens.AccessToken
	}

	resp, err := send(accessToken)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized {
		allowLoopback := isLoopbackDebugURL(a.server.URL)
		baseClient := noCrossOriginClient(&http.Client{Transport: a.base, Timeout: ChallengeTimeout}, allowLoopback)
		wwwAuth := resp.Header.Get("WWW-Authenticate")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // 排空小段错误体以复用底层连接
		_ = resp.Body.Close()                                       // 即将重放或返回错误，释放响应体

		// 若存在可用 refresh_token 且未待提权，单飞刷新后重放一次。
		if rec.Tokens != nil && rec.Tokens.RefreshToken != "" && rec.StepUpScope == "" {
			if updated, rerr := a.refreshTokens(ctx, rec); rerr == nil && updated != nil && updated.Tokens != nil {
				retryResp, serr := send(updated.Tokens.AccessToken)
				if serr != nil {
					return nil, serr
				}
				if retryResp.StatusCode != http.StatusUnauthorized {
					return retryResp, nil
				}
				wwwAuth = retryResp.Header.Get("WWW-Authenticate")
				_, _ = io.Copy(io.Discard, io.LimitReader(retryResp.Body, 4096)) // 排空重试 401 响应体以复用连接
				_ = retryResp.Body.Close()                                       // 释放重试响应体
			} else if isPermanentRefreshFailure(rerr) {
				if ierr := a.invalidateTokens(rec.Tokens.RefreshToken); ierr != nil {
					a.warnf(fmt.Sprintf("清除 %s 已失效 OAuth 令牌失败：%v", a.server.Name, ierr))
				}
			} else if rerr != nil {
				// 临时网络错误、上游 5xx 或非 invalid_grant 的 400/401：保留 refresh_token，向上返回刷新错误而不迫使用户重新登录。
				return nil, rerr
			}
		}

		// 检查目标是否真有 OAuth 元数据；无元数据时提示填写静态 Authorization 请求头。
		params := ParseWWWAuthenticate(wwwAuth)
		discovery, derr := Discover(ctx, baseClient, a.server.URL, params.ResourceMetadataURL)
		if derr != nil {
			var le *LoginError
			if errors.As(derr, &le) && le.Code == LoginErrNoMetadata {
				return nil, fmt.Errorf("MCP server %q requires authentication (401) but offers no OAuth metadata; add an Authorization header if it uses an API key", a.server.Name)
			}
		} else {
			if uerr := a.store.Update(a.server, func(cur Record) *Record {
				cur.Discovery = discovery
				return &cur
			}); uerr != nil {
				a.warnf(fmt.Sprintf("保存 %s 的 OAuth 发现元数据失败：%v", a.server.Name, uerr))
			}
			if rec.Client != nil && rec.Client.Issuer != "" && discovery.AuthorizationServerURL != "" && !SameURL(rec.Client.Issuer, discovery.AuthorizationServerURL) {
				return nil, &NeedsLoginError{Server: a.server.Name, Reason: ReasonIssuer}
			}
		}
		reason := ReasonNever
		if rec.StepUpScope != "" {
			reason = ReasonScope
		} else if rec.Tokens != nil {
			reason = ReasonExpired
		}
		return nil, &NeedsLoginError{Server: a.server.Name, Reason: reason}
	}

	if resp.StatusCode == http.StatusForbidden {
		params := ParseWWWAuthenticate(resp.Header.Get("WWW-Authenticate"))
		if params.Error == "insufficient_scope" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // 排空 403 响应体以复用连接
			_ = resp.Body.Close()                                       // 释放响应体
			if params.Scope != "" {
				if uerr := a.store.Update(a.server, func(cur Record) *Record {
					cur.StepUpScope = MergeScopes(cur.StepUpScope, params.Scope)
					return &cur
				}); uerr != nil {
					a.warnf(fmt.Sprintf("记录 %s 的 OAuth 提权 scope 失败：%v", a.server.Name, uerr))
				}
			}
			return nil, &NeedsLoginError{Server: a.server.Name, Reason: ReasonScope}
		}
	}

	return resp, nil
}

func isPermanentRefreshFailure(err error) bool {
	var te *TokenEndpointError
	if !errors.As(err, &te) {
		return false
	}
	return (te.StatusCode == http.StatusBadRequest || te.StatusCode == http.StatusUnauthorized) &&
		strings.EqualFold(strings.TrimSpace(te.OAuthError), "invalid_grant")
}

func (a *Authorizer) dueForRefresh(rec Record) bool {
	if rec.Tokens == nil || rec.Tokens.RefreshToken == "" || rec.ExpiresAtMs <= 0 || rec.StepUpScope != "" {
		return false
	}
	ahead := RefreshAhead
	if rec.Tokens.ExpiresIn > 0 {
		half := time.Duration(rec.Tokens.ExpiresIn) * time.Second / 2
		if half < ahead {
			ahead = half
		}
	}
	return rec.ExpiresAtMs-a.now().UnixMilli() < ahead.Milliseconds()
}

func (a *Authorizer) refreshTokens(ctx context.Context, rec Record) (*Record, error) {
	if rec.Tokens == nil || rec.Tokens.RefreshToken == "" {
		return nil, errors.New("mcp oauth: no refresh token")
	}
	tokenEndpoint := ""
	if rec.Discovery != nil && rec.Discovery.AuthServerMetadata != nil {
		tokenEndpoint = rec.Discovery.AuthServerMetadata.TokenEndpoint
	}
	allowLoopback := isLoopbackDebugURL(a.server.URL)
	if tokenEndpoint == "" {
		disc, err := Discover(ctx, noCrossOriginClient(&http.Client{Transport: a.base, Timeout: ChallengeTimeout}, allowLoopback), a.server.URL, "")
		if err != nil {
			return nil, err
		}
		rec.Discovery = disc
		tokenEndpoint = disc.AuthServerMetadata.TokenEndpoint
	}
	if _, err := ValidateEndpointURL(tokenEndpoint, allowLoopback); err != nil {
		return nil, err
	}
	usedRefresh := rec.Tokens.RefreshToken
	newTok, err := a.refresher.Do(ctx, a.server.ID+"\x00"+usedRefresh, func(rctx context.Context) (*Tokens, error) {
		// 单飞内部先重读持久化存储：若前序并发协程刚完成轮换写盘，直接复用新令牌杜绝二次消费旧 refresh_token。
		if latest, rerr := a.store.Read(a.server); rerr == nil && latest.Tokens != nil && latest.Tokens.RefreshToken != "" && latest.Tokens.RefreshToken != usedRefresh {
			return latest.Tokens, nil
		}
		form := url.Values{}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", usedRefresh)
		if rec.Client != nil && rec.Client.ClientID != "" {
			form.Set("client_id", rec.Client.ClientID)
			if rec.Client.ClientSecret != "" {
				form.Set("client_secret", rec.Client.ClientSecret)
			}
		}
		tokClient := noCrossOriginClient(&http.Client{Transport: a.base, Timeout: 30 * time.Second}, allowLoopback)
		tok, perr := postTokenEndpoint(rctx, tokClient, tokenEndpoint, form, allowLoopback)
		if perr != nil {
			return nil, perr
		}
		// 部分授权服务器刷新响应不重复下发 refresh_token，保留原刷新令牌。
		if tok.RefreshToken == "" {
			tok.RefreshToken = usedRefresh
		}
		// 在单飞退出前完成落盘，保证后续进入单飞的协程读到的已是最新轮换令牌。
		if uerr := a.store.Update(a.server, func(cur Record) *Record {
			if rec.Discovery != nil {
				cur.Discovery = rec.Discovery
			}
			next := withTokens(cur, tok, a.now())
			return &next
		}); uerr != nil {
			return nil, uerr
		}
		return tok, nil
	})
	if err != nil {
		return nil, err
	}
	latest, rerr := a.store.Read(a.server)
	if rerr != nil {
		updated := withTokens(rec, newTok, a.now())
		return &updated, nil
	}
	return &latest, nil
}

func (a *Authorizer) invalidateTokens(usedRefresh string) error {
	return a.store.Update(a.server, func(cur Record) *Record {
		if cur.Tokens != nil && cur.Tokens.RefreshToken != usedRefresh {
			// 已被其他并发连接成功刷新为新令牌，绝不误删。
			return &cur
		}
		cur.Tokens = nil
		cur.ExpiresAtMs = 0
		return &cur
	})
}

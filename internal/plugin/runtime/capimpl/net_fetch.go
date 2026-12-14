// net_fetch.go 实现受控 net.fetch 网络代理：复用 infra/netguard 抗 SSRF 客户端与 capgate.MatchDomain 域名白名单，
// 支持显式禁用重定向、跨源认证头剥离、大响应体分块传输与按插件隔离的自建企业域名动态放行。
package capimpl

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/netguard"
	"plume/internal/plugin/host/capgate"
)

const (
	defaultFetchTimeout   = 30 * time.Second
	maxFetchTimeout       = 60 * time.Second
	maxFetchRedirects     = 5
	maxExtendedFetchBytes = 24 * 1024 * 1024
	maxFetchChunkBytes    = 176 * 1024
	fetchChunkCacheTTL    = 60 * time.Second
	fetchChunkCacheBudget = 48 * 1024 * 1024
	fetchChunkCacheMaxCnt = 8
	pullRequestsPluginID  = "plume.pull-requests"
)

var (
	errSSRFBlocked  = errors.New("ssrf target blocked")
	errSchemeDenied = errors.New("disallowed url scheme")
	errDomainDenied = errors.New("target domain not in capability allowlist")
)

type fetchRequest struct {
	Method           string            `json:"method,omitempty"`
	URL              string            `json:"url"`
	Headers          map[string]string `json:"headers,omitempty"`
	Body             string            `json:"body,omitempty"`
	TimeoutMs        int               `json:"timeoutMs,omitempty"`
	FollowRedirects  *bool             `json:"followRedirects,omitempty"`
	MaxResponseBytes int64             `json:"maxResponseBytes,omitempty"`
	ChunkBytes       int               `json:"chunkBytes,omitempty"`
	BodyToken        string            `json:"bodyToken,omitempty"`
	Offset           int               `json:"offset,omitempty"`
}

type fetchResult struct {
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body"`
	BodyBase64 string            `json:"bodyBase64,omitempty"`
	BodyToken  string            `json:"bodyToken,omitempty"`
	TotalBytes int               `json:"totalBytes,omitempty"`
	HasMore    bool              `json:"hasMore,omitempty"`
	NextOffset int               `json:"nextOffset,omitempty"`
}

type fetchChunkEntry struct {
	pluginID  string
	rawURL    string
	status    int
	data      []byte
	expiresAt time.Time
}

type netFetchState struct {
	mu            sync.Mutex
	dynDomains    map[string]map[string]int
	chunks        map[string]fetchChunkEntry
	chunkBytes    int64
	cachedModTime time.Time
	cachedSize    int64
	cachedValid   bool
	cachedHosts   []string
}

var (
	netFetchStatesMu sync.Mutex
	netFetchStates   = make(map[weak.Pointer[Router]]*netFetchState)
)

func getNetFetchState(r *Router, create bool) *netFetchState {
	if r == nil {
		return nil
	}
	wp := weak.Make(r)
	netFetchStatesMu.Lock()
	st := netFetchStates[wp]
	if st == nil && create {
		st = &netFetchState{
			dynDomains: make(map[string]map[string]int),
			chunks:     make(map[string]fetchChunkEntry),
		}
		netFetchStates[wp] = st
		runtime.AddCleanup(r, func(k weak.Pointer[Router]) {
			netFetchStatesMu.Lock()
			delete(netFetchStates, k)
			netFetchStatesMu.Unlock()
		}, wp)
	}
	netFetchStatesMu.Unlock()
	return st
}

// AuthorizeNetFetchDomain 为指定插件临时或持久授权精确企业实例主机名（严禁通配符），返回幂等释放函数；
// 目标仍须通过 netguard SSRF 校验且仅对清单已声明 CapNetFetch 的插件生效。
func (r *Router) AuthorizeNetFetchDomain(pluginID, rawHostOrURL string) (func(), bool) {
	pid := strings.TrimSpace(pluginID)
	host, ok := extractExactFetchHost(rawHostOrURL)
	if r == nil || pid == "" || !ok {
		return func() {}, false
	}
	st := getNetFetchState(r, true)
	st.mu.Lock()
	if st.dynDomains[pid] == nil {
		st.dynDomains[pid] = make(map[string]int)
	}
	st.dynDomains[pid][host]++
	st.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			st.mu.Lock()
			if m := st.dynDomains[pid]; m != nil {
				if m[host] <= 1 {
					delete(m, host)
				} else {
					m[host]--
				}
				if len(m) == 0 {
					delete(st.dynDomains, pid)
				}
			}
			st.mu.Unlock()
		})
	}, true
}

// DynamicNetFetchDomains 返回指定插件当前获宿主受控放行的精确企业主机名列表（按 pluginID 隔离）。
func (r *Router) DynamicNetFetchDomains(pluginID string) []string {
	pid := strings.TrimSpace(pluginID)
	if r == nil || pid == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	add := func(h string) {
		if h != "" {
			if _, dup := seen[h]; !dup {
				seen[h] = struct{}{}
				out = append(out, h)
			}
		}
	}
	if st := getNetFetchState(r, false); st != nil {
		st.mu.Lock()
		for h, cnt := range st.dynDomains[pid] {
			if cnt > 0 {
				add(h)
			}
		}
		st.mu.Unlock()
	}
	if pid == pullRequestsPluginID && r.dataDir != "" {
		for _, h := range r.persistedPullRequestHosts() {
			add(h)
		}
	}
	sort.Strings(out)
	return out
}

func (r *Router) persistedPullRequestHosts() []string {
	path, err := r.pluginStorageFile(pullRequestsPluginID, "store.json")
	if err != nil {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		if st := getNetFetchState(r, false); st != nil {
			st.mu.Lock()
			st.cachedValid, st.cachedHosts = false, nil
			st.mu.Unlock()
		}
		return nil
	}
	st := getNetFetchState(r, true)
	st.mu.Lock()
	if st.cachedValid && st.cachedModTime.Equal(info.ModTime()) && st.cachedSize == info.Size() {
		cp := append([]string(nil), st.cachedHosts...)
		st.mu.Unlock()
		return cp
	}
	st.mu.Unlock()

	obj, err := readJSONObjectFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Accounts []struct {
			BaseURL string `json:"baseUrl"`
			Enabled bool   `json:"enabled"`
		} `json:"accounts"`
	}
	if raw := obj["accounts"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &doc)
	}
	seen := make(map[string]struct{}, len(doc.Accounts))
	hosts := make([]string, 0, len(doc.Accounts))
	for _, acct := range doc.Accounts {
		if !acct.Enabled {
			continue
		}
		if h, ok := extractExactFetchHost(acct.BaseURL); ok {
			if _, dup := seen[h]; !dup {
				seen[h] = struct{}{}
				hosts = append(hosts, h)
			}
		}
	}
	sort.Strings(hosts)
	st.mu.Lock()
	st.cachedModTime, st.cachedSize, st.cachedValid = info.ModTime(), info.Size(), true
	st.cachedHosts = append([]string(nil), hosts...)
	st.mu.Unlock()
	return hosts
}

func (r *Router) handleNetFetch(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in fetchRequest
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(req.Action), "read_chunk") {
		return r.handleNetFetchReadChunk(req.Caller.PluginID, in)
	}
	method, err := normalizeFetchMethod(in.Method)
	if err != nil {
		return nil, err
	}
	parsedURL, err := parseFetchURL(in.URL)
	if err != nil {
		return nil, err
	}
	allowedDomains := r.effectiveNetFetchDomains(req.Caller)
	enforceSSRF := r.httpClient == nil
	if err := validateFetchTarget(parsedURL, allowedDomains, enforceSSRF); err != nil {
		return nil, mapFetchError(ctx, nil, err)
	}

	timeout := defaultFetchTimeout
	if in.TimeoutMs > 0 {
		timeout = min(time.Duration(in.TimeoutMs)*time.Millisecond, maxFetchTimeout)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if in.Body != "" {
		bodyReader = strings.NewReader(in.Body)
	}
	httpReq, err := http.NewRequestWithContext(fetchCtx, method, parsedURL.String(), bodyReader)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid fetch request: "+err.Error())
	}
	for k, v := range in.Headers {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	followRedirects := in.FollowRedirects == nil || *in.FollowRedirects
	client, ownedClient := r.buildFetchClient(timeout, allowedDomains, enforceSSRF, followRedirects)
	if ownedClient {
		defer client.CloseIdleConnections()
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, mapFetchError(ctx, fetchCtx, err)
	}
	defer resp.Body.Close()

	limit := r.resolveFetchLimit(in.MaxResponseBytes)
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, mapFetchError(ctx, fetchCtx, err)
	}
	if int64(len(rawBody)) > limit {
		return nil, pluginapi.NewError(pluginapi.CodeQuotaExceeded, fmt.Sprintf("response body exceeds %d byte limit", limit))
	}

	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[k] = strings.Join(vals, ", ")
		}
	}
	if in.ChunkBytes > 0 {
		chunkSize := min(in.ChunkBytes, maxFetchChunkBytes)
		if len(rawBody) > chunkSize {
			token, putErr := r.putFetchChunkBuffer(req.Caller.PluginID, parsedURL.String(), resp.StatusCode, rawBody)
			if putErr != nil {
				return nil, putErr
			}
			return marshalJSON(fetchResult{
				Status: resp.StatusCode, Headers: headers,
				BodyBase64: base64.StdEncoding.EncodeToString(rawBody[:chunkSize]),
				BodyToken:  token, TotalBytes: len(rawBody), HasMore: true, NextOffset: chunkSize,
			})
		}
	}
	return marshalJSON(fetchResult{Status: resp.StatusCode, Headers: headers, Body: string(rawBody), TotalBytes: len(rawBody)})
}

func (r *Router) handleNetFetchReadChunk(pluginID string, in fetchRequest) (json.RawMessage, error) {
	token := strings.TrimSpace(in.BodyToken)
	if token == "" || in.Offset < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch read_chunk requires bodyToken and non-negative offset")
	}
	parsedURL, err := parseFetchURL(in.URL)
	if err != nil {
		return nil, err
	}
	st := getNetFetchState(r, false)
	if st == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "net.fetch body token expired or missing")
	}
	now := time.Now()
	st.mu.Lock()
	evictExpiredFetchChunksLocked(st, now)
	entry, ok := st.chunks[token]
	if !ok || entry.pluginID != pluginID || entry.rawURL != parsedURL.String() {
		st.mu.Unlock()
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "net.fetch body token expired or missing")
	}
	total := len(entry.data)
	if in.Offset > total {
		st.mu.Unlock()
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch chunk offset out of range")
	}
	chunkSize := maxFetchChunkBytes
	if in.ChunkBytes > 0 && in.ChunkBytes < chunkSize {
		chunkSize = in.ChunkBytes
	}
	end := min(in.Offset+chunkSize, total)
	chunk := append([]byte(nil), entry.data[in.Offset:end]...)
	hasMore := end < total
	if !hasMore {
		delete(st.chunks, token)
		st.chunkBytes -= int64(len(entry.data))
	} else {
		entry.expiresAt = now.Add(fetchChunkCacheTTL)
		st.chunks[token] = entry
	}
	st.mu.Unlock()
	return marshalJSON(fetchResult{
		Status: entry.status, BodyBase64: base64.StdEncoding.EncodeToString(chunk),
		BodyToken: token, TotalBytes: total, HasMore: hasMore, NextOffset: end,
	})
}

func (r *Router) putFetchChunkBuffer(pluginID, rawURL string, status int, data []byte) (string, error) {
	if int64(len(data)) > fetchChunkCacheBudget {
		return "", pluginapi.NewError(pluginapi.CodeQuotaExceeded, "response body exceeds chunk buffer budget")
	}
	var rawTok [16]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return "", pluginapi.NewError(pluginapi.CodeHandlerError, "failed to allocate chunk token")
	}
	token, now := hex.EncodeToString(rawTok[:]), time.Now()
	st := getNetFetchState(r, true)
	st.mu.Lock()
	evictExpiredFetchChunksLocked(st, now)
	for len(st.chunks) >= fetchChunkCacheMaxCnt || st.chunkBytes+int64(len(data)) > fetchChunkCacheBudget {
		if !evictOldestFetchChunkLocked(st) {
			break
		}
	}
	st.chunks[token] = fetchChunkEntry{pluginID: pluginID, rawURL: rawURL, status: status, data: data, expiresAt: now.Add(fetchChunkCacheTTL)}
	st.chunkBytes += int64(len(data))
	st.mu.Unlock()
	return token, nil
}

func evictExpiredFetchChunksLocked(st *netFetchState, now time.Time) {
	for tok, e := range st.chunks {
		if !e.expiresAt.After(now) {
			delete(st.chunks, tok)
			st.chunkBytes -= int64(len(e.data))
		}
	}
}

func evictOldestFetchChunkLocked(st *netFetchState) bool {
	var oldestTok string
	var oldestExp time.Time
	for tok, e := range st.chunks {
		if oldestTok == "" || e.expiresAt.Before(oldestExp) {
			oldestTok, oldestExp = tok, e.expiresAt
		}
	}
	if oldestTok == "" {
		return false
	}
	st.chunkBytes -= int64(len(st.chunks[oldestTok].data))
	delete(st.chunks, oldestTok)
	return true
}

func (r *Router) resolveFetchLimit(requested int64) int64 {
	limit := r.maxFetchBytes
	if limit <= 0 {
		limit = defaultMaxFetchBytes
	}
	if requested <= 0 {
		return limit
	}
	if requested < limit {
		return requested
	}
	// 测试显式调小 MaxFetchBytes（< 默认 4 MiB）时维持测试硬上限；生产默认 4 MiB 时允许按需扩至 24 MiB。
	if limit >= defaultMaxFetchBytes {
		return min(requested, maxExtendedFetchBytes)
	}
	return limit
}

func (r *Router) effectiveNetFetchDomains(caller capgate.CallerIdentity) []string {
	static := callerNetFetchDomains(caller)
	if len(static) == 0 {
		return nil
	}
	extra := r.DynamicNetFetchDomains(caller.PluginID)
	if len(extra) == 0 {
		return static
	}
	seen := make(map[string]struct{}, len(static)+len(extra))
	merged := make([]string, 0, len(static)+len(extra))
	for _, list := range [][]string{static, extra} {
		for _, d := range list {
			if _, dup := seen[d]; !dup {
				seen[d] = struct{}{}
				merged = append(merged, d)
			}
		}
	}
	return merged
}

func (r *Router) buildFetchClient(timeout time.Duration, allowedDomains []string, enforceSSRF, followRedirects bool) (*http.Client, bool) {
	wrapRedirect := func(base func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
		if !followRedirects {
			return func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		return func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= maxFetchRedirects {
				return fmt.Errorf("too many redirects (max %d)", maxFetchRedirects)
			}
			if err := validateFetchTarget(nextReq.URL, allowedDomains, enforceSSRF); err != nil {
				return err
			}
			// 跨源重定向自动剥离认证凭据，避免令牌与私钥头泄漏到第三方目标。
			if len(via) > 0 && (!sameOrigin(via[0].URL, nextReq.URL) || !sameOrigin(via[len(via)-1].URL, nextReq.URL)) {
				for _, h := range []string{"Authorization", "Proxy-Authorization", "Cookie", "PRIVATE-TOKEN", "X-Api-Key"} {
					nextReq.Header.Del(h)
				}
			}
			if base != nil {
				if err := base(nextReq, via); err != nil {
					if enforceSSRF && isNetguardPolicyError(err) {
						return fmt.Errorf("%w: %v", errSSRFBlocked, err)
					}
					return err
				}
			}
			return nil
		}
	}
	if r.httpClient != nil {
		cloned := *r.httpClient
		cloned.CheckRedirect = wrapRedirect(r.httpClient.CheckRedirect)
		return &cloned, false
	}
	var hostValidator func(host string) error
	if len(allowedDomains) > 0 {
		hostValidator = func(host string) error {
			if !capgate.MatchDomain(host, allowedDomains) {
				return fmt.Errorf("%w: %s", errDomainDenied, host)
			}
			return nil
		}
	}
	client := netguard.NewClient(netguard.Options{
		Timeout: timeout, MaxRedirects: maxFetchRedirects, AllowHTTP: true,
		AllowLoopback: false, AllowTunnelFakeIP: true, HostValidator: hostValidator,
	})
	client.CheckRedirect = wrapRedirect(client.CheckRedirect)
	return client, true
}

func extractExactFetchHost(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if h == "" || len(h) > 253 || strings.ContainsAny(h, "*:/ \t\r\n") || !capgate.MatchDomain(h, []string{h}) {
		return "", false
	}
	return h, true
}

func parseFetchURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch requires url")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid fetch url")
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("%s: %s", errSchemeDenied.Error(), u.Scheme))
	}
	if u.Hostname() == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "fetch url missing host")
	}
	return u, nil
}

func validateFetchTarget(u *url.URL, allowedDomains []string, enforceSSRF bool) error {
	if u == nil {
		return errSchemeDenied
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: %s", errSchemeDenied, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: empty host", errSSRFBlocked)
	}
	if len(allowedDomains) > 0 && !capgate.MatchDomain(host, allowedDomains) {
		return fmt.Errorf("%w: %s", errDomainDenied, host)
	}
	if enforceSSRF {
		if _, err := netguard.ValidateURL(u.String(), true, false); err != nil {
			return fmt.Errorf("%w: %v", errSSRFBlocked, err)
		}
	}
	return nil
}

func callerNetFetchDomains(caller capgate.CallerIdentity) []string {
	for _, g := range caller.Capabilities {
		if g.Name == pluginapi.CapNetFetch && len(g.Domains) > 0 {
			return g.Domains
		}
	}
	return nil
}

func normalizeFetchMethod(raw string) (string, error) {
	m := strings.ToUpper(strings.TrimSpace(raw))
	if m == "" {
		return http.MethodGet, nil
	}
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return m, nil
	default:
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported http method %q", raw))
	}
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func isNetguardPolicyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errSSRFBlocked) || errors.Is(err, errSchemeDenied) || errors.Is(err, errDomainDenied) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"ssrf", "loopback", "private", "link-local", "link local", "multicast", "unspecified",
		"reserved", "disallowed", "not allowed", "blocked", "forbidden", "non-global", "local address", "localhost",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

func mapFetchError(parentCtx, fetchCtx context.Context, err error) error {
	if errors.Is(err, errSSRFBlocked) || errors.Is(err, errSchemeDenied) || errors.Is(err, errDomainDenied) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		return capgate.ContextError(parentCtx)
	}
	if errors.Is(err, context.DeadlineExceeded) || (fetchCtx != nil && errors.Is(fetchCtx.Err(), context.DeadlineExceeded)) {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "net.fetch timed out")
	}
	if errors.Is(err, context.Canceled) {
		return pluginapi.NewError(pluginapi.CodeCancelled, "net.fetch cancelled")
	}
	if isNetguardPolicyError(err) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	}
	return pluginapi.NewError(pluginapi.CodeHandlerError, "net.fetch failed: "+err.Error())
}

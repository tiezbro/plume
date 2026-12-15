// market_remote.go 负责从远端（或测试本机回环）安全拉取 registry-v2.json 目录索引、README 与 PNG 图标，
// 提供 5 分钟 TTL 缓存、大小上限与断网保旧降级能力。
package market

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCatalogURL 是官方 plume-plugins GitHub Pages v2 市场索引地址。
	DefaultCatalogURL = "https://wjiaaa.github.io/plume-plugins/registry-v2.json"
	// CacheTTL 是市场索引内存缓存有效期（5 分钟）。
	CacheTTL = 5 * time.Minute
	// RevalidateMinInterval 是重新打开市场页静默增量校验的最小防抖间隔（30 秒），避免高频切页重复请求。
	RevalidateMinInterval = 30 * time.Second

	maxIndexBytes   int64 = 8 * 1024 * 1024
	maxReadmeBytes  int64 = 1 * 1024 * 1024
	maxIconBytes    int64 = 1 * 1024 * 1024
	maxPackageBytes int64 = 64 * 1024 * 1024
	maxCacheEntries       = 256
	indexTimeout          = 15 * time.Second
	packageTimeout        = 90 * time.Second
)

var (
	sha256HexRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	pngSignature = []byte{137, 80, 78, 71, 13, 10, 26, 10}
)

// ClientOptions 配置市场远程客户端的可选地址、HTTP 客户端、目标平台与时钟。
type ClientOptions struct {
	CatalogURL string
	HTTPClient *http.Client
	Target     string
	Clock      func() time.Time
}

type iconFlight struct {
	done chan struct{}
	raw  []byte
	err  error
}

// Client 提供带 5 分钟缓存的在线市场目录、README、图标与受检安装包拉取能力。
type Client struct {
	catalogURL    string
	allowLoopback bool
	httpClient    *http.Client
	target        string
	now           func() time.Time

	mu                  sync.RWMutex
	entries             []Entry
	fetchedAt           time.Time
	lastRevalidateAt    time.Time
	loaded              bool
	lastErr             string
	catalogETag         string
	catalogLastModified string
	catalogHash         [32]byte
	hasCatalogHash      bool
	readmeCache         map[string]string
	iconCache           map[string][]byte
	iconFlights         map[string]*iconFlight
}

// NewClient 构造市场客户端；未显式传入 CatalogURL 时读取 PLUME_MARKET_URL 或回退 DefaultCatalogURL。
func NewClient(opts ClientOptions) *Client {
	rawURL := strings.TrimSpace(opts.CatalogURL)
	if rawURL == "" {
		if env := strings.TrimSpace(os.Getenv("PLUME_MARKET_URL")); env != "" {
			rawURL = env
		} else {
			rawURL = DefaultCatalogURL
		}
	}
	allowLoopback := false
	if parsed, err := url.Parse(rawURL); err == nil {
		allowLoopback = isLoopbackHost(parsed.Hostname())
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = newSafeHTTPClient(allowLoopback)
	}
	target := strings.TrimSpace(opts.Target)
	if target == "" {
		target = TargetPlatform()
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Client{
		catalogURL:    rawURL,
		allowLoopback: allowLoopback,
		httpClient:    hc,
		target:        target,
		now:           clock,
		readmeCache:   map[string]string{},
		iconCache:     map[string][]byte{},
		iconFlights:   map[string]*iconFlight{},
	}
}

// Cached 返回当前已缓存的市场条目与状态快照（零网络 I/O）。
func (c *Client) Cached() CatalogSnapshot {
	if c == nil {
		return CatalogSnapshot{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	copied := make([]Entry, len(c.entries))
	copy(copied, c.entries)
	return CatalogSnapshot{
		Entries:      copied,
		FetchedAt:    c.fetchedAt,
		Loaded:       c.loaded,
		CatalogError: c.lastErr,
	}
}

// NeedsRefresh 报告缓存是否为空或已超出 5 分钟有效期。
func (c *Client) NeedsRefresh() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.loaded || c.now().Sub(c.fetchedAt) >= CacheTTL
}

// FetchCatalog 拉取并解析远端 registry-v2.json；失败时保留上次已加载条目并记录错误。
func (c *Client) FetchCatalog(ctx context.Context, force bool) (CatalogSnapshot, error) {
	if c == nil {
		return CatalogSnapshot{}, errors.New("market: nil client")
	}
	if !force && !c.NeedsRefresh() {
		return c.Cached(), nil
	}
	snap, _, err := c.fetchCatalogConditional(ctx, true)
	return snap, err
}

// RevalidateCatalog 以 HTTP ETag / Last-Modified 条件请求及内容 SHA-256 增量校验远端索引，
// 返回最新快照与条目是否发生实质变化（changed=false 时零重解析、零图标重拉，供重进市场页后台无感增量刷新）。
func (c *Client) RevalidateCatalog(ctx context.Context, force bool) (CatalogSnapshot, bool, error) {
	if c == nil {
		return CatalogSnapshot{}, false, errors.New("market: nil client")
	}
	if !force {
		c.mu.RLock()
		loaded := c.loaded
		lastAt := c.lastRevalidateAt
		c.mu.RUnlock()
		if loaded && !lastAt.IsZero() && c.now().Sub(lastAt) < RevalidateMinInterval {
			return c.Cached(), false, nil
		}
	}
	return c.fetchCatalogConditional(ctx, force)
}

func (c *Client) fetchCatalogConditional(ctx context.Context, recordErr bool) (CatalogSnapshot, bool, error) {
	base, err := AllowedURL(c.catalogURL)
	if err != nil {
		if recordErr {
			c.setError(err.Error())
		}
		return c.Cached(), false, err
	}
	c.mu.RLock()
	etag, lastMod := c.catalogETag, c.catalogLastModified
	prevHash, hasHash := c.catalogHash, c.hasCatalogHash
	wasLoaded := c.loaded
	c.mu.RUnlock()

	body, notModified, newETag, newLastMod, err := c.fetchBytesConditional(ctx, base, maxIndexBytes, indexTimeout, etag, lastMod)
	if err != nil {
		if recordErr {
			c.setError(err.Error())
		}
		return c.Cached(), false, err
	}
	now := c.now()
	if notModified && wasLoaded {
		c.mu.Lock()
		c.fetchedAt = now
		c.lastRevalidateAt = now
		c.lastErr = ""
		if newETag != "" {
			c.catalogETag = newETag
		}
		if newLastMod != "" {
			c.catalogLastModified = newLastMod
		}
		c.mu.Unlock()
		return c.Cached(), false, nil
	}
	sum := sha256.Sum256(body)
	if wasLoaded && hasHash && sum == prevHash {
		c.mu.Lock()
		c.fetchedAt = now
		c.lastRevalidateAt = now
		c.lastErr = ""
		if newETag != "" {
			c.catalogETag = newETag
		}
		if newLastMod != "" {
			c.catalogLastModified = newLastMod
		}
		c.mu.Unlock()
		return c.Cached(), false, nil
	}
	entries, err := parseCatalogJSON(body, base, c.target)
	if err != nil {
		if recordErr {
			c.setError(err.Error())
		}
		return c.Cached(), false, err
	}
	c.mu.Lock()
	c.entries = entries
	c.fetchedAt = now
	c.lastRevalidateAt = now
	c.loaded = true
	c.lastErr = ""
	c.catalogHash = sum
	c.hasCatalogHash = true
	if newETag != "" {
		c.catalogETag = newETag
	}
	if newLastMod != "" {
		c.catalogLastModified = newLastMod
	}
	c.mu.Unlock()
	return c.Cached(), true, nil
}

// FetchReadme 按条目 ID 与版本拉取并缓存 README.md 文本。
func (c *Client) FetchReadme(ctx context.Context, e Entry) (string, error) {
	if c == nil {
		return "", errors.New("market: nil client")
	}
	if strings.TrimSpace(e.ReadmeURL) == "" {
		return "", nil
	}
	key := e.ID + "@" + e.Version
	c.mu.RLock()
	if cached, ok := c.readmeCache[key]; ok {
		c.mu.RUnlock()
		return cached, nil
	}
	c.mu.RUnlock()

	u, err := AllowedURLForBase(e.ReadmeURL, c.allowLoopback)
	if err != nil {
		return "", err
	}
	raw, err := c.fetchBytes(ctx, u, maxReadmeBytes, indexTimeout)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(raw))
	c.mu.Lock()
	if len(c.readmeCache) >= maxCacheEntries {
		clear(c.readmeCache)
	}
	c.readmeCache[key] = text
	c.mu.Unlock()
	return text, nil
}

// FetchIcon 拉取并验证条目 PNG 图标字节（带容量有界缓存与 in-flight 去重防并发风暴）。
func (c *Client) FetchIcon(ctx context.Context, e Entry) ([]byte, error) {
	if c == nil || strings.TrimSpace(e.IconURL) == "" {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if cached, ok := c.iconCache[e.IconURL]; ok {
		c.mu.Unlock()
		return cached, nil
	}
	if fl, inFlight := c.iconFlights[e.IconURL]; inFlight {
		c.mu.Unlock()
		select {
		case <-fl.done:
			return fl.raw, fl.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fl := &iconFlight{done: make(chan struct{})}
	c.iconFlights[e.IconURL] = fl
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.iconFlights, e.IconURL)
		c.mu.Unlock()
		close(fl.done)
	}()

	u, err := AllowedURLForBase(e.IconURL, c.allowLoopback)
	if err != nil {
		fl.err = err
		return nil, err
	}
	raw, err := c.fetchBytes(ctx, u, maxIconBytes, indexTimeout)
	if err != nil {
		fl.err = err
		return nil, err
	}
	if len(raw) <= len(pngSignature) || !bytes.Equal(raw[:len(pngSignature)], pngSignature) {
		fl.err = errors.New("market: icon is not a valid PNG")
		return nil, fl.err
	}
	c.mu.Lock()
	if len(c.iconCache) >= maxCacheEntries {
		clear(c.iconCache)
	}
	c.iconCache[e.IconURL] = raw
	c.mu.Unlock()
	fl.raw = raw
	return raw, nil
}

// FetchIconsStream 并发（上限 8 路）按输入优先序拉取有效 PNG 图标字节，每完成一条立即回调以便 UI 流式上屏。
func (c *Client) FetchIconsStream(ctx context.Context, entries []Entry, onEach func(iconURL string, raw []byte)) {
	if c == nil || len(entries) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	unique := make([]Entry, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		u := strings.TrimSpace(e.IconURL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		unique = append(unique, e)
	}
	if len(unique) == 0 {
		return
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, entry := range unique {
		e := entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if raw, err := c.FetchIcon(ctx, e); err == nil && len(raw) > 0 && onEach != nil {
				onEach(e.IconURL, raw)
			}
		}()
	}
	wg.Wait()
}

// FetchIcons 并发（上限 8 路）预取一批市场条目的有效 PNG 图标字节，单条失败静默跳过不影响其余条目。
func (c *Client) FetchIcons(ctx context.Context, entries []Entry) map[string][]byte {
	if c == nil || len(entries) == 0 {
		return nil
	}
	out := make(map[string][]byte, len(entries))
	var mu sync.Mutex
	c.FetchIconsStream(ctx, entries, func(iconURL string, raw []byte) {
		mu.Lock()
		out[iconURL] = raw
		mu.Unlock()
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c *Client) setError(msg string) {
	c.mu.Lock()
	c.lastErr = msg
	c.mu.Unlock()
}

func (c *Client) fetchBytes(ctx context.Context, target *url.URL, limit int64, timeout time.Duration) ([]byte, error) {
	raw, _, _, _, err := c.fetchBytesConditional(ctx, target, limit, timeout, "", "")
	return raw, err
}

func (c *Client) fetchBytesConditional(
	ctx context.Context, target *url.URL, limit int64, timeout time.Duration, ifNoneMatch, ifModifiedSince string,
) (raw []byte, notModified bool, etag, lastMod string, err error) {
	if _, err := AllowedURLForBase(target.String(), c.allowLoopback); err != nil {
		return nil, false, "", "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, false, "", "", err
	}
	if strings.TrimSpace(ifNoneMatch) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(ifNoneMatch))
	}
	if strings.TrimSpace(ifModifiedSince) != "" {
		req.Header.Set("If-Modified-Since", strings.TrimSpace(ifModifiedSince))
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, false, "", "", err
	}
	defer resp.Body.Close()
	etag = strings.TrimSpace(resp.Header.Get("ETag"))
	lastMod = strings.TrimSpace(resp.Header.Get("Last-Modified"))
	if resp.StatusCode == http.StatusNotModified {
		return nil, true, etag, lastMod, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, "", "", fmt.Errorf("market: %s HTTP %d", target.Path, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, false, "", "", fmt.Errorf("market: %s exceeds limit (%d > %d)", target.Path, resp.ContentLength, limit)
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, false, "", "", err
	}
	if int64(len(raw)) > limit {
		return nil, false, "", "", fmt.Errorf("market: %s exceeds limit (%d bytes)", target.Path, limit)
	}
	return raw, false, etag, lastMod, nil
}

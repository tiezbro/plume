// protocol.go 定义共享截图并发闸门 CaptureGate、插件租约 Lease、五元组 PageBinding、
// 无头页面驱动抽象 PageDriver/PageHandle、plume-local 令牌登记/吊销以及自定义协议与桥接路由守卫。
package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"plume/internal/app/state/extensions/browserdata"
)

const (
	maxBridgeRequestBytes = 32 * 1024
	maxLocalHTMLBytes     = 16 * 1024 * 1024
)

var (
	// ErrCaptureTimeout 表示底层 WebView 截图回调在限定时间内未返回（常见于 Windows 隐藏态 WebView2）。
	ErrCaptureTimeout = errors.New("webview capture timed out")
	// ErrCaptureBusy 表示同一 WebView 上一次阻塞截图仍在途，拒绝并发叠加新的阻塞协程。
	ErrCaptureBusy = errors.New("webview capture already in flight")
)

// CaptureGate 保证单个 WebView 实例同一时刻最多只有 1 个在途阻塞截图操作，支持 ctx.Done() 与超时退出。
type CaptureGate struct {
	inFlight atomic.Bool
}

type captureResult struct {
	data []byte
	err  error
}

// Run 在上下文取消、超时与单实例防重入闸门下执行 fn；timeout <= 0 时仅响应 ctx.Done()。
func (g *CaptureGate) Run(ctx context.Context, timeout time.Duration, fn func() ([]byte, error)) ([]byte, error) {
	if fn == nil {
		return nil, errors.New("webview capture function is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g != nil && !g.inFlight.CompareAndSwap(false, true) {
		return nil, ErrCaptureBusy
	}

	resCh := make(chan captureResult, 1)
	go func() {
		defer func() {
			if g != nil {
				g.inFlight.Store(false)
			}
		}()
		data, err := fn()
		resCh <- captureResult{data: data, err: err}
	}()

	var timer *time.Timer
	var timerCh <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		timerCh = timer.C
	}
	select {
	case res := <-resCh:
		return res.data, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timerCh:
		return nil, ErrCaptureTimeout
	}
}

// WebViewSessionKind 标识 WebView 所绑定的物理隔离会话分区类型。
type WebViewSessionKind string

const (
	// SessionEphemeral 表示零落盘临时隔离会话（供 plume-preview 沙箱预览独占）。
	SessionEphemeral WebViewSessionKind = "ephemeral"
	// SessionPersistentBrowser 表示持久化独立分区 "plume-browser"（供内置浏览器独占）。
	SessionPersistentBrowser WebViewSessionKind = "plume-browser"
)

// Lease 唯一标识一次插件运行实例对宿主 WebView 与协议资源的持有租约。
type Lease struct {
	PluginID    string `json:"pluginId"`
	InstanceGen uint64 `json:"instanceGen"`
}

// Valid 报告租约是否包含非空插件标识与正数运行世代号。
func (l Lease) Valid() bool {
	return strings.TrimSpace(l.PluginID) != "" && l.InstanceGen > 0
}

// Normalize 返回去除空白后的规范租约值。
func (l Lease) Normalize() Lease {
	return Lease{PluginID: strings.TrimSpace(l.PluginID), InstanceGen: l.InstanceGen}
}

// PageBinding 描述原生 WebView 页面与插件租约、会话、资源及表面挂载世代的强绑定五元组。
type PageBinding struct {
	Lease      Lease  `json:"lease"`
	SessionID  string `json:"sessionId"`
	ResourceID string `json:"resourceId"`
	SurfaceID  string `json:"surfaceId"`
	MountSeq   uint64 `json:"mountSeq"`
}

// Valid 报告五元组绑定字段是否完整合法。
func (b PageBinding) Valid() bool {
	return b.Lease.Valid() &&
		strings.TrimSpace(b.SessionID) != "" &&
		strings.TrimSpace(b.ResourceID) != "" &&
		strings.TrimSpace(b.SurfaceID) != "" &&
		b.MountSeq > 0
}

// Normalize 返回规范化空白后的五元组绑定副本。
func (b PageBinding) Normalize() PageBinding {
	return PageBinding{
		Lease:      b.Lease.Normalize(),
		SessionID:  strings.TrimSpace(b.SessionID),
		ResourceID: strings.TrimSpace(b.ResourceID),
		SurfaceID:  strings.TrimSpace(b.SurfaceID),
		MountSeq:   b.MountSeq,
	}
}

// WebViewFactory 抽象指定窗口内创建原生 *mygo.WebView 的工厂函数。
type WebViewFactory func(mygo.WebViewOptions) (*mygo.WebView, error)

// PageHandle 封装底层原生 WebView 或无头假页面的最小受控操作契约。
type PageHandle interface {
	WebView() *mygo.WebView
	Page() *mygo.Page
	SessionKind() WebViewSessionKind
	Untrusted() bool
	DevToolsMode() mygo.DevTools
	PreloadAllFrames() bool
	LoadURL(rawURL string) error
	EvalContext(ctx context.Context, code string) (any, error)
	CapturePage() ([]byte, error)
	CaptureGate() *CaptureGate
	IsDestroyed() bool
	Destroy()
}

// PageCreateRequest 描述预览页或受控 WebView 页面的创建参数。
type PageCreateRequest struct {
	Binding          PageBinding
	SessionKind      WebViewSessionKind
	URL              string
	PreloadScript    string
	PreloadAllFrames bool
	DevTools         mygo.DevTools
	SwipeNavigation  bool
	IsCheck          bool
	Factory          WebViewFactory
	OnFinishLoad     chan<- struct{}
	OnBeforeLoad     func(pg *mygo.Page) error
}

// BrowserPageCreateRequest 描述内置浏览器标签页的创建参数（携带五元组绑定与策略上下文）。
type BrowserPageCreateRequest struct {
	Binding    PageBinding
	Target     ResolvedTarget
	PolicyOpts PolicyOptions
	Factory    WebViewFactory
	FromAgent  bool
}

// PageDriver 抽象底层 WebView 页面与浏览器会话创建驱动，允许生产 MyGo 驱动与无头测试夹具互换。
type PageDriver interface {
	NewPreviewPage(ctx context.Context, req PageCreateRequest) (PageHandle, error)
	NewBrowserPage(ctx context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error)
	BrowserSession() *mygo.Session
	SetCookie(c SyncCookie) error
	DeleteCookie(c SyncCookie) error
	ClearSiteData() error
	Close()
}

type callerPageCtxKey struct{}

var (
	protocolsOnce       sync.Once
	protocolsRegistered atomic.Bool
	activeService       atomic.Pointer[Service]
)

// RegisterProtocols 在 mygo.NewWindow 前幂等注册 plume-preview 与 plume-local 自定义协议。
func RegisterProtocols() {
	protocolsOnce.Do(func() {
		if !mygo.Protocol.IsHandled(PreviewScheme) {
			_ = mygo.Protocol.Handle(PreviewScheme, PreviewHTTPHandler())
		}
		if !mygo.Protocol.IsHandled(LocalScheme) {
			_ = mygo.Protocol.Handle(LocalScheme, LocalHTMLHandler())
		}
		protocolsRegistered.Store(true)
	})
}

// ProtocolsRegistered 报告自定义协议是否已完成注册。
func ProtocolsRegistered() bool {
	return protocolsRegistered.Load()
}

// BindActiveService 绑定或清空当前处理 plume-preview 与 plume-local 协议请求的活跃桌面宿主服务。
func BindActiveService(svc *Service) {
	activeService.Store(svc)
}

// ActiveService 返回当前已绑定的桌面 WebView 宿主服务。
func ActiveService() *Service {
	return activeService.Load()
}

// WithCallerPage 在测试上下文中注入确定性的请求来源 *mygo.Page，避免并发测试竞争全局钩子。
func WithCallerPage(ctx context.Context, pg *mygo.Page) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerPageCtxKey{}, pg)
}

func callerPageFromRequest(r *http.Request) *mygo.Page {
	if r == nil {
		return nil
	}
	if injected, ok := r.Context().Value(callerPageCtxKey{}).(*mygo.Page); ok {
		return injected
	}
	return mygo.CallerPage(r.Context())
}

// SnapshotURL 返回指定预览快照在 plume-preview 自定义协议下的入口地址。
func SnapshotURL(snapshotID string) string {
	return PreviewScheme + "://" + strings.TrimSpace(snapshotID) + "/index.html"
}

// LocalHTMLURL 返回指定受控令牌在 plume-local 自定义协议下的入口地址。
func LocalHTMLURL(token string) string {
	return LocalScheme + "://" + strings.TrimSpace(token) + "/index.html"
}

// PreviewHTTPHandler 返回供 plume-preview 自定义协议与无头 HTTP 测试共用的处理器。
func PreviewHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc := ActiveService()
		if svc == nil || svc.closed.Load() {
			http.Error(w, "preview host inactive", http.StatusServiceUnavailable)
			return
		}
		snapID := strings.TrimSpace(r.URL.Host)
		if ValidateSnapshotID(snapID) != nil {
			http.NotFound(w, r)
			return
		}
		origin := PreviewScheme + "://" + snapID
		w.Header().Set("Content-Security-Policy", BuildStrictCSP(origin))
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		caller := callerPageFromRequest(r)
		if !svc.AuthorizePreviewCaller(snapID, caller, false) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		reqPath := strings.TrimPrefix(r.URL.Path, "/")
		if reqPath == "__plume_bridge" {
			handlePreviewBridgePost(w, r, svc, snapID, caller)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		snap, ok := svc.previewStore.Get(snapID)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if reqPath == "" || reqPath == "index.html" || reqPath == "index.htm" {
			htmlBody, err := svc.previewStore.ResolveEntryHTML(snap)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			full := InjectBridgeScript(htmlBody, snap.State)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, full)
			}
			return
		}
		if snap.SourceKind != SourceFiles {
			http.NotFound(w, r)
			return
		}
		clean := filepath.ToSlash(filepath.Clean(reqPath))
		if strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		content, exists := snap.Files[clean]
		if !exists {
			http.NotFound(w, r)
			return
		}
		ct := mime.TypeByExtension(filepath.Ext(clean))
		if ct == "" {
			ct = "text/plain; charset=utf-8"
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, content)
		}
	})
}

type previewBridgeMessage struct {
	Type    string          `json:"type"`
	State   json.RawMessage `json:"state,omitempty"`
	Schema  *TweakSchema    `json:"schema,omitempty"`
	Text    string          `json:"text,omitempty"`
	Message string          `json:"message,omitempty"`
}

func handlePreviewBridgePost(w http.ResponseWriter, r *http.Request, svc *Service, snapID string, caller *mygo.Page) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBridgeRequestBytes+1))
	if err != nil || len(raw) > maxBridgeRequestBytes {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	var msg previewBridgeMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	switch msg.Type {
	case "state":
		if err := svc.handleBridgeState(snapID, msg.State); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "tweak":
		if msg.Schema == nil {
			http.Error(w, "missing tweak schema", http.StatusBadRequest)
			return
		}
		if err := svc.handleBridgeTweak(snapID, *msg.Schema); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "send":
		if !svc.AuthorizePreviewCaller(snapID, caller, true) {
			http.Error(w, ErrSendUntrusted.Error(), http.StatusForbidden)
			return
		}
		if err := svc.handleBridgeSend(r.Context(), snapID, msg.Text); err != nil {
			status := http.StatusForbidden
			if errors.Is(err, ErrSendTooLong) {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}
	case "error":
		svc.handleBridgeError(snapID, msg.Message)
	default:
		http.Error(w, "unknown bridge event", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `{"ok":true}`)
}

// LocalHTMLHandler 返回供 plume-local 自定义协议与无头 HTTP 测试共用的本机单 .html 处理器。
func LocalHTMLHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		svc := ActiveService()
		if svc == nil || svc.closed.Load() {
			http.Error(w, "local html host inactive", http.StatusServiceUnavailable)
			return
		}
		tok := strings.TrimSpace(r.URL.Host)
		reqPath := strings.TrimPrefix(r.URL.Path, "/")
		if tok == "" || (reqPath != "" && reqPath != "index.html") {
			http.NotFound(w, r)
			return
		}
		caller := callerPageFromRequest(r)
		entry, ok := svc.authorizeLocalHTMLCaller(tok, caller)
		if !ok || entry == nil || entry.filePath == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		body, status := readVerifiedLocalHTML(entry.filePath, entry.policyOpts)
		if status != http.StatusOK {
			http.Error(w, http.StatusText(status), status)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	})
}

func readVerifiedLocalHTML(filePath string, opts PolicyOptions) ([]byte, int) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" {
		return nil, http.StatusForbidden
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusForbidden
	}
	if linfo.Mode()&os.ModeSymlink != 0 || linfo.IsDir() || !linfo.Mode().IsRegular() {
		return nil, http.StatusForbidden
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil || filepath.Clean(realPath) != clean {
		return nil, http.StatusForbidden
	}
	realPath = filepath.Clean(realPath)
	if err := ValidateLocalHTMLReopen(realPath, opts); err != nil {
		return nil, http.StatusForbidden
	}
	f, err := os.Open(realPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusForbidden
	}
	defer func() { _ = f.Close() }()
	finfo, err := f.Stat()
	if err != nil || finfo.Mode()&os.ModeSymlink != 0 || finfo.IsDir() || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, http.StatusForbidden
	}
	body, err := io.ReadAll(io.LimitReader(f, maxLocalHTMLBytes+1))
	if err != nil {
		return nil, http.StatusInternalServerError
	}
	if len(body) > maxLocalHTMLBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	return body, http.StatusOK
}

// RegisterLocalHTML 为已校验本机单 .html 签发强绑定五元组与 *mygo.Page 的 plume-local 令牌。
func (s *Service) RegisterLocalHTML(binding PageBinding, canonicalPath string, page *mygo.Page, opts PolicyOptions) (string, string) {
	norm := binding.Normalize()
	clean := filepath.Clean(strings.TrimSpace(canonicalPath))
	if s == nil || s.closed.Load() || !norm.Valid() || clean == "" || page == nil {
		return "", ""
	}
	if !s.IsLeaseActive(norm.Lease) || s.CurrentSurfaceMountSeq(norm.Lease, norm.SurfaceID) != norm.MountSeq {
		return "", ""
	}
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		clean = filepath.Clean(realPath)
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ""
	}
	tok := hex.EncodeToString(b[:])
	optsCopy := opts
	if len(opts.ExtraRoots) > 0 {
		optsCopy.ExtraRoots = append([]string(nil), opts.ExtraRoots...)
	}
	s.mutate(func(next *serviceState) bool {
		next.localTokens[tok] = &localTokenEntry{
			token: tok, filePath: clean, binding: norm, boundPage: page, policyOpts: optsCopy,
		}
		return true
	})
	return tok, LocalHTMLURL(tok)
}

// RevokeLocalHTMLToken 吊销单个 plume-local 令牌。
func (s *Service) RevokeLocalHTMLToken(token string) {
	tok := strings.TrimSpace(token)
	if s == nil || tok == "" {
		return
	}
	s.mutate(func(next *serviceState) bool {
		if _, ok := next.localTokens[tok]; !ok {
			return false
		}
		delete(next.localTokens, tok)
		return true
	})
}

// RevokeLocalHTMLByTab 吊销指定会话与标签页绑定的全部 plume-local 令牌。
func (s *Service) RevokeLocalHTMLByTab(sessionID, tabID string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(tabID)
	s.revokeLocalTokensMatching(func(e *localTokenEntry) bool {
		return sid != "" && tid != "" && e.binding.SessionID == sid && e.binding.ResourceID == tid
	})
}

// RevokeLocalHTMLBySession 吊销指定会话绑定的全部 plume-local 令牌。
func (s *Service) RevokeLocalHTMLBySession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	s.revokeLocalTokensMatching(func(e *localTokenEntry) bool {
		return sid != "" && e.binding.SessionID == sid
	})
}

// MigrateLocalHTMLTokens 在草稿会话转正过继时原子迁移 plume-local 令牌的会话归属，保持已打开本地页免刷新存活。
func (s *Service) MigrateLocalHTMLTokens(fromSID, toSID string) {
	from := strings.TrimSpace(fromSID)
	to := strings.TrimSpace(toSID)
	if s == nil || to == "" || from == to {
		return
	}
	s.mutate(func(next *serviceState) bool {
		changed := false
		for tok, entry := range next.localTokens {
			if entry == nil {
				continue
			}
			cur := strings.TrimSpace(entry.binding.SessionID)
			if cur == from || (from == "" && (cur == "" || cur == "_default")) || (from == "_default" && cur == "") {
				cp := *entry
				cp.binding.SessionID = to
				next.localTokens[tok] = &cp
				changed = true
			}
		}
		return changed
	})
}

// RevokeAllLocalHTML 吊销当前服务下全部 plume-local 令牌。
func (s *Service) RevokeAllLocalHTML() {
	s.revokeLocalTokensMatching(func(*localTokenEntry) bool { return true })
}

func (s *Service) revokeLocalTokensMatching(match func(*localTokenEntry) bool) {
	if s == nil {
		return
	}
	s.mutate(func(next *serviceState) bool {
		changed := false
		for tok, entry := range next.localTokens {
			if match(entry) {
				delete(next.localTokens, tok)
				changed = true
			}
		}
		return changed
	})
}

func (s *Service) authorizeLocalHTMLCaller(token string, caller *mygo.Page) (*localTokenEntry, bool) {
	if s == nil || s.closed.Load() || caller == nil || strings.TrimSpace(token) == "" {
		return nil, false
	}
	entry := s.loadState().localTokens[token]
	if entry == nil || entry.boundPage == nil || entry.boundPage != caller {
		return nil, false
	}
	b := entry.binding
	if !b.Valid() || !s.IsLeaseActive(b.Lease) {
		return nil, false
	}
	if curSeq := s.CurrentSurfaceMountSeq(b.Lease, b.SurfaceID); curSeq == 0 || curSeq != b.MountSeq {
		return nil, false
	}
	if s.browserMgr != nil && !s.browserMgr.matchesTabOwnership(b.SessionID, b.ResourceID, b.Lease) {
		return nil, false
	}
	return entry, true
}

func (m *BrowserManager) matchesTabOwnership(sessionID, tabID string, lease Lease) bool {
	sid := m.resolvePoolSID(sessionID)
	t := findTab(m.loadState().sessions[sid], tabID)
	return t != nil && t.lease.Valid() && t.lease == lease
}

func (m *BrowserManager) invalidateSurfaceMountSeq(lease Lease, surfaceID string, newSeq uint64) {
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		changed := false
		for _, pool := range next.sessions {
			for _, t := range pool.tabs {
				if t.lease == lease && t.surfaceID == surfaceID && t.mountSeq < newSeq {
					t.gen++
					t.mountSeq = newSeq
					t.lastPushedLock = browserdata.LockPushSig{}
					if t.handle != nil {
						toClose = append(toClose, t.handle)
						t.handle, t.loaded = nil, false
					}
					changed = true
				}
			}
		}
		return changed
	})
	closeBrowserHandles(toClose)
	if len(toClose) > 0 {
		m.notifyChange()
	}
}

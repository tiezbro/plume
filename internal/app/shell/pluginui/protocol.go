// protocol.go 注册并实现 plume-plugin-ui:// 隔离内存协议处理器：
// 强制执行 mygo.CallerPage 归属核验、严格 CSP 与防嗅探头、编码安全的 surfaceId 路径解析、
// /__plume_bridge 与 /__plume_gesture 路由、16 MiB 非软链 /__plume_file（文档与 media://）只读流以及 staged uiAssets 静态输出。
package pluginui

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginUIStrictCSP 是隔离插件 HTML 视图所有响应强制携带的严格 Content-Security-Policy。
	PluginUIStrictCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'"

	bridgeEndpointPath  = "__plume_bridge"
	gestureEndpointPath = "__plume_gesture"
	fileEndpointPath    = "__plume_file"
)

type bridgeReceiverBox struct{ r BridgeReceiver }

var (
	protoOnce    sync.Once
	activeBridge atomic.Pointer[bridgeReceiverBox]
	callerPageFn = mygo.CallerPage // 允许同包无头测试注入受控页面身份
)

// RegisterProtocol 在主窗口创建前经 sync.Once 注册 plume-plugin-ui 自定义内存协议。
func RegisterProtocol() {
	protoOnce.Do(func() {
		if mygo.Protocol.IsHandled(PluginUIScheme) {
			return
		}
		_ = mygo.Protocol.Handle(PluginUIScheme, PluginUIHTTPHandler()) // 进程级协议重复注册属幂等无害场景
	})
}

// SetBridgeReceiver 原子绑定或清空当前处理 plume-plugin-ui:// 请求的宿主实现。
func SetBridgeReceiver(r BridgeReceiver) {
	if r == nil {
		activeBridge.Store(nil)
		return
	}
	activeBridge.Store(&bridgeReceiverBox{r: r})
}

// ClearBridgeReceiver 仅在当前全局桥接接收者就是 target 时原子清空绑定，防止旧实例 Close 误清已接管的新实例。
func ClearBridgeReceiver(target BridgeReceiver) bool {
	if target == nil {
		return false
	}
	for {
		cur := activeBridge.Load()
		if cur == nil || cur.r != target {
			return false
		}
		if activeBridge.CompareAndSwap(cur, nil) {
			return true
		}
	}
}

func currentBridgeReceiver() BridgeReceiver {
	if box := activeBridge.Load(); box != nil {
		return box.r
	}
	return nil
}

// SurfaceURL 构造指定插件视图实例在 plume-plugin-ui:// 下的规范入口地址。
func SurfaceURL(pluginID, surfaceID, entry string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(entry), `\`, "/")
	cleanEntry := strings.TrimPrefix(path.Clean("/"+normalized), "/")
	if cleanEntry == "" || cleanEntry == "." {
		cleanEntry = "ui/index.html"
	}
	return PluginUIScheme + "://" + strings.TrimSpace(pluginID) + "/" + strings.TrimSpace(surfaceID) + "/" + cleanEntry
}

// PluginUIHTTPHandler 返回供自定义协议注册与无头安全回归测试共用的 HTTP 处理器。
func PluginUIHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", PluginUIStrictCSP)
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		recv := currentBridgeReceiver()
		if recv == nil {
			http.Error(w, "plugin ui host inactive", http.StatusServiceUnavailable)
			return
		}
		pluginID, surfaceID, relPath, ok := parsePluginUIRequest(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		caller := callerPageFn(r.Context())
		if !recv.AuthorizeCallerPage(pluginID, surfaceID, caller) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch relPath {
		case bridgeEndpointPath:
			serveBridgeCall(w, r, recv, pluginID, surfaceID, caller)
		case gestureEndpointPath:
			serveGestureIssue(w, r, recv, pluginID, surfaceID, caller)
		case fileEndpointPath:
			serveDocumentFile(w, r, recv, pluginID, surfaceID)
		default:
			serveStagedAsset(w, r, recv, pluginID, surfaceID, relPath)
		}
	})
}

func parsePluginUIRequest(r *http.Request) (pluginID, surfaceID, relPath string, ok bool) {
	if r == nil || r.URL == nil {
		return "", "", "", false
	}
	pluginID = r.URL.Host
	if !isValidPluginID(pluginID) || hasUnsafeRawPath(r.URL.RawPath) || hasUnsafeRawPath(r.URL.Path) || hasControlOrBackslash(r.URL.Path) || !strings.HasPrefix(r.URL.Path, "/") {
		return "", "", "", false
	}
	rawSurface, rest, hasSlash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !hasSlash || rest == "" {
		return "", "", "", false
	}
	decodedSurface, err := url.PathUnescape(rawSurface)
	if err != nil || !isValidSurfaceID(decodedSurface) {
		return "", "", "", false
	}
	return pluginID, decodedSurface, rest, true
}

func serveDocumentFile(w http.ResponseWriter, r *http.Request, recv BridgeReceiver, pluginID, surfaceID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	qPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if !utf8.ValidString(qPath) || hasControlChar(qPath) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if strings.HasPrefix(qPath, "media://") {
		serveMediaFile(w, r, recv, pluginID, surfaceID, qPath)
		return
	}
	absPath, allowed := recv.ResolveDocumentFile(pluginID, surfaceID, qPath)
	if !allowed || !isCleanAbsolutePath(absPath) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	serveReadOnlyFile(w, r, absPath, safeDocumentMIME(absPath))
}

func serveMediaFile(w http.ResponseWriter, r *http.Request, recv BridgeReceiver, pluginID, surfaceID, mediaRef string) {
	if !isSafeMediaRef(mediaRef) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	absPath, mimeType, err := recv.ResolveMediaFile(pluginID, surfaceID, mediaRef)
	if err != nil {
		http.Error(w, http.StatusText(fsErrStatus(err)), fsErrStatus(err))
		return
	}
	if !isCleanAbsolutePath(absPath) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	serveReadOnlyFile(w, r, absPath, safeMediaMIME(absPath, mimeType))
}

func serveReadOnlyFile(w http.ResponseWriter, r *http.Request, absPath, contentType string) {
	f, info, status := openRegularNoSymlink(absPath, MaxFileStreamBytes)
	if f == nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	defer func() { _ = f.Close() }() // 只读文件句柄关闭失败无可恢复动作
	writeFileStream(w, r, contentType, info.Size(), f)
}

func serveStagedAsset(w http.ResponseWriter, r *http.Request, recv BridgeReceiver, pluginID, surfaceID, relPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !pluginapi.IsSafeRelativePath(relPath) {
		http.NotFound(w, r)
		return
	}
	rc, size, status := recv.OpenUIAsset(pluginID, surfaceID, relPath)
	if rc == nil || status != http.StatusOK {
		if rc != nil {
			_ = rc.Close() // 异常状态码下主动释放只读资产流，避免句柄泄漏
		}
		if status == 0 || status == http.StatusNotFound {
			http.NotFound(w, r)
			return
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	defer func() { _ = rc.Close() }() // 只读资产流关闭失败无可恢复动作
	if size < 0 || size > pluginapi.MaxUIAssetsTotalBytes {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}

	if ext := strings.ToLower(path.Ext(relPath)); ext == ".html" || ext == ".htm" {
		rawHTML, err := io.ReadAll(io.LimitReader(rc, pluginapi.MaxUIAssetsTotalBytes+1))
		if err != nil {
			http.Error(w, "failed to read html asset", http.StatusInternalServerError)
			return
		}
		if int64(len(rawHTML)) > pluginapi.MaxUIAssetsTotalBytes {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		injected := InjectBridgeAndThemeHTML(string(rawHTML), pluginID, surfaceID, recv.ResolveThemeCSS(pluginID, surfaceID))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(injected)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, injected)
		}
		return
	}
	writeFileStream(w, r, assetMIME(strings.ToLower(path.Ext(relPath))), size, rc)
}

func writeFileStream(w http.ResponseWriter, r *http.Request, contentType string, size int64, src io.Reader) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, io.LimitReader(src, size))
	}
}

// openRegularNoSymlink 仅以只读方式打开非符号链接常规文件，并用 os.SameFile 防止 Lstat→Open 间 TOCTOU 替换。
func openRegularNoSymlink(absPath string, maxBytes int64) (*os.File, os.FileInfo, int) {
	linfo, err := os.Lstat(absPath)
	if err != nil {
		return nil, nil, fsErrStatus(err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, nil, http.StatusForbidden
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, fsErrStatus(err)
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, http.StatusForbidden
	}
	if finfo.Size() > maxBytes {
		_ = f.Close()
		return nil, nil, http.StatusRequestEntityTooLarge
	}
	return f, finfo, http.StatusOK
}

func fsErrStatus(err error) int {
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound
	}
	return http.StatusForbidden
}

func assetMIME(ext string) string {
	switch ext {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".wasm":
		return "application/wasm"
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// safeDocumentMIME 返回 /__plume_file 只读流的安全 MIME，将含脚本执行能力的类型强制降级为纯文本。
func safeDocumentMIME(filePath string) string {
	switch ext := strings.ToLower(filepath.Ext(filePath)); ext {
	case ".pdf":
		return "application/pdf"
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".log", ".yaml", ".yml", ".toml", ".ini",
		".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".cjs":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return downgradeExecutableMIME(mime.TypeByExtension(ext))
	}
}

func safeMediaMIME(filePath, declared string) string {
	if trimmed := strings.TrimSpace(declared); trimmed != "" {
		return downgradeExecutableMIME(trimmed)
	}
	return safeDocumentMIME(filePath)
}

func downgradeExecutableMIME(ct string) string {
	if ct == "" {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return "application/octet-stream"
	}
	switch strings.ToLower(mediaType) {
	case "text/html", "application/xhtml+xml", "image/svg+xml",
		"text/javascript", "application/javascript", "application/x-javascript",
		"text/ecmascript", "application/ecmascript":
		return "text/plain; charset=utf-8"
	}
	return ct
}

// isSafeMediaRef 严格校验 media://<sid>/<file> 引用格式，阻断路径穿越、隐藏文件、控制字符与多段路径。
func isSafeMediaRef(ref string) bool {
	if !strings.HasPrefix(ref, "media://") || !utf8.ValidString(ref) || hasControlOrBackslash(ref) {
		return false
	}
	sid, file, ok := strings.Cut(strings.TrimPrefix(ref, "media://"), "/")
	if !ok || sid == "" || file == "" || len(sid) > 128 || len(file) > 256 ||
		strings.ContainsAny(sid, ":") || strings.ContainsAny(file, "/:") ||
		sid == "." || sid == ".." || strings.Contains(sid, "..") ||
		file == "." || file == ".." || strings.HasPrefix(file, ".") || strings.Contains(file, "..") {
		return false
	}
	return true
}

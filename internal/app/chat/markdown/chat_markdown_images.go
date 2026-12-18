// chat_markdown_images.go 负责 Markdown 本机绝对路径/软链图片安全校验、文档预览 HTTPS 远程图片安全拉取与代码样式缓存追踪。
package markdown

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

const (
	// maxRemoteDocImageBytes 限制文档预览拉取的远程图片体积上限（10 MiB）。
	maxRemoteDocImageBytes = 10 << 20
	// remoteDocImageTimeout 限制单张文档预览远程图片的请求与读取总超时。
	remoteDocImageTimeout = 10 * time.Second
	// maxRemoteDocImageRedirects 限制文档预览远程图片重定向跳转上限。
	maxRemoteDocImageRedirects = 5
)

func localPreviewRoots(a *state.App, baseDir string) []string {
	var roots []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			roots = append(roots, p)
		}
	}
	add(baseDir)
	if a == nil {
		return roots
	}
	if cur := a.CurrentSessionCWD(); cur != "" {
		add(cur)
	}
	for _, proj := range a.Projects {
		add(proj.Path)
		for _, extra := range proj.ExtraFolders() {
			add(extra)
		}
	}
	return roots
}

func localImagePathValidator(a *state.App, baseDir string) func(string) error {
	roots := localPreviewRoots(a, baseDir)
	dataDir := ""
	if a != nil {
		dataDir = a.DataDir
	}
	return func(p string) error {
		if err := workspace.IsSafeLocalPreviewPath(p, roots); err != nil {
			return err
		}
		if workspace.IsSecretPath(p) || (dataDir != "" && workspace.IsDataDirSecretPath(dataDir, p)) {
			return errors.New(locales.PreviewUnsafePathError())
		}
		return nil
	}
}

// replyImageLoader 为对话回复提供本机图片加载器：支持工作区相对路径、本机绝对路径与本机软链（经 IsSafeLocalPreviewPath 校验），
// 不发起任何远程 HTTP/HTTPS 图片请求。
func (a *view) replyImageLoader(cwd string) func(string) (ui.ImageSource, error) {
	return markdown.LocalFileImages(cwd, localImagePathValidator(a.app, cwd))
}

// documentImageLoader 为文档预览提供图片加载器：本机路径走 IsSafeLocalPreviewPath 校验，
// HTTPS 远程图片走无 Cookie、防 HTTP 降级重定向、带体积与超时上限的安全拉取。
func (a *view) documentImageLoader(docDir string) func(string) (ui.ImageSource, error) {
	localLoader := markdown.LocalFileImages(docDir, localImagePathValidator(a.app, docDir))
	return func(rawURL string) (ui.ImageSource, error) {
		trimmed := strings.TrimSpace(rawURL)
		if strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			return fetchSafeHTTPSImage(trimmed)
		}
		return localLoader(rawURL)
	}
}

func isHTTPSURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isBlockedRemoteHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return !isPublicRemoteAddr(addr)
	}
	return false
}

func isPublicRemoteAddr(addr netip.Addr) bool {
	a := addr.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	if a.Is4() && cgnatPrefix.Contains(a) {
		return false
	}
	return true
}

func safeRemoteDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if isBlockedRemoteHost(host) {
		return nil, errors.New("refused remote image request to private or local host")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		if err == nil {
			err = errors.New("no resolved address")
		}
		return nil, err
	}
	var allowed []netip.Addr
	for _, ip := range ips {
		if !isPublicRemoteAddr(ip) {
			return nil, errors.New("refused remote image request to non-public address")
		}
		allowed = append(allowed, ip.Unmap())
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var lastErr error
	for _, ip := range allowed {
		conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	return nil, lastErr
}

func newSafeRemoteImageClient(base *http.Client) *http.Client {
	var tr http.RoundTripper
	enforcePublic := true
	if base != nil && base.Transport != nil {
		tr = base.Transport
		enforcePublic = false
	} else {
		tr = &http.Transport{
			Proxy:                 nil,
			DialContext:           safeRemoteDialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   remoteDocImageTimeout,
		Jar:       nil, // 禁止自动携带或保存任何 Cookie。
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRemoteDocImageRedirects {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("refused insecure redirect downgrade")
			}
			if enforcePublic && isBlockedRemoteHost(req.URL.Hostname()) {
				return errors.New("refused redirect to private or local host")
			}
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
			return nil
		},
	}
}

func fetchSafeHTTPSImage(rawURL string) (ui.ImageSource, error) {
	return fetchSafeHTTPSImageWithClient(nil, rawURL)
}

func fetchSafeHTTPSImageWithClient(baseClient *http.Client, rawURL string) (ui.ImageSource, error) {
	trimmed := strings.TrimSpace(rawURL)
	if !isHTTPSURL(trimmed) {
		return nil, errors.New("only https remote images are allowed")
	}
	if baseClient == nil {
		if u, err := url.Parse(trimmed); err == nil && isBlockedRemoteHost(u.Hostname()) {
			return nil, errors.New("refused remote image request to private or local host")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteDocImageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, trimmed, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/*")
	req.Header.Del("Cookie")
	req.Header.Del("Authorization")

	client := newSafeRemoteImageClient(baseClient)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("remote image status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxRemoteDocImageBytes {
		return nil, errors.New("remote image exceeds size limit")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteDocImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxRemoteDocImageBytes {
		return nil, errors.New("remote image size out of bounds")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "image/svg+xml") || isSVGPayload(trimmed, data) {
		return ui.ParseSVG(data)
	}
	return markdown.DecodeScaledBitmap(data)
}

func isSVGPayload(rawURL string, data []byte) bool {
	if u, err := url.Parse(rawURL); err == nil && strings.EqualFold(filepath.Ext(u.Path), ".svg") {
		return true
	}
	head := bytes.TrimSpace(data)
	if len(head) > 256 {
		head = head[:256]
	}
	lower := bytes.ToLower(head)
	return bytes.HasPrefix(lower, []byte("<svg")) || (bytes.HasPrefix(lower, []byte("<?xml")) && bytes.Contains(lower, []byte("<svg")))
}

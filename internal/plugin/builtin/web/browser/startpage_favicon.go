// startpage_favicon.go 提供基于 netguard 抗 SSRF 约束的站点图标安全抓取与标准 PNG 归一化编码。
package browser

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"plume/internal/infra/netguard"
)

const (
	faviconFetchTimeout   = 6 * time.Second
	faviconMaxHTMLBytes   = 256 << 10
	faviconMaxRawBytes    = 1 << 20
	faviconNormalizedSide = 128
)

var (
	reLinkTag  = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	reLinkAttr = regexp.MustCompile(`(?is)\b([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
)

// FetchSiteFaviconPNG 按抗 SSRF 网络守卫安全抓取目标站点图标并统一编码为 ≤128px 的 PNG 字节。
// 优先探测 HTML 中的 <link rel="icon"> / apple-touch-icon，失败再回退 /favicon.ico。
func FetchSiteFaviconPNG(ctx context.Context, rawURL string) ([]byte, error) {
	normURL, err := NormalizeStartPageURL(rawURL)
	if err != nil {
		return nil, err
	}
	base, err := netguard.ValidateURL(normURL, true, false)
	if err != nil {
		return nil, err
	}
	client := netguard.NewClient(netguard.Options{
		Timeout:      faviconFetchTimeout,
		AllowHTTP:    true,
		MaxRedirects: 4,
	})

	var candidates []string
	if htmlBytes, fetchErr := fetchBoundedBytes(ctx, client, base.String(), faviconMaxHTMLBytes); fetchErr == nil {
		candidates = append(candidates, extractIconURLsFromHTML(base, string(htmlBytes))...)
	}
	rootIcon := &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/favicon.ico"}
	candidates = append(candidates, rootIcon.String())

	seen := map[string]struct{}{}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if _, dup := seen[cand]; dup {
			continue
		}
		seen[cand] = struct{}{}
		raw, rErr := fetchBoundedBytes(ctx, client, cand, faviconMaxRawBytes)
		if rErr != nil || len(raw) == 0 {
			continue
		}
		if pngBytes, ok := decodeAndNormalizeFavicon(raw); ok {
			return pngBytes, nil
		}
	}
	return nil, errors.New("browser: site favicon not found")
}

func fetchBoundedBytes(ctx context.Context, client *http.Client, targetURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 PlumeBrowser/1.0")
	req.Header.Set("Accept", "image/png,image/webp,image/jpeg,image/x-icon,image/*;q=0.9,text/html;q=0.5")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("browser: unexpected http status")
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBytes))
}

func extractIconURLsFromHTML(base *url.URL, html string) []string {
	var apple, pngs, fallback []string
	for _, tag := range reLinkTag.FindAllString(html, 64) {
		rel, href := "", ""
		for _, m := range reLinkAttr.FindAllStringSubmatch(tag, -1) {
			key := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			if val == "" {
				val = m[4]
			}
			switch key {
			case "rel":
				rel = strings.ToLower(strings.TrimSpace(val))
			case "href":
				href = strings.TrimSpace(val)
			}
		}
		if href == "" || (!strings.Contains(rel, "icon") && !strings.Contains(rel, "apple-touch-icon")) {
			continue
		}
		ref, err := url.Parse(href)
		if err != nil {
			continue
		}
		resolved := base.ResolveReference(ref)
		if resolved == nil || (resolved.Scheme != "http" && resolved.Scheme != "https") {
			continue
		}
		switch {
		case strings.Contains(rel, "apple-touch-icon"):
			apple = append(apple, resolved.String())
		case strings.HasSuffix(strings.ToLower(resolved.Path), ".png"):
			pngs = append(pngs, resolved.String())
		default:
			fallback = append(fallback, resolved.String())
		}
	}
	return append(append(apple, pngs...), fallback...)
}

func decodeAndNormalizeFavicon(raw []byte) ([]byte, bool) {
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img != nil {
		return encodeSquareIconPNG(img)
	}
	// 兼容内嵌 PNG 帧的常见 .ico 容器（无需引入第三方 ICO 解码依赖）。
	if pngFrame, ok := extractPNGFromICO(raw); ok {
		if img, _, err := image.Decode(bytes.NewReader(pngFrame)); err == nil && img != nil {
			return encodeSquareIconPNG(img)
		}
	}
	return nil, false
}

func extractPNGFromICO(raw []byte) ([]byte, bool) {
	if len(raw) < 22 || binary.LittleEndian.Uint16(raw[0:2]) != 0 || binary.LittleEndian.Uint16(raw[2:4]) != 1 {
		return nil, false
	}
	count := int(binary.LittleEndian.Uint16(raw[4:6]))
	var best []byte
	for i := range count {
		off := 6 + i*16
		if off+16 > len(raw) {
			break
		}
		size := int(binary.LittleEndian.Uint32(raw[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(raw[off+12 : off+16]))
		if size <= 8 || imgOff < 0 || imgOff+size > len(raw) {
			continue
		}
		chunk := raw[imgOff : imgOff+size]
		if bytes.HasPrefix(chunk, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) && len(chunk) > len(best) {
			best = chunk
		}
	}
	return best, len(best) > 0
}

func encodeSquareIconPNG(img image.Image) ([]byte, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, false
	}
	dstW, dstH := w, h
	if w > faviconNormalizedSide || h > faviconNormalizedSide {
		if w >= h {
			dstW = faviconNormalizedSide
			dstH = max(1, h*faviconNormalizedSide/w)
		} else {
			dstH = faviconNormalizedSide
			dstW = max(1, w*faviconNormalizedSide/h)
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	draw.BiLinear.Scale(out, out.Bounds(), img, b, draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

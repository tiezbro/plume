// helpers.go 提供内置浏览器纯数据模型与无副作用辅助逻辑（视口预设、检视格式化、动作脱敏、
// 搜索引擎/书签清洗、重定向循环熔断判定、Favicon PNG 解码与页面内联脚本常量），零互斥锁且零 GUI 依赖。
package browserdata

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// RedirectLoopWindow 是自动重定向死循环熔断统计时间窗口。
	RedirectLoopWindow = 2 * time.Second
	// RedirectLoopThreshold 是窗口内触发熔断的非用户自动导航次数阈值。
	RedirectLoopThreshold = 8

	faviconMaxBase64Bytes = 48 * 1024
	faviconMaxDimension   = 128

	// DefaultSearchEngineID 是内置浏览器默认搜索引擎标识。
	DefaultSearchEngineID = "bing"
	// CustomSearchEngineID 是历史自定义 URL 搜索引擎标识。
	CustomSearchEngineID = "custom"
	// DefaultCustomSearchTmpl 是自定义搜索引擎缺省模板。
	DefaultCustomSearchTmpl = "https://www.bing.com/search?q=%s"
)

// PausePageMediaJS 在页面隐藏或切换时异步暂停页面及同源 iframe 中的音视频解码。
const PausePageMediaJS = `(function(){
  try {
    var pauseDoc = function(doc) {
      if (!doc || !doc.querySelectorAll) return;
      doc.querySelectorAll('video,audio').forEach(function(m) {
        try { m.pause(); } catch (_) {}
      });
      doc.querySelectorAll('iframe').forEach(function(f) {
        try { if (f.contentDocument) pauseDoc(f.contentDocument); } catch (_) {}
      });
    };
    pauseDoc(document);
  } catch (_) {}
})();`

// KickPageMetaAndFaviconJS 在页面自身渲染上下文内零 SSRF 抓取当前站点标题与 32×32 PNG Favicon。
const KickPageMetaAndFaviconJS = `(function(){
  try {
    var origin = location.origin || '';
    var title = (document.title || '').trim();
    var st = window.__plumeFavState;
    if (st && st.origin === origin && st.done) {
      return JSON.stringify({title: title, favicon: st.data || '', done: true});
    }
    if (!st || st.origin !== origin) {
      st = {origin: origin, done: false, data: ''};
      window.__plumeFavState = st;
      var href = '';
      var links = document.querySelectorAll('link[rel]');
      for (var i = 0; i < links.length; i++) {
        var rel = (links[i].getAttribute('rel') || '').toLowerCase();
        if (rel.indexOf('icon') !== -1 && links[i].href) {
          href = links[i].href;
          if (rel.indexOf('shortcut') === -1 && rel.indexOf('apple') === -1) break;
        }
      }
      if (!href && (location.protocol === 'http:' || location.protocol === 'https:')) {
        href = location.origin + '/favicon.ico';
      }
      if (!href) {
        st.done = true;
      } else {
        var img = new Image();
        img.crossOrigin = 'anonymous';
        img.onload = function() {
          try {
            var c = document.createElement('canvas');
            c.width = 32; c.height = 32;
            var ctx = c.getContext('2d');
            if (ctx) {
              ctx.drawImage(img, 0, 0, 32, 32);
              st.data = c.toDataURL('image/png');
            }
          } catch (_) { st.data = ''; }
          st.done = true;
        };
        img.onerror = function() { st.data = ''; st.done = true; };
        img.src = href;
      }
    }
    return JSON.stringify({title: title, favicon: st.data || '', done: !!st.done});
  } catch (_) {
    return JSON.stringify({title: '', favicon: '', done: true});
  }
})();`

// ShouldTripRedirectLoop 记录本次非用户导航时间戳并判断是否触发死循环熔断。
func ShouldTripRedirectLoop(prev []time.Time, now time.Time) ([]time.Time, bool) {
	cutoff := now.Add(-RedirectLoopWindow)
	kept := make([]time.Time, 0, len(prev)+1)
	for _, ts := range prev {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	return kept, len(kept) >= RedirectLoopThreshold
}

// PageOriginKey 提取 http/https URL 的小写 scheme://host 键；本地自定义协议或非法地址返回空串。
func PageOriginKey(rawURL, localScheme string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || (localScheme != "" && strings.HasPrefix(trimmed, localScheme+"://")) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// DecodeFaviconPNG 校验并解码 data:image/png;base64,... 字符串为 image.Image（严格限制尺寸与体积）。
func DecodeFaviconPNG(raw string) image.Image {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(raw, prefix) {
		return nil
	}
	b64 := strings.TrimSpace(raw[len(prefix):])
	if b64 == "" || len(b64) > faviconMaxBase64Bytes {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > faviconMaxDimension || b.Dy() > faviconMaxDimension {
		return nil
	}
	return img
}

// Bookmark 描述一条用户收藏的书签条目。
type Bookmark struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// BuiltinSearchEngines 返回内置浏览器预置搜索引擎列表（默认必应）。
func BuiltinSearchEngines() []SearchEnginePreset {
	return []SearchEnginePreset{
		{ID: "bing", Name: "Bing", Template: "https://www.bing.com/search?q=%s"},
		{ID: "google", Name: "Google", Template: "https://www.google.com/search?q=%s"},
		{ID: "duckduckgo", Name: "DuckDuckGo", Template: "https://duckduckgo.com/?q=%s"},
		{ID: "baidu", Name: "Baidu", Template: "https://www.baidu.com/s?wd=%s"},
	}
}

// SearchEngineLabel 返回搜索引擎 ID 对应的展示名称。
func SearchEngineLabel(id string) string {
	for _, e := range BuiltinSearchEngines() {
		if e.ID == id {
			return e.Name
		}
	}
	if strings.EqualFold(id, CustomSearchEngineID) {
		return "Custom URL"
	}
	return "Bing"
}

// BuiltinZoomPresets 返回设置页可选的默认缩放比例挡位。
func BuiltinZoomPresets() []float64 {
	return []float64{0.75, 0.9, 1.0, 1.1, 1.25, 1.5}
}

// NormalizeBookmarks 去重并截断书签列表。
func NormalizeBookmarks(src []Bookmark, maxCount int) []Bookmark {
	if len(src) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(src))
	cleaned := make([]Bookmark, 0, min(len(src), maxCount))
	for i, bm := range src {
		u := strings.TrimSpace(bm.URL)
		if u == "" {
			continue
		}
		key := strings.ToLower(u)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		id := cmp.Or(strings.TrimSpace(bm.ID), fmt.Sprintf("bm-%d", i+1))
		cleaned = append(cleaned, Bookmark{ID: id, Title: cmp.Or(strings.TrimSpace(bm.Title), u), URL: u})
		if len(cleaned) >= maxCount {
			break
		}
	}
	return cleaned
}

// BuildSearchURL 根据当前搜索引擎 ID、自定义引擎列表与关键词生成合法搜索 URL。
func BuildSearchURL(engineID, customURL string, customEngines []SearchEnginePreset, query string) string {
	q := url.QueryEscape(strings.TrimSpace(query))
	tmpl := DefaultCustomSearchTmpl
	if engineID == CustomSearchEngineID && customURL != "" {
		tmpl = customURL
	} else {
		matched := false
		for _, c := range customEngines {
			if c.ID == engineID && strings.TrimSpace(c.Template) != "" {
				tmpl = c.Template
				matched = true
				break
			}
		}
		if !matched {
			for _, p := range BuiltinSearchEngines() {
				if p.ID == engineID {
					tmpl = p.Template
					break
				}
			}
		}
	}
	switch {
	case strings.Contains(tmpl, "{query}"):
		return strings.ReplaceAll(tmpl, "{query}", q)
	case strings.Contains(tmpl, "%s"):
		return strings.ReplaceAll(tmpl, "%s", q)
	default:
		sep := "?"
		if strings.Contains(tmpl, "?") {
			sep = "&"
		}
		return tmpl + sep + "q=" + q
	}
}

// IsSafeChromeProfileDir 校验 Chrome 配置目录名是否合法且不含路径穿越。
func IsSafeChromeProfileDir(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name || trimmed == "." || trimmed == ".." ||
		strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") ||
		filepath.Base(trimmed) != trimmed {
		return false
	}
	return !strings.EqualFold(trimmed, "Guest Profile") && !strings.EqualFold(trimmed, "System Profile")
}

// InspectCapture 表示元素检视模式捕获到的页面元素结构化信息。
type InspectCapture struct {
	URL       string            `json:"url"`
	Title     string            `json:"title"`
	Selector  string            `json:"selector"`
	Tag       string            `json:"tag"`
	Text      string            `json:"text"`
	OuterHTML string            `json:"outerHTML"`
	Styles    map[string]string `json:"styles"`
}

// FormatInspectPrompt 将元素检视捕获结果格式化为紧凑 Markdown 上下文块。
func FormatInspectPrompt(cap *InspectCapture) string {
	if cap == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("请参考我在内置浏览器中选中的页面元素：\n")
	if cap.URL != "" {
		fmt.Fprintf(&b, "- 页面地址：%s\n", cap.URL)
	}
	if cap.Selector != "" {
		fmt.Fprintf(&b, "- CSS 选择器：`%s`\n", cap.Selector)
	}
	if len(cap.Styles) > 0 {
		var pairs []string
		for _, k := range slices.Sorted(maps.Keys(cap.Styles)) {
			if v := strings.TrimSpace(cap.Styles[k]); v != "" {
				pairs = append(pairs, fmt.Sprintf("%s: %s", k, v))
			}
		}
		if len(pairs) > 0 {
			fmt.Fprintf(&b, "- 计算样式：`%s`\n", strings.Join(pairs, "; "))
		}
	}
	if html := strings.TrimSpace(cap.OuterHTML); html != "" {
		fmt.Fprintf(&b, "\n```html\n%s\n```\n", html)
	}
	return b.String()
}

// ViewportPreset 定义内置浏览器支持的视口预设名称。
type ViewportPreset string

const (
	ViewportResponsive ViewportPreset = "responsive"
	ViewportDesktop    ViewportPreset = "desktop"
	ViewportTablet     ViewportPreset = "tablet"
	ViewportMobile     ViewportPreset = "mobile"
	ViewportCustom     ViewportPreset = "custom"

	MinCustomViewportWidth  = 320
	MaxCustomViewportWidth  = 3840
	MinCustomViewportHeight = 240
	MaxCustomViewportHeight = 2160
)

// ViewportSpec 描述单个标签页的缩放与视口配置。
type ViewportSpec struct {
	Preset ViewportPreset `json:"preset,omitempty"`
	Width  int            `json:"width,omitempty"`
	Height int            `json:"height,omitempty"`
	Zoom   float64        `json:"zoom,omitempty"`
}

// NormalizeViewport 归一化视口预设与缩放倍率（缩放 0.25..3.0，自定义宽高 320..3840 × 240..2160）。
func NormalizeViewport(v ViewportSpec) ViewportSpec {
	out := v
	preset := strings.ToLower(strings.TrimSpace(string(out.Preset)))
	if preset == "" && (out.Width > 0 || out.Height > 0) {
		preset = string(ViewportCustom)
	}
	switch preset {
	case string(ViewportDesktop):
		out.Preset = ViewportDesktop
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
	case string(ViewportTablet):
		out.Preset = ViewportTablet
		if out.Width <= 0 {
			out.Width = 768
		}
		if out.Height <= 0 {
			out.Height = 1024
		}
	case string(ViewportMobile):
		out.Preset = ViewportMobile
		if out.Width <= 0 {
			out.Width = 390
		}
		if out.Height <= 0 {
			out.Height = 844
		}
	case string(ViewportCustom):
		out.Preset = ViewportCustom
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
		out.Width = min(max(out.Width, MinCustomViewportWidth), MaxCustomViewportWidth)
		out.Height = min(max(out.Height, MinCustomViewportHeight), MaxCustomViewportHeight)
	default:
		out.Preset = ViewportResponsive
		out.Width = 0
		out.Height = 0
	}
	if out.Zoom <= 0 {
		out.Zoom = 1.0
	} else if out.Zoom < 0.25 {
		out.Zoom = 0.25
	} else if out.Zoom > 3.0 {
		out.Zoom = 3.0
	}
	return out
}

// FormatViewportSnapLabel 格式化视口与缩放标签供工作区面板快照展示。
func FormatViewportSnapLabel(vp ViewportSpec) string {
	norm := NormalizeViewport(vp)
	if norm.Preset == ViewportResponsive || norm.Width <= 0 {
		if norm.Zoom > 0 && norm.Zoom != 1.0 {
			return fmt.Sprintf("responsive %.0f%%", norm.Zoom*100)
		}
		return "responsive"
	}
	base := fmt.Sprintf("%s %dx%d", norm.Preset, norm.Width, norm.Height)
	if norm.Zoom > 0 && norm.Zoom != 1.0 {
		return fmt.Sprintf("%s %.0f%%", base, norm.Zoom*100)
	}
	return base
}

// InteractiveElement 描述页面上可被 Agent 交互的单个 DOM 元素摘要。
type InteractiveElement struct {
	Index    int    `json:"index"`
	Ref      string `json:"ref,omitempty"`
	Tag      string `json:"tag"`
	Role     string `json:"role,omitempty"`
	Type     string `json:"type,omitempty"`
	Text     string `json:"text,omitempty"`
	Selector string `json:"selector"`
	Href     string `json:"href,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// PopupLoginResult 记录登录真弹窗关闭后自动回写、刷新来源页并重新校验登录/验证墙的结果。
type PopupLoginResult struct {
	PopupURL    string    `json:"popupUrl,omitempty"`
	OpenerURL   string    `json:"openerUrl,omitempty"`
	OpenerTitle string    `json:"openerTitle,omitempty"`
	Wall        WallKind  `json:"wall,omitempty"`
	WallCleared bool      `json:"wallCleared"`
	CompletedAt time.Time `json:"completedAt,omitempty"`
}

// PageReadRequest 指定正文与元素读取范围。
type PageReadRequest struct {
	Selector string
	Offset   int
	MaxChars int
}

// DialogRecord 记录 Agent 操作期间被自动拦截的页面 alert/confirm/prompt 弹窗。
type DialogRecord struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// MergeDialogs 合并动作阶段与后续读页阶段收集到的弹窗日志。
func MergeDialogs(a, b []DialogRecord) []DialogRecord {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make([]DialogRecord, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

// PageSnapshot 是页面正文、可操作元素与登录/验证墙信号的快照。
type PageSnapshot struct {
	URL              string               `json:"url"`
	Title            string               `json:"title"`
	Text             string               `json:"text"`
	TotalChars       int                  `json:"totalChars"`
	Offset           int                  `json:"offset"`
	NextOffset       int                  `json:"nextOffset,omitempty"`
	FallbackFullPage bool                 `json:"fallbackFullPage,omitempty"`
	ViewportWidth    int                  `json:"viewportWidth,omitempty"`
	ViewportHeight   int                  `json:"viewportHeight,omitempty"`
	Elements         []InteractiveElement `json:"elements,omitempty"`
	Dialogs          []DialogRecord       `json:"dialogs,omitempty"`
	WallSignals      WallSignals          `json:"-"`
}

// ActRequest 描述 browser_act 的单次交互参数（与 preload.js 桥接契约一致）。
type ActRequest struct {
	Action     string `json:"action"`
	Ref        string `json:"ref,omitempty"`
	Selector   string `json:"selector,omitempty"`
	Text       string `json:"text,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	ToX        int    `json:"toX,omitempty"`
	ToY        int    `json:"toY,omitempty"`
	ToRef      string `json:"toRef,omitempty"`
	ToSelector string `json:"toSelector,omitempty"`
	DX         int    `json:"dx,omitempty"`
	DY         int    `json:"dy,omitempty"`
	Key        string `json:"key,omitempty"`
	Script     string `json:"script,omitempty"`
	WaitMs     int    `json:"waitMs,omitempty"`
	TimeoutMs  int    `json:"timeoutMs,omitempty"`
	State      string `json:"state,omitempty"`
	Label      string `json:"label,omitempty"`
}

// ActOutcome 描述一次交互动作的执行回执。
type ActOutcome struct {
	OK               bool           `json:"ok"`
	Message          string         `json:"message,omitempty"`
	Value            any            `json:"value,omitempty"`
	TargetText       string         `json:"targetText,omitempty"`
	Occluded         bool           `json:"occluded,omitempty"`
	OccludedBy       string         `json:"occludedBy,omitempty"`
	OccludedSelector string         `json:"occludedSelector,omitempty"`
	MayNavigate      bool           `json:"mayNavigate,omitempty"`
	Dialogs          []DialogRecord `json:"dialogs,omitempty"`
}

// ScreenshotResult 描述一次页面截图的 PNG 字节与尺寸。
type ScreenshotResult struct {
	PNG    []byte
	Width  int
	Height int
	URL    string
	Title  string
}

// IsSensitiveBrowserTarget 根据选择器或标签判断当前输入是否为密码等敏感凭据字段（用于界面脱敏）。
func IsSensitiveBrowserTarget(selector, label string) bool {
	joined := strings.ToLower(strings.TrimSpace(selector) + " " + strings.TrimSpace(label))
	for _, kw := range []string{"password", "passwd", "pwd", "passcode", "secret", "token", "otp", "验证码", "密码"} {
		if strings.Contains(joined, kw) {
			return true
		}
	}
	return false
}

// DescribeActLabel 将单步浏览器动作转换为供虚拟光标与锁定提示展示的简洁中文短语。
func DescribeActLabel(req ActRequest) string {
	act := strings.ToLower(strings.TrimSpace(req.Action))
	target := strings.TrimSpace(req.Label)
	if target == "" {
		sel := cmp.Or(strings.TrimSpace(req.Selector), strings.TrimSpace(req.Ref))
		if idx := strings.LastIndex(sel, ">"); idx >= 0 && idx+1 < len(sel) {
			sel = strings.TrimSpace(sel[idx+1:])
		}
		target = trimRunesEllipsis(sel, 24)
	}
	switch act {
	case "click":
		return labelOrFallback("点击「%s」", target, "点击页面元素")
	case "type":
		if IsSensitiveBrowserTarget(req.Selector, req.Label) {
			return "输入敏感内容"
		}
		return labelOrFallback("填写「%s」", target, "输入文本")
	case "hover":
		return labelOrFallback("悬停「%s」", target, "悬停元素")
	case "move":
		return labelOrFallback("移动到「%s」", target, "移动虚拟光标")
	case "drag":
		return labelOrFallback("拖拽「%s」", target, "拖拽页面元素")
	case "scroll":
		if req.DY < 0 {
			return "向上滚动页面"
		}
		return "向下滚动页面"
	case "press":
		return labelOrFallback("按下 %s", strings.TrimSpace(req.Key), "按键操作")
	case "wait_for":
		if target != "" {
			return fmt.Sprintf("等待「%s」就绪", target)
		}
		return labelOrFallback("等待「%s」出现", trimRunesEllipsis(req.Text, 16), "等待页面就绪")
	case "wait":
		return "短暂等待页面响应"
	case "back":
		return "返回上一页"
	case "forward":
		return "前进下一页"
	case "reload":
		return "刷新当前页面"
	case "eval":
		return "执行页面脚本"
	case "read":
		return "读取页面内容"
	default:
		return "操作浏览器"
	}
}

func labelOrFallback(format, target, fallback string) string {
	if target != "" {
		return fmt.Sprintf(format, target)
	}
	return fallback
}

func trimRunesEllipsis(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

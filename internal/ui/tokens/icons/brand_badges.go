// brand_badges.go 提供多色官方品牌与彩色语义 SVG 图标库，用于对话流工具胶囊聚合徽标与来源列表。
// 本包零业务依赖，全部矢量保留原始多色配色（不叠加单色 TextColor），彻底告别单色塑料线框感。
package icons

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

// BrandBadge 描述一枚官方品牌或彩色语义图标（区分明/暗双主题，确保浅深底色下皆通透清晰）。
type BrandBadge struct {
	ID    string
	Name  string
	Light *ui.SVG
	Dark  *ui.SVG
}

// SVGFor 返回当前主题下应使用的多色 SVG 句柄。
func (b *BrandBadge) SVGFor(dark bool) *ui.SVG {
	if b == nil {
		return nil
	}
	if dark && b.Dark != nil {
		return b.Dark
	}
	return b.Light
}

func colorSVG(raw string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">` + raw + `</svg>`))
}

func dualBadge(id, name, lightBody, darkBody string) *BrandBadge {
	l := colorSVG(lightBody)
	d := l
	if darkBody != "" {
		d = colorSVG(darkBody)
	}
	return &BrandBadge{ID: id, Name: name, Light: l, Dark: d}
}

// 官方品牌与高辨识度彩色语义图标集合。
var (
	// PostgreSQL 官方大象蓝徽标
	BadgePostgreSQL = dualBadge("postgres", "PostgreSQL",
		`<circle cx="12" cy="12" r="10.5" fill="#336791"/><path d="M16.2 8.2c-.8-1.4-2.5-2-4.2-1.8-1.7-.2-3.4.4-4.2 1.8-.9 1.6-.6 4.1.6 5.4.6.6 1.2 1 1.4 2.1.2.9.8 1.8 1.6 1.9.7.1 1.1-.4 1.2-1.3.1-.7.2-1.4.8-1.4.7 0 .9 1.3 1.5 1.8.6.5 1.5.2 1.7-.6.2-.9-.1-1.7.4-2.3 1-1.2 1.1-4-.8-5.6Z" fill="#ffffff"/><circle cx="10.3" cy="10.2" r="0.85" fill="#336791"/><path d="M13.6 14.3c.9.5 1.9.4 2.5-.2" fill="none" stroke="#89c4f4" stroke-width="1.4" stroke-linecap="round"/>`,
		"")

	// GitHub 官方 Octocat 徽标（浅色深墨、深色亮白）
	BadgeGitHub = dualBadge("github", "GitHub",
		`<circle cx="12" cy="12" r="10.5" fill="#1f2328"/><path fill="#ffffff" d="M12 5.4a6.6 6.6 0 0 0-2.09 12.86c.33.06.45-.14.45-.32v-1.23c-1.84.4-2.22-.78-2.22-.78-.3-.76-.73-.96-.73-.96-.6-.41.04-.4.04-.4.66.05 1.01.68 1.01.68.59 1.01 1.55.72 1.93.55.06-.43.23-.72.42-.89-1.47-.17-3.01-.73-3.01-3.27 0-.72.26-1.31.68-1.77-.07-.17-.3-.84.06-1.75 0 0 .56-.18 1.82.68a6.3 6.3 0 0 1 3.31 0c1.26-.86 1.82-.68 1.82-.68.36.91.13 1.58.06 1.75.42.46.68 1.05.68 1.77 0 2.55-1.55 3.1-3.02 3.26.24.21.45.61.45 1.24v1.83c0 .18.12.39.46.32A6.6 6.6 0 0 0 12 5.4Z"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#f0f2f5"/><path fill="#181a1f" d="M12 5.4a6.6 6.6 0 0 0-2.09 12.86c.33.06.45-.14.45-.32v-1.23c-1.84.4-2.22-.78-2.22-.78-.3-.76-.73-.96-.73-.96-.6-.41.04-.4.04-.4.66.05 1.01.68 1.01.68.59 1.01 1.55.72 1.93.55.06-.43.23-.72.42-.89-1.47-.17-3.01-.73-3.01-3.27 0-.72.26-1.31.68-1.77-.07-.17-.3-.84.06-1.75 0 0 .56-.18 1.82.68a6.3 6.3 0 0 1 3.31 0c1.26-.86 1.82-.68 1.82-.68.36.91.13 1.58.06 1.75.42.46.68 1.05.68 1.77 0 2.55-1.55 3.1-3.02 3.26.24.21.45.61.45 1.24v1.83c0 .18.12.39.46.32A6.6 6.6 0 0 0 12 5.4Z"/>`)

	// GitLab 官方三色狸猫几何徽标
	BadgeGitLab = dualBadge("gitlab", "GitLab",
		`<circle cx="12" cy="12" r="10.5" fill="#ffffff" stroke="#e5e7eb" stroke-width="1"/><path fill="#e24329" d="m12 18.2 2.4-7.3H9.6L12 18.2Z"/><path fill="#fc6d26" d="m12 18.2-2.4-7.3H6.2L12 18.2Zm0 0 2.4-7.3h3.4L12 18.2Z"/><path fill="#fca326" d="M6.2 10.9 5.5 13.1c-.1.3 0 .7.3.9L12 18.2l-5.8-7.3Zm11.6 0 .7 2.2c.1.3 0 .7-.3.9L12 18.2l5.8-7.3Z"/><path fill="#e24329" d="M6.2 10.9h3.4L8.2 6.4c-.1-.3-.5-.3-.6 0l-1.4 4.5Zm11.6 0h-3.4l1.4-4.5c.1-.3.5-.3.6 0l1.4 4.5Z"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#25272c"/><path fill="#e24329" d="m12 18.2 2.4-7.3H9.6L12 18.2Z"/><path fill="#fc6d26" d="m12 18.2-2.4-7.3H6.2L12 18.2Zm0 0 2.4-7.3h3.4L12 18.2Z"/><path fill="#fca326" d="M6.2 10.9 5.5 13.1c-.1.3 0 .7.3.9L12 18.2l-5.8-7.3Zm11.6 0 .7 2.2c.1.3 0 .7-.3.9L12 18.2l5.8-7.3Z"/><path fill="#e24329" d="M6.2 10.9h3.4L8.2 6.4c-.1-.3-.5-.3-.6 0l-1.4 4.5Zm11.6 0h-3.4l1.4-4.5c.1-.3.5-.3.6 0l1.4 4.5Z"/>`)

	// Bing 官方青蓝丝带徽标
	BadgeBing = dualBadge("bing", "Bing",
		`<circle cx="12" cy="12" r="10.5" fill="#ffffff" stroke="#e5e7eb" stroke-width="1"/><path fill="#008373" d="M8.4 6.2 11.1 7.1v7.2l4.4-2.5-2.1-.9-1.1-2.6 5.6 1.9v2.8L11.1 17.8 8.4 16.3V6.2Z"/><path fill="#00a896" d="m11.1 14.3 4.4-2.5 2.4 1.2-6.8 4.8v-3.5Z"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#25272c"/><path fill="#14b8a6" d="M8.4 6.2 11.1 7.1v7.2l4.4-2.5-2.1-.9-1.1-2.6 5.6 1.9v2.8L11.1 17.8 8.4 16.3V6.2Z"/><path fill="#2dd4bf" d="m11.1 14.3 4.4-2.5 2.4 1.2-6.8 4.8v-3.5Z"/>`)

	// Google 官方四色 G 徽标
	BadgeGoogle = dualBadge("google", "Google",
		`<circle cx="12" cy="12" r="10.5" fill="#ffffff" stroke="#e5e7eb" stroke-width="1"/><path fill="#EA4335" d="M12 7.2c1.2 0 2.28.42 3.13 1.22l2.33-2.33A7.96 7.96 0 0 0 12 4a8 8 0 0 0-7.15 4.41l2.7 2.1A4.77 4.77 0 0 1 12 7.2Z"/><path fill="#4285F4" d="M19.68 12.18c0-.56-.05-1.1-.15-1.62H12v3.18h4.32a3.7 3.7 0 0 1-1.6 2.43l2.58 2c1.51-1.4 2.38-3.45 2.38-6Z"/><path fill="#FBBC05" d="M7.55 13.49a4.78 4.78 0 0 1 0-2.98l-2.7-2.1a8 8 0 0 0 0 7.18l2.7-2.1Z"/><path fill="#34A853" d="M12 20c2.16 0 3.98-.71 5.3-1.93l-2.58-2a4.8 4.8 0 0 1-7.17-2.58l-2.7 2.1A8 8 0 0 0 12 20Z"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#25272c"/><path fill="#EA4335" d="M12 7.2c1.2 0 2.28.42 3.13 1.22l2.33-2.33A7.96 7.96 0 0 0 12 4a8 8 0 0 0-7.15 4.41l2.7 2.1A4.77 4.77 0 0 1 12 7.2Z"/><path fill="#4285F4" d="M19.68 12.18c0-.56-.05-1.1-.15-1.62H12v3.18h4.32a3.7 3.7 0 0 1-1.6 2.43l2.58 2c1.51-1.4 2.38-3.45 2.38-6Z"/><path fill="#FBBC05" d="M7.55 13.49a4.78 4.78 0 0 1 0-2.98l-2.7-2.1a8 8 0 0 0 0 7.18l2.7-2.1Z"/><path fill="#34A853" d="M12 20c2.16 0 3.98-.71 5.3-1.93l-2.58-2a4.8 4.8 0 0 1-7.17-2.58l-2.7 2.1A8 8 0 0 0 12 20Z"/>`)

	// 无圆圈套娃的全铺/纯符号官方品牌图标，专供内置浏览器起始页单层饱满 Squircle 应用卡片与无框搜索引擎胶囊使用。
	AppIconGitHub = dualBadge("app-github", "GitHub",
		`<rect width="24" height="24" fill="#1f2328"/><g transform="translate(12 12) scale(1.26) translate(-12 -12)"><path fill="#ffffff" d="M12 5.4a6.6 6.6 0 0 0-2.09 12.86c.33.06.45-.14.45-.32v-1.23c-1.84.4-2.22-.78-2.22-.78-.3-.76-.73-.96-.73-.96-.6-.41.04-.4.04-.4.66.05 1.01.68 1.01.68.59 1.01 1.55.72 1.93.55.06-.43.23-.72.42-.89-1.47-.17-3.01-.73-3.01-3.27 0-.72.26-1.31.68-1.77-.07-.17-.3-.84.06-1.75 0 0 .56-.18 1.82.68a6.3 6.3 0 0 1 3.31 0c1.26-.86 1.82-.68 1.82-.68.36.91.13 1.58.06 1.75.42.46.68 1.05.68 1.77 0 2.55-1.55 3.1-3.02 3.26.24.21.45.61.45 1.24v1.83c0 .18.12.39.46.32A6.6 6.6 0 0 0 12 5.4Z"/></g>`,
		`<rect width="24" height="24" fill="#f3f4f6"/><g transform="translate(12 12) scale(1.26) translate(-12 -12)"><path fill="#181a1f" d="M12 5.4a6.6 6.6 0 0 0-2.09 12.86c.33.06.45-.14.45-.32v-1.23c-1.84.4-2.22-.78-2.22-.78-.3-.76-.73-.96-.73-.96-.6-.41.04-.4.04-.4.66.05 1.01.68 1.01.68.59 1.01 1.55.72 1.93.55.06-.43.23-.72.42-.89-1.47-.17-3.01-.73-3.01-3.27 0-.72.26-1.31.68-1.77-.07-.17-.3-.84.06-1.75 0 0 .56-.18 1.82.68a6.3 6.3 0 0 1 3.31 0c1.26-.86 1.82-.68 1.82-.68.36.91.13 1.58.06 1.75.42.46.68 1.05.68 1.77 0 2.55-1.55 3.1-3.02 3.26.24.21.45.61.45 1.24v1.83c0 .18.12.39.46.32A6.6 6.6 0 0 0 12 5.4Z"/></g>`)

	AppIconGitLab = dualBadge("app-gitlab", "GitLab",
		`<rect width="24" height="24" fill="#ffffff"/><g transform="translate(12 12.3) scale(1.28) translate(-12 -12.3)"><path fill="#e24329" d="m12 18.2 2.4-7.3H9.6L12 18.2Z"/><path fill="#fc6d26" d="m12 18.2-2.4-7.3H6.2L12 18.2Zm0 0 2.4-7.3h3.4L12 18.2Z"/><path fill="#fca326" d="M6.2 10.9 5.5 13.1c-.1.3 0 .7.3.9L12 18.2l-5.8-7.3Zm11.6 0 .7 2.2c.1.3 0 .7-.3.9L12 18.2l5.8-7.3Z"/><path fill="#e24329" d="M6.2 10.9h3.4L8.2 6.4c-.1-.3-.5-.3-.6 0l-1.4 4.5Zm11.6 0h-3.4l1.4-4.5c.1-.3.5-.3.6 0l1.4 4.5Z"/></g>`,
		`<rect width="24" height="24" fill="#23252c"/><g transform="translate(12 12.3) scale(1.28) translate(-12 -12.3)"><path fill="#e24329" d="m12 18.2 2.4-7.3H9.6L12 18.2Z"/><path fill="#fc6d26" d="m12 18.2-2.4-7.3H6.2L12 18.2Zm0 0 2.4-7.3h3.4L12 18.2Z"/><path fill="#fca326" d="M6.2 10.9 5.5 13.1c-.1.3 0 .7.3.9L12 18.2l-5.8-7.3Zm11.6 0 .7 2.2c.1.3 0 .7-.3.9L12 18.2l5.8-7.3Z"/><path fill="#e24329" d="M6.2 10.9h3.4L8.2 6.4c-.1-.3-.5-.3-.6 0l-1.4 4.5Zm11.6 0h-3.4l1.4-4.5c.1-.3.5-.3.6 0l1.4 4.5Z"/></g>`)

	GlyphBing = dualBadge("glyph-bing", "Bing",
		`<g transform="translate(12 12) scale(1.32) translate(-12.5 -12)"><path fill="#008373" d="M8.4 6.2 11.1 7.1v7.2l4.4-2.5-2.1-.9-1.1-2.6 5.6 1.9v2.8L11.1 17.8 8.4 16.3V6.2Z"/><path fill="#00a896" d="m11.1 14.3 4.4-2.5 2.4 1.2-6.8 4.8v-3.5Z"/></g>`,
		`<g transform="translate(12 12) scale(1.32) translate(-12.5 -12)"><path fill="#14b8a6" d="M8.4 6.2 11.1 7.1v7.2l4.4-2.5-2.1-.9-1.1-2.6 5.6 1.9v2.8L11.1 17.8 8.4 16.3V6.2Z"/><path fill="#2dd4bf" d="m11.1 14.3 4.4-2.5 2.4 1.2-6.8 4.8v-3.5Z"/></g>`)

	GlyphGoogle = dualBadge("glyph-google", "Google",
		`<g transform="translate(12 12) scale(1.16) translate(-12 -12)"><path fill="#EA4335" d="M12 7.2c1.2 0 2.28.42 3.13 1.22l2.33-2.33A7.96 7.96 0 0 0 12 4a8 8 0 0 0-7.15 4.41l2.7 2.1A4.77 4.77 0 0 1 12 7.2Z"/><path fill="#4285F4" d="M19.68 12.18c0-.56-.05-1.1-.15-1.62H12v3.18h4.32a3.7 3.7 0 0 1-1.6 2.43l2.58 2c1.51-1.4 2.38-3.45 2.38-6Z"/><path fill="#FBBC05" d="M7.55 13.49a4.78 4.78 0 0 1 0-2.98l-2.7-2.1a8 8 0 0 0 0 7.18l2.7-2.1Z"/><path fill="#34A853" d="M12 20c2.16 0 3.98-.71 5.3-1.93l-2.58-2a4.8 4.8 0 0 1-7.17-2.58l-2.7 2.1A8 8 0 0 0 12 20Z"/></g>`,
		"")

	// Weather / NOAA 晴云双色官方气象徽标
	BadgeWeather = dualBadge("weather", "Weather",
		`<circle cx="12" cy="12" r="10.5" fill="#0ea5e9"/><circle cx="15" cy="9" r="3.2" fill="#fbbf24"/><path d="M7.5 16.5h8.2a3 3 0 0 0 .3-5.98 4.4 4.4 0 0 0-8.4-1.02A2.8 2.8 0 0 0 7.5 16.5Z" fill="#ffffff"/>`,
		"")

	// StackOverflow 经典橙叠条徽标
	BadgeStackOverflow = dualBadge("stackoverflow", "Stack Overflow",
		`<circle cx="12" cy="12" r="10.5" fill="#fff3e6"/><path d="M7 13.5v4h10v-4" fill="none" stroke="#9ca3af" stroke-width="1.8" stroke-linecap="round"/><path d="M9 15.2h6M9.3 12.8l5.8 1.2M10.2 10.3l5.3 2.5M11.8 8l4.5 3.8M14.2 6.2l3.4 4.9" stroke="#f48024" stroke-width="1.6" stroke-linecap="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#2c2520"/><path d="M7 13.5v4h10v-4" fill="none" stroke="#9ca3af" stroke-width="1.8" stroke-linecap="round"/><path d="M9 15.2h6M9.3 12.8l5.8 1.2M10.2 10.3l5.3 2.5M11.8 8l4.5 3.8M14.2 6.2l3.4 4.9" stroke="#f48024" stroke-width="1.6" stroke-linecap="round"/>`)

	// MDN 蓝色文档徽标
	BadgeMDN = dualBadge("mdn", "MDN",
		`<circle cx="12" cy="12" r="10.5" fill="#1b73e8"/><path d="M6.8 16.5V7.8l3.2 4.5 3.2-4.5v8.7M16.5 7.5l-1.8 9" fill="none" stroke="#ffffff" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>`,
		"")

	// Wikipedia 地球徽标
	BadgeWikipedia = dualBadge("wikipedia", "Wikipedia",
		`<circle cx="12" cy="12" r="10.5" fill="#eef0f3"/><path d="M6.4 8.2 9.1 16l2.4-5.6L13.9 16l2.7-7.8M17.6 8.2h-2M8.4 8.2h-2" fill="none" stroke="#374151" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#32353b"/><path d="M6.4 8.2 9.1 16l2.4-5.6L13.9 16l2.7-7.8M17.6 8.2h-2M8.4 8.2h-2" fill="none" stroke="#f3f4f6" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`)

	// YouTube 红底白三角徽标（统一 r=10.5 圆形底板以对齐堆叠胶囊徽标簇）
	BadgeYouTube = dualBadge("youtube", "YouTube",
		`<circle cx="12" cy="12" r="10.5" fill="#ef4444"/><polygon points="9.6,8.2 16.4,12 9.6,15.8" fill="#ffffff"/>`,
		"")

	// Reddit 橙色徽标
	BadgeReddit = dualBadge("reddit", "Reddit",
		`<circle cx="12" cy="12" r="10.5" fill="#ff4500"/><ellipse cx="12" cy="13.2" rx="5.6" ry="3.8" fill="#ffffff"/><circle cx="10" cy="13" r="0.9" fill="#ff4500"/><circle cx="14" cy="13" r="0.9" fill="#ff4500"/><path d="M12 9.4l1.2-3.2 2.4.6" fill="none" stroke="#ffffff" stroke-width="1.3" stroke-linecap="round"/><circle cx="16.4" cy="7" r="1.1" fill="#ffffff"/>`,
		"")

	// Go 官方青蓝徽标
	BadgeGo = dualBadge("go", "Go",
		`<circle cx="12" cy="12" r="10.5" fill="#00add8"/><path d="M10.2 10.2a2.6 2.6 0 1 0 0 3.6h.8v-1.6h-1.4M15.4 9.6a2.4 2.4 0 1 0 0 4.8 2.4 2.4 0 0 0 0-4.8Z" fill="none" stroke="#ffffff" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>`,
		"")

	// TypeScript 官方蓝标（统一 r=10.5 圆底并居中文字重心）
	BadgeTypeScript = dualBadge("ts", "TypeScript",
		`<circle cx="12" cy="12" r="10.5" fill="#3178c6"/><path d="M6.6 9.3h4.6M8.9 9.3v5.8M16.6 10.2a1.7 1.7 0 0 0-2.5.4c-.3.8.4 1.3 1.4 1.7 1.1.4 1.6.9 1.3 1.8a1.9 1.9 0 0 1-3 .7" fill="none" stroke="#ffffff" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>`,
		"")

	// JavaScript 琥珀黄标（统一 r=10.5 圆底并居中文字重心）
	BadgeJavaScript = dualBadge("js", "JavaScript",
		`<circle cx="12" cy="12" r="10.5" fill="#f5c518"/><path d="M10.4 8.9v5.2a1.5 1.5 0 0 1-2.6.9M16.5 10.2a1.6 1.6 0 0 0-2.4.4c-.3.8.4 1.2 1.3 1.6 1.1.4 1.5.9 1.2 1.8a1.8 1.8 0 0 1-2.8.7" fill="none" stroke="#1f2328" stroke-width="1.75" stroke-linecap="round"/>`,
		"")

	// Python 蓝黄双色官方徽标
	BadgePython = dualBadge("python", "Python",
		`<circle cx="12" cy="12" r="10.5" fill="#1e293b"/><path d="M12 5.8c-2.5 0-2.3 1.1-2.3 1.1v1.2h2.4v.4H8.6S6.5 8.2 6.5 11.1c0 2.9 1.8 2.8 1.8 2.8h1.1v-1.4s-.1-1.8 1.8-1.8h2.6s1.6 0 1.6-1.6V7.4S15.6 5.8 12 5.8Z" fill="#3776ab"/><path d="M12 18.2c2.5 0 2.3-1.1 2.3-1.1v-1.2h-2.4v-.4h3.5s2.1.3 2.1-2.6c0-2.9-1.8-2.8-1.8-2.8h-1.1v1.4s.1 1.8-1.8 1.8h-2.6s-1.6 0-1.6 1.6v1.7s-.2 1.6 3.4 1.6Z" fill="#ffd43b"/>`,
		"")

	// Rust 朱橙齿轮徽标
	BadgeRust = dualBadge("rust", "Rust",
		`<circle cx="12" cy="12" r="10.5" fill="#ce422b"/><circle cx="12" cy="12" r="5.2" fill="none" stroke="#ffffff" stroke-width="2" stroke-dasharray="2.4 1.8"/><circle cx="12" cy="12" r="2.2" fill="#ffffff"/>`,
		"")

	// Docker 蓝鲸徽标
	BadgeDocker = dualBadge("docker", "Docker",
		`<circle cx="12" cy="12" r="10.5" fill="#2496ed"/><rect x="7" y="10" width="2.2" height="2" rx="0.4" fill="#ffffff"/><rect x="9.7" y="10" width="2.2" height="2" rx="0.4" fill="#ffffff"/><rect x="12.4" y="10" width="2.2" height="2" rx="0.4" fill="#ffffff"/><rect x="9.7" y="7.5" width="2.2" height="2" rx="0.4" fill="#ffffff"/><path d="M6 13h11.2c-.4 2.5-2.6 4.2-5.6 4.2-3.1 0-5.4-1.6-5.6-4.2Z" fill="#ffffff"/>`,
		"")

	// Git 官方朱橙分叉徽标（统一 r=10.5 圆形底板与垂直居中节点）
	BadgeGit = dualBadge("git", "Git",
		`<circle cx="12" cy="12" r="10.5" fill="#f05032"/><circle cx="9.2" cy="8.2" r="1.5" fill="#ffffff"/><circle cx="15" cy="11.6" r="1.5" fill="#ffffff"/><circle cx="9.2" cy="15.8" r="1.5" fill="#ffffff"/><path d="M9.2 9.7v4.6M10.5 8.9l3.3 1.9" stroke="#ffffff" stroke-width="1.6" stroke-linecap="round"/>`,
		"")

	// 彩色语义工具图标（统一 r=10.5 正圆口径与几何居中重心，替代单薄灰线）
	BadgeBrowser = dualBadge("browser", "Browser",
		`<circle cx="12" cy="12" r="10.5" fill="#e0f2fe" stroke="#38bdf8" stroke-width="0.9"/><circle cx="12" cy="12" r="7.4" fill="#ffffff" stroke="#2563eb" stroke-width="1.5"/><polygon points="15.8,8.2 13.4,13.4 8.2,15.8 10.6,10.6" fill="#2563eb"/><polygon points="15.8,8.2 13.4,13.4 10.6,10.6" fill="#ef4444"/><circle cx="12" cy="12" r="1.15" fill="#ffffff"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#0f2942" stroke="#38bdf8" stroke-width="0.9"/><circle cx="12" cy="12" r="7.4" fill="#172554" stroke="#60a5fa" stroke-width="1.5"/><polygon points="15.8,8.2 13.4,13.4 8.2,15.8 10.6,10.6" fill="#60a5fa"/><polygon points="15.8,8.2 13.4,13.4 10.6,10.6" fill="#f87171"/><circle cx="12" cy="12" r="1.15" fill="#f8fafc"/>`)

	BadgeWeb = dualBadge("web", "Web",
		`<circle cx="12" cy="12" r="10.5" fill="#e0f2fe"/><circle cx="12" cy="12" r="7.2" fill="none" stroke="#0284c7" stroke-width="1.6"/><ellipse cx="12" cy="12" rx="3.4" ry="7.2" fill="none" stroke="#0ea5e9" stroke-width="1.5"/><path d="M5 12h14" stroke="#0284c7" stroke-width="1.5"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#0c2d48"/><circle cx="12" cy="12" r="7.2" fill="none" stroke="#38bdf8" stroke-width="1.6"/><ellipse cx="12" cy="12" rx="3.4" ry="7.2" fill="none" stroke="#7dd3fc" stroke-width="1.5"/><path d="M5 12h14" stroke="#38bdf8" stroke-width="1.5"/>`)

	BadgeSearch = dualBadge("search", "Search",
		`<circle cx="12" cy="12" r="10.5" fill="#dbeafe"/><circle cx="11" cy="11" r="4.4" fill="#93c5fd" stroke="#2563eb" stroke-width="1.7"/><path d="m14.4 14.4 3.1 3.1" stroke="#2563eb" stroke-width="1.9" stroke-linecap="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#172554"/><circle cx="11" cy="11" r="4.4" fill="#1d4ed8" stroke="#60a5fa" stroke-width="1.7"/><path d="m14.4 14.4 3.1 3.1" stroke="#60a5fa" stroke-width="1.9" stroke-linecap="round"/>`)

	BadgeTerminal = dualBadge("terminal", "Terminal",
		`<circle cx="12" cy="12" r="10.5" fill="#1e293b"/><path d="m7.2 9.4 3.2 2.6-3.2 2.6" fill="none" stroke="#34d399" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/><path d="M12.2 14.8h4.5" stroke="#94a3b8" stroke-width="1.8" stroke-linecap="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#273244"/><path d="m7.2 9.4 3.2 2.6-3.2 2.6" fill="none" stroke="#4ade80" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/><path d="M12.2 14.8h4.5" stroke="#cbd5e1" stroke-width="1.8" stroke-linecap="round"/>`)

	BadgeFileCode = dualBadge("file-code", "File",
		`<circle cx="12" cy="12" r="10.5" fill="#dbeafe"/><path d="M8.6 6.2h4.4l3 3v7.6a1.1 1.1 0 0 1-1.1 1.1H8.6a1.1 1.1 0 0 1-1.1-1.1V7.3a1.1 1.1 0 0 1 1.1-1.1Z" fill="#3b82f6"/><path d="M13 6.2v3h3" fill="#93c5fd"/><path d="M9.6 12.6h4.8M9.6 15h3.4" stroke="#ffffff" stroke-width="1.35" stroke-linecap="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#172554"/><path d="M8.6 6.2h4.4l3 3v7.6a1.1 1.1 0 0 1-1.1 1.1H8.6a1.1 1.1 0 0 1-1.1-1.1V7.3a1.1 1.1 0 0 1 1.1-1.1Z" fill="#3b82f6"/><path d="M13 6.2v3h3" fill="#93c5fd"/><path d="M9.6 12.6h4.8M9.6 15h3.4" stroke="#ffffff" stroke-width="1.35" stroke-linecap="round"/>`)

	BadgeFileEdit = dualBadge("file-edit", "Edit",
		`<circle cx="12" cy="12" r="10.5" fill="#fef3c7"/><path d="M14.7 6.8a1.9 1.9 0 0 1 2.7 2.7l-7.2 7.2-3.4.8.8-3.4 7.1-7.3Z" fill="#f59e0b" stroke="#b45309" stroke-width="1.1" stroke-linejoin="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#451a03"/><path d="M14.7 6.8a1.9 1.9 0 0 1 2.7 2.7l-7.2 7.2-3.4.8.8-3.4 7.1-7.3Z" fill="#fbbf24" stroke="#f59e0b" stroke-width="1.1" stroke-linejoin="round"/>`)

	BadgeFileCreate = dualBadge("file-create", "Create",
		`<circle cx="12" cy="12" r="10.5" fill="#d1fae5"/><path d="M12 7.5v9M7.5 12h9" stroke="#059669" stroke-width="2.1" stroke-linecap="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#064e3b"/><path d="M12 7.5v9M7.5 12h9" stroke="#34d399" stroke-width="2.1" stroke-linecap="round"/>`)

	BadgeFolder = dualBadge("folder", "Folder",
		`<circle cx="12" cy="12" r="10.5" fill="#fef3c7"/><path d="M6.8 8.7a1.3 1.3 0 0 1 1.3-1.3h2.7l1.2 1.3h4.6a1.3 1.3 0 0 1 1.3 1.3v5.3a1.3 1.3 0 0 1-1.3 1.3H8.1a1.3 1.3 0 0 1-1.3-1.3V8.7Z" fill="#f59e0b"/><path d="M6.8 10.4h11.1v4.9a1.3 1.3 0 0 1-1.3 1.3H8.1a1.3 1.3 0 0 1-1.3-1.3v-4.9Z" fill="#fbbf24"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#451a03"/><path d="M6.8 8.7a1.3 1.3 0 0 1 1.3-1.3h2.7l1.2 1.3h4.6a1.3 1.3 0 0 1 1.3 1.3v5.3a1.3 1.3 0 0 1-1.3 1.3H8.1a1.3 1.3 0 0 1-1.3-1.3V8.7Z" fill="#d97706"/><path d="M6.8 10.4h11.1v4.9a1.3 1.3 0 0 1-1.3 1.3H8.1a1.3 1.3 0 0 1-1.3-1.3v-4.9Z" fill="#fbbf24"/>`)

	BadgeMCP = dualBadge("mcp", "MCP",
		`<circle cx="12" cy="12" r="10.5" fill="#ede9fe"/><path d="M9.5 6.8v3.5M14.5 6.8v3.5M8 10.3h8v2a4 4 0 0 1-8 0v-2ZM12 16.3v2.5" fill="none" stroke="#7c3aed" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#2e1065"/><path d="M9.5 6.8v3.5M14.5 6.8v3.5M8 10.3h8v2a4 4 0 0 1-8 0v-2ZM12 16.3v2.5" fill="none" stroke="#a78bfa" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>`)

	BadgeTodo = dualBadge("todo", "Todo",
		`<circle cx="12" cy="12" r="10.5" fill="#ecfdf5" stroke="#10b981" stroke-width="0.9"/><path d="m7.8 9.8 1.7 1.7 3.2-3.4M7.8 14.8h8.4" fill="none" stroke="#059669" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#064e3b" stroke="#34d399" stroke-width="0.9"/><path d="m7.8 9.8 1.7 1.7 3.2-3.4M7.8 14.8h8.4" fill="none" stroke="#34d399" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>`)

	BadgeSkill = dualBadge("skill", "Skill",
		`<circle cx="12" cy="12" r="10.5" fill="#e0e7ff"/><path d="M6.8 7.85c1.6 0 3.2.5 4.4 1.5v6.8c-1.2-.9-2.8-1.4-4.4-1.4v-6.9Zm10.4 0c-1.6 0-3.2.5-4.4 1.5v6.8c1.2-.9 2.8-1.4 4.4-1.4v-6.9Z" fill="#818cf8" stroke="#4f46e5" stroke-width="1.3" stroke-linejoin="round"/>`,
		`<circle cx="12" cy="12" r="10.5" fill="#1e1b4b"/><path d="M6.8 7.85c1.6 0 3.2.5 4.4 1.5v6.8c-1.2-.9-2.8-1.4-4.4-1.4v-6.9Zm10.4 0c-1.6 0-3.2.5-4.4 1.5v6.8c1.2-.9 2.8-1.4 4.4-1.4v-6.9Z" fill="#6366f1" stroke="#a5b4fc" stroke-width="1.3" stroke-linejoin="round"/>`)
)

// ResolveBrandBadgeForHost 根据域名返回对应官方品牌彩色图标，未命中特定品牌时返回彩色地球。
func ResolveBrandBadgeForHost(raw string) *BrandBadge {
	host := strings.ToLower(strings.TrimSpace(raw))
	if strings.Contains(host, "://") {
		if u, err := url.Parse(host); err == nil && u.Host != "" {
			host = strings.ToLower(u.Host)
		}
	}
	host = strings.TrimPrefix(host, "www.")
	switch {
	case strings.Contains(host, "postgres"):
		return BadgePostgreSQL
	case strings.Contains(host, "github"):
		return BadgeGitHub
	case strings.Contains(host, "gitlab"):
		return BadgeGitLab
	case strings.Contains(host, "bing"):
		return BadgeBing
	case strings.Contains(host, "google"):
		return BadgeGoogle
	case strings.Contains(host, "weather") || strings.Contains(host, "noaa") || strings.Contains(host, "accuweather") || strings.Contains(host, "mete"):
		return BadgeWeather
	case strings.Contains(host, "stackoverflow") || strings.Contains(host, "stackexchange"):
		return BadgeStackOverflow
	case strings.Contains(host, "mozilla.org") || strings.Contains(host, "mdn"):
		return BadgeMDN
	case strings.Contains(host, "wikipedia"):
		return BadgeWikipedia
	case strings.Contains(host, "youtube") || strings.Contains(host, "youtu.be"):
		return BadgeYouTube
	case strings.Contains(host, "reddit"):
		return BadgeReddit
	case strings.Contains(host, "golang.org") || strings.Contains(host, "go.dev"):
		return BadgeGo
	case strings.Contains(host, "typescriptlang"):
		return BadgeTypeScript
	case strings.Contains(host, "python.org"):
		return BadgePython
	case strings.Contains(host, "rust-lang"):
		return BadgeRust
	case strings.Contains(host, "docker"):
		return BadgeDocker
	default:
		return BadgeWeb
	}
}

// ResolveBrandBadgeForFile 根据文件路径后缀返回对应的彩色官方技术栈/文件图标。
func ResolveBrandBadgeForFile(path string) *BrandBadge {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(path)))
	if base == "dockerfile" || strings.HasPrefix(base, "docker-compose") {
		return BadgeDocker
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".sql", ".psql":
		return BadgePostgreSQL
	case ".go":
		return BadgeGo
	case ".ts", ".tsx":
		return BadgeTypeScript
	case ".js", ".jsx", ".mjs", ".cjs":
		return BadgeJavaScript
	case ".py":
		return BadgePython
	case ".rs":
		return BadgeRust
	default:
		return BadgeFileCode
	}
}

// canonicalBuiltinToolName 剥离官方内置插件命名空间前缀（plume.<id>/<tool> -> <tool>）；
// 第三方外部插件保持原规范名不剥离，防止外置插件冒充内置工具的彩色官方徽标。
func canonicalBuiltinToolName(toolName string) string {
	trimmed := strings.TrimSpace(toolName)
	if strings.HasPrefix(trimmed, "plume.") {
		if _, local, ok := strings.Cut(trimmed, "/"); ok && local != "" {
			return local
		}
	}
	return trimmed
}

// ResolveColoredToolBadge 根据工具名、路径、命令或文本内容智能解析出最高辨识度的彩色官方图标。
func ResolveColoredToolBadge(toolName, path, command, hintText string) *BrandBadge {
	canonName := canonicalBuiltinToolName(toolName)
	lowCmd := strings.ToLower(strings.TrimSpace(command))
	lowHint := strings.ToLower(hintText)
	switch canonName {
	case "web_search":
		if b := ResolveBrandBadgeForHost(hintText); b != BadgeWeb {
			return b
		}
		if strings.Contains(lowHint, "weather") || strings.Contains(lowHint, "天气") || strings.Contains(lowHint, "预报") {
			return BadgeWeather
		}
		return BadgeWeb
	case "web_fetch":
		return ResolveBrandBadgeForHost(path + " " + hintText)
	case "browser_open":
		if strings.Contains(lowHint, "http://") || strings.Contains(lowHint, "https://") {
			if b := ResolveBrandBadgeForHost(hintText); b != nil && b != BadgeWeb {
				return b
			}
		}
		return BadgeBrowser
	case "browser_read", "browser_act", "browser_tabs", "browser_viewport", "browser_screenshot":
		return BadgeBrowser
	case "read":
		if path != "" {
			return ResolveBrandBadgeForFile(path)
		}
		return BadgeFileCode
	case "edit":
		if path != "" {
			if b := ResolveBrandBadgeForFile(path); b != BadgeFileCode {
				return b
			}
		}
		return BadgeFileEdit
	case "write":
		if path != "" {
			if b := ResolveBrandBadgeForFile(path); b != BadgeFileCode {
				return b
			}
		}
		return BadgeFileCreate
	case "ls":
		return BadgeFolder
	case "glob", "grep", "recall":
		return BadgeSearch
	case "bash", "bash_output", "monitor", "bg_delivery":
		switch {
		case strings.HasPrefix(lowCmd, "git ") || strings.Contains(lowCmd, " git "):
			return BadgeGit
		case strings.HasPrefix(lowCmd, "go ") || strings.Contains(lowCmd, " go "):
			return BadgeGo
		case strings.Contains(lowCmd, "psql") || strings.Contains(lowCmd, "postgres") || strings.Contains(lowCmd, "select "):
			return BadgePostgreSQL
		case strings.Contains(lowCmd, "docker"):
			return BadgeDocker
		case strings.Contains(lowCmd, "python") || strings.Contains(lowCmd, "pytest"):
			return BadgePython
		case strings.Contains(lowCmd, "cargo"):
			return BadgeRust
		default:
			return BadgeTerminal
		}
	case "todo_write":
		return BadgeTodo
	case "skill":
		return BadgeSkill
	case "mcp_search", "mcp_call":
		return BadgeMCP
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			if strings.Contains(toolName, "postgres") || strings.Contains(toolName, "sql") {
				return BadgePostgreSQL
			}
			if strings.Contains(toolName, "github") {
				return BadgeGitHub
			}
			return BadgeMCP
		}
		if strings.Contains(lowHint, "http://") || strings.Contains(lowHint, "https://") {
			return ResolveBrandBadgeForHost(hintText)
		}
		return BadgeSearch
	}
}

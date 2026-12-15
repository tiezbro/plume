// about_release_notes.go 为「设置 › 关于」页提供当前版本更新日志的按语言切分与常驻展示卡片。
package storage

import (
	"regexp"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

var aboutEmbeddedNotes = map[string]string{
	"0.2.0": `<!-- lang:zh-Hans -->
- 全新插件市场 Arc UI 体验：垂直三段式画廊卡片、全链路原生骨架屏 180ms 交叉淡出、浅色全圆角胶囊连体按钮组与展开式搜索推荐面板，支持重进页面静默增量刷新。
- 全内置能力升级为纯契约原生视图：拉取请求、定时任务、SSH 终端主机、内置浏览器、Web 预览、工作树、代码审查与父子会话协作全面接入统一微内核。
- 修复内置浏览器 about:blank 占位覆写、SPA 登录后地址栏不更新、窄分栏视口缩放闪跳及受阻审批横幅文案错误/重复堆叠/不自动清理问题。
- 全面加固弹窗与浮层暗幕防穿透护盾，根治 Windows 10 及全平台下弹窗、侧栏抽屉、看图器工具栏、Toast 与环境卡片点空白误关闭问题。

<!-- lang:en -->
- Redesigned Marketplace with Arc UI: three-band gallery cards, native 180ms cross-fade skeletons, pill button groups, expanding search with live suggestions, and silent incremental revalidation.
- Pure-contract native views across built-in plugins: pull requests, scheduled tasks, SSH terminals, in-app browser, web preview, worktrees, code review, and multi-session collaboration.
- Fixed in-app browser about:blank overwrites, stale SPA URL bars after login, narrow-pane viewport flicker, and approval banner messaging, deduplication, and auto-cleanup.
- Hardened backdrop click-through shields across modals, settings, sidebar drawer, lightbox toolbars, toasts, and floating environment cards on Windows 10 and all desktop platforms.`,
	"0.1.0": `<!-- lang:zh-Hans -->
- 原生 Go/MyGo 桌面界面，支持浅色与深色主题独立配色、自定义强调色与代码外观调节。
- 接入多模型供应商与 Magpie 双向网关管理，支持本地加密凭据存储与实时连接测速。
- 新增扩展中心（技能、MCP 连接器、OAuth 登录与取消、插件 .mcp.json 变量配置）与长期记忆自动整理。
- 内置应用内增量检查更新、下载进度反馈与独立更新对话窗口。

<!-- lang:en -->
- Native Go/MyGo desktop UI with independent light and dark theme presets, custom accents, and code typography controls.
- Multi-provider model management and bidirectional Magpie gateway editing with encrypted local credentials and connection tests.
- Extensions hub featuring skills, MCP connectors (including OAuth cancel and plugin .mcp.json variable slots), and automatic memory summarization.
- Built-in update checker with live download progress and a standalone update dialog.`,
}

var (
	aboutLangCommentRe = regexp.MustCompile(`(?i)^\s*<!--\s*(?:lang\s*:\s*)?(zh(?:-hans|-cn|-sg)?|en(?:-[a-z]+)?)\s*-->\s*$`)
	aboutLangHeadingRe = regexp.MustCompile(`(?i)^\s*#{1,3}\s*(中文|简体中文|更新日志|更新说明|zh-hans|zh|english|changelog|what's changed|release notes|en)\s*$`)
)

// SelectAboutReleaseNotes 按当前界面语言（zh-Hans / en）切分双语更新说明。
func SelectAboutReleaseNotes(raw, locale string) string {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if text == "" {
		return ""
	}
	wantZh := isZhLocale(locale)
	if sec, ok := splitAboutNotesByRe(text, aboutLangCommentRe, wantZh); ok {
		return sec
	}
	if sec, ok := splitAboutNotesByRe(text, aboutLangHeadingRe, wantZh); ok {
		return sec
	}
	if sec, ok := splitAboutNotesByRule(text, wantZh); ok {
		return sec
	}
	return text
}

// CurrentVersionAboutNotes 返回当前运行版本对应界面语言的更新日志文本。
func CurrentVersionAboutNotes(version, locale string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(version), "v")
	raw := aboutEmbeddedNotes[clean]
	if raw == "" {
		raw = aboutEmbeddedNotes["0.2.0"]
	}
	return SelectAboutReleaseNotes(raw, locale)
}

func (a *view) buildCurrentVersionNotesSection(m locales.Messages, curVersion, locale string) {
	notes := CurrentVersionAboutNotes(curVersion, locale)
	if notes == "" {
		return
	}
	sectionTitle := m.SettingsAboutCurrentNotesSection(strings.TrimPrefix(strings.TrimSpace(curVersion), "v"))
	inkMuted := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.InkMuted })
	kit.SettingsSectionBlock(sectionTitle, func() {
		ui.Column().Key("about-current-release-notes").Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(6)).Children(func() {
			ui.Text(notes).Style(s.FontSize(12.5), s.LineHeight(1.55), s.TextColor(inkMuted))
		})
	})
}

func isZhLocale(locale string) bool {
	low := strings.ToLower(strings.TrimSpace(locale))
	return low == "" || strings.HasPrefix(low, "zh")
}

func splitAboutNotesByRe(text string, re *regexp.Regexp, wantZh bool) (string, bool) {
	lines := strings.Split(text, "\n")
	var zhLines, enLines []string
	cur := ""
	found := 0
	for _, line := range lines {
		if m := re.FindStringSubmatch(line); len(m) >= 2 {
			low := strings.ToLower(strings.TrimSpace(m[1]))
			if strings.HasPrefix(low, "zh") || low == "中文" || low == "简体中文" || low == "更新日志" || low == "更新说明" {
				cur = "zh"
			} else {
				cur = "en"
			}
			found++
			continue
		}
		if cur == "zh" {
			zhLines = append(zhLines, line)
		} else if cur == "en" {
			enLines = append(enLines, line)
		}
	}
	if found < 2 {
		return "", false
	}
	zh := strings.TrimSpace(strings.Join(zhLines, "\n"))
	en := strings.TrimSpace(strings.Join(enLines, "\n"))
	if wantZh && zh != "" {
		return zh, true
	}
	if !wantZh && en != "" {
		return en, true
	}
	if zh != "" {
		return zh, true
	}
	if en != "" {
		return en, true
	}
	return "", false
}

func splitAboutNotesByRule(text string, wantZh bool) (string, bool) {
	lines := strings.Split(text, "\n")
	sepIdx := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "---" || t == "***" {
			sepIdx = i
			break
		}
	}
	if sepIdx <= 0 || sepIdx >= len(lines)-1 {
		return "", false
	}
	left := strings.TrimSpace(strings.Join(lines[:sepIdx], "\n"))
	right := strings.TrimSpace(strings.Join(lines[sepIdx+1:], "\n"))
	leftCJK := hasAboutCJK(left)
	rightCJK := hasAboutCJK(right)
	if left == "" || right == "" || leftCJK == rightCJK {
		return "", false
	}
	if wantZh {
		if leftCJK {
			return left, true
		}
		return right, true
	}
	if !leftCJK {
		return left, true
	}
	return right, true
}

func hasAboutCJK(str string) bool {
	for _, r := range str {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

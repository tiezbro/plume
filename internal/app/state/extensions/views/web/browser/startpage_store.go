// startpage_store.go 封装起始页配置读写、纯内存兜底存储、URL/名称/文字图标推导与品牌引擎图标渲染。
package browser

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func spDefaultSnapshot() StartPageSnapshot {
	return StartPageSnapshot{
		SearchEngine: "bing",
		Background: StartPageBgSpec{
			Mode:      spBgModeNone,
			Preset:    spBgPresetMist,
			Blur:      false,
			BlurLevel: spBlurLevelMedium,
		},
		Apps: []StartPageAppItem{
			{ID: "preset-github", Name: "GitHub", URL: "https://github.com", IconMode: spIconModeAuto, IconColor: "slate"},
			{ID: "preset-gitlab", Name: "GitLab", URL: "https://gitlab.com", IconMode: spIconModeAuto, IconColor: "amber"},
		},
	}
}

func (c *startPageController) snapshot() StartPageSnapshot {
	if c == nil {
		return spDefaultSnapshot()
	}
	if c.deps != nil && c.deps.Snapshot != nil {
		snap := c.deps.Snapshot()
		snap.Background = snap.Background.Normalize()
		if strings.TrimSpace(snap.SearchEngine) == "" {
			snap.SearchEngine = "bing"
		}
		return snap
	}
	return c.mem
}

func (c *startPageController) iconColors() []string {
	if c != nil && c.deps != nil && c.deps.IconColors != nil {
		if cols := c.deps.IconColors(); len(cols) > 0 {
			return cols
		}
	}
	return spDefaultIconColors
}

func (c *startPageController) normalizeURL(raw string) (string, error) {
	if c != nil && c.deps != nil && c.deps.NormalizeURL != nil {
		return c.deps.NormalizeURL(raw)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty url")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("invalid url")
	}
	return u.String(), nil
}

func (c *startPageController) deriveAppName(normURL string) string {
	if c != nil && c.deps != nil && c.deps.DeriveAppName != nil {
		return c.deps.DeriveAppName(normURL)
	}
	u, err := url.Parse(strings.TrimSpace(normURL))
	if err != nil || u.Hostname() == "" {
		return strings.TrimSpace(normURL)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if parts := strings.Split(host, "."); len(parts) > 0 && parts[0] != "" {
		r0 := []rune(parts[0])
		r0[0] = unicode.ToUpper(r0[0])
		return string(r0)
	}
	return host
}

func (c *startPageController) deriveIconText(name, rawURL string) string {
	if c != nil && c.deps != nil && c.deps.DeriveIconText != nil {
		return c.deps.DeriveIconText(name, rawURL)
	}
	src := strings.TrimSpace(name)
	if src == "" {
		src = c.deriveAppName(rawURL)
	}
	runes := []rune(src)
	if len(runes) == 0 {
		return "W"
	}
	if len(runes) >= 2 && runes[0] <= 127 && runes[1] <= 127 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[:1]))
}

func (c *startPageController) saveApp(item StartPageAppItem) error {
	if c.deps != nil && c.deps.SaveApp != nil {
		return c.deps.SaveApp(item)
	}
	normURL, err := c.normalizeURL(item.URL)
	if err != nil {
		return err
	}
	item.URL = normURL
	if strings.TrimSpace(item.Name) == "" {
		item.Name = c.deriveAppName(normURL)
	}
	if item.ID == "" {
		c.memSeq++
		item.ID = fmt.Sprintf("app-%d", c.memSeq)
		c.mem.Apps = append(c.mem.Apps, item)
		return nil
	}
	for i := range c.mem.Apps {
		if c.mem.Apps[i].ID == item.ID {
			c.mem.Apps[i] = item
			return nil
		}
	}
	c.mem.Apps = append(c.mem.Apps, item)
	return nil
}

func (c *startPageController) deleteApp(id string) {
	if c.deps != nil && c.deps.DeleteApp != nil {
		_ = c.deps.DeleteApp(id)
		return
	}
	kept := c.mem.Apps[:0]
	for _, a := range c.mem.Apps {
		if a.ID != id {
			kept = append(kept, a)
		}
	}
	c.mem.Apps = kept
}

func (c *startPageController) reorderApps(fromID, toID string) {
	if c.deps != nil && c.deps.ReorderApps != nil {
		_ = c.deps.ReorderApps(fromID, toID)
		return
	}
	fromIdx, toIdx := -1, -1
	for i, a := range c.mem.Apps {
		if a.ID == fromID {
			fromIdx = i
		}
		if a.ID == toID {
			toIdx = i
		}
	}
	if fromIdx < 0 || toIdx < 0 || fromIdx == toIdx {
		return
	}
	item := c.mem.Apps[fromIdx]
	if fromIdx < toIdx {
		copy(c.mem.Apps[fromIdx:toIdx], c.mem.Apps[fromIdx+1:toIdx+1])
	} else {
		copy(c.mem.Apps[toIdx+1:fromIdx+1], c.mem.Apps[toIdx:fromIdx])
	}
	c.mem.Apps[toIdx] = item
}

func (c *startPageController) updateBackground(mode, preset, customFile string, blur *bool, blurLevel int) {
	if c.deps != nil && c.deps.UpdateBackground != nil {
		_ = c.deps.UpdateBackground(mode, preset, customFile, blur, blurLevel)
		return
	}
	if mode != "" {
		c.mem.Background.Mode = mode
	}
	if preset != "" {
		c.mem.Background.Preset = preset
	}
	if customFile != "" {
		c.mem.Background.CustomFile = customFile
	}
	if blur != nil {
		c.mem.Background.Blur = *blur
	}
	if blurLevel > 0 {
		c.mem.Background.BlurLevel = blurLevel
	}
	c.mem.Background = c.mem.Background.Normalize()
}

func (c *startPageController) resetBackground() {
	if c.deps != nil && c.deps.ResetBackground != nil {
		_ = c.deps.ResetBackground()
		return
	}
	c.mem.Background = spDefaultSnapshot().Background
}

func (c *startPageController) setSearchEngine(id string) {
	if c.deps != nil && c.deps.SetSearchEngine != nil {
		_ = c.deps.SetSearchEngine(id)
		return
	}
	c.mem.SearchEngine = id
}

func (c *startPageController) addSearchEngine(name, tmpl string) error {
	if c.deps != nil && c.deps.AddSearchEngine != nil {
		return c.deps.AddSearchEngine(name, tmpl)
	}
	name, tmpl = strings.TrimSpace(name), strings.TrimSpace(tmpl)
	if name == "" || !strings.Contains(tmpl, "%s") {
		return errors.New("invalid search engine")
	}
	if _, err := c.normalizeURL(strings.ReplaceAll(tmpl, "%s", "test")); err != nil {
		return err
	}
	c.memSeq++
	id := fmt.Sprintf("eng-%d", c.memSeq)
	c.mem.CustomSearchEngines = append(c.mem.CustomSearchEngines, StartPageEngineItem{
		ID: id, Name: name, Custom: true,
	})
	c.mem.SearchEngine = id
	return nil
}

func (c *startPageController) removeSearchEngine(id string) {
	if c.deps != nil && c.deps.RemoveSearchEngine != nil {
		_ = c.deps.RemoveSearchEngine(id)
		return
	}
	kept := c.mem.CustomSearchEngines[:0]
	for _, ce := range c.mem.CustomSearchEngines {
		if ce.ID != id {
			kept = append(kept, ce)
		}
	}
	c.mem.CustomSearchEngines = kept
	if c.mem.SearchEngine == id {
		c.mem.SearchEngine = "bing"
	}
}

func (c *startPageController) startPageSearchEngines(m locales.Messages) []StartPageEngineItem {
	st := c.snapshot()
	items := []StartPageEngineItem{
		{ID: "bing", Name: m.BrowserStartEngineBing()},
		{ID: "google", Name: m.BrowserStartEngineGoogle()},
	}
	for _, ce := range st.CustomSearchEngines {
		items = append(items, StartPageEngineItem{ID: ce.ID, Name: ce.Name, Custom: true})
	}
	return items
}

func (c *startPageController) currentSearchEngine(m locales.Messages) StartPageEngineItem {
	st := c.snapshot()
	for _, it := range c.startPageSearchEngines(m) {
		if it.ID == st.SearchEngine {
			return it
		}
	}
	switch st.SearchEngine {
	case "duckduckgo":
		return StartPageEngineItem{ID: "duckduckgo", Name: "DuckDuckGo"}
	case "baidu":
		return StartPageEngineItem{ID: "baidu", Name: "Baidu"}
	case "custom":
		return StartPageEngineItem{ID: "custom", Name: "Custom"}
	}
	return StartPageEngineItem{ID: "bing", Name: m.BrowserStartEngineBing()}
}

// renderStartPageBrandBadge 以原生多色矢量位图渲染品牌图标（避免单色 ui.Icon 染色退化）。
func renderStartPageBrandBadge(b *icons.BrandBadge, size float32, cover bool, r ui.Reader[theme.Palette]) {
	if b == nil {
		return
	}
	fit := ui.Contain
	if cover {
		fit = ui.Cover
	}
	if b.Dark == nil || b.Dark == b.Light {
		if b.Light != nil {
			ui.Image(b.Light).Fit(fit).Style(s.Width(size), s.Height(size), s.NoShrink(true))
		}
		return
	}
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Children(func() {
		if b.Light != nil {
			ui.Image(b.Light).Fit(fit).Style(
				s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
				ui.LiveOpacity(func() float32 { return 1 - r.Get().DarkMix }),
			)
		}
		if b.Dark != nil {
			ui.Image(b.Dark).Fit(fit).Style(
				s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
				ui.LiveOpacity(func() float32 { return r.Get().DarkMix }),
			)
		}
	})
}

func renderStartPageEngineGlyph(r ui.Reader[theme.Palette], engineID, name string, size float32) {
	switch engineID {
	case "bing":
		// Bing 丝带轮廓较修长，放大 2.5px 使三枚引擎图标在视觉体量上与 Google 齐重。
		renderStartPageBrandBadge(icons.GlyphBing, size+2.5, false, r)
	case "google":
		renderStartPageBrandBadge(icons.GlyphGoogle, size, false, r)
	default:
		glyph := "S"
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			r0, _ := utf8.DecodeRuneInString(trimmed)
			glyph = strings.ToUpper(string(r0))
		}
		ui.Box().Style(
			s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RPill), s.Background(cur.Accent.Alpha(0.16)))
			}),
		).Children(func() {
			ui.Text(glyph).Style(
				s.FontSize(max(float32(10), size*0.54)), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			)
		})
	}
}

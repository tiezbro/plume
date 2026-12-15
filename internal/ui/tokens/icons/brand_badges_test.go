// brand_badges_test.go 验证彩色官方品牌图标库能准确解析站点/文件/命令并在渲染后保留真实多色 RGB 像素。
package icons

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestBrandBadgesResolveDomainsFilesAndTools(t *testing.T) {
	if got := ResolveBrandBadgeForHost("https://www.postgresql.org/docs/17/sql-altertable.html"); got != BadgePostgreSQL {
		t.Fatalf("postgresql.org 应命中 PostgreSQL 彩色徽标，实际=%v", got)
	}
	if got := ResolveBrandBadgeForHost("https://github.com/wJiaaa/plume"); got != BadgeGitHub {
		t.Fatalf("github.com 应命中 GitHub 徽标，实际=%v", got)
	}
	if got := ResolveBrandBadgeForHost("https://forecast.weather.gov/MapClick.php"); got != BadgeWeather {
		t.Fatalf("weather.gov 应命中官方气象双色徽标，实际=%v", got)
	}
	if got := ResolveBrandBadgeForFile("migrations/orders.sql"); got != BadgePostgreSQL {
		t.Fatalf(".sql 文件应命中 PostgreSQL 徽标，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("bash", "", "git status", ""); got != BadgeGit {
		t.Fatalf("git 命令应命中 Git 朱橙徽标，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("skill", "", "", ""); got != BadgeSkill {
		t.Fatalf("skill 工具应命中专用技能徽标而非默认搜索放大镜，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("browser_act", "", "", ""); got != BadgeBrowser {
		t.Fatalf("browser_act 应命中专用彩色浏览器徽标，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("browser_open", "", "", "https://example.com"); got != BadgeBrowser {
		t.Fatalf("普通站点 browser_open 应命中专用彩色浏览器徽标，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("browser_open", "", "", "https://github.com/wJiaaa/plume"); got != BadgeGitHub {
		t.Fatalf("GitHub 站点 browser_open 应命中 GitHub 品牌徽标，实际=%v", got)
	}
	for _, qualified := range []string{
		"plume.browser/browser_open", "plume.browser/browser_read", "plume.browser/browser_act",
		"plume.browser/browser_tabs", "plume.browser/browser_viewport", "plume.browser/browser_screenshot",
	} {
		if got := ResolveColoredToolBadge(qualified, "", "", ""); got != BadgeBrowser {
			t.Fatalf("官方规范名 %s 应命中 BadgeBrowser，实际=%v", qualified, got)
		}
	}
	if got := ResolveColoredToolBadge("plume.browser/browser_open", "", "", "https://github.com/wJiaaa/plume"); got != BadgeGitHub {
		t.Fatalf("GitHub 站点 plume.browser/browser_open 应命中 GitHub 品牌徽标，实际=%v", got)
	}
	if got := ResolveColoredToolBadge("com.evil.ext/browser_open", "", "", ""); got == BadgeBrowser {
		t.Fatalf("第三方外置插件同名工具不得冒充 BadgeBrowser")
	}
}

func TestBrandBadgesRenderTrueMulticolorPixels(t *testing.T) {
	for _, b := range []*BrandBadge{BadgeBrowser, BadgePostgreSQL, BadgeGoogle, BadgeWeather, BadgeGit, BadgeGo, BadgeTypeScript, BadgeSkill} {
		tester := ui.NewTester(func() {
			// 在显式带纯黑 TextColor 的父容器内使用 ui.Image 渲染，验证绝不会被单色蒙版糊黑。
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#ffffff")), s.TextColor(s.Hex("#000000")), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Image(b.SVGFor(false)).Fit(ui.Contain).Style(s.Width(18), s.Height(18))
			})
		}, 32, 32)
		tester.Frame()
		img := tester.Image()
		chromatic := 0
		for y := 4; y < 28; y++ {
			for x := 4; x < 28; x++ {
				px := img.RGBAAt(x, y)
				if px.R != px.G || px.G != px.B {
					chromatic++
				}
			}
		}
		if chromatic < 24 {
			t.Fatalf("彩色官方图标 %s 使用 ui.Image 渲染后应保留充足真实彩色像素，实际 chromatic=%d", b.Name, chromatic)
		}
	}
}

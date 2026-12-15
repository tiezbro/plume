package action

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func diffPixels(a, b *image.RGBA) int {
	rect := a.Bounds().Intersect(b.Bounds())
	diffs := 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffs++
			}
		}
	}
	return diffs
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	cp := image.NewRGBA(src.Bounds())
	copy(cp.Pix, src.Pix)
	return cp
}

func countInkPixels(img *image.RGBA, bgR, bgG, bgB uint8) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			dr := int(c.R) - int(bgR)
			dg := int(c.G) - int(bgG)
			db := int(c.B) - int(bgB)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr+dg+db > 36 {
				n++
			}
		}
	}
	return n
}

// TestAnimatedIconHoverMotionAndReducedMode 验证全站 Lucide Animated 风格部件级分段微动效图标在静息态与原 Lucide 轮廓一致、
// 悬停时真实驱动像素级部件联动、移出后精确复位，并在 reduced=true 时保持静态零位移。
func TestAnimatedIconHoverMotionAndReducedMode(t *testing.T) {
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	cases := []struct {
		name         string
		icon         *ui.SVG
		expectLayers bool
	}{
		{"arrow_left", icons.ArrowLeft, true},
		{"arrow_right", icons.ArrowRight, true},
		{"arrow_down", icons.ArrowDown, true},
		{"arrow_up_right", icons.ArrowUpRight, true},
		{"arrow_down_to_line", icons.ArrowDownToLine, true},
		{"arrow_up_from_line", icons.ArrowUpFromLine, true},
		{"send", icons.Send, true},
		{"chevron", icons.Chevron, true},
		{"chevron_left", icons.ChevronLeft, true},
		{"chevron_down", icons.ChevronDown, true},
		{"chevron_up", icons.ChevronUp, true},
		{"chevrons_up_down", icons.ChevronsUpDown, true},
		{"chevrons_down_up", icons.ChevronsDownUp, true},
		{"plus", icons.Plus, true},
		{"close", icons.Close, true},
		{"search", icons.Search, true},
		{"copy", icons.Copy, true},
		{"check", icons.Check, true},
		{"check_circle", icons.CheckCircle, true},
		{"rotate_ccw", icons.RotateCcw, true},
		{"refresh_cw", icons.RefreshCw, true},
		{"undo", icons.Undo, true},
		{"pencil", icons.Pencil, true},
		{"square_pen", icons.SquarePen, true},
		{"trash2", icons.Trash2, true},
		{"external_link", icons.ExternalLink, true},
		{"square_arrow_out", icons.SquareArrowOutUpRight, true},
		{"maximize2", icons.Maximize2, true},
		{"minimize2", icons.Minimize2, true},
		{"download", icons.Download, true},
		{"more_horizontal", icons.MoreHorizontal, true},
		{"play", icons.Play, true},
		{"stop", icons.Stop, true},
		{"pause", icons.Pause, true},
		{"thumbs_up", icons.ThumbsUp, true},
		{"thumbs_up_filled", icons.ThumbsUpFilled, true},
		{"thumbs_down", icons.ThumbsDown, true},
		{"thumbs_down_filled", icons.ThumbsDownFilled, true},
		{"zap", icons.Zap, true},
		{"pin", icons.Pin, true},
		{"split", icons.Split, true},
		{"volume2", icons.Volume2, true},
		{"settings", icons.Settings, true},
		{"settings2", icons.Settings2, true},
		{"chat", icons.MessagesSquare, true},
		{"store", icons.Store, true},
		{"pr", icons.GitPullRequestArrow, true},
		{"git_branch", icons.GitBranch, true},
		{"clock", icons.Clock, true},
		{"history", icons.History, true},
		{"list_todo", icons.ListTodo, true},
		{"file_text", icons.FileText, true},
		{"file_code", icons.FileCode, true},
		{"file_image", icons.FileImage, true},
		{"square_terminal", icons.SquareTerminal, true},
		{"terminal", icons.Terminal, true},
		{"folder", icons.Folder, true},
		{"folder_lock", icons.FolderLock, true},
		{"brain", icons.Brain, true},
		{"shield", icons.Shield, true},
		{"shield_alert", icons.ShieldAlert, true},
		{"shield_check", icons.ShieldCheck, true},
		{"sparkles", icons.Sparkles, true},
		{"bell", icons.Bell, true},
		{"server", icons.Server, true},
		{"layers", icons.Layers, true},
		{"blocks", icons.Blocks, true},
		{"layout_grid", icons.LayoutGrid, true},
		{"plug", icons.Plug, true},
		{"eye", icons.Eye, true},
		{"lock", icons.Lock, true},
		{"sun", icons.Sun, true},
		{"moon", icons.Moon, true},
		{"compass", icons.Compass, true},
		{"camera", icons.Camera, true},
		{"house", icons.House, true},
		{"clipboard_pen", icons.ClipboardPen, true},
		{"paperclip", icons.Paperclip, true},
		{"webhook", icons.Webhook, true},
		{"circle_alert", icons.CircleAlert, true},
		{"triangle_alert", icons.TriangleAlert, true},
		{"palette", icons.Palette, true},
		{"sliders", icons.Sliders, true},
		{"bot", icons.Bot, true},
		{"globe", icons.Globe, true},
		{"code2", icons.Code2, true},
		{"box", icons.Box, true},
		{"play_outline", icons.PlayOutline, true},
		{"git_fork", icons.GitFork, true},
		{"bar_chart3", icons.BarChart3, true},
		{"hard_drive", icons.HardDrive, true},
		{"info", icons.Info, true},
		{"archive", icons.Archive, true},
		{"monitor", icons.Monitor, true},
		{"user", icons.User, true},
		{"users", icons.Users, true},
		{"book_open", icons.BookOpen, true},
		{"folder_plus", icons.FolderPlus, true},
		{"folder_up", icons.FolderUp, true},
		{"link2", icons.Link2, true},
		{"image", icons.Image, true},
		{"wrench", icons.Wrench, true},
		{"star", icons.Star, true},
		{"star_filled", icons.StarFilled, true},
		{"message_square", icons.MessageSquare, true},
		{"list_checks", icons.ListChecks, true},
		{"list_filter", icons.ListFilter, true},
		{"alarm_clock", icons.AlarmClock, true},
		{"calendar_plus", icons.CalendarPlus, true},
		{"lightbulb", icons.Lightbulb, true},
		{"workflow", icons.Workflow, true},
		{"cloud", icons.Cloud, true},
		{"flask_conical", icons.FlaskConical, true},
		{"briefcase", icons.Briefcase, true},
		{"zoom_in", icons.ZoomIn, true},
		{"zoom_out", icons.ZoomOut, true},
		{"activity", icons.Activity, true},
		{"fallback_eraser", icons.Eraser, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasAnimatedLayers(tc.icon); got != tc.expectLayers {
				t.Fatalf("图标 %s HasAnimatedLayers=%v want=%v", tc.name, got, tc.expectLayers)
			}

			// 1. 静息态与原版 Lucide 图标像素轮廓应高度一致（零缺笔、零空绘）。
			refTT := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(p.Shell), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(tc.icon).Style(s.Width(24), s.Height(24), s.TextColor(p.Ink))
				})
			}, 64, 64)
			refTT.Frame()
			refInk := countInkPixels(refTT.Image(), 255, 255, 255)
			if refInk == 0 {
				t.Fatalf("图标 %s 原版渲染为空", tc.name)
			}

			hovered := ui.NewSignal(false)
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(p.Shell), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					AnimatedIcon("anim-"+tc.name, tc.icon, 24, p.Ink, hovered)
				})
			}, 64, 64)
			tt.Frame()
			idleImg := cloneRGBA(tt.Image())
			idleInk := countInkPixels(idleImg, 255, 255, 255)
			diffInk := idleInk - refInk
			if diffInk < 0 {
				diffInk = -diffInk
			}
			if float64(diffInk) > float64(refInk)*0.12+4 {
				t.Fatalf("图标 %s 静息态与原 Lucide 轮廓覆盖偏差过大：idleInk=%d refInk=%d", tc.name, idleInk, refInk)
			}

			// 2. 悬停推进动画应真实驱动像素变化。
			hovered.Set(true)
			tt.Advance(160 * time.Millisecond)
			hoverImg := cloneRGBA(tt.Image())
			if d := diffPixels(idleImg, hoverImg); d == 0 {
				t.Fatalf("图标 %s 悬停推进动画后像素未变化，微动效未生效", tc.name)
			}

			// 3. 移出悬停后精确回位到静息态。
			hovered.Set(false)
			tt.Advance(1500 * time.Millisecond)
			restoredImg := tt.Image()
			if d := diffPixels(idleImg, restoredImg); d != 0 {
				t.Fatalf("图标 %s 移出悬停后未回位到静息态：残留差异像素=%d", tc.name, d)
			}
			assertCleanReactive(t, tt)

			// 4. reduced=true 时悬停零位移。
			pRed := p
			pRed.Reduced = true
			hoveredRed := ui.NewSignal(false)
			ttReduced := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(pRed.Shell), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					theme.With(pRed, func() {
						AnimatedIcon("anim-red-"+tc.name, tc.icon, 24, pRed.Ink, hoveredRed)
					})
				})
			}, 64, 64)
			ttReduced.Frame()
			redIdle := cloneRGBA(ttReduced.Image())
			hoveredRed.Set(true)
			ttReduced.Advance(200 * time.Millisecond)
			if d := diffPixels(redIdle, ttReduced.Image()); d != 0 {
				t.Fatalf("图标 %s reduced=true 悬停时不应产生像素变化：diff=%d", tc.name, d)
			}
			assertCleanReactive(t, ttReduced)
		})
	}
}

// TestActionControlsDefaultEnableLucideAnimated 验证 IconButton、CopyButton 与带图标 Button 无需显式开关即可默认驱动 Lucide Animated 部件微动效。
func TestActionControlsDefaultEnableLucideAnimated(t *testing.T) {
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell), s.Padding(16), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
				IconButton(IconSpec{Key: "def-trash", Icon: icons.Trash2, Label: func() string { return "删除" }})
				CopyButton(CopySpec{Key: "def-copy", Label: "复制", Text: func() string { return "hello" }})
				Button(ButtonSpec{
					Key:   "def-allow",
					Label: func() string { return "允许一次" },
					Icon:  icons.Check,
					Tone:  TonePrimary,
				})
			})
		})
	}, 320, 80)
	tt.Frame()
	idle := cloneRGBA(tt.Image())

	// 依次真实悬停到删除按钮（垃圾桶掀盖）、复制按钮（双页错开）与主按钮（对勾微弹），确认每次均有真实动画帧变化。
	for _, label := range []string{"删除", "复制", "允许一次"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("找不到控件 %q", label)
		}
		tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		first := cloneRGBA(tt.Image())
		tt.Advance(160 * time.Millisecond)
		after := tt.Image()
		if d := diffPixels(first, after); d == 0 {
			t.Fatalf("控件 %q 悬停后未观测到 Lucide Animated 弹簧帧过渡", label)
		}
		if d := diffPixels(idle, after); d == 0 {
			t.Fatalf("控件 %q 悬停态与静息态完全一致", label)
		}
	}
	assertCleanReactive(t, tt)

	if dir := os.Getenv("PLUME_ANIM_ICON_VISUAL_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建截图目录失败：%v", err)
		}
		showcase := []struct {
			label string
			icon  *ui.SVG
		}{
			{"Plus", icons.Plus}, {"Settings", icons.Settings}, {"Search", icons.Search}, {"ArrowLeft", icons.ArrowLeft},
			{"Copy", icons.Copy}, {"Trash2", icons.Trash2}, {"Pencil", icons.Pencil}, {"RotateCcw", icons.RotateCcw},
			{"ThumbsUp", icons.ThumbsUp}, {"Send", icons.Send}, {"Brain", icons.Brain}, {"Shield", icons.Shield},
			{"Bell", icons.Bell}, {"Clock", icons.Clock}, {"Sparkles", icons.Sparkles}, {"External", icons.ExternalLink},
		}
		hoverAll := ui.NewSignal(false)
		st := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell), s.Padding(20), s.Gap(14)).Children(func() {
				ui.Text("Lucide Animated Showcase — Row 1: Idle (Lucide 1.85px)  |  Row 2: Hovered (Part-level Spring)").
					Style(s.FontSize(12), s.TextColor(p.InkMuted))
				for _, isHov := range []bool{false, true} {
					rowTag := "idle"
					if isHov {
						rowTag = "hov"
					}
					hovCond := func() bool { return isHov && hoverAll.Get() }
					ui.Row().Key("row-"+rowTag).Style(s.Gap(12), s.Align(s.Center)).Children(func() {
						for _, item := range showcase {
							ui.Column().Key(rowTag+"-"+item.label).Style(s.Width(44), s.Gap(4), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(34), s.Height(34), s.Radius(p.RBtn), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.LineSoft), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									AnimatedIcon(rowTag+"-ic-"+item.label, item.icon, 18, p.Icon, hovCond)
								})
								ui.Text(item.label).Style(s.FontSize(9), s.TextColor(p.InkFaint), s.SingleLine(true))
							})
						}
					})
				}
			})
		}, 940, 170)
		st.Frame()
		hoverAll.Set(true)
		st.Advance(240 * time.Millisecond)
		f, err := os.Create(filepath.Join(dir, "lucide_animated_showcase.png"))
		if err != nil {
			t.Fatalf("写入 showcase 截图失败：%v", err)
		}
		_ = png.Encode(f, st.Image())
		_ = f.Close()

		// 同步输出设置导航 21 枚核心图标的 Idle vs Hovered 对比拼图。
		settingsShowcase := []struct {
			label string
			icon  *ui.SVG
		}{
			{"常规", icons.Settings2}, {"外观", icons.Palette}, {"模型", icons.Layers}, {"默认", icons.Sliders},
			{"个性", icons.Sparkles}, {"记忆", icons.Brain}, {"智能体", icons.Bot}, {"命令", icons.SquareTerminal},
			{"钩子", icons.Webhook}, {"搜索", icons.Globe}, {"索引", icons.Code2}, {"浏览", icons.Compass},
			{"截图", icons.Camera}, {"插件", icons.Box}, {"脚本", icons.PlayOutline}, {"工作树", icons.GitFork},
			{"托管", icons.GitPullRequestArrow}, {"用量", icons.BarChart3}, {"存储", icons.HardDrive}, {"关于", icons.Info}, {"归档", icons.Archive},
		}
		hoverSettings := ui.NewSignal(false)
		sst := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell), s.Padding(16), s.Gap(12)).Children(func() {
				ui.Text("Settings Nav 21 Lucide Animated Icons — Row 1: Idle  |  Row 2: Hovered").Style(s.FontSize(12), s.TextColor(p.InkMuted))
				for _, isHov := range []bool{false, true} {
					tag := "idle"
					if isHov {
						tag = "hov"
					}
					hovCond := func() bool { return isHov && hoverSettings.Get() }
					ui.Row().Key("srow-"+tag).Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						for _, item := range settingsShowcase {
							ui.Column().Key("s-"+tag+"-"+item.label).Style(s.Width(40), s.Gap(4), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(32), s.Height(32), s.Radius(p.RBtn), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.LineSoft), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									AnimatedIcon("s-"+tag+"-ic-"+item.label, item.icon, 16, p.Icon, hovCond)
								})
								ui.Text(item.label).Style(s.FontSize(9), s.TextColor(p.InkFaint), s.SingleLine(true))
							})
						}
					})
				}
			})
		}, 1040, 160)
		sst.Frame()
		hoverSettings.Set(true)
		sst.Advance(240 * time.Millisecond)
		sf, err := os.Create(filepath.Join(dir, "settings_nav_21_showcase.png"))
		if err != nil {
			t.Fatalf("写入 settings showcase 截图失败：%v", err)
		}
		_ = png.Encode(sf, sst.Image())
		_ = sf.Close()
	}
}

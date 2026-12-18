// panel_slide_smoothness_regression_test.go 高频步进回归验证右侧面板开合全过程（复刻 60fps 录屏场景）：
//  1. Header 右侧「环境」按钮在关闭全程严格单调右移、打开全程严格单调左移，零反向回弹与 ±40pt 硬瞬移；
//  2. 关闭唯一标签页第 1 帧面板内容不闪白、顶栏标签与「+」不闪灭瞬移，动画落定后彻底释放预览资源；
//  3. 展开/收起全程 [↗□]/[⤢] 按钮在可见透明度下绝不被右缘竖切腰斩且不侵入 panel-toggle；
//  4. 滑行中段左侧对话正文无逐帧重排上下跳动。
//
// 设置 PLUME_VERIFY_SLIDE_DIR 时同步导出逐帧拼图与 1:1 Header 竖向堆叠切片供视觉审计。
package shell

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func writeHighContrastMediaPNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			c := color.RGBA{R: 22, G: 38, B: 68, A: 255}
			if x < 10 || x >= 630 || y < 10 || y >= 350 {
				c = color.RGBA{R: 240, G: 90, B: 60, A: 255}
			} else if x < 320 && y < 180 {
				c = color.RGBA{R: 35, G: 110, B: 210, A: 255}
			} else if x >= 320 && y >= 180 {
				c = color.RGBA{R: 28, G: 160, B: 120, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	return p
}

func countNonWhitePixels(img *image.RGBA, x0, y0, x1, y1 int) int {
	b := img.Bounds()
	x0, y0 = max(b.Min.X, x0), max(b.Min.Y, y0)
	x1, y1 = min(b.Max.X, x1), min(b.Max.Y, y1)
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if c.R < 238 || c.G < 238 || c.B < 238 {
				n++
			}
		}
	}
	return n
}

func saveHeaderStrip(path string, frames []*image.RGBA, x0, y0, x1, y1 int) {
	if len(frames) == 0 {
		return
	}
	b := frames[0].Bounds()
	x0, y0 = max(b.Min.X, x0), max(b.Min.Y, y0)
	x1, y1 = min(b.Max.X, x1), min(b.Max.Y, y1)
	sw, sh := x1-x0, y1-y0
	if sw <= 0 || sh <= 0 {
		return
	}
	out := image.NewRGBA(image.Rect(0, 0, sw, sh*len(frames)))
	for i, fr := range frames {
		draw.Draw(out, image.Rect(0, i*sh, sw, (i+1)*sh), fr, image.Pt(x0, y0), draw.Src)
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if f, err := os.Create(path); err == nil {
		_ = png.Encode(f, out)
		_ = f.Close()
	}
}

func findMarkerTextY(h *harness, needle string) (float32, bool) {
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleText && acc.Bounds.H > 0 && strings.Contains(acc.Name, needle) {
			return acc.Bounds.Y, true
		}
	}
	return 0, false
}

func TestPanelSlideHeaderMonotonicNoFlashNoClipAndStableTranscript(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS 顶行 panel-top-row 高频回归仅在 darwin 下运行")
	}
	h := newHarness(t)
	h.tester.Resize(1312, 775)
	h.app.SidebarOpen = true
	h.app.Prefs.SidebarWidth = 220
	h.app.Prefs.PanelWidth = 640
	h.app.Prefs.ReduceMotion = "off"
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainLayout)
	h.tester.SetLocale("zh-Hans")

	dir := t.TempDir()
	mediaPath := writeHighContrastMediaPNG(t, dir, "OpenMicroduck_V2_Demo.png")
	const marker = "视频已保存到本地目录，请点击右侧查看完整画面效果与细节"
	longBody := strings.Repeat("这是一段用于验证右侧面板开合期间对话正文折行稳定性的测试段落。", 12) + "\n\n" + marker + "\n\n" + strings.Repeat("继续补充一段较长的说明文字以确保在窄栏与宽栏下发生真实换行。", 10)
	now := time.Now().UnixMilli()
	seeded := seedTestSession(t, h, "面板丝滑核验", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我检查视频预览并测试面板开合。"}}, Timestamp: now - 20000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: longBody}}, StopReason: llm.StopDone, Timestamp: now - 10000},
	})
	h.app.sessions.OpenSession(seeded.ID)
	h.applyUntil("加载测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) >= 2
	})
	h.settle()

	openAndWait := func() int {
		panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, mediaPath)
		for range 50 {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
		}
		h.applyUntil("等待图片预览就绪", func() bool {
			ref, ok := h.activePanelTab()
			if !ok {
				return false
			}
			snap, ok := panelpreview.InspectTab(&h.app.panels.preview, ref.ID)
			return ok && snap.Mode == panelpreview.ModeImage && snap.ImgW > 0
		})
		for range 20 {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
		}
		ref, ok := h.activePanelTab()
		if !ok {
			t.Fatal("未打开预览标签")
		}
		return ref.ID
	}

	tabID := openAndWait()
	envBtn := h.app.MainWindow().EnvCard.ToggleBtn
	if !envBtn.Valid() {
		t.Fatal("未找到顶栏环境开关按钮")
	}
	toggleRect, ok := h.tester.Find("收起面板")
	if !ok {
		t.Fatal("未找到右上角收起面板按钮")
	}
	shellBefore := h.app.panelCtrl.PanelHandle().Bounds()
	addBefore := h.app.panelCtrl.AddBtnHandle().Bounds()
	beforeRelAddX := addBefore.X - shellBefore.X
	beforeImg := cloneRGBA(h.tester.Image())
	beforeNonWhite := countNonWhitePixels(beforeImg, int(shellBefore.X)+40, int(shellBefore.Y)+120, int(shellBefore.X+shellBefore.W)-40, int(shellBefore.Y+shellBefore.H)-80)
	if beforeNonWhite < 5000 {
		t.Fatalf("关闭前面板应渲染高对比度媒体内容，nonWhite=%d shell=%+v", beforeNonWhite, shellBefore)
	}

	outDir := strings.TrimSpace(os.Getenv("PLUME_VERIFY_SLIDE_DIR"))
	var closeFrames, openFrames []*image.RGBA
	if outDir != "" {
		closeFrames = append(closeFrames, beforeImg)
	}

	// 1. 关闭唯一标签页：精准 60fps（每调用一次 Frame 推进 MyGo 内置 16ms refresh），密集覆盖临界帧。
	prevEnvX := envBtn.Bounds().X
	prevShellW := shellBefore.W
	beforeMarkerY, hasBeforeMarker := findMarkerTextY(h, marker)
	h.app.panelCtrl.Close(tabID, true)
	h.tester.Frame()
	if snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tabID); !ok || snap.ImgW <= 0 {
		t.Fatalf("关闭唯一标签页首帧应保留 closingGhost 退场快照，而非立即销毁变白")
	}
	if hasBeforeMarker {
		if y0, ok := findMarkerTextY(h, marker); ok && math.Abs(float64(y0-beforeMarkerY)) > 2 {
			t.Fatalf("关闭起滑首帧对话正文发生跳行：beforeY=%.1f step0Y=%.1f（未锁住 lastSteadyColW）", beforeMarkerY, y0)
		}
	}
	closeMidPrevY := float32(-1)
	for step := range 50 {
		if step > 0 {
			h.tester.Frame()
		}
		curImg := h.tester.Image()
		if outDir != "" && step < 44 {
			closeFrames = append(closeFrames, cloneRGBA(curImg))
		}
		shellR := h.app.panelCtrl.PanelHandle().Bounds()
		if step == 0 || step == 1 {
			nw := countNonWhitePixels(curImg, int(shellR.X)+40, int(shellR.Y)+120, int(shellR.X+shellR.W)-40, int(shellR.Y+shellR.H)-80)
			if nw < 3000 {
				t.Fatalf("关闭第 %d 帧面板闪白变空：nonWhite=%d shell=%+v", step, nw, shellR)
			}
			// 当可用顶栏宽度仍足以放下完整标签+加号+右端操作钮（> 290）时，「+」相对面板左缘不得发生瞬移。
			if shellR.W-40 > 290 {
				addR := h.app.panelCtrl.AddBtnHandle().Bounds()
				if addR.W > 0 {
					relX := addR.X - shellR.X
					if math.Abs(float64(relX-beforeRelAddX)) > 3 {
						t.Fatalf("关闭第 %d 帧「+」按钮相对面板左缘发生瞬移：before=%.1f cur=%.1f shellW=%.1f", step, beforeRelAddX, relX, shellR.W)
					}
				}
			}
		}
		if curEnvR := envBtn.Bounds(); curEnvR.W > 0 {
			dx := curEnvR.X - prevEnvX
			dShell := math.Abs(float64(shellR.W - prevShellW))
			if dx < -0.6 {
				t.Fatalf("关闭第 %d 帧（%dms）Header 按钮反向左退：prevX=%.2f curX=%.2f dx=%.2f shellW=%.2f", step, (step+1)*16, prevEnvX, curEnvR.X, dx, shellR.W)
			}
			// 按钮位移不得超出面板自身该帧收缩量（防双重预留解除时 ±40pt 硬瞬移）。
			if float64(dx) > dShell+2.0 {
				t.Fatalf("关闭第 %d 帧（%dms）Header 按钮超额硬瞬移：prevX=%.2f curX=%.2f dx=%.2f dShell=%.2f shellW=%.2f", step, (step+1)*16, prevEnvX, curEnvR.X, dx, dShell, shellR.W)
			}
			prevEnvX = curEnvR.X
		}
		prevShellW = shellR.W
		// 滑行中段（panelW 介于 80..380）检查对话正文零上下跳动。
		if shellR.W > 80 && shellR.W < shellBefore.W-30 {
			if y, ok := findMarkerTextY(h, marker); ok {
				if closeMidPrevY >= 0 && math.Abs(float64(y-closeMidPrevY)) > 2 {
					t.Fatalf("关闭中段第 %d 帧对话正文发生上下跳动：prevY=%.1f curY=%.1f shellW=%.1f", step, closeMidPrevY, y, shellR.W)
				}
				closeMidPrevY = y
			}
		}
	}
	// 落定后资源必须彻底释放（零泄漏）
	if _, ok := panelpreview.InspectTab(&h.app.panels.preview, tabID); ok {
		t.Fatalf("关闭动画落定后 closingGhost 预览资源未被释放（tabID=%d）", tabID)
	}

	// 2. 重新打开唯一标签页：精准 60fps 步进 50 帧，校验 Header 严格单调左移与 [↗□]/[⤢] 不被竖切。
	if outDir != "" {
		openFrames = append(openFrames, cloneRGBA(h.tester.Image()))
	}
	prevEnvX = envBtn.Bounds().X
	prevShellW = h.app.panelCtrl.PanelHandle().Bounds().W
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, mediaPath)
	openMidPrevY := float32(-1)
	maxBtnLabel := locales.PanelFullScreenLabel()
	popBtnLabel := locales.PanelPopoutLabel()
	for step := range 50 {
		for draining := true; draining; {
			select {
			case fn := <-h.updates:
				fn()
			default:
				draining = false
			}
		}
		h.tester.Frame()
		curImg := h.tester.Image()
		if outDir != "" && step < 44 {
			openFrames = append(openFrames, cloneRGBA(curImg))
		}
		shellR := h.app.panelCtrl.PanelHandle().Bounds()
		if curEnvR := envBtn.Bounds(); curEnvR.W > 0 {
			dx := curEnvR.X - prevEnvX
			dShell := math.Abs(float64(shellR.W - prevShellW))
			if dx > 0.6 {
				t.Fatalf("打开第 %d 帧（%dms）Header 按钮反向右跳：prevX=%.2f curX=%.2f dx=%.2f shellW=%.2f", step, (step+1)*16, prevEnvX, curEnvR.X, dx, shellR.W)
			}
			// 按钮位移不得超出面板自身该帧展开量（防首帧 -39pt 双重预留硬瞬移）。
			if float64(-dx) > dShell+2.0 {
				t.Fatalf("打开第 %d 帧（%dms）Header 按钮超额硬瞬移：prevX=%.2f curX=%.2f dx=%.2f dShell=%.2f shellW=%.2f", step, (step+1)*16, prevEnvX, curEnvR.X, dx, dShell, shellR.W)
			}
			prevEnvX = curEnvR.X
		}
		prevShellW = shellR.W
		// 只要 clip 宽度足以显影（shellW > 120），[↗□]/[⤢] 必须完整落在 panel-toggle 左侧且宽 >= 19。
		if shellR.W > 120 {
			for _, lbl := range []string{maxBtnLabel, popBtnLabel} {
				if br, ok := h.tester.Find(lbl); ok && br.W > 0 {
					if br.X+br.W > toggleRect.X+0.5 || br.W < 19 {
						t.Fatalf("打开第 %d 帧按钮「%s」被右缘裁切或侵入 panel-toggle：btn=%+v toggle=%+v shellW=%.1f", step, lbl, br, toggleRect, shellR.W)
					}
				}
			}
		}
		if shellR.W > 80 && shellR.W < shellBefore.W-30 {
			if y, ok := findMarkerTextY(h, marker); ok {
				if openMidPrevY >= 0 && math.Abs(float64(y-openMidPrevY)) > 2 {
					t.Fatalf("打开中段第 %d 帧对话正文发生上下跳动：prevY=%.1f curY=%.1f shellW=%.1f", step, openMidPrevY, y, shellR.W)
				}
				openMidPrevY = y
			}
		}
	}

	if outDir != "" {
		saveHeaderStrip(filepath.Join(outDir, "hdr_close_strip.png"), closeFrames, 600, 0, 1312, 40)
		saveHeaderStrip(filepath.Join(outDir, "hdr_open_strip.png"), openFrames, 600, 0, 1312, 40)
		for _, idx := range []int{0, 1, 2, 4, 6, 9, 13, 18, 24, 32, 42} {
			if idx < len(closeFrames) {
				if f, err := os.Create(filepath.Join(outDir, fmt.Sprintf("close_%02d.png", idx))); err == nil {
					_ = png.Encode(f, closeFrames[idx])
					_ = f.Close()
				}
			}
			if idx < len(openFrames) {
				if f, err := os.Create(filepath.Join(outDir, fmt.Sprintf("open_%02d.png", idx))); err == nil {
					_ = png.Encode(f, openFrames[idx])
					_ = f.Close()
				}
			}
		}
	}

	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("面板开合全程存在 Untracked：%v", u)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("面板开合全程存在 StaticEffects：%v", se)
	}
}

// display_mapping_test.go 以合成屏幕验证桌面坐标、局部DIP、像素选区与钉图范围的完整映射。
package screenhost

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"plume/internal/infra/platform/screencap"
	"plume/internal/plugin/runtime/capext"
	eng "plume/internal/ui/engines/annotate"
)

func TestDisplayMappingPreservesScreenOriginAndScale(t *testing.T) {
	origins := []image.Point{image.Pt(0, 0), image.Pt(-640, -80), image.Pt(640, 80), image.Pt(100, -480), image.Pt(-120, 480)}
	for _, origin := range origins {
		for _, scale := range []int{1, 2} {
			t.Run(fmt.Sprintf("origin-%d-%d-scale-%d", origin.X, origin.Y, scale), func(t *testing.T) {
				bounds := image.Rectangle{Min: origin, Max: origin.Add(image.Pt(640, 480))}
				img := image.NewNRGBA(image.Rect(0, 0, 640*scale, 480*scale))
				snapshot := origin.Add(image.Pt(320, 220))
				res := &screencap.CaptureResult{
					Image: img, Bounds: bounds, Scale: float64(scale), Cursor: snapshot, HasCursor: true,
					Windows: []screencap.WindowRect{{ID: 1, Bounds: image.Rectangle{Min: origin.Add(image.Pt(80, 60)), Max: origin.Add(image.Pt(400, 300))}}},
				}
				sess := &captureSession{res: res}
				seedInitialHover(sess, res, bounds)
				if !sess.hasHover || sess.hoverX != float32(320*scale) || sess.hoverY != float32(220*scale) {
					t.Fatalf("初始放大镜坐标错误：hover=%v,%v valid=%v", sess.hoverX, sess.hoverY, sess.hasHover)
				}
				sample := image.Pt(int(sess.hoverX), int(sess.hoverY))
				img.SetNRGBA(sample.X, sample.Y, color.NRGBA{R: 0x12, G: 0x34, B: 0x56, A: 255})
				if _, _, _, hex, ok := screencap.SampleColor(img, sample.X, sample.Y); !ok || hex != "#123456" {
					t.Fatalf("放大镜像素取色错误：%q %v", hex, ok)
				}
				picked, ok := pickWindowRectInImage(res, float32(200*scale), float32(150*scale))
				expected := image.Rect(80*scale, 60*scale, 400*scale, 300*scale)
				if !ok || picked != expected {
					t.Fatalf("单击选窗偏移：got=%v valid=%v want=%v", picked, ok, expected)
				}
				overlay := ui.Rect{W: 640, H: 480}
				selected := overlayRectToImg(ui.Rect{X: 120, Y: 100, W: 320, H: 240}, overlay, img.Bounds())
				sess.selection = selected
				logical := computeSelectionLogicalBounds(sess, 320*scale, 240*scale)
				want := mygo.Rectangle{X: origin.X + 120, Y: origin.Y + 100, Width: 320, Height: 240}
				if logical != want {
					t.Fatalf("导出或钉图桌面范围偏移：got=%+v want=%+v", logical, want)
				}
				raw, composed, err := exportSessionPNG(sess)
				if err != nil || len(raw) == 0 || composed.Bounds() != image.Rect(0, 0, 320*scale, 240*scale) {
					t.Fatalf("选区导出像素尺寸错误：image=%v err=%v", composed, err)
				}
				restored := imgRectToOverlay(selected, img.Bounds(), overlay)
				if restored != (ui.Rect{X: 120, Y: 100, W: 320, H: 240}) {
					t.Fatalf("标注开窗坐标错误：%+v", restored)
				}
			})
		}
	}
}

type fakeBoundsTrackWin struct {
	fakeWin
	mu          sync.Mutex
	opts        mygo.WindowOptions
	bounds      mygo.Rectangle
	setCalls    []mygo.Rectangle
	driftOnShow bool
	shownCh     chan struct{}
}

func (w *fakeBoundsTrackWin) Bounds() mygo.Rectangle {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bounds
}

func (w *fakeBoundsTrackWin) SetBounds(r mygo.Rectangle) {
	w.mu.Lock()
	w.bounds = r
	w.setCalls = append(w.setCalls, r)
	w.mu.Unlock()
}

func (w *fakeBoundsTrackWin) Show() {
	w.mu.Lock()
	if w.driftOnShow {
		w.bounds = mygo.Rectangle{X: 0, Y: 25, Width: w.bounds.Width, Height: w.bounds.Height}
		w.driftOnShow = false
	}
	ch := w.shownCh
	w.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func TestSecondaryDisplayWindowPlacementEdgePickAndAnnotateMapping(t *testing.T) {
	// 1. 负坐标副屏创建覆盖窗：显式 Position 禁用自动居中，且 Show 后漂移自动校偏回副屏原点。
	secondaryBounds := image.Rect(-1920, -180, 0, 900)
	img := image.NewNRGBA(image.Rect(0, 0, 1920*2, 1080*2))
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 30, B: 40, A: 255})
		}
	}
	img.SetNRGBA(img.Bounds().Max.X-1, img.Bounds().Max.Y-1, color.NRGBA{R: 0xAA, G: 0xBB, B: 0xCC, A: 255})

	winCh := make(chan *fakeBoundsTrackWin, 1)
	svc := New(Config{
		PermissionAllowedFn: func() bool { return true },
		ReduceMotion:        func() bool { return true },
		CaptureScreenFn: func(context.Context) (*screencap.CaptureResult, error) {
			return &screencap.CaptureResult{
				Image:     img,
				Bounds:    secondaryBounds,
				Scale:     2,
				Cursor:    image.Pt(-1, 899), // 副屏右下角最后一逻辑点
				HasCursor: true,
			}, nil
		},
		WindowFactory: func(opts mygo.WindowOptions) WindowHandle {
			w := &fakeBoundsTrackWin{opts: opts, driftOnShow: true, shownCh: make(chan struct{}, 1)}
			winCh <- w
			return w
		},
	})

	doneCh := make(chan capext.CaptureInteractiveResult, 1)
	go func() {
		res, _ := svc.CaptureInteractive(context.Background(), "com.plumeai.screenshot", capext.CaptureInteractiveRequest{})
		doneCh <- res
	}()
	win := <-winCh
	<-win.shownCh
	wantRect := mygo.Rectangle{X: -1920, Y: -180, Width: 1920, Height: 1080}
	if win.opts.Position == nil || *win.opts.Position != (mygo.Point{X: -1920, Y: -180}) {
		t.Fatalf("覆盖窗应显式设置副屏 Position，got=%+v", win.opts.Position)
	}
	if got := win.Bounds(); got != wantRect {
		t.Fatalf("Show 后漂移未校偏回副屏目标矩形：got=%+v want=%+v calls=%+v", got, wantRect, win.setCalls)
	}
	svc.closeCaptureWindow(captureOutcome{action: "cancel"})
	<-doneCh

	// 2. Retina 2x 下窗口右下角最后 1 物理像素仍准确命中窗口，跨屏窗口裁剪在当前副屏内。
	res := &screencap.CaptureResult{
		Image:  img,
		Bounds: secondaryBounds,
		Scale:  2,
		Windows: []screencap.WindowRect{
			// 跨副屏左缘的窗口：全局 [-2100, -100) × [-120, 400)，在副屏 [-1920, 0) 内可见 [0, 1820) × [60, 580)
			{ID: 10, Bounds: image.Rect(-2100, -120, -100, 400)},
		},
	}
	// 窗口逻辑右底边 (-101, 399) 对应副屏像素最后一个点 ((1819*2+1)=3639, (579*2+1)=1159)
	picked, ok := pickWindowRectInImage(res, 3639, 1159)
	wantPicked := image.Rect(0, 120, 3640, 1160)
	if !ok || picked != wantPicked {
		t.Fatalf("Retina 2x 跨屏窗口右底边缘像素命中偏移：got=%v ok=%v want=%v", picked, ok, wantPicked)
	}

	// 3. 边缘像素夹紧确保最右下角放大镜取色不丢失。
	hx, hy := clampImagePoint(float64(img.Bounds().Max.X), float64(img.Bounds().Max.Y), img.Bounds())
	if _, _, _, hex, ok := screencap.SampleColor(img, int(hx), int(hy)); !ok || hex != "#AABBCC" {
		t.Fatalf("副屏最右下边缘取色失效：hx=%v hy=%v hex=%q ok=%v", hx, hy, hex, ok)
	}

	// 4. 原地标注阶段：副屏选区绘制红色矩形后，导出的 PNG 在选区相对像素位置精准落墨零偏移。
	sess := &captureSession{
		res:       res,
		selection: image.Rect(200, 100, 600, 400),
	}
	enterAnnotatePhase(sess)
	sess.doc.Items = append(sess.doc.Items, eng.Item{
		ID:          1,
		Kind:        eng.ToolRect,
		Color:       color.NRGBA{R: 255, A: 255},
		StrokeWidth: 4,
		Start:       eng.Point{X: 250, Y: 150},
		End:         eng.Point{X: 350, Y: 230},
	})
	raw, composed, err := exportSessionPNG(sess)
	if err != nil || len(raw) == 0 || composed == nil {
		t.Fatalf("副屏选区标注导出失败: err=%v", err)
	}
	if composed.Bounds() != image.Rect(0, 0, 400, 300) {
		t.Fatalf("导出尺寸错误: got=%v want=(0,0)-(400,300)", composed.Bounds())
	}
	// 矩形顶边在全局图像 (300, 150)，裁剪后应在选区局部 (100, 50) 被染红。
	px := composed.NRGBAAt(100, 50)
	if px.R < 200 || px.G > 60 || px.B > 60 {
		t.Fatalf("副屏标注矩形导出坐标偏移：local(100,50) pixel=%+v 预期红色", px)
	}
}

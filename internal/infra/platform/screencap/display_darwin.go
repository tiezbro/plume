//go:build darwin && !ios

// display_darwin.go 根据只读指针位置选择 macOS 活跃显示器，并统一 AppKit 与 CoreGraphics 的坐标方向。
package screencap

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type darwinDisplay struct {
	index  int
	bounds image.Rectangle
	cursor image.Point
}

var (
	macAppKitMouseOnce sync.Once
	macAppKitMouseErr  error
	clsNSEvent         objc.Class
	selMouseLocation   objc.SEL
)

func initMacAppKitMouse() error {
	macAppKitMouseOnce.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			macAppKitMouseErr = err
			return
		}
		clsNSEvent = objc.GetClass("NSEvent")
		if clsNSEvent == 0 {
			macAppKitMouseErr = errors.New("NSEvent class unavailable")
			return
		}
		selMouseLocation = objc.RegisterName("mouseLocation")
	})
	return macAppKitMouseErr
}

func pointerDarwinDisplay() (darwinDisplay, error) {
	if !initMacCoreGraphics() {
		return darwinDisplay{}, errors.New("CoreGraphics unavailable")
	}
	if err := initMacAppKitMouse(); err != nil {
		return darwinDisplay{}, err
	}
	var count uint32
	if code := fnCGGetActiveDisplayList(0, nil, &count); code != 0 || count == 0 {
		return darwinDisplay{}, fmt.Errorf("enumerate displays failed: %d", code)
	}
	ids := make([]uint32, count)
	if code := fnCGGetActiveDisplayList(count, &ids[0], &count); code != 0 || count == 0 {
		return darwinDisplay{}, fmt.Errorf("enumerate displays failed: %d", code)
	}
	displays := make([]darwinDisplay, 0, count)
	for i, id := range ids[:count] {
		rect := fnCGDisplayBounds(id)
		bounds := image.Rect(
			int(math.Round(rect.Origin.X)), int(math.Round(rect.Origin.Y)),
			int(math.Round(rect.Origin.X+rect.Size.Width)), int(math.Round(rect.Origin.Y+rect.Size.Height)),
		)
		if bounds.Empty() {
			continue
		}
		displays = append(displays, darwinDisplay{index: i + 1, bounds: bounds})
	}
	if len(displays) == 0 {
		return darwinDisplay{}, errors.New("no active display with non-empty bounds")
	}
	// NSEvent 仅查询位置，不创建或注入输入事件。AppKit 以主屏左下为原点，CoreGraphics 以主屏左上为原点。
	point := objc.Send[cgPoint](objc.ID(clsNSEvent), selMouseLocation)
	primary := fnCGDisplayBounds(fnCGMainDisplayID())
	primaryHeight := primary.Size.Height
	if primaryHeight <= 0 {
		primaryHeight = float64(displays[0].bounds.Dy())
	}
	return resolveDarwinDisplayAt(displays, point, primaryHeight)
}

func appKitMouseToCGPoint(point cgPoint, primaryHeight float64) image.Point {
	return image.Pt(int(math.Floor(point.X)), int(math.Floor(primaryHeight-point.Y)))
}

func resolveDarwinDisplayAt(displays []darwinDisplay, mouse cgPoint, primaryHeight float64) (darwinDisplay, error) {
	pointer := appKitMouseToCGPoint(mouse, primaryHeight)
	display, err := selectDarwinDisplay(displays, pointer)
	if err != nil {
		return darwinDisplay{}, err
	}
	display.cursor = clampPointToBounds(pointer, display.bounds)
	return display, nil
}

func selectDarwinDisplay(displays []darwinDisplay, pointer image.Point) (darwinDisplay, error) {
	for _, display := range displays {
		if !display.bounds.Empty() && pointer.In(display.bounds) {
			return display, nil
		}
	}
	// 因为 AppKit mouseLocation 在指针紧贴屏幕底边（Y == primaryHeight - Max.Y）或右边时，
	// 翻转到 CoreGraphics 坐标后会精确落到开区间上界 Max.X/Max.Y，所以第二轮按闭边界回落，
	// 既保留第一轮对相邻屏接缝的无歧义归属，也避免贴边截屏误报越界。
	for _, display := range displays {
		b := display.bounds
		if b.Empty() {
			continue
		}
		if pointer.X >= b.Min.X && pointer.X <= b.Max.X && pointer.Y >= b.Min.Y && pointer.Y <= b.Max.Y {
			return display, nil
		}
	}
	return darwinDisplay{}, fmt.Errorf("pointer is outside active display bounds: %v", pointer)
}

func clampPointToBounds(pt image.Point, bounds image.Rectangle) image.Point {
	if bounds.Empty() {
		return pt
	}
	x := min(bounds.Max.X-1, max(bounds.Min.X, pt.X))
	y := min(bounds.Max.Y-1, max(bounds.Min.Y, pt.Y))
	return image.Pt(x, y)
}

// captureResult 将已选屏幕的逻辑几何与像素采集结果组合成统一返回值。
func (display darwinDisplay) captureResult(img *image.NRGBA, windows []WindowRect) *CaptureResult {
	result := buildDarwinCaptureResult(img, windows, display.bounds)
	// 初始放大镜必须使用选定显示器时的指针快照，避免采集期间移动后落到另一块屏幕。
	result.Cursor = display.cursor
	result.HasCursor = true
	return result
}

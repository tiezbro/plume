// welcome_logo.go 从内嵌 Plume 双瓣羽毛品牌 Logo 生成明/暗双主题极简柔灰垂直渐变位图并按 DarkMix 平滑渲染。
package running

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/assets"
	"plume/internal/ui/tokens/theme"
)

var (
	welcomeLogoOnce  sync.Once
	welcomeLogoLight *ui.Bitmap
	welcomeLogoDark  *ui.Bitmap
)

func welcomeLogoBitmaps() (light, dark *ui.Bitmap) {
	welcomeLogoOnce.Do(func() {
		src, err := png.Decode(bytes.NewReader(assets.BrandLogoPNG()))
		if err != nil {
			return
		}
		welcomeLogoLight = decodeTintedLogo(src, false)
		welcomeLogoDark = decodeTintedLogo(src, true)
	})
	return welcomeLogoLight, welcomeLogoDark
}

// decodeTintedLogo 保留 Plume 双瓣羽毛抗锯齿轮廓与双瓣明暗层次，渲染为顶部柔和清晰、底部轻盈渐隐的哑光灰阶渐变。
func decodeTintedLogo(src image.Image, dark bool) *ui.Bitmap {
	b := src.Bounds()
	minY, maxY := b.Max.Y, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := src.At(x, y).RGBA()
			if a > 0x0400 {
				minY = min(minY, y)
				maxY = max(maxY, y)
			}
		}
	}
	if minY >= maxY {
		minY, maxY = b.Min.Y, b.Max.Y-1
	}
	spanY := float64(max(1, maxY-minY))

	// 顶部清晰柔灰、底部轻盈渐隐，复刻极简高阶工作台欢迎页的哑光压印质感。
	topR, topG, topB := 172.0, 176.0, 184.0
	botR, botG, botB := 228.0, 231.0, 236.0
	alphaTop, alphaBot, lumaWeight := 0.94, 0.38, 20.0
	if dark {
		topR, topG, topB = 176.0, 182.0, 194.0
		botR, botG, botB = 92.0, 98.0, 108.0
		alphaTop, alphaBot, lumaWeight = 0.94, 0.40, 20.0
	}

	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := math.Min(1, math.Max(0, float64(y-minY)/spanY))
		gradT := math.Pow(ty, 1.05)
		baseR := topR + (botR-topR)*gradT
		baseG := topG + (botG-topG)*gradT
		baseB := topB + (botB-topB)*gradT
		alphaMul := alphaTop + (alphaBot-alphaTop)*math.Pow(ty, 1.2)

		for x := b.Min.X; x < b.Max.X; x++ {
			r16, g16, b16, a16 := src.At(x, y).RGBA()
			if a16 == 0 {
				continue
			}
			// 还原非预乘亮度，保留双瓣羽毛上下片之间细微的立体层次。
			fa := float64(a16)
			luma := 0.299*(float64(r16)/fa) + 0.587*(float64(g16)/fa) + 0.114*(float64(b16)/fa)
			shade := (luma - 0.55) * lumaWeight
			outA := clampByte((fa / 65535.0) * alphaMul * 255.0)
			if outA == 0 {
				continue
			}
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBA{
				R: clampByte(baseR + shade),
				G: clampByte(baseG + shade),
				B: clampByte(baseB + shade),
				A: outA,
			})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil
	}
	bmp, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil {
		return nil
	}
	return bmp
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func buildWelcomeBrandMark(pal ui.Reader[theme.Palette], cp *state.ChatPane, size func() s.Length) {
	lightBmp, darkBmp := welcomeLogoBitmaps()
	ui.Box().Key(paneScopedKey(cp, "welcome-brand-logo")).Style(
		s.Width(size), s.Height(size), s.NoShrink(true),
	).Label("Plume Logo").Children(func() {
		if lightBmp != nil {
			ui.Image(lightBmp).Fit(ui.Contain).Key(paneScopedKey(cp, "welcome-logo-light")).Style(
				s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
				ui.LiveOpacity(func() float32 { return 1 - pal.Get().DarkMix }),
			)
		}
		if darkBmp != nil {
			ui.Image(darkBmp).Fit(ui.Contain).Key(paneScopedKey(cp, "welcome-logo-dark")).Style(
				s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
				ui.LiveOpacity(func() float32 { return pal.Get().DarkMix }),
			)
		}
	})
}

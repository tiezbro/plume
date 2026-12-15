// startpage_bg.go 提供内置浏览器起始页的纯 Go Apple Safari 风格丝绸分层流光波浪渲染引擎
// 与可分离滑动窗口盒式虚化管线，零 GUI 依赖，明暗双主题均呈现高明度清透丝滑层次。
package browser

import (
	"image"
	"math"

	"golang.org/x/image/draw"
)

type silkRGB struct {
	r, g, b float64
}

func rgbHex(r, g, b uint8) silkRGB {
	return silkRGB{r: float64(r), g: float64(g), b: float64(b)}
}

func lerpSilk(a, b silkRGB, t float64) silkRGB {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return silkRGB{
		r: a.r + (b.r-a.r)*t,
		g: a.g + (b.g-a.g)*t,
		b: a.b + (b.b-a.b)*t,
	}
}

type silkWaveBand struct {
	topCol   silkRGB // 波脊上缘色
	midCol   silkRGB // 中腹丝绸过渡色
	botCol   silkRGB // 下沿融合色
	sheen    float64 // 脊线下方绢纱反光强度（0..0.14）
	bandH    float64 // 纵向渐变参考带高
	feather  float64 // 脊线抗锯齿柔边宽度（归一化 v）
	edgeFunc func(u float64) float64
}

type silkThemePalette struct {
	baseLeft  silkRGB
	baseRight silkRGB
	sheenCol  silkRGB
	bands     []silkWaveBand
}

// BakeStartPageSilkWallpaper 渲染高清 Apple Safari 风格 6 层丝绸分层流光波浪壁纸：
// 默认采用 760×480 画布（预览缩略图可传 180×112），每层均以清脆柔滑的 smoothstep 弧脊与纵渐变叠绘，
// 仅在用户显式开启虚化时附加分级可分离盒式虚化，彻底杜绝发灰泥糊。
func BakeStartPageSilkWallpaper(preset string, dark, blur bool, level int, width, height int) *image.NRGBA {
	if width <= 0 {
		width = 760
	}
	if height <= 0 {
		height = 480
	}
	pal := buildSilkThemePalette(preset, dark)
	out := image.NewNRGBA(image.Rect(0, 0, width, height))

	// 预先计算每列 u 上所有波浪层的边界 y，将 sin/cos 开销从 O(W*H) 降至 O(W)，单帧烘焙 < 8ms。
	nb := len(pal.bands)
	edges := make([]float64, nb*width)
	for i, band := range pal.bands {
		off := i * width
		for x := range width {
			u := float64(x) / float64(max(1, width-1))
			edges[off+x] = band.edgeFunc(u)
		}
	}

	invH := 1.0 / float64(max(1, height-1))
	invW := 1.0 / float64(max(1, width-1))
	for y := range height {
		v := float64(y) * invH
		rowOff := y * out.Stride
		for x := range width {
			u := float64(x) * invW
			col := lerpSilk(pal.baseLeft, pal.baseRight, u)
			for i, band := range pal.bands {
				ey := edges[i*width+x]
				f := band.feather
				if v < ey-f {
					continue
				}
				alpha := 1.0
				if v < ey+f {
					t := (v - (ey - f)) / (2 * f)
					alpha = t * t * (3 - 2*t)
				}
				depth := (v - ey) / band.bandH
				if depth < 0 {
					depth = 0
				}
				var layerCol silkRGB
				if depth < 0.45 {
					layerCol = lerpSilk(band.topCol, band.midCol, depth/0.45)
				} else {
					layerCol = lerpSilk(band.midCol, band.botCol, min(1.0, (depth-0.45)/0.55))
				}
				// 在弧脊下方极窄带叠加丝绸光泽，还原苹果云缎立体纵深感。
				if band.sheen > 0 && v >= ey && v < ey+0.055 {
					st := 1.0 - (v-ey)/0.055
					layerCol = lerpSilk(layerCol, pal.sheenCol, st*st*band.sheen)
				}
				col = lerpSilk(col, layerCol, alpha)
			}
			pixOff := rowOff + x*4
			out.Pix[pixOff] = clampBGByte(col.r)
			out.Pix[pixOff+1] = clampBGByte(col.g)
			out.Pix[pixOff+2] = clampBGByte(col.b)
			out.Pix[pixOff+3] = 255
		}
	}

	if blur {
		rad := max(2, width/110)
		switch level {
		case StartPageBlurLevelLight:
			rad = max(2, width/210)
		case StartPageBlurLevelHeavy:
			rad = max(4, width/55)
		}
		return BoxBlurNRGBA(out, rad, 2)
	}
	return out
}

// buildSilkThemePalette 按 4 款苹果风预设与明暗主题构建 6 层丝绸波浪几何与色彩配方。
// 曲线几何直接复刻 Apple Safari 标志性分层丝绸流线：左上穹顶、右上主峰、中段亮带、右斜升绸带、
// 左下→右下主浪脊、右下反斜交叠折带与右下角冷色前景收尾小浪。
func buildSilkThemePalette(preset string, dark bool) silkThemePalette {
	e1 := func(u float64) float64 {
		// 左上远景圆穹顶
		return 0.145 - 0.125*math.Exp(-math.Pow((u-0.19)/0.21, 2)) + 0.045*u
	}
	e2 := func(u float64) float64 {
		// 右上主大波峰（向左右舒缓垂落）
		return 0.21 - 0.155*math.Exp(-math.Pow((u-0.76)/0.28, 2)) + 0.028*math.Sin(u*math.Pi*1.4)
	}
	e3 := func(u float64) float64 {
		// 横贯中上亮光柔带
		return 0.225 + 0.085*math.Sin(u*math.Pi*1.12-0.25) - 0.03*math.Cos(u*math.Pi*2.1)
	}
	e4 := func(u float64) float64 {
		// 右中段自左下向右上斜升绸带
		return 0.445 - 0.165*u - 0.032*math.Sin(u*math.Pi*1.65+0.4)
	}
	e5 := func(u float64) float64 {
		// 中下视觉主大浪（左圆润高波峰 → 向右下方倾泻）
		return 0.56 + 0.175*u - 0.155*math.Exp(-math.Pow((u-0.29)/0.24, 2)) + 0.028*math.Sin(u*math.Pi*2.2)
	}
	e6 := func(u float64) float64 {
		// 右下半交叠反斜升丝带
		return 0.87 - 0.305*math.Pow(max(0, u-0.12), 1.15) - 0.022*math.Sin(u*math.Pi*2.5)
	}
	e7 := func(u float64) float64 {
		// 右下角冰冷点睛小浪收尾
		return 1.07 - 0.135*math.Pow(max(0, u-0.45)/0.55, 1.35)
	}

	const fSoft, fCrisp = 0.0085, 0.0042
	if dark {
		return buildDarkSilkPalette(preset, e1, e2, e3, e4, e5, e6, e7, fSoft, fCrisp)
	}
	switch preset {
	case StartPageBgPresetAurora: // 晴空冰蓝柔波
		return silkThemePalette{
			baseLeft:  rgbHex(240, 247, 253),
			baseRight: rgbHex(236, 245, 254),
			sheenCol:  rgbHex(255, 255, 255),
			bands: []silkWaveBand{
				{rgbHex(222, 239, 254), rgbHex(226, 241, 253), rgbHex(234, 245, 254), 0.06, 0.25, fSoft, e1},
				{rgbHex(188, 224, 255), rgbHex(205, 232, 255), rgbHex(226, 242, 255), 0.09, 0.30, fCrisp, e2},
				{rgbHex(212, 236, 254), rgbHex(219, 240, 254), rgbHex(228, 244, 254), 0.05, 0.32, fSoft, e3},
				{rgbHex(196, 224, 252), rgbHex(206, 231, 252), rgbHex(218, 238, 253), 0.08, 0.34, fCrisp, e4},
				{rgbHex(170, 212, 250), rgbHex(184, 220, 252), rgbHex(204, 232, 252), 0.11, 0.44, fCrisp, e5},
				{rgbHex(184, 214, 250), rgbHex(196, 224, 252), rgbHex(212, 235, 252), 0.08, 0.36, fCrisp, e6},
				{rgbHex(162, 200, 248), rgbHex(154, 194, 246), rgbHex(148, 190, 245), 0.10, 0.16, fCrisp, e7},
			},
		}
	case StartPageBgPresetDawn: // 暖桃霞光柔波
		return silkThemePalette{
			baseLeft:  rgbHex(253, 244, 238),
			baseRight: rgbHex(252, 242, 236),
			sheenCol:  rgbHex(255, 252, 248),
			bands: []silkWaveBand{
				{rgbHex(254, 230, 218), rgbHex(252, 234, 223), rgbHex(252, 240, 232), 0.06, 0.25, fSoft, e1},
				{rgbHex(255, 206, 186), rgbHex(255, 218, 202), rgbHex(252, 232, 222), 0.09, 0.30, fCrisp, e2},
				{rgbHex(253, 222, 208), rgbHex(252, 228, 216), rgbHex(252, 234, 224), 0.05, 0.32, fSoft, e3},
				{rgbHex(248, 208, 206), rgbHex(252, 216, 208), rgbHex(254, 226, 212), 0.08, 0.34, fCrisp, e4},
				{rgbHex(246, 192, 188), rgbHex(250, 202, 192), rgbHex(254, 218, 198), 0.11, 0.44, fCrisp, e5},
				{rgbHex(249, 200, 194), rgbHex(252, 210, 196), rgbHex(254, 222, 202), 0.08, 0.36, fCrisp, e6},
				{rgbHex(238, 184, 192), rgbHex(232, 178, 188), rgbHex(228, 174, 186), 0.09, 0.16, fCrisp, e7},
			},
		}
	case StartPageBgPresetForest: // 薄荷晨露柔波
		return silkThemePalette{
			baseLeft:  rgbHex(240, 250, 246),
			baseRight: rgbHex(237, 248, 246),
			sheenCol:  rgbHex(255, 255, 255),
			bands: []silkWaveBand{
				{rgbHex(220, 244, 235), rgbHex(226, 246, 238), rgbHex(234, 249, 243), 0.06, 0.25, fSoft, e1},
				{rgbHex(184, 235, 218), rgbHex(202, 240, 228), rgbHex(222, 246, 238), 0.09, 0.30, fCrisp, e2},
				{rgbHex(210, 242, 232), rgbHex(218, 244, 236), rgbHex(228, 248, 242), 0.05, 0.32, fSoft, e3},
				{rgbHex(190, 234, 228), rgbHex(202, 238, 234), rgbHex(218, 244, 238), 0.08, 0.34, fCrisp, e4},
				{rgbHex(166, 224, 216), rgbHex(182, 230, 224), rgbHex(204, 238, 232), 0.11, 0.44, fCrisp, e5},
				{rgbHex(180, 228, 222), rgbHex(194, 234, 228), rgbHex(212, 242, 236), 0.08, 0.36, fCrisp, e6},
				{rgbHex(156, 214, 218), rgbHex(148, 208, 214), rgbHex(142, 204, 212), 0.09, 0.16, fCrisp, e7},
			},
		}
	default: // 云缎（默认：1:1 复刻 Apple Safari 经典粉紫云缎波浪！）
		return silkThemePalette{
			baseLeft:  rgbHex(245, 236, 235), // #F5ECEB
			baseRight: rgbHex(244, 234, 233), // #F4EAE9
			sheenCol:  rgbHex(255, 250, 252),
			bands: []silkWaveBand{
				{rgbHex(250, 223, 228), rgbHex(248, 221, 226), rgbHex(246, 224, 228), 0.05, 0.24, fSoft, e1},
				{rgbHex(255, 188, 205), rgbHex(254, 200, 213), rgbHex(249, 218, 224), 0.08, 0.28, fCrisp, e2},
				{rgbHex(251, 208, 217), rgbHex(249, 212, 220), rgbHex(248, 216, 223), 0.05, 0.30, fSoft, e3},
				{rgbHex(233, 197, 225), rgbHex(242, 198, 221), rgbHex(252, 202, 214), 0.08, 0.34, fCrisp, e4},
				{rgbHex(206, 188, 236), rgbHex(222, 186, 222), rgbHex(249, 184, 208), 0.10, 0.44, fCrisp, e5},
				{rgbHex(221, 185, 221), rgbHex(238, 185, 215), rgbHex(250, 184, 206), 0.08, 0.36, fCrisp, e6},
				{rgbHex(197, 190, 241), rgbHex(185, 181, 232), rgbHex(183, 178, 234), 0.09, 0.16, fCrisp, e7},
			},
		}
	}
}

func buildDarkSilkPalette(
	preset string,
	e1, e2, e3, e4, e5, e6, e7 func(float64) float64,
	fSoft, fCrisp float64,
) silkThemePalette {
	switch preset {
	case StartPageBgPresetAurora: // 极夜深海蓝绸
		return silkThemePalette{
			baseLeft:  rgbHex(18, 22, 34),
			baseRight: rgbHex(20, 25, 40),
			sheenCol:  rgbHex(130, 178, 248),
			bands: []silkWaveBand{
				{rgbHex(24, 32, 50), rgbHex(22, 29, 46), rgbHex(20, 26, 42), 0.06, 0.25, fSoft, e1},
				{rgbHex(30, 46, 74), rgbHex(26, 38, 62), rgbHex(22, 32, 52), 0.09, 0.30, fCrisp, e2},
				{rgbHex(24, 36, 58), rgbHex(22, 32, 52), rgbHex(20, 29, 46), 0.05, 0.32, fSoft, e3},
				{rgbHex(34, 52, 84), rgbHex(28, 44, 72), rgbHex(24, 36, 60), 0.09, 0.34, fCrisp, e4},
				{rgbHex(40, 62, 102), rgbHex(32, 50, 84), rgbHex(24, 38, 64), 0.12, 0.44, fCrisp, e5},
				{rgbHex(34, 54, 88), rgbHex(28, 44, 74), rgbHex(22, 36, 60), 0.09, 0.36, fCrisp, e6},
				{rgbHex(48, 72, 118), rgbHex(38, 58, 98), rgbHex(32, 48, 84), 0.11, 0.16, fCrisp, e7},
			},
		}
	case StartPageBgPresetDawn: // 暮霞暖紫丝绒
		return silkThemePalette{
			baseLeft:  rgbHex(28, 21, 26),
			baseRight: rgbHex(32, 23, 28),
			sheenCol:  rgbHex(236, 174, 162),
			bands: []silkWaveBand{
				{rgbHex(40, 28, 34), rgbHex(36, 26, 32), rgbHex(32, 24, 29), 0.06, 0.25, fSoft, e1},
				{rgbHex(62, 36, 44), rgbHex(50, 31, 38), rgbHex(40, 27, 33), 0.09, 0.30, fCrisp, e2},
				{rgbHex(46, 32, 38), rgbHex(42, 29, 35), rgbHex(36, 26, 32), 0.05, 0.32, fSoft, e3},
				{rgbHex(64, 40, 48), rgbHex(54, 35, 42), rgbHex(44, 30, 36), 0.09, 0.34, fCrisp, e4},
				{rgbHex(76, 46, 54), rgbHex(62, 39, 46), rgbHex(48, 32, 38), 0.11, 0.44, fCrisp, e5},
				{rgbHex(66, 42, 50), rgbHex(54, 36, 42), rgbHex(44, 30, 36), 0.08, 0.36, fCrisp, e6},
				{rgbHex(82, 52, 62), rgbHex(68, 44, 54), rgbHex(58, 38, 48), 0.10, 0.16, fCrisp, e7},
			},
		}
	case StartPageBgPresetForest: // 幽林翠青丝绒
		return silkThemePalette{
			baseLeft:  rgbHex(18, 28, 27),
			baseRight: rgbHex(19, 31, 30),
			sheenCol:  rgbHex(126, 218, 198),
			bands: []silkWaveBand{
				{rgbHex(24, 40, 38), rgbHex(22, 36, 35), rgbHex(20, 32, 31), 0.06, 0.25, fSoft, e1},
				{rgbHex(28, 56, 52), rgbHex(24, 46, 44), rgbHex(22, 38, 36), 0.09, 0.30, fCrisp, e2},
				{rgbHex(24, 44, 42), rgbHex(22, 38, 37), rgbHex(20, 34, 33), 0.05, 0.32, fSoft, e3},
				{rgbHex(30, 58, 56), rgbHex(26, 48, 46), rgbHex(22, 40, 39), 0.09, 0.34, fCrisp, e4},
				{rgbHex(34, 68, 64), rgbHex(28, 56, 54), rgbHex(22, 44, 42), 0.11, 0.44, fCrisp, e5},
				{rgbHex(30, 60, 58), rgbHex(26, 50, 48), rgbHex(22, 40, 40), 0.08, 0.36, fCrisp, e6},
				{rgbHex(38, 76, 74), rgbHex(32, 64, 62), rgbHex(28, 56, 54), 0.10, 0.16, fCrisp, e7},
			},
		}
	default: // 深邃云缎粉紫夜绸
		return silkThemePalette{
			baseLeft:  rgbHex(23, 21, 34),
			baseRight: rgbHex(26, 23, 38),
			sheenCol:  rgbHex(206, 178, 242),
			bands: []silkWaveBand{
				{rgbHex(36, 29, 48), rgbHex(32, 26, 44), rgbHex(28, 24, 40), 0.06, 0.25, fSoft, e1},
				{rgbHex(58, 36, 58), rgbHex(46, 32, 52), rgbHex(36, 28, 46), 0.09, 0.30, fCrisp, e2},
				{rgbHex(42, 32, 54), rgbHex(38, 30, 50), rgbHex(32, 27, 45), 0.05, 0.32, fSoft, e3},
				{rgbHex(54, 40, 74), rgbHex(48, 36, 64), rgbHex(42, 32, 54), 0.09, 0.34, fCrisp, e4},
				{rgbHex(58, 48, 92), rgbHex(54, 40, 76), rgbHex(52, 34, 62), 0.12, 0.44, fCrisp, e5},
				{rgbHex(62, 44, 78), rgbHex(56, 38, 68), rgbHex(50, 34, 58), 0.09, 0.36, fCrisp, e6},
				{rgbHex(60, 56, 104), rgbHex(52, 48, 92), rgbHex(46, 44, 84), 0.11, 0.16, fCrisp, e7},
			},
		}
	}
}

// BakeStartPageCustomBackground 对用户上传的自定义背景图做长边归一化与分级盒式虚化烘焙。
func BakeStartPageCustomBackground(src image.Image, blur bool, level int) *image.NRGBA {
	if src == nil {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	if !blur {
		return ScaleStartPageNRGBA(src, 1440)
	}
	radius := 8
	switch level {
	case StartPageBlurLevelLight:
		radius = 4
	case StartPageBlurLevelHeavy:
		radius = 16
	}
	norm := ScaleStartPageNRGBA(src, 720)
	return BoxBlurNRGBA(norm, radius, 2)
}

// ScaleStartPageNRGBA 将任意图像按长边上限等比双线性缩放到 NRGBA 画布。
func ScaleStartPageNRGBA(src image.Image, maxSide int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	dw, dh := w, h
	if maxSide > 0 && (w > maxSide || h > maxSide) {
		if w >= h {
			dw = maxSide
			dh = max(1, h*maxSide/w)
		} else {
			dh = maxSide
			dw = max(1, w*maxSide/h)
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	draw.BiLinear.Scale(out, out.Bounds(), src, b, draw.Src, nil)
	return out
}

// BoxBlurNRGBA 以 O(W*H) 可分离滑动窗口对 NRGBA 画布执行多遍柔和均值虚化。
func BoxBlurNRGBA(src *image.NRGBA, radius, passes int) *image.NRGBA {
	if src == nil || radius <= 0 || passes <= 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	cur := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(cur.Pix, src.Pix)
	tmp := image.NewNRGBA(image.Rect(0, 0, w, h))
	div := 2*radius + 1

	for range passes {
		for y := range h {
			var sr, sg, sb int
			row := y * cur.Stride
			for dx := -radius; dx <= radius; dx++ {
				cx := min(max(dx, 0), w-1)
				off := row + cx*4
				sr += int(cur.Pix[off])
				sg += int(cur.Pix[off+1])
				sb += int(cur.Pix[off+2])
			}
			for x := range w {
				dstOff := y*tmp.Stride + x*4
				tmp.Pix[dstOff] = uint8(sr / div)
				tmp.Pix[dstOff+1] = uint8(sg / div)
				tmp.Pix[dstOff+2] = uint8(sb / div)
				tmp.Pix[dstOff+3] = 255
				outX := max(x-radius, 0)
				inX := min(x+radius+1, w-1)
				oOff := row + outX*4
				iOff := row + inX*4
				sr += int(cur.Pix[iOff]) - int(cur.Pix[oOff])
				sg += int(cur.Pix[iOff+1]) - int(cur.Pix[oOff+1])
				sb += int(cur.Pix[iOff+2]) - int(cur.Pix[oOff+2])
			}
		}
		for x := range w {
			var sr, sg, sb int
			for dy := -radius; dy <= radius; dy++ {
				cy := min(max(dy, 0), h-1)
				off := cy*tmp.Stride + x*4
				sr += int(tmp.Pix[off])
				sg += int(tmp.Pix[off+1])
				sb += int(tmp.Pix[off+2])
			}
			for y := range h {
				dstOff := y*cur.Stride + x*4
				cur.Pix[dstOff] = uint8(sr / div)
				cur.Pix[dstOff+1] = uint8(sg / div)
				cur.Pix[dstOff+2] = uint8(sb / div)
				cur.Pix[dstOff+3] = 255
				outY := max(y-radius, 0)
				inY := min(y+radius+1, h-1)
				oOff := outY*tmp.Stride + x*4
				iOff := inY*tmp.Stride + x*4
				sr += int(tmp.Pix[iOff]) - int(tmp.Pix[oOff])
				sg += int(tmp.Pix[iOff+1]) - int(tmp.Pix[oOff+1])
				sb += int(tmp.Pix[iOff+2]) - int(tmp.Pix[oOff+2])
			}
		}
	}
	return cur
}

func clampBGByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}

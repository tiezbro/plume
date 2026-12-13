// surface.go 提供基于 primitive.ClickableBox 的轻量语义预设薄入口（RowSurface / CardSurface）。
// 直接复用 primitive.ClickableBoxSpec 与 primitive.BoxTone，零字段拷贝、零裸 ui.ButtonBase 调用，
// 统一高频列表行与业务卡片的默认圆角、对齐与防抖按压策略，并返回底层 ui.Element 支持链式绑定 .OnPointer 等底层事件。
package action

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
)

// RowSurface 渲染高频可点击列表行、菜单项、侧栏行与折叠标题，底层直接委托 primitive.ClickableBox。
// 默认补齐 RadiusSM 圆角、Width <= 0 时的 FillWidth 撑满、居中纵对齐与零按压缩放防抖（PressScale=0）；
// 返回底层 ui.Element 以便调用方继续链式挂载 .OnPointer / .OnPress / .OnFocus / .OnShortcut。
// 若需零圆角、横向同行 s.Grow(1) 伸缩或自适应紧凑宽度，可直接调用 primitive.ClickableBox。
func RowSurface(spec primitive.ClickableBoxSpec) ui.Element {
	if spec.Radius == primitive.RadiusNone && spec.CustomRadius <= 0 {
		spec.Radius = primitive.RadiusSM
	}
	if !spec.FillWidth && spec.Width <= 0 {
		spec.FillWidth = true
	}
	if spec.Align == 0 {
		spec.Align = s.Center
	}
	// 列表行与浮层锚点行禁止按压缩放，避免点击或弹出菜单时产生行高抖动。
	spec.PressScale = 0
	return primitive.ClickableBox(spec)
}

// CardSurface 渲染高频可点击业务卡片容器，底层直接委托 primitive.ClickableBox。
// 默认补齐 ToneCard 外观（当 Tone 为零值 ToneGhost 时）、RadiusCard 圆角、s.Stretch 纵对齐与零按压缩放防抖（PressScale=0），
// 保持不强制 FillWidth 以同时适配纵向堆叠（显式 FillWidth: true）与横向网格（ExtraStyle 传入 s.Grow(1)）。
// 返回底层 ui.Element 以便调用方继续链式挂载 .OnPointer 等底层交互事件；若需透明底卡片可直接调用 primitive.ClickableBox。
func CardSurface(spec primitive.ClickableBoxSpec) ui.Element {
	if spec.Tone == primitive.ToneGhost {
		spec.Tone = primitive.ToneCard
	}
	if spec.Radius == primitive.RadiusNone && spec.CustomRadius <= 0 {
		spec.Radius = primitive.RadiusCard
	}
	if spec.Align == 0 {
		spec.Align = s.Stretch
	}
	// 遵循 Satin 扁平原则：业务卡片静止无上浮且按压不缩放，仅保留克制色阶反馈。
	spec.PressScale = 0
	return primitive.ClickableBox(spec)
}

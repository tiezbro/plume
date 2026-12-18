// settings_models_state.go 定义模型设置页的共享常量、API 格式映射、确定性色相供应商头像与密码输入框辅助组件。
package models

import (
	"math"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

var providerAPIFormats = []llm.APIFormat{
	llm.APIOpenAIResponses,
	llm.APIOpenAIChat,
	llm.APIAnthropicMessages,
}

var providerAPIFormatLabels = []string{
	"Responses",
	"Chat Completions",
	"Messages",
}

func apiFormatIndex(api llm.APIFormat, fallback int) int {
	for i, f := range providerAPIFormats {
		if f == api {
			return i
		}
	}
	return fallback
}

// buildProviderAvatar 对齐 Electron ProviderAvatar：按名称稳定哈希生成色相，在浅/深色下自动与 ink 混合保证可读性。
func buildProviderAvatar(name string, size float32, dimmed bool) {
	hue := 7
	for _, r := range name {
		hue = (hue*31 + int(r)) % 360
	}
	if hue < 0 {
		hue += 360
	}
	initial := "?"
	for _, r := range strings.TrimSpace(name) {
		initial = string(unicode.ToUpper(r))
		break
	}
	base := hslColor(float64(hue), 0.65, 0.52)
	bg := base.Alpha(0.15)
	r := theme.Reader()
	fontSize := theme.FontCaption
	if size >= 32 {
		fontSize = theme.FontH3
	}
	attrs := []s.Attr{
		s.Width(size), s.Height(size), s.Background(bg),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if size >= 32 {
				return s.Radius(cur.RBtn)
			}
			return s.Radius(cur.RSM)
		}),
	}
	if dimmed {
		attrs = append(attrs, s.Opacity(0.5))
	}
	ui.Box().Style(attrs...).Children(func() {
		ui.Text(initial).Style(
			s.FontSize(fontSize), s.FontWeight(theme.WeightSemibold),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return base.MixOklab(cur.Ink, 0.28) })),
			s.SingleLine(true),
		)
	})
}

func hslColor(h, sat, l float64) s.Color {
	c := (1 - math.Abs(2*l-1)) * sat
	x := c * (1 - math.Abs(math.Mod(h/60.0, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	toByte := func(v float64) uint8 {
		n := math.Round((v + m) * 255)
		if n < 0 {
			return 0
		}
		if n > 255 {
			return 255
		}
		return uint8(n)
	}
	return s.RGB(toByte(r), toByte(g), toByte(b))
}

type passwordFieldSpec struct {
	boxKey      string
	inputKey    string
	label       string
	placeholder func() string
	value       *ui.Signal[string]
	showPlain   *ui.Signal[bool]
	ref         *ui.Element
	onChange    func(string)
	onSubmit    func()
	onTextKey   func(ui.TextKey) bool
}

// buildPasswordTextField 渲染等宽密码单行输入框，响应式切换明文/密文掩码且保持焦点不断。
func buildPasswordTextField(spec passwordFieldSpec) {
	r := theme.Reader()
	box := ui.Row().Key(spec.boxKey).Style(
		s.Width(s.Fill), s.Height(theme.HeightForm), s.Padding(0, theme.Space8), s.Gap(theme.Space6),
		s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
			)
		}),
	)
	box.Children(func() {
		ti := ui.TextInputBase(spec.value).
			Placeholder(spec.placeholder).
			Password(func() bool { return !spec.showPlain.Get() })
		if spec.onTextKey != nil {
			ti.OnTextKey(spec.onTextKey)
		}
		if spec.onSubmit != nil {
			ti.OnSubmit(spec.onSubmit)
		}
		if spec.onChange != nil {
			ti.OnChange(func() { spec.onChange(spec.value.Peek()) })
		}
		el := ti.Key(spec.inputKey).
			Label(spec.label).
			Style(
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.Font("monospace"),
				s.FontSize(theme.FontControl),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		if spec.ref != nil {
			el.Ref(spec.ref)
		}
	})
}

func mergeMagpieFetchedModels(existing, fetched []magpie.Model) []magpie.Model {
	byID := make(map[string]magpie.Model, len(existing))
	for _, m := range existing {
		byID[m.ID] = m
	}
	out := make([]magpie.Model, 0, len(fetched))
	for _, m := range fetched {
		if prev, ok := byID[m.ID]; ok {
			if m.Context <= 0 && prev.Context > 0 {
				m.Context = prev.Context
			}
			if m.Name == m.ID && prev.Name != "" && prev.Name != prev.ID {
				m.Name = prev.Name
			}
		}
		out = append(out, m)
	}
	return out
}

func (a *view) pickedMagpieModelIDs(prov llm.ProviderConfig) []string {
	var out []string
	for _, mod := range prov.Models {
		if a.app.Settings.SettingsModels.SelectedModels[mod.ModelID] {
			out = append(out, mod.ModelID)
		}
	}
	return out
}

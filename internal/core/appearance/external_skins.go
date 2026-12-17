// external_skins.go 实现第三方插件静态 manifest 皮肤（uischema.SkinManifest）到宿主 StaticSkin 的严格转换。
// 保留默认浅/深补齐规则与 ext:<pluginID>:<skinID>:<base> ID 语义，完全不依赖换肤工坊预设库。
package appearance

import (
	"fmt"
	"math"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

// ExternalSkinIDPrefix 是全部外部插件只读静态皮肤 ID 的统一前缀。
const ExternalSkinIDPrefix = "ext:"

// IsExternalSkinID 报告给定皮肤 ID 是否归属外部插件只读静态皮肤。
func IsExternalSkinID(id string) bool {
	return strings.HasPrefix(id, ExternalSkinIDPrefix)
}

type manifestDefaultPalette struct {
	root          string
	shell         string
	sidebar       string
	card          string
	cardHover     string
	elevated      string
	input         string
	float         string
	ink           string
	inkMuted      string
	inkFaint      string
	accent        string
	accentDim     string
	line          string
	hoverAlpha    float64
	elevatedAlpha float64
	lineSoftAlpha float64
}

var (
	staticDefaultLight = manifestDefaultPalette{
		root:          "#F7F7F8",
		shell:         "#FFFFFF",
		sidebar:       "#F0F0F2",
		card:          "#FAFAFA",
		cardHover:     "#E8E8EC",
		elevated:      "#DFDFE4",
		input:         "#FAFAFA",
		float:         "#FAFAFA",
		ink:           "#27272A",
		inkMuted:      "#5F5F68",
		inkFaint:      "#71717B",
		accent:        "#1B4ED8",
		accentDim:     "#E0E6F7",
		line:          "#E4E4E7",
		hoverAlpha:    0.06,
		elevatedAlpha: 0.11,
		lineSoftAlpha: 0.08,
	}
	staticDefaultDark = manifestDefaultPalette{
		root:          "#0E0E10",
		shell:         "#0A0A0C",
		sidebar:       "#141417",
		card:          "#141417",
		cardHover:     "#1C1C20",
		elevated:      "#242428",
		input:         "#141417",
		float:         "#141417",
		ink:           "#E2E2E6",
		inkMuted:      "#9E9EA6",
		inkFaint:      "#7A7A82",
		accent:        "#4B7CF5",
		accentDim:     "#15203C",
		line:          "#222226",
		hoverAlpha:    0.075,
		elevatedAlpha: 0.14,
		lineSoftAlpha: 0.09,
	}
)

// ConvertPluginSkinManifest 将单份第三方插件 SkinManifest 转换为 1–2 套通过统一色板校验的只读 StaticSkin。
func ConvertPluginSkinManifest(pluginID string, sm uischema.SkinManifest) ([]StaticSkin, error) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil, newCodeError(ErrInvalidSkin, fmt.Errorf("empty plugin id"))
	}
	if err := sm.Validate(); err != nil {
		return nil, newCodeError(ErrInvalidSkin, err)
	}
	hasLight, hasDark := len(sm.Light) > 0, len(sm.Dark) > 0
	var motionSug *MotionSuggestion
	if sm.Motion != nil {
		motionSug = &MotionSuggestion{
			Preset:        sm.Motion.Preset,
			SpeedPercent:  sm.Motion.EffectiveSpeedPercent(),
			SurfaceRhythm: sm.Motion.SurfaceRhythm,
		}
	}
	var markdownSug *MarkdownSuggestion
	if sm.Markdown != nil {
		cp := sm.Markdown.Clone()
		markdownSug = &MarkdownSuggestion{
			Preset:        cp.Preset,
			InlineStyle:   cp.InlineStyle,
			InlineTintPct: cp.InlineTintPct,
			CodeStyle:     cp.CodeStyle,
			LineHeightPct: cp.LineHeightPct,
		}
	}
	var out []StaticSkin
	if hasLight {
		name := strings.TrimSpace(sm.Name)
		if hasDark {
			name = truncateSkinName(name + " (Light)")
		}
		sk, err := buildStaticVariant(pid, sm.ID, name, "light", staticDefaultLight, sm.Light, sm.Backdrop, motionSug, markdownSug)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	if hasDark {
		name := strings.TrimSpace(sm.Name)
		if hasLight {
			name = truncateSkinName(name + " (Dark)")
		}
		sk, err := buildStaticVariant(pid, sm.ID, name, "dark", staticDefaultDark, sm.Dark, sm.Backdrop, motionSug, markdownSug)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	if len(out) == 0 {
		return nil, newCodeError(ErrInvalidSkin, fmt.Errorf("skin %q has no light or dark tokens", sm.ID))
	}
	return out, nil
}

func buildStaticVariant(
	pluginID, manifestSkinID, name, base string,
	def manifestDefaultPalette,
	rawTokens map[string]string,
	bdSpec *uischema.SkinBackdropSpec,
	motionSug *MotionSuggestion,
	markdownSug *MarkdownSuggestion,
) (StaticSkin, error) {
	colors := map[string]string{
		"root":        def.root,
		"window-tint": def.root,
		"shell":       def.shell,
		"sidebar":     def.sidebar,
		"card":        def.card,
		"input":       def.input,
		"float":       def.float,
		"card-hover":  def.cardHover,
		"elevated":    def.elevated,
		"ink":         def.ink,
		"code-fg":     def.ink,
		"ink-muted":   def.inkMuted,
		"ink-faint":   def.inkFaint,
		"accent":      def.accent,
		"accent-dim":  def.accentDim,
		"line":        def.line,
		"line-soft":   def.line,
	}

	explicit := make(map[string]bool, len(rawTokens))
	for k, raw := range rawTokens {
		rgba, ok := ParseHexColor(raw)
		if !ok {
			return StaticSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("invalid hex color %q for %q", raw, k))
		}
		hex6 := FormatHex(RGBA{R: rgba.R, G: rgba.G, B: rgba.B, A: 255})
		applyManifestColorRole(colors, explicit, k, hex6)
	}

	// 未显式指定交互悬停/激活/弱边框色时，按默认前景色 alpha 派生柔和半透明交互层；
	// 若插件通过 bgHover/bgActive/border 显式指定了不透明色，则尊重显式色值不被默认半透明盖掉。
	inkRGBA, _ := ParseHexColor(colors["ink"])
	if !explicit["card-hover"] {
		colors["card-hover"] = FormatHex(withAlpha(inkRGBA, def.hoverAlpha))
	}
	if !explicit["elevated"] {
		colors["elevated"] = FormatHex(withAlpha(inkRGBA, def.elevatedAlpha))
	}
	if !explicit["line-soft"] {
		colors["line-soft"] = FormatHex(withAlpha(inkRGBA, def.lineSoftAlpha))
	}
	if !explicit["on-accent"] {
		onAccent := "#000000"
		if ContrastHex(colors["accent"], "#FFFFFF") >= ContrastHex(colors["accent"], "#000000") {
			onAccent = "#FFFFFF"
		}
		colors["on-accent"] = onAccent
	}

	var bdFrom, bdTo string
	if bdSpec != nil {
		fromRaw, toRaw := bdSpec.From, bdSpec.To
		if base == "dark" && bdSpec.DarkFrom != "" && bdSpec.DarkTo != "" {
			fromRaw, toRaw = bdSpec.DarkFrom, bdSpec.DarkTo
		}
		c1, ok1 := ParseHexColor(fromRaw)
		c2, ok2 := ParseHexColor(toRaw)
		if !ok1 || !ok2 {
			return StaticSkin{}, newCodeError(ErrInvalidBackdrop, fmt.Errorf("invalid backdrop hex"))
		}
		bdFrom = FormatHex(RGBA{R: c1.R, G: c1.G, B: c1.B, A: 255})
		bdTo = FormatHex(RGBA{R: c2.R, G: c2.G, B: c2.B, A: 255})
	}

	cleanManifestID := strings.TrimSpace(manifestSkinID)
	fullID := fmt.Sprintf("%s%s:%s:%s", ExternalSkinIDPrefix, pluginID, cleanManifestID, base)
	validated, err := ValidateResolvedSkin(ResolvedSkin{
		ID:             fullID,
		Name:           name,
		Base:           base,
		PluginID:       pluginID,
		ManifestSkinID: cleanManifestID,
		Colors:         colors,
		BackdropFrom:   bdFrom,
		BackdropTo:     bdTo,
		Motion:         motionSug.Clone(),
		Markdown:       markdownSug.Clone(),
	})
	if err != nil {
		return StaticSkin{}, err
	}
	return StaticSkin{
		ID:             validated.ID,
		PluginID:       pluginID,
		ManifestSkinID: cleanManifestID,
		Name:           validated.Name,
		Base:           validated.Base,
		Skin:           validated,
	}, nil
}

func applyManifestColorRole(colors map[string]string, explicit map[string]bool, key, hex6 string) {
	switch key {
	case "bgRoot", "root":
		colors["root"] = hex6
		if !explicit["window-tint"] {
			colors["window-tint"] = hex6
		}
		explicit["root"] = true
	case "bgMain", "bg", "shell":
		colors["shell"] = hex6
		explicit["shell"] = true
	case "bgSidebar", "sidebar":
		colors["sidebar"] = hex6
		explicit["sidebar"] = true
	case "bgElevated":
		colors["card"] = hex6
		if !explicit["input"] {
			colors["input"] = hex6
		}
		if !explicit["float"] {
			colors["float"] = hex6
		}
		explicit["card"] = true
	case "card":
		colors["card"] = hex6
		explicit["card"] = true
	case "bgHover", "card-hover":
		colors["card-hover"] = hex6
		explicit["card-hover"] = true
	case "bgActive", "elevated":
		colors["elevated"] = hex6
		explicit["elevated"] = true
	case "textPrimary", "fg", "ink":
		colors["ink"] = hex6
		if !explicit["code-fg"] {
			colors["code-fg"] = hex6
		}
		explicit["ink"] = true
	case "textSecondary", "ink-muted":
		colors["ink-muted"] = hex6
		explicit["ink-muted"] = true
	case "textTertiary", "ink-faint":
		colors["ink-faint"] = hex6
		explicit["ink-faint"] = true
	case "accent":
		colors["accent"] = hex6
		explicit["accent"] = true
	case "accentDim", "accent-dim":
		colors["accent-dim"] = hex6
		explicit["accent-dim"] = true
	case "border", "line":
		colors["line"] = hex6
		if !explicit["line-soft"] {
			colors["line-soft"] = hex6
		}
		explicit["line"] = true
		explicit["line-soft"] = true
	default:
		if allowedColorKeys[key] {
			colors[key] = hex6
			explicit[key] = true
		}
	}
}

func withAlpha(c RGBA, alpha float64) RGBA {
	a := uint8(math.Round(math.Max(0, math.Min(1, alpha)) * 255.0))
	return RGBA{R: c.R, G: c.G, B: c.B, A: a}
}

func truncateSkinName(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= 80 {
		return string(runes)
	}
	return string(runes[:80])
}

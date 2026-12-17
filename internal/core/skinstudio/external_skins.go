// external_skins.go 实现外部插件 v2 清单皮肤（uischema.SkinManifest）到只读 StudioSkin 的严格转换、WCAG 对比度校验与内存态热同步。
// 外置插件皮肤永不落盘写入用户 skins.json，停用或卸载插件时自动移除并在当前激活命中时平滑恢复默认外观。
package skinstudio

import (
	"fmt"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

// ExternalSkinIDPrefix 是全部外部插件只读皮肤 ID 的统一前缀，绝不会与内置预设或 custom-<uuid> 冲突。
const ExternalSkinIDPrefix = "ext:"

// IsExternalSkinID 报告给定皮肤 ID 是否归属外部插件内存只读皮肤。
func IsExternalSkinID(id string) bool {
	return strings.HasPrefix(id, ExternalSkinIDPrefix)
}

// ConvertPluginSkinManifest 将单份插件清单 SkinManifest 转换为 1–2 套通过 WCAG 2.1 对比度校验的只读 StudioSkin。
// 任一色板无法通过 ValidateSkin 时返回错误，确保低对比度或非法色值绝不进入 Skin Studio。
func ConvertPluginSkinManifest(pluginID string, sm uischema.SkinManifest) ([]StudioSkin, error) {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil, newCodeError(ErrInvalidSkin, fmt.Errorf("empty plugin id"))
	}
	if err := sm.Validate(); err != nil {
		return nil, newCodeError(ErrInvalidSkin, err)
	}
	hasLight, hasDark := len(sm.Light) > 0, len(sm.Dark) > 0
	var out []StudioSkin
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
	if hasLight {
		name := strings.TrimSpace(sm.Name)
		if hasDark {
			name = truncateSkinName(name + " (Light)")
		}
		sk, err := buildExternalVariant(pid, sm.ID, name, "light", builtinPresets[0].Colors, lightInteractionTokens, sm.Light, sm.Backdrop, motionSug, markdownSug)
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
		sk, err := buildExternalVariant(pid, sm.ID, name, "dark", builtinPresets[1].Colors, darkInteractionTokens, sm.Dark, sm.Backdrop, motionSug, markdownSug)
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

func buildExternalVariant(
	pluginID, skinID, name, base string,
	defaultColors SkinColors,
	defaultTokens map[string]string,
	rawTokens map[string]string,
	bdSpec *uischema.SkinBackdropSpec,
	motionSug *MotionSuggestion,
	markdownSug *MarkdownSuggestion,
) (StudioSkin, error) {
	colors := defaultColors
	tokens := copyTokens(defaultTokens)
	if tokens == nil {
		tokens = make(map[string]string)
	}
	for k, v := range rawTokens {
		hex6, ok := normalizeHex6(v)
		if !ok {
			return StudioSkin{}, newCodeError(ErrInvalidColors, fmt.Errorf("invalid hex color %q for %q", v, k))
		}
		applyPluginSkinColor(&colors, k, hex6)
		if _, ok := colorTokenSet[k]; ok {
			tokens[k] = hex6
		}
	}
	// 插件若通过 SkinColors 驼峰键显式覆写悬停/激活/边框色但未声明同名 CSS token，
	// 清除默认交互半透明 token，避免 ResolveSkinTokens 用默认 color-mix 盖掉插件色值。
	clearShadowedToken := func(colorKey, tokenKey string) {
		if _, hasColor := rawTokens[colorKey]; hasColor {
			if _, hasToken := rawTokens[tokenKey]; !hasToken {
				delete(tokens, tokenKey)
			}
		}
	}
	clearShadowedToken("bgHover", "card-hover")
	clearShadowedToken("bgActive", "elevated")
	clearShadowedToken("border", "line-soft")
	var bd *Backdrop
	if bdSpec != nil {
		fromRaw, toRaw := bdSpec.From, bdSpec.To
		if base == "dark" && bdSpec.DarkFrom != "" && bdSpec.DarkTo != "" {
			fromRaw, toRaw = bdSpec.DarkFrom, bdSpec.DarkTo
		}
		fromHex, ok1 := normalizeHex6(fromRaw)
		toHex, ok2 := normalizeHex6(toRaw)
		if !ok1 || !ok2 {
			return StudioSkin{}, newCodeError(ErrInvalidBackdrop, fmt.Errorf("invalid backdrop hex"))
		}
		bd = &Backdrop{From: fromHex, To: toHex}
	}
	validated, err := ValidateSkin(Skin{
		Name:     name,
		Base:     base,
		Colors:   colors,
		Backdrop: bd,
		Tokens:   tokens,
	})
	if err != nil {
		return StudioSkin{}, err
	}
	return StudioSkin{
		ID:             fmt.Sprintf("%s%s:%s:%s", ExternalSkinIDPrefix, pluginID, strings.TrimSpace(skinID), base),
		Builtin:        false,
		PluginID:       pluginID,
		ManifestSkinID: strings.TrimSpace(skinID),
		Name:           validated.Name,
		Base:           validated.Base,
		Colors:         validated.Colors,
		Backdrop:       validated.Backdrop,
		Tokens:         validated.Tokens,
		Background:     validated.Background.Clone(),
		Motion:         motionSug.Clone(),
		Markdown:       markdownSug.Clone(),
	}, nil
}

func applyPluginSkinColor(c *SkinColors, key, hex6 string) {
	switch key {
	case "bgRoot", "root":
		c.BgRoot = hex6
	case "bgMain", "bg", "shell":
		c.BgMain = hex6
	case "bgSidebar", "sidebar":
		c.BgSidebar = hex6
	case "bgElevated", "card":
		c.BgElevated = hex6
	case "bgHover", "card-hover":
		c.BgHover = hex6
	case "bgActive", "elevated":
		c.BgActive = hex6
	case "textPrimary", "fg", "ink":
		c.TextPrimary = hex6
	case "textSecondary", "ink-muted":
		c.TextSecondary = hex6
	case "textTertiary", "ink-faint":
		c.TextTertiary = hex6
	case "accent":
		c.Accent = hex6
	case "accentDim", "accent-dim":
		c.AccentDim = hex6
	case "border", "line":
		c.Border = hex6
	}
}

func normalizeHex6(raw string) (string, bool) {
	if len(raw) == 0 || raw[0] != '#' {
		return "", false
	}
	hex := raw[1:]
	switch len(hex) {
	case 3:
		expanded := [7]byte{'#', hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]}
		out := strings.ToUpper(string(expanded[:]))
		return out, isHex6(out)
	case 6, 8:
		out := strings.ToUpper("#" + hex[:6])
		return out, isHex6(out)
	default:
		return "", false
	}
}

func truncateSkinName(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= 80 {
		return string(runes)
	}
	return string(runes[:80])
}

func baseSkinDisplayName(name string) string {
	n := strings.TrimSpace(name)
	for _, suffix := range []string{" (Light)", " (Dark)"} {
		if strings.HasSuffix(n, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(n, suffix))
		}
	}
	return n
}

// SetExternalSkins 在内存中原子替换指定外部插件贡献的只读皮肤集合，绝不写入 skins.json。
// 传空切片会注销该插件全部外置皮肤；若当前正应用其中某套皮肤，自动回退 activeID 为 nil 恢复默认外观。
func (s *Store) SetExternalSkins(owner string, skins []StudioSkin) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(owner)
	if pid == "" {
		return
	}
	var valid []StudioSkin
	for _, sk := range skins {
		if !IsExternalSkinID(sk.ID) {
			continue
		}
		if _, err := ValidateSkin(sk.ToSkin()); err != nil {
			continue
		}
		cp := sk.Clone()
		if cp.Motion != nil && !cp.Motion.Valid() {
			// 隔离非法动效建议，保持皮肤色板本身兼容可用。
			cp.Motion = nil
		}
		if cp.Markdown != nil && !cp.Markdown.Valid() {
			// 隔离非法阅读排版建议，保持皮肤色板本身兼容可用。
			cp.Markdown = nil
		}
		cp.Builtin = false
		cp.PluginID = pid
		valid = append(valid, cp)
	}

	s.mu.Lock()
	if s.externalByOwner == nil {
		s.externalByOwner = make(map[string][]StudioSkin)
	}
	hadPrev := len(s.externalByOwner[pid]) > 0
	if len(valid) == 0 {
		if !hadPrev {
			s.mu.Unlock()
			return
		}
		delete(s.externalByOwner, pid)
	} else {
		s.externalByOwner[pid] = valid
	}
	s.rebuildExternalLocked()
	if s.activeID != nil && IsExternalSkinID(*s.activeID) && !s.isExternalIDLocked(*s.activeID) {
		s.activeID = nil
	}
	var snap View
	var cb func(View)
	if s.loadErr == nil {
		snap = s.snapshotLocked()
		cb = s.onChange
	}
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

func (s *Store) rebuildExternalLocked() {
	if len(s.externalByOwner) == 0 {
		s.external = nil
		return
	}
	owners := make([]string, 0, len(s.externalByOwner))
	total := 0
	for owner, list := range s.externalByOwner {
		owners = append(owners, owner)
		total += len(list)
	}
	sort.Strings(owners)
	out := make([]StudioSkin, 0, total)
	for _, owner := range owners {
		for _, sk := range s.externalByOwner[owner] {
			out = append(out, sk.Clone())
		}
	}
	s.external = out
}

func (s *Store) isExternalIDLocked(id string) bool {
	for _, sk := range s.external {
		if sk.ID == id {
			return true
		}
	}
	return false
}

func (s *Store) findSkinByIDLocked(custom []StudioSkin, id string) (StudioSkin, bool) {
	if sk, ok := findSkinByID(custom, id); ok {
		return sk, true
	}
	for _, ext := range s.external {
		if ext.ID == id {
			return ext, true
		}
	}
	return StudioSkin{}, false
}

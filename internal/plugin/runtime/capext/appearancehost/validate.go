// validate.go 提供 appearance.write 请求参数校验、背景图安全导入与数据模型双向转换纯函数。
package appearancehost

import (
	"fmt"
	"os"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/appearance"
	"plume/internal/core/appearance/background"
)

// ValidateGrain 校验窗口磨砂颗粒强度枚举（允许空串、grain、subtle、medium、strong）。
func ValidateGrain(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "grain", "subtle", "medium", "strong":
		return v, nil
	default:
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported grain %q", raw))
	}
}

// ValidateThemeSource 校验系统明暗主题源枚举（仅允许 system、light、dark）。
func ValidateThemeSource(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "system", "light", "dark":
		return v, nil
	default:
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported themeSource %q", raw))
	}
}

func validateBackdropFilter(raw string) (background.EffectMode, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return background.EffectNone, nil
	}
	for _, eff := range background.AllEffects {
		if string(eff) == v {
			return eff, nil
		}
	}
	return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported backdrop filter %q", raw))
}

func validateBackdropFit(raw string) (background.FitMode, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", string(background.FitCover):
		return background.FitCover, nil
	case string(background.FitTile):
		return background.FitTile, nil
	default:
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported backdrop fit %q", raw))
	}
}

func resolveBackdropFile(deps *Deps, pluginID string, cfg *pluginapi.AppearanceBackdropConfig) (string, error) {
	if cfg == nil {
		return "", nil
	}
	assetPath := strings.TrimSpace(cfg.AssetPath)
	imageRef := strings.TrimSpace(cfg.ImageRef)
	if assetPath != "" && imageRef != "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "backdrop must not set both assetPath and imageRef")
	}
	if assetPath == "" && imageRef == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "backdrop requires assetPath or imageRef")
	}
	if assetPath != "" {
		if deps.ReadStagedAsset == nil {
			return "", pluginapi.NewError(pluginapi.CodeUnsupported, "staged uiAssets reader unavailable")
		}
		if strings.TrimSpace(deps.DataDir) == "" {
			return "", pluginapi.NewError(pluginapi.CodeUnsupported, "host dataDir unavailable for backdrop import")
		}
		raw, err := deps.ReadStagedAsset(pluginID, assetPath)
		if err != nil {
			return "", err
		}
		fileName, err := background.SaveGlobalImage(deps.DataDir, raw)
		if err != nil {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid backdrop image: %v", err))
		}
		return fileName, nil
	}
	// 使用既有不透明 ImageRef 时，必须严格校验文件名合法且物理文件已存在于宿主 backgrounds 目录。
	if !background.IsValidFileName(imageRef) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid backdrop imageRef %q", imageRef))
	}
	if strings.TrimSpace(deps.DataDir) != "" {
		fullPath, err := background.ResolveGlobalFilePath(deps.DataDir, imageRef)
		if err != nil {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid backdrop imageRef")
		}
		linfo, err := os.Lstat(fullPath)
		if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("backdrop imageRef %q not found", imageRef))
		}
	}
	return imageRef, nil
}

func buildGlobalBackdrop(deps *Deps, pluginID string, cfg *pluginapi.AppearanceBackdropConfig) (*background.GlobalConfig, error) {
	if cfg == nil {
		return nil, nil
	}
	fileName, err := resolveBackdropFile(deps, pluginID, cfg)
	if err != nil {
		return nil, err
	}
	fit, err := validateBackdropFit(cfg.Fit)
	if err != nil {
		return nil, err
	}
	eff, err := validateBackdropFilter(cfg.Filter)
	if err != nil {
		return nil, err
	}
	strength := cfg.Opacity
	if strength == 0 {
		strength = background.DefaultStrength
	}
	if strength < background.MinStrength || strength > background.MaxStrength {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("backdrop opacity %.2f out of range [%.2f..%.2f]", strength, background.MinStrength, background.MaxStrength))
	}
	onNewChat := true
	if cfg.OnNewChat != nil {
		onNewChat = *cfg.OnNewChat
	}
	inChat := true
	if cfg.InChat != nil {
		inChat = *cfg.InChat
	}
	return &background.GlobalConfig{
		File:      fileName,
		Fit:       fit,
		Strength:  strength,
		Effect:    eff,
		OnNewChat: onNewChat,
		InChat:    inChat,
	}, nil
}

func toAppearanceSkin(deps *Deps, pluginID string, in pluginapi.AppearanceResolvedSkin) (appearance.ResolvedSkin, error) {
	out := appearance.ResolvedSkin{
		ID:             strings.TrimSpace(in.ID),
		Name:           strings.TrimSpace(in.Name),
		Base:           strings.TrimSpace(in.Base),
		Colors:         in.Colors,
		RadiusBtn:      in.RadiusBtn,
		RadiusCard:     in.RadiusCard,
		CodeSize:       in.CodeSize,
		CodeLineHeight: in.CodeLineHeight,
		CodeTrackingEm: in.CodeTrackingEm,
		BackdropFrom:   strings.TrimSpace(in.BackdropFrom),
		BackdropTo:     strings.TrimSpace(in.BackdropTo),
	}
	if in.Motion != nil {
		sp := 0
		if in.Motion.SpeedPercent != nil {
			sp = *in.Motion.SpeedPercent
		}
		out.Motion = &appearance.MotionSuggestion{
			Preset:        strings.TrimSpace(in.Motion.Preset),
			SpeedPercent:  sp,
			SurfaceRhythm: strings.TrimSpace(in.Motion.SurfaceRhythm),
		}
	}
	if in.Markdown != nil {
		out.Markdown = &appearance.MarkdownSuggestion{
			Preset:        strings.TrimSpace(in.Markdown.Preset),
			InlineStyle:   strings.TrimSpace(in.Markdown.InlineStyle),
			InlineTintPct: cloneIntPtr(in.Markdown.InlineTintPct),
			CodeStyle:     strings.TrimSpace(in.Markdown.CodeStyle),
			LineHeightPct: cloneIntPtr(in.Markdown.LineHeightPct),
		}
	}
	if in.Background != nil {
		fileName, err := resolveBackdropFile(deps, pluginID, in.Background)
		if err != nil {
			return appearance.ResolvedSkin{}, err
		}
		fit, err := validateBackdropFit(in.Background.Fit)
		if err != nil {
			return appearance.ResolvedSkin{}, err
		}
		eff, err := validateBackdropFilter(in.Background.Filter)
		if err != nil {
			return appearance.ResolvedSkin{}, err
		}
		strength := in.Background.Opacity
		if strength == 0 {
			strength = background.DefaultStrength
		}
		if strength < background.MinStrength || strength > background.MaxStrength {
			return appearance.ResolvedSkin{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "skin background opacity out of range")
		}
		out.Background = &background.SkinBackground{
			ImageRef:  fileName,
			Fit:       fit,
			Strength:  strength,
			Effect:    eff,
			OnNewChat: in.Background.OnNewChat,
			InChat:    in.Background.InChat,
		}
	}
	return out, nil
}

func toAPISkin(in *appearance.ResolvedSkin) *pluginapi.AppearanceResolvedSkin {
	if in == nil {
		return nil
	}
	cp := in.Clone()
	out := &pluginapi.AppearanceResolvedSkin{
		ID:             cp.ID,
		Name:           cp.Name,
		Base:           cp.Base,
		Colors:         cp.Colors,
		RadiusBtn:      cp.RadiusBtn,
		RadiusCard:     cp.RadiusCard,
		CodeSize:       cp.CodeSize,
		CodeLineHeight: cp.CodeLineHeight,
		CodeTrackingEm: cp.CodeTrackingEm,
		BackdropFrom:   cp.BackdropFrom,
		BackdropTo:     cp.BackdropTo,
	}
	if cp.Motion != nil {
		var sp *int
		if cp.Motion.SpeedPercent > 0 {
			v := cp.Motion.SpeedPercent
			sp = &v
		}
		out.Motion = &pluginapi.AppearanceMotionSpec{
			Preset:        cp.Motion.Preset,
			SpeedPercent:  sp,
			SurfaceRhythm: cp.Motion.SurfaceRhythm,
		}
	}
	out.Markdown = toAPIMarkdown(cp.Markdown)
	if cp.Background != nil && cp.Background.ImageRef != "" {
		out.Background = &pluginapi.AppearanceBackdropConfig{
			ImageRef:  cp.Background.ImageRef,
			Fit:       string(cp.Background.Fit),
			Opacity:   cp.Background.Strength,
			Filter:    string(cp.Background.Effect),
			OnNewChat: cp.Background.OnNewChat,
			InChat:    cp.Background.InChat,
		}
	}
	return out
}

func toAPIStaticSkins(items []appearance.StaticSkin) []pluginapi.AppearanceStaticSkinSummary {
	if len(items) == 0 {
		return nil
	}
	out := make([]pluginapi.AppearanceStaticSkinSummary, len(items))
	for i, it := range items {
		cp := it.Skin.Clone()
		var motion *pluginapi.AppearanceMotionSpec
		if cp.Motion != nil {
			var sp *int
			if cp.Motion.SpeedPercent > 0 {
				v := cp.Motion.SpeedPercent
				sp = &v
			}
			motion = &pluginapi.AppearanceMotionSpec{
				Preset:        cp.Motion.Preset,
				SpeedPercent:  sp,
				SurfaceRhythm: cp.Motion.SurfaceRhythm,
			}
		}
		out[i] = pluginapi.AppearanceStaticSkinSummary{
			ID:             it.ID,
			PluginID:       it.PluginID,
			ManifestSkinID: it.ManifestSkinID,
			Name:           it.Name,
			Base:           it.Base,
			Colors:         cp.Colors,
			BackdropFrom:   cp.BackdropFrom,
			BackdropTo:     cp.BackdropTo,
			Motion:         motion,
			Markdown:       toAPIMarkdown(cp.Markdown),
		}
	}
	return out
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func toAPIMarkdown(in *appearance.MarkdownSuggestion) *pluginapi.AppearanceMarkdownSpec {
	if in == nil {
		return nil
	}
	return &pluginapi.AppearanceMarkdownSpec{
		Preset:        in.Preset,
		InlineStyle:   in.InlineStyle,
		InlineTintPct: cloneIntPtr(in.InlineTintPct),
		CodeStyle:     in.CodeStyle,
		LineHeightPct: cloneIntPtr(in.LineHeightPct),
	}
}

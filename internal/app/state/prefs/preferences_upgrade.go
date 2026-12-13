// preferences_upgrade.go 在 preferences.json 反序列化边界一次性吸收 5 组历史双轨字段并归一化为现行唯一单轨结构。
package prefs

import (
	"encoding/json"
	"strings"

	"plume/internal/core/llm"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

// legacyPreferencesOverlay 仅在加载反序列化边界短暂承接历史 preferences.json 中的旧字段，
// 升级完成后不再驻留于内存 Preferences 结构体中。
type legacyPreferencesOverlay struct {
	Accent           *int     `json:"accent,omitempty"`
	AccentColor      *string  `json:"accentColor,omitempty"`
	UIFont           *string  `json:"uiFont,omitempty"`
	Contrast         *float64 `json:"contrast,omitempty"`
	CodeTheme        *string  `json:"codeTheme,omitempty"`
	RetryEnabled     *bool    `json:"retryEnabled,omitempty"`
	RetryMaxAttempts *int     `json:"retryMaxAttempts,omitempty"`
}

// UpgradeRawPreferences 从原始 preferences.json 字节中检测并吸收 5 组旧版双轨字段
// （accent/accentColor、uiFont、contrast、codeTheme、retryEnabled/retryMaxAttempts）至现行单轨字段。
// 只要原始 JSON 中存在任一历史字段，upgraded 即返回 true，提示调用方原子回写纯净新格式。
func UpgradeRawPreferences(raw []byte, prefs *Preferences) (bool, error) {
	if prefs == nil || len(raw) == 0 {
		return false, nil
	}
	var old legacyPreferencesOverlay
	if err := json.Unmarshal(raw, &old); err != nil {
		return false, err
	}
	upgraded := false

	// 1. accent + accentColor -> LightAccentColor / DarkAccentColor
	if old.Accent != nil || old.AccentColor != nil {
		upgraded = true
		resolvedHex := resolveOldAccentHex(old.Accent, old.AccentColor)
		if resolvedHex != "" {
			// 只有可解析的独立色值才覆盖旧强调色，避免回写时丢失有效的旧偏好。
			if _, ok := theme.CanonicalHex(prefs.LightAccentColor); !ok {
				prefs.LightAccentColor = resolvedHex
			}
			if _, ok := theme.CanonicalHex(prefs.DarkAccentColor); !ok {
				prefs.DarkAccentColor = resolvedHex
			}
		}
	}

	// 2. uiFont -> LightUIFont / DarkUIFont
	if old.UIFont != nil {
		upgraded = true
		if stack := SanitizeFontStack(*old.UIFont); stack != "" {
			if SanitizeFontStack(prefs.LightUIFont) == "" {
				prefs.LightUIFont = stack
			}
			if SanitizeFontStack(prefs.DarkUIFont) == "" {
				prefs.DarkUIFont = stack
			}
		}
	}

	// 3. contrast -> LightContrast / DarkContrast
	if old.Contrast != nil {
		upgraded = true
		clamped := min(max(*old.Contrast, 0.0), 1.0)
		if prefs.LightContrast == nil {
			v := clamped
			prefs.LightContrast = &v
		}
		if prefs.DarkContrast == nil {
			v := clamped
			prefs.DarkContrast = &v
		}
	}

	// 4. codeTheme -> CodeLightTheme / CodeDarkTheme
	if old.CodeTheme != nil {
		upgraded = true
		if rawTheme := strings.TrimSpace(*old.CodeTheme); rawTheme != "" {
			if strings.TrimSpace(prefs.CodeLightTheme) == "" {
				prefs.CodeLightTheme = mapOldCodeTheme(rawTheme, false)
			}
			if strings.TrimSpace(prefs.CodeDarkTheme) == "" {
				prefs.CodeDarkTheme = mapOldCodeTheme(rawTheme, true)
			}
		}
	}

	// 5. retryEnabled + retryMaxAttempts -> RetryPolicy
	if old.RetryEnabled != nil || old.RetryMaxAttempts != nil {
		upgraded = true
		if prefs.RetryPolicy == nil {
			pol := upgradeOldRetryPolicy(old.RetryEnabled, old.RetryMaxAttempts)
			if pol != nil {
				prefs.RetryPolicy = pol
			}
		}
	}

	// 6. plugins["plume.split-view"].enabled -> splitViewEnabled（一次性迁移后清理旧键，保留其他插件记录）
	if prefs.MigrateSplitViewPref() {
		upgraded = true
	}

	// 7. plugins["plume.native-ui"].enabled -> nativeUIEnabled（一次性迁移后清理旧键，保留其他插件记录）
	if prefs.MigrateNativeUIPref() {
		upgraded = true
	}

	return upgraded, nil
}

func resolveOldAccentHex(accentIdx *int, accentColor *string) string {
	if accentColor != nil {
		if norm, ok := theme.CanonicalHex(*accentColor); ok {
			return norm
		}
	}
	if accentIdx != nil && *accentIdx > 0 && *accentIdx < len(AccentPresets) {
		return theme.ColorToHex(AccentPresets[*accentIdx].Color)
	}
	return ""
}

func mapOldCodeTheme(oldID string, dark bool) string {
	switch oldID {
	case "github":
		if dark {
			return "github-dark"
		}
		return "github-light"
	case "one":
		if dark {
			return "one-dark-pro"
		}
		return "one-light"
	case "catppuccin":
		if dark {
			return "catppuccin-mocha"
		}
		return "catppuccin-latte"
	default:
		if dark {
			return codetheme.DefaultDarkID
		}
		return codetheme.DefaultLightID
	}
}

func upgradeOldRetryPolicy(retryEnabled *bool, retryMaxAttempts *int) *llm.RetryPolicy {
	maxAttempts := 0
	if retryMaxAttempts != nil {
		maxAttempts = *retryMaxAttempts
	}
	if retryEnabled == nil && maxAttempts <= 0 {
		return nil
	}
	if retryEnabled != nil && !*retryEnabled {
		p := llm.NoRetryPolicy()
		return &p
	}
	pol := llm.DefaultRetryPolicy()
	if maxAttempts >= 1 && maxAttempts <= 8 {
		pol.Network.Retries = llm.RetryInt(maxAttempts)
		pol.Upstream.Retries = llm.RetryInt(maxAttempts)
	}
	norm := llm.NormalizeRetryPolicy(pol)
	return &norm
}

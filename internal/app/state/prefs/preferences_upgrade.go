// preferences_upgrade.go 在 preferences.json 反序列化边界一次性吸收历史双轨字段、旧插件开关、历史插件设置及历史面板状态并归一化为现行单轨结构。
package prefs

import (
	"bytes"
	"encoding/json"
	"strings"

	"plume/internal/core/llm"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

// legacyPluginPrefOverlay 仅在加载反序列化边界短暂承接历史 preferences.json 中的插件 settings 载荷，
// 防止未来 PluginPref 移除 Settings 字段后丧失对旧配置文件的一次性提炼与剥离能力。
type legacyPluginPrefOverlay struct {
	Settings json.RawMessage `json:"settings,omitempty"`
}

// legacyPreferencesOverlay 仅在加载反序列化边界短暂承接历史 preferences.json 中的旧字段，
// 升级完成后不再驻留于内存 Preferences 结构体中。
type legacyPreferencesOverlay struct {
	Accent           *int                                    `json:"accent,omitempty"`
	AccentColor      *string                                 `json:"accentColor,omitempty"`
	UIFont           *string                                 `json:"uiFont,omitempty"`
	Contrast         *float64                                `json:"contrast,omitempty"`
	CodeTheme        *string                                 `json:"codeTheme,omitempty"`
	RetryEnabled     *bool                                   `json:"retryEnabled,omitempty"`
	RetryMaxAttempts *int                                    `json:"retryMaxAttempts,omitempty"`
	Plugins          map[string]legacyPluginPrefOverlay      `json:"plugins,omitempty"`
	PanelSessions    map[string]legacySavedPanelStateOverlay `json:"panelSessions,omitempty"`
}

// UpgradeRawPreferences 从原始 preferences.json 字节中检测并吸收历史双轨字段、旧内置插件开关、
// 历史插件 settings 载荷以及历史面板布局/扁平标签字段至现行单轨结构。
// 只要命中任一历史字段、旧插件键、历史插件 settings 或旧版面板字段，upgraded 即返回 true。
func UpgradeRawPreferences(raw []byte, prefs *Preferences) (bool, error) {
	upgraded, _, err := upgradeRawPreferences(raw, prefs)
	return upgraded, err
}

func upgradeRawPreferences(raw []byte, prefs *Preferences) (bool, bool, error) {
	if prefs == nil || len(raw) == 0 {
		return false, false, nil
	}
	var old legacyPreferencesOverlay
	if err := json.Unmarshal(raw, &old); err != nil {
		return false, false, err
	}
	upgraded := false
	rewriteDisk := false

	// 1. accent + accentColor -> LightAccentColor / DarkAccentColor
	if old.Accent != nil || old.AccentColor != nil {
		upgraded = true
		rewriteDisk = true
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
		rewriteDisk = true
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
		rewriteDisk = true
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
		rewriteDisk = true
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
		rewriteDisk = true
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
		rewriteDisk = true
	}

	// 7. plugins["plume.native-ui"].enabled -> nativeUIEnabled（一次性迁移后清理旧键，保留其他插件记录）
	if prefs.MigrateNativeUIPref() {
		upgraded = true
		rewriteDisk = true
	}

	// 8. plugins.<id>.settings 提炼至内存 legacyPluginSettings；有效待迁移载荷在插件 KV 确认写入前不主动从磁盘抹除。
	if legacyFound, legacyNeedsRewrite := extractLegacyPluginSettings(old.Plugins, prefs); legacyFound {
		upgraded = true
		if legacyNeedsRewrite {
			rewriteDisk = true
		}
	}

	// 9. panelSessions 一次性升级为单轨 ActiveKey + RestoreBlob 格式，剥离 activeIdx 与全部旧扁平叶子字段。
	if upgradeLegacyPanelSessions(old.PanelSessions, prefs) {
		upgraded = true
		rewriteDisk = true
	}

	return upgraded, rewriteDisk, nil
}

func extractLegacyPluginSettings(oldPlugins map[string]legacyPluginPrefOverlay, prefs *Preferences) (bool, bool) {
	if prefs == nil {
		return false, false
	}
	upgraded := false
	rewriteDisk := false
	stripRawKeys := make(map[string]struct{})
	for id, entry := range oldPlugins {
		if len(entry.Settings) == 0 {
			continue
		}
		upgraded = true
		stripRawKeys[id] = struct{}{}
		trimmedID := strings.TrimSpace(id)
		cleaned := trimLegacyPluginSetting(entry.Settings)
		if trimmedID == "" || len(cleaned) == 0 || !json.Valid(cleaned) {
			// 空键、null 或无效载荷无需保留待迁移，可直接回写清理。
			rewriteDisk = true
			continue
		}
		if id != trimmedID {
			rewriteDisk = true
		}
		if prefs.legacyPluginSettings == nil {
			prefs.legacyPluginSettings = make(map[string]json.RawMessage)
		}
		prefs.legacyPluginSettings[trimmedID] = bytes.Clone(cleaned)
	}

	// 归整带空白插件键并清理内存中的 Enabled==nil 空条目；有效待迁移设置仍由 MarshalJSON 保留至消费完成。
	var normalized map[string]PluginPref
	for id, entry := range prefs.Plugins {
		trimmedID := strings.TrimSpace(id)
		_, fromRaw := stripRawKeys[id]
		if entry.Enabled == nil {
			upgraded = true
			if !fromRaw {
				rewriteDisk = true
			}
			delete(prefs.Plugins, id)
			continue
		}
		if trimmedID == "" {
			upgraded = true
			rewriteDisk = true
			delete(prefs.Plugins, id)
			continue
		}
		if id != trimmedID {
			upgraded = true
			rewriteDisk = true
			if normalized == nil {
				normalized = make(map[string]PluginPref)
			}
			if _, exists := prefs.Plugins[trimmedID]; !exists {
				normalized[trimmedID] = entry
			}
			delete(prefs.Plugins, id)
		}
	}
	for id, entry := range normalized {
		prefs.Plugins[id] = entry
	}

	if upgraded && len(prefs.Plugins) == 0 {
		prefs.Plugins = nil
	}
	return upgraded, rewriteDisk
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

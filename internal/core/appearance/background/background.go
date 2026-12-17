// Package background 提供首页与换肤工坊背景图校验、全局图安全落盘/孤儿清理、
// 皮肤背景 DataURL 解析以及皮肤优先于全局的生效槽位决策。
// 本包零 GUI 依赖，严格遵循 Plume L1 核心领域边界。
package background

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"regexp"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	// MaxGlobalFileBytes 是全局背景图文件的最大体积限制（20 MiB）。
	MaxGlobalFileBytes = 20 * 1024 * 1024
	// MaxSkinImageBytes 是皮肤内嵌背景 DataURL 解码后的最大图片体积限制（5 MiB）。
	MaxSkinImageBytes = 5 * 1024 * 1024
	// MaxImageDimension 是背景图单边最大允许像素，防止超大尺寸畸形图片耗尽内存。
	MaxImageDimension = 16384
	// MaxImagePixels 是背景图总像素上限（约 64M 像素）。
	MaxImagePixels = 64 * 1024 * 1024
	// MinStrength 与 MaxStrength 约束背景图不透明度强度合法区间。
	MinStrength = 0.05
	MaxStrength = 0.65
	// DefaultStrength 是未配置背景浓度时的默认档位。
	DefaultStrength = 0.24
)

// FitMode 控制背景图的铺放方式。
type FitMode string

const (
	FitCover FitMode = "cover"
	FitTile  FitMode = "tile"
)

// EffectMode 枚举 7 种首页背景滤镜效果。
type EffectMode string

const (
	EffectNone      EffectMode = "none"
	EffectDither    EffectMode = "dither"
	EffectASCII     EffectMode = "ascii"
	EffectHalftone  EffectMode = "halftone"
	EffectScanlines EffectMode = "scanlines"
	EffectGrid      EffectMode = "grid"
	EffectHaze      EffectMode = "haze"
)

// StrengthPresets 固定定义换肤工坊界面中的 5 档浓度刻度。
var StrengthPresets = []float64{0.08, 0.16, 0.24, 0.38, 0.52}

// AllEffects 按界面展示顺序列出全部 7 种背景滤镜。
var AllEffects = []EffectMode{
	EffectNone,
	EffectDither,
	EffectASCII,
	EffectHalftone,
	EffectScanlines,
	EffectGrid,
	EffectHaze,
}

// Scope 标识背景图的渲染区域位置。
type Scope string

const (
	ScopeNewChat Scope = "new_chat"
	ScopeInChat  Scope = "in_chat"
)

var (
	// FileNamePattern 严格校验全局背景图文件名格式，杜绝路径穿越与非法后缀。
	FileNamePattern = regexp.MustCompile(`^chat-\d+(?:-\d+)*\.(?:png|jpe?g|gif|webp)$`)

	ErrInvalidFileName   = errors.New("background: invalid filename")
	ErrFileTooLarge      = errors.New("background: file exceeds size limit")
	ErrUnsupportedFormat = errors.New("background: unsupported image format")
	ErrInvalidDataURL    = errors.New("background: invalid image data url")
	ErrInvalidConfig     = errors.New("background: invalid background configuration")
)

// SkinBackground 是皮肤附带的独立背景槽配置（优先级高于全局背景，互不覆盖）。
// 新协议优先使用宿主受控文件名 ImageRef，同时保留 DataURL 兼容旧皮肤 JSON。
type SkinBackground struct {
	ImageRef  string     `json:"imageRef,omitempty"`
	DataURL   string     `json:"dataUrl,omitempty"`
	Fit       FitMode    `json:"fit,omitempty"`
	Strength  float64    `json:"strength,omitempty"`
	Effect    EffectMode `json:"effect,omitempty"`
	OnNewChat *bool      `json:"onNewChat,omitempty"`
	InChat    *bool      `json:"inChat,omitempty"`
}

// Clone 返回 SkinBackground 的深拷贝。
func (b *SkinBackground) Clone() *SkinBackground {
	if b == nil {
		return nil
	}
	cp := *b
	if b.OnNewChat != nil {
		v := *b.OnNewChat
		cp.OnNewChat = &v
	}
	if b.InChat != nil {
		v := *b.InChat
		cp.InChat = &v
	}
	return &cp
}

// ShowOnNewChat 返回皮肤背景是否在新对话欢迎页显示（缺省开启）。
func (b *SkinBackground) ShowOnNewChat() bool {
	return b == nil || b.OnNewChat == nil || *b.OnNewChat
}

// ShowInChat 返回皮肤背景是否在对话流区域显示（缺省开启）。
func (b *SkinBackground) ShowInChat() bool {
	return b == nil || b.InChat == nil || *b.InChat
}

// GlobalConfig 描述持久化在 preferences.json 中的全局背景图配置（与皮肤槽完全解耦）。
type GlobalConfig struct {
	File      string
	Fit       FitMode
	Strength  float64
	Effect    EffectMode
	OnNewChat bool
	InChat    bool
}

// EffectiveLayer 描述某次渲染实际生效的唯一背景图来源及参数。
type EffectiveLayer struct {
	FromSkin  bool
	CacheKey  string
	FilePath  string // 全局背景图磁盘路径（FromSkin=false 时非空）
	DataURL   string // 皮肤背景 DataURL（FromSkin=true 时非空）
	MediaType string
	Fit       FitMode
	Strength  float64
	Effect    EffectMode
}

// IsValidFileName 校验全局背景图文件名是否满足 ^chat-\d+(?:-\d+)*\.(?:png|jpe?g|gif|webp)$。
func IsValidFileName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	return FileNamePattern.MatchString(name)
}

// NormalizeFit 归一化铺放方式，非法或空值回落 cover。
func NormalizeFit(raw FitMode) FitMode {
	if strings.EqualFold(strings.TrimSpace(string(raw)), string(FitTile)) {
		return FitTile
	}
	return FitCover
}

// NormalizeEffect 归一化滤镜模式，非法或空值回落 none。
func NormalizeEffect(raw EffectMode) EffectMode {
	clean := EffectMode(strings.ToLower(strings.TrimSpace(string(raw))))
	for _, eff := range AllEffects {
		if eff == clean {
			return eff
		}
	}
	return EffectNone
}

// IsValidEffect 判断给定字符串是否为受支持的 7 种滤镜之一。
func IsValidEffect(raw string) bool {
	clean := EffectMode(strings.ToLower(strings.TrimSpace(raw)))
	for _, eff := range AllEffects {
		if eff == clean {
			return true
		}
	}
	return false
}

// NormalizeStrength 将背景强度钳制到 [0.05, 0.65]，非正数或 NaN/Inf 回落默认 0.24。
func NormalizeStrength(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return DefaultStrength
	}
	if v < MinStrength {
		return MinStrength
	}
	if v > MaxStrength {
		return MaxStrength
	}
	return v
}

// NearestStrengthPresetIndex 返回最接近给定强度的 5 档预设下标（0..4）。
func NearestStrengthPresetIndex(v float64) int {
	norm := NormalizeStrength(v)
	bestIdx := 2
	bestDiff := math.MaxFloat64
	for i, preset := range StrengthPresets {
		d := math.Abs(norm - preset)
		if d < bestDiff {
			bestDiff = d
			bestIdx = i
		}
	}
	return bestIdx
}

// SniffImageFormat 根据魔数嗅探受支持的背景图格式并返回 (mimeType, ext)。
func SniffImageFormat(raw []byte) (string, string, error) {
	if len(raw) == 0 {
		return "", "", ErrUnsupportedFormat
	}
	if len(raw) >= 12 && bytes.Equal(raw[0:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return "image/webp", ".webp", nil
	}
	mime := http.DetectContentType(raw)
	switch mime {
	case "image/png":
		return mime, ".png", nil
	case "image/jpeg":
		return mime, ".jpg", nil
	case "image/gif":
		return mime, ".gif", nil
	case "image/webp":
		return mime, ".webp", nil
	default:
		return "", "", fmt.Errorf("%w: %s", ErrUnsupportedFormat, mime)
	}
}

// DecodeSkinDataURL 解析并严格校验皮肤背景 Base64 DataURL（≤ 5 MiB 且魔数合法）。
func DecodeSkinDataURL(dataURL string) (raw []byte, mediaType string, err error) {
	s := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(s, "data:") {
		return nil, "", ErrInvalidDataURL
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return nil, "", ErrInvalidDataURL
	}
	header := strings.ToLower(strings.TrimSpace(s[len("data:"):comma]))
	if !strings.HasSuffix(header, ";base64") {
		return nil, "", ErrInvalidDataURL
	}
	switch strings.TrimSuffix(header, ";base64") {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, "", ErrInvalidDataURL
	}
	b64 := strings.TrimSpace(s[comma+1:])
	if b64 == "" {
		return nil, "", ErrInvalidDataURL
	}
	if base64.StdEncoding.DecodedLen(len(b64)) > MaxSkinImageBytes+4 {
		return nil, "", ErrFileTooLarge
	}
	decoded, decErr := base64.StdEncoding.DecodeString(b64)
	if decErr != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidDataURL, decErr)
	}
	if len(decoded) == 0 {
		return nil, "", ErrInvalidDataURL
	}
	if len(decoded) > MaxSkinImageBytes {
		return nil, "", ErrFileTooLarge
	}
	sniffed, _, sniffErr := SniffImageFormat(decoded)
	if sniffErr != nil {
		return nil, "", ErrInvalidDataURL
	}
	return decoded, sniffed, nil
}

// ValidateImageBytes 在魔数嗅探基础上进一步解码图片头并校验宽高与像素总数上限，防止畸形头与解压炸弹。
func ValidateImageBytes(raw []byte) (mediaType, ext string, width, height int, err error) {
	mediaType, ext, err = SniffImageFormat(raw)
	if err != nil {
		return "", "", 0, 0, err
	}
	cfg, _, decErr := image.DecodeConfig(bytes.NewReader(raw))
	if decErr != nil {
		return "", "", 0, 0, fmt.Errorf("%w: %v", ErrUnsupportedFormat, decErr)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension {
		return "", "", 0, 0, fmt.Errorf("%w: invalid dimensions %dx%d", ErrFileTooLarge, cfg.Width, cfg.Height)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return "", "", 0, 0, fmt.Errorf("%w: pixel count exceeds limit (%dx%d)", ErrFileTooLarge, cfg.Width, cfg.Height)
	}
	return mediaType, ext, cfg.Width, cfg.Height, nil
}

// ValidateSkinBackground 校验并规范化皮肤背景槽配置；nil 返回 (nil, nil)。
func ValidateSkinBackground(in *SkinBackground) (*SkinBackground, error) {
	if in == nil {
		return nil, nil
	}
	ref := strings.TrimSpace(in.ImageRef)
	dataURL := strings.TrimSpace(in.DataURL)
	if ref != "" {
		if !IsValidFileName(ref) {
			return nil, ErrInvalidFileName
		}
	} else if dataURL != "" {
		if _, _, err := DecodeSkinDataURL(dataURL); err != nil {
			return nil, err
		}
	} else {
		return nil, ErrInvalidConfig
	}
	if in.Fit != "" && in.Fit != FitCover && in.Fit != FitTile {
		return nil, ErrInvalidConfig
	}
	if in.Effect != "" && !IsValidEffect(string(in.Effect)) {
		return nil, ErrInvalidConfig
	}
	if in.Strength != 0 && (math.IsNaN(in.Strength) || math.IsInf(in.Strength, 0) || in.Strength < MinStrength || in.Strength > MaxStrength) {
		return nil, ErrInvalidConfig
	}
	out := in.Clone()
	out.ImageRef = ref
	out.DataURL = dataURL
	out.Fit = NormalizeFit(in.Fit)
	out.Effect = NormalizeEffect(in.Effect)
	out.Strength = NormalizeStrength(in.Strength)
	return out, nil
}

// ParseSkinBackgroundMap 从 JSON 解码后的任意 map 解析并校验皮肤背景槽。
func ParseSkinBackgroundMap(raw any) (*SkinBackground, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, ErrInvalidConfig
	}
	dataURL, ok := m["dataUrl"].(string)
	if !ok {
		return nil, ErrInvalidDataURL
	}
	bg := &SkinBackground{DataURL: dataURL}
	if v, exists := m["fit"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, ErrInvalidConfig
		}
		bg.Fit = FitMode(s)
	}
	if v, exists := m["effect"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, ErrInvalidConfig
		}
		bg.Effect = EffectMode(s)
	}
	if v, exists := m["strength"]; exists && v != nil {
		f, ok := v.(float64)
		if !ok {
			return nil, ErrInvalidConfig
		}
		bg.Strength = f
	}
	if v, exists := m["onNewChat"]; exists && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, ErrInvalidConfig
		}
		bg.OnNewChat = &b
	}
	if v, exists := m["inChat"]; exists && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, ErrInvalidConfig
		}
		bg.InChat = &b
	}
	return ValidateSkinBackground(bg)
}

// ActiveBackdropFiles 汇总全局背景与激活皮肤背景当前引用的全部有效文件名，供孤儿清理统一保活。
func ActiveBackdropFiles(globalFile string, skinBG *SkinBackground) []string {
	var keep []string
	if IsValidFileName(globalFile) {
		keep = append(keep, globalFile)
	}
	if skinBG != nil && IsValidFileName(skinBG.ImageRef) && skinBG.ImageRef != globalFile {
		keep = append(keep, skinBG.ImageRef)
	}
	return keep
}

// ResolveEffective 按「皮肤背景优先于全局背景、独立槽位互不覆盖」决策给定作用域下应绘制的背景层。
func ResolveEffective(dataDir, skinKey string, skinBG *SkinBackground, global *GlobalConfig, scope Scope) (EffectiveLayer, bool) {
	if skinBG != nil {
		if ref := strings.TrimSpace(skinBG.ImageRef); IsValidFileName(ref) {
			if scope == ScopeNewChat && !skinBG.ShowOnNewChat() {
				return EffectiveLayer{}, false
			}
			if scope == ScopeInChat && !skinBG.ShowInChat() {
				return EffectiveLayer{}, false
			}
			path, err := ResolveGlobalFilePath(dataDir, ref)
			if err != nil {
				return EffectiveLayer{}, false
			}
			return EffectiveLayer{
				FromSkin: true,
				CacheKey: "skin-ref:" + ref,
				FilePath: path,
				Fit:      NormalizeFit(skinBG.Fit),
				Strength: NormalizeStrength(skinBG.Strength),
				Effect:   NormalizeEffect(skinBG.Effect),
			}, true
		}
		if strings.TrimSpace(skinBG.DataURL) != "" {
			if scope == ScopeNewChat && !skinBG.ShowOnNewChat() {
				return EffectiveLayer{}, false
			}
			if scope == ScopeInChat && !skinBG.ShowInChat() {
				return EffectiveLayer{}, false
			}
			sum := sha256.Sum256([]byte(strings.TrimSpace(skinBG.DataURL)))
			return EffectiveLayer{
				FromSkin: true,
				CacheKey: fmt.Sprintf("skin:%s:%x", skinKey, sum[:8]),
				DataURL:  skinBG.DataURL,
				Fit:      NormalizeFit(skinBG.Fit),
				Strength: NormalizeStrength(skinBG.Strength),
				Effect:   NormalizeEffect(skinBG.Effect),
			}, true
		}
	}
	if global == nil || !IsValidFileName(global.File) {
		return EffectiveLayer{}, false
	}
	if scope == ScopeNewChat && !global.OnNewChat {
		return EffectiveLayer{}, false
	}
	if scope == ScopeInChat && !global.InChat {
		return EffectiveLayer{}, false
	}
	path, err := ResolveGlobalFilePath(dataDir, global.File)
	if err != nil {
		return EffectiveLayer{}, false
	}
	return EffectiveLayer{
		FromSkin: false,
		CacheKey: "global:" + global.File,
		FilePath: path,
		Fit:      NormalizeFit(global.Fit),
		Strength: NormalizeStrength(global.Strength),
		Effect:   NormalizeEffect(global.Effect),
	}, true
}

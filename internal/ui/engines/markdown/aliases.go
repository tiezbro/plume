// aliases.go 透传 syntax、tail 与 spans 原子子包的公开类型与函数，并提供本地图片安全路径解析与降采样解码辅助。
package markdown

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/engines/markdown/spans"
	"plume/internal/ui/engines/markdown/syntax"
	"plume/internal/ui/engines/markdown/tail"
)

// BlockKindMask 返回指定 parser.Kind 集合对应的 Options.BlockKinds 位掩码。
func BlockKindMask(kinds ...parser.Kind) uint32 {
	var mask uint32
	for _, k := range kinds {
		if k >= 0 && k < 32 {
			mask |= 1 << uint(k)
		}
	}
	return mask
}

type (
	Theme            = syntax.Theme
	Color            = syntax.Color
	HeadingStyle     = syntax.HeadingStyle
	Reveal           = syntax.Reveal
	RevealUnit       = syntax.RevealUnit
	StreamEffectKind = syntax.StreamEffectKind
	StreamUnitKind   = syntax.StreamUnitKind
	SoftEdgeParams   = syntax.SoftEdgeParams
	DecodeParams     = syntax.DecodeParams
	PixelTrailParams = syntax.PixelTrailParams
	BlurInParams     = syntax.BlurInParams
	RiseParams       = syntax.RiseParams
	StreamTextConfig = syntax.StreamTextConfig
	InlineObject     = syntax.InlineObject
	HTMLAlign        = syntax.HTMLAlign
	HTMLContainer    = syntax.HTMLContainer
	HTMLDetails      = syntax.HTMLDetails
	revealState      = syntax.RevealState
	revealMark       = syntax.RevealMark
	para             = spans.Para
	piece            = spans.Piece
	spanStyle        = spans.Style
	spanBuilder      = spans.Builder
	runMark          = spans.RunMark
	mathObject       = spans.MathObject
)

const (
	ByWord                 = syntax.ByWord
	ByCharacter            = syntax.ByCharacter
	BySentence             = syntax.BySentence
	ByLine                 = syntax.ByLine
	ByParagraph            = syntax.ByParagraph
	AtOnce                 = syntax.AtOnce
	StreamEffectSoftEdge   = syntax.StreamEffectSoftEdge
	StreamEffectDecode     = syntax.StreamEffectDecode
	StreamEffectPixelTrail = syntax.StreamEffectPixelTrail
	StreamEffectBlurIn     = syntax.StreamEffectBlurIn
	StreamEffectRise       = syntax.StreamEffectRise
	StreamUnitLetter       = syntax.StreamUnitLetter
	StreamUnitWord         = syntax.StreamUnitWord
	StreamUnitPhrase       = syntax.StreamUnitPhrase
	StreamWaitBrand        = syntax.StreamWaitBrand
	StreamWaitOrb          = syntax.StreamWaitOrb
	StreamWaitRose         = syntax.StreamWaitRose
	StreamWaitOrbit        = syntax.StreamWaitOrbit
	StreamWaitPulse        = syntax.StreamWaitPulse
	HTMLAlignNone          = syntax.HTMLAlignNone
	HTMLAlignLeft          = syntax.HTMLAlignLeft
	HTMLAlignCenter        = syntax.HTMLAlignCenter
	HTMLAlignRight         = syntax.HTMLAlignRight
	linkIconJoiner         = spans.LinkIconJoiner
)

var (
	DefaultTheme            = syntax.DefaultTheme
	DefaultReveal           = syntax.DefaultReveal
	AllStreamEffects        = syntax.AllStreamEffects
	AllStreamUnits          = syntax.AllStreamUnits
	AllStreamWaitIndicators = syntax.AllStreamWaitIndicators
	DefaultSoftEdgeParams   = syntax.DefaultSoftEdgeParams
	DefaultDecodeParams     = syntax.DefaultDecodeParams
	DefaultPixelTrailParams = syntax.DefaultPixelTrailParams
	DefaultBlurInParams     = syntax.DefaultBlurInParams
	DefaultRiseParams       = syntax.DefaultRiseParams
	DefaultStreamTextConfig = syntax.DefaultStreamTextConfig
	NormalizeStreamEffect   = syntax.NormalizeStreamEffect
	NormalizeWaitIndicator  = syntax.NormalizeWaitIndicator
	ParseHTMLContainer      = syntax.ParseHTMLContainer
	ParseHTMLDetails        = syntax.ParseHTMLDetails
	IsPlausibleFileCode     = syntax.IsPlausibleFileCode
	SplitFilePathAndLine    = syntax.SplitFilePathAndLine
	FormatPathWithLine      = syntax.FormatPathWithLine

	resolve            = syntax.Resolve
	detailsOpenDelta   = syntax.DetailsOpenDelta
	stringsForLocale   = syntax.StringsForLocale
	alertIcon          = syntax.AlertIcon
	codeLanguage       = syntax.CodeLanguage
	linePad            = syntax.LinePad
	isEscapable        = syntax.IsEscapable
	isAlnum            = syntax.IsAlnum
	completeStreamTail = tail.CompleteStreamTail
	codeStart          = spans.CodeStart
	itoa               = spans.Itoa
	imagesOnly         = spans.ImagesOnly
	stripEmoji         = spans.StripEmoji
	appendCodeSpan     = spans.AppendCodeSpan
	chunkFading        = spans.ChunkFading
)

func checkRegularImageFile(resolved string) (string, error) {
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxMarkdownImageBytes {
		return "", os.ErrPermission
	}
	return resolved, nil
}

// FileImagePath 解析 dir 内的相对图片路径并执行防穿越、软链逃逸与常规文件/大小校验。
func FileImagePath(dir, rawURL string) (string, error) {
	if dir == "" || strings.Contains(rawURL, "://") || strings.HasPrefix(rawURL, "data:") {
		return "", os.ErrNotExist
	}
	baseAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if resolved, evalErr := filepath.EvalSymlinks(baseAbs); evalErr == nil {
		baseAbs = resolved
	}
	raw := filepath.FromSlash(strings.TrimPrefix(rawURL, "file:"))
	if filepath.IsAbs(raw) {
		return "", os.ErrPermission
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(filepath.Join(baseAbs, raw)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(baseAbs, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", os.ErrPermission
	}
	return checkRegularImageFile(resolved)
}

// LocalFileImagePath 解析本机图片路径（相对路径、绝对路径、~/、file:// 与本机软链），
// 经 validate 安全校验后确认其为 ≤20 MiB 常规文件。
func LocalFileImagePath(dir, rawURL string, validate func(path string) error) (string, error) {
	cand := strings.TrimSpace(rawURL)
	if cand == "" || strings.HasPrefix(cand, "data:") || isRemoteImageURL(cand) {
		return "", os.ErrNotExist
	}
	if strings.HasPrefix(strings.ToLower(cand), "file:") {
		if u, err := url.Parse(cand); err == nil && u.Scheme == "file" {
			cand = u.Path
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				cand = "//" + u.Host + u.Path
			}
		} else {
			cand = strings.TrimPrefix(cand, "file:")
		}
	} else if strings.Contains(cand, "://") {
		return "", os.ErrNotExist
	}
	if strings.HasPrefix(cand, "~/") || strings.HasPrefix(cand, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cand = filepath.Join(home, cand[2:])
		}
	}
	cand = filepath.FromSlash(cand)
	if !filepath.IsAbs(cand) {
		if dir == "" {
			return "", os.ErrNotExist
		}
		baseAbs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		cand = filepath.Join(baseAbs, cand)
	}
	cand = filepath.Clean(cand)
	if validate != nil && validate(cand) != nil {
		return "", os.ErrPermission
	}
	resolved, err := filepath.EvalSymlinks(cand)
	if err != nil {
		return "", err
	}
	if validate != nil && validate(resolved) != nil {
		return "", os.ErrPermission
	}
	return checkRegularImageFile(resolved)
}

// DecodeScaledBitmap 校验图片维度安全性并按 1600px Retina 清晰档位降采样解码，
// 防止 4K/8K 高清图全分辨率硬解撑爆内存与 GPU 纹理带宽。
func DecodeScaledBitmap(data []byte) (*ui.Bitmap, error) {
	if len(data) == 0 || len(data) > maxMarkdownImageBytes {
		return nil, os.ErrInvalid
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxMarkdownImageDim || cfg.Height > maxMarkdownImageDim || int64(cfg.Width)*int64(cfg.Height) > maxMarkdownImagePixels {
			return nil, os.ErrPermission
		}
	}
	return ui.DecodeBitmapScaled(data, maxMarkdownImageSide)
}

func estimateImageSourceBytes(src ui.ImageSource) int64 {
	if src == nil {
		return 0
	}
	if w, h := ui.ImageSize(src); w > 0 && h > 0 {
		return int64(w) * int64(h) * 4
	}
	return 64 * 1024
}

func decodeLocalImageFile(resolved string) (ui.ImageSource, error) {
	f, err := os.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxMarkdownImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMarkdownImageBytes {
		return nil, os.ErrPermission
	}
	if strings.EqualFold(filepath.Ext(resolved), ".svg") {
		return ui.ParseSVG(data)
	}
	return DecodeScaledBitmap(data)
}

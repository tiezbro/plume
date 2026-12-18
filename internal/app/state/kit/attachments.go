// attachments.go 提供对齐 Electron 版的附件门类识别、二进制嗅探、占位名编号与图标映射纯函数。
// 本文件不依赖 internal/app/state，供 desktop/media、chat/composer 与 shell 零环复用。
package kit

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// AttachmentKind 标识附件的 13 种语义门类（与 Electron file-kind.ts 一一对应）。
type AttachmentKind string

const (
	AttachmentKindImage      AttachmentKind = "image"
	AttachmentKindVideo      AttachmentKind = "video"
	AttachmentKindAudio      AttachmentKind = "audio"
	AttachmentKindPDF        AttachmentKind = "pdf"
	AttachmentKindWord       AttachmentKind = "word"
	AttachmentKindExcel      AttachmentKind = "excel"
	AttachmentKindPowerPoint AttachmentKind = "powerpoint"
	AttachmentKindArchive    AttachmentKind = "archive"
	AttachmentKindDesign     AttachmentKind = "design"
	AttachmentKindFont       AttachmentKind = "font"
	AttachmentKindBinary     AttachmentKind = "binary"
	AttachmentKindText       AttachmentKind = "text"
	AttachmentKindFolder     AttachmentKind = "folder"
)

// MaxAttachmentBatchCount 限制单次拖入或文件选择批量附加的最大文件数（对齐 Electron MAX_FILES）。
const MaxAttachmentBatchCount = 8

var attachmentKindByExt = map[string]AttachmentKind{
	"png": AttachmentKindImage, "jpg": AttachmentKindImage, "jpeg": AttachmentKindImage,
	"gif": AttachmentKindImage, "webp": AttachmentKindImage, "bmp": AttachmentKindImage,
	"svg": AttachmentKindImage, "avif": AttachmentKindImage, "heic": AttachmentKindImage,
	"ico": AttachmentKindImage, "tiff": AttachmentKindImage, "tif": AttachmentKindImage,

	"mp4": AttachmentKindVideo, "mov": AttachmentKindVideo, "avi": AttachmentKindVideo,
	"mkv": AttachmentKindVideo, "webm": AttachmentKindVideo, "flv": AttachmentKindVideo,
	"wmv": AttachmentKindVideo, "m4v": AttachmentKindVideo, "mpeg": AttachmentKindVideo,
	"mpg": AttachmentKindVideo, "3gp": AttachmentKindVideo, "m2ts": AttachmentKindVideo,

	"mp3": AttachmentKindAudio, "wav": AttachmentKindAudio, "flac": AttachmentKindAudio,
	"aac": AttachmentKindAudio, "ogg": AttachmentKindAudio, "m4a": AttachmentKindAudio,
	"wma": AttachmentKindAudio, "opus": AttachmentKindAudio, "aiff": AttachmentKindAudio,

	"pdf": AttachmentKindPDF,

	"doc": AttachmentKindWord, "docx": AttachmentKindWord, "rtf": AttachmentKindWord,
	"odt": AttachmentKindWord, "pages": AttachmentKindWord,

	"xls": AttachmentKindExcel, "xlsx": AttachmentKindExcel, "xlsm": AttachmentKindExcel,
	"xlsb": AttachmentKindExcel, "ods": AttachmentKindExcel, "numbers": AttachmentKindExcel,
	"csv": AttachmentKindExcel, "tsv": AttachmentKindExcel,

	"ppt": AttachmentKindPowerPoint, "pptx": AttachmentKindPowerPoint,
	"odp": AttachmentKindPowerPoint, "key": AttachmentKindPowerPoint,

	"zip": AttachmentKindArchive, "rar": AttachmentKindArchive, "7z": AttachmentKindArchive,
	"tar": AttachmentKindArchive, "gz": AttachmentKindArchive, "bz2": AttachmentKindArchive,
	"xz": AttachmentKindArchive, "dmg": AttachmentKindArchive, "iso": AttachmentKindArchive,
	"jar": AttachmentKindArchive, "war": AttachmentKindArchive,

	"ttf": AttachmentKindFont, "otf": AttachmentKindFont, "woff": AttachmentKindFont,
	"woff2": AttachmentKindFont, "eot": AttachmentKindFont,

	"exe": AttachmentKindBinary, "dll": AttachmentKindBinary, "so": AttachmentKindBinary,
	"dylib": AttachmentKindBinary, "bin": AttachmentKindBinary, "node": AttachmentKindBinary,
	"class": AttachmentKindBinary, "pyc": AttachmentKindBinary, "wasm": AttachmentKindBinary,
	"db": AttachmentKindBinary, "sqlite": AttachmentKindBinary, "sqlite3": AttachmentKindBinary,

	"psd": AttachmentKindDesign, "ai": AttachmentKindDesign, "sketch": AttachmentKindDesign,
	"fig": AttachmentKindDesign, "xd": AttachmentKindDesign, "afdesign": AttachmentKindDesign,
	"blend": AttachmentKindDesign,
}

var placeholderStemRE = regexp.MustCompile(`(?i)^(image|photo|picture|screenshot|screen[\s_-]?shot|clipboard|pasted[\s_-]?image|untitled)([\s_-]*\(?\d+\)?)?$`)

func lowerExtNoDot(name string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot >= len(base)-1 {
		return ""
	}
	return base[dot+1:]
}

// DetectAttachmentKind 先按扩展名、再按 MIME 推断附件门类；无法识别的默认视为文本（读取前仍会经 LooksBinary 复核）。
func DetectAttachmentKind(name, mimeType string) AttachmentKind {
	if kind, ok := attachmentKindByExt[lowerExtNoDot(name)]; ok {
		return kind
	}
	mime := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(mime, "image/"):
		return AttachmentKindImage
	case strings.HasPrefix(mime, "video/"):
		return AttachmentKindVideo
	case strings.HasPrefix(mime, "audio/"):
		return AttachmentKindAudio
	case strings.HasPrefix(mime, "font/"):
		return AttachmentKindFont
	case mime == "application/pdf":
		return AttachmentKindPDF
	case strings.Contains(mime, "wordprocessing") || mime == "application/msword":
		return AttachmentKindWord
	case strings.Contains(mime, "spreadsheet") || mime == "application/vnd.ms-excel":
		return AttachmentKindExcel
	case strings.Contains(mime, "presentation") || mime == "application/vnd.ms-powerpoint":
		return AttachmentKindPowerPoint
	case strings.Contains(mime, "zip") || strings.Contains(mime, "compressed") || strings.Contains(mime, "tar"):
		return AttachmentKindArchive
	case strings.HasPrefix(mime, "text/") || strings.Contains(mime, "json") || strings.Contains(mime, "xml") || strings.Contains(mime, "javascript"):
		return AttachmentKindText
	default:
		return AttachmentKindText
	}
}

// IsReadableAsText 判断某附件门类是否可直接按 UTF-8 文本读取进提示词（csv/tsv 图标属表格但内容可读）。
func IsReadableAsText(kind AttachmentKind, name string) bool {
	if kind == AttachmentKindText {
		return true
	}
	ext := lowerExtNoDot(name)
	return ext == "csv" || ext == "tsv"
}

// LooksBinary 抽样检查前 8 KiB：出现 NUL 字节或非法 C0 控制字符占比 > 5% 时判定为二进制。
func LooksBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	suspicious := 0
	for _, b := range sample {
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			suspicious++
		}
	}
	return float64(suspicious)/float64(len(sample)) > 0.05
}

// IsPlaceholderFileName 判断文件名是否属于无辨识度占位名（如 image.png、screenshot、剪贴板图片等）。
func IsPlaceholderFileName(name, clipboardBase string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return true
	}
	stem := trimmed
	if dot := strings.LastIndexByte(trimmed, '.'); dot > 0 {
		stem = trimmed[:dot]
	}
	if clipboardBase != "" && (trimmed == clipboardBase || stem == clipboardBase) {
		return true
	}
	return placeholderStemRE.MatchString(stem)
}

// AttachmentKindLabel 返回门类的本地化展示名称。
func AttachmentKindLabel(m locales.Messages, kind AttachmentKind) string {
	switch kind {
	case AttachmentKindImage:
		return m.FileKindImage()
	case AttachmentKindVideo:
		return m.FileKindVideo()
	case AttachmentKindAudio:
		return m.FileKindAudio()
	case AttachmentKindPDF:
		return m.FileKindPdf()
	case AttachmentKindWord:
		return m.FileKindWord()
	case AttachmentKindExcel:
		return m.FileKindSpreadsheet()
	case AttachmentKindPowerPoint:
		return m.FileKindSlides()
	case AttachmentKindArchive:
		return m.FileKindArchive()
	case AttachmentKindDesign:
		return m.FileKindDesign()
	case AttachmentKindFont:
		return m.FileKindFont()
	case AttachmentKindBinary:
		return m.FileKindBinary()
	case AttachmentKindFolder:
		return m.FileKindFolder()
	default:
		return m.FileKindText()
	}
}

// AttachmentDisplayName 计算附件在正文内联芯片里的展示名：
// 图片一律按同门类序号称呼（图片 1 / Image 1），无意义占位名同样让位给序号，其余本地文件保留原名。
func AttachmentDisplayName(name string, kind AttachmentKind, kindIndex int, m locales.Messages) string {
	if kindIndex < 1 {
		kindIndex = 1
	}
	if kind == AttachmentKindImage || IsPlaceholderFileName(name, m.AttachClipboardName()) {
		return fmt.Sprintf("%s %d", AttachmentKindLabel(m, kind), kindIndex)
	}
	return name
}

// AttachmentIconAndColor 返回正文芯片前缀图标与语义颜色：
// 源代码/配置扩展名优先使用精确代码图标色，其余按 Electron 13 种门类约定色呈现。
func AttachmentIconAndColor(name string, kind AttachmentKind, p theme.Palette) (*ui.SVG, s.Color) {
	if kind == AttachmentKindFolder {
		return icons.Folder, theme.FolderIconColor(p.DarkMix)
	}
	if kind == AttachmentKindText {
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".rs", ".css", ".scss", ".less", ".html", ".htm", ".xml":
			return icons.FileCode, theme.FileExtColor(ext, p)
		case ".json", ".jsonc", ".yaml", ".yml", ".toml":
			return icons.FileJson, theme.FileExtColor(ext, p)
		case ".sh", ".bash", ".zsh":
			return icons.Terminal, theme.FileExtColor(ext, p)
		case ".md", ".mdx", ".txt":
			return icons.FileText, theme.FileExtColor(ext, p)
		}
		return icons.File, theme.AttachmentKindColor(string(kind), p)
	}
	col := theme.AttachmentKindColor(string(kind), p)
	switch kind {
	case AttachmentKindImage:
		return icons.Image, col
	case AttachmentKindVideo:
		return icons.Film, col
	case AttachmentKindAudio:
		return icons.Music, col
	case AttachmentKindPDF, AttachmentKindWord:
		return icons.FileText, col
	case AttachmentKindExcel:
		return icons.FileSpreadsheet, col
	case AttachmentKindPowerPoint:
		return icons.Presentation, col
	case AttachmentKindArchive:
		return icons.FileArchive, col
	case AttachmentKindDesign:
		return icons.Palette, col
	case AttachmentKindFont:
		return icons.FileType, col
	case AttachmentKindBinary:
		return icons.Binary, col
	default:
		return icons.File, col
	}
}

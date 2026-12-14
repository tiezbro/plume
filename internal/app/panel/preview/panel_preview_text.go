// panel_preview_text.go 负责文本/大文本流式首尾窗口读取、二进制嗅探、UTF-8 边界对齐与超长行高亮保护。
package preview

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/ui/engines/markdown"
)

const (
	previewBinarySniffBytes      = 8192
	previewMaxHighlightLineBytes = 4096
	previewMdChunkMinBytes       = 8 * 1024
	previewMdLargeBytes          = 48 * 1024
	previewMdChunkMinBlocks      = 8
	previewMdChunkTargetWeight   = 1
)

// previewMarkdownOverscan 根据文档体积返回虚拟列表预挂块数，在平滑高速首次滚动与 120fps 拖拽重排之间取得平衡。
func previewMarkdownOverscan(docBytes int) int {
	if docBytes >= previewMdLargeBytes {
		return 3
	}
	return 2
}

// previewMarkdownWrapCode 决定 Markdown 预览代码块是否软折行：超大文档默认横向滚动以避开高亮 Spans 的 CoreText/ICU 断行尖刺。
func previewMarkdownWrapCode(docBytes int) bool {
	return docBytes < previewMdLargeBytes
}

// preparePreviewMarkdown 对达到阈值的大型 Markdown 预拆分为顶层块文档，供 ui.List 虚拟化渲染。
func preparePreviewMarkdown(src string) *markdown.PreparedDocument {
	if len(src) < previewMdChunkMinBytes {
		return nil
	}
	prep := markdown.PrepareDocument(src, parser.Default|parser.ExtDollarMath, previewMdChunkMinBytes, previewMdChunkMinBlocks, previewMdChunkTargetWeight)
	if prep == nil || prep.ChunkCount() <= 1 {
		return nil
	}
	return prep
}

type textPreviewResult struct {
	Text       string
	Binary     bool
	Truncated  bool
	Slice      TextSlice
	ShownBytes int64
	ActualSize int64
}

func readFileLimited(filePath string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func isBinaryBytes(raw []byte) bool {
	if bytes.IndexByte(raw[:min(len(raw), previewBinarySniffBytes)], 0) >= 0 {
		return true
	}
	return !utf8.Valid(raw)
}

func readTextPreview(filePath string, slice TextSlice, forceFull bool) (textPreviewResult, error) {
	return readTextPreviewWithLimits(
		filePath,
		slice,
		forceFull,
		MaxPreviewFileBytes,
		MaxPreviewForceFullTextBytes,
		PreviewLargeTextSliceBytes,
	)
}

func readTextPreviewWithLimits(
	filePath string,
	slice TextSlice,
	forceFull bool,
	defaultMaxBytes, forceFullMaxBytes, sliceBytes int64,
) (textPreviewResult, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return textPreviewResult{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return textPreviewResult{}, err
	}
	actualSize := info.Size()

	if actualSize <= defaultMaxBytes || (forceFull && actualSize <= forceFullMaxBytes) {
		limit := defaultMaxBytes
		if forceFull {
			limit = forceFullMaxBytes
		}
		raw, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return textPreviewResult{}, err
		}
		if int64(len(raw)) <= limit {
			if isBinaryBytes(raw) {
				return textPreviewResult{Binary: true, ActualSize: int64(len(raw))}, nil
			}
			return textPreviewResult{
				Text:       string(raw),
				Truncated:  false,
				Slice:      SliceFull,
				ShownBytes: int64(len(raw)),
				ActualSize: int64(len(raw)),
			}, nil
		}
		// 文件在读取期间并发增长超过限额时，刷新最新体积并无缝回落流式窗口。
		if curInfo, statErr := f.Stat(); statErr == nil && curInfo.Size() > actualSize {
			actualSize = curInfo.Size()
		} else if int64(len(raw)) > actualSize {
			actualSize = int64(len(raw))
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return textPreviewResult{}, err
		}
	}

	return readLargeTextWindowFromFile(f, actualSize, slice, sliceBytes)
}

func readLargeTextWindowFromFile(f *os.File, actualSize int64, slice TextSlice, sliceBytes int64) (textPreviewResult, error) {
	if slice != SliceTail {
		slice = SliceHead
	}

	// 先探测文件头 8 KiB：避免把带有纯 ASCII 尾部的二进制归档或可执行文件误判成文本。
	sniffBuf := make([]byte, previewBinarySniffBytes)
	sniffN, sniffErr := io.ReadFull(f, sniffBuf)
	if sniffErr != nil && sniffErr != io.EOF && sniffErr != io.ErrUnexpectedEOF {
		return textPreviewResult{}, sniffErr
	}
	headSniff := sniffBuf[:sniffN]
	headCheck := headSniff
	if sniffN == previewBinarySniffBytes && int64(sniffN) < actualSize {
		headCheck = trimUTF8TrailingFragment(headSniff)
	}
	if bytes.IndexByte(headSniff, 0) >= 0 || !utf8.Valid(headCheck) {
		return textPreviewResult{Binary: true, ActualSize: actualSize}, nil
	}

	if slice == SliceTail {
		return readLargeTextTail(f, actualSize, sliceBytes)
	}
	return readLargeTextHead(f, headSniff, actualSize, sliceBytes)
}

func readLargeTextHead(f *os.File, headSniff []byte, actualSize, sliceBytes int64) (textPreviewResult, error) {
	remain := sliceBytes - int64(len(headSniff))
	buf := make([]byte, 0, sliceBytes)
	buf = append(buf, headSniff...)
	if remain > 0 {
		rest, err := io.ReadAll(io.LimitReader(f, remain))
		if err != nil {
			return textPreviewResult{}, err
		}
		buf = append(buf, rest...)
	}

	truncated := int64(len(buf)) < actualSize
	window := buf
	if truncated {
		window = trimUTF8TrailingFragment(buf)
	}
	if bytes.IndexByte(window, 0) >= 0 || !utf8.Valid(window) {
		return textPreviewResult{Binary: true, ActualSize: actualSize}, nil
	}
	if truncated {
		// 若后半段存在换行符则对齐到完整行尾；遇到压缩单行文件不强行裁空。
		if idx := bytes.LastIndexByte(window, '\n'); idx >= len(window)/2 {
			window = window[:idx+1]
		}
	}
	outSlice := SliceHead
	if !truncated {
		outSlice = SliceFull
	}
	return textPreviewResult{
		Text:       string(window),
		Truncated:  truncated,
		Slice:      outSlice,
		ShownBytes: int64(len(window)),
		ActualSize: actualSize,
	}, nil
}

func readLargeTextTail(f *os.File, actualSize, sliceBytes int64) (textPreviewResult, error) {
	// 实时按句柄末尾定位，避免日志持续追加或轮转缩短时读偏或读空。
	endPos, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return textPreviewResult{}, err
	}
	actualSize = endPos
	offset := max(int64(0), endPos-sliceBytes)
	readStart := offset
	needPrevByte := offset > 0
	if needPrevByte {
		readStart = offset - 1
	}
	if _, err := f.Seek(readStart, io.SeekStart); err != nil {
		return textPreviewResult{}, err
	}
	want := sliceBytes
	if needPrevByte {
		want++
	}
	buf, err := io.ReadAll(io.LimitReader(f, want))
	if err != nil {
		return textPreviewResult{}, err
	}
	if needPrevByte && len(buf) == 0 {
		// 并发轮转把文件缩短到 offset 之前：刷新长度并回退从头读取当前内容。
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return textPreviewResult{}, err
		}
		buf, err = io.ReadAll(io.LimitReader(f, sliceBytes))
		if err != nil {
			return textPreviewResult{}, err
		}
		actualSize = int64(len(buf))
		offset = 0
		needPrevByte = false
	}

	window := buf
	prevWasNewline := false
	if needPrevByte && len(buf) > 0 {
		prevWasNewline = buf[0] == '\n'
		window = buf[1:]
	}
	if offset > 0 && !prevWasNewline {
		window = trimUTF8LeadingFragment(window)
		// 仅在偏移落于行中且前半段存在换行符时跳过首残行；偏移恰在行首时不丢有效首行。
		if idx := bytes.IndexByte(window, '\n'); idx >= 0 && idx < len(window)/2 && idx+1 < len(window) {
			window = window[idx+1:]
		}
	}
	if bytes.IndexByte(window, 0) >= 0 || !utf8.Valid(window) {
		return textPreviewResult{Binary: true, ActualSize: actualSize}, nil
	}
	truncated := offset > 0
	outSlice := SliceTail
	if !truncated {
		outSlice = SliceFull
	}
	return textPreviewResult{
		Text:       string(window),
		Truncated:  truncated,
		Slice:      outSlice,
		ShownBytes: int64(len(window)),
		ActualSize: actualSize,
	}, nil
}

// trimUTF8TrailingFragment 仅剥离因按字节截断落在末尾的合法未闭合 UTF-8 多字节前缀，不吞掉 0xFF 等非法字节。
func trimUTF8TrailingFragment(b []byte) []byte {
	if len(b) == 0 || utf8.Valid(b) {
		return b
	}
	maxTrim := min(3, len(b))
	for trim := 1; trim <= maxTrim; trim++ {
		tail := b[len(b)-trim:]
		if isIncompleteUTF8Prefix(tail) && utf8.Valid(b[:len(b)-trim]) {
			return b[:len(b)-trim]
		}
	}
	return b
}

func isIncompleteUTF8Prefix(p []byte) bool {
	if len(p) == 0 || len(p) > 3 {
		return false
	}
	b0 := p[0]
	isCont := func(c byte) bool { return c >= 0x80 && c <= 0xBF }
	switch {
	case b0 >= 0xC2 && b0 <= 0xDF:
		return len(p) == 1
	case b0 >= 0xE0 && b0 <= 0xEF:
		if len(p) == 1 {
			return true
		}
		if len(p) > 2 {
			return false
		}
		switch b0 {
		case 0xE0:
			return p[1] >= 0xA0 && p[1] <= 0xBF
		case 0xED:
			return p[1] >= 0x80 && p[1] <= 0x9F
		default:
			return isCont(p[1])
		}
	case b0 >= 0xF0 && b0 <= 0xF4:
		if len(p) == 1 {
			return true
		}
		switch b0 {
		case 0xF0:
			if p[1] < 0x90 || p[1] > 0xBF {
				return false
			}
		case 0xF4:
			if p[1] < 0x80 || p[1] > 0x8F {
				return false
			}
		default:
			if !isCont(p[1]) {
				return false
			}
		}
		return len(p) == 2 || isCont(p[2])
	default:
		return false
	}
}

// trimUTF8LeadingFragment 剥离因 Seek 切在多字节字符中间而落在切片开头的残缺 UTF-8 续字节（最多 3 字节）。
func trimUTF8LeadingFragment(b []byte) []byte {
	skip := 0
	for skip < len(b) && skip < 3 && (b[skip]&0xC0) == 0x80 {
		skip++
	}
	return b[skip:]
}

func buildPreviewEditorBuffer(filePath, text string) *editor.Buffer {
	buf := editor.NewBuffer(text)
	if !hasLongLine(text, previewMaxHighlightLineBytes) {
		if lang := editor.LanguageFor(filepath.Base(filePath)); lang != nil {
			buf.SetLanguage(lang)
		}
	}
	return buf
}

func jumpEditorToLine(ed *editor.State, text string, line int) {
	if ed == nil || line <= 0 {
		return
	}
	cur := 1
	start := 0
	for i := 0; i < len(text) && cur < line; i++ {
		if text[i] == '\n' {
			cur++
			start = i + 1
		}
	}
	if cur < line {
		return
	}
	end := start
	for end < len(text) && text[end] != '\n' {
		end++
	}
	ed.Select(start, end)
}

func hasLongLine(text string, maxLineBytes int) bool {
	if maxLineBytes <= 0 {
		return false
	}
	lineLen := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lineLen = 0
			continue
		}
		lineLen++
		if lineLen > maxLineBytes {
			return true
		}
	}
	return false
}

// clipboard_message.go 实现带图用户消息的多格式剪贴板构造（纯单图 PNG、纯多图 FileList+PNG、图文混排 Text+HTML+私有载荷）及应用内安全粘贴还原。
package media

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

// PlumeMessageClipboardFormat 是 Plume 应用内无损复制粘贴图文消息的私有剪贴板 MIME 格式。
const PlumeMessageClipboardFormat transfer.Format = "application/x-plume-message+json"

const (
	clipboardMessagePayloadVersion = 1
	// 限制写入 text/html data URI 的总原图字节上限（8 MiB），避免多张大图 base64 膨胀耗尽内存或触发剪贴板 64 MiB 限制。
	maxClipboardHTMLImageBytes = 8 * 1024 * 1024
)

// ClipboardMessagePayload 描述写入系统剪贴板的 Plume 图文消息载荷。
type ClipboardMessagePayload struct {
	Version int                       `json:"v"`
	Text    string                    `json:"text"`
	Images  []ClipboardImageReference `json:"images,omitempty"`
}

// ClipboardImageReference 描述剪贴板消息载荷中的单张图片元数据与 session-media 文件名引用。
type ClipboardImageReference struct {
	Label      string `json:"label,omitempty"`
	Name       string `json:"name,omitempty"`
	MediaType  string `json:"mediaType,omitempty"`
	MediaPath  string `json:"mediaPath,omitempty"`
	SourcePath string `json:"sourcePath,omitempty"`
}

type resolvedClipboardImage struct {
	index      int
	label      string
	name       string
	mediaType  string
	mediaPath  string
	sourcePath string
	absPath    string
	raw        []byte
}

// encodeImageBytesAsPNG 将已支持的位图字节规范化为 PNG；若本身即为合法 PNG 则直接复用原字节。
func encodeImageBytesAsPNG(raw []byte) ([]byte, error) {
	if http.DetectContentType(raw) == "image/png" {
		return raw, nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildMessageClipboardData 按纯单图 / 纯多图 / 图文混排三种形态构造系统剪贴板数据：
// - 纯单图：写入 image/png 与 Plume 私有载荷，不写伪文本占位符，便于外部软件与 Plume 直接出图；
// - 纯多图：写入原生 FileList/URIList，并在首项附带首图 PNG 与 Plume 私有载荷；
// - 图文混排：写入 text/plain、内嵌图片 data URI 的 text/html 与 Plume 私有载荷，不混写裸 image/png（避免外部聊天软件优先吃图丢字）。
func (a *view) buildMessageClipboardData(
	spoken string,
	images []llm.Content,
	fileRefs []llm.FileAttachment,
	rawText string,
	msgs locales.Messages,
) (transfer.Data, bool) {
	if len(images) == 0 {
		return transfer.Data{}, false
	}
	files := kit.ResolveSentAttachments(images, fileRefs, rawText, msgs)
	segs, hasChips := kit.SplitUserBubbleText(spoken, files)

	resolved := make([]resolvedClipboardImage, 0, len(images))
	for idx, img := range images {
		var sent kit.SentAttachment
		if idx < len(files) {
			sent = files[idx]
		}
		ri, ok := a.resolveClipboardImage(idx, img, sent)
		if ok {
			resolved = append(resolved, ri)
		}
	}
	if len(resolved) == 0 {
		return transfer.Data{}, false
	}

	pureImage := isPureImageSpoken(spoken, segs, hasChips)
	payloadText := spoken
	if pureImage {
		payloadText = ""
	}
	payloadJSON, err := marshalClipboardMessagePayload(payloadText, resolved)
	if err != nil {
		return transfer.Data{}, false
	}

	if pureImage {
		return buildPureImagesClipboardData(resolved, payloadJSON)
	}
	htmlDoc := buildMessageClipboardHTML(spoken, segs, hasChips, resolved)
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(spoken)),
		transfer.Bytes(transfer.HTML, []byte(htmlDoc)),
		transfer.Bytes(PlumeMessageClipboardFormat, payloadJSON),
	)), true
}

func (a *view) resolveClipboardImage(idx int, img llm.Content, sent kit.SentAttachment) (resolvedClipboardImage, bool) {
	mediaDir := a.mediaDir()
	relPath := strings.TrimSpace(img.Path)
	var raw []byte
	var absPath, safeMediaPath string

	if relPath != "" {
		fullPath := filepath.Join(mediaDir, filepath.Base(relPath))
		if filepath.IsAbs(relPath) {
			fullPath = filepath.Clean(relPath)
		} else if isSafeSessionMediaName(relPath) {
			safeMediaPath = relPath
		}
		if b, ok := readSafeRegularImageFile(fullPath); ok {
			raw = b
			if abs, err := filepath.Abs(fullPath); err == nil {
				absPath = abs
			}
			if safeMediaPath == "" {
				if base := filepath.Base(fullPath); isSafeSessionMediaName(base) && filepath.Clean(filepath.Join(mediaDir, base)) == filepath.Clean(fullPath) {
					safeMediaPath = base
				}
			}
		}
	}
	if len(raw) == 0 && strings.TrimSpace(img.Data) != "" {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(img.Data)); err == nil &&
			len(decoded) > 0 && len(decoded) <= MaxImageAttachmentBytes {
			raw = decoded
		}
	}
	if len(raw) == 0 {
		return resolvedClipboardImage{}, false
	}

	name := strings.TrimSpace(img.Name)
	if name == "" {
		name = strings.TrimSpace(sent.Name)
	}
	label := strings.TrimSpace(sent.Label)
	if label == "" {
		label = strings.TrimSpace(img.Label)
	}
	if label == "" {
		label = name
	}
	mediaType := detectImageMediaType(raw, name)
	if mediaType == "" {
		mediaType = strings.ToLower(strings.TrimSpace(img.MediaType))
	}
	if extForImageMediaType(mediaType) == "" {
		return resolvedClipboardImage{}, false
	}
	return resolvedClipboardImage{
		index:      idx,
		label:      label,
		name:       name,
		mediaType:  mediaType,
		mediaPath:  safeMediaPath,
		sourcePath: strings.TrimSpace(img.SourcePath),
		absPath:    absPath,
		raw:        raw,
	}, true
}

func readSafeRegularImageFile(fullPath string) ([]byte, bool) {
	linfo, err := os.Lstat(fullPath)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 {
		return nil, false
	}
	if !linfo.Mode().IsRegular() || linfo.Size() <= 0 || linfo.Size() > MaxImageAttachmentBytes {
		return nil, false
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil || len(raw) == 0 || len(raw) > MaxImageAttachmentBytes {
		return nil, false
	}
	return raw, true
}

func isSafeSessionMediaName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`+"\x00") {
		return false
	}
	return filepath.Base(name) == name
}

func isPureImageSpoken(spoken string, segs []kit.SentTextSegment, hasChips bool) bool {
	if strings.TrimSpace(spoken) == "" {
		return true
	}
	if !hasChips || len(segs) == 0 {
		return false
	}
	sawImage := false
	for _, seg := range segs {
		if seg.File != nil {
			if !seg.File.IsImage {
				return false
			}
			sawImage = true
			continue
		}
		if strings.TrimSpace(seg.Text) != "" {
			return false
		}
	}
	return sawImage
}

func marshalClipboardMessagePayload(text string, resolved []resolvedClipboardImage) ([]byte, error) {
	refs := make([]ClipboardImageReference, 0, len(resolved))
	for _, item := range resolved {
		refs = append(refs, ClipboardImageReference{
			Label:      item.label,
			Name:       item.name,
			MediaType:  item.mediaType,
			MediaPath:  item.mediaPath,
			SourcePath: item.sourcePath,
		})
	}
	return json.Marshal(ClipboardMessagePayload{
		Version: clipboardMessagePayloadVersion,
		Text:    text,
		Images:  refs,
	})
}

func buildPureImagesClipboardData(resolved []resolvedClipboardImage, payloadJSON []byte) (transfer.Data, bool) {
	firstPNG, pngErr := encodeImageBytesAsPNG(resolved[0].raw)
	if len(resolved) == 1 {
		if pngErr != nil {
			return transfer.Data{}, false
		}
		return transfer.New(transfer.NewItem(
			transfer.Bytes(transfer.PNG, firstPNG),
			transfer.Bytes(PlumeMessageClipboardFormat, payloadJSON),
		)), true
	}

	absPaths := make([]string, 0, len(resolved))
	for _, item := range resolved {
		if item.absPath != "" {
			absPaths = append(absPaths, item.absPath)
		}
	}
	if len(absPaths) > 0 {
		if fileData, err := transfer.FileData(absPaths...); err == nil {
			items := fileData.Items()
			if len(items) > 0 {
				var firstReps []transfer.Representation
				for _, f := range items[0].Formats() {
					if b, readErr := items[0].Read(f); readErr == nil {
						firstReps = append(firstReps, transfer.Bytes(f, b))
					}
				}
				if pngErr == nil {
					firstReps = append(firstReps, transfer.Bytes(transfer.PNG, firstPNG))
				}
				firstReps = append(firstReps, transfer.Bytes(PlumeMessageClipboardFormat, payloadJSON))
				items[0] = transfer.NewItem(firstReps...)
				return transfer.New(items...), true
			}
		}
	}
	if pngErr != nil {
		return transfer.Data{}, false
	}
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.PNG, firstPNG),
		transfer.Bytes(PlumeMessageClipboardFormat, payloadJSON),
	)), true
}

func buildMessageClipboardHTML(spoken string, segs []kit.SentTextSegment, hasChips bool, resolved []resolvedClipboardImage) string {
	byIndex := make(map[int]resolvedClipboardImage, len(resolved))
	for _, item := range resolved {
		byIndex[item.index] = item
	}
	referenced := make(map[int]bool, len(resolved))
	if hasChips {
		for _, seg := range segs {
			if seg.File != nil && seg.File.IsImage {
				referenced[seg.File.ImageIndex] = true
			}
		}
	}

	budget := maxClipboardHTMLImageBytes
	writeImg := func(b *strings.Builder, item resolvedClipboardImage) bool {
		if len(item.raw) == 0 || len(item.raw) > budget || extForImageMediaType(item.mediaType) == "" {
			return false
		}
		budget -= len(item.raw)
		b.WriteString(`<img src="data:`)
		b.WriteString(item.mediaType)
		b.WriteString(";base64,")
		b.WriteString(base64.StdEncoding.EncodeToString(item.raw))
		b.WriteString(`" alt="`)
		b.WriteString(html.EscapeString(item.label))
		b.WriteString(`">`)
		return true
	}

	var out strings.Builder
	out.WriteString("<div>")
	var unrefBuf strings.Builder
	for _, item := range resolved {
		if referenced[item.index] {
			continue
		}
		writeImg(&unrefBuf, item)
	}
	if unrefBuf.Len() > 0 {
		out.WriteString("<p>")
		out.WriteString(unrefBuf.String())
		out.WriteString("</p>")
	}

	if hasChips {
		out.WriteString("<p>")
		for _, seg := range segs {
			if seg.File == nil {
				writeEscapedHTMLText(&out, seg.Text)
				continue
			}
			if seg.File.IsImage {
				if item, ok := byIndex[seg.File.ImageIndex]; ok && writeImg(&out, item) {
					continue
				}
			}
			out.WriteString(html.EscapeString("【" + seg.File.Label + "】"))
		}
		out.WriteString("</p>")
	} else if spoken != "" {
		out.WriteString("<p>")
		writeEscapedHTMLText(&out, spoken)
		out.WriteString("</p>")
	}
	out.WriteString("</div>")
	return out.String()
}

func writeEscapedHTMLText(b *strings.Builder, text string) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, line := range lines {
		if i > 0 {
			b.WriteString("<br>")
		}
		b.WriteString(html.EscapeString(line))
	}
}

// decodeClipboardMessage 解析并校验系统剪贴板中的 Plume 图文消息载荷，返回正文、有效图片附件与原芯片标签。
// 安全边界：因为剪贴板可被外部进程写入，所以此处仅允许指向本机 session-media 目录内的常规非软链图片文件。
func (a *view) decodeClipboardMessage(data transfer.Data) (text string, atts []state.PendingAttachment, oldLabels []string, ok bool) {
	if a == nil || a.composer == nil {
		return "", nil, nil, false
	}
	raw, err := data.Read(PlumeMessageClipboardFormat)
	if err != nil || len(raw) == 0 {
		return "", nil, nil, false
	}
	var payload ClipboardMessagePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", nil, nil, false
	}
	if payload.Version != clipboardMessagePayloadVersion || len(payload.Images) == 0 {
		return "", nil, nil, false
	}

	mediaDir := a.mediaDir()
	now := time.Now()
	atts = make([]state.PendingAttachment, 0, len(payload.Images))
	oldLabels = make([]string, 0, len(payload.Images))

	for _, ref := range payload.Images {
		mediaName := strings.TrimSpace(ref.MediaPath)
		if !isSafeSessionMediaName(mediaName) {
			continue
		}
		fullPath := filepath.Join(mediaDir, mediaName)
		linfo, err := os.Lstat(fullPath)
		if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() ||
			linfo.Size() <= 0 || linfo.Size() > MaxImageAttachmentBytes {
			continue
		}
		// 从磁盘文件头实测魔数，防止伪造剪贴板 JSON 将 session-media 中非图片导入文件冒充为图片附件。
		mediaType := http.DetectContentType(readFileHead(fullPath, 512))
		if extForImageMediaType(mediaType) == "" {
			continue
		}
		// 尽力刷新访问时间，避免后台媒体 GC 将刚粘贴复用的原图误判为过期孤儿。
		_ = os.Chtimes(fullPath, now, now)

		name := strings.TrimSpace(ref.Name)
		if name == "" {
			name = strings.TrimSpace(ref.Label)
		}
		if name == "" {
			name = locales.AttachClipboardName() + extForImageMediaType(mediaType)
		}
		srcPath := strings.TrimSpace(ref.SourcePath)
		if strings.ContainsRune(srcPath, '\x00') {
			srcPath = ""
		}
		a.composer.NextAttachmentID++
		atts = append(atts, state.PendingAttachment{
			Id:         fmt.Sprintf("att-%d", a.composer.NextAttachmentID),
			Name:       name,
			Kind:       kit.AttachmentKindImage,
			IsImage:    true,
			MediaType:  mediaType,
			MediaPath:  mediaName,
			SourcePath: srcPath,
		})
		oldLabels = append(oldLabels, strings.TrimSpace(ref.Label))
	}
	if len(atts) == 0 {
		return "", nil, nil, false
	}
	return payload.Text, atts, oldLabels, true
}

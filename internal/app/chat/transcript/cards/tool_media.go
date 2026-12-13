// tool_media.go 在工具卡片下方渲染工具结果图片缩略图（可点开看图器）与 MCP 落盘嵌入文档预览/打开卡片。
package cards

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/core/llm"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type mcpMediaDetails struct {
	ShownImages []mcpShownImage   `json:"shownImages,omitempty"`
	Documents   []mcpDocumentItem `json:"documents,omitempty"`
	Spill       *mcpSpillItem     `json:"spill,omitempty"`
}
type mcpShownImage struct {
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Path     string `json:"path,omitempty"`
}
type mcpDocumentItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
}
type mcpSpillItem struct {
	Address    string `json:"address"`
	Path       string `json:"path"`
	Characters int    `json:"characters"`
}
type toolMediaImage struct{ Title, Path, MediaType, Data string }

// BuildToolMediaStripForGroup 按工具组内调用 ID 精确匹配关联消息的 ToolImages，并渲染缩略图与 MCP 文档预览卡。
func BuildToolMediaStripForGroup(a *state.App, h *Host, view *state.SessionView, cp *state.ChatPane, sid, groupKey string, members []state.ToolGroupMember) {
	BuildToolMediaStripForGroupExcluding(a, h, view, cp, sid, groupKey, members, nil)
}

func inlineDataFingerprint(data string) string {
	n := len(data)
	if n <= 96 {
		return data
	}
	mid := n / 2
	return fmt.Sprintf("b%d:%s:%s:%s", n, data[:32], data[mid-16:mid+16], data[n-32:])
}

// ToolMediaStripSignature 为工具组关联媒体与文档生成 O(1) 轻量稳定签名，供外层 ui.DynamicOn 精确去重，
// 防止任意点击/弹层/滚动事件触发 DomainOverlays 导致正在按下的缩略图按钮被销毁重建。
func ToolMediaStripSignature(view *state.SessionView, members, handled []state.ToolGroupMember) string {
	msgImages := collectGroupMessageImages(view, members, handled)
	images, docs := collectToolMediaItems(members, msgImages)
	if len(images) == 0 && len(docs) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "i%d:d%d", len(images), len(docs))
	for _, img := range images {
		b.WriteByte('|')
		if img.Path != "" {
			b.WriteString(img.Path)
		} else if img.Data != "" {
			b.WriteString(inlineDataFingerprint(img.Data))
		}
	}
	for _, doc := range docs {
		b.WriteByte('#')
		b.WriteString(doc.ID)
	}
	return b.String()
}

// BuildToolMediaStripForGroupExcluding 按工具组匹配关联消息的 ToolImages，并排除已由插件卡片自绘的图片路径。
func BuildToolMediaStripForGroupExcluding(a *state.App, h *Host, view *state.SessionView, cp *state.ChatPane, sid, groupKey string, members, handled []state.ToolGroupMember) {
	msgImages := collectGroupMessageImages(view, members, handled)
	BuildToolMediaStrip(a, h, cp, sid, groupKey, members, msgImages)
}

func collectGroupMessageImages(view *state.SessionView, members, handled []state.ToolGroupMember) []llm.Content {
	if view == nil || len(members) == 0 {
		return nil
	}
	skip, callIDs := collectHandledPluginImagePaths(handled), map[string]bool{}
	for _, mb := range members {
		if mb.Call != nil && mb.Call.Id != "" {
			callIDs[mb.Call.Id] = true
		}
	}
	if len(callIDs) == 0 {
		return nil
	}
	var msgImages []llm.Content
	for _, m := range view.Messages {
		if m == nil || len(m.ToolImages) == 0 {
			continue
		}
		matched := false
		for _, tc := range m.ToolCalls {
			if tc != nil && callIDs[tc.Id] {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, img := range m.ToolImages {
			if ip := strings.TrimSpace(img.Path); ip != "" && (skip[ip] || skip[filepath.Base(ip)]) {
				continue
			}
			msgImages = append(msgImages, img)
		}
	}
	return msgImages
}

func collectHandledPluginImagePaths(members []state.ToolGroupMember) map[string]bool {
	if len(members) == 0 {
		return nil
	}
	skip := map[string]bool{}
	for _, mb := range members {
		if mb.Call == nil || len(mb.Call.Details) == 0 {
			continue
		}
		var det struct {
			Records []struct {
				MediaPath string `json:"mediaPath"`
			} `json:"records"`
			Paths []string `json:"paths"`
		}
		if json.Unmarshal(mb.Call.Details, &det) != nil {
			continue
		}
		for _, rec := range det.Records {
			if p := strings.TrimSpace(rec.MediaPath); p != "" {
				skip[p], skip[filepath.Base(p)] = true, true
			}
		}
		for _, p := range det.Paths {
			if clean := strings.TrimSpace(p); clean != "" {
				skip[clean], skip[filepath.Base(clean)] = true, true
			}
		}
	}
	return skip
}

// BuildToolMediaStrip 在工具组下方渲染工具结果图片缩略图与 MCP 嵌入文档预览卡；无媒体/文档时零开销返回。
func BuildToolMediaStrip(a *state.App, h *Host, cp *state.ChatPane, sid, groupKey string, members []state.ToolGroupMember, msgImages []llm.Content) {
	if a == nil {
		return
	}
	host := h.orEmpty()
	images, docs := collectToolMediaItems(members, msgImages)
	if len(images) == 0 && len(docs) == 0 {
		return
	}
	paneID, keyPrefix := "", "tmedia-"+groupKey
	if cp != nil {
		paneID, keyPrefix = cp.ID, cp.ScopedKey(keyPrefix)
	}
	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Padding(6, 0, 0, 0), s.Gap(6)).Children(func() {
		if len(images) > 0 {
			buildToolImageThumbRow(a, host, paneID, keyPrefix, images)
		}
		if len(docs) > 0 {
			buildToolDocumentCards(a, host, cp, sid, keyPrefix, docs)
		}
	})
}

func collectToolMediaItems(members []state.ToolGroupMember, msgImages []llm.Content) ([]toolMediaImage, []mcpDocumentItem) {
	seenImg := map[string]bool{}
	var images []toolMediaImage
	addImg := func(img toolMediaImage) {
		sig := img.Path
		if sig == "" && img.Data != "" {
			sig = inlineDataFingerprint(img.Data)
		}
		if sig == "" || seenImg[sig] {
			return
		}
		seenImg[sig] = true
		if img.Title == "" {
			if img.Path != "" {
				img.Title = filepath.Base(img.Path)
			} else {
				img.Title = "工具结果图片"
			}
		}
		images = append(images, img)
	}
	for _, img := range msgImages {
		addImg(toolMediaImage{Title: img.Name, Path: strings.TrimSpace(img.Path), MediaType: img.MediaType, Data: img.Data})
	}
	seenDoc := map[string]bool{}
	var docs []mcpDocumentItem
	for _, mb := range members {
		if mb.Call == nil || len(mb.Call.Details) == 0 {
			continue
		}
		var det mcpMediaDetails
		if json.Unmarshal(mb.Call.Details, &det) != nil {
			continue
		}
		for _, si := range det.ShownImages {
			addImg(toolMediaImage{Path: strings.TrimSpace(si.Path), MediaType: si.MimeType, Data: si.Data})
		}
		for _, doc := range det.Documents {
			if id := strings.TrimSpace(doc.ID); id != "" && !seenDoc[id] {
				seenDoc[id] = true
				docs = append(docs, doc)
			}
		}
	}
	return images, docs
}

func buildToolImageThumbRow(a *state.App, h *Host, paneID, keyPrefix string, images []toolMediaImage) {
	pal := theme.Reader()
	lbImages := make([]state.LightboxImage, len(images))
	for i, img := range images {
		lbImages[i] = state.LightboxImage{Title: img.Title, Path: img.Path, Data: img.Data, FromBubble: true}
	}
	c := ui.Current()
	ui.Row().Key(keyPrefix+"-imgs").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
		for idx, item := range images {
			img, imgIdx := item, idx
			var tileEl ui.Element
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     fmt.Sprintf("%s-img-%d", keyPrefix, idx),
				Label:   func() string { return img.Title },
				Tooltip: func() string { return img.Title },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusBtn,
				Width:   76,
				Height:  76,
				Justify: s.Center,
				Ref:     &tileEl,
				ExtraStyle: []s.Attr{
					s.BorderWidth(1), s.Overflow(s.Clip), theme.HoverOf(pal),
					s.Opacity(func() float32 {
						if anim.LightboxOwnsSource(c, img.Path) {
							return 0
						}
						return 1
					}),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.BorderColor(cur.Line), s.Background(cur.Card), s.Hover(s.BorderColor(cur.LineFloat), s.Opacity(0.92)))
					}),
				},
				OnClick: func() {
					if img.Path != "" || img.Data != "" {
						copied := append([]state.LightboxImage(nil), lbImages...)
						if imgIdx >= 0 && imgIdx < len(copied) && tileEl.Valid() {
							copied[imgIdx].OriginRect = tileEl.Bounds()
							copied[imgIdx].OriginRadius = pal.Peek().RBtn
						}
						a.OpenImageLightboxFor(paneID, copied, imgIdx)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					srcMemo := ui.NewMemo(func() ui.ImageSource {
						if src := resolveToolMediaImageSource(a, h, img); src != nil {
							return src
						}
						_ = a.Composer.MediaBitmaps.EnsureVersion().Get()
						return resolveToolMediaImageSource(a, h, img)
					})
					// 结构只取决于图片是否就绪，位图变化由 Image 的响应式绑定原地更新。
					ui.DynamicOn(func() bool { return srcMemo.Get() != nil }, func(ready bool) {
						if ready {
							ui.Image(srcMemo.Get).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
							return
						}
						ui.Icon(icons.Image).Style(s.Width(18), s.Height(18), s.TextColor(palMuted(pal)))
					})
				},
			})
		}
	})
}

func resolveToolMediaImageSource(a *state.App, h *Host, img toolMediaImage) ui.ImageSource {
	if h.MediaInlineThumbBitmapState != nil {
		src, _ := h.MediaInlineThumbBitmapState(img.Path, img.Data, img.MediaType, state.MediaThumbCardMax)
		return src
	}
	if img.Path != "" && !filepath.IsAbs(img.Path) && h.MediaThumbBitmapState != nil {
		if bmp, _ := h.MediaThumbBitmapState(img.Path, state.MediaThumbCardMax); bmp != nil {
			return bmp
		}
	}
	cacheKey := img.Path
	if cacheKey == "" && len(img.Data) > 0 {
		cacheKey = fmt.Sprintf("tmedia:%d:%s", len(img.Data), img.Data[:min(48, len(img.Data))])
	}
	if cacheKey != "" {
		if cached, ok := a.Composer.MediaBitmaps.Get(cacheKey); ok {
			return cached
		}
	}
	var raw []byte
	if img.Path != "" && filepath.IsAbs(img.Path) {
		if info, err := os.Stat(img.Path); err == nil && info.Mode().IsRegular() && info.Size() <= 10<<20 {
			raw, _ = os.ReadFile(img.Path)
		}
	} else if img.Data != "" {
		raw, _ = base64.StdEncoding.DecodeString(img.Data)
	}
	if len(raw) == 0 || !llm.IsImageDimensionsSafe(raw) {
		return nil
	}
	if strings.Contains(strings.ToLower(img.MediaType), "svg") || strings.EqualFold(filepath.Ext(img.Path), ".svg") {
		if svg, err := ui.ParseSVG(raw); err == nil {
			return svg
		}
	}
	if bmp, err := ui.DecodeBitmapScaled(raw, state.MediaThumbCardMax); err == nil && bmp != nil {
		if cacheKey != "" {
			a.Composer.MediaBitmaps.Put(cacheKey, bmp, 256)
		}
		return bmp
	}
	return nil
}
func buildToolDocumentCards(a *state.App, h *Host, cp *state.ChatPane, sid, keyPrefix string, docs []mcpDocumentItem) {
	pal := theme.Reader()
	curP, popoutPane := pal.Peek(), a.WindowPopoutPane()
	if popoutPane == nil && cp != nil && cp.IsPopout() {
		popoutPane = cp
	}
	ui.Column().Key(keyPrefix+"-docs").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		for idx, item := range docs {
			doc, rowKey := item, fmt.Sprintf("%s-doc-%d", keyPrefix, idx)
			name := strings.TrimSpace(doc.Name)
			if name == "" {
				name = doc.ID
			}
			sizeText, docPath := formatToolDocBytes(doc.Bytes), resolveMCPDocumentPath(a.DataDir, sid, doc.ID)
			row := ui.Row().Key(rowKey).Style(
				s.Width(s.Fill), s.MinHeight(34), s.Padding(5, 10), s.Gap(8), s.BorderWidth(1), s.Align(s.Center), theme.HoverOf(pal),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			)
			row.Children(func() {
				ui.Icon(icons.FileText).Style(s.Width(14), s.Height(14), s.TextColor(palAccent(pal)), s.Shrink(0))
				ui.Text(name).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(palInk(pal)), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(name)
				if sizeText != "" {
					ui.Text(sizeText).Style(s.FontSize(11.5), s.TextColor(palFaint(pal)), s.FontFeatures("tnum"), s.SingleLine(true), s.Shrink(0))
				}
				action.Button(action.ButtonSpec{
					Key:      rowKey + "-preview",
					Label:    func() string { return "预览" },
					Icon:     icons.Eye,
					IconSize: 12,
					Tone:     action.ToneGhost,
					Size:     action.SizeSM,
					OnClick: func() {
						if docPath == "" {
							a.PushToast(ui.Toast{Title: "文档快照不可用", Type: "warning"})
							return
						}
						if h.OpenFilePreview != nil {
							h.OpenFilePreview(docPath)
							focusMainFromPopoutPane(a, popoutPane)
						}
					},
				})
				action.IconButton(action.IconSpec{
					Key:        rowKey + "-open",
					Icon:       icons.ExternalLink,
					Label:      func() string { return "打开" },
					Tooltip:    func() string { return "用外部应用打开" },
					Size:       22,
					IconSize:   12,
					Radius:     curP.RSM,
					ShrinkZero: true,
					OnClick: func() {
						if docPath == "" {
							a.PushToast(ui.Toast{Title: "文档快照不可用", Type: "warning"})
							return
						}
						a.OpenLocalPath(docPath)
					},
				})
			})
		}
	})
}
func resolveMCPDocumentPath(dataDir, sessionID, docID string) string {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(docID) == "" {
		return ""
	}
	base := filepath.Base(docID)
	if base != docID || base == "." || base == ".." || strings.ContainsAny(docID, `/\`) {
		return ""
	}
	sum := sha256.Sum256([]byte(sessionID))
	cand := filepath.Join(dataDir, "documents", hex.EncodeToString(sum[:]), base)
	info, err := os.Lstat(cand)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ""
	}
	return cand
}
func formatToolDocBytes(n int) string {
	if n <= 0 {
		return ""
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024.0*1024.0))
}

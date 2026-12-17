// attachments_markdown_images.go 统一负责回复正文与文档预览的 Markdown 本地多图采集与灯箱打开（覆盖独立段落、混排行内图、标题、列表、表格与受控 HTML 折叠块）。
package media

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/state"
)

const maxMarkdownHTMLImageDepth = 6

var markdownImageHTMLContainers = map[string]struct{}{
	"article": {}, "aside": {}, "center": {}, "details": {}, "div": {},
	"figure": {}, "figcaption": {}, "footer": {}, "header": {}, "main": {},
	"p": {}, "section": {}, "summary": {},
}

// CollectMarkdownLocalImages 从 Markdown 文本中按文档顺序采集全部非超链接包裹的本机图片（安全去重）。
func CollectMarkdownLocalImages(a *state.App, baseDir, mdText string) []state.LightboxImage {
	if strings.TrimSpace(mdText) == "" {
		return nil
	}
	var out []state.LightboxImage
	seen := map[string]bool{}
	collectMarkdownImagesInto(a, baseDir, mdText, 0, seen, &out)
	return out
}

// OpenMarkdownLocalImageLightbox 打开指定 Markdown 文本内点击的本机图片灯箱，并收齐同文档/同回复的全部本机图片以支持左右切换。
func OpenMarkdownLocalImageLightbox(a *state.App, paneID, baseDir, mdText, clickedDest, clickedAlt string) {
	if a == nil {
		return
	}
	resolvedClicked, ok := ResolveMarkdownLocalImagePath(a, baseDir, clickedDest)
	if !ok {
		return
	}
	images := CollectMarkdownLocalImages(a, baseDir, mdText)
	startIdx := 0
	found := false
	cleanClicked := filepath.Clean(resolvedClicked)
	for i, img := range images {
		if filepath.Clean(img.Path) == cleanClicked {
			startIdx = i
			found = true
			break
		}
	}
	if !found {
		title := strings.TrimSpace(clickedAlt)
		if title == "" {
			title = filepath.Base(resolvedClicked)
		}
		images = []state.LightboxImage{{Title: title, Path: resolvedClicked, Root: baseDir}}
		startIdx = 0
	}
	a.OpenImageLightboxFor(paneID, images, startIdx)
}

// openMarkdownImageLightbox 打开回复正文内点击的本地图片灯箱，按显式会话定位同消息全部本地图并归属至触发窗格。
func (a *view) openMarkdownImageLightbox(sessionID, paneID, cwd string, msgID int, clickedDest, clickedAlt string) {
	var mdText string
	var targetView *state.SessionView
	if sessionID != "" && a.views != nil {
		targetView = a.views()[sessionID]
	}
	if targetView == nil && a.currentView != nil {
		targetView = a.currentView()
	}
	if targetView != nil && msgID > 0 {
		for _, msg := range targetView.Messages {
			if msg.Id == msgID {
				mdText = msg.Text
				break
			}
		}
	}
	if a.openMarkdownLocal != nil {
		a.openMarkdownLocal(paneID, cwd, mdText, clickedDest, clickedAlt)
	}
}

func collectMarkdownImagesInto(a *state.App, baseDir, mdText string, depth int, seen map[string]bool, out *[]state.LightboxImage) {
	if depth > maxMarkdownHTMLImageDepth || strings.TrimSpace(mdText) == "" {
		return
	}
	doc := parser.Parse(mdText)
	for i := 0; i < doc.Len(); i++ {
		blk := doc.Block(i)
		if blk.Kind == parser.HTMLBlock {
			for _, inner := range extractMarkdownHTMLContainerBodies(doc.Lines(i)) {
				collectMarkdownImagesInto(a, baseDir, inner, depth+1, seen, out)
			}
			continue
		}
		in := doc.Inlines(i)
		if len(in) == 0 {
			continue
		}
		collectInlineImages(a, baseDir, in, 0, len(in), seen, out)
	}
}

func collectInlineImages(a *state.App, baseDir string, in []parser.Inline, start, end int, seen map[string]bool, out *[]state.LightboxImage) {
	for k := start; k < end; {
		n := in[k]
		next := n.Next
		if next <= k || next > end {
			next = k + 1
		}
		switch n.Kind {
		case parser.Link:
			// 超链接包裹的图片（[![badge](a.png)](https://...)）走链接跳转，不进入看图器序列。
		case parser.Image:
			abs, ok := ResolveMarkdownLocalImagePath(a, baseDir, n.Dest)
			if ok {
				clean := filepath.Clean(abs)
				if !seen[clean] {
					seen[clean] = true
					title := strings.TrimSpace(parser.PlainText(in[k+1 : next]))
					if title == "" {
						title = strings.TrimSpace(n.Title)
					}
					if title == "" {
						title = filepath.Base(clean)
					}
					*out = append(*out, state.LightboxImage{Title: title, Path: clean, Root: baseDir})
				}
			}
		default:
			if next > k+1 {
				collectInlineImages(a, baseDir, in, k+1, next, seen, out)
			}
		}
		k = next
	}
}

// extractMarkdownHTMLContainerBodies 提取受控块级 HTML 容器（如 <details>、<div>）内部的 Markdown 文本供递归采集图片。
func extractMarkdownHTMLContainerBodies(raw string) []string {
	text := strings.TrimSpace(raw)
	tag, openEnd, ok := parseOpeningHTMLContainerTag(text)
	if !ok {
		return nil
	}
	closeTag := "</" + tag + ">"
	lower := strings.ToLower(text)
	closeIdx := strings.LastIndex(lower, closeTag)
	if closeIdx < openEnd || strings.TrimSpace(text[closeIdx+len(closeTag):]) != "" {
		return nil
	}
	inner := strings.TrimSpace(text[openEnd:closeIdx])
	if inner == "" {
		return nil
	}
	if tag != "details" {
		return []string{inner}
	}
	// <details> 内部可能带 <summary>...</summary> + 正文，按顺序分别交回 Markdown 解析。
	lowerInner := strings.ToLower(inner)
	if sumStart := strings.Index(lowerInner, "<summary"); sumStart >= 0 {
		if gt := strings.IndexByte(inner[sumStart:], '>'); gt >= 0 {
			contentStart := sumStart + gt + 1
			if sumEnd := strings.Index(lowerInner[contentStart:], "</summary>"); sumEnd >= 0 {
				var parts []string
				if before := strings.TrimSpace(inner[:sumStart]); before != "" {
					parts = append(parts, before)
				}
				if sumText := strings.TrimSpace(inner[contentStart : contentStart+sumEnd]); sumText != "" {
					parts = append(parts, sumText)
				}
				if after := strings.TrimSpace(inner[contentStart+sumEnd+len("</summary>"):]); after != "" {
					parts = append(parts, after)
				}
				return parts
			}
		}
	}
	return []string{inner}
}

func parseOpeningHTMLContainerTag(text string) (tag string, openEnd int, ok bool) {
	if len(text) < 3 || text[0] != '<' || text[1] == '/' || text[1] == '!' {
		return "", 0, false
	}
	gt := strings.IndexByte(text, '>')
	if gt <= 1 || text[gt-1] == '/' {
		return "", 0, false
	}
	nameEnd := 1
	for nameEnd < gt {
		ch := text[nameEnd]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')) {
			break
		}
		nameEnd++
	}
	name := strings.ToLower(text[1:nameEnd])
	if _, allowed := markdownImageHTMLContainers[name]; !allowed {
		return "", 0, false
	}
	if nameEnd < gt && text[nameEnd] != ' ' && text[nameEnd] != '\t' && text[nameEnd] != '\n' && text[nameEnd] != '\r' {
		return "", 0, false
	}
	return name, gt + 1, true
}

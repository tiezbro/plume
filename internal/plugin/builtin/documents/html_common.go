// html_common.go 提供 Word / PPT 静态安全 HTML 渲染共用的 OOXML 关系解析、内嵌图片白名单编码与 CSP 文档壳层。
package documents

import (
	"bytes"
	"context"
	"encoding/xml"
	"html"
	"strings"
)

type ooxmlRel struct {
	Target   string
	External bool
}

type htmlRenderState struct {
	ctx         context.Context
	za          *zipArchive
	baseDir     string
	rels        map[string]ooxmlRel
	imgBytes    int
	imgCache    map[string]string
	out         strings.Builder
	outputLimit int
}

func (s *htmlRenderState) write(str string) error {
	if s.out.Len()+len(str) > s.outputLimit {
		return ErrOutputTooLarge
	}
	s.out.WriteString(str)
	return nil
}

func parseOOXMLRels(za *zipArchive, relPath string) map[string]ooxmlRel {
	out := map[string]ooxmlRel{}
	data, err := za.readEntry(relPath, 2*1024*1024)
	if err != nil {
		return out
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		var id, target, mode string
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "Id":
				id = a.Value
			case "Target":
				target = a.Value
			case "TargetMode":
				mode = a.Value
			}
		}
		if id != "" && target != "" {
			out[id] = ooxmlRel{
				Target:   target,
				External: strings.EqualFold(mode, "External"),
			}
		}
	}
	return out
}

func resolveSafeEmbeddedImage(st *htmlRenderState, relID string) string {
	return resolveSafeEmbeddedImageFrom(st, st.baseDir, st.rels, relID)
}

func resolveSafeEmbeddedImageFrom(st *htmlRenderState, baseDir string, rels map[string]ooxmlRel, relID string) string {
	if st == nil || relID == "" || st.imgBytes >= maxTotalInlineImgBytes {
		return ""
	}
	rel, ok := rels[relID]
	if !ok || rel.External {
		// 严禁加载任何外链媒体资源。
		return ""
	}
	entryPath := resolveOOXMLTarget(baseDir, rel.Target)
	if entryPath == "" {
		return ""
	}
	uri, cached := st.imgCache[entryPath]
	if !cached {
		raw, err := st.za.readEntry(entryPath, maxInlineImageBytes)
		if err != nil {
			return ""
		}
		var valid bool
		uri, valid = inlineImageDataURI(entryPath, raw)
		if !valid {
			return ""
		}
		if st.imgCache == nil {
			st.imgCache = make(map[string]string, 16)
		}
		st.imgCache[entryPath] = uri
	}
	// 即使命中编码缓存，仍按实际写入 HTML 的 data URI 长度扣减全局图片预算，防超限膨胀。
	if st.imgBytes+len(uri) > maxTotalInlineImgBytes {
		return ""
	}
	st.imgBytes += len(uri)
	return uri
}

func collectMatchingEntries(za *zipArchive, prefix, suffix string) []string {
	var list []string
	for k := range za.byName {
		if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) {
			list = append(list, k)
		}
	}
	sortNatural(list)
	return list
}

func relPathForEntry(entry string) string {
	idx := strings.LastIndex(entry, "/")
	if idx < 0 {
		return "_rels/" + entry + ".rels"
	}
	return entry[:idx+1] + "_rels/" + entry[idx+1:] + ".rels"
}

func wrapSafeDocumentHTML(title, css, body string) string {
	return `<!doctype html><html><head><meta charset="utf-8">` +
		`<meta http-equiv="Content-Security-Policy" content="` + StrictHTMLCSP + `">` +
		`<title>` + html.EscapeString(title) + `</title>` +
		`<style>` + css + `</style></head><body>` + body + `</body></html>`
}

func attrVal(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func isOOXMLOff(attrs []xml.Attr) bool {
	v := attrVal(attrs, "val")
	return v == "0" || strings.EqualFold(v, "false")
}

func isOOXMLNone(attrs []xml.Attr) bool {
	return strings.EqualFold(attrVal(attrs, "val"), "none")
}

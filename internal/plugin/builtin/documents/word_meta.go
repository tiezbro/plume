// word_meta.go 处理 Word 文档的外围结构：numbering.xml 列表编号、页眉/页脚、脚注/尾注与页面横纵方向检测。
package documents

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"strings"
)

func (s *wordStyleSheet) parseNumberingXML(data []byte) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	abstracts := map[string]map[int]wordListLevel{}
	numToAbs := map[string]string{}
	curAbsID, curNumID, curLvl := "", "", -1
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "abstractNum":
				curAbsID = attrVal(t.Attr, "abstractNumId")
				if curAbsID != "" && abstracts[curAbsID] == nil {
					abstracts[curAbsID] = map[int]wordListLevel{}
				}
			case "lvl":
				if curAbsID != "" {
					if lv, ok := parseIntAttr(t.Attr, "ilvl"); ok && lv >= 0 && lv <= 9 {
						curLvl = lv
						abstracts[curAbsID][curLvl] = wordListLevel{start: 1}
					}
				}
			case "numFmt":
				if curAbsID != "" && curLvl >= 0 {
					item := abstracts[curAbsID][curLvl]
					item.numFmt = strings.ToLower(strings.TrimSpace(attrVal(t.Attr, "val")))
					abstracts[curAbsID][curLvl] = item
				}
			case "lvlText":
				if curAbsID != "" && curLvl >= 0 {
					item := abstracts[curAbsID][curLvl]
					item.lvlText = attrVal(t.Attr, "val")
					abstracts[curAbsID][curLvl] = item
				}
			case "start":
				if curAbsID != "" && curLvl >= 0 {
					if st, ok := parseIntAttr(t.Attr, "val"); ok && st >= 0 {
						item := abstracts[curAbsID][curLvl]
						item.start = st
						abstracts[curAbsID][curLvl] = item
					}
				}
			case "num":
				curNumID = attrVal(t.Attr, "numId")
			case "abstractNumId":
				if curNumID != "" {
					numToAbs[curNumID] = attrVal(t.Attr, "val")
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "lvl":
				curLvl = -1
			case "abstractNum":
				curAbsID = ""
			case "num":
				curNumID = ""
			}
		}
	}
	for numID, absID := range numToAbs {
		if lvls, ok := abstracts[absID]; ok {
			s.listFormats[numID] = lvls
		}
	}
}

func (s *wordStyleSheet) nextListMarker(numID string, level int) string {
	if s == nil {
		return "•"
	}
	level = max(0, level)
	if fmtDef, exists := s.listFormats[numID][level]; exists {
		if fmtDef.numFmt == "none" {
			return ""
		}
		if fmtDef.numFmt != "" && fmtDef.numFmt != "bullet" {
			key := fmt.Sprintf("%s:%d", numID, level)
			n := s.listCounter[key]
			if n == 0 {
				n = max(1, fmtDef.start)
			} else {
				n++
			}
			s.listCounter[key] = n
			return formatListOrdinal(fmtDef.numFmt, n) + "."
		}
	}
	bullets := []string{"•", "◦", "▪"}
	return bullets[level%len(bullets)]
}

func appendWordHFSection(ctx context.Context, st *htmlRenderState, prefix, tag string) error {
	return appendWordHFSectionWithSheet(ctx, st, nil, prefix, tag)
}

func appendWordHFSectionWithSheet(ctx context.Context, st *htmlRenderState, sheet *wordStyleSheet, prefix, tag string) error {
	entries := collectMatchingEntries(st.za, prefix, ".xml")
	if len(entries) == 0 {
		return nil
	}
	var buf strings.Builder
	for _, ep := range entries {
		if err := checkCtx(ctx); err != nil {
			return err
		}
		remOut := st.outputLimit - st.out.Len() - buf.Len()
		if remOut <= 0 {
			return ErrOutputTooLarge
		}
		data, err := st.za.readEntry(ep, 2*1024*1024)
		if err != nil {
			if errors.Is(err, ErrParseTimeout) || errors.Is(err, context.Canceled) || errors.Is(err, ErrOutputTooLarge) {
				return err
			}
			continue
		}
		sub := &htmlRenderState{
			ctx:         ctx,
			za:          st.za,
			baseDir:     "word",
			rels:        parseOOXMLRels(st.za, relPathForEntry(ep)),
			imgBytes:    st.imgBytes,
			imgCache:    st.imgCache,
			outputLimit: min(512*1024, remOut),
		}
		err = renderWordFragmentWithSheet(sub, sheet, data)
		st.imgBytes, st.imgCache = sub.imgBytes, sub.imgCache
		if err != nil {
			return err
		}
		if strings.TrimSpace(sub.out.String()) != "" {
			buf.WriteString(sub.out.String())
		}
	}
	if buf.Len() == 0 {
		return nil
	}
	return st.write(`<` + tag + ` class="doc-hf">` + buf.String() + `</` + tag + `>`)
}

func appendWordNotesSection(st *htmlRenderState, entryPath, elemName, title string) error {
	if err := checkCtx(st.ctx); err != nil {
		return err
	}
	data, err := st.za.readEntry(entryPath, 4*1024*1024)
	if err != nil {
		if errors.Is(err, ErrParseTimeout) || errors.Is(err, context.Canceled) || errors.Is(err, ErrOutputTooLarge) {
			return err
		}
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		items      []string
		cur        strings.Builder
		inNote     bool
		noteID     string
		tokCnt     int
		notesBytes int
	)
	for {
		tokCnt++
		if tokCnt&4095 == 0 {
			if err := checkCtx(st.ctx); err != nil {
				return err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == elemName {
				noteID = attrVal(t.Attr, "id")
				if noteID != "" && noteID != "-1" && noteID != "0" {
					inNote = true
					cur.Reset()
				}
			} else if inNote && t.Name.Local == "br" {
				cur.WriteString("<br>")
			}
		case xml.EndElement:
			if t.Name.Local == elemName && inNote {
				if txt := strings.TrimSpace(cur.String()); txt != "" {
					li := fmt.Sprintf(`<li><sup>[%s]</sup> %s</li>`, html.EscapeString(noteID), txt)
					notesBytes += len(li)
					if st.out.Len()+notesBytes > st.outputLimit {
						return ErrOutputTooLarge
					}
					items = append(items, li)
				}
				inNote = false
			}
		case xml.CharData:
			if inNote {
				esc := html.EscapeString(string(t))
				if st.out.Len()+notesBytes+cur.Len()+len(esc) > st.outputLimit {
					return ErrOutputTooLarge
				}
				cur.WriteString(esc)
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	return st.write(`<section class="doc-notes"><h4>` + html.EscapeString(title) + `</h4><ol>` + strings.Join(items, "") + `</ol></section>`)
}

func detectWordLandscape(docXML []byte) bool {
	dec := xml.NewDecoder(bytes.NewReader(docXML))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "pgSz" {
			continue
		}
		if strings.EqualFold(attrVal(se.Attr, "orient"), "landscape") {
			return true
		}
		w, okW := parseIntAttr(se.Attr, "w")
		h, okH := parseIntAttr(se.Attr, "h")
		if okW && okH && w > h {
			return true
		}
	}
	return false
}

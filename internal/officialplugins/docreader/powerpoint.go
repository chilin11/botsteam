package docreader

import (
	"encoding/xml"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

func slideParts(a *archive) ([]string, error) {
	var parts []string
	if a.has("ppt/presentation.xml") {
		rels, err := a.relations("ppt/presentation.xml")
		if err != nil {
			return nil, err
		}
		byID := map[string]string{}
		for _, r := range rels {
			if r.kind == "slide" {
				byID[r.id] = r.target
			}
		}
		p, err := a.xml("ppt/presentation.xml")
		if err != nil {
			return nil, err
		}
		defer p.close()
		inList := false
		for {
			token, err := p.next()
			if err != nil {
				return nil, err
			}
			if token == nil {
				break
			}
			switch t := token.(type) {
			case xml.StartElement:
				if t.Name.Local == "sldIdLst" {
					inList = true
				}
				if inList && t.Name.Local == "sldId" {
					part := byID[attrNS(t, "id")]
					if part == "" || !a.has(part) {
						return nil, errors.New("presentation slide relationship is missing")
					}
					parts = append(parts, part)
				}
			case xml.EndElement:
				if t.Name.Local == "sldIdLst" {
					inList = false
				}
			}
		}
	}
	if len(parts) == 0 {
		for name := range a.files {
			if path.Dir(name) == "ppt/slides" && slideNumber(name) > 0 {
				parts = append(parts, name)
			}
		}
		sort.Slice(parts, func(i, j int) bool {
			n, m := slideNumber(parts[i]), slideNumber(parts[j])
			if n == m {
				return parts[i] < parts[j]
			}
			return n < m
		})
	}
	if len(parts) == 0 {
		return nil, errors.New("presentation has no readable slides")
	}
	return parts, nil
}

func slideNumber(name string) int {
	base := path.Base(name)
	if !strings.HasPrefix(base, "slide") || !strings.HasSuffix(base, ".xml") {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, "slide"), ".xml"))
	return n
}

func drawingParagraph(p *xmlPart, plain bool) (textBuf, error) {
	var text textBuf
	depth, inText, bullet := 1, false, false
	for depth > 0 {
		token, err := p.next()
		if err != nil {
			return text, err
		}
		if token == nil {
			return text, partErr(p.name, nil)
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "t":
				inText = true
			case "br":
				text.write("\n")
			case "tab":
				text.write("\t")
			case "pPr":
				if attr(t, "lvl") != "" {
					bullet = true
				}
			case "buChar", "buAutoNum":
				bullet = true
			case "buNone":
				bullet = false
			}
		case xml.EndElement:
			depth--
			if t.Name.Local == "t" {
				inText = false
			}
		case xml.CharData:
			if inText {
				text.write(string(t))
			}
		}
		if text.capped {
			return text, nil
		}
	}
	if bullet && !plain && text.runes > 0 {
		var out textBuf
		out.write("- ")
		out.write(text.b.String())
		return out, nil
	}
	return text, nil
}

// drawingText reads shape paragraphs and tables in XML order (not spatial
// layout order). Notes slide-number placeholders do not contribute text.
func drawingText(a *archive, name string, firstOnly bool) (textBuf, string, error) {
	var out textBuf
	title := ""
	p, err := a.xml(name)
	if err != nil {
		return out, title, err
	}
	defer p.close()
	skipShape := false
	for {
		token, err := p.next()
		if err != nil {
			return out, title, err
		}
		if token == nil {
			return out, title, nil
		}
		if end, ok := token.(xml.EndElement); ok && end.Name.Local == "sp" {
			skipShape = false
		}
		s, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if s.Name.Local == "sp" {
			skipShape = false
		}
		if s.Name.Local == "ph" && attr(s, "type") == "sldNum" {
			skipShape = true
		}
		var block textBuf
		switch s.Name.Local {
		case "p":
			if skipShape {
				if err := p.skip(); err != nil {
					return out, title, err
				}
				continue
			}
			block, err = drawingParagraph(p, false)
		case "tbl":
			block, _, err = tableText(p, func() (textBuf, error) { return drawingParagraph(p, true) })
		default:
			continue
		}
		if err != nil {
			return out, title, err
		}
		if block.runes > 0 {
			if title == "" {
				title = clipRunes(oneLine(strings.TrimPrefix(block.b.String(), "- ")), 80)
			}
			if out.runes > 0 {
				out.write("\n")
			}
			out.write(block.b.String())
		}
		if block.capped {
			out.capped = true
		}
		if firstOnly && title != "" || out.capped {
			return out, title, nil
		}
	}
}

func readPowerPoint(a *archive, info bool) (document, error) {
	doc := document{meta: map[string]any{}}
	parts, err := slideParts(a)
	if err != nil {
		return doc, err
	}
	doc.meta["slides"] = len(parts)
	titles := make([]string, 0, len(parts))
	for i, part := range parts {
		text, title, err := drawingText(a, part, info)
		if err != nil {
			return doc, err
		}
		titles = append(titles, title)
		if info {
			continue
		}
		if i > 0 {
			doc.text.write("\n\n")
		}
		doc.text.write(fmt.Sprintf("## Slide %d", i+1))
		if text.runes > 0 {
			doc.text.write("\n")
			doc.text.write(text.b.String())
		}
		if text.capped {
			doc.text.capped = true
		}
		if doc.text.capped {
			break
		}
		rels, err := a.relations(part)
		if err != nil {
			return doc, err
		}
		for _, name := range related(rels, "notesSlide") {
			notes, _, err := drawingText(a, name, false)
			if err != nil {
				return doc, err
			}
			if notes.runes > 0 {
				doc.text.write("\nNotes: ")
				doc.text.write(notes.b.String())
			}
			if notes.capped {
				doc.text.capped = true
			}
			if doc.text.capped {
				break
			}
		}
		if doc.text.capped {
			break
		}
	}
	if info {
		doc.meta["titles"] = titles
	}
	doc.notes = append(doc.notes, "Text follows XML shape order, not visual layout. Images, charts, SmartArt and master/layout text are not extracted.")
	return doc, nil
}

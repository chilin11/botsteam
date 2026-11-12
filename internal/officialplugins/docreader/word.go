package docreader

import (
	"encoding/xml"
	"strconv"
	"strings"
)

func headingLevel(style string) int {
	s := strings.ToLower(strings.Join(strings.Fields(style), ""))
	if s == "title" {
		return 1
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "heading"), "标题")
	n, _ := strconv.Atoi(s)
	if n >= 1 && n <= 6 {
		return n
	}
	return 0
}

func wordStyles(a *archive) (map[string]int, error) {
	styles := map[string]int{}
	if !a.has("word/styles.xml") {
		return styles, nil
	}
	p, err := a.xml("word/styles.xml")
	if err != nil {
		return nil, err
	}
	defer p.close()
	id := ""
	for {
		token, err := p.next()
		if err != nil || token == nil {
			return styles, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "style":
				id = attr(t, "styleId")
			case "name":
				if n := headingLevel(attr(t, "val")); n > 0 && id != "" {
					styles[id] = n
				}
			}
		case xml.EndElement:
			if t.Name.Local == "style" {
				id = ""
			}
		}
	}
}

// wordParagraph consumes a w:p. Only w:t contributes character data, avoiding
// field instructions, deleted revisions and other non-visible metadata.
func wordParagraph(p *xmlPart, styles map[string]int, plain bool) (textBuf, error) {
	var text textBuf
	level, indent, list := 0, 0, false
	inText := false
	depth := 1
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
			if t.Name.Local == "del" || t.Name.Local == "delText" {
				if err := p.skip(); err != nil {
					return text, err
				}
				continue
			}
			depth++
			switch t.Name.Local {
			case "pStyle":
				style := attr(t, "val")
				level = headingLevel(style)
				if n := styles[style]; n > 0 {
					level = n
				}
			case "numPr":
				list = true
			case "ilvl":
				indent, _ = strconv.Atoi(attr(t, "val"))
				indent = max(0, min(indent, 32))
			case "t":
				inText = true
			case "tab":
				text.write("\t")
			case "br", "cr":
				text.write("\n")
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
			break
		}
	}
	if plain {
		return text, nil
	}
	var formatted textBuf
	if level > 0 {
		formatted.write(strings.Repeat("#", level) + " ")
	} else if list {
		formatted.write(strings.Repeat("  ", indent) + "- ")
	}
	formatted.write(text.b.String())
	formatted.capped = formatted.capped || text.capped
	return formatted, nil
}

// tableText consumes a table. Nested tables' paragraphs are flattened into the
// enclosing cell; row/cell counts are kept only for the outer table.
func tableText(p *xmlPart, paragraph func() (textBuf, error)) (textBuf, int, error) {
	var out, cell textBuf
	depth, paragraphs := 1, 0
	inCell, firstCell, firstRow := false, true, true
	for {
		token, err := p.next()
		if err != nil {
			return out, paragraphs, err
		}
		if token == nil {
			return out, paragraphs, partErr(p.name, nil)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "del" {
				if err := p.skip(); err != nil {
					return out, paragraphs, err
				}
				continue
			}
			switch t.Name.Local {
			case "tbl":
				depth++
			case "tr":
				if depth == 1 {
					if !firstRow {
						out.write("\n")
					}
					firstRow = false
					out.write("|")
					firstCell = true
				}
			case "tc":
				if depth == 1 {
					cell = textBuf{}
					inCell = true
					firstCell = false
				}
			case "p":
				text, err := paragraph()
				if err != nil {
					return out, paragraphs, err
				}
				paragraphs++
				if inCell {
					if cell.runes > 0 && text.runes > 0 {
						cell.write(" ")
					}
					// Collapse line breaks, not all whitespace: a long run of spaces
					// is still bounded text and must not erase the capped prefix.
					cell.write(strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(text.b.String()))
					if text.capped || cell.capped {
						out.write(" " + strings.ReplaceAll(cell.b.String(), "|", "\\|") + " |")
						out.capped = true
						return out, paragraphs, nil
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "tbl":
				depth--
				if depth == 0 {
					return out, paragraphs, nil
				}
			case "tc":
				if depth == 1 && inCell {
					out.write(" " + strings.ReplaceAll(cell.b.String(), "|", "\\|") + " |")
					inCell = false
				}
			case "tr":
				if depth == 1 && firstCell {
					out.write(" |")
				}
			}
		}
		if out.capped {
			return out, paragraphs, nil
		}
	}
}

func readWord(a *archive) (document, error) {
	doc := document{meta: map[string]any{}}
	styles, err := wordStyles(a)
	if err != nil {
		return doc, err
	}
	p, err := a.xml("word/document.xml")
	if err != nil {
		return doc, err
	}
	defer p.close()
	paragraphs, tables := 0, 0
	for {
		token, err := p.next()
		if err != nil {
			return doc, err
		}
		if token == nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		var block textBuf
		switch start.Name.Local {
		case "del":
			if err := p.skip(); err != nil {
				return doc, err
			}
			continue
		case "p":
			paragraphs++
			block, err = wordParagraph(p, styles, false)
		case "tbl":
			tables++
			var n int
			block, n, err = tableText(p, func() (textBuf, error) { return wordParagraph(p, styles, true) })
			paragraphs += n
		default:
			continue
		}
		if err != nil {
			return doc, err
		}
		if block.runes > 0 {
			if doc.text.runes > 0 {
				doc.text.write("\n\n")
			}
			doc.text.write(block.b.String())
		}
		if block.capped {
			doc.text.capped = true
		}
		if doc.text.capped {
			break
		}
	}
	doc.meta["paragraphs"], doc.meta["tables"], doc.meta["chars"] = paragraphs, tables, doc.text.runes
	if doc.text.capped {
		doc.notes = append(doc.notes, "Paragraph and table counts cover only the extracted prefix.")
	}
	for name := range a.files {
		if strings.HasPrefix(name, "word/header") || strings.HasPrefix(name, "word/footer") || name == "word/footnotes.xml" || name == "word/endnotes.xml" || name == "word/comments.xml" {
			doc.notes = append(doc.notes, "Headers, footers, footnotes, endnotes and comments are not included.")
			break
		}
	}
	return doc, nil
}

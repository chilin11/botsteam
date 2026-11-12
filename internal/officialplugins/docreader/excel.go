package docreader

import (
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type sheetInfo struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Rows   int    `json:"rows"`
	Cols   int    `json:"cols"`
	Hidden bool   `json:"hidden"`
	part   string
}

type workbook struct {
	sheets                 []sheetInfo
	date1904               bool
	sharedPart, stylesPart string
}

func loadWorkbook(a *archive) (workbook, error) {
	var book workbook
	rels, err := a.relations("xl/workbook.xml")
	if err != nil {
		return book, err
	}
	byID := map[string]string{}
	for _, r := range rels {
		switch r.kind {
		case "worksheet":
			byID[r.id] = r.target
		case "sharedStrings":
			book.sharedPart = r.target
		case "styles":
			book.stylesPart = r.target
		}
	}
	if book.sharedPart == "" && a.has("xl/sharedStrings.xml") {
		book.sharedPart = "xl/sharedStrings.xml"
	}
	if book.stylesPart == "" && a.has("xl/styles.xml") {
		book.stylesPart = "xl/styles.xml"
	}
	p, err := a.xml("xl/workbook.xml")
	if err != nil {
		return book, err
	}
	defer p.close()
	for {
		token, err := p.next()
		if err != nil {
			return book, err
		}
		if token == nil {
			break
		}
		s, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch s.Name.Local {
		case "workbookPr":
			book.date1904 = truthy(attr(s, "date1904"))
		case "sheet":
			part := byID[attrNS(s, "id")]
			if part == "" {
				continue
			} // Ignore chart sheets and external relationships.
			book.sheets = append(book.sheets, sheetInfo{Index: len(book.sheets) + 1, Name: attr(s, "name"), Hidden: attr(s, "state") == "hidden" || attr(s, "state") == "veryHidden", part: part})
		}
	}
	if len(book.sheets) == 0 {
		return book, errors.New("workbook has no readable worksheets")
	}
	return book, nil
}

func sharedStrings(a *archive, name string) ([]string, error) {
	var values []string
	if name == "" {
		return values, nil
	}
	p, err := a.xml(name)
	if err != nil {
		return nil, err
	}
	defer p.close()
	var value strings.Builder
	inItem, inText := false, false
	for {
		token, err := p.next()
		if err != nil || token == nil {
			return values, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				if len(values) >= maxSharedStrings {
					return nil, errTooLarge
				}
				value.Reset()
				inItem = true
			case "rPh":
				if err := p.skip(); err != nil {
					return nil, err
				}
			case "t":
				inText = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
			if t.Name.Local == "si" {
				values = append(values, value.String())
				inItem = false
			}
		case xml.CharData:
			if inItem && inText {
				value.Write(t)
			}
		}
	}
}

type dateKind struct{ date, clock bool }

func customDateKind(format string) dateKind {
	var clean strings.Builder
	quoted, bracket := false, false
	escaped := false
	for _, r := range strings.ToLower(format) {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' || r == '_' || r == '*' {
			escaped = true
			continue
		}
		if r == '"' && !bracket {
			quoted = !quoted
			continue
		}
		if !quoted && r == '[' {
			bracket = true
			continue
		}
		if !quoted && r == ']' {
			bracket = false
			continue
		}
		if !quoted && !bracket {
			clean.WriteRune(r)
		}
	}
	s := clean.String()
	kind := dateKind{date: strings.ContainsAny(s, "yd"), clock: strings.ContainsAny(s, "hs")}
	if strings.Contains(s, "m") && !kind.clock {
		kind.date = true
	}
	return kind
}

func builtinDateKind(id int) dateKind {
	switch {
	case id == 22:
		return dateKind{true, true}
	case id >= 18 && id <= 21 || id >= 45 && id <= 47:
		return dateKind{clock: true}
	case id >= 14 && id <= 17 || id >= 27 && id <= 36 || id >= 50 && id <= 58:
		return dateKind{date: true}
	}
	return dateKind{}
}

func loadDateStyles(a *archive, name string) ([]dateKind, error) {
	if name == "" {
		return nil, nil
	}
	p, err := a.xml(name)
	if err != nil {
		return nil, err
	}
	defer p.close()
	custom := map[int]dateKind{}
	var ids []int
	inXfs := false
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
			switch t.Name.Local {
			case "numFmt":
				id, _ := strconv.Atoi(attr(t, "numFmtId"))
				custom[id] = customDateKind(attr(t, "formatCode"))
			case "cellXfs":
				inXfs = true
			case "xf":
				if inXfs {
					id, _ := strconv.Atoi(attr(t, "numFmtId"))
					ids = append(ids, id)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inXfs = false
			}
		}
	}
	out := make([]dateKind, len(ids))
	for i, id := range ids {
		out[i] = builtinDateKind(id)
		if kind, ok := custom[id]; ok {
			out[i] = kind
		}
	}
	return out, nil
}

func excelDate(value string, kind dateKind, date1904 bool) string {
	serial, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(serial) || math.IsInf(serial, 0) || serial < -3_000_000 || serial > 3_000_000 {
		return value
	}
	days := int64(math.Floor(serial))
	seconds := int64(math.Round((serial - float64(days)) * 86400))
	if seconds == 86400 {
		days++
		seconds = 0
	}
	clock := fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds%3600/60, seconds%60)
	if !kind.date {
		return clock
	}
	date := "1900-02-29" // Excel's fictitious leap day is intentionally retained.
	if date1904 {
		date = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days)).Format("2006-01-02")
	} else if days != 60 {
		if days > 60 {
			days--
		}
		date = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days)).Format("2006-01-02")
	}
	if kind.clock {
		return date + " " + clock
	}
	return date
}

func cellRef(ref string) (row, col int, valid bool) {
	i := 0
	for i < len(ref) && (ref[i] >= 'A' && ref[i] <= 'Z' || ref[i] >= 'a' && ref[i] <= 'z') {
		c := ref[i]
		if c >= 'a' {
			c -= 'a' - 'A'
		}
		col = col*26 + int(c-'A'+1)
		if col > 16384 {
			return 0, 0, false
		}
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	row, err := strconv.Atoi(ref[i:])
	return row, col, err == nil && row >= 1 && row <= 1048576
}

type excelCell struct {
	row, col, style int
	kind, value     string
	used            bool
}

func readCell(p *xmlPart, start xml.StartElement, row, col int, values bool) (excelCell, error) {
	cell := excelCell{row: row, col: col, kind: attr(start, "t")}
	cell.style, _ = strconv.Atoi(attr(start, "s"))
	var value strings.Builder
	depth, capture := 1, false
	for depth > 0 {
		token, err := p.next()
		if err != nil {
			return cell, err
		}
		if token == nil {
			return cell, partErr(p.name, nil)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "rPh" {
				if err := p.skip(); err != nil {
					return cell, err
				}
				continue
			}
			depth++
			if t.Name.Local == "f" {
				cell.used = true
			}
			if t.Name.Local == "v" || t.Name.Local == "t" && cell.kind == "inlineStr" {
				capture = true
			}
		case xml.EndElement:
			depth--
			if t.Name.Local == "v" || t.Name.Local == "t" {
				capture = false
			}
		case xml.CharData:
			if capture && len(t) > 0 {
				cell.used = true
				if values {
					value.Write(t)
				}
			}
		}
	}
	cell.value = value.String()
	return cell, nil
}

func cellValue(cell excelCell, shared []string, styles []dateKind, date1904 bool) string {
	value := cell.value
	if value == "" {
		return ""
	} // Missing formula caches are not FALSE or string index 0.
	switch cell.kind {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || i < 0 || i >= len(shared) {
			return "[invalid shared string]"
		}
		return shared[i]
	case "b":
		if truthy(value) {
			return "TRUE"
		}
		return "FALSE"
	case "inlineStr", "str", "e", "d":
		return value
	}
	if cell.style >= 0 && cell.style < len(styles) {
		kind := styles[cell.style]
		if kind.date || kind.clock {
			return excelDate(value, kind, date1904)
		}
	}
	return value
}

// scanSheet reads one row at a time. Empty and out-of-range cells do not affect
// the used extent; the untrusted <dimension> shortcut is deliberately ignored.
func scanSheet(a *archive, sheet *sheetInfo, shared []string, styles []dateKind, date1904 bool, text *textBuf) (bool, error) {
	p, err := a.xml(sheet.part)
	if err != nil {
		return false, err
	}
	defer p.close()
	row, nextCol := 0, 1
	cells := map[int]string{}
	merges := false
	flush := func() {
		if text == nil || len(cells) == 0 {
			clear(cells)
			return
		}
		cols := make([]int, 0, len(cells))
		for col := range cells {
			cols = append(cols, col)
		}
		sort.Ints(cols)
		text.write("\n" + strconv.Itoa(row))
		previous := 0
		for _, col := range cols {
			text.write(strings.Repeat("\t", col-previous))
			text.write(cells[col])
			previous = col
			if text.capped {
				break
			}
		}
		clear(cells)
	}
	for {
		token, err := p.next()
		if err != nil {
			return merges, err
		}
		if token == nil {
			flush()
			return merges, nil
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				flush()
				row++
				nextCol = 1
				if r := attr(t, "r"); r != "" {
					row, _ = strconv.Atoi(r)
				}
			case "mergeCell", "mergeCells":
				merges = true
			case "c":
				r, c, valid := row, nextCol, row >= 1 && row <= 1048576 && nextCol <= 16384
				if ref := attr(t, "r"); ref != "" {
					r, c, valid = cellRef(ref)
				}
				if !valid || r != row {
					if err := p.skip(); err != nil {
						return merges, err
					}
					continue
				}
				nextCol = c + 1
				cell, err := readCell(p, t, r, c, text != nil)
				if err != nil {
					return merges, err
				}
				if cell.used {
					sheet.Rows = max(sheet.Rows, r)
					sheet.Cols = max(sheet.Cols, c)
					if text != nil {
						value := strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(cellValue(cell, shared, styles, date1904))
						if value != "" {
							cells[c] = value
						} else {
							delete(cells, c)
						}
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "row" {
				flush()
			}
		}
		if text != nil && text.capped {
			return merges, nil
		}
	}
}

func readExcel(a *archive, selection *string, info bool) (document, error) {
	doc := document{meta: map[string]any{}}
	book, err := loadWorkbook(a)
	if err != nil {
		return doc, err
	}
	names := make([]string, len(book.sheets))
	selected := -1
	for i, s := range book.sheets {
		names[i] = s.Name
		if selected < 0 && !s.Hidden {
			selected = i
		}
	}
	if info {
		for i := range book.sheets {
			if _, err := scanSheet(a, &book.sheets[i], nil, nil, book.date1904, nil); err != nil {
				return doc, err
			}
		}
		doc.meta["sheets"] = book.sheets
		return doc, nil
	}
	if selection != nil {
		selected = -1
		for i, s := range book.sheets {
			if s.Name == *selection {
				selected = i
				break
			}
		}
		if selected < 0 {
			n, err := strconv.Atoi(*selection)
			if err == nil && n >= 1 && n <= len(book.sheets) {
				selected = n - 1
			}
		}
		if selected < 0 {
			return doc, fmt.Errorf("sheet not found; available sheets: %s", clipRunes(strings.Join(names, ", "), 500))
		}
	}
	if selected < 0 {
		return doc, errors.New("workbook has no visible worksheets; select a sheet explicitly")
	}
	sheet := &book.sheets[selected]
	merges, err := scanSheet(a, sheet, nil, nil, book.date1904, nil)
	if err != nil {
		return doc, err
	}
	shared, err := sharedStrings(a, book.sharedPart)
	if err != nil {
		return doc, err
	}
	styles, err := loadDateStyles(a, book.stylesPart)
	if err != nil {
		return doc, err
	}
	doc.meta["sheet"], doc.meta["sheets"] = sheet.Name, names
	doc.text.write(fmt.Sprintf("# Sheet: %s (%d rows × %d cols)", sheet.Name, sheet.Rows, sheet.Cols))
	_, err = scanSheet(a, sheet, shared, styles, book.date1904, &doc.text)
	if err != nil {
		return doc, err
	}
	if merges {
		doc.notes = append(doc.notes, "Merged cells are not expanded; stored cell values are shown.")
	}
	doc.notes = append(doc.notes, "Formulas use cached values only; no recalculation. Date detection is heuristic; elapsed-time and locale-specific formats may be approximate. Excel's fictitious 1900-02-29 is retained for serial 60.")
	return doc, nil
}

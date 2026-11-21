package docreader

import (
	"bytes"
	"errors"
	"strings"
)

// ExtractAttachment reuses the plugin's bounded OOXML parser without a
// workspace or plugin context. Unlike paged plugin reads, it NEVER truncates.
// XLSX includes every worksheet (including hidden sheets), not just the default.
func ExtractAttachment(data []byte, format string, maxBytes int) (string, error) {
	if len(data) == 0 || int64(len(data)) > maxSourceBytes || maxBytes < 1 {
		return "", errTooLarge
	}
	a, err := openArchive(bytes.NewReader(data), int64(len(data)), format)
	if err != nil {
		return "", err
	}
	var docs []document
	switch format {
	case "docx":
		d, e := readWord(a)
		err = e
		docs = append(docs, d)
	case "pptx":
		d, e := readPowerPoint(a, false)
		err = e
		docs = append(docs, d)
	case "xlsx":
		book, e := loadWorkbook(a)
		if e != nil {
			return "", e
		}
		if len(book.sheets) > 64 {
			return "", errors.New("attachment has more than 64 worksheets")
		}
		for _, sheet := range book.sheets {
			name := sheet.Name
			d, e := readExcel(a, &name, false)
			if e != nil {
				return "", e
			}
			docs = append(docs, d)
		}
	default:
		return "", errors.New("unsupported document format")
	}
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString("[Office text extraction: embedded images, diagrams, macros and layout are not represented. Formulas use stored values; download the original for non-text content.]\n")
	for _, d := range docs {
		if d.text.capped {
			return "", errors.New("document text exceeds extraction limit; split the document")
		}
		out.WriteString(d.text.b.String())
		out.WriteByte('\n')
		for _, note := range d.notes {
			out.WriteString("[Extraction note: " + note + "]\n")
		}
		if out.Len() > maxBytes {
			return "", errors.New("document extracted text exceeds attachment limit; split the document")
		}
	}
	return out.String(), nil
}

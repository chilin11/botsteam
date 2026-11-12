package docreader

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

func fixture(t *testing.T, dir, name string, parts map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	names := make([]string, 0, len(parts))
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(parts[n])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func call(t *testing.T, dir, tool string, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Tools()[tool](pluginkit.Context{Workspace: dir}, raw)
	if err != nil {
		return nil, err
	}
	return result.(map[string]any), nil
}

func mustCall(t *testing.T, dir, tool string, args map[string]any) map[string]any {
	t.Helper()
	out, err := call(t, dir, tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wordParts(text string) map[string]string {
	return map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body>` + text + `</w:body></w:document>`}
}
func wp(text string) string { return `<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>` }

func TestWord(t *testing.T) {
	dir := t.TempDir()
	parts := wordParts(`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>标题</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="cn"/></w:pPr><w:r><w:t>中文三级</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:numPr><w:ilvl w:val="2"/></w:numPr></w:pPr><w:r><w:t>A</w:t><w:tab/><w:t>B</w:t><w:br/><w:t>C</w:t><w:cr/></w:r><w:del><w:r><w:t>DELETED</w:t></w:r></w:del><w:delText>DELETED2</w:delText><w:ins><w:hyperlink><w:r><w:t>kept</w:t></w:r></w:hyperlink></w:ins></w:p>` +
		`<w:tbl><w:tr><w:tc>` + wp("a") + wp("b") + `<w:tbl><w:tr><w:tc>` + wp("nested") + `</w:tc></w:tr></w:tbl></w:tc><w:tc>` + wp("c") + `</w:tc></w:tr></w:tbl>`)
	parts["word/styles.xml"] = `<w:styles xmlns:w="w"><w:style w:styleId="cn"><w:name w:val="标题 3"/></w:style></w:styles>`
	parts["word/header1.xml"] = "not read"
	fixture(t, dir, "w.docx", parts)
	out := mustCall(t, dir, "read", map[string]any{"path": "w.docx"})
	want := "## 标题\n\n### 中文三级\n\n    - A\tB\nC\nkept\n\n| a b nested | c |"
	if out["text"] != want {
		t.Fatalf("text:\n%q\nwant:\n%q", out["text"], want)
	}
	if len(out["notes"].([]string)) != 1 {
		t.Fatal(out)
	}
	info := mustCall(t, dir, "info", map[string]any{"path": "w.docx"})
	if info["paragraphs"] != 7 || info["tables"] != 1 || info["chars"] != utf8.RuneCountInString(want) {
		t.Fatal(info)
	}
	if info["size_bytes"].(int64) <= 0 {
		t.Fatal(info)
	}
	fixture(t, dir, "simple.docx", wordParts(wp("text")))
	if len(mustCall(t, dir, "read", map[string]any{"path": "simple.docx"})["notes"].([]string)) != 0 {
		t.Fatal("spurious omitted-part note")
	}
}

func excelParts(date1904 bool) map[string]string {
	return map[string]string{
		"xl/workbook.xml":            fmt.Sprintf(`<workbook xmlns:r="r"><workbookPr date1904="%t"/><sheets><sheet name="Hidden" state="hidden" sheetId="1" r:id="h"/><sheet name="数据" sheetId="2" r:id="d"/></sheets></workbook>`, date1904),
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="h" Type="r/worksheet" Target="worksheets/hidden.xml"/><Relationship Id="d" Type="r/worksheet" Target="/xl/worksheets/data.xml"/></Relationships>`,
		"xl/worksheets/hidden.xml":   `<worksheet><sheetData><row r="1"><c r="A1" t="str"><v>secret sheet</v></c></row></sheetData></worksheet>`,
		"xl/sharedStrings.xml":       `<sst><si><r><t>共享</t></r><rPh><t>IGNORE PHONETIC</t></rPh><r><t>字符串</t></r></si></sst>`,
		"xl/styles.xml":              `<styleSheet><numFmts><numFmt numFmtId="164" formatCode="yyyy-mm-dd hh:mm:ss"/><numFmt numFmtId="165" formatCode="0 &quot;days&quot;"/></numFmts><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="20"/><xf numFmtId="22"/><xf numFmtId="164"/><xf numFmtId="165"/></cellXfs></styleSheet>`,
		"xl/worksheets/data.xml":     `<worksheet><dimension ref="A1:XFD1048576"/><sheetData><row r="2"><c r="A2" t="s"><v>0</v></c><c r="C2" t="inlineStr"><is><r><t>内联</t></r><rPh><t>IGNORE</t></rPh><r><t>文字</t></r></is></c><c r="D2" t="b"><v>1</v></c><c r="E2"><v>12.50</v></c><c r="F2" t="e"><v>#N/A</v></c><c r="G2"><f>NOT_THE_FORMULA</f><v>42</v></c></row><row r="5"><c r="B5" s="1"><v>61</v></c><c r="C5" s="2"><v>0.5</v></c><c r="D5" s="3"><v>61.75</v></c><c r="E5" s="4"><v>61.5</v></c><c r="F5" s="5"><v>10</v></c><c r="G5" t="b"><v>0</v></c></row><row r="6"><c r="A6" s="1"><v>59</v></c><c r="B6" s="1"><v>60</v></c><c r="C6" t="str"><v>two&#9;lines&#10;ok</v></c><c r="Z6" s="1"/><c r="XFE6"><v>bad col</v></c></row><row r="1048577"><c r="A1048577"><v>bad row</v></c></row></sheetData><mergeCells><mergeCell ref="A2:B2"/></mergeCells></worksheet>`,
	}
}

func TestExcel(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "book.xlsx", excelParts(false))
	out := mustCall(t, dir, "read", map[string]any{"path": "book.xlsx"})
	want := "# Sheet: 数据 (6 rows × 7 cols)\n2\t共享字符串\t\t内联文字\tTRUE\t12.50\t#N/A\t42\n5\t\t1900-03-01\t12:00:00\t1900-03-01 18:00:00\t1900-03-01 12:00:00\t10\tFALSE\n6\t1900-02-28\t1900-02-29\ttwo lines ok"
	if out["text"] != want {
		t.Fatalf("got %q\nwant %q", out["text"], want)
	}
	if out["sheet"] != "数据" || len(out["sheets"].([]string)) != 2 || !strings.Contains(strings.Join(out["notes"].([]string), " "), "Merged") {
		t.Fatal(out)
	}
	for _, selection := range []string{"数据", "2"} {
		if mustCall(t, dir, "read", map[string]any{"path": "book.xlsx", "sheet": selection})["text"] != want {
			t.Fatal(selection)
		}
	}
	for _, selection := range []string{"Hidden", "1"} {
		if !strings.Contains(mustCall(t, dir, "read", map[string]any{"path": "book.xlsx", "sheet": selection})["text"].(string), "secret sheet") {
			t.Fatal(selection)
		}
	}
	_, err := call(t, dir, "read", map[string]any{"path": "book.xlsx", "sheet": "missing"})
	if err == nil || !strings.Contains(err.Error(), "Hidden, 数据") {
		t.Fatal(err)
	}
	info := mustCall(t, dir, "info", map[string]any{"path": "book.xlsx"})
	sheets := info["sheets"].([]sheetInfo)
	if len(sheets) != 2 || !sheets[0].Hidden || sheets[1].Rows != 6 || sheets[1].Cols != 7 || sheets[1].Index != 2 {
		t.Fatal(sheets)
	}
	fixture(t, dir, "1904.xlsx", excelParts(true))
	text := mustCall(t, dir, "read", map[string]any{"path": "1904.xlsx"})["text"].(string)
	if !strings.Contains(text, "1904-03-02\t12:00:00\t1904-03-02 18:00:00") {
		t.Fatal(text)
	}
}

func pptParts() map[string]string {
	return map[string]string{
		"ppt/presentation.xml":             `<p:presentation xmlns:p="p" xmlns:r="r"><p:sldIdLst><p:sldId id="300" r:id="second"/><p:sldId id="301" r:id="first"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels":  `<Relationships><Relationship Id="first" Type="r/slide" Target="slides/slide1.xml"/><Relationship Id="second" Type="r/slide" Target="/ppt/slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":            `<p:sld xmlns:p="p" xmlns:a="a"><p:sp><a:p><a:r><a:t>First file</a:t></a:r></a:p></p:sp></p:sld>`,
		"ppt/slides/slide2.xml":            `<p:sld xmlns:p="p" xmlns:a="a"><p:sp><a:p><a:r><a:t>Second file, first slide</a:t></a:r></a:p><a:p><a:pPr lvl="1"><a:buChar char="•"/></a:pPr><a:r><a:t>Bullet</a:t></a:r></a:p></p:sp><a:tbl><a:tr><a:tc><a:p><a:r><a:t>Left</a:t></a:r></a:p></a:tc><a:tc><a:p><a:r><a:t>Right</a:t></a:r></a:p></a:tc></a:tr></a:tbl></p:sld>`,
		"ppt/slides/_rels/slide2.xml.rels": `<Relationships><Relationship Id="n" Type="r/notesSlide" Target="../notesSlides/notesSlide5.xml"/></Relationships>`,
		"ppt/notesSlides/notesSlide5.xml":  `<p:notes xmlns:p="p" xmlns:a="a"><p:sp><p:nvSpPr><p:nvPr><p:ph type="sldNum"/></p:nvPr></p:nvSpPr><a:p><a:r><a:t>999</a:t></a:r></a:p></p:sp><p:sp><a:p><a:r><a:t>Speaker notes</a:t></a:r></a:p></p:sp></p:notes>`,
	}
}

func TestPowerPoint(t *testing.T) {
	dir := t.TempDir()
	parts := pptParts()
	fixture(t, dir, "deck.pptx", parts)
	out := mustCall(t, dir, "read", map[string]any{"path": "deck.pptx"})
	want := "## Slide 1\nSecond file, first slide\n- Bullet\n| Left | Right |\nNotes: Speaker notes\n\n## Slide 2\nFirst file"
	if out["text"] != want || out["slides"] != 2 {
		t.Fatal(out)
	}
	info := mustCall(t, dir, "info", map[string]any{"path": "deck.pptx"})
	if strings.Join(info["titles"].([]string), "|") != "Second file, first slide|First file" {
		t.Fatal(info)
	}
	delete(parts, "ppt/presentation.xml")
	delete(parts, "ppt/_rels/presentation.xml.rels")
	fixture(t, dir, "fallback.pptx", parts)
	if !strings.HasPrefix(mustCall(t, dir, "read", map[string]any{"path": "fallback.pptx"})["text"].(string), "## Slide 1\nFirst file") {
		t.Fatal("fallback order")
	}
}

func TestPaginationAndServe(t *testing.T) {
	dir := t.TempDir()
	full := strings.Repeat("中文🙂abc", 850)
	fixture(t, dir, "long.docx", wordParts(wp(full)))
	var rebuilt strings.Builder
	for offset := 0; ; {
		out := mustCall(t, dir, "read", map[string]any{"path": "long.docx", "offset": offset, "max_chars": 1000})
		text := out["text"].(string)
		if !utf8.ValidString(text) || out["returned_chars"] != utf8.RuneCountInString(text) || out["total_chars"] != utf8.RuneCountInString(full) {
			t.Fatal(out)
		}
		rebuilt.WriteString(text)
		if !out["truncated"].(bool) {
			if out["next_offset"] != nil {
				t.Fatal(out)
			}
			break
		}
		next := out["next_offset"].(int)
		if next != offset+1000 {
			t.Fatal(out)
		}
		offset = next
	}
	if rebuilt.String() != full {
		t.Fatal("pagination lost content")
	}
	out := mustCall(t, dir, "read", map[string]any{"path": "long.docx", "offset": 1 << 30})
	if out["text"] != "" || out["truncated"] != false || out["next_offset"] != nil {
		t.Fatal(out)
	}
	request, _ := json.Marshal(map[string]any{"protocol": 1, "call_id": "test", "tool": "read", "args": map[string]any{"path": "long.docx", "max_chars": 1000}, "context": map[string]any{"workspace": dir, "project_id": "p", "task_id": "t"}})
	var output bytes.Buffer
	if err := pluginkit.Serve(bytes.NewReader(request), &output, Tools()); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Protocol int            `json:"protocol"`
		CallID   string         `json:"call_id"`
		Result   map[string]any `json:"result"`
		Error    string         `json:"error"`
	}
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Error != "" || reply.Protocol != 1 || reply.CallID != "test" || reply.Result["returned_chars"] != float64(1000) || reply.Result["next_offset"] != float64(1000) {
		t.Fatal(reply)
	}
}

func TestRejections(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "ok.docx", wordParts(wp("ok")))
	for _, name := range []string{".env.docx", "corrupt.docx", "encrypted.docx"} {
		data := []byte("not a zip")
		if name == "encrypted.docx" {
			data = []byte{0xd0, 0xcf, 0x11, 0xe0}
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixture(t, dir, "malformed.docx", map[string]string{"word/document.xml": "<a><b></a>"})
	fixture(t, dir, "missingpart.docx", map[string]string{"other.xml": "<a/>"})
	for name, want := range map[string]string{
		filepath.Join(dir, "ok.docx"): "workspace-relative", "../ok.docx": "..", "sub/../ok.docx": "..", `.\..\ok.docx`: "..", `C:\test.docx`: "workspace-relative",
		".env.docx": "non-protected", "missing.docx": "does not exist", "bad.txt": "unsupported extension", "bad.pdf": "PDF is not supported", "old.doc": "legacy binary", "old.xls": "legacy binary", "old.ppt": "legacy binary", "encrypted.docx": "password-protected or legacy", "corrupt.docx": "not a valid", "malformed.docx": "corrupt", "missingpart.docx": "part is missing",
	} {
		_, err := call(t, dir, "read", map[string]any{"path": name})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), dir) {
			t.Errorf("%q: %v (want %s)", name, err, want)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "ok.docx"), filepath.Join(dir, "link.docx")); err == nil {
		if _, err := call(t, dir, "read", map[string]any{"path": "link.docx"}); err == nil || !strings.Contains(err.Error(), "symbolic") {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"path":null}`, `{"path":"ok.docx","offset":null}`, `{"path":"ok.docx","offset":-1}`, `{"path":"ok.docx","offset":1.5}`, `{"path":"ok.docx","max_chars":999}`, `{"path":"ok.docx","max_chars":100001}`, `{"path":"ok.docx","sheet":"1"}`, `{"path":"ok.docx","extra":true}`, `{"path":"ok.docx"} {}`} {
		if _, err := Tools()["read"](pluginkit.Context{Workspace: dir}, json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if _, err := call(t, dir, "info", map[string]any{"path": "ok.docx", "offset": 0}); err == nil {
		t.Fatal("info accepted offset")
	}
}

func TestLimits(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, "small.docx", wordParts(wp(strings.Repeat("文", 300))))
	t.Run("part", func(t *testing.T) {
		old := maxPartBytes
		maxPartBytes = 100
		defer func() { maxPartBytes = old }()
		_, err := call(t, dir, "read", map[string]any{"path": "small.docx"})
		if err == nil || err.Error() != errTooLarge.Error() {
			t.Fatal(err)
		}
	})
	t.Run("total", func(t *testing.T) {
		old := maxTotalBytes
		maxTotalBytes = 100
		defer func() { maxTotalBytes = old }()
		_, err := call(t, dir, "read", map[string]any{"path": "small.docx"})
		if err == nil || err.Error() != errTooLarge.Error() {
			t.Fatal(err)
		}
	})
	t.Run("entries", func(t *testing.T) {
		old := maxZipEntries
		maxZipEntries = 1
		defer func() { maxZipEntries = old }()
		parts := wordParts(wp("x"))
		parts["a"] = "x"
		fixture(t, dir, "entries.docx", parts)
		_, err := call(t, dir, "read", map[string]any{"path": "entries.docx"})
		if err == nil || !strings.Contains(err.Error(), "too many parts") {
			t.Fatal(err)
		}
	})
	t.Run("text", func(t *testing.T) {
		old := maxTextRunes
		maxTextRunes = 100
		defer func() { maxTextRunes = old }()
		out := mustCall(t, dir, "read", map[string]any{"path": "small.docx"})
		if out["total_chars"] != 100 || out["total_chars_capped"] != true || utf8.RuneCountInString(out["text"].(string)) != 100 {
			t.Fatal(out)
		}
	})
	t.Run("strings", func(t *testing.T) {
		old := maxSharedStrings
		maxSharedStrings = 0
		defer func() { maxSharedStrings = old }()
		fixture(t, dir, "strings.xlsx", excelParts(false))
		_, err := call(t, dir, "read", map[string]any{"path": "strings.xlsx"})
		if err == nil || err.Error() != errTooLarge.Error() {
			t.Fatal(err)
		}
	})
	t.Run("source", func(t *testing.T) {
		f, err := os.Create(filepath.Join(dir, "large.docx"))
		if err != nil {
			t.Fatal(err)
		}
		err = f.Truncate(maxSourceBytes + 1)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := call(t, dir, "read", map[string]any{"path": "large.docx"}); err == nil || !strings.Contains(err.Error(), "size limit") {
			t.Fatal(err)
		}
	})
}

func TestManifest(t *testing.T) {
	raw, err := os.ReadFile("../../../resources/plugins/doc-reader/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Protocol     int      `json:"protocol"`
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Version      string   `json:"version"`
		Description  string   `json:"description"`
		Command      string   `json:"command"`
		Args         []string `json:"args"`
		Capabilities []string `json:"capabilities"`
		Tools        []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if len(raw) > 64<<10 || manifest.Protocol != 1 || manifest.ID != "doc-reader" || manifest.Command != "plugin-doc-reader" || len(manifest.Description) > 2048 || strings.Join(manifest.Capabilities, ",") != "file_read" {
		t.Fatal("invalid manifest")
	}
	tools := Tools()
	seen := map[string]bool{}
	for _, tool := range manifest.Tools {
		if seen[tool.Name] || tools[tool.Name] == nil || len(tool.Description) > 1024 || len(tool.Schema) > 8<<10 {
			t.Fatal("invalid tool", tool.Name)
		}
		seen[tool.Name] = true
		var schema map[string]any
		if err := json.Unmarshal(tool.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Fatal(schema)
		}
		if req, ok := schema["required"].([]any); !ok || len(req) != 1 || req[0] != "path" {
			t.Fatal(schema)
		}
		checkSchema(t, schema, 1)
	}
	if len(seen) != len(tools) {
		t.Fatal("manifest/runtime tool mismatch")
	}
}

func checkSchema(t *testing.T, schema map[string]any, depth int) {
	t.Helper()
	if depth > 4 {
		t.Fatal("schema depth")
	}
	allowed := " type description properties required additionalProperties enum minimum maximum minLength maxLength items minItems maxItems default "
	for key, value := range schema {
		if !strings.Contains(allowed, " "+key+" ") {
			t.Fatal("unsupported schema keyword", key)
		}
		if key == "properties" {
			for _, property := range value.(map[string]any) {
				checkSchema(t, property.(map[string]any), depth+1)
			}
		}
		if key == "items" {
			checkSchema(t, value.(map[string]any), depth+1)
		}
	}
}

func TestCappedTablesAndSheets(t *testing.T) {
	old := maxTextRunes
	maxTextRunes = 100
	defer func() { maxTextRunes = old }()
	dir := t.TempDir()
	fixture(t, dir, "table.docx", wordParts(`<w:tbl><w:tr><w:tc>`+wp(strings.Repeat("文", 300))+`</w:tc></w:tr></w:tbl>`))
	book := excelParts(false)
	book["xl/worksheets/data.xml"] = `<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>` + strings.Repeat("文", 300) + `</t></is></c></row></sheetData></worksheet>`
	fixture(t, dir, "long.xlsx", book)
	deck := pptParts()
	deck["ppt/slides/slide2.xml"] = `<p:sld xmlns:p="p" xmlns:a="a"><a:tbl><a:tr><a:tc><a:p><a:r><a:t>` + strings.Repeat("文", 300) + `</a:t></a:r></a:p></a:tc></a:tr></a:tbl></p:sld>`
	fixture(t, dir, "long.pptx", deck)
	for _, name := range []string{"table.docx", "long.xlsx", "long.pptx"} {
		out := mustCall(t, dir, "read", map[string]any{"path": name})
		if out["total_chars"] != 100 || out["total_chars_capped"] != true || utf8.RuneCountInString(out["text"].(string)) != 100 {
			t.Fatal(name, out)
		}
	}
}

func TestCumulativeBudgetAndHiddenSheets(t *testing.T) {
	dir := t.TempDir()
	parts := wordParts(wp("ok"))
	parts["word/styles.xml"] = `<w:styles xmlns:w="w"><w:style w:styleId="x"><w:name w:val="Title"/></w:style></w:styles>`
	fixture(t, dir, "budget.docx", parts)
	old := maxTotalBytes
	maxTotalBytes = int64(max(len(parts["word/styles.xml"]), len(parts["word/document.xml"])))
	_, err := call(t, dir, "read", map[string]any{"path": "budget.docx"})
	maxTotalBytes = old
	if err == nil || err.Error() != errTooLarge.Error() {
		t.Fatal(err)
	}
	book := excelParts(false)
	book["xl/workbook.xml"] = strings.Replace(book["xl/workbook.xml"], `name="数据"`, `name="数据" state="veryHidden"`, 1)
	fixture(t, dir, "hidden.xlsx", book)
	if _, err := call(t, dir, "read", map[string]any{"path": "hidden.xlsx"}); err == nil || !strings.Contains(err.Error(), "no visible") {
		t.Fatal(err)
	}
	mustCall(t, dir, "read", map[string]any{"path": "hidden.xlsx", "sheet": "2"})
	for _, raw := range []string{`{"PATH":"budget.docx"}`, `{"path":"budget.docx","OFFSET":0}`} {
		if _, err := Tools()["read"](pluginkit.Context{Workspace: dir}, json.RawMessage(raw)); err == nil {
			t.Fatal("accepted case-folded argument", raw)
		}
	}
}

func TestDateFormats(t *testing.T) {
	for _, test := range []struct {
		format string
		want   dateKind
	}{
		{`yyyy-mm-dd`, dateKind{date: true}}, {`hh:mm:ss`, dateKind{clock: true}},
		{`yyyy-mm-dd hh:mm:ss`, dateKind{true, true}}, {`0 "days"`, dateKind{}},
		{`0 [Red]`, dateKind{}}, {`0 \m`, dateKind{}},
	} {
		if got := customDateKind(test.format); got != test.want {
			t.Errorf("%s: %+v", test.format, got)
		}
	}
	if got := excelDate("0", dateKind{date: true}, true); got != "1904-01-01" {
		t.Fatal(got)
	}
	if got := excelDate("1", dateKind{date: true}, false); got != "1900-01-01" {
		t.Fatal(got)
	}
	if got := excelDate("NaN", dateKind{date: true}, false); got != "NaN" {
		t.Fatal(got)
	}
	if got := cellValue(excelCell{kind: "b"}, nil, nil, false); got != "" {
		t.Fatal("missing formula cache became boolean", got)
	}
}

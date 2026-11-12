package plugins

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCatalogIsModelFacingAndNeverDropsPlugins(t *testing.T) {
	root := t.TempDir()
	writeTestPackage(t, root, "alpha", "1.2.0", "bin", Tool{Name: "read", Description: "Read a thing", InputSchema: json.RawMessage(toolSchema)})
	writeTestPackage(t, root, "beta", "1.0.0", "bin")
	writeTestPackage(t, root, "off", "1.0.0", "bin")
	m, err := New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Enable(id, true); err != nil {
			t.Fatal(err)
		}
	}
	catalog, err := m.Catalog("")
	if err != nil || catalog.Detail != "full" || len(catalog.Plugins) != 2 || catalog.Plugins[0].ID != "alpha" || catalog.Plugins[1].ID != "beta" {
		t.Fatalf("catalog: %+v %v", catalog, err)
	}
	raw, _ := json.Marshal(catalog)
	text := string(raw)
	// Whitespace of the manifest schema is not resent on every listing.
	if !strings.Contains(text, `"input_schema":{"type":"object","properties":{"path":{"type":"string"`) {
		t.Fatalf("schema missing or not compact: %s", text)
	}
	for _, internal := range []string{`"digest"`, `"command"`, `"enabled"`, `"args"`, `"protocol"`, `"bundled"`} {
		if strings.Contains(text, internal) {
			t.Fatalf("catalog leaks host detail %s: %s", internal, text)
		}
	}
	one, err := m.Catalog("alpha")
	if err != nil || one.Detail != "full" || len(one.Plugins) != 1 || len(one.Plugins[0].Tools) != 1 || len(one.Plugins[0].Tools[0].InputSchema) == 0 {
		t.Fatalf("single plugin detail: %+v %v", one, err)
	}
	for _, id := range []string{"off", "missing"} {
		if _, err := m.Catalog(id); err == nil {
			t.Fatalf("catalog exposed %s", id)
		}
	}

	// Many enabled plugins: every one is still named, with a pointer to the detail call.
	long := strings.Repeat("Explains the tool in detail. ", 30)
	for i := range 30 {
		id := fmt.Sprintf("bulk-%02d", i)
		writeTestPackage(t, root, id, "1.0.0", "bin", Tool{Name: "one", Description: long}, Tool{Name: "two", Description: long, InputSchema: json.RawMessage(toolSchema)})
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		if err := m.Enable(fmt.Sprintf("bulk-%02d", i), true); err != nil {
			t.Fatal(err)
		}
	}
	index, err := m.Catalog("")
	if err != nil || index.Detail != "index" || len(index.Plugins) != 32 || !strings.Contains(index.Note, "plugin_id") {
		t.Fatalf("index: detail=%s plugins=%d note=%q err=%v", index.Detail, len(index.Plugins), index.Note, err)
	}
	raw, _ = json.Marshal(index)
	if len(raw) > catalogIndexBytes {
		t.Fatalf("index is %d bytes", len(raw))
	}
	last := index.Plugins[len(index.Plugins)-1]
	if last.ID != "bulk-29" || len(last.Tools) != 0 || len(last.ToolNames) != 2 || index.Plugins[0].ID != "alpha" {
		t.Fatalf("index entries: %+v / %+v", last, index.Plugins[0])
	}
	detail, err := m.Catalog("bulk-29")
	if err != nil || len(detail.Plugins[0].Tools) != 2 || len(detail.Plugins[0].Tools[1].InputSchema) == 0 {
		t.Fatalf("detail after index: %+v %v", detail, err)
	}
}

func TestCatalogEmpty(t *testing.T) {
	m, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := m.Catalog("")
	raw, _ := json.Marshal(catalog)
	if err != nil || string(raw) != `{"detail":"full","plugins":[]}` {
		t.Fatalf("empty catalog: %s %v", raw, err)
	}
}

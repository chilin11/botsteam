package api

import (
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
)

func TestBatchConflictHintNeverDisplacesText(t *testing.T) {
	broker := permissions.New(0, nil)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reader := permissions.Run{RunID: "reader", ProjectID: "p", Root: root}
	_, closeReader := broker.Register(t.Context(), reader)
	defer closeReader()
	_, closeOwner := broker.Register(t.Context(), permissions.Run{RunID: "owner", ProjectID: "p", Root: root, OwnedPaths: []string{"lib"}})
	defer closeOwner()
	s := &Server{services: Services{Permissions: broker}}
	specs := []readbatch.FileSpec{{Path: "lib/a.go"}, {Path: "other.go"}}
	response := func(text string) *readbatch.Response {
		resp := &readbatch.Response{Items: []readbatch.ItemResult{
			{Index: 0, Path: "lib/a.go", Status: "ok", Ranges: []readbatch.TextRange{{Start: 1, End: 1, Text: text}}},
			{Index: 1, Path: "other.go", Status: "ok"},
		}}
		if err := resp.Recount(1 << 20); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	small := response("x")
	s.annotateBatchConflicts(reader, specs, small)
	if small.Items[0].WriteConflict != "teammate_scope" || small.Items[1].WriteConflict != "" {
		t.Fatal(small.Items)
	}
	base := response("").Bytes
	text := strings.Repeat("x", readBatchResponseBudget-base-8)
	full := response(text)
	before := full.Bytes
	if before > readBatchResponseBudget {
		t.Fatal("fixture already exceeds the budget", before)
	}
	s.annotateBatchConflicts(reader, specs, full)
	if full.Items[0].WriteConflict != "" || full.Items[0].Ranges[0].Text != text || full.Bytes != before {
		t.Fatal("hint displaced text", full.Bytes, before)
	}
}

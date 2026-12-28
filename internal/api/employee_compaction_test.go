package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestEmployeeCompactionAtomicAndVersioned(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	read := func(id string) core.Employee {
		e, err := db.GetEmployee(ctx, id)
		if err != nil || e == nil {
			t.Fatal(id, err)
		}
		return *e
	}
	var members []store.EmployeeVersion
	for i, id := range []string{"test-a", "test-b"} {
		e := core.Employee{ID: id, Name: id, Role: "backend", ModelID: "keep", Instructions: "keep", CompactThreshold: 70 + i, AutoCompact: true}
		if err := db.UpsertEmployee(ctx, &e); err != nil {
			t.Fatal(err)
		}
		members = append(members, store.EmployeeVersion{ID: id, UpdatedAt: read(id).UpdatedAt})
	}
	save := func(target any, status int) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"members": members, "target": target})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", "/api/employees/batch/compaction", bytes.NewReader(b)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		if status == 200 {
			var ack struct {
				Members   []store.EmployeeVersion `json:"members"`
				Target    int                     `json:"target"`
				UpdatedAt string                  `json:"updated_at"`
			}
			if json.Unmarshal(w.Body.Bytes(), &ack) != nil || len(ack.Members) != 2 || ack.Target != target || ack.UpdatedAt == "" {
				t.Fatal(w.Body.String())
			}
		}
	}
	for _, bad := range []any{nil, 49, 91, 52.5, "75"} {
		save(bad, 400)
	}
	b := members[1]
	members[1] = members[0]
	save(60, 400)
	members[1] = b
	changed := read(b.ID)
	changed.Name = "new name"
	if err := db.UpsertEmployee(ctx, &changed); err != nil {
		t.Fatal(err)
	}
	save(60, 409)
	if a := read(members[0].ID); a.CompactThreshold != 70 || !a.UpdatedAt.Equal(members[0].UpdatedAt) {
		t.Fatal("partial update")
	}
	members[1].UpdatedAt = read(b.ID).UpdatedAt
	save(0, 200)
	for i, v := range members {
		e := read(v.ID)
		if e.AutoCompact || e.CompactThreshold != 70+i {
			t.Fatal(e)
		}
		members[i].UpdatedAt = e.UpdatedAt
	}
	save(81, 200)
	save(60, 409)
	for _, v := range members {
		e := read(v.ID)
		if !e.AutoCompact || e.CompactThreshold != 81 || e.ModelID != "keep" || e.Instructions != "keep" {
			t.Fatal(e)
		}
	}
	if read(b.ID).Name != "new name" {
		t.Fatal("lost role edit")
	}
}

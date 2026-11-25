package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEmployeeDispatchFocusMigrationAndRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "employees.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	checkColumn := func(s *Store) {
		t.Helper()
		var typ, def string
		var notNull int
		if err := s.db.QueryRow(`SELECT type, "notnull", dflt_value FROM pragma_table_info('employees') WHERE name='dispatch_focus'`).Scan(&typ, &notNull, &def); err != nil || typ != "TEXT" || notNull != 1 || def != "''" {
			t.Fatalf("dispatch_focus column: type=%s notNull=%d default=%s err=%v", typ, notNull, def, err)
		}
	}
	s := open()
	checkColumn(s)
	if _, err := s.db.Exec(`ALTER TABLE employees DROP COLUMN dispatch_focus`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = open()
	checkColumn(s)
	before, err := s.ListEmployees(ctx)
	if err != nil || len(before) == 0 {
		t.Fatalf("migrated roster: %v (%d)", err, len(before))
	}
	for _, emp := range before {
		if emp.DispatchFocus != "" {
			t.Fatalf("migration invented a focus for %s: %q", emp.ID, emp.DispatchFocus)
		}
	}
	want := before[0]
	focus := strings.Repeat("数", 160) // 480 UTF-8 bytes
	want.DispatchFocus = "\u3000" + focus + "\t"
	want.ProviderID, want.ModelID = "test-provider", "test-model"
	if err := s.UpsertEmployee(ctx, &want); err != nil || want.DispatchFocus != focus {
		t.Fatalf("trimmed boundary: %q, %v", want.DispatchFocus, err)
	}
	for _, invalid := range []string{focus + "x", "\xff"} {
		bad := want
		bad.Name, bad.DispatchFocus = "must not save", invalid
		if err := s.UpsertEmployee(ctx, &bad); !errors.Is(err, ErrInvalidDispatchFocus) {
			t.Fatalf("invalid focus accepted: %v", err)
		}
	}
	s.Close()

	s = open()
	defer s.Close()
	got, err := s.GetEmployee(ctx, want.ID)
	if err != nil || !reflect.DeepEqual(got, &want) {
		t.Fatalf("reopened profile: got %+v, want %+v (%v)", got, want, err)
	}
	list, err := s.ListEmployees(ctx)
	if err != nil || len(list) != len(before) || !reflect.DeepEqual(list[0], want) {
		t.Fatalf("reopened roster: %+v (%v)", list, err)
	}
	dispatch, err := dispatchEmployee(ctx, s.db, want.ID)
	if err != nil || dispatch.DispatchFocus != focus {
		t.Fatalf("dispatch profile: %+v (%v)", dispatch, err)
	}
}

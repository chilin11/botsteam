//go:build darwin || linux

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReconcileRestoreAfterCommitFailureAndRestart(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "commit_failed"
		if restart {
			name = "crash_before_publish"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			f := setupRestore(t, false)
			f.write("app.txt", "after")
			f.finish()
			v := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 200)
			id := v["preview_id"].(string)
			status := "applied"
			want := "before\n"
			if restart {
				o, err := f.db.RestoreOperation(ctx, id, false)
				f.must(err)
				o.RequestID = "crash"
				f.must(f.db.ClaimRestore(ctx, o))
				a, b, err := f.db.TurnBoundaries(ctx, o.TaskID)
				f.must(err)
				f.must(gitref.ProtectRecovery(ctx, f.root, id, b.Tree, a.Tree))
				o.State = "prepared"
				f.must(f.db.AdvanceRestore(ctx, o, "preparing", nil))
				o.State = "applying"
				f.must(f.db.AdvanceRestore(ctx, o, "prepared", nil))
				vault, err := f.s.recoveryVault(ctx, f.root)
				f.must(err)
				f.must(os.WriteFile(filepath.Join(vault.Name(), restoreTempName(id, "app.txt")), []byte("before\n"), 0644))
				f.must(vault.Close())
				f.must(f.db.RecoverInterruptedRuns(ctx))
				status = "not_applied"
				want = "after"
			} else {
				dir, err := f.db.RecoveryDataDir(ctx)
				f.must(err)
				db, err := sql.Open("sqlite3", filepath.Join(dir, "workbench.db"))
				f.must(err)
				defer db.Close()
				_, err = db.Exec(`CREATE TRIGGER reject_receipt BEFORE INSERT ON events WHEN NEW.type='turn_restored' BEGIN SELECT RAISE(ABORT,'receipt failed'); END`)
				f.must(err)
				result := f.post("restore", map[string]string{"preview_id": id, "request_id": "commit-failure"}, 409)
				if result["state"] != "needs_reconciliation" {
					t.Fatal(result)
				}
			}
			active := &core.Task{ID: "next", ProjectID: f.project, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "next"}
			if err := f.db.CreateTask(ctx, active); err == nil {
				t.Fatal("busy fence missing")
			}
			path := "/api/restore-operations/" + id + "/reconcile"
			req := map[string]any{"project_id": f.project}
			f.call("POST", path, f.s.LoginToken(), false, req, 403)
			f.call("POST", path, f.token, true, req, 401)
			inspect := func(want string) string {
				t.Helper()
				report := f.call("POST", path, f.s.LoginToken(), true, map[string]any{"project_id": f.project}, 200)
				if report["files"].([]any)[0].(map[string]any)["status"] != want || report["released"] != false {
					t.Fatal(report)
				}
				file := report["files"].([]any)[0].(map[string]any)
				if restart && (file["preserved_object"] != nil || file["preservation"] != "unknown" || file["unconfirmed_sha256"] != file["target_sha256"]) {
					t.Fatal(file)
				}
				if !restart && file["preserved_object"] != restoreTempName(id, "app.txt")+exchangedSuffix {
					t.Fatal(file)
				}
				return report["reconciliation_id"].(string)
			}
			req["reconciliation_id"] = inspect(status)
			req["confirm"] = true
			if f.read("app.txt") != want {
				t.Fatal("inspection replayed operation")
			}
			if !restart {
				f.put("app.txt", "edited after inspection")
				f.call("POST", path, f.s.LoginToken(), true, req, 409)
				if err := f.db.CreateTask(ctx, active); err == nil {
					t.Fatal("released on stale report")
				}
				req["reconciliation_id"] = inspect("externally_modified")
				want = "edited after inspection"
			}
			res := f.call("POST", path, f.s.LoginToken(), true, req, 200)
			if res["state"] != "reconciled" || res["released"] != true || f.read("app.txt") != want {
				t.Fatal(res)
			}
			if restart {
				receipt := f.call("GET", "/api/restore-operations/"+id, f.s.LoginToken(), false, nil, 200)
				if receipt["preserved_objects"] != nil || receipt["applied"] != float64(0) {
					t.Fatal(receipt)
				}
				evidence := f.call("GET", "/api/tasks/restore-task/evidence?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
				if evidence["restore_count"] != nil || evidence["restored_paths"] != nil || evidence["last_restored_at"] != nil || evidence["needs_reverify"] != true || evidence["reverify_reason"] != "restore_reconciled" {
					t.Fatal(evidence)
				}
			}
			f.must(f.db.CreateTask(ctx, active))
		})
	}
}

func TestReconciledReceiptUsesIndividualFiles(t *testing.T) {
	ctx := t.Context()
	f := setupRestore(t, true)
	for _, path := range []string{"a.txt", "app.txt", "b.txt", "c.txt"} {
		f.write(path, "after")
	}
	f.finish()
	v := f.post("restore-preview", map[string]string{"scope": "turn"}, 200)
	id := v["preview_id"].(string)
	o, err := f.db.RestoreOperation(ctx, id, false)
	f.must(err)
	var m restoreManifest
	f.must(json.Unmarshal([]byte(o.Manifest), &m))
	o.RequestID = "partial"
	f.must(f.db.ClaimRestore(ctx, o))
	f.must(gitref.ProtectRecovery(ctx, f.root, id, m.Current, m.Target))
	o.State = "prepared"
	f.must(f.db.AdvanceRestore(ctx, o, "preparing", nil))
	o.State = "applying"
	f.must(f.db.AdvanceRestore(ctx, o, "prepared", nil))
	vault, err := f.s.recoveryVault(ctx, f.root)
	f.must(err)
	defer vault.Close()
	var objects []any
	for _, file := range m.Files {
		if file.Path == "app.txt" {
			continue
		}
		object := restoreTempName(id, file.Path)
		f.must(f.db.ReserveRetainedFile(ctx, object, id, file.Path, 0))
		if reason := publishRestore(f.root, file, vault, object); reason != "" {
			t.Fatal(reason)
		}
		objects = append(objects, object)
	}
	f.put("b.txt", "external")
	path := "/api/restore-operations/" + id
	req := map[string]any{"project_id": f.project}
	report := f.call("POST", path+"/reconcile", f.s.LoginToken(), true, req, 200)
	req["confirm"], req["reconciliation_id"] = true, report["reconciliation_id"]
	result := f.call("POST", path+"/reconcile", f.s.LoginToken(), true, req, 200)
	receipt := f.call("GET", path, f.s.LoginToken(), false, nil, 200)
	want := []any{"a.txt", "c.txt"}
	for _, r := range []map[string]any{result, receipt} {
		if r["applied"] != float64(2) || !reflect.DeepEqual(r["paths"], want) || !reflect.DeepEqual(r["preserved_objects"], objects) || !reflect.DeepEqual(r["files"], report["files"]) {
			t.Fatal(r)
		}
	}
	evidence := f.call("GET", "/api/tasks/restore-task/evidence?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
	if evidence["restore_count"] != float64(1) || !reflect.DeepEqual(evidence["restored_paths"], want) {
		t.Fatal(evidence)
	}
	events, err := f.db.ListEvents(ctx, o.TaskID, 0, 100)
	f.must(err)
	for _, ev := range events {
		if ev.Type != "restore_reconciled" {
			continue
		}
		var payload map[string]any
		f.must(json.Unmarshal([]byte(ev.Payload), &payload))
		if !reflect.DeepEqual(payload["applied_paths"], want) || !reflect.DeepEqual(payload["not_applied_paths"], []any{"app.txt"}) || !reflect.DeepEqual(payload["externally_modified_paths"], []any{"b.txt"}) {
			t.Fatal(payload)
		}
		return
	}
	t.Fatal("missing reconciliation event")
}

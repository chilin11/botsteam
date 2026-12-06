//go:build linux || darwin

package remotessh

import (
	"botsteam/internal/codequery"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Opt-in native helper acceptance; can run as an unprivileged user in a clean
// Linux container with an isolated HOME. No DB, model account or host SSH keys.
func TestHelperRealCodeTools(t *testing.T) {
	if os.Getenv("BOTSTEAM_REAL_HELPER_QUERIES") != "1" {
		t.Skip("opt-in real code tools (first use may download)")
	}
	r, _, root := toolRunFixture(t)
	for filename, data := range map[string]string{"go.mod": "module example.test/q\n\ngo 1.22\n", "q.go": "package q\nfunc Q() int {return 7}\nfunc RemoteOnlyGo() int {return Q()}\n", "q.py": "def remote_only_python():\n    return 'remote_only_python'\n"} {
		if err := os.WriteFile(filepath.Join(root, filename), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ op, args, want string }{{"go_symbol_references", `{"file":"q.go","symbol":"Q"}`, "RemoteOnlyGo"}, {"get_symbols_overview", `{"relative_path":"q.py"}`, "remote_only_python"}, {"find_code", `{"language":"python","pattern":"return $A"}`, "remote_only_python"}} {
		t.Run(c.op, func(t *testing.T) {
			res, err := r.CodeQuery(context.Background(), codequery.Request{Operation: c.op, Args: json.RawMessage(c.args)})
			if err != nil || !strings.Contains(res.Text, c.want) {
				t.Fatalf("%v: %q", err, res.Text)
			}
			t.Logf("remote helper result contains %s", c.want)
		})
	}
	if proof, err := r.Stop(context.Background()); err != nil || proof.Cleanup != "confirmed" {
		t.Fatalf("cleanup %+v %v", proof, err)
	}
}

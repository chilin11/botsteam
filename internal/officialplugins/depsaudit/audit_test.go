package depsaudit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/pluginkit"
)

func TestParsers(t *testing.T) {
	for _, tt := range []struct{ name, text, eco, pkg, version string }{
		{"go.mod", "module example\ngo 1.23.1\nrequire (\n example/a v1.0.0\n example/local v1.0.0\n)\nreplace example/a => example/b v2.0.0\nreplace example/local => ../local", ecoGo, "example/b", "v2.0.0"},
		{"package-lock.json", `{"lockfileVersion":3,"packages":{"":{"name":"root","version":"1"},"node_modules/@a/b":{"version":"1.2.3","dev":true},"node_modules/linked":{"version":"1.0.0","link":true}}}`, ecoNpm, "@a/b", "1.2.3"},
		{"package-lock.json", `{"lockfileVersion":1,"dependencies":{"a":{"version":"1.2.3","dependencies":{"b":{"version":"2.0.0"}}}}}`, ecoNpm, "b", "2.0.0"},
		{"pnpm-lock.yaml", "lockfileVersion: 5.4\npackages:\n  /@a/b/1.2.3_peer@4:\n    dev: true\n", ecoNpm, "@a/b", "1.2.3"},
		{"pnpm-lock.yaml", "lockfileVersion: '6.0'\npackages:\n  /@a/b@1.2.3(peer@4):\n    resolution: {}\n", ecoNpm, "@a/b", "1.2.3"},
		{"pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  '@a/b@1.2.3':\n    resolution: {}\nsnapshots:\n  a@9: {}\n", ecoNpm, "@a/b", "1.2.3"},
		{"yarn.lock", "# yarn lockfile v1\nfoo@^1.0.0:\n  version \"1.2.3\"\n", ecoNpm, "foo", "1.2.3"},
		{"yarn.lock", "__metadata:\n  version: 8\n\"foo@npm:^1.0.0\":\n  version: 1.2.3\n", ecoNpm, "foo", "1.2.3"},
		{"requirements.txt", "-r private.txt\nRequests[security]==2.31.0 ; python_version > '3' # x\ninvalid>=1\n", ecoPyPI, "requests", "2.31.0"},
		{"poetry.lock", "[[package]]\nname = \"My_Pkg\"\nversion = \"1.2.3\"\ncategory = \"dev\"\n", ecoPyPI, "my-pkg", "1.2.3"},
		{"uv.lock", "[[package]]\nname = \"requests\"\nversion = \"2.31.0\"\nsource = { registry = \"https://pypi.org/simple\" }\n", ecoPyPI, "requests", "2.31.0"},
		{"Pipfile.lock", `{"default":{"My.Pkg":{"version":"==1.2.3"}},"develop":{"x":{"version":"*"}}}`, ecoPyPI, "my-pkg", "1.2.3"},
		{"Cargo.lock", "[[package]]\nname = \"serde\"\nversion = \"1.0.0\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n[[package]]\nname = \"local\"\nversion = \"1.0.0\"\n", ecoCrates, "serde", "1.0.0"},
		{"composer.lock", `{"packages":[{"name":"a/b","version":"v1.2.3"}],"packages-dev":[]}`, ecoPackagist, "a/b", "1.2.3"},
		{"Gemfile.lock", "GIT\n  specs:\n    local (1.0.0)\nGEM\n  remote: https://rubygems.org/\n  specs:\n    rack (2.2.0)\n      dependency (~> 1)\n", ecoRubyGems, "rack", "2.2.0"},
		{"gradle.lockfile", "# comment\norg.example:core:1.2.3=runtimeClasspath\nempty=\n", ecoMaven, "org.example:core", "1.2.3"},
		{"pubspec.lock", "packages:\n  foo:\n    dependency: \"direct dev\"\n    description:\n      name: foo\n    source: hosted\n    version: \"1.2.3\"\n", ecoPub, "foo", "1.2.3"},
	} {
		t.Run(tt.name+"/"+tt.pkg+tt.version, func(t *testing.T) {
			eco, parse := parserFor(tt.name)
			if parse == nil || eco != tt.eco {
				t.Fatal("parser missing")
			}
			got, err := parse([]byte(strings.ReplaceAll(tt.text, "\n", "\r\n")))
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, p := range got.pkgs {
				if p.Name == tt.pkg && p.Version == tt.version && p.Ecosystem == tt.eco {
					found = true
				}
				if p.Name == "local" || p.Name == "example/local" || p.Name == "linked" {
					t.Errorf("local dependency was included: %+v", p)
				}
			}
			if !found {
				t.Fatalf("missing %s %s: %+v", tt.pkg, tt.version, got)
			}
		})
	}
	for _, name := range []string{"package-lock.json", "Pipfile.lock", "composer.lock"} {
		_, parse := parserFor(name)
		if _, err := parse([]byte("{")); err == nil {
			t.Fatalf("%s malformed JSON accepted", name)
		}
	}
}
func workspace(t *testing.T, files map[string]string) pluginkit.Context {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return pluginkit.Context{Workspace: dir}
}
func TestInventoryAndProtocol(t *testing.T) {
	ctx := workspace(t, map[string]string{"requirements.txt": "My_Pkg==1.2.3\ninvalid>=3", "sub/requirements-dev.txt": "my-pkg==1.2.3\ndev==2.0.0", "node_modules/x/requirements.txt": "ignored==1", ".env/requirements.txt": "secret==1", "front/package.json": "{}"})
	got, err := collect(ctx, ".", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Packages != 2 || len(got.Files) != 2 || len(got.Unsupported) != 1 || len(got.dependencies[1].Files) != 2 {
		t.Fatalf("inventory: %+v deps=%+v", got, got.dependencies)
	}
	for _, path := range []string{"../x", ctx.Workspace, ".env", "missing"} {
		if _, err := collect(ctx, path, true); err == nil {
			t.Errorf("accepted path %q", path)
		}
	}
	request, _ := json.Marshal(map[string]any{"protocol": 1, "call_id": "test", "tool": "inventory", "args": map[string]any{}, "context": ctx})
	var out bytes.Buffer
	if err := pluginkit.Serve(bytes.NewReader(request), &out, Tools()); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result inventory
		Error  string
		CallID string `json:"call_id"`
	}
	if json.Unmarshal(out.Bytes(), &reply) != nil || reply.Error != "" || reply.Result.Packages != 2 || reply.CallID != "test" {
		t.Fatalf("protocol: %s", out.Bytes())
	}
	raw, err := os.ReadFile("../../../resources/plugins/deps-audit/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct{ Tools []struct{ Name string } }
	if json.Unmarshal(raw, &manifest) != nil {
		t.Fatal("manifest invalid")
	}
	if len(manifest.Tools) != len(Tools()) {
		t.Fatal("manifest tools count")
	}
	for _, tool := range manifest.Tools {
		if Tools()[tool.Name] == nil {
			t.Fatal("undeclared tool", tool.Name)
		}
	}
}
func fakeOSV(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	old := baseURL
	server := httptest.NewServer(handler)
	baseURL = server.URL
	t.Cleanup(func() { server.Close(); baseURL = old })
}
func TestBatchPaginationAndChunking(t *testing.T) {
	var calls atomic.Int32
	fakeOSV(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/querybatch" || r.Header.Get("User-Agent") != "BotsTeam-deps-audit/1.0" {
			t.Error("request shape", r.URL.Path)
		}
		var input struct {
			Queries []osvQuery `json:"queries"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&input); err != nil {
			t.Error(err)
		}
		if len(input.Queries) > 500 {
			t.Error("batch too large")
		}
		result := []any{}
		for _, q := range input.Queries {
			if q.Package.Name == "p0" && q.PageToken == "" {
				result = append(result, map[string]any{"vulns": []any{map[string]string{"id": "GHSA-test"}}, "next_page_token": "next"})
			} else if q.PageToken == "next" {
				result = append(result, map[string]any{"vulns": []any{map[string]string{"id": "GO-test"}}})
			} else {
				result = append(result, map[string]any{})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"results": result})
	})
	deps := make([]dependency, 501)
	for i := range deps {
		deps[i] = dependency{pkg: pkg{Ecosystem: ecoNpm, Name: fmt.Sprintf("p%d", i), Version: "1.0.0"}, Files: []string{"never-send-this-path"}}
	}
	ids, err := lookup(t.Context(), deps)
	if err != nil || len(ids) != 501 || strings.Join(ids[0], ",") != "GHSA-test,GO-test" || calls.Load() != 3 {
		t.Fatalf("lookup: %v %d calls=%d", err, len(ids), calls.Load())
	}
}
func TestScanSeverityMissingDetailsAndDev(t *testing.T) {
	fakeOSV(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			var input struct{ Queries []osvQuery }
			json.NewDecoder(r.Body).Decode(&input)
			result := []any{}
			for range input.Queries {
				result = append(result, map[string]any{"vulns": []any{map[string]string{"id": "a-high"}, map[string]string{"id": "b-low"}, map[string]string{"id": "c-missing"}}})
			}
			json.NewEncoder(w).Encode(map[string]any{"results": result})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v1/vulns/")
		if id == "c-missing" {
			w.WriteHeader(404)
			return
		}
		severity := "LOW"
		if id == "a-high" {
			severity = "HIGH"
		}
		fmt.Fprintf(w, `{"id":%q,"summary":"A problem","aliases":["CVE-test"],"database_specific":{"severity":%q},"affected":[{"package":{"name":"prod","ecosystem":"npm"},"ranges":[{"events":[{"fixed":"1.0.1"}]}]}]}`, id, severity)
	})
	ctx := workspace(t, map[string]string{"package-lock.json": `{"packages":{"node_modules/prod":{"version":"1.0.0"},"node_modules/dev":{"version":"2.0.0","dev":true}}}`})
	value, err := scan(ctx, json.RawMessage(`{"include_dev":false,"min_severity":"high"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(scanResult)
	if got.Packages != 1 || got.Vulnerabilities != 3 || got.DetailsMissing != 1 || !got.Truncated || len(got.Findings) != 1 || len(got.Findings[0].Vulns) != 2 || got.Findings[0].Vulns[0].Severity != "HIGH" || got.Findings[0].Vulns[1].Severity != "UNKNOWN" || got.Findings[0].Vulns[0].Fixed[0] != "1.0.1" {
		t.Fatalf("scan: %+v findings=%+v", got, got.Findings)
	}
	value, err = scan(ctx, json.RawMessage(`{"include_dev":false,"max_vulns":1}`))
	if err != nil || value.(scanResult).DetailsMissing != 2 {
		t.Fatalf("cap: %+v %v", value, err)
	}
}
func TestNetworkFailuresAndRetry(t *testing.T) {
	var calls atomic.Int32
	fakeOSV(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"results":[{}]}`)
	})
	if _, err := query(pluginkit.Context{}, json.RawMessage(`{"ecosystem":"npm","name":"x","version":"1"}`)); err != nil || calls.Load() != 2 {
		t.Fatalf("retry: %v, %d", err, calls.Load())
	}
	for _, raw := range []string{`null`, `{"ecosystem":"X","name":"n","version":"1"}`, `{"ecosystem":"npm","name":"","version":"1"}`} {
		if _, err := query(pluginkit.Context{}, json.RawMessage(raw)); err == nil {
			t.Fatal("invalid query accepted", raw)
		}
	}
}
func TestRedirectErrorAndTimeout(t *testing.T) {
	for _, kind := range []string{"redirect", "500", "invalid", "timeout", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			var second atomic.Bool
			fakeOSV(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/elsewhere" {
					second.Store(true)
					fmt.Fprint(w, `{}`)
					return
				}
				switch kind {
				case "redirect":
					http.Redirect(w, r, "/elsewhere", 302)
				case "500":
					w.WriteHeader(500)
				case "invalid":
					fmt.Fprint(w, "bad JSON")
				case "timeout":
					<-r.Context().Done()
				case "oversized":
					fmt.Fprint(w, strings.Repeat("x", 200))
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			var result any
			if err := request(ctx, "POST", "/v1/querybatch", nil, &result, 100); err == nil {
				t.Fatal("failure was accepted")
			}
			if second.Load() {
				t.Fatal("followed redirect")
			}
		})
	}
}

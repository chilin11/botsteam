package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestBackendStartupWiring(t *testing.T) {
	const childFlag = "BOTSTEAM_TEST_START_WIRING_CHILD"
	if state := os.Getenv(childFlag); state != "" {
		flag.CommandLine = flag.NewFlagSet("botsteam-wiring", flag.ContinueOnError)
		os.Args = []string{os.Args[0], "-addr", "127.0.0.1:0", "-db", filepath.Join(state, "state.db"), "-data-dir", state, "-workspace", state, "-pi", filepath.Join(state, "unused-pi"), "-memory-embedding-addr", "", "-shutdown-on-stdin-eof"}
		if err := run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	state := t.TempDir()
	policy := filepath.Join(state, "permissions.json")
	raw, err := json.Marshal(map[string]permissions.Policy{"proj_botsteam": {ProjectID: "proj_botsteam", Root: state, Capabilities: []string{"file_read"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(policy, raw, 0600); err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestBackendStartupWiring$")
		const pollIdentity = "temporary-browser-host-for-shutdown-test"
		cmd.Env = append(os.Environ(), childFlag+"="+state, "BOTSTEAM_BROWSER_HOST_TOKEN="+pollIdentity)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}()
		ready := make(chan string, 1)
		go func() {
			defer close(ready)
			sc := bufio.NewScanner(stdout)
			var url string
			for sc.Scan() {
				if value, ok := strings.CutPrefix(sc.Text(), "Desktop Workbench: "); ok {
					url = value
				}
				if strings.Contains(sc.Text(), "Desktop App is ready") {
					ready <- url
				}
			}
		}()
		var base string
		select {
		case base = <-ready:
			if base == "" {
				_ = cmd.Wait()
				t.Fatalf("backend failed to start: %s", stderr.String())
			}
		case <-time.After(12 * time.Second):
			t.Fatal("backend readiness timeout")
		}
		// One poll must still be open when the host pipe closes. The second
		// returns conflict only once the first is waiting inside the handler.
		polls := make(chan int, 2)
		client := &http.Client{Timeout: 25 * time.Second}
		defer client.CloseIdleConnections()
		for range 2 {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/api/browser-host/poll", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+pollIdentity)
			go func() {
				resp, err := client.Do(req)
				if err != nil {
					polls <- 0
					return
				}
				resp.Body.Close()
				polls <- resp.StatusCode
			}()
		}
		select {
		case status := <-polls:
			if status != http.StatusConflict {
				t.Fatalf("expected a pending browser poll, got %d", status)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("browser poll not established")
		}
		if err = stdin.Close(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err = <-done:
			if err != nil {
				t.Fatalf("backend shutdown: %v %s", err, stderr.String())
			}
		case <-time.After(12 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Fatal("backend shutdown timeout")
		}
	}
	check := func() {
		t.Helper()
		db, err := store.Open(filepath.Join(state, "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		row, err := db.ProjectPolicy(context.Background(), "proj_botsteam")
		if err != nil || !row.Explicit || !slices.Equal(row.Capabilities, []string{"file_read"}) {
			t.Fatalf("startup policy import: %+v, %v", row, err)
		}
		for _, name := range append(piruntime.ControlExtensionModules(), controlExtensionEntry) {
			got, err := os.ReadFile(filepath.Join(state, name))
			if err != nil {
				t.Fatal(err)
			}
			embedded, err := controlExtension.ReadFile("resources/extensions/" + name)
			if err != nil || !bytes.Equal(embedded, got) {
				t.Fatalf("startup did not publish embedded %s", name)
			}
		}
	}
	start()
	check()
	if err = os.WriteFile(policy, []byte("deliberately invalid legacy file"), 0600); err != nil {
		t.Fatal(err)
	}
	start()
	check()
}

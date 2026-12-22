package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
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
		cmd.Env = append(os.Environ(), childFlag+"="+state)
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
		ready := make(chan bool, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			seen := false
			for sc.Scan() {
				if !seen && strings.Contains(sc.Text(), "Desktop App is ready") {
					seen = true
					ready <- true
				}
			}
			if !seen {
				ready <- false
			}
		}()
		select {
		case delivered := <-ready:
			if !delivered {
				_ = cmd.Wait()
				t.Fatalf("backend failed to start: %s", stderr.String())
			}
		case <-time.After(12 * time.Second):
			t.Fatal("backend readiness timeout")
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

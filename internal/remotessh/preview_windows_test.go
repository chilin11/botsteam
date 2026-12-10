package remotessh

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWindowsPreviewPowerShellUsesPortAndStops(t *testing.T) {
	root := t.TempDir()
	wantDir, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORT", "43210")
	p, err := StartPreviewProcess(root, `Write-Output ('port=' + $env:PORT); Write-Output ('cwd=' + (Get-Location).Path); Start-Sleep -Seconds 30`, 43210, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return p.Stop(ctx)
	}
	defer stop()
	// Cold PowerShell startup on a busy Windows runner can exceed five
	// seconds. Still fail immediately on exit, and keep an independent
	// cleanup budget so a slow startup cannot invalidate the stop check.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st := p.Status()
		var cwd string
		var portOK bool
		for _, line := range strings.Split(st.Output, "\n") {
			line = strings.TrimSuffix(line, "\r")
			portOK = portOK || line == "port=43210"
			if value, ok := strings.CutPrefix(line, "cwd="); ok {
				cwd = value
			}
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("preview did not publish port and CWD; input root %q: %+v", root, st)
		}
		if portOK && cwd != "" {
			// Win32 and PowerShell can spell the same directory differently
			// (short names or aliases). Assert the actual directory identity,
			// not that its display spelling occurs somewhere in the output.
			gotDir, statErr := os.Stat(cwd)
			if statErr != nil {
				t.Fatalf("stat PowerShell CWD %q (input root %q): %v", cwd, root, statErr)
			}
			if !os.SameFile(wantDir, gotDir) {
				t.Fatalf("PowerShell CWD %q differs from input directory %q", cwd, root)
			}
			if st.Port != 43210 {
				t.Fatalf("preview status port = %d, want 43210", st.Port)
			}
			break
		}
	}
	if err = stop(); err != nil {
		t.Fatal(err)
	}
	if st := p.Status(); st.Running || st.Cleanup != "confirmed" || !st.Stopped {
		t.Fatalf("cleanup: %+v", st)
	}
}

func TestWindowsPreviewKeepsUTF8Output(t *testing.T) {
	p, err := StartPreviewProcess(t.TempDir(), `Write-Output '预览-中文-ok'; Start-Sleep -Seconds 30`, 43211, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return p.Stop(ctx)
	}
	defer stop()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st := p.Status()
		if strings.Contains(st.Output, "预览-中文-ok") {
			break
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("preview output = %q (running=%v)", st.Output, st.Running)
		}
	}
}

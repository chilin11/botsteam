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
	t.Setenv("PORT", "43210")
	p, err := StartPreviewProcess(root, `Write-Output ('port=' + $env:PORT); Write-Output (Get-Location).Path; Start-Sleep -Seconds 30`, 43210, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	defer p.Stop(ctx)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st := p.Status()
		if strings.Contains(st.Output, "port=43210") && strings.Contains(strings.ToLower(st.Output), strings.ToLower(root)) {
			break
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("preview did not publish port and CWD: %+v", st)
		}
	}
	if err = p.Stop(ctx); err != nil {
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
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	defer p.Stop(ctx)
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		st := p.Status()
		if strings.Contains(st.Output, "预览-中文-ok") {
			break
		}
		if !st.Running || time.Now().After(deadline) {
			t.Fatalf("preview output = %q (running=%v)", st.Output, st.Running)
		}
	}
}

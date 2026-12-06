package acp

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Opt-in: BOTSTEAM_REAL_AGY=1 downloads the official agy through the real
// manifest (SHA-512 verified) and talks ACP to it with HOME pointed at an empty
// directory, so no existing Google sign-in is visible and no account is used.
func TestRealAgyInstallHandshakeSignedOut(t *testing.T) {
	if os.Getenv("BOTSTEAM_REAL_AGY") != "1" {
		t.Skip("set BOTSTEAM_REAL_AGY=1 to download and run the official agy")
	}
	t.Setenv("HOME", t.TempDir())
	m := NewManager(t.TempDir())
	if err := m.StartInstall(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Minute)
	for m.Status().Install.State == "running" && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
	}
	st := m.Status()
	if !st.Installed || st.Install.State != "done" {
		t.Fatalf("install: %+v", st.Install)
	}
	t.Logf("installed agy %s", st.Version)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	st, err := m.Refresh(ctx)
	if err != nil || st.SignedIn == nil || *st.SignedIn {
		t.Fatalf("refresh signed-out: %+v %v", st, err)
	}
	cfg := piruntime.Config{WorkDir: t.TempDir(), ProviderID: ProviderID, SessionDir: t.TempDir(), SessionID: "bt-real"}
	if _, err = m.open(ctx, cfg, nil); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("bridge without sign-in: %v", err)
	}
	if st = m.Status(); st.Running {
		t.Fatal("slot leaked")
	}
}

package api

import (
	"fmt"
	"testing"

	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/sshmcp"
)

// Native handler status + text map to fixed classes; raw text never leaks.
func TestSSHMCPFailureClasses(t *testing.T) {
	claimed := fmt.Errorf("%w: src/a.go is owned by member bob (task t1) running in parallel", permissions.ErrClaimed)
	for _, tc := range []struct {
		status int
		detail string
		want   error
	}{
		{409, remotessh.ErrConflict.Error(), sshmcp.FailConflict},
		{409, remotessh.ErrToolSessionClosed.Error(), sshmcp.FailSessionClosed},
		{428, remotessh.ErrVersionRequired.Error(), sshmcp.FailVersionRequired},
		{404, remotessh.ErrNotFound.Error(), sshmcp.FailNotFound},
		{503, remotessh.ErrOffline.Error(), sshmcp.FailOffline},
		{403, claimed.Error(), sshmcp.FailClaimed},
		{403, "permission denied: file_write (denied)", sshmcp.FailDenied},
		{403, remotessh.ErrPermission.Error(), sshmcp.FailProtected},
		{403, "runtime instruction files are immutable", sshmcp.FailProtected},
	} {
		if got := sshMCPFailure(tc.status, tc.detail); got != tc.want {
			t.Errorf("%d %q: got %v", tc.status, tc.detail, got)
		}
	}
	if got := sshMCPFailure(502, "dial tcp 10.0.0.1:22"); got.Error() != "SSH tool failed" {
		t.Fatal(got)
	}
}

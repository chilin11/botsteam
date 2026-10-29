package core

import (
	"errors"
	"strings"
)

const WorkspaceLocal = "local"
const WorkspaceSSH = "ssh"

// WorkspaceRef is an execution location, not a local path or an SSH command.
// Remote paths are resolved by the remote native helper; never filepath.Clean them here.
type WorkspaceRef struct {
	Kind          string `json:"kind"`
	AuthorityID   string `json:"authority_id,omitempty"`
	CanonicalRoot string `json:"canonical_root"`
	RootIdentity  string `json:"root_identity,omitempty"`
	OS            string `json:"os,omitempty"`
	Arch          string `json:"arch,omitempty"`
	PathFlavor    string `json:"path_flavor,omitempty"`
}

func (w *WorkspaceRef) IsRemote() bool { return w != nil && w.Kind == WorkspaceSSH }

func (w *WorkspaceRef) Validate() error {
	if w == nil {
		return nil
	}
	if w.Kind != WorkspaceLocal && w.Kind != WorkspaceSSH {
		return errors.New("unknown workspace location")
	}
	if len(w.CanonicalRoot) > 8192 || strings.ContainsAny(w.CanonicalRoot, "\x00\r\n") {
		return errors.New("invalid workspace root")
	}
	if w.IsRemote() {
		if w.AuthorityID == "" || w.RootIdentity == "" || w.CanonicalRoot == "" || len(w.AuthorityID) > 256 || len(w.RootIdentity) > 1024 {
			return errors.New("verified remote authority and root identity required")
		}
		if w.OS != "linux" && w.OS != "darwin" && w.OS != "windows" {
			return errors.New("unsupported remote OS")
		}
		if w.Arch != "amd64" && w.Arch != "arm64" {
			return errors.New("unsupported remote architecture")
		}
	}
	return nil
}

// SameTarget intentionally compares native identities, not client-side path casing.
func (w *WorkspaceRef) SameTarget(other *WorkspaceRef) bool {
	if w == nil || other == nil {
		return w == other
	}
	return *w == *other
}

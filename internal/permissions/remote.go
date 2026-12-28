package permissions

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"strings"
)

const remotePolicyPrefix = "ssh-workspace:"

// RemoteRootKey is an opaque authorization identity, never an OS filesystem path.
func RemoteRootKey(authority, rootIdentity string) string {
	sum := sha256.Sum256([]byte(authority + "\x00" + rootIdentity))
	return remotePolicyPrefix + hex.EncodeToString(sum[:])
}
func IsRemoteRootKey(root string) bool {
	if !strings.HasPrefix(root, remotePolicyPrefix) {
		return false
	}
	value := strings.TrimPrefix(root, remotePolicyPrefix)
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}
func policyRoot(root string) string {
	if IsRemoteRootKey(root) {
		return root
	}
	return filepath.Clean(root)
}
func validPolicyRoot(root string) bool { return IsRemoteRootKey(root) || filepath.IsAbs(root) }

// SSHWorkspace is frozen by Register from the verified workspace ref, never tool input.
type SSHWorkspace struct{ AuthorityID, RootIdentity, CanonicalRoot string }

func (r Run) validSSH() bool {
	w := r.SSH
	return w.AuthorityID != "" && w.RootIdentity != "" && validRemoteAbsolute(sshKey("", w.CanonicalRoot).path) && RemoteRootKey(w.AuthorityID, w.RootIdentity) == r.Root
}

func validRemoteAbsolute(name string) bool {
	if strings.ContainsAny(name, "\x00\r\n") {
		return false
	}
	switch {
	case strings.HasPrefix(name, "//"):
		name = name[2:]
	case strings.HasPrefix(name, "/"):
		name = name[1:]
	case len(name) >= 3 && name[1:3] == ":/" && name[0] >= 'a' && name[0] <= 'z':
		name = name[3:]
	default:
		return false
	}
	return name == "" || (name != "." && fs.ValidPath(name))
}

func sshKey(authority, resource string) fileKey {
	name := strings.ReplaceAll(resource, `\`, `/`)
	if strings.HasPrefix(name, "//") || (len(name) > 2 && name[1:3] == ":/") {
		name = strings.ToLower(name)
	}
	return fileKey{authority, name}
}

func (w SSHWorkspace) relative(resource string) string {
	prefix := strings.TrimRight(sshKey("", w.CanonicalRoot).path, "/") + "/"
	rel, ok := strings.CutPrefix(sshKey("", resource).path, prefix)
	if !ok || !fs.ValidPath(rel) || rel == "." || strings.ContainsAny(rel, ":\x00") {
		return ""
	}
	return rel
}

func matchesDeclaration(run, other Run, resource string) bool {
	if !IsRemoteRootKey(run.Root) {
		return !IsRemoteRootKey(other.Root) && pathMatchesOwnedScopes(other.Root, resource, other.OwnedPaths)
	}
	if run.ProjectID != other.ProjectID || run.Root != other.Root {
		return false
	}
	if run.validSSH() {
		return matchesScope(run.SSH.relative(resource), other.OwnedPaths)
	}
	// Legacy registrations only carry a one-way root key. Any component boundary
	// might be the checkout root, so conservatively check every possible suffix.
	name := "/" + strings.ToLower(strings.ReplaceAll(resource, `\`, `/`)) + "/"
	for _, scope := range other.OwnedPaths {
		if scope == "." || strings.Contains(name, "/"+strings.ToLower(scope)+"/") {
			return true
		}
	}
	return false
}

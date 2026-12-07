package permissions

import (
	"path/filepath"
	"strings"

	"botsteam/internal/pluginkit"
)

// PathPolicy applies to workspace-relative path components after the caller
// confines them to the workspace. Data directories, links and root identity
// still require the executor's own filesystem checks.
type PathPolicy uint8

const (
	PathNormal PathPolicy = iota
	PathApprovalOnce
	PathDenied
)

func ClassifyPath(name string) PathPolicy {
	parts := strings.Split(filepath.ToSlash(name), "/")
	result := PathNormal
	for i, part := range parts {
		// Win32 aliases ending in spaces/dots must not change the classification.
		if filepath.Separator == '\\' && part != "." && part != ".." {
			part = strings.TrimRight(part, " .")
			if part == "" || strings.ContainsRune(part, ':') {
				return PathDenied
			}
			parts[i] = part
		}
		if pluginkit.Protected(strings.Join(parts[:i+1], "/")) {
			return PathDenied
		}
		switch strings.ToLower(part) {
		case ".npmrc", ".netrc", ".pypirc", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa":
			result = PathApprovalOnce
		}
	}
	return result
}

const CredentialReason = "This explicit credential file needs approval for this operation only. Project and Run grants do not apply."

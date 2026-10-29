package permissions

import (
	"crypto/sha256"
	"encoding/hex"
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

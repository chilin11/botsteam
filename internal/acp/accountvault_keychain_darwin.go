package acp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const vaultService = "BotsTeam.ACP.EncryptedHome.v1"

// System programs only. Never forward helper stderr (including interactive
// parser diagnostics), user-controlled environment overrides, or command input.
type vaultTool func(stdin []byte, binary string, args ...string) ([]byte, error)

func runVaultTool(stdin []byte, binary string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	return stdout.Bytes(), err
}

const security = "/usr/bin/security"

// vaultKeyItem resolves the login Keychain and the item account for dir.
func vaultKeyItem(dir string, run vaultTool) (kc, account string, err error) {
	out, err := run(nil, security, "login-keychain")
	line := strings.TrimSpace(string(out))
	if err != nil || len(line) < 3 || line[0] != '"' || line[len(line)-1] != '"' {
		return "", "", errors.New("could not resolve the macOS login Keychain")
	}
	kc = line[1 : len(line)-1]
	if !filepath.IsAbs(kc) || strings.ContainsAny(kc, "\"'\\\r\n\x00") {
		return "", "", errors.New("unsupported login Keychain path")
	}
	id := sha256.Sum256([]byte(dir))
	return kc, hex.EncodeToString(id[:]), nil
}

// deleteVaultKey removes only our own disk-key item; a missing item is fine.
func deleteVaultKey(dir string, run vaultTool) error {
	kc, account, err := vaultKeyItem(dir, run)
	if err != nil {
		return err
	}
	_, err = run(nil, security, "delete-generic-password", "-s", vaultService, "-a", account, kc)
	var status interface{ ExitCode() int }
	if err != nil && !(errors.As(err, &status) && status.ExitCode() == 44) { // errSecItemNotFound
		return errors.New("could not delete the account's disk key from the login Keychain")
	}
	return nil
}

// Only our own random disk key is ever stored/retrieved. Existing images must
// never cause a missing, locked, or unreadable Keychain item to be replaced.
func vaultPassphrase(dir string, newImage bool, run vaultTool) ([]byte, error) {
	kc, account, err := vaultKeyItem(dir, run)
	if err != nil {
		return nil, err
	}
	read := func() ([]byte, error) {
		b, err := run(nil, security, "find-generic-password", "-s", vaultService, "-a", account, "-w", kc)
		if err != nil {
			clear(b)
			return nil, err
		}
		b = bytes.TrimSuffix(b, []byte{'\n'})
		if len(b) != 64 || bytes.IndexFunc(b, func(r rune) bool { return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') }) >= 0 {
			clear(b)
			return nil, errors.New("invalid vault key")
		}
		return b, nil
	}
	key, err := read()
	if err == nil {
		return key, nil
	}
	var status interface{ ExitCode() int }
	if !newImage || !errors.As(err, &status) || status.ExitCode() != 44 { // errSecItemNotFound
		return nil, errors.New("vault key unavailable in login Keychain")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	key = make([]byte, hex.EncodedLen(len(raw)))
	hex.Encode(key, raw[:])
	clear(raw[:])
	defer clear(key)
	// security's own interactive parser, NOT a shell. The passphrase is
	// lowercase hex and the double-quoted path argument was validated above.
	// No -U, -A, command-line secret, temp script, or password prompt/TTY.
	prefix := "add-generic-password -s " + vaultService + " -a " + account + " -w "
	suffix := " \"" + kc + "\"\n"
	script := make([]byte, 0, len(prefix)+len(key)+len(suffix))
	script = append(script, prefix...)
	script = append(script, key...)
	script = append(script, suffix...)
	defer clear(script)
	output, err := run(script, security, "-q", "-i")
	clear(output)
	if err != nil {
		return nil, errors.New("could not store vault key in login Keychain")
	}
	// Interactive mode's process exit code is not sufficient evidence that the
	// add succeeded. Re-read the exact item before publishing any new image.
	stored, err := read()
	if err != nil || subtle.ConstantTimeCompare(key, stored) != 1 {
		clear(stored)
		return nil, errors.New("could not verify vault key in login Keychain")
	}
	return stored, nil
}

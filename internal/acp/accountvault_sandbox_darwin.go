package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

const accountSandbox = "/usr/bin/sandbox-exec"

// SBPL parameters are data, never interpolated into the profile. Keychain
// access must fail for both the CLI and native Security.framework clients.
// This is targeted credential isolation, not a general untrusted-code jail.
const accountProfile = `(version 1)
(allow default)
(deny process-exec file-read-data (literal "/usr/bin/security") (literal "/usr/bin/hdiutil") (literal "/usr/sbin/diskutil"))
(deny mach-lookup
  (global-name-regex #"^com[.]apple[.](security|SecurityServer|secd|keychain|Keychain|DiskArbitration|diskarbitration|DiskImages|diskimages)")
  (local-name-regex #"^com[.]apple[.](security|SecurityServer|secd|keychain|Keychain|DiskArbitration|diskarbitration|DiskImages|diskimages)"))
(deny file-read* file-write*
  (regex #"/[Kk]eychains(/|$)" #"[.]keychain(-db)?(-shm|-wal|-journal)?$" #"^/dev/r?disk[0-9]")
  (require-all (subpath (param "ACCOUNTS")) (require-not (subpath (param "OWN_HOME"))))
  (subpath (param "LEGACY_PROFILE")))
(allow file-read-metadata
  (literal (param "ACCOUNTS"))
  (literal (param "OWN_DIR"))
  (literal (param "OWN_MOUNT")))
(deny file-write* (subpath (param "VERSIONS")) (literal (param "ACTIVE")) (literal (param "REGISTRY")))
`

func accountSandboxArgs(l *accountLease, home string, homes []string) ([]string, string) {
	accounts := filepath.Dir(l.dir)
	runtimeDir := filepath.Dir(accounts)
	args := []string{accountSandbox, "-D", "ACCOUNTS=" + accounts, "-D", "OWN_DIR=" + l.dir, "-D", "OWN_MOUNT=" + l.mount, "-D", "OWN_HOME=" + home,
		"-D", "LEGACY_PROFILE=" + filepath.Join(runtimeDir, "profile"), "-D", "VERSIONS=" + filepath.Join(runtimeDir, "versions"),
		"-D", "ACTIVE=" + filepath.Join(runtimeDir, "active.json"), "-D", "REGISTRY=" + filepath.Join(runtimeDir, "accounts.json")}
	var profile strings.Builder
	profile.WriteString(accountProfile)
	// Protect the normal host user's stores even if BotsTeam itself was
	// launched with an overridden HOME. Also protect existing symlink targets.
	paths := make(map[string]bool)
	for _, h := range homes {
		for _, name := range []string{".gemini", ".antigravity", ".antigravity-cli", ".config/antigravity", ".config/antigravity-cli", ".config/gemini", ".config/gcloud", ".local/share/antigravity", ".local/share/antigravity-cli", "Library/Application Support/Antigravity", "Library/Application Support/Antigravity IDE", "Library/Application Support/antigravity-cli"} {
			p := filepath.Join(h, name)
			paths[p] = true
			if real, err := filepath.EvalSymlinks(p); err == nil {
				paths[real] = true
			}
		}
	}
	i := 0
	for p := range paths {
		name := fmt.Sprintf("STORE%d", i)
		i++
		args = append(args, "-D", name+"="+p)
		fmt.Fprintf(&profile, "(deny file-read* file-write* (subpath (param \"%s\")))\n", name)
	}
	// Do not allow a rename of the accounts tree's ancestors to invalidate
	// the path-based policy. This does not deny access to their other files.
	for p := filepath.Dir(accounts); p != "/"; p = filepath.Dir(p) {
		name := fmt.Sprintf("PARENT%d", i)
		i++
		args = append(args, "-D", name+"="+p)
		fmt.Fprintf(&profile, "(deny file-write-unlink file-write-mode (literal (param \"%s\")))\n", name)
	}
	return args, profile.String()
}

func sandboxAccountHome(cmd *exec.Cmd, home string) ([]string, string, error) {
	entry, ok := accountLeases.Load(home)
	if !ok {
		return nil, "", errors.New("isolated command requires an active encrypted account vault")
	}
	l := entry.(*accountLease)
	if err := l.verifyHome(); err != nil {
		return nil, "", err
	}
	if cmd == nil || !filepath.IsAbs(cmd.Path) || len(cmd.Args) == 0 {
		return nil, "", errors.New("isolated command requires an absolute executable")
	}
	if st, err := os.Stat(accountSandbox); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return nil, "", errors.New("macOS sandbox-exec is unavailable")
	}
	u, err := user.Current()
	if err != nil || !filepath.IsAbs(u.HomeDir) {
		return nil, "", errors.New("could not determine login home for account sandbox")
	}
	homes := []string{u.HomeDir}
	if ambient := os.Getenv("HOME"); filepath.IsAbs(ambient) && ambient != u.HomeDir && ambient != home {
		homes = append(homes, ambient)
	}
	args, profile := accountSandboxArgs(l, home, homes)
	return args, profile, nil
}

func isolateUsageCommand(cmd *exec.Cmd, home, usageHome string) error {
	if !quotaInvocation(cmd) || cmd.Dir != usageHome {
		return errQuotaIsolation
	}
	tmp, err := quotaTempPath(home, usageHome)
	if err != nil {
		return err
	}
	args, profile, err := sandboxAccountHome(cmd, home)
	if err != nil {
		return err
	}
	// Unlike ACP, usage needs only the account's sign-in from the long-lived
	// profile, read-only (see linkQuotaSignIn). Allow ancestor metadata for
	// traversal, not reads or writes of any other account data.
	profile += `(deny file-read-data file-write*
  (require-all (subpath (param "OWN_HOME")) (require-not (subpath (param "USAGE_HOME")))))` + "\n"
	args = append(args, "-D", "USAGE_HOME="+usageHome)
	for i, name := range quotaSignInFiles {
		param := fmt.Sprintf("SIGN_IN%d", i)
		args = append(args, "-D", param+"="+filepath.Join(home, "profile", acpAppDataDir, name))
		profile += fmt.Sprintf("(allow file-read-data (literal (param %q)))\n", param)
	}
	args = append(args, "-p", profile, cmd.Path)
	args = append(args, cmd.Args[1:]...)
	// Older 1.5 releases need the SSH hint for file storage; later ones the flag.
	cmd.Env = append(quotaEnv(cmd.Environ(), tmp, true), quotaFileTokenEnv+"=1", "SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0",
		"HOME="+usageHome, "CFFIXED_USER_HOME="+usageHome,
		"XDG_CONFIG_HOME="+filepath.Join(usageHome, ".config"), "XDG_DATA_HOME="+filepath.Join(usageHome, ".local/share"),
		"XDG_CACHE_HOME="+filepath.Join(usageHome, ".cache"), "XDG_STATE_HOME="+filepath.Join(usageHome, ".local/state"))
	cmd.Path, cmd.Args = accountSandbox, args
	return nil
}

func isolateAccountCommand(cmd *exec.Cmd, home string) error {
	return isolateDarwinAccountCommand(cmd, home, false)
}

func init() {
	protectDarwinNativeAccount = func(cmd *exec.Cmd, home string) error {
		return isolateDarwinAccountCommand(cmd, home, true)
	}
	configureDarwinNativeUsage = darwinNativeUsageCommand
}

func darwinNativeUsageCommand(cmd *exec.Cmd, home, usageHome string) error {
	if !quotaInvocation(cmd) || cmd.Dir != usageHome {
		return errQuotaIsolation
	}
	tmp, err := quotaTempPath(home, usageHome)
	if err != nil || !privateDir(filepath.Join(home, ".gemini")) {
		return errQuotaIsolation
	}
	args, profile, err := sandboxAccountHome(cmd, home)
	if err != nil {
		return err
	}
	// Permit the account's native profile and short-lived scratch only.
	profile += `(deny file-read-data file-write*
	  (require-all (subpath (param "OWN_HOME")) (require-not (subpath (param "NATIVE_GEMINI"))) (require-not (subpath (param "USAGE_DIR")))))` + "\n"
	args = append(args, "-D", "NATIVE_GEMINI="+filepath.Join(home, ".gemini"), "-D", "USAGE_DIR="+usageHome, "-p", profile, cmd.Path)
	cmd.Env = append(quotaEnv(cmd.Environ(), tmp, true), quotaFileTokenEnv+"=1",
		"HOME="+home, "CFFIXED_USER_HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(usageHome, ".config"), "XDG_DATA_HOME="+filepath.Join(usageHome, ".local/share"),
		"XDG_CACHE_HOME="+filepath.Join(usageHome, ".cache"), "XDG_STATE_HOME="+filepath.Join(usageHome, ".local/state"))
	cmd.Path, cmd.Args = accountSandbox, append(args, cmd.Args[1:]...)
	return nil
}

func isolateDarwinAccountCommand(cmd *exec.Cmd, home string, native bool) error {
	args, profile, err := sandboxAccountHome(cmd, home)
	if err != nil {
		return err
	}
	// Same hints T3 Code uses (SSH_CONNECTION, GEMINI_HOME, file storage) so
	// agy prefers acp_token.json under --gemini-dir. They are not sufficient:
	// 1.5.20 no longer contains AGY_ACP_FORCE_FILE_STORAGE and still peeks at
	// and migrates its single shared keyring entry via /usr/bin/security on
	// every launch. The Seatbelt keychain denial above is the real boundary.
	gemini := ""
	for i := 1; i < len(cmd.Args); i++ {
		name, _, _ := strings.Cut(cmd.Args[i], "=")
		if native && (name == "--gemini-dir" || name == "--gemini_dir" || name == "--app-data-dir" || name == "--app_data_dir") {
			return errQuotaIsolation
		}
		if cmd.Args[i] == "--gemini-dir" && i+1 < len(cmd.Args) {
			gemini = filepath.Clean(cmd.Args[i+1])
		}
	}
	if native && !privateDir(filepath.Join(home, ".gemini")) {
		return errQuotaIsolation
	}
	if gemini != "" {
		if rel, err := filepath.Rel(home, gemini); err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return errors.New("isolated Antigravity profile must stay inside the account vault")
		}
	}
	args = append(args, "-p", profile, cmd.Path)
	args = append(args, cmd.Args[1:]...)
	env := cmd.Environ()
	cmd.Env = nil
	gradleOpts := ""
	for _, kv := range env {
		k, value, _ := strings.Cut(kv, "=")
		if k == "GRADLE_OPTS" {
			gradleOpts = value
			continue
		}
		if k == "HOME" || k == "CFFIXED_USER_HOME" || k == "SSH_CONNECTION" || strings.HasPrefix(k, "XDG_") || strings.HasPrefix(k, "GOOGLE_") || strings.HasPrefix(k, "GEMINI_") || removedEnv[k] {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	cmd.Env = append(cmd.Env, "HOME="+home, "CFFIXED_USER_HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local/share"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"), "XDG_STATE_HOME="+filepath.Join(home, ".local/state"), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	// A persistent Gradle daemon holds the vault's caches open after the run.
	cmd.Env = append(cmd.Env, "GRADLE_OPTS="+strings.TrimSpace(gradleOpts+" -Dorg.gradle.daemon=false"))
	cmd.Env = append(cmd.Env, quotaFileTokenEnv+"=1")
	if !native {
		cmd.Env = append(cmd.Env, "AGY_ACP_FORCE_FILE_STORAGE=1", "SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0")
	}
	if gemini != "" {
		cmd.Env = append(cmd.Env, "GEMINI_HOME="+gemini)
	}
	cmd.Path, cmd.Args = accountSandbox, args
	return nil
}

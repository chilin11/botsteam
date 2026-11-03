package remotessh

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"path"
	"strings"
	"unicode"
	"unicode/utf16"
)

func validateProfile(p Profile) error {
	if p.Port < 1 || p.Port > 65535 || p.User == "" || len(p.User) > 128 || len(p.Hostname) > 253 || p.Hostname == "" {
		return errors.New("invalid explicit SSH host/user/port")
	}
	for _, v := range []string{p.Hostname, p.User} {
		for _, r := range v {
			if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune("/\\'\"`;|&$<>!%", r) {
				return errors.New("host/user contains command or control characters")
			}
		}
		if strings.HasPrefix(v, "-") {
			return errors.New("SSH options are not a host/user")
		}
	}
	if strings.Contains(p.Hostname, ":") && net.ParseIP(p.Hostname) == nil {
		return errors.New("invalid IPv6 literal")
	}
	if p.Arch != "amd64" && p.Arch != "arm64" {
		return fmt.Errorf("%w: native_asset_unavailable", ErrUnsupported)
	}
	if p.OS != "linux" && p.OS != "darwin" && p.OS != "windows" {
		return fmt.Errorf("%w: remote_os_unknown", ErrUnsupported)
	}
	if p.OS == "windows" {
		if p.Shell != "cmd" && p.Shell != "powershell" {
			return fmt.Errorf("%w: native_windows_shell_required", ErrUnsupported)
		}
	} else if p.Shell != "posix" {
		return fmt.Errorf("%w: posix_shell_required", ErrUnsupported)
	}
	_, e := LaunchCommand(p.Shell, p.InstallPath, "serve", strings.Repeat("a", 48))
	if e != nil {
		return e
	}
	if p.SFTPPath == "" || !strings.HasPrefix(p.SFTPPath, "/") || strings.ContainsAny(p.SFTPPath, "\x00\r\n\\") || path.Clean(p.SFTPPath) != p.SFTPPath {
		return errors.New("explicit canonical SFTP path mapping required")
	}
	return ValidateRuntimeDirectory(p)
}

// ValidateRuntimeDirectory can reject the known HOME mistake before saving a
// profile, without SSH, probing secrets or modifying any remote directory.
func ValidateRuntimeDirectory(p Profile) error {
	if p.OS == "linux" || p.OS == "darwin" {
		home := "/home/" + p.User
		if p.OS == "darwin" {
			home = "/Users/" + p.User
		}
		if p.User == "root" {
			home = "/root"
			if p.OS == "darwin" {
				home = "/var/root"
			}
		}
		if err := validateRuntimeHome(p.InstallPath, home); err != nil {
			return err
		}
		if err := validateRuntimeHome(p.SFTPPath, home); err != nil {
			return err
		}
	}
	return nil
}
func nativePath(shell, p string) error {
	if p == "" || len(p) > 2048 || strings.ContainsAny(p, "\x00\r\n") {
		return errors.New("invalid installation path")
	}
	if shell == "posix" {
		if !strings.HasPrefix(p, "/") || path.Clean(p) != p {
			return errors.New("absolute canonical POSIX installation path required")
		}
		return nil
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return fmt.Errorf("%w: UNC/network paths unsupported", ErrUnsupported)
	}
	if len(p) < 3 || !((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) || p[1] != ':' || p[2] != '\\' {
		return errors.New("absolute native drive path required")
	}
	for _, c := range strings.Split(p[3:], `\`) {
		if c == "" || c == "." || c == ".." || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") || strings.ContainsAny(c, `:<>"|?*`) {
			return errors.New("ambiguous Windows path")
		}
	}
	return nil
}

// LaunchCommand emits ONLY one fixed helper verb and a hex nonce. User/project
// data never enters SSH exec. cmd rejects expansion metacharacters outright;
// PowerShell uses native UTF-16LE EncodedCommand, not Git Bash quoting.
func LaunchCommand(shell, install, verb, nonce string) (string, error) {
	if verb != "serve" {
		return "", errors.New("unsupported helper verb")
	}
	if len(nonce) != 48 {
		return "", errors.New("invalid attempt nonce")
	}
	for _, c := range nonce {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return "", errors.New("invalid nonce")
		}
	}
	if e := nativePath(shell, install); e != nil {
		return "", e
	}
	switch shell {
	case "posix":
		q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
		return "exec " + q(install+"/botsteam-remote") + " serve --install " + q(install) + " --nonce " + nonce, nil
	case "cmd":
		if strings.ContainsAny(install, "%!^&()\"`") {
			return "", fmt.Errorf("%w: cmd_install_path_not_safely_representable", ErrUnsupported)
		}
		return `"` + install + `\botsteam-remote.exe" serve --install "` + install + `" --nonce ` + nonce, nil
	case "powershell":
		q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		script := "& " + q(install+`\botsteam-remote.exe`) + " serve --install " + q(install) + " --nonce " + q(nonce) + "; exit $LASTEXITCODE"
		words := utf16.Encode([]rune(script))
		b := make([]byte, len(words)*2)
		for i, w := range words {
			binary.LittleEndian.PutUint16(b[i*2:], w)
		}
		return "powershell.exe -NoLogo -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(b), nil
	default:
		return "", fmt.Errorf("%w: exec_shell_unknown", ErrUnsupported)
	}
}

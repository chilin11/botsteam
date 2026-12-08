package remotessh

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"unicode/utf16"
)

func PreviewShell(host string) string {
	if host == "windows" {
		return "powershell"
	}
	return "posix"
}

func previewCommand(command string) (*exec.Cmd, error) {
	if runtime.GOOS != "windows" {
		return exec.Command("/bin/bash", "-c", command), nil
	}
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	st, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !st.Mode().IsRegular() {
		return nil, errors.New("system Windows PowerShell is unavailable")
	}
	// Pass the explicitly approved script as one argument; no cmd.exe parsing.
	// Redirected preview output is decoded as UTF-8, not the system code page.
	units := utf16.Encode([]rune(previewUTF8Prelude + command))
	raw := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(raw[2*i:], u)
	}
	return exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)), nil
}

const previewUTF8Prelude = "[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false); $OutputEncoding = [Console]::OutputEncoding\n"

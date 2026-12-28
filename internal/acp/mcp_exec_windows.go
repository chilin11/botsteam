//go:build windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

var cmdMeta = regexp.MustCompile("[()\\[\\]%!^\"`<>&|;, *?]")

func cmdCaret(raw string) string {
	return cmdMeta.ReplaceAllStringFunc(raw, func(s string) string { return "^" + s })
}

// mcpServerCommand prepares the configured server. For Win32
// batch shims, use system cmd.exe with /d and individually escaped argv, as
// the Pi MCP bridge does. This is not a general shell command field.
func mcpServerCommand(path string, argv []string) (*exec.Cmd, error) {
	cmd := exec.Command(path, argv[1:]...)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		var err error
		path, err = filepath.Abs(path)
		if err != nil || strings.ContainsAny(path, "\r\n\x00\"") {
			return nil, errors.New("invalid Windows MCP shim path")
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return nil, err
		}
		shim := strings.HasSuffix(strings.ToLower(filepath.Dir(path)), `\node_modules\.bin`) && strings.EqualFold(filepath.Ext(path), ".cmd")
		line := []string{cmdCaret(path)}
		for _, arg := range argv[1:] {
			if strings.ContainsAny(arg, "\r\n\x00") {
				return nil, errors.New("invalid Windows MCP shim argument")
			}
			// syscall.EscapeArg only adds outer quotes when needed. Always
			// double terminal slashes before the closing quote for cmd shims.
			n := len(arg) - len(strings.TrimRight(arg, `\`))
			arg = quoteWindowsShimArg(arg, n)
			if shim {
				arg = cmdCaret(arg)
			}
			line = append(line, arg)
		}
		cmd = exec.Command(filepath.Join(system, "cmd.exe"))
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: `cmd.exe /d /s /v:off /c "` + strings.Join(line, " ") + `"`}
	}
	return cmd, nil
}
func execReplace(path string, argv []string) error {
	cmd, err := mcpServerCommand(path, argv)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

var shimQuote = regexp.MustCompile(`(\\*)"`)

func quoteWindowsShimArg(arg string, trailing int) string {
	arg = shimQuote.ReplaceAllStringFunc(arg, func(s string) string { slashes := s[:len(s)-1]; return slashes + slashes + `\"` })
	return cmdCaret(`"` + arg + strings.Repeat(`\`, trailing) + `"`)
}

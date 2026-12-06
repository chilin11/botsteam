// Package codequerydeps provisions fixed, host-approved code query tools.
// The caller first resolves its own trusted installations. This fallback never
// searches PATH. Put its bin directory first in the server's sanitized PATH.
package codequerydeps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const goVersion = "go1.27.4"
const uvVersion = "0.13.10"
const pythonVersion = "3.13.18" // uvVersion embeds python-build-standalone release URLs and SHA-256s.

type platform struct{ triple, goHash, uvHash, astHash string }

var hosts = map[string]platform{
	"darwin/arm64":  {"aarch64-apple-darwin", "91a44a2b8a716600ad94a4f143e156116620db8828086a6e3602291be9bd0bb4", "e419bf07533bdbf48795fc793601c834dd79db57a8c49ce8e25cfe3a8639958d", "7954eab1e2803d1485f263377be7f359db6d3915312b5d773cd575eb009330b1"},
	"linux/arm64":   {"aarch64-unknown-linux-gnu", "3392582988a273a87ab5043ee1b2c9c17a2c3c00580bf9326c47a2e0aaaeac92", "14590f644805a6234ffe071154340669e38137f38e60aa9629690119704107d2", "5b44fd68e78744934b359b07badce347d4197ed50b341d50f1f99d056ecedb08"},
	"linux/amd64":   {"x86_64-unknown-linux-gnu", "7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840", "bf65ac1a0af10f92c522d91ac096c7c0a39657647b155577e7836c2cbbb4526c", "22803eb0c5bf83164fb7fd76d4721d355ecf0c8466ef47342c1ec7d80897ca47"},
	"windows/amd64": {"x86_64-pc-windows-msvc", "178ab98950ac69ab25069307dc6ade79f3816e414cce95b4da166a115cde1e7e", "297b3881fe1adfb922becc2c1613202abb41dc83ea5ff43d472aa087ca1f8683", "1f27ff60ee033bdfe5d7ea781a869e410b2d882d6c84a6afea8280fc4bbf0716"},
}

func server(op string) string {
	switch op {
	case "go_batch", "go_search", "go_package_api", "go_symbol_references":
		return "gopls"
	case "find_symbol", "find_referencing_symbols", "get_symbols_overview":
		return "serena"
	case "find_code", "find_code_by_rule":
		return "ast-grep-server"
	}
	return ""
}

// Ensure installs only the operation's program and its prerequisites. Call only
// after explicit host approval and validating the actual project is not the cache.
func Ensure(ctx context.Context, operation string) error {
	name := server(operation)
	if name == "" {
		return errors.New("unsupported code query operation")
	}
	p, ok := hosts[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return fmt.Errorf("code tool provisioning unsupported on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return e
	}
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(home) {
		return errors.New("absolute user home required for code tools")
	}
	home, e = filepath.EvalSymlinks(home)
	if e != nil {
		return e
	}
	root := filepath.Join(home, ".botsteam", "code-tools")
	for _, d := range []string{filepath.Dir(root), root, filepath.Join(root, "bin"), filepath.Join(root, "pkg")} {
		if e = privateDir(d); e != nil {
			return e
		}
	}
	lock := filepath.Join(root, "install.lock")
	if st, e := os.Lstat(lock); e == nil && !st.Mode().IsRegular() {
		return errors.New("invalid code tool lock")
	}
	f, e := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	for {
		ok, e := tryLock(f)
		if e != nil {
			return e
		}
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	// A crashed install cannot leave a stale kernel lock or discoverable server.
	work := filepath.Join(root, "install.tmp")
	if e = os.RemoveAll(work); e != nil {
		return e
	}
	if e = privateDir(work); e != nil {
		return e
	}
	defer os.RemoveAll(work)
	for _, d := range []string{"home", "tmp"} {
		if e = privateDir(filepath.Join(work, d)); e != nil {
			return e
		}
	}
	in := installer{ctx: ctx, root: root, work: work, p: p}
	_, e = in.install(name)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return e
}

func privateDir(dir string) error {
	if e := os.Mkdir(dir, 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	st, e := os.Lstat(dir)
	if e != nil {
		return e
	}
	if !st.IsDir() || !safeOwner(st) {
		return fmt.Errorf("unsafe code tool directory: %s", dir)
	}
	return nil
}
func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

type installer struct {
	ctx        context.Context
	root, work string
	p          platform
}

func (i *installer) bin(name string) string { return filepath.Join(i.root, "bin", exe(name)) }

// Build at a final, versioned (venv shebang) path outside bin. Publish only
// after all files are closed. The marker is written last, under the OS lock.
func (i *installer) component(key, name, relative string, build func(string) error) (string, error) {
	d := filepath.Join(i.root, "pkg", key)
	target := filepath.Join(d, relative)
	marker := filepath.Join(d, ".complete")
	if st, e := os.Lstat(d); e == nil && (!st.IsDir() || !safeOwner(st)) {
		return "", errors.New("unsafe code tool package directory")
	}
	if st, e := os.Lstat(marker); e != nil || !st.Mode().IsRegular() || !regular(target) {
		if e := os.RemoveAll(d); e != nil {
			return "", e
		}
		if e := privateDir(d); e != nil {
			return "", e
		}
		if e := build(d); e != nil {
			os.RemoveAll(d)
			return "", fmt.Errorf("install %s: %w", key, e)
		}
		if !regular(target) {
			return "", fmt.Errorf("%s missing after installation", name)
		}
		if e := os.WriteFile(marker, nil, 0600); e != nil {
			return "", e
		}
	}
	if name == "" {
		return target, nil
	}
	bin := i.bin(name)
	t, _ := os.Stat(target)
	if s, e := os.Stat(bin); e == nil && os.SameFile(t, s) {
		return target, nil
	}
	tmp := filepath.Join(i.work, "publish-"+exe(name))
	var e error
	if runtime.GOOS != "windows" {
		e = os.Symlink(target, tmp)
	} else {
		e = os.Link(target, tmp)
	}
	if e != nil {
		return "", fmt.Errorf("publish %s: %w", name, e)
	}
	if e = os.Rename(tmp, bin); e != nil {
		return "", e
	}
	return target, nil
}
func regular(p string) bool { s, e := os.Stat(p); return e == nil && s.Mode().IsRegular() }
func (i *installer) install(name string) (string, error) {
	win := runtime.GOOS == "windows"
	ext := ".tar.gz"
	if win {
		ext = ".zip"
	}
	switch name {
	case "go":
		publish := "go"
		if win {
			publish = ""
		}
		goBin, err := i.component(goVersion, publish, filepath.Join("go", "bin", exe("go")), func(d string) error {
			a, e := i.fetch("https://dl.google.com/go/"+goVersion+"."+runtime.GOOS+"-"+runtime.GOARCH+ext, i.p.goHash)
			if e != nil {
				return e
			}
			return unpack(i.ctx, a, ext, d, "", "")
		})
		if err != nil || !win {
			return goBin, err
		}
		// A hardlink of go.exe alone loses GOROOT, and symlinks can require
		// Administrator rights. Build a tiny native launcher with the pinned Go.
		_, err = i.component(goVersion+"-shim", "go", "go.exe", func(d string) error {
			const src = `package main
import ("os"; "os/exec"; "errors"; "fmt")
func main(){ c:=exec.Command(%q,os.Args[1:]...);c.Stdin=os.Stdin;c.Stdout=os.Stdout;c.Stderr=os.Stderr;if err:=c.Run();err!=nil{var exit *exec.ExitError;if errors.As(err,&exit){os.Exit(exit.ExitCode())};fmt.Fprintln(os.Stderr,err);os.Exit(1)}}`
			file := filepath.Join(i.work, "shim.go")
			if err := os.WriteFile(file, []byte(fmt.Sprintf(src, goBin)), 0600); err != nil {
				return err
			}
			return i.run(i.work, goBin, "build", "-trimpath", "-p=4", "-o", filepath.Join(d, "go.exe"), file)
		})
		return goBin, err
	case "uv":
		return i.astralTool(name, uvVersion, i.p.uvHash, ext)
	case "ast-grep":
		return i.component("ast-grep-0.51.3", name, exe(name), func(d string) error {
			a, e := i.fetch("https://github.com/ast-grep/ast-grep/releases/download/0.51.3/app-"+i.p.triple+".zip", i.p.astHash)
			if e != nil {
				return e
			}
			return unpack(i.ctx, a, ".zip", d, exe(name), exe(name))
		})
	case "gopls":
		goBin, e := i.install("go")
		if e != nil {
			return "", e
		}
		return i.component("gopls-v0.24.0", name, exe(name), func(d string) error {
			// Compile as a dependency so the executable retains upstream's exact module
			// version. The embedded go.sum authenticates the module and its closure.
			for _, ext := range []string{"mod", "sum"} {
				data, err := pins.ReadFile("pins/gopls." + ext)
				if err != nil {
					return err
				}
				if err = os.WriteFile(filepath.Join(i.work, "go."+ext), data, 0600); err != nil {
					return err
				}
			}
			return i.run(i.work, goBin, "build", "-mod=readonly", "-trimpath", "-p=4", "-o", filepath.Join(d, exe(name)), "golang.org/x/tools/gopls")
		})
	case "serena", "ast-grep-server":
		return i.pythonTool(name)
	}
	return "", errors.New("unknown code tool")
}

// Use a fresh env, not a denylist: no user Go/uv config, auth, proxies, PATH,
// registry overrides, git helpers, or ambient cwd. Go verifies upstream go.sum.
func (i *installer) env() []string {
	h := filepath.Join(i.work, "home")
	tmp := filepath.Join(i.work, "tmp")
	path := filepath.Join(i.root, "bin")
	env := []string{
		"HOME=" + h, "USERPROFILE=" + h, "APPDATA=" + h, "LOCALAPPDATA=" + h,
		"TEMP=" + tmp, "TMP=" + tmp, "TMPDIR=" + tmp, "LANG=C", "PYTHONUTF8=1", "PYTHONNOUSERSITE=1",
		"UV_NO_CONFIG=1", "UV_NO_PROGRESS=1", "UV_KEYRING_PROVIDER=disabled",
		"UV_CACHE_DIR=" + filepath.Join(i.work, "uv-cache"),
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(i.root, "pkg", "python-"+pythonVersion),
		"GOTOOLCHAIN=local", "GOENV=off", "GOWORK=off", "GOTELEMETRY=off", "GOAUTH=off", "GOVCS=*:off",
		"GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org", "GOFLAGS=-modcacherw", "CGO_ENABLED=0",
		"GOPATH=" + filepath.Join(i.work, "gopath"), "GOCACHE=" + filepath.Join(i.work, "gocache"),
	}
	if runtime.GOOS == "windows" {
		system := windowsSystem()
		env = append(env, "SystemRoot="+system)
		path += ";" + filepath.Join(system, "System32")
	} else {
		path += ":/usr/bin:/bin"
	}
	return append(env, "PATH="+path)
}

type tail struct{ s string }

func (t *tail) Write(b []byte) (int, error) {
	const max = 2048
	if len(b) > max {
		t.s = string(b[len(b)-max:])
	} else {
		t.s += string(b)
		if len(t.s) > max {
			t.s = t.s[len(t.s)-max:]
		}
	}
	return len(b), nil
}
func (i *installer) run(dir, program string, args ...string) error {
	if e := i.ctx.Err(); e != nil {
		return e
	}
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.Env = i.env()
	var log tail
	cmd.Stderr = &log
	cmd.WaitDelay = 2 * time.Second
	if e := runTree(i.ctx, cmd); e != nil {
		return fmt.Errorf("%s: %w: %s", filepath.Base(program), e, strings.TrimSpace(log.s))
	}
	return nil
}

func (i *installer) astralTool(name, version, hash, ext string) (string, error) {
	return i.component(name+"-"+version, name, exe(name), func(d string) error {
		base := name + "-" + i.p.triple
		a, e := i.fetch("https://github.com/astral-sh/"+name+"/releases/download/"+version+"/"+base+ext, hash)
		if e != nil {
			return e
		}
		member := base + "/" + name
		if runtime.GOOS == "windows" {
			member = exe(name)
		}
		return unpack(i.ctx, a, ext, d, member, exe(name))
	})
}

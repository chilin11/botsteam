package codequerydeps

import (
	"archive/zip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Exact files selected from PyPI's release JSON for the complete CPython 3.13
// dependency closure. No index, build isolation, setup.py, or dependency solver
// runs on the host. Platform locks supplement (not override) the common lock.
//
//go:embed pins/*.lock pins/gopls.mod pins/gopls.sum
var pins embed.FS

func (i *installer) pythonTool(name string) (string, error) {
	kind, key := "serena", "serena-2.1.0-r1"
	if name == "serena" {
		if _, err := i.pythonLSP(); err != nil {
			return "", err
		}
	}
	if name == "ast-grep-server" {
		kind, key = "ast", "sg-mcp-51d5a23-r1"
		if _, e := i.install("ast-grep"); e != nil {
			return "", e
		}
	}
	uv, e := i.install("uv")
	if e != nil {
		return "", e
	}
	pyArch := "x86_64"
	if runtime.GOARCH == "arm64" {
		pyArch = "aarch64"
	}
	libc := "none"
	if runtime.GOOS == "linux" {
		libc = "gnu"
	}
	pyOS := runtime.GOOS
	if pyOS == "darwin" {
		pyOS = "macos"
	}
	pyKey := "cpython-" + pythonVersion + "-" + pyOS + "-" + pyArch + "-" + libc
	pyRel := filepath.Join(pyKey, "bin", "python3.13")
	scripts := "bin"
	if runtime.GOOS == "windows" {
		pyRel = filepath.Join(pyKey, "python.exe")
		scripts = "Scripts"
	}
	py, e := i.component("python-"+pythonVersion, "", pyRel, func(d string) error {
		return i.run(i.work, uv, "python", "install", "--no-bin", "--no-registry", "--install-dir", d, pyKey)
	})
	if e != nil {
		return "", e
	}
	return i.component(key, name, filepath.Join("env", scripts, exe(name)), func(d string) error {
		env := filepath.Join(d, "env")
		if e := i.run(i.work, uv, "venv", "--offline", "--python", py, env); e != nil {
			return e
		}
		pyEnv := filepath.Join(env, scripts, exe("python"))
		wheels := filepath.Join(i.work, "wheels")
		if e := privateDir(wheels); e != nil {
			return e
		}
		var files []string
		for _, part := range []string{"common", i.p.triple} {
			lock, e := pins.ReadFile("pins/" + kind + "-" + part + ".lock")
			if e != nil {
				return e
			}
			for _, line := range strings.Split(strings.TrimSpace(string(lock)), "\n") {
				hash, relative, ok := strings.Cut(line, " ")
				if !ok {
					return fmt.Errorf("bad embedded %s lock", kind)
				}
				file := path.Base(relative)
				a, e := i.fetch("https://files.pythonhosted.org/packages/"+relative, hash)
				if e != nil {
					return e
				}
				out := filepath.Join(wheels, file)
				if file == "proxy_tools-0.1.0.tar.gz" { // Upstream has only an sdist; package the one pure module without running setup.py.
					if e = unpack(i.ctx, a, ".tar.gz", i.work, "proxy_tools-0.1.0/proxy_tools/__init__.py", "proxy_tools.py"); e != nil {
						return e
					}
					out, e = pureWheel(wheels, "proxy_tools", "0.1.0", "proxy_tools/__init__.py", filepath.Join(i.work, "proxy_tools.py"), "")
					if e != nil {
						return e
					}
				} else {
					if !strings.HasSuffix(file, ".whl") {
						return fmt.Errorf("unexpected non-wheel: %s", file)
					}
					if e = os.Rename(a, out); e != nil {
						return e
					}
				}
				files = append(files, out)
			}
		}
		if kind == "ast" {
			a, e := i.fetch("https://raw.githubusercontent.com/ast-grep/ast-grep-mcp/51d5a23f025c73c02032a98748dc06942548c5e1/main.py", "689ff8f79fd019e1c4e54ef47a5ce7bde4495547842260f7c18ba4de5fa8a57c")
			if e != nil {
				return e
			}
			out, e := pureWheel(wheels, "sg_mcp", "0.1.0", "main.py", a, "ast-grep-server = main:run_mcp_server")
			if e != nil {
				return e
			}
			files = append(files, out)
		}
		// Use a requirements file rather than a long command line on Windows.
		var req strings.Builder
		for _, f := range files {
			fmt.Fprintln(&req, "./"+filepath.Base(f))
		}
		if e := os.WriteFile(filepath.Join(wheels, "requirements.txt"), []byte(req.String()), 0600); e != nil {
			return e
		}
		return i.run(wheels, uv, "pip", "install", "--python", pyEnv, "--offline", "--no-index", "--no-build", "--no-deps", "-r", "requirements.txt")
	})
}

// Create a standards-compliant pure wheel from a verified single-file release.
// uv installs the console entrypoint (including a real .exe launcher on Windows).
func pureWheel(dir, pkg, version, module, source, entry string) (string, error) {
	code, e := os.ReadFile(source)
	if e != nil {
		return "", e
	}
	prefix := pkg + "-" + version + ".dist-info/"
	files := map[string]string{module: string(code), prefix + "METADATA": "Metadata-Version: 2.1\nName: " + strings.ReplaceAll(pkg, "_", "-") + "\nVersion: " + version + "\n", prefix + "WHEEL": "Wheel-Version: 1.0\nGenerator: botsteam\nRoot-Is-Purelib: true\nTag: py3-none-any\n"}
	if entry != "" {
		files[prefix+"entry_points.txt"] = "[console_scripts]\n" + entry + "\n"
	}
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var record strings.Builder
	for _, n := range names {
		b := []byte(files[n])
		sum := sha256.Sum256(b)
		fmt.Fprintf(&record, "%s,sha256=%s,%d\n", n, base64.RawURLEncoding.EncodeToString(sum[:]), len(b))
	}
	recordName := prefix + "RECORD"
	files[recordName] = record.String() + recordName + ",,\n"
	names = append(names, recordName)
	out := filepath.Join(dir, pkg+"-"+version+"-py3-none-any.whl")
	f, e := os.Create(out)
	if e != nil {
		return "", e
	}
	z := zip.NewWriter(f)
	for _, n := range names {
		w, err := z.Create(n)
		if err == nil {
			_, err = w.Write([]byte(files[n]))
		}
		if err != nil {
			f.Close()
			return "", err
		}
	}
	e = z.Close()
	ce := f.Close()
	if e == nil {
		e = ce
	}
	return out, e
}

package remotessh

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxExtracted = 300 << 20

// The pinned official Linux Pi executable is ~102.3 MiB (not the 40 MiB archive).
const maxExtractFile = 128 << 20

func checkArchiveExpansion(name string, count int, size, total int64) error {
	if count > 20000 || size < 0 || size > maxExtractFile || total > maxExtracted-size {
		return fmt.Errorf("archive expansion limit exceeded: %s (%d bytes, total %d)", name, size, total)
	}
	return nil
}

// ExtractArchive creates a NEW private destination. No archive link, device,
// ADS, case collision, absolute path or traversal is accepted. It uses os.Root
// as a second confinement boundary and never invokes tar/unzip externally.
func ExtractArchive(source, format, destination string) error {
	if e := os.Mkdir(destination, 0700); e != nil {
		return e
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(destination)
		}
	}()
	root, e := os.OpenRoot(destination)
	if e != nil {
		return e
	}
	defer root.Close()
	seen := map[string]bool{}
	count := 0
	var total int64
	add := func(name string, size int64, dir bool, r io.Reader) error {
		name = strings.TrimSuffix(name, "/")
		if e := archiveName(name); e != nil {
			return e
		}
		key := strings.ToLower(name)
		if seen[key] {
			return errors.New("archive duplicate/case collision")
		}
		seen[key] = true
		count++
		if e := checkArchiveExpansion(name, count, size, total); e != nil {
			return e
		}
		total += size
		if dir {
			return root.MkdirAll(name, 0700)
		}
		if e := root.MkdirAll(path.Dir(name), 0700); e != nil {
			return e
		}
		f, e := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		n, e := io.Copy(f, io.LimitReader(r, size+1))
		if n != size && e == nil {
			e = errors.New("archive entry size mismatch")
		}
		if e == nil {
			e = f.Sync()
		}
		return errors.Join(e, f.Close())
	}
	f, e := os.Open(source)
	if e != nil {
		return e
	}
	defer f.Close()
	switch format {
	case "tar.gz":
		gz, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, e := tr.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
				return errors.New("archive links/special entries forbidden")
			}
			if e = add(h.Name, h.Size, h.Typeflag == tar.TypeDir, tr); e != nil {
				return e
			}
		}
	case "zip":
		st, e := f.Stat()
		if e != nil {
			return e
		}
		zr, e := zip.NewReader(f, st.Size())
		if e != nil {
			return e
		}
		for _, z := range zr.File {
			if z.Mode()&os.ModeSymlink != 0 || !z.Mode().IsRegular() && !z.FileInfo().IsDir() {
				return errors.New("zip links/special entries forbidden")
			}
			r, e := z.Open()
			if e != nil {
				return e
			}
			e = add(z.Name, int64(z.UncompressedSize64), z.FileInfo().IsDir(), r)
			e = errors.Join(e, r.Close())
			if e != nil {
				return e
			}
		}
	default:
		return errors.New("unsupported official archive format")
	}
	if count < 2 {
		return errors.New("official Pi full resource archive required")
	}
	ok = true
	return syncDirectory(destination)
}
func archiveName(p string) error {
	if p == "" || len(p) > 4096 || path.Clean(p) != p || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\:\x00\r\n") {
		return ErrEscape
	}
	for _, c := range strings.Split(p, "/") {
		if c == "." || c == ".." || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
			return ErrEscape
		}
		base := strings.ToUpper(strings.SplitN(c, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return ErrEscape
		}
	}
	return nil
}
func validateNativeExecutable(file, goos, arch string) error {
	switch goos {
	case "linux":
		f, e := elf.Open(file)
		if e != nil {
			return e
		}
		defer f.Close()
		want := elf.EM_X86_64
		if arch == "arm64" {
			want = elf.EM_AARCH64
		}
		if f.Machine != want {
			return errors.New("ELF native architecture mismatch")
		}
	case "darwin":
		f, e := macho.Open(file)
		if e != nil {
			return e
		}
		defer f.Close()
		want := macho.CpuAmd64
		if arch == "arm64" {
			want = macho.CpuArm64
		}
		if f.Cpu != want {
			return errors.New("Mach-O native architecture mismatch")
		}
	case "windows":
		f, e := pe.Open(file)
		if e != nil {
			return e
		}
		defer f.Close()
		want := uint16(pe.IMAGE_FILE_MACHINE_AMD64)
		if arch == "arm64" {
			want = pe.IMAGE_FILE_MACHINE_ARM64
		}
		if f.Machine != want {
			return errors.New("PE native architecture mismatch")
		}
	default:
		return ErrUnsupported
	}
	return nil
}
func findPi(dir, goos, arch string) (string, error) {
	name := "pi"
	if goos == "windows" {
		name = "pi.exe"
	}
	for _, p := range []string{filepath.Join(dir, "pi", name), filepath.Join(dir, name)} {
		if st, e := os.Lstat(p); e == nil && st.Mode().IsRegular() {
			if e = validateNativeExecutable(p, goos, arch); e != nil {
				return "", e
			}
			if goos != "windows" {
				if e = os.Chmod(p, 0700); e != nil {
					return "", e
				}
			}
			return p, nil
		}
	}
	return "", fmt.Errorf("official Pi native executable missing from full archive")
}

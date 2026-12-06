package codequerydeps

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxDownload = 192 << 20

var downloads = &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 6, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || !official(r.URL) {
		return errors.New("untrusted code tool download redirect")
	}
	return nil
}}

func official(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	switch u.Host {
	case "github.com", "release-assets.githubusercontent.com", "raw.githubusercontent.com", "dl.google.com", "proxy.golang.org", "storage.googleapis.com", "files.pythonhosted.org":
		return true
	}
	return false
}
func (i *installer) fetch(raw, digest string) (string, error) {
	req, e := http.NewRequestWithContext(i.ctx, "GET", raw, nil)
	if e != nil || !official(req.URL) || len(digest) != 64 {
		return "", errors.New("invalid code tool download manifest")
	}
	res, e := downloads.Do(req)
	if e != nil {
		return "", fmt.Errorf("download %s: %w", req.URL.Path, e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > maxDownload {
		return "", fmt.Errorf("download %s: HTTP %d or file too large", req.URL.Path, res.StatusCode)
	}
	f, e := os.CreateTemp(i.work, "download-")
	if e != nil {
		return "", e
	}
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, hash), io.LimitReader(res.Body, maxDownload+1))
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e == nil && (n > maxDownload || hex.EncodeToString(hash.Sum(nil)) != digest) {
		e = errors.New("code tool download digest/size mismatch")
	}
	if e != nil {
		os.Remove(f.Name())
		return "", e
	}
	return f.Name(), nil
}

// Only emit regular files and directories into an installer-owned fresh tree.
// Never trust a link, absolute path, alias, device, or archive permission bits.
func unpack(ctx context.Context, archive, ext, dest, member, rename string) error {
	f, e := os.Open(archive)
	if e != nil {
		return e
	}
	defer f.Close()
	var size int64
	var count int
	found := false
	emit := func(name string, mode os.FileMode, length int64, r io.Reader) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		count++
		if count > 50000 {
			return errors.New("too many archive entries")
		}
		if member != "" && member != name {
			return nil
		}
		name = strings.TrimSuffix(name, "/")
		if !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, "\\:\x00") || strings.Contains("/"+name+"/", "/../") {
			return errors.New("unsafe archive path")
		}
		if member != "" {
			name = rename
			found = true
		}
		p := filepath.Join(dest, filepath.FromSlash(name))
		if mode.IsDir() {
			return os.MkdirAll(p, 0700)
		}
		if !mode.IsRegular() || length < 0 || length > maxDownload || size+length > 1<<30 {
			return errors.New("unsafe archive entry")
		}
		size += length
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return e
		}
		perm := os.FileMode(0600)
		if mode&0111 != 0 || strings.HasSuffix(p, ".exe") {
			perm = 0700
		}
		out, e := os.OpenFile(p, os.O_EXCL|os.O_CREATE|os.O_WRONLY, perm)
		if e != nil {
			return e
		}
		_, e = io.CopyN(out, r, length)
		ce := out.Close()
		if e != nil {
			return e
		}
		return ce
	}
	if ext == ".zip" {
		st, e := f.Stat()
		if e != nil {
			return e
		}
		z, e := zip.NewReader(f, st.Size())
		if e != nil {
			return e
		}
		for _, entry := range z.File {
			r, e := entry.Open()
			if e != nil {
				return e
			}
			e = emit(entry.Name, entry.Mode(), int64(entry.UncompressedSize64), r)
			r.Close()
			if e != nil {
				return e
			}
		}
	} else {
		gz, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer gz.Close()
		r := tar.NewReader(gz)
		for {
			h, e := r.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			if e = emit(h.Name, h.FileInfo().Mode(), h.Size, r); e != nil {
				return e
			}
		}
	}
	if member != "" && !found {
		return fmt.Errorf("missing archive entry %s", member)
	}
	return nil
}

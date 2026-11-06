package api

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strings"

	"botsteam/internal/remotessh"
)

// previewMaxBytes bounds one preview document or sub-resource, local or remote.
const previewMaxBytes = 8 << 20

var errPreviewTooLarge = errors.New("preview requires a regular file <=8 MiB")

// previewCSP keeps every preview document an opaque sandbox origin: local
// scripts and relative assets work, but no app DOM/API, network, popups,
// forms, frames or top-level navigation.
const previewCSP = "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' data: blob:; connect-src 'none'; frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

func previewContentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".md", ".markdown":
		return "text/plain; charset=utf-8"
	}
	if typ := mime.TypeByExtension(ext); typ != "" {
		return typ
	}
	return "text/plain; charset=utf-8"
}

func setPreviewHeaders(w http.ResponseWriter, name string, size int64) {
	header := w.Header()
	header.Del("X-Frame-Options")
	header.Set("Content-Security-Policy", previewCSP)
	header.Set("Content-Type", previewContentType(name))
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Length", fmt.Sprint(size))
}

// readRemotePreview reads one remote file as raw bytes (images, fonts, binary
// assets included) through the helper's root-confined chunk reader. The whole
// file is buffered first so a failure never produces a short preview. Helpers
// without chunk support fall back to the bounded UTF-8 text reader.
func readRemotePreview(ctx context.Context, files remotessh.WorkspaceIO, name string) ([]byte, error) {
	reader, ok := files.(remotessh.ChunkReader)
	var first remotessh.FileChunk
	var err error
	if ok {
		first, err = reader.ReadChunk(ctx, name, 0, remotessh.MaxChunkBytes)
	}
	if !ok || errors.Is(err, remotessh.ErrHelperOutdated) {
		snapshot, textErr := files.Read(ctx, name)
		if textErr != nil {
			return nil, textErr
		}
		return []byte(snapshot.Content), nil
	}
	if err != nil {
		return nil, err
	}
	if first.Size > previewMaxBytes {
		return nil, errPreviewTooLarge
	}
	data := make([]byte, 0, first.Size)
	if err := streamChunks(ctx, reader, name, first, func(b []byte) error { data = append(data, b...); return nil }); err != nil {
		return nil, err
	}
	return data, nil
}

// remotePreviewSize validates existence and size with a one-byte chunk read.
func remotePreviewSize(ctx context.Context, files remotessh.WorkspaceIO, name string) error {
	if reader, ok := files.(remotessh.ChunkReader); ok {
		first, err := reader.ReadChunk(ctx, name, 0, 1)
		if err == nil {
			if first.Size > previewMaxBytes {
				return errPreviewTooLarge
			}
			return nil
		}
		if !errors.Is(err, remotessh.ErrHelperOutdated) {
			return err
		}
	}
	_, err := files.Read(ctx, name)
	return err
}

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"path"
	"strings"

	"botsteam/internal/remotessh"
)

// maxSSHImageBytes bounds one remote image read for a vision model. The
// local extension still decodes and resizes it with Pi before any provider
// request, so this only limits transfer and memory.
const maxSSHImageBytes = 20 << 20

var (
	errSSHImageTooLarge = errors.New("image exceeds 20 MiB; save a smaller PNG/JPEG/GIF/WebP inside the project and read that")
	errSSHImageFormat   = errors.New("file is not a complete PNG, JPEG, GIF or WebP image")
)

// sshImageFile selects the binary image path of SSH read by extension; the
// content is then verified by signature, never trusted from the name alone.
func sshImageFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// imageMIME sniffs the real format and rejects obviously incomplete files
// (missing PNG IEND, JPEG EOI, GIF trailer or a short WebP RIFF body).
func imageMIME(b []byte) string {
	switch {
	case len(b) >= 20 && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		if bytes.Contains(b[max(0, len(b)-64):], []byte("IEND\xaeB`\x82")) {
			return "image/png"
		}
	case len(b) >= 4 && bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		tail := b[max(0, len(b)-4096):]
		if bytes.Contains(tail, []byte{0xff, 0xd9}) {
			return "image/jpeg"
		}
	case len(b) >= 14 && (bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))):
		if bytes.Contains(b[max(0, len(b)-16):], []byte{0x3b}) {
			return "image/gif"
		}
	case len(b) >= 20 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		if uint64(binary.LittleEndian.Uint32(b[4:8]))+8 <= uint64(len(b)) {
			return "image/webp"
		}
	}
	return ""
}

type sshImage struct {
	Path        string `json:"path"`
	MIMEType    string `json:"mime_type"`
	Bytes       int64  `json:"bytes"`
	ImageBase64 string `json:"image_base64"`
}

// readSSHImage reads one root-confined remote image as raw bytes through the
// helper's no-follow chunk reader (never Shell output, which is truncated).
// The whole file is buffered so a short read never becomes a partial image.
func readSSHImage(ctx context.Context, files remotessh.WorkspaceIO, name string) (sshImage, error) {
	reader, ok := files.(remotessh.ChunkReader)
	if !ok {
		return sshImage{}, remotessh.ErrHelperOutdated
	}
	first, err := reader.ReadChunk(ctx, name, 0, remotessh.MaxChunkBytes)
	if err != nil {
		return sshImage{}, err
	}
	if first.Size > maxSSHImageBytes {
		return sshImage{}, errSSHImageTooLarge
	}
	data := make([]byte, 0, first.Size)
	if err := streamChunks(ctx, reader, name, first, func(b []byte) error { data = append(data, b...); return nil }); err != nil {
		return sshImage{}, err
	}
	mime := imageMIME(data)
	if mime == "" {
		return sshImage{}, errSSHImageFormat
	}
	return sshImage{Path: name, MIMEType: mime, Bytes: int64(len(data)), ImageBase64: base64.StdEncoding.EncodeToString(data)}, nil
}

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"testing"

	"botsteam/internal/remotessh"
)

type chunkFixture struct {
	remotessh.WorkspaceIO
	data  []byte
	reads int
}

func (f *chunkFixture) ReadChunk(_ context.Context, name string, offset int64, length int) (remotessh.FileChunk, error) {
	f.reads++
	end := min(int64(len(f.data)), offset+int64(length))
	return remotessh.FileChunk{Path: name, Size: int64(len(f.data)), Identity: "fixture", Offset: offset, Data: f.data[offset:end]}, nil
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img, noise := image.NewNRGBA(image.Rect(0, 0, w, h)), rand.New(rand.NewSource(1))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.NRGBA{uint8(noise.Intn(256)), uint8(noise.Intn(256)), uint8(noise.Intn(256)), 255}) // Incompressible.
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReadSSHImageReturnsCompleteVerifiedBytes(t *testing.T) {
	data := testPNG(t, 700, 700) // Larger than one 512 KiB chunk.
	if len(data) <= remotessh.MaxChunkBytes {
		t.Fatalf("fixture must span chunks: %d", len(data))
	}
	f := &chunkFixture{data: data}
	out, err := readSSHImage(context.Background(), f, "shots/a.png")
	if err != nil || out.MIMEType != "image/png" || out.Bytes != int64(len(data)) || out.Path != "shots/a.png" || f.reads < 2 {
		t.Fatalf("out=%+v reads=%d err=%v", out.MIMEType, f.reads, err)
	}
	if decoded, _ := base64.StdEncoding.DecodeString(out.ImageBase64); !bytes.Equal(decoded, data) {
		t.Fatal("image bytes changed in transit")
	}
	// A truncated or mislabeled file is rejected rather than sent as an image.
	if _, err = readSSHImage(context.Background(), &chunkFixture{data: data[:len(data)/2]}, "a.png"); !errors.Is(err, errSSHImageFormat) {
		t.Fatalf("truncated PNG: %v", err)
	}
	if _, err = readSSHImage(context.Background(), &chunkFixture{data: []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")}, "a.png"); !errors.Is(err, errSSHImageFormat) {
		t.Fatalf("non-image: %v", err)
	}
	if _, err = readSSHImage(context.Background(), &chunkFixture{data: make([]byte, maxSSHImageBytes+1)}, "a.png"); !errors.Is(err, errSSHImageTooLarge) {
		t.Fatalf("oversize: %v", err)
	}
	type noChunks struct{ remotessh.WorkspaceIO }
	if _, err = readSSHImage(context.Background(), noChunks{}, "a.png"); !errors.Is(err, remotessh.ErrHelperOutdated) {
		t.Fatalf("old helper: %v", err)
	}
}

func TestImageMIMESignatures(t *testing.T) {
	webp := append([]byte("RIFF\x0c\x00\x00\x00WEBPVP8L"), 0, 0, 0, 0)
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{testPNG(t, 4, 4), "image/png"},
		{append([]byte{0xff, 0xd8, 0xff, 0xe0}, append(bytes.Repeat([]byte{1}, 32), 0xff, 0xd9)...), "image/jpeg"},
		{[]byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}, ""},
		{append([]byte("GIF89a"), append(bytes.Repeat([]byte{0}, 12), 0x3b)...), "image/gif"},
		{webp, "image/webp"},
		{webp[:16], ""},
		{[]byte("not an image at all, just text"), ""},
	} {
		if got := imageMIME(tc.data); got != tc.want {
			t.Fatalf("imageMIME(%q...) = %q, want %q", tc.data[:min(8, len(tc.data))], got, tc.want)
		}
	}
	if !sshImageFile("a/B.PNG") || !sshImageFile("x.webp") || sshImageFile("a.svg") || sshImageFile("png") {
		t.Fatal("image extension selection")
	}
}

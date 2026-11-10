package imagegen

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/png"
	"math/rand"
	"testing"
)

func TestPreviewBoundsPiRecordAndPreservesOriginal(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 1600, 1600))
	_, _ = rand.New(rand.NewSource(1)).Read(picture.Pix)
	for i := 3; i < len(picture.Pix); i += 4 {
		picture.Pix[i] = 255
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	if encoded.Len() <= 6<<20 {
		t.Fatal("fixture must exceed a Pi record after base64 encoding")
	}
	original, err := Inspect(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	before := sha256.Sum256(original.Data)
	preview, mime := Preview(original)
	if len(preview) == 0 || len(preview) > 2<<20 || mime != "image/jpeg" {
		t.Fatalf("preview=%d bytes, MIME=%s", len(preview), mime)
	}
	decoded, err := Inspect(preview)
	if err != nil || decoded.Width > 1024 || decoded.Height > 1024 || sha256.Sum256(original.Data) != before {
		t.Fatal("preview dimensions or original changed", err)
	}
}

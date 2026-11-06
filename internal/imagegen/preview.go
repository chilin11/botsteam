package imagegen

import (
	"bytes"
	"image"
	"image/jpeg"
)

// Pi RPC records are bounded to 8 MiB. Never put a full large original into a
// tool-result record; the authenticated gallery still serves its complete bytes.
func Preview(original Image) ([]byte, string) {
	if len(original.Data) <= 2<<20 {
		return original.Data, original.MIME
	}
	decoded, _, err := image.Decode(bytes.NewReader(original.Data))
	if err != nil {
		return nil, ""
	} // No WebP decoder dependency; gallery remains available.
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > 1024 || height > 1024 {
		if width >= height {
			height = max(1, height*1024/width)
			width = 1024
		} else {
			width = max(1, width*1024/height)
			height = 1024
		}
	}
	preview := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			preview.Set(x, y, decoded.At(bounds.Min.X+x*bounds.Dx()/width, bounds.Min.Y+y*bounds.Dy()/height))
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, preview, &jpeg.Options{Quality: 85}) != nil || out.Len() > 2<<20 {
		return nil, ""
	}
	return out.Bytes(), "image/jpeg"
}

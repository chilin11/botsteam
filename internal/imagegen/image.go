package imagegen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
)

func Extension(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	}
	return ""
}

// Inspect checks content, not an upstream MIME label; no SVG/HTML is ever served.
func Inspect(data []byte) (Image, error) {
	if len(data) == 0 || len(data) > MaxImageBytes {
		return Image{}, errors.New("image must be <=20 MiB")
	}
	mime := http.DetectContentType(data)
	if Extension(mime) == "" {
		return Image{}, errors.New("only PNG, JPEG and WebP images are supported")
	}
	var width, height int
	if mime == "image/webp" {
		if len(data) < 30 || int64(binary.LittleEndian.Uint32(data[4:8]))+8 != int64(len(data)) {
			return Image{}, errors.New("invalid WebP image")
		}
		u24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
		switch string(data[12:16]) {
		case "VP8X":
			width, height = 1+u24(data[24:27]), 1+u24(data[27:30])
		case "VP8 ":
			if !bytes.Equal(data[23:26], []byte{0x9d, 0x01, 0x2a}) {
				return Image{}, errors.New("invalid WebP frame")
			}
			width, height = int(binary.LittleEndian.Uint16(data[26:28])&0x3fff), int(binary.LittleEndian.Uint16(data[28:30])&0x3fff)
		case "VP8L":
			if data[20] != 0x2f {
				return Image{}, errors.New("invalid WebP frame")
			}
			bits := binary.LittleEndian.Uint32(data[21:25])
			width, height = 1+int(bits&0x3fff), 1+int((bits>>14)&0x3fff)
		}
	} else {
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return Image{}, errors.New("invalid image data")
		}
		width, height = config.Width, config.Height
	}
	if width < 1 || height < 1 || width > 16384 || height > 16384 || int64(width)*int64(height) > 64<<20 {
		return Image{}, errors.New("invalid or excessive image dimensions")
	}
	return Image{Data: data, MIME: mime, Width: width, Height: height}, nil
}

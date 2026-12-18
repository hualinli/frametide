// Package picture normalizes untrusted cover and avatar bytes.
package picture

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const MaxCoverBytes = 5_000_000

var ErrInvalid = errors.New("invalid picture")

// Decode dimensions before allocating pixels. Always emit a fresh JPEG.
func JPEG(raw []byte, edge int) ([]byte, int, int, error) {
	if edge < 1 || edge > 1280 || len(raw) == 0 || len(raw) > MaxCoverBytes {
		return nil, 0, 0, ErrInvalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16_000_000 {
		return nil, 0, 0, ErrInvalid
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, ErrInvalid
	}
	w, h := cfg.Width, cfg.Height
	if size := max(w, h); size > edge {
		w, h = max(1, edge*w/size), max(1, edge*h/size)
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = dst
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, src, &jpeg.Options{Quality: 86}) != nil {
		return nil, 0, 0, ErrInvalid
	}
	return buf.Bytes(), w, h, nil
}

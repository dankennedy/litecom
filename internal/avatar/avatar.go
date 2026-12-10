// Package avatar turns uploaded images into square PNG avatars and draws identicons for users
// without one.
package avatar

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Sizes are the square sizes served, in pixels.
var Sizes = []int{64, 256}

const (
	MaxUploadBytes = 5 << 20
	// maxPixels rejects images whose decoded size would be large, however small the file: a
	// compressed "bomb" could otherwise exhaust memory on a 512 MB host.
	maxPixels = 40_000_000
)

var (
	ErrTooLarge    = errors.New("avatar: image larger than 5 MB or 40 megapixels")
	ErrUnsupported = errors.New("avatar: not a PNG, JPEG, GIF or WebP image")
)

// Process decodes an image, crops it to a centred square and returns a PNG for each size.
func Process(r io.Reader) (map[int][]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxUploadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxUploadBytes {
		return nil, ErrTooLarge
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrUnsupported
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(0, 0, side, side).Add(image.Pt(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2))
	out := map[int][]byte{}
	for _, size := range Sizes {
		dst := image.NewRGBA(image.Rect(0, 0, size, size))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, xdraw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return nil, err
		}
		out[size] = buf.Bytes()
	}
	return out, nil
}

// Identicon draws a symmetric 5x5 pattern in a colour derived from the user id, so every user has
// a stable, distinguishable image without any upload or network access.
func Identicon(userID int64, size int) []byte {
	var idBytes [8]byte
	binary.BigEndian.PutUint64(idBytes[:], uint64(userID))
	sum := sha256.Sum256(idBytes[:])
	fg := color.RGBA{R: 64 + sum[0]%160, G: 64 + sum[1]%160, B: 64 + sum[2]%160, A: 255}
	bg := color.RGBA{R: 240, G: 240, B: 240, A: 255}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	margin := size / 10
	cell := (size - 2*margin) / 5
	for row := range 5 {
		for col := range 3 {
			if sum[3+row*3+col]%2 == 0 {
				continue
			}
			for _, c := range []int{col, 4 - col} {
				r := image.Rect(margin+c*cell, margin+row*cell, margin+(c+1)*cell, margin+(row+1)*cell)
				draw.Draw(img, r, &image.Uniform{fg}, image.Point{}, draw.Src)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// Preview scales an image to fit within maxSide pixels (never enlarging it) for showing inline,
// with the same size checks as avatars. It returns the preview and the original's dimensions;
// JPEG sources give a JPEG preview, others PNG.
func Preview(data []byte, maxSide int) (preview []byte, width, height int, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, 0, 0, ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, ErrUnsupported
	}
	w, h := cfg.Width, cfg.Height
	if w > maxSide || h > maxSide {
		if w >= h {
			w, h = maxSide, max(1, h*maxSide/cfg.Width)
		} else {
			w, h = max(1, w*maxSide/cfg.Height), maxSide
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Src, nil)
	var buf bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80})
	} else {
		err = png.Encode(&buf, dst)
	}
	return buf.Bytes(), cfg.Width, cfg.Height, err
}

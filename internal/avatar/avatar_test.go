package avatar_test

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/dankennedy/litecom/internal/avatar"
)

func TestProcessCropsToSquares(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 400, 100))
	var buf bytes.Buffer
	png.Encode(&buf, src)
	out, err := avatar.Process(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range avatar.Sizes {
		img, err := png.Decode(bytes.NewReader(out[size]))
		if err != nil || img.Bounds() != image.Rect(0, 0, size, size) {
			t.Fatalf("size %d: %v, %v", size, img.Bounds(), err)
		}
	}
}

func TestIdenticonsAreStableAndDistinct(t *testing.T) {
	a1, a2, b := avatar.Identicon(1, 64), avatar.Identicon(1, 64), avatar.Identicon(2, 64)
	if !bytes.Equal(a1, a2) || bytes.Equal(a1, b) {
		t.Fatal("identicons must be deterministic per user and differ between users")
	}
}

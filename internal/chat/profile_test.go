package chat_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/chat"
)

func (e *env) http(method, path, token, contentType string, body []byte) *http.Response {
	e.t.Helper()
	r, _ := http.NewRequest(method, e.httpURL+path, bytes.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Accept", "application/x-protobuf")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	return res
}

func testJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

func decodePNG(t *testing.T, res *http.Response) image.Image {
	t.Helper()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("avatar response %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	img, err := png.Decode(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestAvatars(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	bob := e.connect("bob", 0, false)
	root := e.tokens["root"]
	id := e.ids["root"]
	path := func(size string) string { return "/v1/avatars/" + itoa(id) + "/" + size }

	// Before any upload, every user has an identicon.
	if img := decodePNG(t, e.http("GET", path("64"), root, "", nil)); img.Bounds().Dx() != 64 {
		t.Fatalf("identicon is %v", img.Bounds())
	}
	if res := e.http("GET", path("64"), "", "", nil); res.StatusCode != 401 {
		t.Fatalf("anonymous avatar request: %d", res.StatusCode)
	}
	if res := e.http("GET", path("100"), root, "", nil); res.StatusCode != 400 {
		t.Fatalf("unsupported size: %d", res.StatusCode)
	}

	res := e.http("POST", "/v1/users/me/avatar", root, "image/jpeg", testJPEG(300, 200))
	body, _ := io.ReadAll(res.Body)
	var out litecomv1.AvatarResponse
	if res.StatusCode != 200 || proto.Unmarshal(body, &out) != nil || out.GetUser().GetAvatarVersion() != 1 {
		t.Fatalf("upload: %d %v", res.StatusCode, &out)
	}
	bob.await("UserUpdated", func(f *litecomv1.ServerFrame) bool { return f.GetUserUpdated().GetUser().GetAvatarVersion() == 1 })
	for _, size := range []string{"64", "256"} {
		if img := decodePNG(t, e.http("GET", path(size)+"?v=1", root, "", nil)); img.Bounds().Dx() != img.Bounds().Dy() || itoa(int64(img.Bounds().Dx())) != size {
			t.Fatalf("size %s served as %v", size, img.Bounds())
		}
	}
	cached := e.http("GET", path("64")+"?v=1", root, "", nil)
	if cc := cached.Header.Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Fatalf("current version Cache-Control %q", cc)
	}
	r, _ := http.NewRequest("GET", e.httpURL+path("64"), nil)
	r.Header.Set("Authorization", "Bearer "+root)
	r.Header.Set("If-None-Match", cached.Header.Get("ETag"))
	if res, _ := http.DefaultClient.Do(r); res.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional request: %d", res.StatusCode)
	}

	if res := e.http("POST", "/v1/users/me/avatar", root, "image/png", []byte("not an image")); res.StatusCode != 400 {
		t.Fatalf("garbage upload: %d", res.StatusCode)
	}
	if res := e.http("POST", "/v1/users/me/avatar", root, "image/gif", gifHeader(9000, 9000)); res.StatusCode != 400 {
		t.Fatalf("81-megapixel image: %d", res.StatusCode)
	}

	res = e.http("DELETE", "/v1/users/me/avatar", root, "", nil)
	body, _ = io.ReadAll(res.Body)
	if proto.Unmarshal(body, &out) != nil || out.GetUser().GetAvatarVersion() != 2 {
		t.Fatalf("delete: %d %v", res.StatusCode, &out)
	}
	decodePNG(t, e.http("GET", path("256"), root, "", nil))
}

// gifHeader is just a GIF header claiming the given size: enough for DecodeConfig, which is all
// the size check needs, without building a huge image.
func gifHeader(w, h uint16) []byte {
	b := []byte("GIF89a")
	b = binary.LittleEndian.AppendUint16(b, w)
	b = binary.LittleEndian.AppendUint16(b, h)
	return append(b, 0, 0, 0)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestUpdateProfile(t *testing.T) {
	e := newEnv(t, chat.Config{}, "bob")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	if f := root.reply(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_UpdateProfile{UpdateProfile: &litecomv1.UpdateProfile{DisplayName: "The Admin"}}})); f.GetOk() == nil {
		t.Fatalf("update profile: %v", f)
	}
	bob.await("UserUpdated", func(f *litecomv1.ServerFrame) bool {
		return f.GetUserUpdated().GetUser().GetDisplayName() == "The Admin"
	})
	root.expectError(root.send(&litecomv1.ClientFrame{Kind: &litecomv1.ClientFrame_UpdateProfile{UpdateProfile: &litecomv1.UpdateProfile{DisplayName: "  "}}}), litecomv1.ErrorCode_ERROR_CODE_INVALID)
}

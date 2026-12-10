package chat_test

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	litecomv1 "github.com/dankennedy/litecom/gen/litecom/v1"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/chat"
)

func (e *env) upload(token, name string, data []byte) *litecomv1.FileRef {
	e.t.Helper()
	res := e.http("POST", "/v1/files?name="+url.QueryEscape(name), token, "application/octet-stream", data)
	raw, _ := io.ReadAll(res.Body)
	var out litecomv1.UploadFileResponse
	if res.StatusCode != 201 || proto.Unmarshal(raw, &out) != nil {
		e.t.Fatalf("upload %s: %d %s", name, res.StatusCode, raw)
	}
	return out.GetFile()
}

func pngBytes(w, h int) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)))
	return buf.Bytes()
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	blobs, err := blob.NewDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, chat.Config{FileSweep: 30 * time.Millisecond, Blobs: blobs}, "bob", "carol")
	root, bob := e.connect("root", 0, false), e.connect("bob", 0, false)
	ch := root.createChannel("general", litecomv1.ChannelKind_CHANNEL_KIND_PUBLIC)
	bob.join(ch)

	img := e.upload(e.tokens["root"], "../../holiday photo.png", pngBytes(1200, 600))
	if img.GetName() != "holiday photo.png" || img.GetMimeType() != "image/png" || img.GetWidth() != 1200 || !img.GetHasPreview() {
		t.Fatalf("image upload: %v", img)
	}
	// Stored under a two-character shard so no directory grows with the number of uploads.
	if _, err := os.Stat(filepath.Join(dir, "files", img.GetId()[:2], img.GetId(), "preview")); err != nil {
		t.Fatalf("sharded layout: %v", err)
	}
	page := e.upload(e.tokens["root"], "page.html", []byte("<html><script>alert(1)</script></html>"))
	if page.GetMimeType() != "text/html; charset=utf-8" || page.GetHasPreview() {
		t.Fatalf("html upload: %v", page)
	}

	// Before posting, only the uploader can fetch it.
	if res := e.http("GET", "/v1/files/"+img.GetId(), e.tokens["root"], "", nil); res.StatusCode != 200 {
		t.Fatalf("uploader before posting: %d", res.StatusCode)
	}
	if res := e.http("GET", "/v1/files/"+img.GetId(), e.tokens["bob"], "", nil); res.StatusCode != 404 {
		t.Fatalf("someone else before posting: %d", res.StatusCode)
	}

	// Posting attaches it; the server's description wins over the client's.
	bob.expectError(bob.send(sendFrame(ch, "steal", 0, &litecomv1.MessagePosted{Files: []*litecomv1.FileRef{{Id: img.GetId()}}})), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)
	root.ack(sendFrame(ch, "f1", 0, &litecomv1.MessagePosted{Files: []*litecomv1.FileRef{{Id: img.GetId(), Name: "lies.exe", Size: 1}, {Id: page.GetId()}}}))
	f, _ := bob.await("file message", func(f *litecomv1.ServerFrame) bool {
		return len(f.GetEvent().GetEvent().GetMessagePosted().GetFiles()) == 2
	})
	if got := f.GetEvent().GetEvent().GetMessagePosted().GetFiles()[0]; got.GetName() != "holiday photo.png" || got.GetSize() != img.GetSize() {
		t.Fatalf("posted file description: %v", got)
	}
	root.expectError(root.send(sendFrame(ch, "again", 0, &litecomv1.MessagePosted{Files: []*litecomv1.FileRef{{Id: img.GetId()}}})), litecomv1.ErrorCode_ERROR_CODE_NOT_FOUND)

	// Members can fetch; others cannot.
	res := e.http("GET", "/v1/files/"+img.GetId()+"/preview", e.tokens["bob"], "", nil)
	preview, err := png.DecodeConfig(res.Body)
	if res.StatusCode != 200 || err != nil || preview.Width != 360 || preview.Height != 180 {
		t.Fatalf("preview: %d %v %v", res.StatusCode, preview, err)
	}
	if res := e.http("GET", "/v1/files/"+img.GetId(), e.tokens["carol"], "", nil); res.StatusCode != 404 {
		t.Fatalf("non-member: %d", res.StatusCode)
	}
	res = e.http("GET", "/v1/files/"+page.GetId(), e.tokens["bob"], "", nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Disposition")[:10] != "attachment" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("html download headers: %d %v", res.StatusCode, res.Header)
	}
	if res.Header.Get("Content-Disposition") == "" || e.http("GET", "/v1/files/"+img.GetId(), e.tokens["bob"], "", nil).Header.Get("Content-Disposition")[:6] != "inline" {
		t.Fatal("images should be served inline")
	}

	// Deleting the message deletes its files once the sweep runs.
	seq := f.GetEvent().GetEvent().GetSeq()
	root.ack(sendFrame(ch, "del", 0, &litecomv1.MessageDeleted{TargetSeq: seq}))
	deadline := time.Now().Add(3 * time.Second)
	for e.http("GET", "/v1/files/"+img.GetId(), e.tokens["root"], "", nil).StatusCode != http.StatusNotFound {
		if time.Now().After(deadline) {
			t.Fatal("the deleted message's file is still served")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// ...and its blobs leave the disk, not just the API.
	for {
		_, err := blobs.Get(t.Context(), blob.FileKey(img.GetId(), "original"))
		if errors.Is(err, blob.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the deleted file's blob is still stored: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if res := e.http("POST", "/v1/files?name=empty", e.tokens["root"], "application/octet-stream", nil); res.StatusCode != 400 {
		t.Fatalf("empty upload: %d", res.StatusCode)
	}
}

package blob_test

import (
	"errors"
	"testing"

	"github.com/dankennedy/litecom/internal/blob"
)

func TestDir(t *testing.T) {
	d, err := blob.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, key := range []string{"../escape", "avatars/../../x", "/abs", "Avatars/1", "a//b", ""} {
		if err := d.Put(ctx, key, []byte("x")); err == nil {
			t.Fatalf("key %q was accepted", key)
		}
	}
	for _, key := range []string{"avatars/1/v1-64.png", "avatars/1/v1-256.png", "avatars/1/v2-64.png"} {
		if err := d.Put(ctx, key, []byte(key)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := d.Get(ctx, "avatars/1/v1-64.png"); err != nil || string(got) != "avatars/1/v1-64.png" {
		t.Fatalf("Get: %q, %v", got, err)
	}
	if err := d.DeletePrefix(ctx, "avatars/1/v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Get(ctx, "avatars/1/v1-256.png"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("deleted blob: %v", err)
	}
	if _, err := d.Get(ctx, "avatars/1/v2-64.png"); err != nil {
		t.Fatalf("a blob outside the prefix was deleted: %v", err)
	}
}

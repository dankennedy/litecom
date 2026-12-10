package blob_test

import (
	"errors"
	"testing"

	"github.com/dankennedy/litecom/internal/blob"
)

func TestDeletePrefixRemovesADirectory(t *testing.T) {
	d, err := blob.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"files/abc/original", "files/abc/preview"} {
		if err := d.Put(t.Context(), k, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.DeletePrefix(t.Context(), "files/abc"); err != nil {
		t.Fatalf("DeletePrefix: %v", err)
	}
	if _, err := d.Get(t.Context(), "files/abc/original"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("still there: %v", err)
	}
}

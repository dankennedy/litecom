// Package blob stores binary objects (avatars now, files later) outside the database. The
// default implementation is a directory on the data volume (plan 001: pluggable, local by default).
package blob

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

var ErrNotFound = errors.New("blob: not found")

type Store interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	// Delete removes every blob whose key starts with prefix; missing blobs are not an error.
	DeletePrefix(ctx context.Context, prefix string) error
}

// Keys are slash-separated segments that start with a letter or digit, so "." and ".." can never
// appear and a key cannot escape the directory.
var keyPattern = regexp.MustCompile(`^[a-z0-9]+(/[a-z0-9][a-z0-9._-]*)*$`)

// Dir stores blobs as files under a root directory.
type Dir struct {
	root string
}

func NewDir(root string) (*Dir, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	return &Dir{root: root}, nil
}

func (d *Dir) path(key string) (string, error) {
	if !keyPattern.MatchString(key) {
		return "", fmt.Errorf("blob: invalid key %q", key)
	}
	return filepath.Join(d.root, filepath.FromSlash(key)), nil
}

// Put writes to a temporary file and renames it, so a reader never sees a partial blob.
func (d *Dir) Put(_ context.Context, key string, data []byte) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (d *Dir) Get(_ context.Context, key string) ([]byte, error) {
	p, err := d.path(key)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

func (d *Dir) DeletePrefix(_ context.Context, prefix string) error {
	p, err := d.path(prefix)
	if err != nil {
		return err
	}
	matches, err := filepath.Glob(p + "*")
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range matches {
		// A prefix can name a directory (a file's original and preview), so remove recursively.
		if err := os.RemoveAll(m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// FileKey is where an uploaded file's variant ("original" or "preview") is stored. Files are
// spread over 256 directories by the first two characters of their random hex id, so no single
// directory grows with the number of uploads.
func FileKey(id, variant string) string { return FilePrefix(id) + "/" + variant }

// FilePrefix covers every variant of an uploaded file, for DeletePrefix.
func FilePrefix(id string) string {
	if len(id) < 2 {
		return "files/" + id
	}
	return "files/" + id[:2] + "/" + id
}

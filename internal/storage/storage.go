// Package storage provides blob storage for the import pipeline: source
// workbooks uploaded via tus, CSV chunk files written by the split job, and
// anything else that lives under the data dir keyed by a slash-separated key.
//
// Keys are path-like ("imports/<id>/source.xlsx") and are validated against
// traversal so they can only name files under the backend root.
package storage

import (
	"context"
	"errors"
	"io"
)

// ErrNotFound reports a key that has no blob. Get wraps it so callers can
// check it (e.g. for 404 mapping); every Storage backend returns it.
var ErrNotFound = errors.New("storage: not found")

// Storage is a simple object store backed by keys.
type Storage interface {
	// Put writes r under key and returns the number of bytes written. The
	// write must be atomic: a failed Put leaves no file at the key.
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	// Get opens the blob at key for reading. It returns an error wrapping
	// ErrNotFound when the key is absent; callers may check it for 404
	// mapping. The caller closes the result.
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes the blob at key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// DeletePrefix removes every blob whose key starts with prefix, e.g.
	// "imports/x/chunks/" for a split's CSV chunks.
	DeletePrefix(ctx context.Context, prefix string) error
	// Path returns the local path for key when the backend has one; callers
	// like excelize open files by path. A remote backend returns false and
	// streams via Get instead.
	Path(key string) (string, bool)
}

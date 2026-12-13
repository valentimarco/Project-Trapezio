package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// Local stores blobs as files under a root directory on the local disk.
type Local struct {
	root string
}

var _ Storage = (*Local)(nil)

// NewLocal returns a Local storage rooted at root. The root is created lazily
// on first Put.
func NewLocal(root string) *Local {
	return &Local{root: root}
}

// resolve validates key against traversal and returns its absolute path under
// the root. A key may not be absolute, may not contain "..", and is always
// slash-separated regardless of the OS.
func (l *Local) resolve(key string) (string, bool) {
	// Keys are slash-separated by convention; a backslash is never part of a
	// key, which also rules out Windows-style traversal.
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, `\`) {
		return "", false
	}
	if path.Clean(key) != key || path.IsAbs(key) || key == "." || key == ".." || strings.HasPrefix(key, "../") {
		return "", false
	}
	return filepath.Join(l.root, filepath.FromSlash(key)), true
}

// Put writes r to a temp file in the key's directory and renames it onto the
// key, so readers never see a partial file. The write holds LOCK_EX on the
// key's lock file for its whole duration, so two processes writing the same
// key serialize instead of silently losing a write (rescuer double-run,
// scaled workers).
func (l *Local) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	full, ok := l.resolve(key)
	if !ok {
		return 0, &InvalidKeyError{Key: key}
	}
	unlock, err := l.lock(key, syscall.LOCK_EX)
	if err != nil {
		return 0, err
	}
	defer unlock()
	dir := filepath.Dir(full)
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".put-*")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, r)
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return n, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return n, err
	}
	if err := os.Rename(tmp.Name(), full); err != nil {
		os.Remove(tmp.Name())
		return n, err
	}
	return n, nil
}

// Get opens the file at key for reading; a missing key wraps ErrNotFound.
// The returned ReadCloser holds LOCK_SH on the key's lock file until Close.
func (l *Local) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	full, ok := l.resolve(key)
	if !ok {
		return nil, &InvalidKeyError{Key: key}
	}
	unlock, err := l.lock(key, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		unlock()
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		return nil, err
	}
	return lockedReader{ReadCloser: f, unlock: unlock}, nil
}

// lockedReader releases the key's shared lock when the caller closes it.
type lockedReader struct {
	io.ReadCloser
	unlock func()
}

func (r lockedReader) Close() error {
	err := r.ReadCloser.Close()
	r.unlock()
	return err
}

// lock takes an advisory flock on the key's lock file (a sidecar under
// root/.locks, keyed by the escaped key) and returns the unlock func; close
// releases. The lock files are bounded (one per distinct key ever written)
// and cleaned with their objects by DeletePrefix.
func (l *Local) lock(key string, how int) (func(), error) {
	lp := l.lockFileFor(key)
	ok := lp != ""
	if !ok {
		return func() {}, fmt.Errorf("storage: bad lock path for %q", key)
	}
	if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
		return func() {}, err
	}
	lf, err := os.OpenFile(lp, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}, err
	}
	if err := syscall.Flock(int(lf.Fd()), how); err != nil {
		lf.Close()
		return func() {}, err
	}
	return func() {
		syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		lf.Close()
	}, nil
}

// escapeKey makes a key safe as one lock-file name.
func escapeKey(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(key, "/", "%2F"), "%", "%25")
}

// Delete removes the file at key; a missing key is not an error.
func (l *Local) Delete(ctx context.Context, key string) error {
	full, ok := l.resolve(key)
	if !ok {
		return &InvalidKeyError{Key: key}
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_ = os.Remove(l.lockFileFor(key))
	return nil
}

// lockFileFor returns the sidecar lock path for a key.
func (l *Local) lockFileFor(key string) string {
	if lp, ok := l.resolve(".locks/" + escapeKey(key) + ".lock"); ok {
		return lp
	}
	return ""
}

// DeletePrefix removes every blob whose key starts with prefix. On the local
// backend it walks the root and removes the matching paths, so a prefix that
// is not an exact directory boundary still works; it never removes a blob
// outside the prefix.
func (l *Local) DeletePrefix(ctx context.Context, prefix string) error {
	// The prefix is matched against keys, not filesystem paths, so validate it
	// like a key: no traversal and no absolute path.
	if prefix == "" || strings.Contains(prefix, "..") || strings.HasPrefix(prefix, "/") {
		return &InvalidKeyError{Key: prefix}
	}

	var doomedFiles, doomedDirs []string
	root := l.root
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return relErr
		}
		if strings.HasPrefix(filepath.ToSlash(rel), prefix) {
			// WalkDir is pre-order, so a matched directory is seen before its
			// children; keep files and dirs apart and remove files first.
			if d.IsDir() {
				doomedDirs = append(doomedDirs, p)
			} else {
				doomedFiles = append(doomedFiles, p)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range doomedFiles {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		_ = os.Remove(l.lockFileFor(filepath.ToSlash(rel)))
	}
	// RemoveAll handles nesting and ordering: a doomed directory inside
	// another doomed directory is harmless.
	for _, p := range doomedDirs {
		if err := os.RemoveAll(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Path returns the absolute path of key on the local disk.
func (l *Local) Path(key string) (string, bool) {
	full, ok := l.resolve(key)
	if !ok {
		return "", false
	}
	return full, true
}

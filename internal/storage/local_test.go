package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocal_PutGet(t *testing.T) {
	s := NewLocal(t.TempDir())
	ctx := context.Background()

	const data = "hello world"
	n, err := s.Put(ctx, "imports/x/source.xlsx", strings.NewReader(data))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if n != int64(len(data)) {
		t.Errorf("Put wrote %d bytes, want %d", n, len(data))
	}

	rc, err := s.Get(ctx, "imports/x/source.xlsx")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != data {
		t.Errorf("Get = %q, want %q", got, data)
	}
}

func TestLocal_PutGet_Missing(t *testing.T) {
	s := NewLocal(t.TempDir())
	_, err := s.Get(context.Background(), "nope.bin")
	if err == nil {
		t.Fatal("Get on missing key should error")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get on missing key: err = %v, want errors.Is(err, ErrNotFound)", err)
	}
}

func TestLocal_PutAtomic(t *testing.T) {
	root := t.TempDir()
	s := NewLocal(root)
	ctx := context.Background()

	r := io.MultiReader(strings.NewReader("half "), &failingReader{})
	if _, err := s.Put(ctx, "imports/x/source.xlsx", r); err == nil {
		t.Fatal("Put with failing reader should error")
	}

	// No file at the key, and no stray temp files left behind.
	if _, err := os.Stat(filepath.Join(root, "imports", "x", "source.xlsx")); !os.IsNotExist(err) {
		t.Errorf("file at key exists after failed Put: err = %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "imports", "x"))
	if err != nil {
		if !os.IsNotExist(err) {
			t.Fatalf("read dir: %v", err)
		}
	} else if len(entries) != 0 {
		t.Errorf("leftover files in key directory: %v", entries)
	}
}

type failingReader struct{}

func (failingReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = 'x'
	return 1, errors.New("boom")
}

func TestLocal_DeletePrefix(t *testing.T) {
	s := NewLocal(t.TempDir())
	ctx := context.Background()

	for _, key := range []string{
		"imports/x/chunks/a.csv",
		"imports/x/chunks/b.csv",
		"imports/x/chunks/c.csv",
		"imports/x/source.xlsx",
		"imports/y/source.xlsx",
	} {
		if _, err := s.Put(ctx, key, strings.NewReader(key)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}

	if err := s.DeletePrefix(ctx, "imports/x/chunks/"); err != nil {
		t.Fatalf("DeletePrefix: %v", err)
	}

	for _, key := range []string{
		"imports/x/chunks/a.csv",
		"imports/x/chunks/b.csv",
		"imports/x/chunks/c.csv",
	} {
		if _, err := s.Get(ctx, key); err == nil {
			t.Errorf("Get %s after DeletePrefix: want error, got nil", key)
		}
	}
	for _, key := range []string{"imports/x/source.xlsx", "imports/y/source.xlsx"} {
		if _, err := s.Get(ctx, key); err != nil {
			t.Errorf("Get %s after DeletePrefix: %v (should be kept)", key, err)
		}
	}
}

func TestLocal_DeletePrefix_WholeImport(t *testing.T) {
	s := NewLocal(t.TempDir())
	ctx := context.Background()

	for _, key := range []string{
		"imports/x/source.xlsx",
		"imports/x/chunks/a.csv.gz",
		"imports/x/chunks/b.csv.gz",
		"imports/y/keep.txt",
	} {
		if _, err := s.Put(ctx, key, strings.NewReader(key)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}

	// A doomed directory nested inside another doomed directory: the outer
	// "imports/x" must not abort on its non-empty children.
	for _, prefix := range []string{"imports/x", "imports/x/"} {
		t.Run(prefix, func(t *testing.T) {
			if err := s.DeletePrefix(ctx, prefix); err != nil {
				t.Fatalf("DeletePrefix(%q): %v", prefix, err)
			}
			if _, err := s.Get(ctx, "imports/x/source.xlsx"); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get imports/x/source.xlsx after DeletePrefix(%q): err = %v, want ErrNotFound", prefix, err)
			}
			if _, err := s.Get(ctx, "imports/x/chunks/a.csv.gz"); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get imports/x/chunks/a.csv.gz after DeletePrefix(%q): err = %v, want ErrNotFound", prefix, err)
			}
			if _, err := s.Get(ctx, "imports/x/chunks/b.csv.gz"); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get imports/x/chunks/b.csv.gz after DeletePrefix(%q): err = %v, want ErrNotFound", prefix, err)
			}
			if _, err := s.Get(ctx, "imports/y/keep.txt"); err != nil {
				t.Errorf("Get imports/y/keep.txt after DeletePrefix(%q): %v (should be kept)", prefix, err)
			}
		})
	}
}

func TestLocal_Delete(t *testing.T) {
	s := NewLocal(t.TempDir())
	ctx := context.Background()
	if _, err := s.Put(ctx, "a/b.bin", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "a/b.bin"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, "a/b.bin"); err == nil {
		t.Error("Get after Delete should error")
	}
	// Deleting a missing key is not an error.
	if err := s.Delete(ctx, "a/b.bin"); err != nil {
		t.Errorf("Delete of missing key: %v", err)
	}
}

func TestLocal_RejectsTraversal(t *testing.T) {
	s := NewLocal(t.TempDir())
	ctx := context.Background()

	for _, key := range []string{"../etc/passwd", "..\\etc\\passwd", "/etc/passwd", "a/../../passwd", "..", "a/../.."} {
		if _, err := s.Put(ctx, key, strings.NewReader("x")); err == nil {
			t.Errorf("Put(%q): want error, got nil", key)
		}
		if _, err := s.Get(ctx, key); err == nil {
			t.Errorf("Get(%q): want error, got nil", key)
		}
		if err := s.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q): want error, got nil", key)
		}
		if _, ok := s.Path(key); ok {
			t.Errorf("Path(%q): want ok=false", key)
		}
	}
}

func TestLocal_Path(t *testing.T) {
	root := t.TempDir()
	s := NewLocal(root)
	p, ok := s.Path("imports/x/source.xlsx")
	if !ok {
		t.Fatal("Path: want ok=true on local backend")
	}
	if want := filepath.Join(root, "imports", "x", "source.xlsx"); p != want {
		t.Errorf("Path = %q, want %q", p, want)
	}
}

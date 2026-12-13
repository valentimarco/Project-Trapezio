package storage

// The local driver takes an advisory flock per object path: a writer holds
// LOCK_EX for the whole write, readers hold LOCK_SH while the handle is
// open, so two processes (rescuer double-run, scaled workers) serialize per
// object instead of silently losing writes.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestLocal_PutHonorsExternalLock: a Put on a key whose lock file is held
// LOCK_EX by another process blocks until the lock is released.
func TestLocal_PutHonorsExternalLock(t *testing.T) {
	l := NewLocal(t.TempDir())
	ctx := context.Background()

	// Hold the key's lock file the way another process would.
	lockPath := filepath.Join(l.root, ".locks", "k.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer lf.Close()

	done := make(chan error, 1)
	go func() {
		_, err := l.Put(ctx, "k", bytes.NewReader([]byte("payload")))
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("Put completed while the lock was held (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Put after unlock: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Put did not complete after the lock was released")
	}
}

// TestLocal_ConcurrentWritersLeaveCompleteFile: two writers hammering the
// same key never leave a torn file (each write lands whole; the last wins).
func TestLocal_ConcurrentWritersLeaveCompleteFile(t *testing.T) {
	l := NewLocal(t.TempDir())
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 400)
	for _, content := range map[string][]byte{"a": bytes.Repeat([]byte("A"), 512), "b": bytes.Repeat([]byte("B"), 512)} {
		wg.Add(1)
		go func(tag string, content []byte) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if _, err := l.Put(ctx, "hot", bytes.NewReader(content)); err != nil {
					errs <- fmt.Errorf("%s: %w", tag, err)
					return
				}
			}
		}(string(content[0]), content)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	r, err := l.Get(ctx, "hot")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 512 || (bytes.Count(b, []byte("A")) != 512 && bytes.Count(b, []byte("B")) != 512) {
		t.Fatalf("torn write: %d bytes, mixed=%v", len(b),
			bytes.Contains(b, []byte("A")) && bytes.Contains(b, []byte("B")))
	}
}

// TestLocal_GetHoldsSharedLock is covered indirectly: a Get's ReadCloser
// keeps the shared lock until Close, so a concurrent Put blocks.
func TestLocal_GetBlocksExclusiveWriter(t *testing.T) {
	l := NewLocal(t.TempDir())
	ctx := context.Background()
	if _, err := l.Put(ctx, "k", bytes.NewReader([]byte("v1"))); err != nil {
		t.Fatal(err)
	}
	r, err := l.Get(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	done := make(chan error, 1)
	go func() {
		_, err := l.Put(ctx, "k", bytes.NewReader([]byte("v2")))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Put completed while a reader held the shared lock (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	r.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Put after reader close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Put did not complete after the reader closed")
	}
	// Sanity on the new content.
	r2, err := l.Get(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	b, _ := io.ReadAll(r2)
	if string(b) != "v2" {
		t.Fatalf("content = %q, want v2", b)
	}
}

var (
	_ error = ErrNotFound
	_       = errors.New
)

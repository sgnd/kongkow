package sealdb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A copy made inside a write step holds the store as last committed, opens
// with the store's key, and leaves the step holding its write lock.
func TestCopyToInsideAWriteStep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.db")
	d := openTest(t, path)
	defer d.Close()
	ctx := context.Background()
	if err := d.Update(ctx, func(tx *Tx) error {
		_, err := tx.Put("post", "a", []byte("one"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// another handle on the same file, opened before the step (Open itself
	// touches the file)
	other := openTest(t, path)
	defer other.Close()
	if _, err := other.db.ExecContext(ctx, "PRAGMA busy_timeout=50"); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "copy.db")
	err := d.Update(ctx, func(tx *Tx) error {
		if err := tx.CopyTo(cp); err != nil {
			return err
		}
		// the step still holds the write lock: the other handle cannot write
		if err := other.Update(ctx, func(tx *Tx) error { return nil }); err == nil {
			t.Error("another handle took the write lock during the step")
		}
		_, err := tx.Put("post", "b", []byte("two"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(cp)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no permission bits: Go shows every writable file as 0666
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("copy mode %v", fi.Mode())
	}
	c := openTest(t, cp)
	defer c.Close()
	if err := c.View(ctx, func(tx *Tx) error {
		if r, err := tx.Get("a"); err != nil || string(r.Data) != "one" {
			t.Errorf("a in the copy: %q %v", r.Data, err)
		}
		if _, err := tx.Get("b"); !errors.Is(err, ErrNotFound) {
			t.Errorf("b, written after the copy, is in it: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCopyToRefuses(t *testing.T) {
	dir := t.TempDir()
	d := openTest(t, filepath.Join(dir, "store.db"))
	defer d.Close()
	ctx := context.Background()
	taken := filepath.Join(dir, "taken.db")
	if err := os.WriteFile(taken, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(ctx, func(tx *Tx) error { return tx.CopyTo(taken) }); err == nil {
		t.Error("copied over an existing file")
	}
	if b, _ := os.ReadFile(taken); string(b) != "x" {
		t.Error("the existing file changed")
	}
	after := filepath.Join(dir, "after.db")
	if err := d.Update(ctx, func(tx *Tx) error {
		if _, err := tx.Put("post", "a", []byte("one")); err != nil {
			return err
		}
		return tx.CopyTo(after)
	}); err == nil {
		t.Error("copied after a write in the same step")
	}
	if _, err := os.Stat(after); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused copy left a file: %v", err)
	}
}

// RaiseFormat marks a store of an older format with the format asked for,
// in the step's own commit, so an older kongkow refuses it; it never lowers
// a format and never goes past this kongkow's own.
func TestRaiseFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	d := openTest(t, path)
	ctx := context.Background()
	setFormat := func(v string) {
		t.Helper()
		if _, err := d.db.ExecContext(ctx, `UPDATE meta SET v=? WHERE k='format'`, v); err != nil {
			t.Fatal(err)
		}
	}
	setFormat("1")
	if err := d.Update(ctx, func(tx *Tx) error { return tx.RaiseFormat(2) }); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(ctx, func(tx *Tx) error { return tx.RaiseFormat(1) }); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(ctx, func(tx *Tx) error { return tx.RaiseFormat(Format + 1) }); err == nil {
		t.Error("raised past this kongkow's format")
	}
	d.Close()
	m, err := Peek(ctx, path)
	if err != nil || m["format"] != "2" {
		t.Fatalf("format %q %v", m["format"], err)
	}
	d = openTest(t, path)
	defer d.Close()
	if err := d.View(ctx, func(tx *Tx) error {
		if n, err := tx.Format(); err != nil || n != 2 {
			t.Errorf("Format %d %v", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.View(ctx, func(tx *Tx) error { return tx.RaiseFormat(3) }); !errors.Is(err, ErrReadOnly) {
		t.Errorf("raised in a read step: %v", err)
	}
}

// A store made by this kongkow starts at its format.
func TestNewStoreHasThisFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	openTest(t, path).Close()
	m, err := Peek(context.Background(), path)
	if err != nil || m["format"] != "3" {
		t.Fatalf("format %q %v", m["format"], err)
	}
}

package db

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestPutGetDelete(t *testing.T) {
	d := open(t)
	var got string
	if found, err := d.Get("a", "k", &got); found || err != nil {
		t.Fatalf("empty database: %v %v", found, err)
	}
	if err := d.Put("a", "k", "value"); err != nil {
		t.Fatal(err)
	}
	if found, err := d.Get("a", "k", &got); !found || err != nil || got != "value" {
		t.Fatalf("got %q %v %v", got, found, err)
	}
	if err := d.Delete("a", "k", "missing"); err != nil {
		t.Fatal(err)
	}
	if found, _ := d.Get("a", "k", &got); found {
		t.Fatal("key still there after Delete")
	}
}

// A second dezkvmd (or -mode=setpw next to a running one) must get a clear
// error instead of waiting forever.
func TestSecondOpenReportsInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	first, err := Open(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	start := time.Now()
	if _, err := Open(path, 200*time.Millisecond); !errors.Is(err, ErrInUse) {
		t.Fatalf("want ErrInUse, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waited too long for the lock")
	}
}

func TestExportImport(t *testing.T) {
	d := open(t)
	d.Put("keep", "k", 1)
	d.Put("copied", "old", "x")
	d.Put("cleared", "k", "x")

	err := d.Import(Contents{"copied": {"new": json.RawMessage(`"y"`)}}, "cleared")
	if err != nil {
		t.Fatal(err)
	}
	all, err := d.Export([]string{"keep", "copied", "cleared", "never written"})
	if err != nil {
		t.Fatal(err)
	}
	if len(all["keep"]) != 1 || len(all["cleared"]) != 0 || len(all["never written"]) != 0 {
		t.Fatalf("unexpected contents %v", all)
	}
	if len(all["copied"]) != 1 || string(all["copied"]["new"]) != `"y"` {
		t.Fatalf("copied bucket: %v", all["copied"])
	}
}

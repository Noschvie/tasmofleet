package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Why (#1626): a backup file that vanishes while Home Assistant packs the data directory costs the whole app its place in
// that backup. While BeforeDelete refuses, no path may delete a file or forget its row, and the retention must catch up
// at the next backup.
func TestNoBackupFileGoesWhileDeletesAreHeld(t *testing.T) {
	held := errors.New("held")
	var hold error
	e := newEnv(t, func(o *Options) {
		o.Keep = 1
		o.BeforeDelete = func(context.Context) error { return hold }
	})
	take := func() {
		t.Helper()
		if _, err := e.m.Backup(t.Context(), "t", 7); err != nil {
			t.Fatal(err)
		}
		e.clk.t = e.clk.t.Add(time.Hour)
	}
	count := func(files, rows int, when string) {
		t.Helper()
		onDisk, err := os.ReadDir(filepath.Join(e.dir, "backups", "kitchen"))
		if err != nil {
			t.Fatal(err)
		}
		list, _ := e.m.List(t.Context(), 7)
		if len(onDisk) != files || len(list) != rows {
			t.Errorf("%s: %d files and %d rows, want %d and %d", when, len(onDisk), len(list), files, rows)
		}
	}
	take()
	hold = held
	take() // the backup itself succeeds, only the pruning waits
	count(6, 6, "retention while held")
	list, _ := e.m.List(t.Context(), 7)
	if _, err := e.m.DeleteRun(t.Context(), "adm", list[0].ID); !errors.Is(err, held) {
		t.Errorf("DeleteRun = %v", err)
	}
	count(6, 6, "a person's delete while held")

	old := filepath.Join(e.dir, "backups", "3", "20261027T104345Z-dmp.dmp")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	stray, err := e.m.Unreferenced(t.Context())
	if err != nil || len(stray) != 1 {
		t.Fatalf("unreferenced files: %v, %v", stray, err)
	}
	if _, err := e.m.DeleteUnreferenced(t.Context(), "adm", []string{stray[0].Path}); !errors.Is(err, held) {
		t.Errorf("DeleteUnreferenced = %v", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("the unreferenced file is gone: %v", err)
	}

	hold = nil
	take()
	count(3, 3, "the next backup")
}

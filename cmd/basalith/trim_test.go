package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// The trim timer also caps the pooler log, which nothing else bounds when
// the console's collector does not run.
func TestTrimLogs_CapsThePoolerLog(t *testing.T) {
	root := t.TempDir()
	full := filepath.Join(root, units.PoolerLogPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	line := []byte("2026-12-12 10:00:00.000 UTC [1] LOG stats: 0 xacts/s\n")
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < status.MaxPoolerLogBytes+(1<<20); n += len(line) {
		if _, err := f.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()

	names, err := trimLogsIn(context.Background(), system.NewExecRunner(io.Discard), system.Files{Root: root}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := "Log shortened: pgbouncer.log (kept the last 50 MiB)"; len(names) != 1 || names[0] != want {
		t.Errorf("lines = %q, want [%q]", names, want)
	}
	st, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > status.MaxPoolerLogBytes {
		t.Errorf("size %d over the cap", st.Size())
	}
}

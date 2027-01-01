package store

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Open says in the log when it migrated the database, from which version
// to which: a database at 18 goes to the last, a new one from 0; one already
// at the last is not migrated and says nothing.
func TestOpenLogsTheMigration(t *testing.T) {
	var buf bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	names, err := migrationNames()
	if err != nil {
		t.Fatal(err)
	}
	last, _ := strconv.Atoi(names[len(names)-1][:3])
	open := func(path string) (int, int, string) {
		t.Helper()
		buf.Reset()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		from, to := s.Migrated()
		return from, to, buf.String()
	}

	old := filepath.Join(t.TempDir(), "old.db")
	atVersion(t, old, 18)
	from, to, log := open(old)
	if from != 18 || to != last || !strings.Contains(log, `msg="database migrated" from=18 to=`) || strings.Count(log, "database migrated") != 1 {
		t.Errorf("at 18: migrated %d → %d, log %q", from, to, log)
	}
	from, to, log = open(old)
	if from != last || to != last || strings.Contains(log, "database migrated") {
		t.Errorf("up to date: migrated %d → %d, log %q", from, to, log)
	}
	from, to, log = open(filepath.Join(t.TempDir(), "new.db"))
	if from != 0 || to != last || !strings.Contains(log, `msg="database migrated" from=0 to=`) {
		t.Errorf("new: migrated %d → %d, log %q", from, to, log)
	}
}

package embedded

import (
	"context"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// addedLines are the records «torrent added» of the log for hash.
func addedLines(rec *recorder, hash string) []slog.Record {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []slog.Record
	for _, r := range rec.recs {
		if r.Message == "embedded: torrent added" && r.Level == slog.LevelInfo && recAttr(r, "hash") == hash {
			out = append(out, r)
		}
	}
	return out
}

// waitAdded waits up to 10 s for n records «torrent added» for hash.
func waitAdded(t *testing.T, rec *recorder, hash string, n int) []slog.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := addedLines(rec, hash); len(got) >= n {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("records «torrent added» for %s: %d, want %d (log: %v)", hash, len(addedLines(rec, hash)), n, rec.messages())
	return nil
}

// A torrent added is told once in the log with the size of its pieces, when
// its metadata are there: a .torrent at once (the seeder), a magnet when its
// metadata come (the leecher). The torrents brought back at a start are not
// told again. Not parallel: the log is the default logger, recorded.
func TestTorrentAddedTellsThePieces(t *testing.T) {
	rec := recordLog(t)
	s, data, hs := seeder(t, "Film", map[string]int{"film.mkv": 3<<20 + 123, "extra/info.nfo": 1000})
	if len(data) == 0 {
		t.Fatal("no .torrent")
	}
	const total = 3<<20 + 123 + 1000
	wantPieces := strconv.Itoa((total + 256<<10 - 1) / (256 << 10))
	check := func(r slog.Record, who string) {
		t.Helper()
		for k, want := range map[string]string{"name": "Film", "size": strconv.Itoa(total), "pieces": wantPieces, "piece_size": "256 KiB", "files": "2"} {
			if got := recAttr(r, k); got != want {
				t.Errorf("%s: %s = %q, want %q", who, k, got, want)
			}
		}
	}
	check(waitAdded(t, rec, hs.Primary(), 1)[0], "the seeder (.torrent)")

	cfg := testConfig(t)
	l := newEngine(t, cfg)
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	lines := waitAdded(t, rec, hs.Primary(), 2)
	check(lines[1], "the leecher (magnet)")

	// Told once: a second whenInfo of the same entry (a judgement made
	// again, Recheck after a check that failed) says nothing.
	en, err := l.find("test", hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	tor := en.t
	l.mu.Unlock()
	l.tellAdded(en, tor)
	if got := addedLines(rec, hs.Primary()); len(got) != 2 {
		t.Errorf("records «torrent added» after a second judgement = %d, want still 2", len(got))
	}

	// Brought back at a start: not told again.
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	again := newEngine(t, cfg)
	waitFor(t, again, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	time.Sleep(500 * time.Millisecond) // whenInfo of the restore has run its course
	if got := addedLines(rec, hs.Primary()); len(got) != 2 {
		t.Errorf("records «torrent added» after a restart = %d, want still 2", len(got))
	}
}

func TestPieceSizeText(t *testing.T) {
	for n, want := range map[int64]string{16 << 10: "16 KiB", 256 << 10: "256 KiB", 1 << 20: "1 MiB", 4 << 20: "4 MiB", 16<<20 + 16<<10: "16400 KiB", 1000: "1000 B", 0: "0 B"} {
		if got := pieceSizeText(n); got != want {
			t.Errorf("pieceSizeText(%d) = %q, want %q", n, got, want)
		}
	}
}
